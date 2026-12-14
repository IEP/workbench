package tabular

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/duck"
)

// TypeChoices are the types offered in a preview besides the inferred one. Only these (or the inferred
// type) reach SQL. Each call returns a fresh slice.
func TypeChoices() []string {
	return []string{"VARCHAR", "BIGINT", "DOUBLE", "DECIMAL(38,10)", "BOOLEAN", "DATE", "TIMESTAMP"}
}

// Column is a source column: its name, the type it is imported as, and the type the reader detects
// (DESCRIBE's) when the two differ.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// The reader's own type; empty means Type.
	Detected string `json:"detected,omitempty"`
	// Type is declared by a schema: a value that doesn't fit it fails the import (a type chosen per
	// column makes it NULL instead).
	Declared bool `json:"declared,omitempty"`
}

func (c Column) detected() string {
	if c.Detected != "" {
		return c.Detected
	}
	return c.Type
}

// Choice is the user's decision for one preview column. Unset fields keep what was detected.
type Choice struct {
	// The preview column's key.
	Key     string      `json:"key"`
	Name    null.String `json:"name"`
	Type    null.String `json:"type"`
	Include null.Bool   `json:"include"`
}

// Included is Include, true unless set to false.
func (c Choice) Included() bool { return !c.Include.Valid || c.Include.Bool }

// Typed says whether a format takes a schema and type detection options: delimited text and JSON lines,
// which DuckDB reads by guessing types (Parquet and databases carry theirs).
func Typed(format string) bool { return format == "csv" || format == "tsv" || format == "jsonl" }

// ReadFunc is the table function reading a source with text options; detected is the source's columns
// as the reader infers them (JSON lines needs them to read some as text), asText the columns to read
// as VARCHAR.
type ReadFunc func(text Text, detected []Column, asText []string) (string, error)

// Infer is the source's columns as imported: described with the text options' type detection, then
// (typed formats) every column text under detection none and the schema's declared types applied.
// Errors from the source come back as they are (wrap them with SourceError).
func Infer(ctx context.Context, q Querier, read ReadFunc, text Text, typed bool) ([]Column, error) {
	from, err := read(text, nil, nil)
	if err != nil {
		return nil, err
	}
	cols, err := Describe(ctx, q, from)
	if err != nil || !typed {
		return cols, err
	}
	mode, err := text.Detection()
	if err != nil {
		return nil, err
	}
	schema, err := text.ParsedSchema()
	if err != nil {
		return nil, err
	}
	if mode == DetectNone {
		for i := range cols {
			cols[i].Detected, cols[i].Type = cols[i].Type, "VARCHAR"
		}
	}
	return schema.Apply(cols)
}

// Plan is the target table's columns and the expressions filling them from the source columns.
type Plan struct {
	// One per target column, reading the source column (cast when its import type isn't the detected
	// one) and named after the target column.
	Exprs []string
	// The target columns, with their types.
	Columns []Column
	// Source columns typed sources read as VARCHAR (ReadFunc's asText): the converted ones, so a value
	// the detected type can't hold doesn't fail the import before TRY_CAST sees it, and the excluded
	// ones, which then can't fail it at all.
	AsText []string
	// The source columns converted to a type chosen per column: values that don't convert are NULL.
	// (A schema's declared types fail the query instead.)
	Converted []string
}

// Select is the SELECT list of the plan.
func (p Plan) Select() string { return strings.Join(p.Exprs, ", ") }

// Query is the plan's SELECT reading the source with read: the columns as planned.
func (p Plan) Query(read ReadFunc, text Text, source []Column) (string, error) {
	from, err := read(text, source, p.AsText)
	if err != nil {
		return "", err
	}
	return "SELECT " + p.Select() + " FROM " + from, nil
}

