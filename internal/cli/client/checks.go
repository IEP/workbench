package client

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// checkFlags are a check's definition as flags, shared by add and edit.
type checkFlags struct {
	columns  []string
	values   []string
	min, max int64
	maxAge   string
	sql      string
	warn     bool
}

func (f *checkFlags) bind(fs *pflag.FlagSet) {
	fs.StringSliceVarP(&f.columns, "column", "c", nil, "column checked (repeat, or comma-separate, for unique)")
	fs.StringSliceVar(&f.values, "values", nil, "accepted_values: the values allowed, comma-separated")
	fs.Int64Var(&f.min, "min", 0, "row_count: the fewest rows allowed")
	fs.Int64Var(&f.max, "max", 0, "row_count: the most rows allowed")
	fs.StringVar(&f.maxAge, "max-age", "", "freshness: the oldest allowed, e.g. 90m, 6h or 2d")
	fs.StringVar(&f.sql, "sql", "", "sql: a SELECT returning the failing rows")
	fs.BoolVar(&f.warn, "warn", false, "only warn: don't hold back what reads the table while it fails")
}

func (f *checkFlags) definition(fs *pflag.FlagSet, table, kind string) (*v1.CheckDefinition, error) {
	d := &v1.CheckDefinition{Table: table, Kind: strings.ToLower(kind), Columns: f.columns, Values: f.values, Sql: f.sql, Severity: "error"}
	if f.warn {
		d.Severity = "warn"
	}
	if fs.Changed("min") {
		d.MinRows = &f.min
	}
	if fs.Changed("max") {
		d.MaxRows = &f.max
	}
	if f.maxAge != "" {
		m, err := parseAge(f.maxAge)
		if err != nil {
			return nil, err
		}
		d.MaxAgeMinutes = &m
	}
	return d, nil
}

// parseAge reads an age in minutes: 90, 90m, 6h or 2d.
func parseAge(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	unit := int64(1)
	switch {
	case strings.HasSuffix(s, "d"):
		unit, s = 24*60, strings.TrimSuffix(s, "d")
	case strings.HasSuffix(s, "h"):
		unit, s = 60, strings.TrimSuffix(s, "h")
	case strings.HasSuffix(s, "m"):
		s = strings.TrimSuffix(s, "m")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, &Error{Message: "--max-age is a number of minutes, hours or days: 90m, 6h, 2d", Code: ExitInvalid}
	}
	return n * unit, nil
}

