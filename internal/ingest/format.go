package ingest

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
)

// Format is a file format the workbench imports. Spreadsheets are read by the server; the rest are
// read by the workspace's DuckDB itself.
type Format string

// The formats, named by their usual file extension.
const (
	CSV     Format = "csv"
	TSV     Format = "tsv"
	JSONL   Format = "jsonl"
	Parquet Format = "parquet"
	XLSX    Format = "xlsx"
)

// Extension is the file extension staged files get.
func (f Format) Extension() string { return string(f) }

// IsText says whether the format is delimited text or JSON lines.
func (f Format) IsText() bool { return f == CSV || f == TSV || f == JSONL }

// ParseFormat reads a format name; empty is no format (detect it).
func ParseFormat(s string) (Format, error) {
	switch f := Format(strings.ToLower(strings.TrimSpace(s))); f {
	case "":
		return "", nil
	case CSV, TSV, JSONL, Parquet, XLSX:
		return f, nil
	}
	return "", apperr.Invalid("Unsupported format '%s': use csv, tsv, jsonl, parquet or xlsx", strings.TrimSpace(s))
}

// DetectFormat looks at the content first (Parquet and zip signatures), then the file name.
func DetectFormat(path, fileName string) (Format, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 4)
	if _, err := io.ReadFull(f, head); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", err
	}
	return detect(head, fileName), nil
}

// detect decides the format from the first four bytes (zero-padded when the file is shorter) and the
// file name.
func detect(head []byte, fileName string) Format {
	switch {
	case string(head) == "PAR1":
		return Parquet
	case head[0] == 'P' && head[1] == 'K':
		return XLSX
	case head[0] == 0xD0 && head[1] == 0xCF:
		return XLSX // legacy .xls: refused with a clear message later
	}
	n := strings.ToLower(fileName)
	switch {
	case strings.HasSuffix(n, ".tsv"), strings.HasSuffix(n, ".tab"):
		return TSV
	case strings.HasSuffix(n, ".jsonl"), strings.HasSuffix(n, ".ndjson"), strings.HasSuffix(n, ".json"):
		return JSONL
	}
	return CSV
}