// PlanColumns applies the choices to the source columns (as Infer gives them). A chosen type must be
// one of TypeChoices(), a DECIMAL(p,s) or the column's own; values that don't convert are NULL. typed
// says the source is read with Read in a Typed format (see Plan.AsText).
func PlanColumns(source []Column, choices []Choice, typed bool) (Plan, error) {
	byKey := make(map[string]Choice, len(choices))
	for _, c := range choices {
		byKey[c.Key] = c
	}
	var p Plan
	names := map[string]bool{}
	for _, col := range source {
		choice, chosen := byKey[col.Name]
		if chosen && !choice.Included() {
			if typed {
				p.AsText = append(p.AsText, col.Name)
			}
			continue
		}
		name := col.Name
		if chosen && strings.TrimSpace(choice.Name.String) != "" {
			name = strings.TrimSpace(choice.Name.String)
		}
		lower := strings.ToLower(name)
		if names[lower] {
			return Plan{}, apperr.Invalid("Duplicate column name '%s'", name)
		}
		names[lower] = true
		target, detected, strict := col.Type, col.detected(), col.Declared
		if wanted := strings.TrimSpace(choice.Type.String); chosen && wanted != "" && !sameType(wanted, col.Type) {
			strict = false
			if sameType(wanted, detected) {
				target = detected
			} else if t, ok := importType(wanted); ok {
				target = t
			} else {
				return Plan{}, apperr.Invalid("Unsupported column type '%s'", wanted)
			}
		}
		expr := duck.Ident(col.Name)
		// The detected type is read as is (the reader fails on a value that doesn't fit it); any other is
		// converted from the column read as text.
		if !sameType(target, detected) {
			if _, ok := importType(target); !ok {
				return Plan{}, apperr.Invalid("Unsupported column type '%s'", target)
			}
			if typed {
				p.AsText = append(p.AsText, col.Name)
			}
			switch {
			case typed && target == "VARCHAR":
				// Read as text already.
			case strict:
				expr = checkedCast(col.Name, expr, target, typed)
			case typed:
				// DuckDB pushes a cast of a CSV column into the reader, where TRY_CAST fails like CAST does;
				// concat keeps it out (and NULL stays NULL).
				expr = "CASE WHEN " + expr + " IS NULL THEN NULL ELSE TRY_CAST(concat(" + expr + ", '') AS " + target + ") END"
			default:
				expr = "TRY_CAST(" + expr + " AS " + target + ")"
			}
			if !strict && target != "VARCHAR" {
				p.Converted = append(p.Converted, col.Name)
			}
		}
		p.Exprs = append(p.Exprs, expr+" AS "+duck.Ident(name))
		p.Columns = append(p.Columns, Column{Name: name, Type: target})
	}
	if len(p.Exprs) == 0 {
		return Plan{}, apperr.Invalid("No columns selected")
	}
	return p, nil
}

// schemaMisfit ends the message of checkedCast's error.
const schemaMisfit = "(the type the schema declares)"

// IsSchemaMisfit says whether err is a value that doesn't fit a schema's declared type (checkedCast).
func IsSchemaMisfit(err error) bool {
	var de *duck.Error
	return errors.As(err, &de) && strings.Contains(de.Message, schemaMisfit)
}

// checkedCast converts expr to typ, failing the query on a value that doesn't fit with a message naming
// the column and the value; blank text is NULL. typed: expr is read as text (see PlanColumns).
func checkedCast(column, expr, typ string, typed bool) string {
	v := expr
	if typed {
		v = "concat(" + expr + ", '')"
	}
	cast := "TRY_CAST(" + v + " AS " + typ + ")"
	msg := "concat(" + duck.String("Column '"+column+"': the value '") + ", left(" + v + "::VARCHAR, 80), " +
		duck.String("' isn't a valid "+typ+" "+schemaMisfit) + ")"
	return "CASE WHEN " + expr + " IS NULL OR trim(" + v + "::VARCHAR) = '' THEN NULL WHEN " + cast + " IS NULL THEN error(" + msg +
		") ELSE " + cast + " END"
}

// sameType compares type names the way DuckDB spells them back (case and spaces aside).
func sameType(a, b string) bool {
	norm := func(s string) string { return strings.ToUpper(strings.ReplaceAll(s, " ", "")) }
	return norm(a) == norm(b)
}

