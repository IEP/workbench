package cube

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/tx"
	"github.com/IEP/workbench/internal/workspace"
)

// Service keeps a workspace's cubes and compiles queries over them. Cubes are YAML in the metadata
// database; their pre-aggregations are table analyses they own, built, refreshed and scheduled like any
// other. Queries compile to SQL the caller runs through the query service, so every SQL rule (viewers
// read only, the statement gate, limits) applies as for SQL a person writes.
type Service struct {
	cubes     domain.CubeRepo
	analyses  domain.AnalysisRepo
	analysis  *analysis.Service
	catalog   *analysis.Catalog
	deps      *analysis.Dependencies
	refresher *refresh.Refresher
	tx        tx.Runner
	registry  Registry

	// Background builds of pre-aggregations, one per cube at a time; ctx ends at shutdown.
	ctx    context.Context
	stop   context.CancelFunc
	mu     sync.Mutex
	builds map[int64]*build
	wg     sync.WaitGroup
}

// build is a cube's running pre-aggregation build.
type build struct {
	cancel context.CancelFunc
	done   chan struct{}
	// Who to build as, and whether the cube was saved again meanwhile (build once more, from its latest
	// YAML). Guarded by Service.mu.
	access entities.WorkspaceAccess
	again  bool
}

// Registry keeps the entity registry's tables in a workspace database current; registry panels read
// them.
type Registry interface {
	EnsureMirror(ctx context.Context, workspaceID int64) error
}

// NewService is the cube service.
func NewService(cubes domain.CubeRepo, analyses domain.AnalysisRepo, an *analysis.Service, catalog *analysis.Catalog,
	deps *analysis.Dependencies, refresher *refresh.Refresher, tx tx.Runner, registry Registry,
) *Service {
	ctx, stop := context.WithCancel(context.Background())
	return &Service{
		cubes: cubes, analyses: analyses, analysis: an, catalog: catalog, deps: deps, refresher: refresher, tx: tx,
		registry: registry, ctx: ctx, stop: stop, builds: map[int64]*build{},
	}
}

// ensureRegistry makes the registry's tables current before SQL over a registry panel compiles or runs.
func (s *Service) ensureRegistry(ctx context.Context, access entities.WorkspaceAccess, schema Schema) error {
	if !schema.UsesRegistry() {
		return nil
	}
	return s.registry.EnsureMirror(ctx, access.WorkspaceID())
}

// startBuild builds the cube's pre-aggregations in the background. A save during a build makes it run
// once more afterwards, from the latest YAML. The outcome is recorded as the cube's build error.
func (s *Service) startBuild(access entities.WorkspaceAccess, cubeID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.builds[cubeID]; ok {
		b.access, b.again = access, true
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	b := &build{cancel: cancel, done: make(chan struct{}), access: access}
	s.builds[cubeID] = b
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		for {
			s.mu.Lock()
			who := b.access
			s.mu.Unlock()
			s.buildOnce(ctx, who, cubeID)
			s.mu.Lock()
			if b.again && ctx.Err() == nil {
				b.again = false
				s.mu.Unlock()
				continue
			}
			delete(s.builds, cubeID)
			close(b.done)
			s.mu.Unlock()
			return
		}
	}()
}

