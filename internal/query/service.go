// Package query runs SQL in a workspace's DuckDB database with what the caller's role allows.
package query

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/workspace"
)

var clientID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// batchRows is how many rows go to a sink at once.
const batchRows = 500

// Service runs SQL in workspace databases, within the server's query limits.
type Service struct {
	engine *duck.Engine
	cfg    config.Query

	cache resultCache

	mu      sync.Mutex
	running map[string]context.CancelFunc
}

// NewService is the query service with cfg's limits.
func NewService(engine *duck.Engine, cfg *config.Config) *Service {
	return &Service{engine: engine, cfg: cfg.Query, cache: resultCache{dir: engine.Dir}, running: map[string]context.CancelFunc{}}
}

// Run is one query to stream.
type Run struct {
	SQL string
	// Rows to return; 0 or more than the server's cap means the cap.
	Limit int64
	// Client-chosen id to cancel with.
	QueryID string
	// Where it comes from, for logs ("cell=12").
	Origin string
	Params map[string]string
	// Keep the complete result of a query, for CachedOnly runs of the same SQL, values and limit.
	Store bool
	// Run nothing: stream the kept result of the same SQL, values and limit if the workspace's data
	// hasn't changed since; apperr.NotFound if there is none.
	CachedOnly bool
}

// ResultSink receives a streamed result: the header with the server-side query id (to cancel with),
// then batches of rows.
type ResultSink interface {
	Header(queryID string, columns, types []string) error
	// Rows gets each row as a JSON array. The slices are only valid during the call.
	Rows(rows [][]byte) error
}

// Outcome is how a streamed result ended.
type Outcome struct {
	Rows      int64
	Truncated bool
	// Failed: the query broke off after it started; Error and Code say why.
	Failed bool
	Error  string
	Code   string
	// Set when the result was kept from an earlier run (Run.CachedOnly): when that run started.
	CachedAt null.Time
}

// Stream runs a statement into sink, then returns how it ended. A query's rows stream as DuckDB
// produces them, each a JSON array (64-bit integers, decimals and non-finite floats as strings, so
// JavaScript loses nothing); any other statement runs for its effect and has an empty header. Errors
// before any output are returned; later failures are in the Outcome. Cancelling ctx (or Cancel with
// the query id) stops the query.
func (s *Service) Stream(ctx context.Context, access entities.WorkspaceAccess, run Run, sink ResultSink) (Outcome, error) {
	if strings.TrimSpace(run.SQL) == "" {
		return Outcome{}, apperr.Invalid("sql is required")
	}
	if err := CheckParams(run.Params); err != nil {
		return Outcome{}, err
	}
	sqlText := Bind(run.SQL)
	maxRows := s.cfg.MaxResultRows
	if run.Limit > 0 && run.Limit < maxRows {
		maxRows = run.Limit
	}
	queryID := namespacedID(access, run.QueryID)
	key := cacheKey(run.SQL, run.Params, maxRows)
	if run.CachedOnly {
		version, err := s.engine.DataVersion(access.WorkspaceID())
		if err != nil {
			return Outcome{}, err
		}
		return s.cache.replay(ctx, access.WorkspaceID(), key, version, queryID, sink)
	}
	ctx, done := s.track(ctx, queryID, time.Duration(s.cfg.MaxExecutionTimeSeconds)*time.Second)
	defer done()

	// The version from before the run: if the data changes while it runs, the entry is already stale.
	var rec *recorder
	if run.Store {
		if version, err := s.engine.DataVersion(access.WorkspaceID()); err == nil {
			rec = s.cache.record(access.WorkspaceID(), key, version, sink)
			defer rec.discard()
		}
	}
	isQuery := false
	var out Outcome
	err := s.engine.Session(ctx, access.WorkspaceID(), workspace.SQLAccess(access), func(ctx context.Context, ses *duck.Session) error {
		var err error
		if isQuery, err = ses.IsQuery(sqlText); err != nil {
			return err
		}
		if !isQuery {
			if _, err := ses.Exec(ctx, sqlText, duck.Params(run.Params)); err != nil {
				return err
			}
			return sink.Header(queryID, []string{}, []string{})
		}
		if rec != nil {
			sink = rec
		}
		cols, err := describe(ctx, ses, sqlText, run.Params)
		if err != nil {
			return err
		}
		names, types := make([]string, len(cols)), make([]string, len(cols))
		for i, c := range cols {
			names[i], types[i] = c.Name, c.Type
		}
		if err := sink.Header(queryID, names, types); err != nil {
			return err
		}
		out, err = streamRows(ctx, ses, jsonRows(sqlText, cols, maxRows+1), run.Params, maxRows, sink)
		return err
	})
	// Only a whole result is kept: not a failed, stopped or cancelled one, nor a statement's effect.
	if rec != nil && isQuery && err == nil && ctx.Err() == nil {
		rec.commit(out)
	}
	return out, err
}

