package client

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// pushStats counts what a push did, or with --dry-run would do.
type pushStats struct {
	added, updated, unchanged, deleted int
	reordered, paramsSet               bool
}

func (s pushStats) String() string {
	out := fmt.Sprintf("%d added, %d updated, %d unchanged, %d deleted", s.added, s.updated, s.unchanged, s.deleted)
	if s.reordered {
		out += ", reordered"
	}
	if s.paramsSet {
		out += ", parameters set"
	}
	return out
}

// pusher applies a notebook folder to a notebook. Each change is its own request: a push that fails
// halfway leaves the cells it already changed, and running it again finishes the job.
type pusher struct {
	a      *app
	ctx    context.Context
	ws, nb int64
	dryRun bool
	log    io.Writer
	// Cells by key, as the notebook has them now.
	byKey map[string]*v1.Cell
	order []*v1.Cell
	stats pushStats
}

func (a *app) notebookPushCmd() *cobra.Command {
	var ref string
	var create, prune, dryRun bool
	cmd := &cobra.Command{
		Use:   "push DIR [--notebook NOTEBOOK] [--create] [--prune] [--dry-run]",
		Short: "Make a notebook match a folder of .sql, .md, .chart.yaml and .cube.json files",
		Long: "Make a notebook match a folder of cell files, kept in git. Files are cells in file-name order, matched to\n" +
			"the notebook's cells by key: the file name without its extension and leading number (02_totals.sql is\n" +
			"totals). Cells that changed are updated, new ones added, and the order fixed; a second push of the same\n" +
			"folder changes nothing. Cells added in the UI (without a key) are left alone.\n\n" +
			"  notebook.yaml        title: and params: (optional)\n" +
			"  NN_key.sql           SQL; a first line \"-- name: Title\" names the cell\n" +
			"  NN_key.md            markdown; a first line \"<!-- name: Title -->\" names it\n" +
			"  NN_key.chart.yaml    title, source (a cell key), type, x, y, x_label, y_label, labels\n" +
			"  NN_key.cube.json     a cube query\n\n" +
			"The notebook is --notebook (id or title), else notebook.yaml's title; --create makes it if missing.",
		Example: "  workbench notebooks push ./notebooks/transition --create\n" +
			"  workbench notebooks push ./notebooks/transition --notebook 12 --prune --dry-run",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			nf, err := readNotebookDir(args[0])
			if err != nil {
				return err
			}
			if len(nf.cells) == 0 {
				return usageError("%s has no cell files (.sql, .md, .chart.yaml, .cube.json)", args[0])
			}
			title := strings.TrimSpace(nf.manifest.Title)
			if ref == "" {
				ref = title
			}
			if ref == "" {
				return usageError("say which notebook: --notebook NOTEBOOK, or title: in %s", manifestFile)
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			p := &pusher{a: a, ctx: ctx, ws: ws, dryRun: dryRun, log: cmd.ErrOrStderr(), byKey: map[string]*v1.Cell{}}
			p.nb, err = a.notebookID(ctx, ws, ref)
			switch {
			case ExitCode(err) == ExitNotFound && create:
				if title == "" {
					title = ref
				}
				if !dryRun {
					res, err := a.clients().notebooks.CreateNotebook(ctx, connect.NewRequest(&v1.CreateNotebookRequest{WorkspaceId: ws, Title: &title}))
					if err != nil {
						return err
					}
					p.nb = res.Msg.Notebook.GetId()
				}
				verb := "created"
				if dryRun {
					verb = "would create"
				}
				fmt.Fprintf(p.log, "%s notebook %q\n", verb, title)
			case err != nil:
				if ExitCode(err) == ExitNotFound {
					return &Error{Code: ExitNotFound, Message: err.Error() + "; add --create to make it"}
				}
				return err
			}
			if err := p.push(nf, prune); err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), &v1.Notebook{Id: p.nb, Title: title})
			}
			prefix := ""
			if dryRun {
				prefix = "would have: "
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%snotebook %d: %s\n", prefix, p.nb, p.stats)
			return err
		}),
	}
	cmd.Flags().StringVar(&ref, "notebook", "", "the notebook (id or title; default: title in notebook.yaml)")
	cmd.Flags().BoolVar(&create, "create", false, "create the notebook if there is none with that title")
	cmd.Flags().BoolVar(&prune, "prune", false, "delete cells whose key no file has (cells without a key are kept)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "say what would change, change nothing")
	return cmd
}

