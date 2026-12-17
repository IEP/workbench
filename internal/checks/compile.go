package checks

import (
	"fmt"
	"slices"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
)

const (
	maxValues       = 200
	maxColumns      = 16
	maxSQLBytes     = 64 << 10
	maxAgeMinutes   = 366 * 24 * 60
	maxNameBytes    = 255
	defaultSeverity = entities.SeverityError
)

var errParams = apperr.Invalid("A check's SQL can't take parameters: nothing would fill them in")

// normalize validates a check's definition and returns it cleaned up: each kind keeps only its own
// parameters.
func normalize(c entities.DataCheck) (entities.DataCheck, error) {
	c.Table = strings.TrimSpace(c.Table)
	if c.Table == "" {
		return c, apperr.Invalid("table is required")
	}
	switch c.Severity {
	case "":
		c.Severity = defaultSeverity
	case entities.SeverityError, entities.SeverityWarn:
	default:
		return c, apperr.Invalid("severity is error or warn")
	}
	p := c.Params
	cols := make([]string, 0, len(p.Columns))
	for _, col := range p.Columns {
		col = strings.TrimSpace(col)
		if col == "" || len(col) > maxNameBytes {
			return c, apperr.Invalid("Column names can't be empty or longer than %d bytes", maxNameBytes)
		}
		if !slices.Contains(cols, col) {
			cols = append(cols, col)
		}
	}
	out := entities.CheckParams{}
	oneColumn := func() error {
		if len(cols) != 1 {
			return apperr.Invalid("A %s check takes one column", c.Kind)
		}
		out.Columns = cols
		return nil
	}
	switch c.Kind {
	case entities.CheckNotNull:
		if err := oneColumn(); err != nil {
			return c, err
		}
	case entities.CheckUnique:
		if len(cols) == 0 || len(cols) > maxColumns {
			return c, apperr.Invalid("A unique check takes 1 to %d columns", maxColumns)
		}
		out.Columns = cols
	case entities.CheckAcceptedValues:
		if err := oneColumn(); err != nil {
			return c, err
		}
		if len(p.Values) == 0 || len(p.Values) > maxValues {
			return c, apperr.Invalid("List 1 to %d accepted values", maxValues)
		}
		out.Values = p.Values
	case entities.CheckRowCount:
		if !p.MinRows.Valid && !p.MaxRows.Valid {
			return c, apperr.Invalid("A row_count check needs a minimum, a maximum or both")
		}
		if (p.MinRows.Valid && p.MinRows.Int64 < 0) || (p.MaxRows.Valid && p.MaxRows.Int64 < 0) {
			return c, apperr.Invalid("Row counts can't be negative")
		}
		if p.MinRows.Valid && p.MaxRows.Valid && p.MinRows.Int64 > p.MaxRows.Int64 {
			return c, apperr.Invalid("The minimum is above the maximum")
		}
		out.MinRows, out.MaxRows = p.MinRows, p.MaxRows
	case entities.CheckFreshness:
		if len(cols) > 1 {
			return c, apperr.Invalid("A freshness check takes at most one timestamp column")
		}
		if !p.MaxAgeMinutes.Valid || p.MaxAgeMinutes.Int64 < 1 || p.MaxAgeMinutes.Int64 > maxAgeMinutes {
			return c, apperr.Invalid("A freshness check needs a maximum age of 1 to %d minutes", maxAgeMinutes)
		}
		out.Columns, out.MaxAgeMinutes = cols, p.MaxAgeMinutes
	case entities.CheckSQL:
		sql := strings.TrimSpace(duck.WithoutTerminator(p.SQL))
		if sql == "" {
			return c, apperr.Invalid("A sql check needs a SELECT returning the failing rows")
		}
		if len(sql) > maxSQLBytes {
			return c, apperr.TooLarge("The check's SQL is longer than %d KiB", maxSQLBytes>>10)
		}
		if len(query.Placeholders(sql)) > 0 {
			return c, errParams
		}
		out.SQL = sql
	default:
		return c, apperr.Invalid("Unknown check kind %q: not_null, unique, accepted_values, row_count, freshness or sql", c.Kind)
	}
	c.Params = out
	return c, nil
}

