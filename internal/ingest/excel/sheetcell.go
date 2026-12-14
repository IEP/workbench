package excel

import (
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// cell reads one <c> element and interprets it. Formula cells are typed by their cached value's text,
// as written: a formula's boolean reads as a number and its error as text.
func (r *sheetReader) cell(se xml.StartElement, row0, col int) (Cell, error) {
	typ, ok := rawAttr(se, "t")
	if !ok {
		typ = "n"
	}
	style, _ := rawAttr(se, "s")
	var v, is string
	hasV, hasF, formula := false, false, false
	for {
		tok, err := r.dec.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return Cell{}, unreadable("%v", err)
		}
		if end, ok := tok.(xml.EndElement); ok && end.Name.Local == "c" {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "v":
			if v, err = r.text(); err != nil {
				return Cell{}, err
			}
			hasV = true
		case "f":
			ft, _ := rawAttr(start, "t")
			ref, hasRef := rawAttr(start, "ref")
			text, err := r.text()
			if err != nil {
				return Cell{}, err
			}
			hasF = true
			if ft == "array" && hasRef {
				if m, ok := parseMerge(ref); ok {
					r.arrays = append(r.arrays, m)
				}
			}
			// A shared formula's later cells carry no text of their own.
			if text != "" || (ft == "shared" && !hasRef) {
				formula = true
			}
		case "is":
			if is, err = r.text(); err != nil {
				return Cell{}, err
			}
		}
	}
	switch typ {
	case "inlineStr":
		if hasF {
			return r.formulaCell(is, style), nil
		}
		return stringCell(is), nil
	case "s":
		if !hasV || v == "" {
			return stringCell(""), nil
		}
		i, err := strconv.Atoi(v)
		if err != nil {
			return Cell{}, unreadable("Invalid shared string index: %s", v)
		}
		if r.wb.sst == nil {
			return Cell{}, unreadable("Shared string index %d exceeds shared string table size 0", i)
		}
		s, err := r.wb.sst.get(i)
		if err != nil {
			return Cell{}, err
		}
		return stringCell(s), nil
	}
	value := hasV && v != ""
	if !formula {
		formula = r.inArray(row0, col)
	}
	switch typ {
	case "n":
		var n decimal
		if value {
			var ok bool
			if n, ok = parseDecimal(v); !ok {
				return Cell{}, unreadable("Cannot parse number : %s", v)
			}
		}
		if formula {
			return r.formulaCell(v, style), nil
		}
		if !value {
			return emptyCell, nil
		}
		return r.numberOrTemporal(n, style), nil
	case "b":
		if value && v != "0" && v != "1" {
			return Cell{}, unreadable("Invalid boolean cell value: '%s'. Expecting '0' or '1'.", v)
		}
		if formula {
			return r.formulaCell(v, style), nil
		}
		return boolCell(v == "1"), nil
	case "e":
		if formula {
			return r.formulaCell(v, style), nil
		}
		return errorCell(v), nil
	case "str":
		return r.formulaCell(v, style), nil
	}
	return Cell{}, unreadable("Unknown cell type : %s", typ)
}

func (r *sheetReader) inArray(row0, col int) bool {
	for _, m := range r.arrays {
		if row0 >= m.FirstRow && row0 <= m.LastRow && col >= m.FirstCol && col <= m.LastCol {
			return true
		}
	}
	return false
}

// formulaCell is a formula's cached result, typed by its raw value.
func (r *sheetReader) formulaCell(raw, style string) Cell {
	if raw == "" {
		return emptyCell
	}
	if n, ok := parseDecimal(raw); ok {
		return r.numberOrTemporal(n, style)
	}
	return stringCell(raw)
}

func (r *sheetReader) numberOrTemporal(n decimal, style string) Cell {
	id, hasID, code := r.wb.format(style)
	kind := classifyFormat(id, hasID, code)
	if kind == notTemporal {
		return numberCell(n)
	}
	serial := n.float64()
	t, ok := excelToDateTime(serial, r.wb.date1904)
	if !ok {
		return numberCell(n)
	}
	switch kind {
	case dateOnly:
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
			return temporalCell(KindDate, t)
		}
		return temporalCell(KindDateTime, t)
	case timeOnly:
		if serial < 1 {
			return temporalCell(KindTime, t)
		}
		return temporalCell(KindDateTime, t)
	}
	return temporalCell(KindDateTime, t)
}

// excelToDateTime converts an Excel serial date (1900 system with the Lotus leap-year bug, or the 1904
// system), to whole seconds.
func excelToDateTime(serial float64, date1904 bool) (time.Time, bool) {
	if math.IsNaN(serial) || serial < 0 || serial > 2_958_465 { // beyond 9999-12-31
		return time.Time{}, false
	}
	days := math.Floor(serial)
	millis := int64(math.Floor((serial-days)*86_400_000 + 0.5))
	var base time.Time
	if date1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else {
		base = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
		if days >= 60 {
			days-- // Excel pretends 1900-02-29 existed
		}
	}
	t := base.AddDate(0, 0, int(days)).Add(time.Duration(millis) * time.Millisecond)
	return t.Truncate(time.Second), true
}

// text collects the character data inside the current element up to its end tag, leaving out phonetic
// <rPh> runs.
func (r *sheetReader) text() (string, error) {
	var b strings.Builder
	depth, rph := 0, 0
	for {
		tok, err := r.dec.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return "", unreadable("%v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "rPh" {
				rph++
			}
		case xml.EndElement:
			if depth == 0 {
				return b.String(), nil
			}
			depth--
			if t.Name.Local == "rPh" {
				rph = max(0, rph-1)
			}
		case xml.CharData:
			if rph == 0 {
				b.Write(t)
			}
		}
	}
}
