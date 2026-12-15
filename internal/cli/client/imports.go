package client

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func (a *app) importsCmd() *cobra.Command {
	return group("imports", "Bring data into the workspace: local files, pasted text, URLs, S3 and databases", []string{"import"},
		a.importFileCmd(), a.importPasteCmd(), a.importRemoteCmd())
}

// commitFlags are shared by the draft-based imports.
type commitFlags struct {
	table   string
	dryRun  bool
	replace bool
	types   typeFlags
}

func (f *commitFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.table, "table", "", "table to create (default: the suggested name)")
	cmd.Flags().BoolVar(&f.replace, "replace", false, "replace the rows of the existing import named --table, keeping its name")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "show the preview and discard the draft instead of importing")
	f.types.add(cmd)
}

// typeFlags shape the columns of CSV, TSV, JSON-lines and Excel imports: a schema, how undeclared types
// are detected, and columns to leave out.
type typeFlags struct {
	schema, schemaFile, detection string
	exclude                       []string
}

const schemaHelp = "\n\nColumn types: --types (or --types-file) declares some or all of them by column name, in a familiar form:\n" +
	"  'id int, name string, joined date, notes'     (a column without a type, typed auto, or left out is detected)\n" +
	"  'CREATE TABLE t (id INTEGER NOT NULL, price NUMERIC(10,2))'\n" +
	"  '{\"id\": \"integer\", \"price\": \"number\"}', BigQuery/Frictionless field lists, or a JSON Schema\n" +
	"Type names from SQL, BigQuery, Spark, pandas and more resolve to string, integer, number, decimal(p,s),\n" +
	"boolean, date or timestamp. A value that doesn't fit its declared type fails the import.\n" +
	"--type-detection sets how the other columns' types are found: sample (default, from the first rows),\n" +
	"full (the whole file) or none (all text). --exclude leaves columns out; they are read as text, so\n" +
	"their values never fail the import. For Excel, columns are named by header or letter."

func (f *typeFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.schema, "types", "", "declared column types (a schema), e.g. 'id int, joined date' (csv, tsv, jsonl, xlsx)")
	fl.StringVar(&f.schemaFile, "types-file", "", "read --types from a file (SQL, JSON or a list)")
	fl.StringVar(&f.detection, "type-detection", "", "sample, full or none: how undeclared column types are found")
	fl.StringSliceVar(&f.exclude, "exclude", nil, "columns to leave out (repeat or comma-separate)")
	long := strings.TrimSpace(cmd.Long)
	if long == "" {
		long = cmd.Short + "."
	}
	cmd.Long = long + schemaHelp
}

// options are the import options the flags set, nil when none.
func (f *typeFlags) options() (*v1.ImportOptions, error) {
	if f.schema != "" && f.schemaFile != "" {
		return nil, usageError("give the column types either with --types or --types-file, not both")
	}
	o := &v1.ImportOptions{}
	set := false
	if f.schemaFile != "" {
		b, err := os.ReadFile(f.schemaFile)
		if err != nil {
			return nil, err
		}
		s := string(b)
		o.Schema, set = &s, true
	} else if f.schema != "" {
		o.Schema, set = &f.schema, true
	}
	switch f.detection {
	case "":
	case "sample", "full", "none":
		o.TypeDetection, set = &f.detection, true
	default:
		return nil, usageError("--type-detection must be sample, full or none")
	}
	if !set {
		return nil, nil
	}
	return o, nil
}

// excluded are the column choices leaving out the --exclude columns, matched to the preview's columns
// by name (exactly, else ignoring case) or key (an Excel column letter).
func (f *typeFlags) excluded(cols []*v1.PreviewColumn) ([]*v1.ColumnChoice, error) {
	var out []*v1.ColumnChoice
	no := false
	for _, name := range f.exclude {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		i := slices.IndexFunc(cols, func(c *v1.PreviewColumn) bool { return c.Name == name })
		if i < 0 {
			i = slices.IndexFunc(cols, func(c *v1.PreviewColumn) bool {
				return strings.EqualFold(c.Name, name) || strings.EqualFold(c.Key, name)
			})
		}
		if i < 0 {
			names := make([]string, len(cols))
			for j, c := range cols {
				names[j] = c.Name
			}
			return nil, usageError("--exclude %s: no such column (the columns: %s)", name, strings.Join(names, ", "))
		}
		out = append(out, &v1.ColumnChoice{Key: cols[i].Key, Include: &no})
	}
	return out, nil
}

