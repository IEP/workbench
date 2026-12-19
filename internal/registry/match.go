package registry

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/workspace"
)

// MaxMatchValues bounds the distinct names a match report reads.
const MaxMatchValues = 20_000

// Suggestion is an entity an unmatched name may be.
type Suggestion struct {
	Code string
	Name string
	// What it was found by: "spelling" (the same letters once case, accents, spaces and punctuation are
	// ignored) or "typo" (one or two letters apart).
	By string
}

// Unmatched is a name the registry doesn't know, with how many rows carry it.
type Unmatched struct {
	Name        string
	Rows        int64
	Suggestions []Suggestion
}

// Report is how the distinct names of a table's column match the registry.
type Report struct {
	Table, Column string
	// Distinct names, and how many resolve to a code.
	Names, Matched int64
	Unmatched      []Unmatched
	// Set when the column had more distinct names than were read.
	Truncated bool
	// Aliases added (with add): each unmatched name with exactly one suggestion.
	Added []entities.EntityAlias
}

// Match reports the distinct names of table.column the registry doesn't resolve, as a panel over the
// table would (aliases for any source, or for this table), with near-miss suggestions. With add (editors
// only), each name with exactly one suggestion becomes an alias of it, for any source.
func (s *Service) Match(ctx context.Context, access entities.WorkspaceAccess, table, column string, add bool) (Report, error) {
	if add {
		if err := requireEditor(access); err != nil {
			return Report{}, err
		}
	}
	t, err := s.catalog.Describe(ctx, access, strings.TrimSpace(table))
	if err != nil {
		return Report{}, err
	}
	if t.Engine == analysis.EngineMacro {
		return Report{}, apperr.Invalid("'%s' is a table macro; match a table or view", t.Name)
	}
	ci := slices.IndexFunc(t.Columns, func(c analysis.Column) bool { return strings.EqualFold(c.Name, strings.TrimSpace(column)) })
	if ci < 0 {
		return Report{}, apperr.Invalid("'%s' has no column '%s'", t.Name, column)
	}
	col := t.Columns[ci].Name
	type value struct {
		name string
		rows int64
	}
	var values []value
	err = s.engine.Session(ctx, access.WorkspaceID(), workspace.SQLAccess(access), func(ctx context.Context, ses *duck.Session) error {
		c := duck.Ident(col)
		rows, err := ses.Query(ctx, "SELECT CAST("+c+" AS VARCHAR), count(*) FROM "+duck.Ident(t.Name)+" WHERE "+c+" IS NOT NULL GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT "+
			strconv.Itoa(MaxMatchValues+1))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var v value
			if err := rows.Scan(&v.name, &v.rows); err != nil {
				return err
			}
			values = append(values, v)
		}
		return rows.Err()
	})
	if err != nil {
		return Report{}, err
	}
	rep := Report{Table: t.Name, Column: col}
	if len(values) > MaxMatchValues {
		values, rep.Truncated = values[:MaxMatchValues], true
	}
	reg, err := s.repo.Registry(ctx, access.WorkspaceID())
	if err != nil {
		return Report{}, err
	}
	ix := newIndex(reg)
	source := strings.ToLower(t.Name)
	near := newNearIndex(reg)
	for _, v := range values {
		rep.Names++
		if _, ok := ix.lookup(v.name, source); ok {
			rep.Matched++
			continue
		}
		rep.Unmatched = append(rep.Unmatched, Unmatched{Name: v.name, Rows: v.rows, Suggestions: near.suggest(v.name)})
	}
	if !add {
		return rep, nil
	}
	err = s.change(ctx, access, func(ctx context.Context) error {
		reg, err := s.repo.Registry(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		ix := newIndex(reg)
		rep.Added = nil
		for _, u := range rep.Unmatched {
			if len(u.Suggestions) != 1 || strings.TrimSpace(u.Name) == "" {
				continue
			}
			a := entities.EntityAlias{Code: u.Suggestions[0].Code, Alias: strings.TrimSpace(u.Name)}
			added, err := ix.addAlias(a)
			if err != nil || !added {
				continue
			}
			if err := s.repo.AddAlias(ctx, access.WorkspaceID(), a); err != nil {
				return err
			}
			rep.Added = append(rep.Added, a)
		}
		return nil
	})
	return rep, err
}