func (p *pusher) push(nf notebookFiles, prune bool) error {
	var params map[string]string
	if p.nb != 0 {
		res, err := p.a.getNotebook(p.ctx, p.ws, p.nb)
		if err != nil {
			return err
		}
		p.order = res.Cells
		params = res.Notebook.GetParams()
		for _, c := range res.Cells {
			if c.Key != nil {
				p.byKey[*c.Key] = c
			}
		}
	}
	// Sources before the charts that plot them: their ids are needed.
	for _, f := range nf.cells {
		if f.chart == nil {
			if err := p.cell(f); err != nil {
				return fmt.Errorf("%s: %w", f.file, err)
			}
		}
	}
	for _, f := range nf.cells {
		if f.chart != nil {
			if err := p.chart(f); err != nil {
				return fmt.Errorf("%s: %w", f.file, err)
			}
		}
	}
	if prune {
		if err := p.prune(nf); err != nil {
			return err
		}
	}
	if err := p.reorder(nf); err != nil {
		return err
	}
	if nf.hasManifest && nf.manifest.Params != nil && !maps.Equal(params, nf.manifest.Params) {
		p.stats.paramsSet = true
		if !p.dryRun {
			_, err := p.a.clients().notebooks.UpdateNotebook(p.ctx, connect.NewRequest(&v1.UpdateNotebookRequest{
				WorkspaceId: p.ws, NotebookId: p.nb, Params: &v1.NotebookParams{Values: nf.manifest.Params},
			}))
			return err
		}
	}
	return nil
}

// cell adds or updates a SQL, markdown or cube cell.
func (p *pusher) cell(f fileCell) error {
	have, ok := p.byKey[f.key]
	if !ok {
		p.stats.added++
		p.note("add", f)
		if p.dryRun {
			p.track(&v1.Cell{Kind: f.kind}, f.key)
			return nil
		}
		res, err := p.a.clients().notebooks.AddCell(p.ctx, connect.NewRequest(&v1.AddCellRequest{
			WorkspaceId: p.ws, NotebookId: p.nb, Kind: f.kind, Content: &f.content, Name: f.name, Key: &f.key,
		}))
		if err != nil {
			return err
		}
		p.track(res.Msg.Cell, f.key)
		return nil
	}
	if have.Kind != f.kind {
		return usageError("cell %q is a %s cell in the notebook; rename the file or delete the cell", f.key, enumName(have.Kind))
	}
	req := &v1.UpdateCellRequest{WorkspaceId: p.ws, NotebookId: p.nb, CellId: have.Id}
	changed := false
	if fileBody(have.Content) != f.content {
		req.Content, changed = &f.content, true
	}
	if f.name != nil && *f.name != have.GetName() {
		req.Name, changed = f.name, true
	}
	return p.update(f, changed, req)
}

// chart adds or updates a chart cell, its source given by key.
func (p *pusher) chart(f fileCell) error {
	src, ok := p.byKey[f.chart.Source]
	if !ok {
		return usageError("source %q isn't in the notebook", f.chart.Source)
	}
	ch := f.chart
	have, exists := p.byKey[f.key]
	if !exists {
		p.stats.added++
		p.note("add", f)
		if p.dryRun {
			p.track(&v1.Cell{Kind: f.kind}, f.key)
			return nil
		}
		res, err := p.a.clients().notebooks.CreateChart(p.ctx, connect.NewRequest(&v1.CreateChartRequest{
			WorkspaceId: p.ws, NotebookId: p.nb, SourceCellId: src.Id, Type: optString(ch.Type), X: optString(ch.X), Y: ch.Y,
			XLabel: optString(ch.XLabel), YLabel: optString(ch.YLabel), Labels: ch.Labels, Name: optString(*f.name), Key: &f.key,
		}))
		if err != nil {
			return err
		}
		p.track(res.Msg.Cell, f.key)
		return nil
	}
	if have.Kind != v1.CellKind_CELL_KIND_CHART {
		return usageError("cell %q is a %s cell in the notebook; rename the file or delete the cell", f.key, enumName(have.Kind))
	}
	now := chartFromConfig(have.Config)
	if src.Id == 0 && p.dryRun {
		// The source is only added by this push: the chart changes with it.
		now.source = -1
	}
	specChanged := now.source != src.Id || orDefault(now.typ, "bar") != orDefault(ch.Type, "bar") || now.x != ch.X ||
		!slices.Equal(now.y, ch.Y) || now.xLabel != ch.XLabel || now.yLabel != ch.YLabel || !maps.Equal(now.labels, ch.Labels)
	nameChanged := *f.name != have.GetName()
	if !specChanged && !nameChanged {
		p.stats.unchanged++
		return nil
	}
	p.stats.updated++
	p.note("update", f)
	if p.dryRun {
		return nil
	}
	if specChanged {
		req := &v1.UpdateChartRequest{
			WorkspaceId: p.ws, NotebookId: p.nb, CellId: have.Id, SourceCellId: &src.Id, Type: optString(ch.Type),
			X: optString(ch.X), Y: ch.Y, XLabel: &ch.XLabel, YLabel: &ch.YLabel, Labels: map[string]string{},
		}
		// Labels merge: an empty name removes one the file no longer has.
		for col := range now.labels {
			req.Labels[col] = ""
		}
		maps.Copy(req.Labels, ch.Labels)
		if _, err := p.a.clients().notebooks.UpdateChart(p.ctx, connect.NewRequest(req)); err != nil {
			return err
		}
	}
	if nameChanged {
		_, err := p.a.clients().notebooks.UpdateCell(p.ctx, connect.NewRequest(&v1.UpdateCellRequest{
			WorkspaceId: p.ws, NotebookId: p.nb, CellId: have.Id, Name: f.name,
		}))
		return err
	}
	return nil
}

