// Package tabular holds what every DuckDB-read import shares, whether the data is an uploaded file or
// a remote source: the options of delimited text, their detection, the table functions reading a file,
// the inferred columns and how the user's column choices turn into SQL.
package tabular

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
)

// Text is how delimited text (CSV, TSV) is read. Unset fields are detected or take their default.
type Text struct {
	// Lines to skip before the header (titles, notes).
	SkipRows null.Int `json:"skipRows"`
	// Whether the first (non-skipped) line holds column names (default true).
	HasHeader null.Bool `json:"hasHeader"`
	// CSV field separator, one character (default: detected among , ; tab |).
	Delimiter null.String `json:"delimiter"`
	// How the types of columns the schema doesn't declare are found: sample (default: DuckDB looks at the
	// first rows), full (the whole file, slower) or none (every such column is text). Also JSON lines.
	TypeDetection null.String `json:"typeDetection"`
	// Declared column types, in any form ParseSchema reads; unlisted and AUTO columns are detected.
	// Also JSON lines.
	Schema null.String `json:"schema"`
}

// Type detection modes (Text.TypeDetection).
const (
	DetectSample = "sample"
	DetectFull   = "full"
	DetectNone   = "none"
)

// Detection is TypeDetection, checked; unset is DetectSample.
func (t Text) Detection() (string, error) {
	switch m := strings.ToLower(strings.TrimSpace(t.TypeDetection.String)); m {
	case "", DetectSample:
		return DetectSample, nil
	case DetectFull, DetectNone:
		return m, nil
	}
	return "", apperr.Invalid("Type detection must be sample, full or none")
}

// ParsedSchema is Schema, parsed.
func (t Text) ParsedSchema() (Schema, error) { return ParseSchema(t.Schema.String) }

// WithReading is t with the delimiter, header and skipped lines of r (the detected ones, say).
func (t Text) WithReading(r Text) Text {
	t.SkipRows, t.HasHeader, t.Delimiter = r.SkipRows, r.HasHeader, r.Delimiter
	return t
}

// Skip is SkipRows, never negative.
func (t Text) Skip() int {
	if !t.SkipRows.Valid || t.SkipRows.Int64 < 0 {
		return 0
	}
	return int(t.SkipRows.Int64)
}

// Header is HasHeader, true unless set to false.
func (t Text) Header() bool { return !t.HasHeader.Valid || t.HasHeader.Bool }

// Resolved is text options with every field decided.
func Resolved(skip int, header bool, delimiter string) Text {
	return Text{SkipRows: null.IntFrom(int64(skip)), HasHeader: null.BoolFrom(header), Delimiter: null.StringFrom(delimiter)}
}

// RequireDelimiter refuses delimiters longer than one character.
func RequireDelimiter(d string) error {
	if utf8.RuneCountInString(d) != 1 {
		return apperr.Invalid("The delimiter must be one character")
	}
	return nil
}

// Lines splits text into lines (with or without \r), dropping trailing empty ones.
func Lines(text string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

var delimiters = []rune{',', ';', '\t', '|'}

// DetectDelimiter picks the candidate that appears a consistent, non-zero number of times on the most
// lines (comma when none does).
func DetectDelimiter(lines []string) string {
	best, bestScore := ',', 0
	for _, d := range delimiters {
		freq := map[int]int{}
		for _, l := range lines {
			if n := countOutsideQuotes(l, d); n > 0 {
				freq[n]++
			}
		}
		score := 0
		for _, c := range freq {
			score = max(score, c)
		}
		if score > bestScore {
			best, bestScore = d, score
		}
	}
	return string(best)
}

// DetectSkip finds title or note lines above a header: they have fewer fields, so it skips to the first
// line with the typical field count.
func DetectSkip(lines []string, d rune) int {
	freq := map[int]int{}
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			freq[countOutsideQuotes(l, d)]++
		}
	}
	counts := make([]int, 0, len(freq))
	for n := range freq {
		counts = append(counts, n)
	}
	slices.Sort(counts)
	typical, most := 0, 0
	for _, n := range counts {
		if n > 0 && freq[n] > most {
			typical, most = n, freq[n]
		}
	}
	if typical == 0 {
		return 0
	}
	for i, l := range lines {
		if countOutsideQuotes(l, d) == typical {
			return i
		}
	}
	return 0
}

func countOutsideQuotes(line string, d rune) int {
	n, quoted := 0, false
	for _, c := range line {
		switch {
		case c == '"':
			quoted = !quoted
		case c == d && !quoted:
			n++
		}
	}
	return n
}
