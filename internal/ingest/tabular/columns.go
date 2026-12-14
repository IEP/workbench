package tabular

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// Column is a source column as DuckDB inferred it (DESCRIBE's name and type).
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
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

// Plan is the target table's columns and the expressions filling them from the source columns.
type Plan struct {
	// One per target column, reading the source column (cast when the user changed its type) and
	// named after the target column.
	Exprs []string
	// The source columns whose type was changed: delimited text reads them as VARCHAR (Read's asText),
	// so a value the inferred type can't hold doesn't fail the import before TRY_CAST sees it.
	Retyped []string
}

// Select is the SELECT list of the plan.
func (p Plan) Select() string { return strings.Join(p.Exprs, ", ") }

// PlanColumns applies the choices to the source columns. A changed type must be one of TypeChoices(); values
// that don't convert are NULL. text says the source is delimited text read with Read (see Plan.Retyped).
func PlanColumns(source []Column, choices []Choice, text bool) (Plan, error) {
	byKey := make(map[string]Choice, len(choices))
	for _, c := range choices {
		byKey[c.Key] = c
	}
	var p Plan
	names := map[string]bool{}
	for _, col := range source {
		choice, chosen := byKey[col.Name]
		if chosen && !choice.Included() {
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
		expr := duck.Ident(col.Name)
		if wanted := strings.TrimSpace(choice.Type.String); chosen && wanted != "" && !sameType(wanted, col.Type) {
			i := slices.IndexFunc(TypeChoices(), func(t string) bool { return sameType(t, wanted) })
			if i < 0 {
				return Plan{}, apperr.Invalid("Unsupported column type '%s'", wanted)
			}
			typ := TypeChoices()[i]
			if text {
				// DuckDB pushes a cast of a CSV column into the reader, where TRY_CAST fails like CAST does;
				// concat keeps it out (and NULL stays NULL).
				expr = "CASE WHEN " + expr + " IS NULL THEN NULL ELSE TRY_CAST(concat(" + expr + ", '') AS " + typ + ") END"
			} else {
				expr = "TRY_CAST(" + expr + " AS " + typ + ")"
			}
			p.Retyped = append(p.Retyped, col.Name)
		}
		p.Exprs = append(p.Exprs, expr+" AS "+duck.Ident(name))
	}
	if len(p.Exprs) == 0 {
		return Plan{}, apperr.Invalid("No columns selected")
	}
	return p, nil
}

// sameType compares type names the way DuckDB spells them back (case and spaces aside).
func sameType(a, b string) bool {
	norm := func(s string) string { return strings.ToUpper(strings.ReplaceAll(s, " ", "")) }
	return norm(a) == norm(b)
}

// Read is the table function reading a file of format (csv | tsv | jsonl | parquet) at location, a
// local path or an s3:// URL. Text options apply to csv and tsv (unset ones are detected by DuckDB);
// the asText columns are read as VARCHAR. Delimited text reads strictly: a row that doesn't fit fails
// the query.
func Read(format, location string, text Text, asText []string) (string, error) {
	loc := duck.String(location)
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
		if len(asText) > 0 {
			types := make([]string, len(asText))
			for i, c := range asText {
				types[i] = duck.String(c) + ": 'VARCHAR'"
			}
			args = append(args, "types = {"+strings.Join(types, ", ")+"}")
		}
		return "read_csv(" + strings.Join(args, ", ") + ")", nil
	case "jsonl":
		return "read_json(" + loc + ", format = 'newline_delimited')", nil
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