func (a *app) importFileCmd() *cobra.Command {
	var cf commitFlags
	cmd := &cobra.Command{
		Use:   "file PATH",
		Short: "Import a local file (CSV, TSV, JSON lines, Parquet or Excel) into a table",
		Example: "  workbench imports file ./orders.csv --table orders\n" +
			"  workbench imports file ./orders.csv --types 'id int, placed date, amount decimal(10,2)' --exclude notes\n" +
			"  workbench imports file ./events.jsonl --types-file events.schema.json --type-detection full\n" +
			"  workbench imports file ./budget.xlsx --dry-run",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			p, err := a.clients().upload(ctx, ws, args[0])
			if err != nil {
				return err
			}
			return a.finishImport(ctx, cmd, ws, p, cf)
		}),
	}
	cf.add(cmd)
	return cmd
}

func (a *app) importRemoteCmd() *cobra.Command {
	var cf commitFlags
	var kind, url, format, conn, schema, remoteTable string
	cmd := &cobra.Command{
		Use:   "remote --kind url|s3|postgresql|mysql ...",
		Short: "Import a copy of a web URL, S3 objects, or a PostgreSQL / MySQL table",
		Long: "Import from a remote source: the data is copied now; refresh it later with tables refresh or a\n" +
			"schedule.\n" +
			"Database and private S3 imports use a connection made in the web UI (--connection NAME or id).",
		Example: "  workbench imports remote --kind url --url https://example.com/data/cities.csv --table cities\n" +
			"  workbench imports remote --kind s3 --url 's3://bucket/events/*.parquet' --connection lake --table events\n" +
			"  workbench imports remote --kind postgresql --connection crm --schema public --remote-table accounts",
		Args: cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			spec := &v1.RemoteSpec{Kind: kind}
			switch kind {
			case "url", "s3":
				if url == "" {
					return usageError("--url is required for --kind %s", kind)
				}
				spec.Url = &url
				if format != "" {
					spec.Format = &format
				}
			case "postgresql", "mysql":
				if conn == "" || remoteTable == "" {
					return usageError("--connection and --remote-table are required for --kind %s", kind)
				}
				spec.Table = &remoteTable
				if schema != "" {
					spec.Schema = &schema
				}
			default:
				return usageError("--kind must be url, s3, postgresql or mysql")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			if conn != "" {
				id, err := a.connectionID(ctx, ws, conn)
				if err != nil {
					return err
				}
				spec.ConnectionId = &id
			}
			res, err := a.clients().imports.CreateRemoteImport(ctx, connect.NewRequest(&v1.CreateRemoteImportRequest{WorkspaceId: ws, Spec: spec}))
			if err != nil {
				return err
			}
			return a.finishImport(ctx, cmd, ws, res.Msg.Preview, cf)
		}),
	}
	cf.add(cmd)
	f := cmd.Flags()
	f.StringVar(&kind, "kind", "", "url, s3, postgresql or mysql")
	f.StringVar(&url, "url", "", "url and s3: the file or object URL (s3 accepts globs)")
	f.StringVar(&format, "format", "", "url and s3: csv, tsv, jsonl or parquet (default: from the name)")
	f.StringVar(&conn, "connection", "", "connection name or id (databases; s3 with credentials)")
	f.StringVar(&schema, "schema", "", "postgresql: schema (default public)")
	f.StringVar(&remoteTable, "remote-table", "", "postgresql and mysql: the table or view to read")
	return cmd
}