// streamRows streams the JSON rows of sel to sink in batches, at most limit of them (one more tells
// "exactly limit" from "truncated"). A failure after the header is the Outcome's, not an error.
func streamRows(ctx context.Context, ses *duck.Session, sel string, params map[string]string, limit int64, sink ResultSink) (Outcome, error) {
	var out Outcome
	batch := make([][]byte, 0, batchRows)
	var sinkErr error
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		sinkErr = sink.Rows(batch)
		batch = batch[:0]
		return sinkErr == nil
	}
	err := ses.Stream(ctx, sel, duck.Params(params), func(row string) bool {
		if out.Rows == limit {
			out.Truncated = true
			return false
		}
		out.Rows++
		batch = append(batch, []byte(finiteJSON(row)))
		return len(batch) < batchRows || flush()
	})
	if sinkErr != nil {
		return out, sinkErr
	}
	if err == nil && !flush() {
		return out, sinkErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return out, err
		}
		var de *duck.Error
		if !errors.As(err, &de) {
			return out, err
		}
		_ = flush()
		out.Failed, out.Error, out.Code = true, de.Message, de.Kind
	}
	return out, sinkErr
}

// pragmaRe matches a statement that starts with PRAGMA (after comments), which DuckDB rewrites
// internally and so can't be wrapped in a subquery.
var pragmaRe = regexp.MustCompile(`(?is)^(\s|--[^\n]*\n|/\*.*?\*/)*PRAGMA\b`)

// unwrappable refuses statements a result can't be read from as a subquery, with the form that works.
func unwrappable(sqlText string) error {
	if pragmaRe.MatchString(sqlText) {
		return apperr.Invalid("PRAGMA statements can't run here; use their table-function form, e.g. SELECT * FROM pragma_table_info('t')")
	}
	return nil
}

// Column is a result column and its DuckDB type.
type Column struct {
	Name string
	Type string
}

// Describe is the columns a query's result will have, read-only and without running it. sqlText may
// have {name:Type} placeholders; their values only matter where they decide the result's shape.
func (s *Service) Describe(ctx context.Context, access entities.WorkspaceAccess, sqlText string, params map[string]string) ([]Column, error) {
	if err := CheckParams(params); err != nil {
		return nil, err
	}
	bound := Bind(sqlText)
	var cols []Column
	err := s.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		isQuery, err := ses.IsQuery(bound)
		if err != nil {
			return err
		}
		if !isQuery {
			return apperr.Invalid("Only a query (SELECT) has result columns")
		}
		cols, err = describe(ctx, ses, bound, params)
		return err
	})
	return cols, err
}