// checksCmd manages data checks and the webhook their alerts go to.
func (a *app) checksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "checks",
		Short: "Data checks on tables and analyses: not null, unique, accepted values, row count, freshness, SQL",
		Long: "Data checks assert something about a table or analysis. They run after each refresh of their\n" +
			"table (scheduled or not) and on demand. While a check of severity error fails, refreshes of what\n" +
			"reads its table are held back. When a check starts failing or passes again, the workspace's\n" +
			"webhook is told (see checks webhook).",
	}

	list := &cobra.Command{
		Use:   "list [TABLE]",
		Short: "List the workspace's checks, or a table's, with their latest results",
		Args:  cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.ListChecksRequest{WorkspaceId: ws}
			if len(args) == 1 {
				req.Table = args[0]
			}
			res, err := a.clients().checks.ListChecks(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			if len(res.Msg.Checks) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "no checks yet: add one with "+cmdLine("checks add TABLE KIND"))
				return err
			}
			return printChecks(cmd.OutOrStdout(), res.Msg.Checks)
		}),
	}

	var addFlags checkFlags
	add := &cobra.Command{
		Use:   "add TABLE KIND",
		Short: "Add a check on a table or analysis and run it once",
		Long: "KIND is one of:\n" +
			"  not_null         --column C: C is never null\n" +
			"  unique           --column C [--column D…]: no two rows share the columns' values\n" +
			"  accepted_values  --column C --values a,b,c: C holds only these values (or null)\n" +
			"  row_count        --min N and/or --max N\n" +
			"  freshness        --max-age 6h [--column TS]: the table was refreshed (or TS reaches) that recently;\n" +
			"                   without a column, only imports and table analyses, whose builds the workbench records\n" +
			"  sql              --sql 'SELECT …': a SELECT returning the failing rows returns none",
		Example: "  workbench checks add orders not_null -c customer_id\n" +
			"  workbench checks add orders unique -c order_id\n" +
			"  workbench checks add orders accepted_values -c status --values open,shipped,cancelled\n" +
			"  workbench checks add daily_sales row_count --min 1\n" +
			"  workbench checks add fx_rates freshness --max-age 26h\n" +
			"  workbench checks add orders sql --warn --sql \"SELECT * FROM orders WHERE total < 0\"",
		Args: cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			def, err := addFlags.definition(cmd.Flags(), args[0], args[1])
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().checks.AddCheck(ctx, connect.NewRequest(&v1.AddCheckRequest{WorkspaceId: ws, Check: def}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return printChecks(cmd.OutOrStdout(), []*v1.DataCheck{res.Msg.Check})
		}),
	}
	addFlags.bind(add.Flags())

	var editFlags checkFlags
	edit := &cobra.Command{
		Use:     "edit ID KIND",
		Short:   "Change a check's kind, parameters or severity (its table stays) and run it again",
		Long:    "Takes the same flags as add; the check's definition is replaced by what they say.",
		Example: "  workbench checks edit 3 row_count --min 100 --max 100000",
		Args:    cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id, err := checkID(args[0])
			if err != nil {
				return err
			}
			def, err := editFlags.definition(cmd.Flags(), "", args[1])
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().checks.UpdateCheck(ctx, connect.NewRequest(&v1.UpdateCheckRequest{WorkspaceId: ws, Id: id, Check: def}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return printChecks(cmd.OutOrStdout(), []*v1.DataCheck{res.Msg.Check})
		}),
	}
	editFlags.bind(edit.Flags())

	remove := &cobra.Command{
		Use:   "remove ID",
		Short: "Remove a check with its history",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id, err := checkID(args[0])
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			if _, err := a.clients().checks.RemoveCheck(ctx, connect.NewRequest(&v1.RemoveCheckRequest{WorkspaceId: ws, Id: id})); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "removed check %d\n", id)
			return err
		}),
	}

	var runID int64
	run := &cobra.Command{
		Use:   "run [TABLE] [--id ID]",
		Short: "Run checks now: one, a table's, or every check; exits 1 when any fails",
		Example: "  workbench checks run\n" +
			"  workbench checks run orders\n" +
			"  workbench checks run --id 3",
		Args: cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.RunChecksRequest{WorkspaceId: ws, Id: runID}
			if len(args) == 1 {
				req.Table = args[0]
			}
			res, err := a.clients().checks.RunChecks(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			switch {
			case a.json:
				err = printJSON(cmd.OutOrStdout(), res.Msg)
			case len(res.Msg.Checks) == 0:
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "no checks to run")
			default:
				if err := printChecks(cmd.OutOrStdout(), res.Msg.Checks); err != nil {
					return err
				}
				err = printFailures(cmd.OutOrStdout(), res.Msg.Checks)
			}
			if err != nil {
				return err
			}
			for _, c := range res.Msg.Checks {
				if s := c.GetLatest().GetStatus(); s == "fail" || s == "error" {
					return &Error{Message: res.Msg.Summary, Code: ExitFailure}
				}
			}
			return nil
		}),
	}
	run.Flags().Int64Var(&runID, "id", 0, "run only this check")

	var limit int32
	history := &cobra.Command{
		Use:   "history ID",
		Short: "A check's latest runs, newest first",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id, err := checkID(args[0])
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().checks.ListCheckRuns(ctx, connect.NewRequest(&v1.ListCheckRunsRequest{WorkspaceId: ws, CheckId: id, Limit: limit}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "RAN", "STATUS", "RESULT", "TOOK", "TRIGGER")
			for _, r := range res.Msg.Runs {
				t.row(fmtTime(r.Result.GetRanAt()), r.Result.GetStatus(), resultDetail(r.Result),
					fmt.Sprintf("%dms", r.Result.GetDurationMs()), r.Trigger)
			}
			return t.flush()
		}),
	}
	history.Flags().Int32Var(&limit, "limit", 20, "how many runs (at most 50 are kept)")

	cmd.AddCommand(list, add, edit, remove, run, history, a.checkWebhookCmd())
	return cmd
}

