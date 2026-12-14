package excel

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/IEP/workbench/internal/apperr"
)

func write(path string, sheet int, opts Options, choices []ColumnChoice, out io.Writer, merges []Merge, tempDir string) (Written, error) {
	areas, err := checkedAreas(opts.Range.String)
	if err != nil {
		return Written{}, err
	}
	headerRows := opts.headerRowsOr(0)
	first := areas[0]
	width := first.Width()

	// Pass A: profile every row of every area.
	profiles := make([]profile, width)
	var count int64
	profilers, err := newReaders(areas, headerRows, opts, merges, func(int) regionSink {
		return func(_ int, cells []Cell, _ string, _ bool) (bool, error) {
			if count++; count > MaxRows {
				return false, apperr.Invalid("More than %d rows; split the sheet first.", MaxRows)
			}
			for c, cell := range cells {
				profiles[c].add(cell)
			}
			return true, nil
		}
	})
	if err != nil {
		return Written{}, err
	}
	if err := streamSheet(path, sheet, profilers); err != nil {
		return Written{}, err
	}
	names := columnLettersOf(first)
	if !opts.isRaw() {
		names = columnNames(profilers[0].header, first)
	}

	// Decide the output columns.
	byKey := map[string]ColumnChoice{}
	for _, ch := range choices {
		if ch.Type != "" && !ch.Type.valid() {
			return Written{}, apperr.Invalid("Unknown column type '%s'", ch.Type)
		}
		byKey[ch.Key] = ch
	}
	included := func(key string) bool {
		ch, ok := byKey[key]
		return !ok || ch.Include
	}
	nameOr := func(key, fallback string) string {
		if ch, ok := byKey[key]; ok && !isBlank(ch.Name) {
			return strip(ch.Name)
		}
		return fallback
	}
	var src []int
	var cols []OutputColumn
	rowNumber := opts.rowNumber() && included(RowKey)
	section := opts.sections() && included(SectionKey)
	if rowNumber {
		cols = append(cols, OutputColumn{Name: nameOr(RowKey, "_row"), Type: TypeInt64})
	}
	if section {
		cols = append(cols, OutputColumn{Name: nameOr(SectionKey, "section"), Type: TypeString, Nullable: true})
	}
	for c := 0; c < width; c++ {
		key := ColumnLetters(first.FirstCol + c)
		ch, chosen := byKey[key]
		p := &profiles[c]
		if chosen && !ch.Include {
			continue
		}
		if !chosen && p.nonEmpty() == 0 && !opts.isRaw() {
			continue
		}
		t := TypeString
		switch {
		case chosen && ch.Type != "":
			t = ch.Type
		case !opts.isRaw():
			t = p.inferred()
		}
		src = append(src, c)
		cols = append(cols, OutputColumn{Name: nameOr(key, names[c]), Type: t, Nullable: true})
	}
	if len(src) == 0 {
		return Written{}, apperr.Invalid("No columns selected")
	}
	extra := len(cols) - len(src)

	// Pass B: one stream feeds every area; each area writes its own part so rows stay in area order.
	var nullified, markerCounts counter
	var written int64
	parts := make([]*bufio.Writer, len(areas))
	parts[0] = bufio.NewWriterSize(out, 64<<10)
	var temps []*os.File
	defer func() {
		for _, f := range temps {
			_ = f.Close() // flushed and read back below; nothing left to lose
			_ = os.Remove(f.Name())
		}
	}()
	for i := 1; i < len(areas); i++ {
		f, err := os.CreateTemp(tempDir, "workbench-area-*.jsonl")
		if err != nil {
			return Written{}, fmt.Errorf("create area buffer: %w", err)
		}
		temps = append(temps, f)
		parts[i] = bufio.NewWriterSize(f, 64<<10)
	}
	writers, err := newReaders(areas, headerRows, opts, merges, func(i int) regionSink {
		w := parts[i]
		var line []byte
		return func(row int, cells []Cell, sectionLabel string, hasSection bool) (bool, error) {
			line = append(line[:0], '[')
			sep := func() {
				if len(line) > 1 {
					line = append(line, ',')
				}
			}
			if rowNumber {
				line = strconv.AppendInt(line, int64(row), 10)
			}
			if section {
				sep()
				if hasSection {
					line = appendJSONString(line, sectionLabel)
				} else {
					line = append(line, "null"...)
				}
			}
			for k, c := range src {
				col := cols[k+extra]
				cell := cells[c]
				v := col.Type.convert(cell)
				if v.isNull() && !cell.IsEmpty() && cell.Kind != KindError {
					if isMarker(cell) {
						markerCounts.add(col.Name, 1)
					} else {
						nullified.add(col.Name, 1)
					}
				}
				sep()
				line = v.appendJSON(line)
			}
			line = append(line, ']', '\n')
			if _, err := w.Write(line); err != nil {
				return false, fmt.Errorf("write rows: %w", err)
			}
			written++
			return true, nil
		}
	})
	if err != nil {
		return Written{}, err
	}
	if err := streamSheet(path, sheet, writers); err != nil {
		return Written{}, err
	}
	if err := parts[0].Flush(); err != nil {
		return Written{}, fmt.Errorf("write rows: %w", err)
	}
	for i, f := range temps {
		if err := parts[i+1].Flush(); err != nil {
			return Written{}, fmt.Errorf("write area buffer: %w", err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return Written{}, fmt.Errorf("rewind area buffer: %w", err)
		}
		if _, err := io.Copy(out, f); err != nil {
			return Written{}, fmt.Errorf("write rows: %w", err)
		}
	}
	return Written{Columns: cols, Rows: written, Nullified: nullified.counts(), Markers: markerCounts.counts()}, nil
}

var errStop = errors.New("every area has what it needs")

// streamSheet streams the sheet once through every reader, stopping when all of them are done.
func streamSheet(path string, sheet int, readers []*regionReader) error {
	expected := 1
	done := make([]bool, len(readers))
	err := forEachRow(path, sheet, func(rowNum int, hidden bool, cells []Cell) error {
		all := true
		for i, r := range readers {
			if done[i] {
				continue
			}
			ok, err := r.acceptGap(expected, rowNum)
			if err != nil {
				return err
			}
			if ok {
				if ok, err = r.accept(rowNum, hidden, cells); err != nil {
					return err
				}
			}
			if !ok {
				done[i] = true
			} else {
				all = false
			}
		}
		expected = rowNum + 1
		if all {
			return errStop
		}
		return nil
	})
	if errors.Is(err, errStop) {
		return nil
	}
	return err
}