// update sends req when the cell changed, and counts it.
func (p *pusher) update(f fileCell, changed bool, req *v1.UpdateCellRequest) error {
	if !changed {
		p.stats.unchanged++
		return nil
	}
	p.stats.updated++
	p.note("update", f)
	if p.dryRun {
		return nil
	}
	_, err := p.a.clients().notebooks.UpdateCell(p.ctx, connect.NewRequest(req))
	return err
}

// prune deletes keyed cells no file has.
func (p *pusher) prune(nf notebookFiles) error {
	keep := map[string]bool{}
	for _, f := range nf.cells {
		keep[f.key] = true
	}
	for _, c := range slices.Clone(p.order) {
		if c.Key == nil || keep[*c.Key] {
			continue
		}
		p.stats.deleted++
		fmt.Fprintf(p.log, "delete %s (cell %d)\n", *c.Key, c.Id)
		if !p.dryRun {
			if _, err := p.a.clients().notebooks.DeleteCell(p.ctx, connect.NewRequest(&v1.DeleteCellRequest{
				WorkspaceId: p.ws, NotebookId: p.nb, CellId: c.Id,
			})); err != nil {
				return err
			}
		}
		p.order = slices.DeleteFunc(p.order, func(x *v1.Cell) bool { return x == c })
		delete(p.byKey, *c.Key)
	}
	return nil
}

// reorder puts the folder's cells in file order, in the places folder cells take now: cells without a
// key (added in the UI) keep their places.
func (p *pusher) reorder(nf notebookFiles) error {
	want := make([]*v1.Cell, 0, len(nf.cells))
	for _, f := range nf.cells {
		want = append(want, p.byKey[f.key])
	}
	ordered := slices.Clone(p.order)
	next := 0
	for i, c := range ordered {
		if c.Key != nil && slices.ContainsFunc(nf.cells, func(f fileCell) bool { return f.key == *c.Key }) {
			ordered[i] = want[next]
			next++
		}
	}
	if slices.Equal(ordered, p.order) {
		return nil
	}
	p.stats.reordered = true
	if p.dryRun {
		return nil
	}
	ids := make([]int64, len(ordered))
	for i, c := range ordered {
		ids[i] = c.Id
	}
	_, err := p.a.clients().notebooks.ReorderCells(p.ctx, connect.NewRequest(&v1.ReorderCellsRequest{WorkspaceId: p.ws, NotebookId: p.nb, OrderedIds: ids}))
	return err
}

// track records a cell the push added, under its key: last in the notebook.
func (p *pusher) track(c *v1.Cell, key string) {
	c.Key = &key
	p.byKey[key] = c
	p.order = append(p.order, c)
}