func (s *Service) buildOnce(ctx context.Context, access entities.WorkspaceAccess, cubeID int64) {
	c, err := s.cubes.Get(ctx, access.WorkspaceID(), cubeID)
	if err != nil {
		return // deleted meanwhile, or shutting down
	}
	var warnings []string
	if m, err := Parse(c.YAML); err == nil {
		if err := s.ensureRegistry(ctx, access, Schema{c.Name: &m}); err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	warnings = append(warnings, s.reconcile(ctx, access, c)...)
	msg := null.String{}
	switch {
	case s.ctx.Err() != nil:
		msg = null.StringFrom("The build was interrupted by a server shutdown; refresh a pre-aggregation to build it.")
	case ctx.Err() != nil:
		return // cancelled for a delete
	case len(warnings) > 0:
		msg = null.StringFrom(strings.Join(warnings, "; "))
	}
	_ = s.cubes.SetBuildError(context.WithoutCancel(ctx), cubeID, msg)
}

// cancelBuild stops the cube's running build, if any, and waits for it to end.
func (s *Service) cancelBuild(cubeID int64) {
	s.mu.Lock()
	b, ok := s.builds[cubeID]
	s.mu.Unlock()
	if ok {
		b.cancel()
		<-b.done
	}
}

func (s *Service) building(cubeID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.builds[cubeID]
	return ok
}

// Wait waits for the running builds to finish, or ctx to end.
func (s *Service) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop cancels the running builds (a half-built table is never swapped in) and waits for them.
func (s *Service) Stop(ctx context.Context) error {
	s.stop()
	return s.Wait(ctx)
}

// Info is a stored cube with its parsed model and the state of its pre-aggregations.
type Info struct {
	Cube  entities.Cube
	Model Model
	// Set when the stored YAML no longer validates (it did when saved).
	Problems Problems
	Rollups  []RollupInfo
	// Its pre-aggregations are being built in the background.
	Building bool
}

// RollupInfo is a pre-aggregation's table and how current it is.
type RollupInfo struct {
	Name  string
	Table string
	// Built from the SQL the current YAML generates: queries may use it.
	Ready       bool
	RefreshedAt null.Time
	Schedule    entities.RefreshSchedule
}

// Saved is a cube after a change. Its pre-aggregations build in the background (Info.Building); a
// failure is recorded as the cube's BuildError, and queries use the cube's own tables until they're built.
type Saved struct {
	Info     Info
	Warnings []string
}

func requireEditor(access entities.WorkspaceAccess) error {
	if workspace.SQLAccess(access) == duck.ReadOnly {
		return apperr.Forbidden("Only editors can change cubes")
	}
	return nil
}

// workspaceCubes are the stored cubes with their models (those that parse), by name.
func (s *Service) workspaceCubes(ctx context.Context, access entities.WorkspaceAccess) ([]entities.Cube, Schema, error) {
	all, err := s.cubes.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, nil, err
	}
	schema := Schema{}
	for _, c := range all {
		if m, err := Parse(c.YAML); err == nil {
			schema[c.Name] = &m
		}
	}
	return all, schema, nil
}

// rollupStates are the pre-aggregation tables of the workspace's cubes, by table name.
func (s *Service) rollupStates(ctx context.Context, access entities.WorkspaceAccess, schema Schema) (map[string]RollupState, map[string]entities.Analysis, error) {
	all, err := s.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, nil, err
	}
	byName := map[string]entities.Analysis{}
	for _, a := range all {
		if a.CubeID.Valid {
			byName[a.Name] = a
		}
	}
	states := map[string]RollupState{}
	for cube, m := range schema {
		for _, pa := range m.PreAggregations {
			table := RollupTable(cube, pa.Name)
			a, ok := byName[table]
			if !ok {
				continue
			}
			sql, err := RollupSQL(schema, cube, pa)
			ready := err == nil && a.RefreshedAt.Valid && a.SQL == analysis.Normalize(sql)
			st := RollupState{Ready: ready}
			if a.RefreshedAt.Valid {
				st.RefreshedAt = a.RefreshedAt.Time
			}
			states[table] = st
		}
	}
	return states, byName, nil
}

func (s *Service) info(c entities.Cube, schema Schema, states map[string]RollupState, owned map[string]entities.Analysis) Info {
	in := Info{Cube: c, Building: s.building(c.ID)}
	m, ok := schema[c.Name]
	if !ok {
		_, err := Parse(c.YAML)
		var ps Problems
		if !errors.As(err, &ps) {
			ps = Problems{{Message: fmt.Sprint(err)}}
		}
		in.Problems = ps
		return in
	}
	in.Model = *m
	for _, pa := range m.PreAggregations {
		table := RollupTable(c.Name, pa.Name)
		ri := RollupInfo{Name: pa.Name, Table: table, Ready: states[table].Ready}
		if a, ok := owned[table]; ok {
			ri.RefreshedAt, ri.Schedule = a.RefreshedAt, a.Schedule
		}
		in.Rollups = append(in.Rollups, ri)
	}
	return in
}

// List is every cube of the workspace.
func (s *Service) List(ctx context.Context, access entities.WorkspaceAccess) ([]Info, error) {
	all, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return nil, err
	}
	states, owned, err := s.rollupStates(ctx, access, schema)
	if err != nil {
		return nil, err
	}
	out := make([]Info, len(all))
	for i, c := range all {
		out[i] = s.info(c, schema, states, owned)
	}
	return out, nil
}

// Get is the cube called name.
func (s *Service) Get(ctx context.Context, access entities.WorkspaceAccess, name string) (Info, error) {
	all, err := s.List(ctx, access)
	if err != nil {
		return Info{}, err
	}
	for _, in := range all {
		if in.Cube.Name == name {
			return in, nil
		}
	}
	return Info{}, apperr.NotFound("No cube named '%s'", name)
}