// finishImport shows a draft's preview, then commits it (or discards it with --dry-run).
func (a *app) finishImport(ctx context.Context, cmd *cobra.Command, ws int64, p *v1.ImportPreview, cf commitFlags) error {
	if p == nil {
		return &Error{Code: ExitFailure, Message: "the server returned no preview"}
	}
	draftID := p.DraftId
	discard := func() {
		_, _ = a.clients().imports.DiscardImport(context.WithoutCancel(ctx), connect.NewRequest(&v1.DiscardImportRequest{WorkspaceId: ws, DraftId: draftID}))
	}
	opts, err := cf.types.options()
	if err != nil {
		discard()
		return err
	}
	if opts != nil {
		// Preview again with the type options, so the preview (and any schema error) is what's imported.
		res, err := a.clients().imports.PreviewImport(ctx, connect.NewRequest(&v1.PreviewImportRequest{WorkspaceId: ws, DraftId: draftID, Options: opts}))
		if err != nil {
			discard()
			return err
		}
		p = res.Msg.Preview
	}
	if p.Error != nil && *p.Error != "" {
		discard()
		return usageError("the import can't be read: %s", *p.Error)
	}
	if cf.dryRun {
		discard()
		if a.json {
			return printJSON(cmd.OutOrStdout(), p)
		}
		return writePreview(cmd.OutOrStdout(), p)
	}
	if !a.json {
		// The preview on stderr is commentary: failing to show it doesn't stop the import.
		_ = writePreview(cmd.ErrOrStderr(), p)
	}
	table := cf.table
	if table == "" && cf.replace {
		discard()
		return usageError("--replace needs --table: the import whose rows to replace")
	}
	if table == "" {
		table = p.SuggestedTable
	}
	columns, err := cf.types.excluded(p.Columns)
	if err != nil {
		discard()
		return err
	}
	res, err := a.clients().imports.CommitImport(ctx, connect.NewRequest(&v1.CommitImportRequest{
		WorkspaceId: ws, DraftId: p.DraftId, Table: table, Options: opts, Columns: columns, Replace: cf.replace,
	}))
	if err != nil {
		discard()
		return err
	}
	if a.json {
		return printJSON(cmd.OutOrStdout(), res.Msg)
	}
	return writeImported(cmd.OutOrStdout(), res.Msg.Source, res.Msg.Rows, res.Msg.Warnings, cf.replace)
}

func writePreview(w io.Writer, p *v1.ImportPreview) error {
	fmt.Fprintf(w, "preview of %s (%s, %s): suggested table %s\n", orDash(p.FileName), p.Kind, p.Format, p.SuggestedTable)
	if p.Partial {
		fmt.Fprintln(w, "only part of the source was read for the preview")
	}
	for _, n := range p.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
	t := newTable(w, "COLUMN", "TYPE", "NULLS", "ERRORS", "EXAMPLES")
	for _, c := range p.Columns {
		typ := c.Type
		if c.DetectedType != "" && c.DetectedType != c.Type {
			typ += " (detected " + c.DetectedType + ")"
		}
		t.row(c.Name, typ, fmtOptInt(c.Nulls), fmtOptInt(c.Errors), truncate(strings.Join(c.Examples, ", "), 60))
	}
	return t.flush()
}

func writeImported(w io.Writer, s *v1.Source, rows int64, warnings []string, replaced bool) error {
	name := "?"
	if s != nil {
		name = s.Table
	}
	if replaced {
		fmt.Fprintf(w, "replaced the rows of %s: now %d rows\n", name, rows)
	} else {
		fmt.Fprintf(w, "imported %d rows into %s\n", rows, name)
	}
	for _, warn := range warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
	return nil
}