// describe is the columns sqlText's result will have, without running it.
func describe(ctx context.Context, ses *duck.Session, sqlText string, params map[string]string) ([]Column, error) {
	if err := unwrappable(sqlText); err != nil {
		return nil, err
	}
	rows, err := ses.Query(ctx, "DESCRIBE SELECT * FROM "+duck.Subquery(sqlText), duck.Params(params))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cols := []Column{}
	for rows.Next() {
		var c Column
		var null, key, def, extra any
		if err := rows.Scan(&c.Name, &c.Type, &null, &key, &def, &extra); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// jsonRows is a SELECT of sqlText's rows as JSON arrays (one VARCHAR per row), at most limit of them.
// The columns are renamed positionally, so duplicate names (a join's two "id"s) don't collide.
func jsonRows(sqlText string, cols []Column, limit int64) string {
	aliases := make([]string, len(cols))
	values := make([]string, len(cols))
	for i, c := range cols {
		a := "c" + strconv.Itoa(i)
		aliases[i] = a
		values[i] = jsonValue("q."+a, c.Type)
	}
	return "SELECT json_array(" + strings.Join(values, ", ") + ")::VARCHAR FROM " + duck.Subquery(sqlText) +
		" AS q(" + strings.Join(aliases, ", ") + ") LIMIT " + strconv.FormatInt(limit, 10)
}

// jsonValue is a column as a JSON value. Integers wider than JavaScript's and decimals are strings
// (non-finite floats become strings afterwards: finiteJSON).
func jsonValue(col, typ string) string {
	t := strings.ToUpper(typ)
	if t == "BIGINT" || t == "UBIGINT" || t == "HUGEINT" || t == "UHUGEINT" || t == "BIGNUM" || strings.HasPrefix(t, "DECIMAL") {
		return col + "::VARCHAR"
	}
	return col
}

// ExportFormat is a download format: how DuckDB writes it and what the client is told.
type ExportFormat struct {
	// COPY's options.
	Copy        string
	ContentType string
	Extension   string
}

// exportFormats are the formats ParseExportFormat knows (never modified).
func exportFormats() []ExportFormat {
	return []ExportFormat{
		{Copy: "FORMAT csv, HEADER true", ContentType: "text/csv; charset=utf-8", Extension: "csv"},
		{Copy: "FORMAT csv, HEADER true, DELIMITER '\t'", ContentType: "text/tab-separated-values; charset=utf-8", Extension: "tsv"},
		{Copy: "FORMAT json", ContentType: "application/x-ndjson", Extension: "jsonl"},
		{Copy: "FORMAT parquet", ContentType: "application/vnd.apache.parquet", Extension: "parquet"},
	}
}

// ParseExportFormat is the export format named by its file extension (csv, tsv, jsonl or parquet),
// case-insensitively.
func ParseExportFormat(s string) (ExportFormat, error) {
	for _, f := range exportFormats() {
		if strings.EqualFold(strings.TrimSpace(s), f.Extension) {
			return f, nil
		}
	}
	return ExportFormat{}, apperr.Invalid("format must be csv, tsv, jsonl or parquet")
}

var (
	unsafeFilename = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	dotsOnly       = regexp.MustCompile(`^[._]+$`)
)

// ExportFilename is a safe download name with the format's extension.
func ExportFilename(base string, f ExportFormat) string {
	b := unsafeFilename.ReplaceAllString(base, "_")
	if strings.TrimSpace(b) == "" || dotsOnly.MatchString(b) {
		b = "result"
	}
	return b + "." + f.Extension
}

// Export is a whole result as a file. DuckDB writes it into the workspace's files directory first, so
// every error, including more rows than the export cap, comes before any data; then it's copied to w,
// with the byte cap enforced as it goes. Returns through start the server-side query id.
func (s *Service) Export(ctx context.Context, access entities.WorkspaceAccess, sqlText string, f ExportFormat,
	clientQueryID string, params map[string]string, start func(queryID string) error, w io.Writer,
) error {
	if strings.TrimSpace(sqlText) == "" {
		return apperr.Invalid("sql is required")
	}
	if err := CheckParams(params); err != nil {
		return err
	}
	bound := Bind(sqlText)
	queryID := namespacedID(access, clientQueryID)
	ctx, done := s.track(ctx, queryID, time.Duration(s.cfg.MaxExecutionTimeSeconds)*time.Second)
	defer done()
	return s.engine.Session(ctx, access.WorkspaceID(), workspace.SQLAccess(access), func(ctx context.Context, ses *duck.Session) error {
		if isQuery, err := ses.IsQuery(bound); err != nil {
			return err
		} else if !isQuery {
			return apperr.Invalid("Only a query (SELECT) can be exported")
		}
		file := filepath.Join(ses.Files, "export-"+randomID()+"."+f.Extension)
		defer func() { _ = os.Remove(file) }()
		capped := "SELECT * FROM " + duck.Subquery(bound) + " LIMIT " + strconv.FormatInt(s.cfg.MaxExportRows+1, 10)
		n, err := ses.CopyQuery(ctx, capped, duck.Params(params), file, f.Copy)
		if err != nil {
			return err
		}
		if n > s.cfg.MaxExportRows {
			return apperr.TooLarge("The export has more than %d rows", s.cfg.MaxExportRows)
		}
		if info, err := os.Stat(file); err != nil {
			return err
		} else if info.Size() > s.cfg.MaxExportBytes {
			return apperr.TooLarge("The export is larger than %d bytes", s.cfg.MaxExportBytes)
		}
		in, err := os.Open(file)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := start(queryID); err != nil {
			return err
		}
		_, err = io.Copy(w, in)
		return err
	})
}

// TableEstimate is the rows a query would read from one table, by DuckDB's planner.
type TableEstimate struct {
	Table string
	Rows  int64
}

// Estimate is what a query would read, from its plan (the query isn't run). Rows is the planner's
// estimate summed over the tables scanned; Known is false when no table is scanned.
type Estimate struct {
	Known  bool
	Rows   int64
	Large  bool
	Tables []TableEstimate
	Note   string
}

// Estimate reports what sql would read, without running it. A statement that can't be estimated (not
// a query, or one that doesn't bind) is not an error: the Estimate's Note says why.
func (s *Service) Estimate(ctx context.Context, access entities.WorkspaceAccess, sqlText string, params map[string]string) (Estimate, error) {
	if strings.TrimSpace(sqlText) == "" {
		return Estimate{}, apperr.Invalid("sql is required")
	}
	if err := CheckParams(params); err != nil {
		return Estimate{}, err
	}
	bound := Bind(sqlText)
	var plan string
	err := s.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		var err error
		plan, err = ses.Explain(ctx, bound, duck.Params(params))
		return err
	})
	if err != nil {
		var de *duck.Error
		var ae *apperr.Error
		if errors.As(err, &de) {
			return Estimate{Note: "No estimate: " + de.FirstLine()}, nil
		}
		if errors.As(err, &ae) && (ae.Kind == apperr.KindForbidden || ae.Kind == apperr.KindInvalid) {
			return Estimate{Note: "No estimate: " + ae.Msg}, nil
		}
		return Estimate{}, err
	}
	e, err := parsePlan(plan)
	if err != nil {
		return Estimate{}, err
	}
	e.Large = e.Rows > s.cfg.WarnRows
	if !e.Known {
		e.Note = "No tables to estimate"
	}
	return e, nil
}

