// Package registry is a workspace's entity registry: countries, regions and aggregates by code, the
// names sources give them (aliases), and groups with year-bounded memberships. It lives in the metadata
// store; a copy is kept in the workspace database (registry_entities, registry_aliases,
// registry_group_members), rebuilt whenever the registry changes, so panels (entities: registry) and
// plain SQL join it. Names are matched at query time, so fixing an alias needs no re-import.
package registry

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/tx"
	"github.com/IEP/workbench/internal/workspace"
)

// Service reads and changes entity registries and keeps their copies in the workspace databases.
type Service struct {
	engine  *duck.Engine
	catalog *analysis.Catalog
	repo    domain.EntityRepo
	tx      tx.Runner

	mu sync.Mutex
	// What each workspace database's copy was last seen to hold: the registry revision, as of a data
	// version (any write to the database may have touched the copy since).
	mirrored map[int64]mirrorState
	checks   atomic.Pointer[Checks]
}

// Checks are the tables' data checks, run on the copy's tables once a registry change rebuilt them.
type Checks interface {
	AfterRefresh(ctx context.Context, access entities.WorkspaceAccess, table string, trigger entities.CheckTrigger) string
}

// UseChecks has c run on the copy's tables after a change rebuilds them. Call it while the app is
// assembled.
func (s *Service) UseChecks(c Checks) { s.checks.Store(&c) }

type mirrorState struct {
	revision int64
	data     string
}

// NewService is the registry service.
func NewService(engine *duck.Engine, catalog *analysis.Catalog, repo domain.EntityRepo, tx tx.Runner) *Service {
	return &Service{engine: engine, catalog: catalog, repo: repo, tx: tx, mirrored: map[int64]mirrorState{}}
}

func requireEditor(access entities.WorkspaceAccess) error {
	if workspace.SQLAccess(access) == duck.ReadOnly {
		return apperr.Forbidden("Only editors can change the entity registry")
	}
	return nil
}

// Registry is the workspace's whole registry.
func (s *Service) Registry(ctx context.Context, access entities.WorkspaceAccess) (entities.EntityRegistry, error) {
	return s.repo.Registry(ctx, access.WorkspaceID())
}

