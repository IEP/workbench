package ingest

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/tabular"
)

const previewRows = 50

// CSV, TSV, JSON lines and Parquet files are read by the workspace's DuckDB itself (read_csv, read_json,
// read_parquet) from the staged file: the server only decides the text options and the column plan.

// inferred is a file's resolved options, columns (as imported: declared types applied) and first rows
// (converted to those types).
type inferred struct {
	options Options
	columns []tabular.Column
	rows    [][]null.String
	notes   []string
	// partial is set when the file has more rows than the preview shows.
	partial bool
}

// inferFile infers the columns and reads the first rows, resolving the delimiter and title lines when
// they weren't given.
func inferFile(ctx context.Context, ses *duck.Session, path string, f Format, opts Options) (inferred, error) {
	opts, notes, err := resolveText(path, f, opts)
	if err != nil {
		return inferred{}, err
	}
	read, typed := fileReader(path, f), tabular.Typed(string(f))
	unreadable := "DuckDB could not read this " + strings.ToUpper(string(f)) + " file: "
	cols, err := tabular.Infer(ctx, ses, read, opts.Text(), typed)
	if err != nil {
		return inferred{}, tabular.SourceError(err, unreadable, hidePath(path))
	}
	plan, err := tabular.PlanColumns(cols, nil, typed)
	if err != nil {
		return inferred{}, err
	}
	query, err := plan.Query(read, opts.Text(), cols)
	if err != nil {
		return inferred{}, err
	}
	rows, more, err := tabular.Sample(ctx, ses, "("+query+")", plan.Columns, previewRows)
	if err != nil {
		if tabular.IsSchemaMisfit(err) {
			return inferred{}, tabular.SourceError(err, "The data doesn't fit the schema: ", hidePath(path))
		}
		return inferred{}, tabular.SourceError(err, unreadable, hidePath(path))
	}
	return inferred{options: opts, columns: cols, rows: rows, notes: notes, partial: more}, nil
}

// fileReader reads the staged file of format f.
func fileReader(path string, f Format) tabular.ReadFunc {
	return func(text tabular.Text, detected []tabular.Column, asText []string) (string, error) {
		return tabular.Read(string(f), path, text, detected, asText)
	}
}

// loadFile creates table from the file, read as inferred. Columns keep their type (declared or
// detected) unless the user picked another; values that don't convert to a type other than the
// detected one are NULL, and a later row that doesn't fit a detected type fails the import. Excluded
// columns are read as text, so they never fail it. Returns the columns converted.
func loadFile(ctx context.Context, ses *duck.Session, path string, f Format, in inferred, choices []tabular.Choice, table string) ([]string, error) {
	typed := tabular.Typed(string(f))
	plan, err := tabular.PlanColumns(in.columns, choices, typed)
	if err != nil {
		return nil, err
	}
	query, err := plan.Query(fileReader(path, f), in.options.Text(), in.columns)
	if err != nil {
		return nil, err
	}
	if _, err := ses.Exec(ctx, "CREATE TABLE "+duck.Ident(table)+" AS "+query); err != nil {
		var de *duck.Error
		if errors.As(err, &de) && typed && (de.Kind == "Conversion" || f == JSONL && strings.Contains(de.Message, "JSON transform error")) {
			return nil, apperr.Invalid("Import failed: %s — a later row doesn't fit the type detected from the start of the file; "+
				"set that column's type in the schema (VARCHAR takes any value), or detect types from the whole file.",
				hidePath(path)(de.FirstLine()))
		}
		return nil, tabular.SourceError(err, "Import failed: ", hidePath(path))
	}
	return plan.Converted, nil
}

// hidePath keeps the server's directories out of DuckDB's messages about a staged file.
func hidePath(path string) func(string) string {
	return func(msg string) string { return strings.ReplaceAll(msg, path, "the file") }
}

// resolveText decides the delimiter and title lines of CSV and TSV files from their first lines.
func resolveText(path string, f Format, opts Options) (Options, []string, error) {
	if f != CSV && f != TSV {
		return opts, nil, nil
	}
	lines, err := firstLines(path, 60)
	if err != nil {
		return opts, nil, err
	}
	t := opts.Text()
	d := "\t"
	if f == CSV {
		d = t.Delimiter.String
		if d == "" {
			d = tabular.DetectDelimiter(lines)
		}
	}
	if err := tabular.RequireDelimiter(d); err != nil {
		return opts, nil, err
	}
	var notes []string
	skip := t.Skip()
	if !t.SkipRows.Valid {
		skip = tabular.DetectSkip(lines, []rune(d)[0])
		if skip > 0 {
			plural := ""
			if skip > 1 {
				plural = "s"
			}
			notes = append(notes, "Skipped "+strconv.Itoa(skip)+" line"+plural+" above the header")
		}
	}
	return opts.WithText(t.WithReading(tabular.Resolved(skip, t.Header(), d))), notes, nil
}

// firstLines reads up to n lines from the first 64 KiB, leaving out a last line that was likely cut.
func firstLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil, err
	}
	text := string(buf)
	lines := tabular.Lines(text)
	if !strings.HasSuffix(text, "\n") && len(lines) > 1 {
		lines = lines[:len(lines)-1]
	}
	return lines[:min(n, len(lines))], nil
}
