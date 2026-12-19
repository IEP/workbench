package query

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/workspace"
)

// checkTimeout bounds a check: it runs as people type, so a slow one is skipped rather than waited on.
const checkTimeout = 5 * time.Second

// Problem is what keeps a statement from running, found without running it, or (KindWarning) what
// runs but likely not as meant.
type Problem struct {
	// DuckDB's kind of error (Parser, Binder, Catalog…), Invalid / Forbidden for the workbench's own
	// refusals, or KindWarning.
	Kind    string
	Message string
	// Where it is in the SQL as written: 1-based line and column, and its length, in characters.
	// Unset when DuckDB doesn't say, or it is in text the SQL was compiled with (a cell it reads).
	Line, Column null.Int
	Length       int
}

// Check is what keeps sqlText from running for the caller, found by preparing it (parsed and bound:
// its tables, columns and functions resolved) in a read-only session; nothing runs. Empty when nothing
// does, or the check took too long. Placeholders need no values. source is the text as written when
// sqlText was compiled from it (a cell's SQL with the cells it reads), else sqlText: positions are in
// source.
func (s *Service) Check(ctx context.Context, access entities.WorkspaceAccess, sqlText, source string) ([]Problem, error) {
	if strings.TrimSpace(sqlText) == "" {
		return []Problem{}, nil
	}
	bound, spans := bind(sqlText)
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	err := s.engine.Validate(cctx, access.WorkspaceID(), workspace.SQLAccess(access), bound)
	if err == nil || (ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)) {
		return []Problem{}, nil
	}
	var de *duck.Error
	if errors.As(err, &de) {
		p := Problem{Kind: de.Kind, Message: de.Detail()}
		if start, end, ok := de.Location(bound); ok {
			p.locate(source, sqlText, origin(spans, start), origin(spans, end))
		}
		return []Problem{p}, nil
	}
	if ae, ok := apperr.As(err); ok && (ae.Kind == apperr.KindInvalid || ae.Kind == apperr.KindForbidden) {
		return []Problem{RefusalProblem(ae)}, nil
	}
	return nil, err
}

// RefusalProblem is a workbench refusal (Invalid or Forbidden) as a Problem with no position.
func RefusalProblem(e *apperr.Error) Problem {
	kind := "Invalid"
	if e.Kind == apperr.KindForbidden {
		kind = "Forbidden"
	}
	return Problem{Kind: kind, Message: e.Msg}
}

// KindWarning is a Problem's kind when the SQL runs but likely not as meant (a cell it can't read
// because a table has its name).
const KindWarning = "Warning"

// Warning is a KindWarning problem about bytes [start, end) of source; no position when start < 0.
func Warning(source, message string, start, end int) Problem {
	p := Problem{Kind: KindWarning, Message: message}
	if start >= 0 && start <= end && end <= len(source) {
		p.locate(source, source, start, end)
	}
	return p
}

// locate sets where bytes [start, end) of compiled are in source, when they are in it.
func (p *Problem) locate(source, compiled string, start, end int) {
	from, ok := within(source, compiled, start)
	if !ok {
		return
	}
	to, ok := within(source, compiled, end)
	if !ok || to < from {
		to = from
	}
	lineStart := strings.LastIndexByte(source[:from], '\n') + 1
	p.Line = null.IntFrom(int64(strings.Count(source[:from], "\n") + 1))
	p.Column = null.IntFrom(int64(utf8.RuneCountInString(source[lineStart:from]) + 1))
	p.Length = utf8.RuneCountInString(source[from:to])
}

// within is the byte offset in source of byte offset pos in compiled, which is source with text put
// before it, into it or around it (a cell's SQL with the cells it reads as CTEs); ok is false when pos
// is in that text.
func within(source, compiled string, pos int) (int, bool) {
	if pos < 0 || pos > len(compiled) {
		return 0, false
	}
	if source == compiled {
		return pos, true
	}
	// The same text at the start and at the end: before and after what was put into it.
	prefix := 0
	for prefix < len(source) && prefix < len(compiled) && source[prefix] == compiled[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(source)-prefix && source[len(source)-1-suffix] == compiled[len(compiled)-1-suffix] {
		suffix++
	}
	switch {
	case pos < prefix:
		return pos, true
	case pos >= len(compiled)-suffix:
		return pos - (len(compiled) - len(source)), true
	}
	// Put around it, as a subquery.
	core := duck.WithoutTerminator(source)
	if i := strings.LastIndex(compiled, core); i >= 0 && pos >= i && pos <= i+len(core) {
		return pos - i, true
	}
	return 0, false
}
