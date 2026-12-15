package excel

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
)

var (
	ole2Header = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
	zipHeader  = []byte{'P', 'K', 0x03, 0x04}
)

func checkSignature(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("open workbook: %w", err)
	}
	defer f.Close()
	head := make([]byte, 8)
	if _, err := io.ReadFull(f, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return apperr.Invalid("The file is too small to be a spreadsheet.")
		}
		return fmt.Errorf("read workbook: %w", err)
	}
	if bytes.Equal(head, ole2Header) {
		return apperr.Invalid("This is a legacy .xls file or a password-protected workbook. Save it as .xlsx (unprotected) and try again.")
	}
	if !bytes.HasPrefix(head, zipHeader) {
		return apperr.Invalid("This doesn't look like an .xlsx workbook.")
	}
	return nil
}

func checkWorkbook(file string, maxUncompressed int64) error {
	if err := checkSignature(file); err != nil {
		return err
	}
	invalid := apperr.Invalid("This doesn't look like a valid .xlsx workbook.")
	zr, err := zip.OpenReader(file)
	if err != nil {
		return invalid
	}
	defer func() { _ = zr.Close() }() // read only: closing can't lose anything
	remaining := maxUncompressed
	for _, f := range zr.File {
		n, err := inflatedSize(f, remaining+1)
		if err != nil {
			return invalid
		}
		if remaining -= n; remaining < 0 {
			return apperr.TooLarge("The workbook expands to more than %d MiB.", maxUncompressed>>20)
		}
	}
	return nil
}

// inflatedSize inflates a zip entry and counts the bytes it produces, stopping after limit.
func inflatedSize(f *zip.File, limit int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	return io.Copy(io.Discard, io.LimitReader(rc, limit))
}

// unreadable is the error for a workbook whose structure can't be read.
func unreadable(format string, args ...any) error {
	return apperr.Invalid("Could not read the workbook (%s).", fmt.Sprintf(format, args...))
}

const (
	mainContentType   = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"
	macroContentType  = "application/vnd.ms-excel.sheet.macroEnabled.main+xml"
	sharedStringsType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"
	stylesType        = "application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"
)

// workbook is an open .xlsx package: its sheet list, number formats and shared strings.
type workbook struct {
	zr       *zip.ReadCloser
	sheets   []SheetInfo
	sheetRel []string // relationship id per sheet
	parts    map[string]string
	date1904 bool
	// xfFormats is the numFmtId of each cell style (index = the cell's s attribute); numFmts maps custom
	// format ids to their format codes.
	xfFormats []string
	numFmts   map[string]string
	// xfTemporal is what each cell style renders numbers as, classified once from xfFormats.
	xfTemporal []temporal
	sst        *sharedStrings
}

func openWorkbook(file string) (*workbook, error) {
	if err := checkSignature(file); err != nil {
		return nil, err
	}
	zr, err := zip.OpenReader(file)
	if err != nil {
		return nil, unreadable("%v", err)
	}
	wb := &workbook{zr: zr, parts: map[string]string{}, numFmts: map[string]string{}}
	if err := wb.load(); err != nil {
		wb.close()
		return nil, err
	}
	return wb, nil
}

// close releases the package. It was only read, so there is no error worth reporting.
func (wb *workbook) close() {
	if wb.sst != nil {
		wb.sst.close()
	}
	_ = wb.zr.Close()
}