// checkWebhookCmd shows and sets where check alerts go (owners).
func (a *app) checkWebhookCmd() *cobra.Command {
	var setURL, secret string
	var noSecret, remove, test bool
	cmd := &cobra.Command{
		Use:   "webhook [--url URL [--secret S | --no-secret]] [--clear] [--test]",
		Short: "Show or set the webhook check alerts are posted to (owners)",
		Long: "When a check starts failing or passes again, the workbench POSTs JSON to the workspace's\n" +
			"webhook: the event, the workspace, and each check with its new result and a few failing rows.\n" +
			"With a secret, the X-Workbench-Signature header is sha256= and the hex HMAC-SHA256 of the body.\n" +
			"Failed deliveries are retried twice. Alerts aren't sent by email.",
		Example: "  workbench checks webhook\n" +
			"  workbench checks webhook --url https://hooks.example.com/workbench --secret s3cret\n" +
			"  workbench checks webhook --test\n" +
			"  workbench checks webhook --clear",
		Args: cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			c := a.clients().checks
			var w *v1.CheckWebhook
			switch {
			case remove:
				if _, err := c.SetCheckWebhook(ctx, connect.NewRequest(&v1.SetCheckWebhookRequest{WorkspaceId: ws})); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "webhook removed")
				return err
			case setURL != "":
				req := &v1.SetCheckWebhookRequest{WorkspaceId: ws, Url: setURL}
				if cmd.Flags().Changed("secret") || noSecret {
					req.Secret = &secret
				}
				res, err := c.SetCheckWebhook(ctx, connect.NewRequest(req))
				if err != nil {
					return err
				}
				w = res.Msg.Webhook
			case test:
				res, err := c.TestCheckWebhook(ctx, connect.NewRequest(&v1.TestCheckWebhookRequest{WorkspaceId: ws}))
				if err != nil {
					return err
				}
				w = res.Msg.Webhook
			default:
				res, err := c.GetCheckWebhook(ctx, connect.NewRequest(&v1.GetCheckWebhookRequest{WorkspaceId: ws}))
				if err != nil {
					return err
				}
				w = res.Msg.Webhook
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), &v1.GetCheckWebhookResponse{Webhook: w})
			}
			return printWebhook(cmd.OutOrStdout(), w)
		}),
	}
	f := cmd.Flags()
	f.StringVar(&setURL, "url", "", "set the webhook URL")
	f.StringVar(&secret, "secret", "", "with --url: sign deliveries with this secret (kept as is when not given)")
	f.BoolVar(&noSecret, "no-secret", false, "with --url: stop signing deliveries")
	f.BoolVar(&remove, "clear", false, "remove the webhook")
	f.BoolVar(&test, "test", false, "post a test delivery now")
	cmd.MarkFlagsMutuallyExclusive("secret", "no-secret")
	cmd.MarkFlagsMutuallyExclusive("url", "clear", "test")
	return cmd
}

func printWebhook(w io.Writer, h *v1.CheckWebhook) error {
	if h == nil {
		_, err := fmt.Fprintln(w, "no webhook: set one with "+cmdLine("checks webhook --url URL"))
		return err
	}
	signed := "unsigned"
	if h.HasSecret {
		signed = "signed"
	}
	last := "not delivered yet"
	if h.DeliveredAt != nil {
		last = fmtTime(h.DeliveredAt)
		if h.DeliveryStatus != nil {
			last += fmt.Sprintf(": HTTP %d", *h.DeliveryStatus)
		}
		if h.DeliveryError != nil {
			last += ": " + *h.DeliveryError
		}
	}
	_, err := fmt.Fprintf(w, "%s (%s)\nlast delivery: %s\n", printable(h.Url), signed, printable(last))
	return err
}

func checkID(s string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimPrefix(s, "#"), 10, 64)
	if err != nil || id <= 0 {
		return 0, &Error{Message: fmt.Sprintf("%q isn't a check id: see %s", s, cmdLine("checks list")), Code: ExitInvalid}
	}
	return id, nil
}

func printChecks(w io.Writer, list []*v1.DataCheck) error {
	t := newTable(w, "ID", "TABLE", "CHECK", "SEVERITY", "STATUS", "RESULT", "RAN")
	for _, c := range list {
		status := "not run"
		if l := c.GetLatest(); l != nil {
			status = l.Status
		}
		t.row(strconv.FormatInt(c.Id, 10), c.Definition.GetTable(), c.Description, c.Definition.GetSeverity(), status,
			resultDetail(c.GetLatest()), fmtTime(c.GetLatest().GetRanAt()))
	}
	return t.flush()
}

// printFailures shows the error or the failing rows of each check that didn't pass.
func printFailures(w io.Writer, list []*v1.DataCheck) error {
	for _, c := range list {
		l := c.GetLatest()
		if l == nil || l.Status == "pass" || (len(l.Sample) == 0 && l.Error == nil) {
			continue
		}
		if _, err := fmt.Fprintf(w, "\n#%d %s on %s:\n", c.Id, printable(c.Description), printable(c.Definition.GetTable())); err != nil {
			return err
		}
		lines := l.Sample
		if l.Error != nil {
			lines = []string{*l.Error}
		}
		for _, s := range lines {
			if _, err := fmt.Fprintln(w, "  "+printable(s)); err != nil {
				return err
			}
		}
	}
	return nil
}

func resultDetail(r *v1.CheckResult) string {
	switch {
	case r == nil:
		return "-"
	case r.Error != nil:
		return *r.Error
	case r.FailingRows != nil:
		if *r.FailingRows == 1 {
			return "1 failing row"
		}
		return fmt.Sprintf("%d failing rows", *r.FailingRows)
	case r.Observed != nil:
		return *r.Observed
	}
	return "-"
}