// Read is the table function reading a file of format (csv | tsv | jsonl | parquet) at location, a
// local path or an s3:// URL. Text options apply to csv and tsv (unset ones are detected by DuckDB),
// type detection to them and jsonl; the asText columns are read as VARCHAR (jsonl: detected, the
// columns as described, is then required). Delimited text reads strictly: a row that doesn't fit fails
// the query.
func Read(format, location string, text Text, detected []Column, asText []string) (string, error) {
	loc := duck.String(location)
	mode := DetectSample
	if Typed(format) {
		var err error
		if mode, err = text.Detection(); err != nil {
			return "", err
		}
	}
	switch format {
	case "csv", "tsv":
		args := []string{loc, "auto_detect = true", "header = " + strconv.FormatBool(text.Header())}
		d := text.Delimiter.String
		if format == "tsv" {
			d = "\t"
		}
		if d != "" {
			if err := RequireDelimiter(d); err != nil {
				return "", err
			}
			args = append(args, "delim = "+duck.String(d))
		}
		if text.SkipRows.Valid {
			args = append(args, "skip = "+strconv.Itoa(text.Skip()))
		}
		if mode == DetectFull {
			args = append(args, "sample_size = -1")
		}
		if len(asText) > 0 {
			types := make([]string, len(asText))
			for i, c := range asText {
				types[i] = duck.String(c) + ": 'VARCHAR'"
			}
			args = append(args, "types = {"+strings.Join(types, ", ")+"}")
		}
		return "read_csv(" + strings.Join(args, ", ") + ")", nil
	case "jsonl":
		args := []string{loc, "format = 'newline_delimited'"}
		if mode == DetectFull {
			args = append(args, "sample_size = -1")
		}
		if len(asText) > 0 {
			// read_json takes every column's type or none.
			if len(detected) == 0 {
				return "", errors.New("reading JSON columns as text needs the detected columns")
			}
			text := make(map[string]bool, len(asText))
			for _, c := range asText {
				text[c] = true
			}
			cols := make([]string, len(detected))
			for i, c := range detected {
				t := c.detected()
				if text[c.Name] {
					t = "VARCHAR"
				}
				cols[i] = duck.String(c.Name) + ": " + duck.String(t)
			}
			args = append(args, "columns = {"+strings.Join(cols, ", ")+"}")
		}
		return "read_json(" + strings.Join(args, ", ") + ")", nil
	case "parquet":
		return "read_parquet(" + loc + ")", nil
	}
	return "", apperr.Invalid("Unsupported format '%s'", format)
}

// Querier runs server-built SQL: a workspace session or a fetcher.
type Querier interface {
	Query(ctx context.Context, sqlText string, args ...any) (*sql.Rows, error)
}

// Describe is the columns of SELECT * FROM from.
func Describe(ctx context.Context, q Querier, from string) ([]Column, error) {
	rows, err := q.Query(ctx, "DESCRIBE SELECT * FROM "+from)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []Column
	for rows.Next() {
		var c Column
		var nullable, key, def, extra any
		if err := rows.Scan(&c.Name, &c.Type, &nullable, &key, &def, &extra); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// Sample reads up to limit rows of SELECT * FROM from as text cells (see ParseRow), and says whether
// there were more.
func Sample(ctx context.Context, q Querier, from string, cols []Column, limit int) ([][]null.String, bool, error) {
	if len(cols) == 0 {
		return nil, false, nil
	}
	aliases := make([]string, len(cols))
	values := make([]string, len(cols))
	for i, c := range cols {
		aliases[i] = "c" + strconv.Itoa(i)
		values[i] = jsonValue("q."+aliases[i], c.Type)
	}
	// Columns are renamed positionally, so any source name works.
	sqlText := "SELECT json_array(" + strings.Join(values, ", ") + ")::VARCHAR FROM (SELECT * FROM " + from + ") AS q(" +
		strings.Join(aliases, ", ") + ") LIMIT " + strconv.Itoa(limit+1)
	rows, err := q.Query(ctx, sqlText)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]null.String
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, false, err
		}
		row, err := ParseRow(line)
		if err != nil {
			return nil, false, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// jsonValue is a column as a JSON value: non-finite floats as strings (JSON has no NaN).
func jsonValue(col, typ string) string {
	switch strings.ToUpper(typ) {
	case "DOUBLE", "FLOAT":
		return "CASE WHEN isfinite(" + col + ") THEN to_json(" + col + ") ELSE to_json(" + col + "::VARCHAR) END"
	}
	return col
}

// ParseRow reads one JSON array as text cells: strings unquoted, numbers and booleans as written,
// arrays and objects as compact JSON, null unset.
func ParseRow(line string) ([]null.String, error) {
	var values []json.RawMessage
	if err := json.Unmarshal([]byte(line), &values); err != nil {
		return nil, fmt.Errorf("read preview row: %w", err)
	}
	row := make([]null.String, len(values))
	for i, v := range values {
		switch {
		case string(v) == "null":
		case len(v) > 0 && v[0] == '"':
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return nil, fmt.Errorf("read preview row: %w", err)
			}
			row[i] = null.StringFrom(s)
		case len(v) > 0 && (v[0] == '[' || v[0] == '{'):
			var b bytes.Buffer
			if err := json.Compact(&b, v); err != nil {
				return nil, fmt.Errorf("read preview row: %w", err)
			}
			row[i] = null.StringFrom(b.String())
		default:
			row[i] = null.StringFrom(string(v))
		}
	}
	return row, nil
}

// SourceError turns DuckDB's refusal to read a source into a message for the user (its first line,
// after redact); other errors pass.
func SourceError(err error, prefix string, redact func(string) string) error {
	var de *duck.Error
	if !errors.As(err, &de) {
		return err
	}
	msg := de.FirstLine()
	if redact != nil {
		msg = redact(msg)
	}
	return apperr.Invalid("%s%s", prefix, msg)
}