func (a *app) importPasteCmd() *cobra.Command {
	var table, format, file string
	var replace bool
	var tf typeFlags
	cmd := &cobra.Command{
		Use:   "paste --table NAME [--format csv|tsv|jsonl] [PATH | --file PATH | -]",
		Short: "Create a table from CSV, TSV or JSON-lines text (csv and tsv with a header row)",
		Long: "Create a table from CSV, TSV or JSON-lines text, read from a file (PATH or --file PATH) or\n" +
			"from stdin (-). Without --format, a file's extension (.csv, .tsv, .jsonl, .ndjson) gives the\n" +
			"format; anything else is read as csv.",
		Example: "  printf 'city,population\\nBerlin,3850000\\n' | workbench imports paste --table cities -\n" +
			"  workbench imports paste --table events events.jsonl\n" +
			"  workbench imports paste --table events --format jsonl --file events.txt",
		Args: cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if table == "" {
				return usageError("--table is required")
			}
			path, err := pasteSource(args, file)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("format") {
				if f := pasteFormatFromExt(path); f != "" {
					format = f
				}
			}
			switch format {
			case "csv", "tsv", "jsonl":
			default:
				return usageError("--format must be csv, tsv or jsonl")
			}
			data, err := readText(cmd, nil, path)
			if err != nil {
				return err
			}
			opts, err := tf.options()
			if err != nil {
				return err
			}
			// Pasted text has no preview: columns are named as the source names them.
			var columns []*v1.ColumnChoice
			no := false
			for _, name := range tf.exclude {
				if name = strings.TrimSpace(name); name != "" {
					columns = append(columns, &v1.ColumnChoice{Key: name, Include: &no})
				}
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().imports.PasteImport(ctx, connect.NewRequest(&v1.PasteImportRequest{
				WorkspaceId: ws, Table: table, Format: format, Data: data, Options: opts, Columns: columns, Replace: replace,
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeImported(cmd.OutOrStdout(), res.Msg.Source, res.Msg.Rows, res.Msg.Warnings, replace)
		}),
	}
	cmd.Flags().StringVar(&table, "table", "", "table to create")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace the rows of the existing import named --table, keeping its name")
	cmd.Flags().StringVar(&format, "format", "csv", "csv, tsv or jsonl (default: from the file's extension, else csv)")
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the data from a file (- for stdin)")
	tf.add(cmd)
	return cmd
}

// pasteSource is where paste reads its data: the PATH argument or --file (- is stdin), not both.
func pasteSource(args []string, file string) (string, error) {
	switch {
	case len(args) == 1 && file != "":
		return "", usageError("give the data either as PATH or with --file, not both")
	case len(args) == 1:
		return args[0], nil
	case file != "":
		return file, nil
	}
	return "", usageError("no data given: pass a file PATH, --file PATH, or - for stdin")
}

// pasteFormatFromExt is the paste format a file name implies, or "" when it implies none.
func pasteFormatFromExt(path string) string {
	switch f := formatFromExt(path); f {
	case "csv", "tsv", "jsonl":
		return f
	}
	return ""
}

// connectionID resolves a connection given by id or name.
func (a *app) connectionID(ctx context.Context, ws int64, ref string) (int64, error) {
	res, err := a.clients().conns.ListConnections(ctx, connect.NewRequest(&v1.ListConnectionsRequest{WorkspaceId: ws}))
	if err != nil {
		return 0, err
	}
	for _, c := range res.Msg.Connections {
		if c.Name == ref || strconv.FormatInt(c.Id, 10) == ref {
			return c.Id, nil
		}
	}
	return 0, &Error{Code: ExitNotFound, Message: fmt.Sprintf("no connection %q (see: %s; connections are created in the web UI)", ref, cmdLine("connections list"))}
}

func (a *app) connectionsCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List connections for remote imports (they are created in the web UI)",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().conns.ListConnections(ctx, connect.NewRequest(&v1.ListConnectionsRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "ID", "NAME", "KIND", "PARAMS")
			for _, c := range res.Msg.Connections {
				var ps []string
				for _, k := range sortedKeys(c.Params) {
					ps = append(ps, k+"="+c.Params[k])
				}
				t.row(strconv.FormatInt(c.Id, 10), c.Name, c.Kind, orDash(strings.Join(ps, " ")))
			}
			return t.flush()
		}),
	}
	return group("connections", "Connections to databases and S3 (read-only here)", []string{"connection", "conn"}, list)
}