// Validation is what Validate found: the model when it parses, and every problem.
type Validation struct {
	Model     Model
	Problems  Problems
	DependsOn []string
}

// Validate checks YAML as a new version of cube `current` ("" for a new cube) without saving it:
// its shape, its references to other cubes, and its SQL against the workspace's tables.
func (s *Service) Validate(ctx context.Context, access entities.WorkspaceAccess, yaml, current string) (Validation, error) {
	m, err := Parse(yaml)
	if err != nil {
		var ps Problems
		if errors.As(err, &ps) {
			return Validation{Problems: ps}, nil
		}
		return Validation{}, err
	}
	_, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return Validation{}, err
	}
	if current != "" {
		delete(schema, current)
	}
	v := Validation{Model: m}
	if current != "" && m.Name != current {
		v.Problems = append(v.Problems, Problem{Message: fmt.Sprintf("a cube's name can't change (it is '%s'): save it as a new cube and delete this one", current)})
	} else if current == "" {
		if _, taken := schema[m.Name]; taken {
			v.Problems = append(v.Problems, Problem{Message: fmt.Sprintf("there is already a cube named '%s'", m.Name)})
		}
	}
	if ps := Check(m, schema); len(ps) > 0 {
		v.Problems = append(v.Problems, ps...)
	}
	if len(v.Problems) > 0 {
		return v, nil
	}
	schema[m.Name] = &m
	if err := s.ensureRegistry(ctx, access, schema); err != nil {
		return Validation{}, err
	}
	deps, ps, err := s.probe(ctx, access, schema, m)
	if err != nil {
		return Validation{}, err
	}
	v.Problems, v.DependsOn = ps, deps
	return v, nil
}

// probe checks a cube's SQL in the workspace database (one SELECT of every member; on failure, one per
// member, to say which) and returns the tables it reads.
func (s *Service) probe(ctx context.Context, access entities.WorkspaceAccess, schema Schema, m Model) ([]string, Problems, error) {
	check := func(q Query) (analysis.Found, string, error) {
		c, err := Compile(schema, q, Options{})
		if err != nil {
			return analysis.Found{}, err.Error(), nil
		}
		found, err := s.deps.Check(ctx, access, c.SQL)
		if e, ok := apperr.As(err); ok && e.Kind == apperr.KindInvalid {
			return found, e.Msg, nil
		}
		return found, "", err
	}
	all := Query{Limit: 1}
	for _, d := range m.Dimensions {
		all.Dimensions = append(all.Dimensions, m.Name+"."+d.Name)
	}
	for _, x := range m.Measures {
		all.Measures = append(all.Measures, m.Name+"."+x.Name)
	}
	for _, sg := range m.Segments {
		all.Segments = append(all.Segments, m.Name+"."+sg.Name)
	}
	if all.Empty() {
		return nil, Problems{{Message: "define at least one dimension or measure"}}, nil
	}
	found, msg, err := check(all)
	if err != nil {
		return nil, nil, err
	}
	var ps Problems
	if msg != "" {
		// Find the members at fault.
		for _, d := range m.Dimensions {
			if _, msg, err := check(Query{Dimensions: []string{m.Name + "." + d.Name}, Limit: 1}); err != nil {
				return nil, nil, err
			} else if msg != "" {
				ps = append(ps, Problem{Line: d.Line, Message: fmt.Sprintf("dimension '%s': %s", d.Name, msg)})
			}
		}
		for _, x := range m.Measures {
			q := Query{Measures: []string{m.Name + "." + x.Name}, Limit: 1}
			if m.Panel.Defined() {
				q.Dimensions = []string{panelEntity(m.Name)} // a non-additive measure is refused over entities
			}
			if _, msg, err := check(q); err != nil {
				return nil, nil, err
			} else if msg != "" {
				ps = append(ps, Problem{Line: x.Line, Message: fmt.Sprintf("measure '%s': %s", x.Name, msg)})
			}
		}
		if len(ps) == 0 {
			ps = Problems{{Message: msg}}
		}
		return nil, ps, nil
	}
	tables := slices.Clone(found.Tables)
	for _, pa := range m.PreAggregations {
		sql, err := RollupSQL(schema, m.Name, pa)
		if err == nil {
			var f analysis.Found
			f, err = s.deps.Check(ctx, access, sql)
			tables = append(tables, f.Tables...)
		}
		if e, ok := apperr.As(err); ok && e.Kind == apperr.KindInvalid {
			ps = append(ps, Problem{Line: pa.Line, Message: fmt.Sprintf("pre-aggregation '%s': %s", pa.Name, e.Msg)})
		} else if err != nil {
			return nil, nil, err
		}
	}
	slices.Sort(tables)
	tables = slices.DeleteFunc(slices.Compact(tables), func(t string) bool { return isRollupOf(schema, t) })
	return tables, ps, nil
}