func (p *pusher) note(verb string, f fileCell) {
	fmt.Fprintf(p.log, "%s %s\n", verb, f.file)
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (a *app) notebookPullCmd() *cobra.Command {
	var noAssign, force bool
	cmd := &cobra.Command{
		Use:   "pull NOTEBOOK DIR [--no-assign] [--force]",
		Short: "Write a notebook as a folder of cell files, the reverse of push",
		Long: "Write a notebook's cells to DIR as the files notebooks push reads (see its help), plus notebook.yaml.\n" +
			"Cell files already in DIR are replaced; pull refuses while DIR holds cell files of keys the notebook\n" +
			"doesn't have, unless --force (a README.md is never touched). Cells without a key get one, from their name or kind and id, so\n" +
			"the next push matches them; --no-assign leaves the notebook unchanged instead (a push would then add\n" +
			"those cells again). Assistant cells aren't written.",
		Example: "  workbench notebooks pull \"Five tests of the energy transition\" ./notebooks/transition",
		Args:    cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.getNotebook(ctx, ws, nb)
			if err != nil {
				return err
			}
			dir := args[1]
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return err
			}
			cells := slices.DeleteFunc(slices.Clone(res.Cells), func(c *v1.Cell) bool { return c.Kind == v1.CellKind_CELL_KIND_AI })
			if skipped := len(res.Cells) - len(cells); skipped > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "skipped %d assistant cells\n", skipped)
			}
			taken := map[string]bool{}
			for _, c := range cells {
				if c.Key != nil {
					taken[*c.Key] = true
				}
			}
			var fresh []*v1.Cell
			for _, c := range cells {
				if c.Key == nil {
					k := keyFor(c, taken)
					c.Key = &k
					fresh = append(fresh, c)
				}
			}
			keys := map[string]bool{}
			for _, c := range cells {
				keys[*c.Key] = true
			}
			existing, err := cellFiles(dir)
			if err != nil {
				return err
			}
			var foreign []string
			for _, name := range existing {
				_, stem, _ := cellFileKind(name)
				if !keys[orderPrefix.ReplaceAllString(stem, "")] {
					foreign = append(foreign, name)
				}
			}
			if len(foreign) > 0 && !force {
				return usageError("%s holds cell files the notebook has no cell for (%s); pull would delete them. "+
					"Move them, or add --force", dir, strings.Join(truncateList(foreign, 5), ", "))
			}
			// Checked before anything changes: only now give the new keys to the notebook's cells.
			assigned := 0
			for _, c := range fresh {
				if noAssign {
					break
				}
				if _, err := a.clients().notebooks.UpdateCell(ctx, connect.NewRequest(&v1.UpdateCellRequest{
					WorkspaceId: ws, NotebookId: nb, CellId: c.Id, Key: c.Key,
				})); err != nil {
					return fmt.Errorf("give cell %d the key %s: %w", c.Id, *c.Key, err)
				}
				assigned++
			}
			written := map[string]bool{}
			byID := map[int64]*v1.Cell{}
			for _, c := range cells {
				byID[c.Id] = c
			}
			for i, c := range cells {
				var chart *chartFile
				if c.Kind == v1.CellKind_CELL_KIND_CHART {
					s := chartFromConfig(c.Config)
					src := byID[s.source]
					if src == nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "skipped chart %s: its source cell %d isn't in the notebook\n", *c.Key, s.source)
						continue
					}
					chart = &chartFile{
						Title: c.GetName(), Source: *src.Key, Type: s.typ, X: s.x, Y: s.y, XLabel: s.xLabel, YLabel: s.yLabel, Labels: s.labels,
					}
				}
				text, err := cellFileText(c, chart)
				if err != nil {
					return err
				}
				name := cellFileName(i, len(cells), *c.Key, c.Kind)
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
					return err
				}
				written[name] = true
			}
			// Only now that the new files are written: remove the old ones (renumbered or deleted cells).
			removed := 0
			for _, name := range existing {
				if !written[name] {
					if err := os.Remove(filepath.Join(dir, name)); err != nil {
						return err
					}
					removed++
				}
			}
			m := manifest{Title: res.Notebook.GetTitle(), Params: res.Notebook.GetParams()}
			b, err := yaml.Marshal(m)
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, manifestFile), b, 0o600); err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Notebook)
			}
			msg := fmt.Sprintf("wrote %d cells to %s", len(cells), dir)
			if removed > 0 {
				msg += fmt.Sprintf(" (removed %d old files)", removed)
			}
			if assigned > 0 {
				msg += fmt.Sprintf("; gave %d cells a key", assigned)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), msg)
			return err
		}),
	}
	cmd.Flags().BoolVar(&noAssign, "no-assign", false, "don't give cells without a key one in the notebook")
	cmd.Flags().BoolVar(&force, "force", false, "delete cell files in DIR that the notebook has no cell for")
	return cmd
}

// cellFiles are the names of the cell files in dir.
func cellFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if _, _, ok := cellFileKind(e.Name()); ok && !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// truncateList is at most n items, with a count of the rest.
func truncateList(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return append(slices.Clone(items[:n]), fmt.Sprintf("and %d more", len(items)-n))
}
