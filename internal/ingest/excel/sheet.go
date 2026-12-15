package excel

import (
	"encoding/xml"
	"errors"
	"io"
	"strconv"

	"github.com/IEP/workbench/internal/apperr"
)

func readSheets(file string) ([]SheetInfo, error) {
	wb, err := openWorkbook(file)
	if err != nil {
		return nil, err
	}
	defer wb.close()
	return wb.sheets, nil
}

func readGrid(file string, sheet, maxRows int) (Grid, error) {
	wb, err := openWorkbook(file)
	if err != nil {
		return Grid{}, err
	}
	defer wb.close()
	if sheet < 0 || sheet >= len(wb.sheets) {
		return Grid{}, apperr.Invalid("No sheet number %d", sheet+1)
	}
	g := Grid{Sheet: wb.sheets[sheet].Name}
	expected := 1
	merges, err := wb.readSheet(sheet, true, func(rowNum int, hidden bool, cells []Cell) error {
		g.LastRow = rowNum
		if g.Truncated {
			return nil // drain to reach the merged-cell list
		}
		// Physical rows skip empty ones; fill the holes so grid row r == sheet row (first + r).
		for expected < rowNum && len(g.Rows) < maxRows {
			g.Rows = append(g.Rows, []Cell{})
			g.RowNumbers = append(g.RowNumbers, expected)
			g.Hidden = append(g.Hidden, false)
			expected++
		}
		if len(g.Rows) >= maxRows {
			g.Truncated = true
			return nil
		}
		g.Width = max(g.Width, len(cells))
		g.Rows = append(g.Rows, cells)
		g.RowNumbers = append(g.RowNumbers, rowNum)
		g.Hidden = append(g.Hidden, hidden)
		expected = rowNum + 1
		return nil
	})
	if err != nil {
		return Grid{}, err
	}
	g.Merges = merges
	return g, nil
}

// forEachRow streams every row of a sheet with its 1-based number; fn may return errStop to end early.
func forEachRow(file string, sheet int, fn func(rowNum int, hidden bool, cells []Cell) error) error {
	wb, err := openWorkbook(file)
	if err != nil {
		return err
	}
	defer wb.close()
	_, err = wb.readSheet(sheet, false, fn)
	return err
}

func checkRow(rowNum int) error {
	if rowNum < 1 || rowNum > MaxSheetRows {
		return apperr.Invalid("The workbook has an invalid row number (%d).", rowNum)
	}
	return nil
}

// sheetReader streams one sheet's XML.
type sheetReader struct {
	wb  *workbook
	dec *xml.Decoder
	// arrays are the array-formula ranges still ahead: their cells hold formula results.
	arrays []Merge
	// width is the last row's, to size the next one: rows of a table are mostly alike.
	width int
}

// readSheet streams the rows of a sheet to fn and, when wantMerges is set, reads the merged ranges that
// follow them (clamped to the sheet and column limits, since the file could claim anything).
func (wb *workbook) readSheet(index int, wantMerges bool, fn func(int, bool, []Cell) error) ([]Merge, error) {
	f, err := wb.sheetPart(index)
	if err != nil {
		return nil, err
	}
	rc, err := f.Open()
	if err != nil {
		return nil, unreadable("%v", err)
	}
	defer rc.Close()
	r := &sheetReader{wb: wb, dec: xml.NewDecoder(rc)}
	tracked := 0 // rows read so far: the row number of a row without one
	inData := false
	var merges []Merge
	seen := map[Merge]bool{}
	raw := 0
	for {
		tok, err := r.dec.RawToken()
		if errors.Is(err, io.EOF) {
			return merges, nil
		}
		if err != nil {
			return nil, unreadable("%v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "sheetData":
				inData = true
			case "row":
				if !inData {
					continue
				}
				rowNum := tracked
				if v, ok := rawAttr(t, "r"); ok {
					n, err := strconv.ParseInt(v, 10, 32)
					if err != nil {
						return nil, apperr.Invalid("The workbook has an invalid row number (%s).", v)
					}
					rowNum = int(n)
				}
				if err := checkRow(rowNum); err != nil {
					return nil, err
				}
				h, _ := rawAttr(t, "hidden")
				cells, err := r.row(rowNum)
				if err != nil {
					return nil, err
				}
				tracked++
				if err := fn(rowNum, h == "1" || h == "true", cells); err != nil {
					return nil, err
				}
			case "mergeCell":
				if !wantMerges {
					continue
				}
				if raw++; raw > MaxMerges {
					return nil, apperr.Invalid("The sheet has more than %d merged ranges.", MaxMerges)
				}
				ref, _ := rawAttr(t, "ref")
				m, ok := parseMerge(ref)
				if !ok {
					continue
				}
				m.LastRow = min(m.LastRow, MaxSheetRows-1)
				m.LastCol = min(m.LastCol, MaxColumns-1)
				if m.FirstRow < 0 || m.FirstCol < 0 || m.FirstCol >= MaxColumns || m.LastRow < m.FirstRow || m.LastCol < m.FirstCol {
					continue
				}
				if !seen[m] { // duplicates collapse
					seen[m] = true
					merges = append(merges, m)
				}
			}
		case xml.EndElement:
			if t.Name.Local == "sheetData" {
				inData = false
				if !wantMerges {
					return nil, nil
				}
			}
		}
	}
}

func rawAttr(se xml.StartElement, local string) (string, bool) {
	for _, a := range se.Attr {
		if a.Name.Local == local && a.Name.Space == "" {
			return a.Value, true
		}
	}
	return "", false
}

// row reads the cells of one <row> up to its end. The row is as wide as its last cell (styled empty
// cells included), capped at MaxColumns.
func (r *sheetReader) row(rowNum int) ([]Cell, error) {
	row0 := rowNum - 1
	r.arrays = deleteBefore(r.arrays, row0)
	var cells []Cell
	width, index := 0, 0
	for {
		tok, err := r.dec.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, unreadable("%v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local != "c" {
				continue
			}
			col := index
			if ref, ok := rawAttr(t, "r"); ok {
				if c, ok := refColumn(ref); ok {
					col = c
				}
			}
			index++
			cell, err := r.cell(t, row0, col)
			if err != nil {
				return nil, err
			}
			width = max(width, min(col, MaxColumns)+1)
			if col < MaxColumns {
				if cells == nil {
					cells = make([]Cell, 0, max(col+1, r.width))
				}
				if len(cells) <= col {
					cells = append(cells, make([]Cell, col+1-len(cells))...)
				}
				cells[col] = cell
			}
		case xml.EndElement:
			if t.Name.Local == "row" {
				width = min(width, MaxColumns)
				if len(cells) < width {
					cells = append(cells, make([]Cell, width-len(cells))...)
				}
				r.width = width
				return cells, nil
			}
		}
	}
}

func deleteBefore(ranges []Merge, row0 int) []Merge {
	out := ranges[:0]
	for _, m := range ranges {
		if m.LastRow >= row0 {
			out = append(out, m)
		}
	}
	return out
}