// isRollupOf reports whether table is one of the schema's pre-aggregation tables.
func isRollupOf(schema Schema, table string) bool {
	for cube, m := range schema {
		for _, pa := range m.PreAggregations {
			if RollupTable(cube, pa.Name) == table {
				return true
			}
		}
	}
	return false
}

func invalid(ps Problems) error { return apperr.Invalid("%s", ps.Error()) }

// Create saves a new cube and builds its pre-aggregations.
func (s *Service) Create(ctx context.Context, access entities.WorkspaceAccess, yaml string) (Saved, error) {
	if err := requireEditor(access); err != nil {
		return Saved{}, err
	}
	v, err := s.Validate(ctx, access, yaml, "")
	if err != nil {
		return Saved{}, err
	}
	if len(v.Problems) > 0 {
		return Saved{}, invalid(v.Problems)
	}
	now := entities.Now()
	c := entities.Cube{
		WorkspaceID: access.WorkspaceID(), Name: v.Model.Name, YAML: yaml, DependsOn: v.DependsOn,
		CreatedBy: null.IntFrom(access.UserID), CreatedAt: now, UpdatedAt: now,
	}
	id, err := s.cubes.Create(ctx, c)
	if err != nil {
		return Saved{}, err
	}
	c.ID = id
	if len(v.Model.PreAggregations) > 0 {
		s.startBuild(access, c.ID)
	}
	in, err := s.Get(context.WithoutCancel(ctx), access, c.Name)
	return Saved{Info: in}, err
}

// Update replaces a cube's YAML (its name stays) and rebuilds what changed among its
// pre-aggregations. Refused when a cube joining it would stop working.
func (s *Service) Update(ctx context.Context, access entities.WorkspaceAccess, name, yaml string) (Saved, error) {
	if err := requireEditor(access); err != nil {
		return Saved{}, err
	}
	c, err := s.cubes.ByName(ctx, access.WorkspaceID(), name)
	if errors.Is(err, entities.ErrNotFound) {
		return Saved{}, apperr.NotFound("No cube named '%s'", name)
	} else if err != nil {
		return Saved{}, err
	}
	v, err := s.Validate(ctx, access, yaml, name)
	if err != nil {
		return Saved{}, err
	}
	if len(v.Problems) > 0 {
		return Saved{}, invalid(v.Problems)
	}
	_, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return Saved{}, err
	}
	schema[name] = &v.Model
	for other, m := range schema {
		if other == name || !refersTo(m, name) {
			continue
		}
		if ps := Check(*m, withoutCube(schema, other)); len(ps) > 0 {
			return Saved{}, apperr.Conflict("Cube '%s' uses '%s' and would stop working: %s", other, name, ps.Error())
		}
	}
	c.YAML, c.DependsOn, c.UpdatedAt = yaml, v.DependsOn, entities.Now()
	if err := s.cubes.Update(ctx, c); err != nil {
		return Saved{}, err
	}
	// Always reconcile: removed pre-aggregations' tables are dropped too.
	s.startBuild(access, c.ID)
	in, err := s.Get(context.WithoutCancel(ctx), access, name)
	return Saved{Info: in}, err
}

// refersTo reports whether m joins cube or names it in a template.
func refersTo(m *Model, cube string) bool {
	if _, ok := m.join(cube); ok {
		return true
	}
	texts := []string{m.SQL}
	for _, j := range m.Joins {
		texts = append(texts, j.SQL)
	}
	for _, d := range m.Dimensions {
		texts = append(texts, d.SQL)
	}
	for _, x := range m.Measures {
		texts = append(texts, x.SQL)
	}
	for _, sg := range m.Segments {
		texts = append(texts, sg.SQL)
	}
	for _, t := range texts {
		for _, r := range refRe.FindAllStringSubmatch(t, -1) {
			if r[1] == cube {
				return true
			}
		}
	}
	return false
}

func withoutCube(s Schema, name string) Schema {
	out := Schema{}
	for k, v := range s {
		if k != name {
			out[k] = v
		}
	}
	return out
}

