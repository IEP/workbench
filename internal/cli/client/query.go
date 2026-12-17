package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

const (
	// The rows the UI asks for when it runs a notebook cell (web/src/lib/query-runner.ts). The server
	// keeps a cell's result under the row limit it ran with, so `cells run` asks for as many: the open
	// notebook can then show the result.
	uiCellRows    = 10_000
	defaultLimit  = 100
	maxTableLimit = 500
	maxCellWidth  = 120
)

func (a *app) queryCmd() *cobra.Command {
	var file string
	var params []string
	var limit int64

	run := &cobra.Command{
		Use:   "run [SQL | -]",
		Short: "Run SQL and print the rows (an aligned table, or NDJSON with --json)",
		Long: "Run SQL (DuckDB) against the workspace's database. Rows print as an aligned table, or with\n" +
			"--json as one JSON object per line keyed by column name. Truncation and the row count go to\n" +
			"stderr. Ctrl-C stops the query on the server.",
		Example: "  workbench query run 'SELECT count(*) FROM orders'\n" +
			"  workbench query run --param country=DE 'SELECT * FROM orders WHERE country = {country:VARCHAR}'\n" +
			"  workbench query run --file report.sql --limit 500\n" +
			"  echo 'SELECT 1' | workbench query run -",
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			sql, err := readText(cmd, args, file)
			if err != nil {
				return err
			}
			p, err := parseParams(params)
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			return a.runQuery(ctx, cmd, &v1.RunQueryRequest{WorkspaceId: ws, Sql: sql, Params: p}, limit)
		}),
	}
	run.Flags().StringVarP(&file, "file", "f", "", "read the SQL from a file (- for stdin)")
	run.Flags().StringArrayVarP(&params, "param", "p", nil, "value for a {name:Type} placeholder, as name=value (repeatable)")
	run.Flags().Int64VarP(&limit, "limit", "n", defaultLimit, "rows to return (at most 500 unless --json)")

	var eFile string
	var eParams []string
	estimate := &cobra.Command{
		Use:     "estimate [SQL | -]",
		Short:   "Estimate the rows a query would read, without running it",
		Example: "  workbench query estimate 'SELECT * FROM events WHERE day = today()'",
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			sql, err := readText(cmd, args, eFile)
			if err != nil {
				return err
			}
			p, err := parseParams(eParams)
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().query.EstimateQuery(ctx, connect.NewRequest(&v1.EstimateQueryRequest{WorkspaceId: ws, Sql: sql, Params: p}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeEstimate(cmd.OutOrStdout(), res.Msg)
		}),
	}
	estimate.Flags().StringVarP(&eFile, "file", "f", "", "read the SQL from a file (- for stdin)")
	estimate.Flags().StringArrayVarP(&eParams, "param", "p", nil, "value for a {name:Type} placeholder, as name=value (repeatable)")

	return group("query", "Run, check, estimate and export SQL", []string{"q"}, run, a.checkCmd(), estimate, a.exportCmd())
}

// runQuery streams a query's result to stdout: an aligned table, or NDJSON with --json.
func (a *app) runQuery(ctx context.Context, cmd *cobra.Command, req *v1.RunQueryRequest, limit int64) error {
	return a.runQueryShowing(ctx, cmd, req, limit, limit)
}

// runQueryShowing runs the query for up to fetch rows and prints the first limit of them. The rest are
// read and dropped: the server keeps a cell's result only once it has all been sent.
func (a *app) runQueryShowing(ctx context.Context, cmd *cobra.Command, req *v1.RunQueryRequest, fetch, limit int64) error {
	if limit <= 0 {
		return usageError("--limit must be positive")
	}
	if !a.json && limit > maxTableLimit {
		return usageError("--limit is at most %d for table output; use --json for more, or query export for whole results", maxTableLimit)
	}
	fetch = max(fetch, limit)
	req.Limit = &fetch
	qid := newQueryID()
	req.QueryId = &qid

	stream, err := a.clients().query.RunQuery(ctx, connect.NewRequest(req))
	if err != nil {
		return err
	}
	// The stream is only read: what went wrong is in stream.Err, not in closing it.
	defer func() { _ = stream.Close() }()

	out := cmd.OutOrStdout()
	var res queryResult
	var seen int64 // rows received, printed or not
	for stream.Receive() {
		switch ev := stream.Msg().Event.(type) {
		case *v1.RunQueryResponse_Header:
			res.cols = ev.Header.Columns
		case *v1.RunQueryResponse_Rows:
			for _, r := range ev.Rows.JsonRows {
				if seen++; seen > limit {
					continue
				}
				vals, err := parseRow(r)
				if err != nil {
					return err
				}
				if a.json {
					line, err := rowObject(res.cols, vals)
					if err != nil {
						return err
					}
					if _, err := fmt.Fprintf(out, "%s\n", line); err != nil {
						return err
					}
					continue
				}
				res.rows = append(res.rows, vals)
			}
		case *v1.RunQueryResponse_Done:
			res.done = ev.Done
		case *v1.RunQueryResponse_Error:
			return streamError("query failed", ev.Error)
		}
	}
	if err := stream.Err(); err != nil {
		if ctx.Err() != nil {
			a.cancelQuery(req.WorkspaceId, qid)
		}
		return err
	}
	if res.done == nil {
		return &Error{Code: ExitFailure, Message: "the result stream ended early; the rows shown may be incomplete"}
	}
	if !a.json {
		if err := writeRows(out, res.cols, res.rows); err != nil {
			return err
		}
	}
	done := res.done
	if seen > limit {
		done = &v1.ResultDone{Rows: limit, Truncated: true}
	}
	fmt.Fprintln(cmd.ErrOrStderr(), resultSummary(done, limit))
	return nil
}