func (wb *workbook) load() error {
	workbookPart, sstPart, stylesPart := "/xl/workbook.xml", "", ""
	err := wb.scan("[Content_Types].xml", func(se xml.StartElement) error {
		if se.Name.Local != "Override" {
			return nil
		}
		name := attr(se, "PartName")
		switch attr(se, "ContentType") {
		case mainContentType, macroContentType:
			workbookPart = name
		case sharedStringsType:
			sstPart = name
		case stylesType:
			stylesPart = name
		}
		return nil
	})
	if err != nil {
		return err
	}
	dir, base := path.Split(strings.TrimPrefix(workbookPart, "/"))
	rels := map[string]string{}
	err = wb.scan(dir+"_rels/"+base+".rels", func(se xml.StartElement) error {
		if se.Name.Local == "Relationship" {
			target := attr(se, "Target")
			if strings.HasPrefix(target, "/") {
				rels[attr(se, "Id")] = target
			} else {
				rels[attr(se, "Id")] = dir + target
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	wb.parts = rels
	err = wb.scan(workbookPart, func(se xml.StartElement) error {
		switch se.Name.Local {
		case "workbookPr":
			v := attr(se, "date1904")
			wb.date1904 = v == "true" || v == "1"
		case "sheet":
			id := ""
			for _, a := range se.Attr {
				if a.Name.Local == "id" && a.Name.Space != "" { // r:id (relationships namespace)
					id = a.Value
				}
			}
			state := attr(se, "state")
			wb.sheets = append(wb.sheets, SheetInfo{
				Index:  len(wb.sheets),
				Name:   attr(se, "name"),
				Hidden: state == "hidden" || state == "veryHidden",
			})
			wb.sheetRel = append(wb.sheetRel, id)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if stylesPart != "" {
		inCellXfs := false
		err = wb.scanTokens(stylesPart, func(tok xml.Token) error {
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "cellXfs":
					inCellXfs = true
				case "xf":
					if inCellXfs {
						wb.xfFormats = append(wb.xfFormats, attr(t, "numFmtId"))
					}
				case "numFmt":
					wb.numFmts[attr(t, "numFmtId")] = attr(t, "formatCode")
				}
			case xml.EndElement:
				if t.Name.Local == "cellXfs" {
					inCellXfs = false
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		// Once per style, not per cell: classifying a format code parses it.
		wb.xfTemporal = make([]temporal, len(wb.xfFormats))
		for i := range wb.xfFormats {
			wb.xfTemporal[i] = classifyFormat(wb.format(i))
		}
	}
	if sstPart != "" {
		f := wb.entry(sstPart)
		if f == nil {
			return unreadable("%s not found", sstPart)
		}
		rc, err := f.Open()
		if err != nil {
			return unreadable("%v", err)
		}
		wb.sst = &sharedStrings{rc: rc, dec: xml.NewDecoder(rc)}
	}
	return nil
}

// entry finds a part by name: exactly, else ignoring case.
func (wb *workbook) entry(name string) *zip.File {
	name = strings.TrimPrefix(name, "/")
	for _, f := range wb.zr.File {
		if f.Name == name {
			return f
		}
	}
	for _, f := range wb.zr.File {
		if strings.EqualFold(f.Name, name) {
			return f
		}
	}
	return nil
}

// scan calls fn for every start element of a (small) part, with namespaces resolved.
func (wb *workbook) scan(name string, fn func(xml.StartElement) error) error {
	return wb.scanTokens(name, func(tok xml.Token) error {
		if se, ok := tok.(xml.StartElement); ok {
			return fn(se)
		}
		return nil
	})
}

// scanTokens calls fn for every token of a part, with namespaces resolved.
func (wb *workbook) scanTokens(name string, fn func(xml.Token) error) error {
	f := wb.entry(name)
	if f == nil {
		return unreadable("%s not found", strings.TrimPrefix(name, "/"))
	}
	rc, err := f.Open()
	if err != nil {
		return unreadable("%v", err)
	}
	defer rc.Close()
	d := xml.NewDecoder(rc)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return unreadable("%v", err)
		}
		if err := fn(tok); err != nil {
			return err
		}
	}
}

func attr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local && a.Name.Space == "" {
			return a.Value
		}
	}
	for _, a := range se.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// sheetPart is the zip entry of a sheet.
func (wb *workbook) sheetPart(index int) (*zip.File, error) {
	if index < 0 || index >= len(wb.sheets) {
		return nil, apperr.Invalid("No sheet number %d", index+1)
	}
	target, ok := wb.parts[wb.sheetRel[index]]
	if !ok {
		return nil, unreadable("Sheet#%d '%s' is missing an entry in workbook rels (for id: '%s')",
			index, wb.sheets[index].Name, wb.sheetRel[index])
	}
	f := wb.entry(target)
	if f == nil {
		return nil, unreadable("%s not found", strings.TrimPrefix(target, "/"))
	}
	return f, nil
}

// format is the number format of cell style s: its id (hasID false when unknown) and custom code.
func (wb *workbook) format(s int) (int, bool, string) {
	idText := wb.xfFormats[s]
	code := wb.numFmts[idText]
	id, err := strconv.Atoi(idText)
	return id, err == nil, code
}

// temporal is what a cell's style (its s attribute) renders numbers as.
func (wb *workbook) temporal(style string) temporal {
	if style == "" {
		return notTemporal
	}
	s, err := strconv.Atoi(style)
	if err != nil || s < 0 || s >= len(wb.xfTemporal) {
		return notTemporal
	}
	return wb.xfTemporal[s]
}

// sharedStrings reads the shared string table lazily, as far as the highest index asked for.
type sharedStrings struct {
	rc    io.ReadCloser
	dec   *xml.Decoder
	items []string
	done  bool
}

func (s *sharedStrings) close() { _ = s.rc.Close() }

func (s *sharedStrings) get(i int) (string, error) {
	if i < 0 {
		return "", unreadable("Invalid shared string index: %d", i)
	}
	for len(s.items) <= i {
		if s.done {
			return "", unreadable("Shared string index %d exceeds shared string table size %d", i, len(s.items))
		}
		if err := s.readItem(); err != nil {
			return "", err
		}
	}
	return s.items[i], nil
}

// readItem reads the next <si>: the text of its <t> elements (rich-text runs joined), without phonetic
// <rPh> runs.
func (s *sharedStrings) readItem() error {
	var b strings.Builder
	inItem, inText, rph := false, 0, 0
	for {
		tok, err := s.dec.RawToken()
		if errors.Is(err, io.EOF) {
			s.done = true
			return nil
		}
		if err != nil {
			return unreadable("%v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inItem = true
				b.Reset()
			case "rPh":
				rph++
			case "t":
				if inItem && rph == 0 {
					inText++
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				if inItem {
					s.items = append(s.items, b.String())
					return nil
				}
			case "rPh":
				rph = max(0, rph-1)
			case "t":
				inText = max(0, inText-1)
			}
		case xml.CharData:
			if inText > 0 && rph == 0 {
				b.Write(t)
			}
		}
	}
}