// Delete removes a cube and drops its pre-aggregation tables. Refused while another cube uses it;
// warns about notebook cells that query it (they stop working).
func (s *Service) Delete(ctx context.Context, access entities.WorkspaceAccess, name string) ([]string, error) {
	if err := requireEditor(access); err != nil {
		return nil, err
	}
	c, err := s.cubes.ByName(ctx, access.WorkspaceID(), name)
	if errors.Is(err, entities.ErrNotFound) {
		return nil, apperr.NotFound("No cube named '%s'", name)
	} else if err != nil {
		return nil, err
	}
	_, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return nil, err
	}
	var users []string
	for other, m := range schema {
		if other != name && refersTo(m, name) {
			users = append(users, other)
		}
	}
	if len(users) > 0 {
		slices.Sort(users)
		return nil, apperr.Conflict("Can't delete cube '%s': cube %s uses it. Change it first.", name, strings.Join(users, ", "))
	}
	s.cancelBuild(c.ID)
	owned, err := s.owned(ctx, access, c.ID)
	if err != nil {
		return nil, err
	}
	for _, a := range owned {
		if err := s.catalog.DeleteOwned(ctx, access, a.Name); err != nil && apperr.KindOf(err) != apperr.KindNotFound {
			return nil, err
		}
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.cubes.Delete(ctx, c.ID); err != nil {
		return nil, err
	}
	cells, err := s.cubes.Cells(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	var warnings []string
	seen := map[int64]bool{}
	for _, cell := range cells {
		q, err := ParseQuery(cell.Content)
		if err != nil || !slices.Contains(q.Cubes(), name) || seen[cell.NotebookID] {
			continue
		}
		seen[cell.NotebookID] = true
		warnings = append(warnings, fmt.Sprintf("Notebook '%s' has a cell querying '%s'; it no longer works.", cell.NotebookTitle, name))
	}
	return warnings, nil
}

// owned are the analyses (pre-aggregations) cube id owns.
func (s *Service) owned(ctx context.Context, access entities.WorkspaceAccess, id int64) ([]entities.Analysis, error) {
	all, err := s.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(a entities.Analysis) bool { return a.CubeID != null.IntFrom(id) }), nil
}

// reconcile makes the cube's pre-aggregation tables match its YAML: builds new ones, rebuilds changed
// ones, drops removed ones, and sets their schedules. Failures become warnings: the cube is saved, and
// queries use its own tables until a pre-aggregation is built.
func (s *Service) reconcile(ctx context.Context, access entities.WorkspaceAccess, c entities.Cube) []string {
	var warnings []string
	warn := func(pa string, err error) {
		msg := err.Error()
		if e, ok := apperr.As(err); ok {
			msg = e.Msg
		}
		warnings = append(warnings, fmt.Sprintf("Pre-aggregation '%s' wasn't built: %s", pa, msg))
	}
	_, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return []string{err.Error()}
	}
	m := schema[c.Name]
	if m == nil {
		return nil
	}
	owned, err := s.owned(ctx, access, c.ID)
	if err != nil {
		return []string{err.Error()}
	}
	keep := map[string]bool{}
	for _, pa := range m.PreAggregations {
		table := RollupTable(c.Name, pa.Name)
		keep[table] = true
		sql, err := RollupSQL(schema, c.Name, pa)
		if err != nil {
			warn(pa.Name, err)
			continue
		}
		i := slices.IndexFunc(owned, func(a entities.Analysis) bool { return a.Name == table })
		switch {
		case i < 0:
			_, err = s.analysis.Create(ctx, access, analysis.NewAnalysis{
				Name: table, SQL: sql, Materialization: entities.MaterializeTable, CubeID: null.IntFrom(c.ID),
			})
		case owned[i].SQL != analysis.Normalize(sql) || !owned[i].RefreshedAt.Valid:
			_, err = s.analysis.UpdateOwned(ctx, access, owned[i].ID, sql)
		}
		if err != nil {
			warn(pa.Name, err)
			continue
		}
		every := null.Int{}
		if pa.RefreshEveryMinutes > 0 {
			every = null.IntFrom(int64(pa.RefreshEveryMinutes))
		}
		if i < 0 || owned[i].Schedule.EveryMinutes != every {
			if _, err := s.refresher.Schedule(ctx, access, table, every); err != nil {
				warn(pa.Name, err)
			}
		}
	}
	for _, a := range owned {
		if !keep[a.Name] {
			if err := s.catalog.DeleteOwned(ctx, access, a.Name); err != nil && apperr.KindOf(err) != apperr.KindNotFound {
				warnings = append(warnings, fmt.Sprintf("The old pre-aggregation table '%s' wasn't dropped: %s", a.Name, err))
			}
		}
	}
	return warnings
}

