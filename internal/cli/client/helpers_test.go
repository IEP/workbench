package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

type fakeLister struct {
	list []*v1.Workspace
	err  error
}

func (f fakeLister) ListWorkspaces(context.Context, *connect.Request[v1.ListWorkspacesRequest]) (*connect.Response[v1.ListWorkspacesResponse], error) {
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&v1.ListWorkspacesResponse{Workspaces: f.list}), nil
}

func TestResolveWorkspace(t *testing.T) {
	sales := &v1.Workspace{Id: 1, Slug: "sales", Name: "Sales"}
	ops := &v1.Workspace{Id: 2, Slug: "ops", Name: "Ops"}
	numeric := &v1.Workspace{Id: 3, Slug: "2024", Name: "Archive"}
	tests := []struct {
		name    string
		list    []*v1.Workspace
		ref     string
		want    int64
		code    int
		errText string
	}{
		{name: "only one", list: []*v1.Workspace{sales}, want: 1},
		{name: "by slug", list: []*v1.Workspace{sales, ops}, ref: "ops", want: 2},
		{name: "by id", list: []*v1.Workspace{sales, ops}, ref: "1", want: 1},
		{name: "slug wins over id", list: []*v1.Workspace{sales, ops, numeric}, ref: "2024", want: 3},
		{name: "trimmed", list: []*v1.Workspace{sales, ops}, ref: " sales ", want: 1},
		{name: "several", list: []*v1.Workspace{sales, ops}, code: ExitInvalid, errText: "2  ops  (Ops)"},
		{name: "none", list: nil, code: ExitNotFound, errText: "not a member"},
		{name: "unknown", list: []*v1.Workspace{sales}, ref: "nope", code: ExitNotFound, errText: `no workspace "nope"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws, err := resolveWorkspace(context.Background(), fakeLister{list: tt.list}, tt.ref)
			if tt.errText != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errText) || ExitCode(err) != tt.code {
					t.Fatalf("err = %v (code %d), want %q (code %d)", err, ExitCode(err), tt.errText, tt.code)
				}
				return
			}
			if err != nil || ws.Id != tt.want {
				t.Fatalf("got %v, %v; want id %d", ws, err, tt.want)
			}
		})
	}
}

func TestResolveWorkspaceRPCError(t *testing.T) {
	_, err := resolveWorkspace(context.Background(), fakeLister{err: connect.NewError(connect.CodeUnauthenticated, errors.New("token expired"))}, "")
	err = describeError(err, "http://x")
	if ExitCode(err) != ExitAuth || !strings.Contains(err.Error(), "token expired") || !strings.Contains(err.Error(), envToken) {
		t.Fatalf("got %v", err)
	}
}

func TestDescribeError(t *testing.T) {
	tests := []struct {
		err  error
		code int
		text string
	}{
		{connect.NewError(connect.CodeNotFound, errors.New("no table x")), ExitNotFound, "not found: no table x"},
		{connect.NewError(connect.CodePermissionDenied, errors.New("viewers can't")), ExitAuth, "permission denied"},
		{connect.NewError(connect.CodeInvalidArgument, errors.New("bad sql")), ExitInvalid, "bad sql"},
		{connect.NewError(connect.CodeUnavailable, errors.New("dial tcp: refused")), ExitUnavailable, "cannot reach the workbench server at http://h"},
		{connect.NewError(connect.CodeInternal, errors.New("boom")), ExitFailure, "server error (internal): boom"},
		{context.Canceled, ExitCanceled, "canceled"},
		{errors.New("plain"), ExitFailure, "plain"},
		{usageError("bad flag"), ExitInvalid, "bad flag"},
	}
	for _, tt := range tests {
		err := describeError(tt.err, "http://h")
		if ExitCode(err) != tt.code || !strings.Contains(err.Error(), tt.text) {
			t.Errorf("%v: got %q (code %d), want %q (code %d)", tt.err, err, ExitCode(err), tt.text, tt.code)
		}
	}
	if ExitCode(nil) != 0 {
		t.Error("nil error should exit 0")
	}
}

func TestCellText(t *testing.T) {
	tests := map[string]string{
		`"abc"`:                  "abc",
		`null`:                   "NULL",
		`"18446744073709551615"`: "18446744073709551615",
		`12.50`:                  "12.50",
		`[1, 2]`:                 "[1,2]",
		`{"a": "b"}`:             `{"a":"b"}`,
		`true`:                   "true",
	}
	for in, want := range tests {
		if got := cellText(json.RawMessage(in)); got != want {
			t.Errorf("cellText(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestRowObject(t *testing.T) {
	tests := []struct {
		cols []string
		row  string
		want string
	}{
		{[]string{"id", "name"}, `["12345678901234567890", "a"]`, `{"id":"12345678901234567890","name":"a"}`},
		{[]string{"z", "a"}, `[1, null]`, `{"z":1,"a":null}`},
		{[]string{"x", "missing"}, `[1.5]`, `{"x":1.5,"missing":null}`},
		{[]string{`we"ird`}, `[[1, 2]]`, `{"we\"ird":[1,2]}`},
	}
	for _, tt := range tests {
		vals, err := parseRow(tt.row)
		if err != nil {
			t.Fatal(err)
		}
		got, err := rowObject(tt.cols, vals)
		if err != nil || string(got) != tt.want {
			t.Errorf("rowObject(%v, %s) = %s, %v; want %s", tt.cols, tt.row, got, err, tt.want)
		}
	}
	if _, err := parseRow("not json"); err == nil {
		t.Error("want an error for a bad row")
	}
}

func TestWriteRows(t *testing.T) {
	var rows [][]json.RawMessage
	for _, r := range []string{`[1, "Berlin"]`, `[22, "line\nbreak\there"]`, `[null, "` + strings.Repeat("x", 200) + `"]`} {
		vals, _ := parseRow(r)
		rows = append(rows, vals)
	}
	var b bytes.Buffer
	if err := writeRows(&b, []string{"id", "city"}, rows); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %q", b.String())
	}
	if lines[0] != "id    city" || lines[1] != "1     Berlin" || lines[2] != `22    line\nbreak\there` {
		t.Errorf("unexpected table:\n%s", b.String())
	}
	if !strings.HasPrefix(lines[3], "NULL  xxx") || !strings.HasSuffix(lines[3], "…") {
		t.Errorf("long value not cut: %q", lines[3])
	}
}

func TestResultSummary(t *testing.T) {
	if got := resultSummary(&v1.ResultDone{Rows: 1}, 100); got != "(1 row)" {
		t.Errorf("got %q", got)
	}
	if got := resultSummary(&v1.ResultDone{Rows: 100, Truncated: true}, 100); !strings.Contains(got, "truncated at --limit 100") {
		t.Errorf("got %q", got)
	}
}

func TestChartArgs(t *testing.T) {
	cols := []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"revenue"}, "revenue"},
		{[]string{"revenue, orders"}, "revenue|orders"},
		{[]string{"a", "b,c", " ,"}, "a|b|c"},
	}
	for _, tt := range cols {
		if got := strings.Join(splitColumns(tt.in), "|"); got != tt.want {
			t.Errorf("splitColumns(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	for _, typ := range chartTypes() {
		if err := checkChartType(typ); err != nil {
			t.Errorf("%s: %v", typ, err)
		}
	}
	if err := checkChartType("donut"); err == nil || !strings.Contains(err.Error(), "heatmap") {
		t.Errorf("donut: %v", err)
	}
}

func TestChartFlagsParsed(t *testing.T) {
	tests := []struct {
		args    []string
		want    string
		wantErr string
	}{
		{args: nil, want: "source=- type=- x=- y="},
		{args: []string{"--source", "41", "--type", "Line", "--x", "month", "--y", "a,b", "--y", "c"}, want: "source=41 type=line x=month y=a|b|c"},
		{args: []string{"--x", ""}, want: "source=- type=- x= y="},
		{args: []string{"--source", "abc"}, wantErr: "bad cell id"},
		{args: []string{"--type", "donut"}, wantErr: "unknown chart type"},
		{
			args: []string{"--x-label", "Month", "--y-label", "", "--label", "rev=Revenue = net", "--label", "n="},
			want: "source=- type=- x=- y= xl=Month yl= labels=map[n: rev:Revenue = net]",
		},
		{args: []string{"--label", "Revenue"}, wantErr: "--label wants COL=NAME"},
		{args: []string{"--label", "=Revenue"}, wantErr: "--label wants COL=NAME"},
	}
	for _, tt := range tests {
		var f chartFlags
		cmd := &cobra.Command{}
		f.add(cmd)
		if err := cmd.ParseFlags(tt.args); err != nil {
			t.Fatal(err)
		}
		a, err := f.parsed(cmd)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%v: err = %v, want %q", tt.args, err, tt.wantErr)
			}
			continue
		}
		got := "source=" + ptrText(a.source) + " type=" + ptrText(a.typ) + " x=" + ptrText(a.x) + " y=" + strings.Join(a.y, "|")
		if a.xLabel != nil || a.yLabel != nil || a.labels != nil {
			got += " xl=" + ptrText(a.xLabel) + " yl=" + ptrText(a.yLabel) + fmt.Sprintf(" labels=%v", a.labels)
		}
		if err != nil || got != tt.want {
			t.Errorf("%v: got %q, %v; want %q", tt.args, got, err, tt.want)
		}
	}
}

func ptrText[T any](p *T) string {
	if p == nil {
		return "-"
	}
	b, _ := json.Marshal(*p)
	return strings.Trim(string(b), `"`)
}

func TestParseParams(t *testing.T) {
	m, err := parseParams([]string{"country=DE", "q=a=b", "empty="})
	if err != nil || m["country"] != "DE" || m["q"] != "a=b" || m["empty"] != "" || len(m) != 3 {
		t.Fatalf("got %v, %v", m, err)
	}
	for _, bad := range []string{"novalue", "=x"} {
		if _, err := parseParams([]string{bad}); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestReadText(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("from stdin"))
	if got, err := readText(cmd, []string{"-"}, ""); err != nil || got != "from stdin" {
		t.Errorf("stdin: %q %v", got, err)
	}
	if got, err := readText(cmd, []string{"SELECT", "1"}, ""); err != nil || got != "SELECT 1" {
		t.Errorf("args: %q %v", got, err)
	}
	if _, err := readText(cmd, nil, ""); err == nil {
		t.Error("nothing given: want an error")
	}
	if _, err := readText(cmd, []string{"x"}, "f.sql"); err == nil {
		t.Error("both given: want an error")
	}
}

func TestEnumName(t *testing.T) {
	tests := map[string]string{
		enumName(v1.TableKind_TABLE_KIND_SOURCE):                 "source",
		enumName(v1.Role_ROLE_OWNER):                             "owner",
		enumName(v1.CellKind_CELL_KIND_MARKDOWN):                 "markdown",
		enumName(v1.Materialization_MATERIALIZATION_TABLE):       "table",
		enumName(v1.Materialization_MATERIALIZATION_UNSPECIFIED): "unspecified",
	}
	for got, want := range tests {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func chartConfig(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRenderMarkdown(t *testing.T) {
	name := "monthly"
	nb := &v1.GetNotebookResponse{
		Notebook: &v1.Notebook{Id: 12, Title: "Revenue", Params: map[string]string{"country": "DE"}},
		Cells: []*v1.Cell{
			{Id: 40, Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: "Revenue by **month**.\n"},
			{Id: 41, Kind: v1.CellKind_CELL_KIND_SQL, Name: &name, Content: "SELECT month, revenue FROM monthly_revenue WHERE country = {country:VARCHAR}"},
			{Id: 42, Kind: v1.CellKind_CELL_KIND_CHART, Config: chartConfig(t, map[string]any{
				"sourceCellId": 41.0, "type": "line", "x": "month", "y": []any{"revenue", "orders"},
			})},
			{Id: 43, Kind: v1.CellKind_CELL_KIND_SQL, Content: "SELECT '```' AS fence"},
			{Id: 44, Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: "   "},
		},
	}
	want := "# Revenue\n\n" +
		"Parameters: `country` = \"DE\"\n\n" +
		"Revenue by **month**.\n\n" +
		"**monthly**\n\n```sql\nSELECT month, revenue FROM monthly_revenue WHERE country = {country:VARCHAR}\n```\n\n" +
		"*Chart (line): revenue, orders by month, from cell 41 (monthly)*\n\n" +
		"````sql\nSELECT '```' AS fence\n````\n"
	if got := renderMarkdown(nb); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDescribeChart(t *testing.T) {
	tests := []struct {
		cfg  map[string]any
		want string
	}{
		{nil, "Chart (bar)"},
		{map[string]any{"type": "kpi", "y": []any{"total"}, "sourceCellId": 7.0}, "Chart (kpi): total, from cell 7"},
		{map[string]any{"type": "pie", "x": "country", "y": "orders"}, "Chart (pie): orders by country"},
		{map[string]any{"type": "histogram", "x": "amount", "sourceCellId": "9"}, "Chart (histogram): by amount, from cell 9"},
		{
			map[string]any{"type": "bar", "x": "m", "y": []any{"rev"}, "xLabel": "Month", "labels": map[string]any{"rev": "Revenue"}},
			`Chart (bar): rev by m, labelled x "Month", rev "Revenue"`,
		},
	}
	for _, tt := range tests {
		c := &v1.Cell{Kind: v1.CellKind_CELL_KIND_CHART}
		if tt.cfg != nil {
			c.Config = chartConfig(t, tt.cfg)
		}
		if got := describeChart(c, nil); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}

func TestCellQuery(t *testing.T) {
	nb := &v1.GetNotebookResponse{
		Notebook: &v1.Notebook{Id: 1, Params: map[string]string{"d": "2026-01-01"}},
		Cells: []*v1.Cell{
			{Id: 5, Kind: v1.CellKind_CELL_KIND_SQL, Content: "SELECT {d:DATE}"},
			{Id: 6, Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: "hi"},
		},
	}
	req, err := cellQuery(nb, 5)
	if err != nil || req.Sql != "SELECT {d:DATE}" || req.GetCellId() != 5 || req.Params["d"] != "2026-01-01" {
		t.Fatalf("got %v, %v", req, err)
	}
	if _, err := cellQuery(nb, 6); err == nil || !strings.Contains(err.Error(), "markdown cell") {
		t.Errorf("markdown cell: %v", err)
	}
	if _, err := cellQuery(nb, 7); ExitCode(err) != ExitNotFound {
		t.Errorf("missing cell: %v", err)
	}
}

func TestPickNotebook(t *testing.T) {
	list := []*v1.Notebook{{Id: 1, Title: "A"}, {Id: 2, Title: "B"}, {Id: 3, Title: "B"}}
	if id, err := pickNotebook(list, "A"); err != nil || id != 1 {
		t.Errorf("A: %d %v", id, err)
	}
	if _, err := pickNotebook(list, "B"); err == nil || !strings.Contains(err.Error(), "ids 2, 3") {
		t.Errorf("B: %v", err)
	}
	if _, err := pickNotebook(list, "C"); ExitCode(err) != ExitNotFound {
		t.Errorf("C: %v", err)
	}
}

func TestUploadError(t *testing.T) {
	tests := []struct {
		status int
		body   string
		code   int
		text   string
	}{
		{400, `{"error":"unsupported file type","code":"invalid_argument"}`, ExitInvalid, "upload failed: unsupported file type"},
		{401, `{"error":"sign in"}`, ExitAuth, "not signed in: sign in"},
		{404, `{"error":"no workspace"}`, ExitNotFound, "not found: no workspace"},
		{502, `<html>bad gateway</html>`, ExitFailure, "bad gateway"},
		{500, ``, ExitFailure, "Internal Server Error"},
	}
	for _, tt := range tests {
		err := uploadError(tt.status, []byte(tt.body))
		if ExitCode(err) != tt.code || !strings.Contains(err.Error(), tt.text) {
			t.Errorf("%d: got %q (code %d), want %q (code %d)", tt.status, err, ExitCode(err), tt.text, tt.code)
		}
	}
}

func TestFormatFromExt(t *testing.T) {
	tests := map[string]string{"a.csv": "csv", "dir/b.parquet": "parquet", "c.ndjson": "jsonl", "d.txt": "", "e": ""}
	for in, want := range tests {
		if got := formatFromExt(in); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}