// planNode is a node of EXPLAIN (FORMAT json).
type planNode struct {
	Name      string          `json:"name"`
	Children  []planNode      `json:"children"`
	ExtraInfo json.RawMessage `json:"extra_info"`
}

// parsePlan sums the estimated rows of the plan's table scans, by table.
func parsePlan(plan string) (Estimate, error) {
	var roots []planNode
	if err := json.Unmarshal([]byte(plan), &roots); err != nil {
		return Estimate{}, fmt.Errorf("read the query plan: %w", err)
	}
	var e Estimate
	byTable := map[string]int{}
	var walk func(n planNode)
	walk = func(n planNode) {
		var info map[string]any
		_ = json.Unmarshal(n.ExtraInfo, &info)
		if table, ok := info["Table"].(string); ok && table != "" {
			rows, _ := strconv.ParseInt(strings.TrimPrefix(fmt.Sprint(info["Estimated Cardinality"]), "~"), 10, 64)
			if i := strings.LastIndexByte(table, '.'); i >= 0 {
				table = table[i+1:]
			}
			if i, ok := byTable[table]; ok {
				e.Tables[i].Rows += rows
			} else {
				byTable[table] = len(e.Tables)
				e.Tables = append(e.Tables, TableEstimate{Table: table, Rows: rows})
			}
			e.Rows += rows
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	e.Known = len(e.Tables) > 0
	return e, nil
}

// Result is a small, fully read result.
type Result struct {
	Columns []Column
	// Each row as a JSON array, as streamed results are.
	Rows []json.RawMessage
}

// Values decodes the rows into Go values (numbers as json.Number, strings, nil, nested slices and maps).
func (r Result) Values() ([][]any, error) {
	out := make([][]any, len(r.Rows))
	for i, raw := range r.Rows {
		d := json.NewDecoder(strings.NewReader(string(raw)))
		d.UseNumber()
		if err := d.Decode(&out[i]); err != nil {
			return nil, fmt.Errorf("read row %d: %w", i, err)
		}
	}
	return out, nil
}

// Strings is each row as text cells: strings as they are, numbers and booleans as written, nested
// values as JSON, null unset (Valid false).
func (r Result) Strings() ([][]Cell, error) {
	out := make([][]Cell, len(r.Rows))
	for i, raw := range r.Rows {
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, fmt.Errorf("read row %d: %w", i, err)
		}
		row := make([]Cell, len(values))
		for j, v := range values {
			switch {
			case string(v) == "null":
			case len(v) > 0 && v[0] == '"':
				var str string
				if err := json.Unmarshal(v, &str); err != nil {
					return nil, err
				}
				row[j] = Cell{Text: str, Valid: true}
			default:
				row[j] = Cell{Text: string(v), Valid: true}
			}
		}
		out[i] = row
	}
	return out, nil
}

// Cell is a value as text; Valid is false for NULL.
type Cell struct {
	Text  string
	Valid bool
}

// RunSmall runs a statement with the caller's role and reads its whole result, at most the server's
// row cap (for internal use: schema browsing, counts, profiles). A statement that isn't a query has an
// empty result.
func (s *Service) RunSmall(ctx context.Context, access entities.WorkspaceAccess, sqlText string, params map[string]string) (Result, error) {
	return s.small(ctx, access, workspace.SQLAccess(access), sqlText, params, s.cfg.MaxResultRows)
}

// small runs sqlText with the given access and reads at most limit rows.
func (s *Service) small(ctx context.Context, access entities.WorkspaceAccess, acc duck.Access, sqlText string, params map[string]string, limit int64) (Result, error) {
	if err := CheckParams(params); err != nil {
		return Result{}, err
	}
	bound := Bind(sqlText)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res := Result{Columns: []Column{}, Rows: []json.RawMessage{}}
	err := s.engine.Session(ctx, access.WorkspaceID(), acc, func(ctx context.Context, ses *duck.Session) error {
		isQuery, err := ses.IsQuery(bound)
		if err != nil {
			return err
		}
		if !isQuery {
			_, err := ses.Exec(ctx, bound, duck.Params(params))
			return err
		}
		if res.Columns, err = describe(ctx, ses, bound, params); err != nil {
			return err
		}
		return ses.Stream(ctx, jsonRows(bound, res.Columns, limit), duck.Params(params), func(row string) bool {
			res.Rows = append(res.Rows, json.RawMessage(finiteJSON(row)))
			return true
		})
	})
	return res, err
}

// RunText is a small result as TSV with a header, for agents: read-only whatever the caller's role, at
// most limit rows, and a note when more exist.
func (s *Service) RunText(ctx context.Context, access entities.WorkspaceAccess, sqlText string, limit int, params map[string]string) (string, error) {
	res, err := s.small(ctx, access, duck.ReadOnly, sqlText, params, int64(limit)+1)
	if err != nil {
		return "", err
	}
	cells, err := res.Strings()
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for i, c := range res.Columns {
		if i > 0 {
			sb.WriteByte('\t')
		}
		sb.WriteString(tsvCell(c.Name))
	}
	for i, row := range cells {
		if i == limit {
			sb.WriteString("\n… (more rows not shown)")
			break
		}
		sb.WriteByte('\n')
		for j, c := range row {
			if j > 0 {
				sb.WriteByte('\t')
			}
			if c.Valid {
				sb.WriteString(tsvCell(c.Text))
			} else {
				sb.WriteString("NULL")
			}
		}
	}
	return sb.String(), nil
}

var tsvEscaper = strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r")

func tsvCell(s string) string { return tsvEscaper.Replace(s) }

// Cancel stops a query of the caller's workspace by the id the client gave it.
func (s *Service) Cancel(access entities.WorkspaceAccess, clientQueryID string) {
	if !clientID.MatchString(clientQueryID) {
		return
	}
	s.mu.Lock()
	cancel := s.running[namespacedID(access, clientQueryID)]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// track makes ctx cancellable by id and bounded by timeout; call done when the query ends.
func (s *Service) track(ctx context.Context, id string, timeout time.Duration) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	s.mu.Lock()
	s.running[id] = cancel
	s.mu.Unlock()
	return ctx, func() {
		s.mu.Lock()
		delete(s.running, id)
		s.mu.Unlock()
		cancel()
	}
}

// namespacedID prefixes a client's query id with its workspace (a random id when none or invalid), so
// nobody can stop another workspace's queries.
func namespacedID(access entities.WorkspaceAccess, clientQueryID string) string {
	id := clientQueryID
	if !clientID.MatchString(id) {
		id = randomID()
	}
	return fmt.Sprintf("ws%d-%s", access.WorkspaceID(), id)
}

func randomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails: crypto/rand crashes the program instead
	return hex.EncodeToString(b)
}