var (
	codeRe  = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_.-]{0,31}$`)
	groupRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

// Code is a code as stored: trimmed and upper-cased, checked.
func Code(raw string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if !codeRe.MatchString(c) {
		return "", apperr.Invalid("Code '%s': use letters, digits, _, . and -, up to 32 (ISO 3166 alpha-3 for countries: IDN)", raw)
	}
	return c, nil
}

// GroupName is a group name as stored: trimmed and lower-cased, checked.
func GroupName(raw string) (string, error) {
	g := strings.ToLower(strings.TrimSpace(raw))
	if !groupRe.MatchString(g) {
		return "", apperr.Invalid("Group name '%s': use letters, digits and _, starting with a letter (sea6, eu)", raw)
	}
	return g, nil
}

// Source is an alias's source as stored: a cube or table name, lower-cased; unset for any source.
func Source(raw string) (null.String, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return null.String{}, nil
	}
	if !duck.IsValidIdentifier(s) {
		return null.String{}, apperr.Invalid("Source '%s': name the cube or table the alias is for", raw)
	}
	return null.StringFrom(s), nil
}

func kind(raw string) (entities.EntityKind, error) {
	k := entities.EntityKind(strings.ToLower(strings.TrimSpace(raw)))
	if k == "" {
		return entities.KindCountry, nil
	}
	if !slices.Contains(entities.EntityKinds, k) {
		return "", apperr.Invalid("Kind '%s': use country, region or aggregate", raw)
	}
	return k, nil
}

// change runs fn in a transaction and then brings the workspace database's copy up to date. Refused
// up front while a table of the user's holds a copy's name: the change couldn't reach the copy.
func (s *Service) change(ctx context.Context, access entities.WorkspaceAccess, fn func(ctx context.Context) error) error {
	if err := requireEditor(access); err != nil {
		return err
	}
	if err := s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, refuseForeign); err != nil {
		return s.explainForeign(ctx, access.WorkspaceID(), err)
	}
	if err := s.tx.Execute(ctx, fn); err != nil {
		return err
	}
	rebuilt, err := s.ensureMirror(ctx, access.WorkspaceID())
	if err != nil || !rebuilt {
		return err
	}
	// As after a refresh. A rebuild on a panel's use (the copy dropped or edited with SQL) has no caller
	// to run them as; the next change or scheduled run catches up.
	if c := s.checks.Load(); c != nil {
		for _, t := range workspace.RegistryTables {
			(*c).AfterRefresh(ctx, access, t, entities.TriggerRefresh)
		}
	}
	return nil
}

// PutEntity adds an entity, or renames it or changes its kind.
func (s *Service) PutEntity(ctx context.Context, access entities.WorkspaceAccess, code, name, kindName string) (entities.Entity, error) {
	c, err := Code(code)
	if err != nil {
		return entities.Entity{}, err
	}
	n := strings.TrimSpace(name)
	if n == "" {
		return entities.Entity{}, apperr.Invalid("Give the entity a name")
	}
	k, err := kind(kindName)
	if err != nil {
		return entities.Entity{}, err
	}
	e := entities.Entity{Code: c, Name: n, Kind: k}
	return e, s.change(ctx, access, func(ctx context.Context) error {
		reg, err := s.repo.Registry(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		if err := newIndex(reg).claimName(n, c); err != nil {
			return err
		}
		return s.repo.PutEntity(ctx, access.WorkspaceID(), e)
	})
}

// DeleteEntity removes an entity with its aliases and memberships.
func (s *Service) DeleteEntity(ctx context.Context, access entities.WorkspaceAccess, code string) error {
	c, err := Code(code)
	if err != nil {
		return err
	}
	return s.change(ctx, access, func(ctx context.Context) error {
		ok, err := s.repo.DeleteEntity(ctx, access.WorkspaceID(), c)
		if err == nil && !ok {
			err = apperr.NotFound("There is no entity %s", c)
		}
		return err
	})
}

// AddAlias makes alias a name of code, for any source or only for the cube or table source.
func (s *Service) AddAlias(ctx context.Context, access entities.WorkspaceAccess, code, alias, source string) error {
	c, err := Code(code)
	if err != nil {
		return err
	}
	src, err := Source(source)
	if err != nil {
		return err
	}
	return s.change(ctx, access, func(ctx context.Context) error {
		reg, err := s.repo.Registry(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		a := entities.EntityAlias{Code: c, Alias: strings.TrimSpace(alias), Source: src}
		added, err := newIndex(reg).addAlias(a)
		if err != nil || !added {
			return err
		}
		return s.repo.AddAlias(ctx, access.WorkspaceID(), a)
	})
}

// DeleteAlias removes an alias (of the given source; unset: the one for any source).
func (s *Service) DeleteAlias(ctx context.Context, access entities.WorkspaceAccess, alias, source string) error {
	src, err := Source(source)
	if err != nil {
		return err
	}
	return s.change(ctx, access, func(ctx context.Context) error {
		ok, err := s.repo.DeleteAlias(ctx, access.WorkspaceID(), alias, src)
		if err == nil && !ok {
			err = apperr.NotFound("There is no alias '%s'%s", strings.TrimSpace(alias), forSource(src))
		}
		return err
	})
}

func forSource(src null.String) string {
	if src.Valid {
		return " for " + src.String
	}
	return ""
}

// PutGroup adds a group or changes its title.
func (s *Service) PutGroup(ctx context.Context, access entities.WorkspaceAccess, name, title string) (entities.EntityGroup, error) {
	g, err := GroupName(name)
	if err != nil {
		return entities.EntityGroup{}, err
	}
	t := strings.TrimSpace(title)
	if t == "" {
		t = g
	}
	grp := entities.EntityGroup{Name: g, Title: t}
	return grp, s.change(ctx, access, func(ctx context.Context) error {
		return s.repo.PutGroup(ctx, access.WorkspaceID(), grp)
	})
}

// DeleteGroup removes a group with its memberships.
func (s *Service) DeleteGroup(ctx context.Context, access entities.WorkspaceAccess, name string) error {
	g, err := GroupName(name)
	if err != nil {
		return err
	}
	return s.change(ctx, access, func(ctx context.Context) error {
		ok, err := s.repo.DeleteGroup(ctx, access.WorkspaceID(), g)
		if err == nil && !ok {
			err = apperr.NotFound("There is no group %s", g)
		}
		return err
	})
}

// AddMember puts code in group from one year to another (both included; unset: open-ended). A code may
// have several spans in a group (left and rejoined), never overlapping ones.
func (s *Service) AddMember(ctx context.Context, access entities.WorkspaceAccess, group, code string, from, to null.Int) error {
	g, err := GroupName(group)
	if err != nil {
		return err
	}
	c, err := Code(code)
	if err != nil {
		return err
	}
	m := entities.GroupMember{Group: g, Code: c, From: from, To: to}
	return s.change(ctx, access, func(ctx context.Context) error {
		reg, err := s.repo.Registry(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		added, err := newIndex(reg).addMember(m)
		if err != nil || !added {
			return err
		}
		return s.repo.AddMember(ctx, access.WorkspaceID(), m)
	})
}

// RemoveMember takes code out of group (every span).
func (s *Service) RemoveMember(ctx context.Context, access entities.WorkspaceAccess, group, code string) error {
	g, err := GroupName(group)
	if err != nil {
		return err
	}
	c, err := Code(code)
	if err != nil {
		return err
	}
	return s.change(ctx, access, func(ctx context.Context) error {
		n, err := s.repo.DeleteMember(ctx, access.WorkspaceID(), g, c)
		if err == nil && n == 0 {
			err = apperr.NotFound("%s isn't in %s", c, g)
		}
		return err
	})
}

// index is a registry being checked and added to: by code, by alias key (per source), and spans.
type index struct {
	entities map[string]entities.Entity
	// alias key → source ("" for any) → code; entities' codes and names count as aliases for any source.
	keys    map[string]map[string]string
	groups  map[string]bool
	members map[string][]entities.GroupMember // group + "\x00" + code
}

func newIndex(reg entities.EntityRegistry) *index {
	ix := &index{entities: map[string]entities.Entity{}, keys: map[string]map[string]string{}, groups: map[string]bool{}, members: map[string][]entities.GroupMember{}}
	for _, e := range reg.Entities {
		ix.entity(e)
	}
	for _, a := range reg.Aliases {
		ix.key(a.Alias, a.Source.String, a.Code)
	}
	for _, g := range reg.Groups {
		ix.groups[g.Name] = true
	}
	for _, m := range reg.Members {
		ix.members[m.Group+"\x00"+m.Code] = append(ix.members[m.Group+"\x00"+m.Code], m)
	}
	return ix
}

func (ix *index) entity(e entities.Entity) {
	ix.entities[e.Code] = e
	ix.key(e.Code, "", e.Code)
	ix.key(e.Name, "", e.Code)
}

func (ix *index) key(name, source, code string) {
	k := entities.AliasKey(name)
	if ix.keys[k] == nil {
		ix.keys[k] = map[string]string{}
	}
	ix.keys[k][source] = code
}

// lookup is the code name resolves to for source, as a panel's join resolves it.
func (ix *index) lookup(name, source string) (string, bool) {
	m := ix.keys[entities.AliasKey(name)]
	if c, ok := m[source]; ok && source != "" {
		return c, true
	}
	c, ok := m[""]
	return c, ok
}

// claimName checks a new entity name (of code) doesn't already name another entity.
func (ix *index) claimName(name, code string) error {
	if c, ok := ix.keys[entities.AliasKey(name)][""]; ok && c != code {
		return apperr.Conflict("'%s' already names %s", name, c)
	}
	return nil
}

// addAlias checks a and records it; false if it's there already.
func (ix *index) addAlias(a entities.EntityAlias) (bool, error) {
	if a.Alias == "" {
		return false, apperr.Invalid("Give the alias")
	}
	if len(a.Alias) > 200 {
		return false, apperr.Invalid("Aliases are at most 200 characters")
	}
	if _, ok := ix.entities[a.Code]; !ok {
		return false, apperr.NotFound("There is no entity %s; add it first", a.Code)
	}
	if c, ok := ix.keys[entities.AliasKey(a.Alias)][a.Source.String]; ok {
		if c == a.Code {
			return false, nil
		}
		return false, apperr.Conflict("'%s' already names %s%s", a.Alias, c, forSource(a.Source))
	}
	ix.key(a.Alias, a.Source.String, a.Code)
	return true, nil
}

// addMember checks m and records it; false if the same span is there already.
func (ix *index) addMember(m entities.GroupMember) (bool, error) {
	if !ix.groups[m.Group] {
		return false, apperr.NotFound("There is no group %s; add it first", m.Group)
	}
	if _, ok := ix.entities[m.Code]; !ok {
		return false, apperr.NotFound("There is no entity %s; add it first", m.Code)
	}
	if m.From.Valid && m.To.Valid && m.From.Int64 > m.To.Int64 {
		return false, apperr.Invalid("%s in %s: from %d is after to %d", m.Code, m.Group, m.From.Int64, m.To.Int64)
	}
	k := m.Group + "\x00" + m.Code
	for _, o := range ix.members[k] {
		if o.From == m.From && o.To == m.To {
			return false, nil
		}
		if o.Overlaps(m) {
			return false, apperr.Conflict("%s is already in %s %s, which overlaps %s", m.Code, m.Group, Span(o), Span(m))
		}
	}
	ix.members[k] = append(ix.members[k], m)
	return true, nil
}

// Span is a membership's years as text: 1995–, –2019, 1973–2019, always.
func Span(m entities.GroupMember) string {
	if !m.From.Valid && !m.To.Valid {
		return "always"
	}
	y := func(x null.Int) string {
		if x.Valid {
			return strconv.FormatInt(x.Int64, 10)
		}
		return ""
	}
	return y(m.From) + "–" + y(m.To)
}

// EnsureMirror brings the workspace database's copy of the registry up to date if it isn't: rebuilt
// when the registry changed, or when the copy is missing or was changed with SQL (checked once per data
// version, so cheap when nothing changed). Never written over a table of the user's (refuseForeign).
// Panels call it before their queries compile.
func (s *Service) EnsureMirror(ctx context.Context, workspaceID int64) error {
	_, err := s.ensureMirror(ctx, workspaceID)
	return err
}

// ensureMirror is EnsureMirror, reporting whether the copy was rewritten.
func (s *Service) ensureMirror(ctx context.Context, workspaceID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rev, err := s.repo.Revision(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	data, err := s.engine.DataVersion(workspaceID)
	if err != nil {
		return false, err
	}
	if st, ok := s.mirrored[workspaceID]; ok && st.revision == rev && st.data == data {
		return false, nil
	}
	current := false
	err = s.engine.Session(ctx, workspaceID, duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		current, err = mirrorCurrent(ctx, ses, rev)
		return err
	})
	if err != nil {
		return false, err
	}
	if !current {
		reg, err := s.repo.Registry(ctx, workspaceID)
		if err != nil {
			return false, err
		}
		if err := s.engine.Session(ctx, workspaceID, duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
			return writeMirror(ctx, ses, reg)
		}); err != nil {
			if errors.As(err, new(*foreignError)) {
				return false, s.explainForeign(ctx, workspaceID, err)
			}
			return false, fmt.Errorf("copy the entity registry into the workspace database: %w", err)
		}
		if data, err = s.engine.DataVersion(workspaceID); err != nil {
			return false, err
		}
		rev = reg.Revision
	}
	s.mirrored[workspaceID] = mirrorState{revision: rev, data: data}
	return !current, nil
}

// stamp marks the copy of a revision, as registry_entities' comment. The other tables carry the bare
// marker: what the server wrote, it may replace.
func stamp(rev int64) string {
	return workspace.RegistryMarker + ", revision " + strconv.FormatInt(rev, 10)
}

// foreignError is a table or view (by name, with its DDL keyword) that holds a copy's name but wasn't
// written by the server (no marker): the copy is never written over it.
type foreignError struct{ names, what []string }

func (e *foreignError) Error() string {
	return "the workspace has its own " + strings.Join(e.names, ", ")
}

// refuseForeign is a foreignError if anything holds a copy's name without the marker.
func refuseForeign(ctx context.Context, ses *duck.Session) error {
	names := "'" + strings.Join(workspace.RegistryTables, "', '") + "'"
	rows, err := ses.Query(ctx, `SELECT table_name, 'TABLE', coalesce(comment, '') FROM duckdb_tables()
		WHERE database_name = current_database() AND schema_name = 'main' AND NOT temporary AND lower(table_name) IN (`+names+`)
		UNION ALL
		SELECT view_name, 'VIEW', '' FROM duckdb_views()
		WHERE database_name = current_database() AND schema_name = 'main' AND NOT temporary AND NOT internal AND lower(view_name) IN (`+names+`)
		ORDER BY 1`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var fe foreignError
	for rows.Next() {
		var name, what, comment string
		if err := rows.Scan(&name, &what, &comment); err != nil {
			return err
		}
		if what == "TABLE" && workspace.IsRegistryCopy(name, comment) {
			continue
		}
		fe.names, fe.what = append(fe.names, name), append(fe.what, what)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(fe.names) == 0 {
		return nil
	}
	return &fe
}

// explainForeign turns a foreignError into a conflict that says how to free each name: an import or
// analysis through the workbench (a raw ALTER would leave its record behind), anything else with SQL.
func (s *Service) explainForeign(ctx context.Context, workspaceID int64, err error) error {
	var fe *foreignError
	if !errors.As(err, &fe) {
		return err
	}
	kinds, kerr := s.catalog.Kinds(ctx, entities.WorkspaceAccess{Workspace: entities.Workspace{ID: workspaceID}})
	if kerr != nil {
		return kerr
	}
	var fixes []string
	for i, name := range fe.names {
		alt := duck.Ident("my_" + strings.ToLower(name))
		switch kinds[name] {
		case analysis.KindAnalysis:
			fixes = append(fixes, fmt.Sprintf("rename the analysis %s (workbench analyses rename %s my_%s)", name, name, strings.ToLower(name)))
		case analysis.KindSource:
			fixes = append(fixes, fmt.Sprintf("import %s again under another name, then delete it", name))
		default:
			fixes = append(fixes, fmt.Sprintf("ALTER %s %s RENAME TO %s", fe.what[i], duck.Ident(name), alt))
		}
	}
	what, it := "a table named "+fe.names[0]+", a name", "it"
	if len(fe.names) > 1 {
		what, it = "tables named "+strings.Join(fe.names, " and ")+", names", "them"
	}
	return apperr.Conflict("This workspace has %s the entity registry keeps its copy under. The registry won't "+
		"touch your data, so registry panels and changes to the registry are refused until you rename %s: %s",
		what, it, strings.Join(fixes, "; "))
}

// mirrorCurrent reports whether the three tables exist, are the server's, and the copy is of revision
// rev.
func mirrorCurrent(ctx context.Context, ses *duck.Session, rev int64) (bool, error) {
	var n int64
	var comment null.String
	err := ses.QueryRow(ctx, `SELECT count(*), max(comment) FILTER (WHERE table_name = '`+workspace.RegistryEntities+`')
		FROM duckdb_tables() WHERE database_name = current_database() AND schema_name = 'main' AND NOT temporary
		AND table_name IN ('`+strings.Join(workspace.RegistryTables, "', '")+`')
		AND starts_with(comment, `+duck.String(workspace.RegistryMarker)+`)`, nil, &n, &comment)
	if err != nil {
		return false, err
	}
	return n == int64(len(workspace.RegistryTables)) && comment.String == stamp(rev), nil
}

// insertBatch bounds the rows of one INSERT.
const insertBatch = 300

// writeMirror replaces the three tables with reg, in one transaction. registry_aliases holds every
// entity's code and name too (for any source), so one join resolves names, aliases and codes alike.
func writeMirror(ctx context.Context, ses *duck.Session, reg entities.EntityRegistry) (err error) {
	if _, err := ses.Exec(ctx, "BEGIN TRANSACTION"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = ses.Exec(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if err := refuseForeign(ctx, ses); err != nil {
		return err
	}
	var es, as, ms [][]any
	for _, e := range reg.Entities {
		es = append(es, []any{e.Code, e.Name, string(e.Kind)})
		as = append(as, []any{e.Code, e.Code, nil}, []any{e.Name, e.Code, nil})
	}
	for _, a := range reg.Aliases {
		as = append(as, []any{a.Alias, a.Code, a.Source.Ptr()})
	}
	titles := map[string]string{}
	for _, g := range reg.Groups {
		titles[g.Name] = g.Title
	}
	for _, m := range reg.Members {
		ms = append(ms, []any{m.Group, titles[m.Group], m.Code, m.From.Ptr(), m.To.Ptr()})
	}
	for _, t := range []struct {
		name, columns string
		rows          [][]any
	}{
		{workspace.RegistryEntities, "code VARCHAR NOT NULL, name VARCHAR NOT NULL, kind VARCHAR NOT NULL", es},
		{workspace.RegistryAliases, "alias VARCHAR NOT NULL, code VARCHAR NOT NULL, source VARCHAR", as},
		{workspace.RegistryGroupMembers, "group_name VARCHAR NOT NULL, group_title VARCHAR NOT NULL, code VARCHAR NOT NULL, from_year INTEGER, to_year INTEGER", ms},
	} {
		if _, err := ses.Exec(ctx, "CREATE OR REPLACE TABLE "+t.name+" ("+t.columns+")"); err != nil {
			return err
		}
		for i := 0; i < len(t.rows); i += insertBatch {
			batch := t.rows[i:min(i+insertBatch, len(t.rows))]
			one := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(batch[0])), ", ") + ")"
			var args []any
			for _, r := range batch {
				args = append(args, r...)
			}
			if _, err := ses.Exec(ctx, "INSERT INTO "+t.name+" VALUES "+strings.TrimSuffix(strings.Repeat(one+", ", len(batch)), ", "), args...); err != nil {
				return err
			}
		}
	}
	for _, name := range workspace.RegistryTables {
		comment := workspace.RegistryMarker
		if name == workspace.RegistryEntities {
			comment = stamp(reg.Revision)
		}
		if _, err := ses.Exec(ctx, "COMMENT ON TABLE "+name+" IS "+duck.String(comment)); err != nil {
			return err
		}
	}
	if _, err := ses.Exec(context.WithoutCancel(ctx), "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}
