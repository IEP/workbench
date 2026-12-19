// Package search finds where text appears in a workspace: notebook titles, cells, analyses, cubes,
// macro notes, and table and column names and notes.
package search

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
)

// Limits on what a search returns.
const (
	DefaultLimit = 50
	MaxLimit     = 200
	// minPhrase is the shortest phrase the trigram index can look up; shorter ones only narrow what
	// longer ones found.
	minPhrase = 3
	// snippetRunes caps a snippet: the matching line, cut around the match when longer.
	snippetRunes = 160
)

// Tables lists the workspace's tables with their columns and notes (analysis.Catalog).
type Tables interface {
	List(ctx context.Context, access entities.WorkspaceAccess) ([]analysis.Table, error)
}

// Service searches a workspace. Metadata kept in SQLite comes from its FTS5 index; table and column
// names come from the workspace's DuckDB catalog when asked, so they are never stale and need no index
// of their own.
type Service struct {
	index  domain.SearchIndex
	tables Tables
}

// NewService searches index and the catalog's tables.
func NewService(index domain.SearchIndex, catalog *analysis.Catalog) *Service {
	return &Service{index: index, tables: catalog}
}

// Search finds what in the workspace contains every phrase of query, case-insensitively and as a
// substring: words are separate phrases, and text in single or double quotes is one ('CO2 from Energy').
// Name matches come first, then the rest, best first. limit ≤ 0 means DefaultLimit; it is capped at
// MaxLimit. Any workspace member may search.
func (s *Service) Search(ctx context.Context, access entities.WorkspaceAccess, query string, limit int) ([]entities.SearchHit, error) {
	phrases := Phrases(query)
	if !slices.ContainsFunc(phrases, func(p string) bool { return utf8.RuneCountInString(p) >= minPhrase }) {
		return nil, apperr.Invalid("Search for at least %d characters", minPhrase)
	}
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	var long []string
	for _, p := range phrases {
		if utf8.RuneCountInString(p) >= minPhrase {
			long = append(long, p)
		}
	}
	// Short phrases are checked here, so fetch more for them to leave out.
	fetch := limit
	if len(long) < len(phrases) {
		fetch = min(limit*4, MaxLimit*4)
	}
	docs, err := s.index.Search(ctx, access.WorkspaceID(), long, fetch)
	if err != nil {
		return nil, err
	}
	var hits []entities.SearchHit
	for _, d := range docs {
		if !containsAll(d.Title+"\n"+d.Body, phrases) {
			continue
		}
		h := entities.SearchHit{
			Kind: d.Kind, ID: d.ID, Title: d.Title, NotebookID: d.NotebookID, NotebookTitle: d.NotebookTitle,
			CellPosition: d.CellPosition, CellKind: d.CellKind,
		}
		h.Snippet, h.Line = snippet(d.Body, phrases)
		if h.Kind == entities.SearchEntity {
			h.ID = 0 // named by its title
		}
		hits = append(hits, h)
	}
	tables, err := s.tables.List(ctx, access)
	if err != nil {
		return nil, err
	}
	for _, t := range tables {
		if containsAll(t.Name+"\n"+t.Description, phrases) {
			h := entities.SearchHit{Kind: entities.SearchTable, Title: t.Name, Table: t.Name}
			h.Snippet, h.Line = snippet(t.Description, phrases)
			hits = append(hits, h)
		}
		for _, c := range t.Columns {
			if containsAll(c.Name+"\n"+c.Description, phrases) {
				h := entities.SearchHit{Kind: entities.SearchColumn, Title: t.Name + "." + c.Name, Table: t.Name, Column: c.Name}
				h.Snippet, h.Line = snippet(c.Description, phrases)
				hits = append(hits, h)
			}
		}
	}
	// Stable: within each group, the index's ranking, then the catalog's order.
	slices.SortStableFunc(hits, func(a, b entities.SearchHit) int {
		return cmp.Compare(rank(a, phrases), rank(b, phrases))
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if hits == nil {
		hits = []entities.SearchHit{}
	}
	return hits, nil
}

// rank puts hits whose name holds a phrase first.
func rank(h entities.SearchHit, phrases []string) int {
	name := h.Title
	if h.Kind == entities.SearchColumn {
		name = h.Column
	}
	for _, p := range phrases {
		if indexFold(name, p) >= 0 {
			return 0
		}
	}
	return 1
}

// Phrases splits a query into the phrases a hit must all contain: quoted text ('…' or "…") is one
// phrase, anything else is split at spaces. Duplicates (ignoring case) and empty quotes are dropped.
func Phrases(query string) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !slices.ContainsFunc(out, func(q string) bool { return strings.EqualFold(p, q) }) {
			out = append(out, p)
		}
	}
	rest := strings.TrimSpace(query)
	for rest != "" {
		if q := rest[0]; q == '\'' || q == '"' {
			if end := strings.IndexByte(rest[1:], q); end >= 0 {
				add(rest[1 : end+1])
				rest = strings.TrimLeftFunc(rest[end+2:], unicode.IsSpace)
				continue
			}
		}
		end := strings.IndexFunc(rest, unicode.IsSpace)
		if end < 0 {
			end = len(rest)
		}
		add(rest[:end])
		rest = strings.TrimLeftFunc(rest[end:], unicode.IsSpace)
	}
	return out
}

func containsAll(text string, phrases []string) bool {
	for _, p := range phrases {
		if indexFold(text, p) < 0 {
			return false
		}
	}
	return true
}

// indexFold is the byte offset of the first case-insensitive occurrence of sub in s, or -1.
func indexFold(s, sub string) int {
	n := utf8.RuneCountInString(sub)
	for i := range s {
		j, k := i, 0
		for k < n && j < len(s) {
			_, size := utf8.DecodeRuneInString(s[j:])
			j += size
			k++
		}
		if k == n && strings.EqualFold(s[i:j], sub) {
			return i
		}
	}
	return -1
}

// snippet is the line of text holding the earliest match of a phrase, trimmed and cut around the match
// when long, with its 1-based number; "" and 0 when no phrase is in text.
func snippet(text string, phrases []string) (string, int) {
	at := -1
	for _, p := range phrases {
		if i := indexFold(text, p); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	if at < 0 {
		return "", 0
	}
	start := strings.LastIndexByte(text[:at], '\n') + 1
	end := len(text)
	if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
		end = at + i
	}
	line := []rune(text[start:end])
	pos := utf8.RuneCountInString(text[start:at])
	from, to := 0, len(line)
	if len(line) > snippetRunes {
		from = max(0, pos-snippetRunes/3)
		to = min(len(line), from+snippetRunes)
		from = max(0, to-snippetRunes)
	}
	out := strings.TrimSpace(string(line[from:to]))
	if from > 0 {
		out = "…" + out
	}
	if to < len(line) {
		out += "…"
	}
	return out, strings.Count(text[:at], "\n") + 1
}