type queryResult struct {
	cols []string
	rows [][]json.RawMessage
	done *v1.ResultDone
}

// cancelQuery asks the server to stop a query after the client gave up on it.
func (a *app) cancelQuery(ws int64, qid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = a.clients().query.CancelQuery(ctx, connect.NewRequest(&v1.CancelQueryRequest{WorkspaceId: ws, QueryId: qid}))
}

func streamError(prefix string, e *v1.StreamError) error {
	msg := prefix + ": " + e.Message
	if e.Code != "" {
		msg += " (" + e.Code + " error)"
	}
	return &Error{Code: ExitInvalid, Message: msg}
}

func resultSummary(d *v1.ResultDone, limit int64) string {
	noun := "rows"
	if d.Rows == 1 {
		noun = "row"
	}
	if d.Truncated {
		return fmt.Sprintf("(%d %s; truncated at --limit %d, more rows exist: aggregate, filter or raise --limit)", d.Rows, noun, limit)
	}
	return fmt.Sprintf("(%d %s)", d.Rows, noun)
}

// writeRows prints rows as an aligned table; long values are cut (use --json for exact values).
func writeRows(w io.Writer, cols []string, rows [][]json.RawMessage) error {
	t := newTable(w, cols...)
	for _, r := range rows {
		cells := make([]string, len(cols))
		for i := range cells {
			if i < len(r) {
				cells[i] = truncate(oneLine(cellText(r[i])), maxCellWidth)
			} else {
				cells[i] = "NULL"
			}
		}
		t.row(cells...)
	}
	return t.flush()
}

func (a *app) checkCmd() *cobra.Command {
	var file, cell string
	cmd := &cobra.Command{
		Use:   "check [SQL | -]",
		Short: "Check SQL without running it: syntax, and that its tables, columns and functions exist",
		Long: "Check SQL without running it: DuckDB parses and binds it as `query run` would with your role,\n" +
			"and nothing runs. Prints ok, or exits 1 with each problem as LINE:COLUMN: Kind: message.\n" +
			"Warnings (Kind Warning) go to stderr and don't fail the check.\n" +
			"{name:Type} placeholders need no values. With --cell, the SQL is that notebook cell's text:\n" +
			"the cells it reads by name are compiled in.",
		Example: "  workbench query check 'SELECT regoin FROM orders'\n" +
			"  workbench query check --file report.sql\n" +
			"  workbench query check --cell 42 'SELECT * FROM revenue_by_region'",
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			sql, err := readText(cmd, args, file)
			if err != nil {
				return err
			}
			req := &v1.CheckQueryRequest{Sql: sql}
			if cell != "" {
				id, err := parseID("cell", cell)
				if err != nil {
					return err
				}
				req.CellId = &id
			}
			if req.WorkspaceId, err = a.workspaceID(ctx); err != nil {
				return err
			}
			res, err := a.clients().query.CheckQuery(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			// Warnings (a cell named like a table it reads) don't keep it from running.
			var problems []*v1.QueryProblem
			for _, p := range res.Msg.Problems {
				if p.Kind == problemWarning {
					if !a.json {
						fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+formatProblem(p))
					}
				} else {
					problems = append(problems, p)
				}
			}
			if a.json {
				if err := printJSON(cmd.OutOrStdout(), res.Msg); err != nil {
					return err
				}
			} else if len(problems) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "ok")
			}
			if len(problems) == 0 {
				return nil
			}
			lines := make([]string, len(problems))
			for i, p := range problems {
				lines[i] = formatProblem(p)
			}
			return &Error{Message: strings.Join(lines, "\n"), Code: ExitFailure}
		}),
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the SQL from a file (- for stdin)")
	cmd.Flags().StringVar(&cell, "cell", "", "notebook cell id the SQL is the text of (cells it reads are compiled in)")
	return cmd
}

// problemWarning is the kind of a problem that doesn't keep the SQL from running.
const problemWarning = "Warning"