// Compile turns a query into SQL (and parameter values) to run with the query service, served from a
// pre-aggregation when a built, current one covers it.
func (s *Service) Compile(ctx context.Context, access entities.WorkspaceAccess, q Query) (Compiled, error) {
	_, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return Compiled{}, err
	}
	for _, c := range q.Cubes() {
		if _, ok := schema[c]; !ok {
			return Compiled{}, apperr.Invalid("There is no cube named '%s'", c)
		}
	}
	states, _, err := s.rollupStates(ctx, access, schema)
	if err != nil {
		return Compiled{}, err
	}
	if err := s.ensureRegistry(ctx, access, schema); err != nil {
		return Compiled{}, err
	}
	c, err := Compile(schema, q, Options{Rollups: states})
	if err != nil {
		return Compiled{}, apperr.Invalid("%s", err)
	}
	return c, nil
}

// CompileDraft compiles q against draftYAML in place of the stored cube of that name (or as a new
// cube), to preview an unsaved model. The draft must pass Check; pre-aggregations aren't used (a draft's
// aren't built). The SQL still runs through the query service, as the caller.
func (s *Service) CompileDraft(ctx context.Context, access entities.WorkspaceAccess, draftYAML string, q Query) (Compiled, error) {
	m, err := Parse(draftYAML)
	if err != nil {
		return Compiled{}, apperr.Invalid("The YAML doesn't parse: %s", err)
	}
	_, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return Compiled{}, err
	}
	if ps := Check(m, withoutCube(schema, m.Name)); len(ps) > 0 {
		return Compiled{}, apperr.Invalid("Fix the cube first: %s", ps.Error())
	}
	schema[m.Name] = &m
	for _, c := range q.Cubes() {
		if _, ok := schema[c]; !ok {
			return Compiled{}, apperr.Invalid("There is no cube named '%s'", c)
		}
	}
	if err := s.ensureRegistry(ctx, access, schema); err != nil {
		return Compiled{}, err
	}
	c, err := Compile(schema, q, Options{})
	if err != nil {
		return Compiled{}, apperr.Invalid("%s", err)
	}
	return c, nil
}

// RegistryColumns are the entity columns of the registry panels over table (by sql_table), each once.
func (s *Service) RegistryColumns(ctx context.Context, access entities.WorkspaceAccess, table string) ([]string, error) {
	_, schema, err := s.workspaceCubes(ctx, access)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(schema)) {
		m := schema[name]
		col := strings.TrimSpace(m.Panel.Entity)
		if m.Panel.Registry() && strings.EqualFold(strings.TrimSpace(m.SQLTable), table) && plainRe.MatchString(col) && !slices.Contains(out, col) {
			out = append(out, col)
		}
	}
	return out, nil
}

// CompileJSON compiles a query given as JSON (a cube cell's content).
func (s *Service) CompileJSON(ctx context.Context, access entities.WorkspaceAccess, src string) (Compiled, error) {
	q, err := ParseQuery(src)
	if err != nil {
		return Compiled{}, apperr.Invalid("%s", err)
	}
	return s.Compile(ctx, access, q)
}

// Refresh rebuilds one of a cube's pre-aggregations now.
func (s *Service) Refresh(ctx context.Context, access entities.WorkspaceAccess, cube, preAgg string) (string, error) {
	if err := requireEditor(access); err != nil {
		return "", err
	}
	in, err := s.Get(ctx, access, cube)
	if err != nil {
		return "", err
	}
	pa, ok := in.Model.preAggregation(preAgg)
	if !ok {
		return "", apperr.NotFound("Cube '%s' has no pre-aggregation '%s'", cube, preAgg)
	}
	table := RollupTable(cube, pa.Name)
	if !slices.ContainsFunc(in.Rollups, func(r RollupInfo) bool { return r.Table == table && r.Ready }) {
		// Never built, or out of date with the YAML: build from the current YAML, in the background.
		s.startBuild(access, in.Cube.ID)
		return "Building pre-aggregation " + cube + "." + preAgg + " in the background", nil
	}
	start := time.Now()
	if _, err := s.refresher.Refresh(ctx, access, table); err != nil {
		return "", err
	}
	return fmt.Sprintf("Refreshed pre-aggregation %s.%s in %s", cube, preAgg, time.Since(start).Round(time.Millisecond)), nil
}