// failingRows is the SELECT returning the rows a row-level check fails on; ok false for the kinds
// measured otherwise (row_count, freshness).
func failingRows(c entities.DataCheck) (sql string, ok bool) {
	t := duck.Ident(c.Table)
	p := c.Params
	switch c.Kind {
	case entities.CheckNotNull:
		return fmt.Sprintf("SELECT * FROM %s WHERE %s IS NULL", t, duck.Ident(p.Columns[0])), true
	case entities.CheckUnique:
		cols := make([]string, len(p.Columns))
		notNull := make([]string, len(p.Columns))
		for i, col := range p.Columns {
			cols[i] = duck.Ident(col)
			notNull[i] = cols[i] + " IS NOT NULL"
		}
		list := strings.Join(cols, ", ")
		return fmt.Sprintf("SELECT %s, count(*) AS duplicates FROM %s WHERE %s GROUP BY %s HAVING count(*) > 1",
			list, t, strings.Join(notNull, " AND "), list), true
	case entities.CheckAcceptedValues:
		vals := make([]string, len(p.Values))
		for i, v := range p.Values {
			vals[i] = duck.String(v)
		}
		col := duck.Ident(p.Columns[0])
		return fmt.Sprintf("SELECT * FROM %s WHERE %s IS NOT NULL AND CAST(%s AS VARCHAR) NOT IN (%s)",
			t, col, col, strings.Join(vals, ", ")), true
	case entities.CheckSQL:
		return p.SQL, true
	}
	return "", false
}

// probe is a query that reads what the check reads, for checking the definition without running it.
func probe(c entities.DataCheck) string {
	if sql, ok := failingRows(c); ok {
		return "SELECT count(*) FROM " + duck.Subquery(sql)
	}
	if c.Kind == entities.CheckFreshness && len(c.Params.Columns) == 1 {
		return freshnessSQL(c)
	}
	return "SELECT count(*) FROM " + duck.Ident(c.Table)
}

func freshnessSQL(c entities.DataCheck) string {
	return fmt.Sprintf("SELECT CAST(max(%s) AS TIMESTAMP) FROM %s", duck.Ident(c.Params.Columns[0]), duck.Ident(c.Table))
}

// Describe says what a check asserts, in a few words.
func Describe(c entities.DataCheck) string {
	p := c.Params
	first := func() string {
		if len(p.Columns) > 0 {
			return p.Columns[0]
		}
		return "?"
	}
	switch c.Kind {
	case entities.CheckNotNull:
		return first() + " is never null"
	case entities.CheckUnique:
		if len(p.Columns) == 1 {
			return first() + " is unique"
		}
		return "(" + strings.Join(p.Columns, ", ") + ") is unique"
	case entities.CheckAcceptedValues:
		vals := p.Values
		more := ""
		if len(vals) > 5 {
			vals, more = vals[:5], fmt.Sprintf(", … %d more", len(p.Values)-5)
		}
		return first() + " is one of " + strings.Join(vals, ", ") + more
	case entities.CheckRowCount:
		switch {
		case p.MinRows.Valid && p.MaxRows.Valid:
			return fmt.Sprintf("%d to %s", p.MinRows.Int64, rows(p.MaxRows.Int64))
		case p.MinRows.Valid:
			return "at least " + rows(p.MinRows.Int64)
		}
		return "at most " + rows(p.MaxRows.Int64)
	case entities.CheckFreshness:
		age := minutes(p.MaxAgeMinutes)
		if len(p.Columns) == 1 {
			return "latest " + first() + " within " + age
		}
		return "refreshed within " + age
	case entities.CheckSQL:
		return "custom SQL returns no rows"
	}
	return string(c.Kind)
}

func rows(n int64) string {
	if n == 1 {
		return "1 row"
	}
	return fmt.Sprintf("%d rows", n)
}

// minutes is a whole number of minutes the way a person writes it: 90m, 2h, 3d.
func minutes(n null.Int) string {
	m := n.Int64
	switch {
	case m%(24*60) == 0:
		return fmt.Sprintf("%dd", m/(24*60))
	case m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	}
	return fmt.Sprintf("%dm", m)
}