// formatProblem is a problem as LINE:COLUMN: Kind: message, the way compilers write them.
func formatProblem(p *v1.QueryProblem) string {
	at := ""
	if p.Line != nil {
		at = fmt.Sprintf("%d:%d: ", p.GetLine(), p.GetColumn())
	}
	return at + p.Kind + ": " + printable(p.Message)
}

func writeEstimate(w io.Writer, e *v1.EstimateQueryResponse) error {
	if !e.Known {
		fmt.Fprintln(w, "no estimate available")
	} else {
		fmt.Fprintf(w, "reads at least %d rows", e.Rows)
		if e.Large {
			fmt.Fprint(w, " (large: filter, aggregate or limit before running it)")
		}
		fmt.Fprintln(w)
	}
	if e.Note != nil && *e.Note != "" {
		fmt.Fprintf(w, "note: %s\n", *e.Note)
	}
	if len(e.Tables) == 0 {
		return nil
	}
	t := newTable(w, "TABLE", "ESTIMATED ROWS")
	for _, tb := range e.Tables {
		t.row(tb.Table, strconv.FormatInt(tb.Rows, 10))
	}
	return t.flush()
}

func newQueryID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "cli-" + hex.EncodeToString(b)
}

func (a *app) exportCmd() *cobra.Command {
	var file, format, output string
	var params []string
	cmd := &cobra.Command{
		Use:   "export [SQL | -] -o PATH",
		Short: "Write a query's whole result to a file (csv, tsv, jsonl or parquet)",
		Long: "Write a query's whole result to a file. The file appears only when the export succeeded; an\n" +
			"error never leaves a partial file behind.",
		Example: "  workbench query export 'SELECT * FROM orders' --format parquet -o orders.parquet",
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("format") && output != "" {
				if f := formatFromExt(output); f != "" {
					format = f
				}
			}
			switch format {
			case "csv", "tsv", "jsonl", "parquet":
			default:
				return usageError("--format must be csv, tsv, jsonl or parquet")
			}
			sql, err := readText(cmd, args, file)
			if err != nil {
				return err
			}
			p, err := parseParams(params)
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			path, n, err := a.export(ctx, &v1.ExportQueryRequest{WorkspaceId: ws, Sql: sql, Format: format, Params: p}, output)
			if err != nil {
				return err
			}
			if a.json {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"path": path, "bytes": n})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (%d bytes)\n", path, n)
			return err
		}),
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the SQL from a file (- for stdin)")
	cmd.Flags().StringVar(&format, "format", "csv", "csv, tsv, jsonl or parquet (default from the -o extension, else csv)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "file to write (default: the server's file name in the current directory)")
	cmd.Flags().StringArrayVarP(&params, "param", "p", nil, "value for a {name:Type} placeholder, as name=value (repeatable)")
	return cmd
}

func formatFromExt(path string) string {
	switch ext := filepath.Ext(path); ext {
	case ".csv", ".tsv", ".jsonl", ".parquet":
		return ext[1:]
	case ".ndjson":
		return "jsonl"
	}
	return ""
}

// export streams the result into a temporary file next to the destination and renames it into
// place only once the whole stream arrived.
func (a *app) export(ctx context.Context, req *v1.ExportQueryRequest, output string) (string, int64, error) {
	qid := newQueryID()
	req.QueryId = &qid
	stream, err := a.clients().query.ExportQuery(ctx, connect.NewRequest(req))
	if err != nil {
		return "", 0, err
	}
	// The stream is only read: what went wrong is in stream.Err, not in closing it.
	defer func() { _ = stream.Close() }()

	var tmp *os.File
	var n int64
	fail := func(err error) (string, int64, error) {
		// The partial file is thrown away, so failing to close or remove it adds nothing to err.
		if tmp != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
		return "", 0, err
	}
	for stream.Receive() {
		switch ev := stream.Msg().Event.(type) {
		case *v1.ExportQueryResponse_Header:
			if output == "" {
				output = filepath.Base(orDefault(ev.Header.Filename, "result."+req.Format))
			}
			if tmp == nil {
				tmp, err = os.CreateTemp(filepath.Dir(output), "."+filepath.Base(output)+".*.part")
				if err != nil {
					return fail(err)
				}
			}
		case *v1.ExportQueryResponse_Chunk:
			if tmp == nil {
				return fail(&Error{Code: ExitFailure, Message: "export stream sent data before its header"})
			}
			m, err := tmp.Write(ev.Chunk)
			n += int64(m)
			if err != nil {
				return fail(err)
			}
		}
	}
	if err := stream.Err(); err != nil {
		if ctx.Err() != nil {
			a.cancelQuery(req.WorkspaceId, qid)
		}
		return fail(err)
	}
	if tmp == nil {
		return fail(&Error{Code: ExitFailure, Message: "the export stream ended without a file"})
	}
	if err := tmp.Chmod(0o644); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp.Name(), output); err != nil {
		_ = os.Remove(tmp.Name()) // the rename's error is the one to report
		return "", 0, err
	}
	return output, n, nil
}