// nearIndex finds the entities a name nearly matches.
type nearIndex struct {
	names map[string]string // entity code → name
	// Folded spelling → codes, and every folded spelling with its code, for typos.
	folded map[string][]string
	all    []foldedName
}

type foldedName struct{ key, code string }

func newNearIndex(reg entities.EntityRegistry) *nearIndex {
	n := &nearIndex{names: map[string]string{}, folded: map[string][]string{}}
	add := func(name, code string) {
		k := fold(name)
		if k == "" || slices.Contains(n.folded[k], code) {
			return
		}
		n.folded[k] = append(n.folded[k], code)
		n.all = append(n.all, foldedName{key: k, code: code})
	}
	for _, e := range reg.Entities {
		n.names[e.Code] = e.Name
		add(e.Name, e.Code)
		add(e.Code, e.Code)
	}
	for _, a := range reg.Aliases {
		add(a.Alias, a.Code)
	}
	return n
}

// maxSuggestions bounds the suggestions per name.
const maxSuggestions = 3

func (n *nearIndex) suggest(name string) []Suggestion {
	k := fold(name)
	if k == "" {
		return nil
	}
	var out []Suggestion
	seen := map[string]bool{}
	for _, c := range n.folded[k] {
		seen[c] = true
		out = append(out, Suggestion{Code: c, Name: n.names[c], By: "spelling"})
	}
	if len(out) > 0 {
		return out
	}
	// Typos: one letter off in a name of 5 or more, two in one of 10 or more. Short names (codes) are
	// too close to each other to guess.
	limit := 0
	switch {
	case len([]rune(k)) >= 10:
		limit = 2
	case len([]rune(k)) >= 5:
		limit = 1
	}
	if limit == 0 {
		return nil
	}
	type cand struct {
		code string
		d    int
	}
	var cs []cand
	for _, f := range n.all {
		if seen[f.code] {
			continue
		}
		if d := distance(k, f.key, limit); d <= limit {
			seen[f.code] = true
			cs = append(cs, cand{f.code, d})
		}
	}
	slices.SortStableFunc(cs, func(a, b cand) int { return a.d - b.d })
	for _, c := range cs[:min(len(cs), maxSuggestions)] {
		out = append(out, Suggestion{Code: c.code, Name: n.names[c.code], By: "typo"})
	}
	return out
}

// fold is a name with case, accents, "&"/"and", a leading "the" and everything but letters and digits
// left out: "Viet Nam" and "vietnam", "Türkiye" and "Turkiye", "Bosnia & Herzegovina" and "Bosnia and
// Herzegovina" fold alike.
func fold(s string) string {
	t := transform.Chain(norm.NFKD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	out, _, err := transform.String(t, s)
	if err != nil {
		out = s
	}
	out = strings.ToLower(out)
	out = strings.ReplaceAll(out, "&", " and ")
	words := strings.FieldsFunc(out, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) > 1 && words[0] == "the" {
		words = words[1:]
	}
	var b strings.Builder
	for _, w := range words {
		if w == "and" {
			continue
		}
		b.WriteString(w)
	}
	return b.String()
}

// distance is the edit distance of a and b, or limit+1 once it's over limit.
func distance(a, b string, limit int) int {
	x, y := []rune(a), []rune(b)
	if d := len(x) - len(y); d > limit || -d > limit {
		return limit + 1
	}
	prev := make([]int, len(y)+1)
	cur := make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(x); i++ {
		cur[0] = i
		best := cur[0]
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			best = min(best, cur[j])
		}
		if best > limit {
			return limit + 1
		}
		prev, cur = cur, prev
	}
	return prev[len(y)]
}
