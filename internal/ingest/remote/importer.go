package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/tabular"
)

const (
	previewRows = 50
	// How long a preview, a table listing or a connection test may take.
	previewTimeout = 60 * time.Second
)

// Importer reads remote sources: URLs by download (Download), S3 objects and database tables through a
// fetcher (Preview, Export).
type Importer struct {
	engine *duck.Engine
	box    *auth.SecretBox
	rule   AddressRule
	client *http.Client
	// Upper bound of an export.
	exportTimeout time.Duration
}

// NewImporter reads sources with the engine's fetchers, opening connection secrets with box. rule
// decides which addresses downloads and S3 endpoints may reach.
func NewImporter(engine *duck.Engine, box *auth.SecretBox, cfg *config.Config, rule AddressRule) *Importer {
	timeout := time.Duration(cfg.DuckDB.MaxExecutionTimeSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Hour
	}
	return &Importer{engine: engine, box: box, rule: rule, client: newClient(rule), exportTimeout: timeout}
}

// Inferred is a source's resolved read options, columns and first rows.
type Inferred struct {
	// csv | tsv | jsonl | parquet | postgresql | mysql
	Format  string
	Text    tabular.Text
	Columns []tabular.Column
	Rows    [][]null.String
	Notes   []string
}

// Definition is what a snapshot of a remote source stores to be refreshed: where it reads, how, and the
// user's column choices. It holds no secret: connections are referenced by id.
type Definition struct {
	Spec Spec `json:"spec"`
	// csv | tsv | jsonl | parquet | postgresql | mysql
	Format  string           `json:"format"`
	Text    tabular.Text     `json:"text"`
	Columns []tabular.Choice `json:"columns"`
}

// source is a remote source opened in a fetcher.
type source struct {
	f      *duck.Fetcher
	format string
	// Files: the s3:// URL.
	location string
	// The read for text options and the columns to read as text (files), or the table.
	read   tabular.ReadFunc
	redact redactor
	// S3 under an address rule: the proxy every request goes through.
	proxy *proxy
}

func (s *source) close() {
	_ = s.f.Close()
	if s.proxy != nil {
		s.proxy.Close()
	}
}

// explain turns a failure reading the source into a message without secrets.
func (s *source) explain(err error, prefix string) error {
	if err == nil {
		return nil
	}
	if _, ok := apperr.As(err); ok {
		return err
	}
	if s.proxy != nil && s.proxy.refused.Load() {
		return privateRefusal()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var de *duck.Error
	if errors.As(err, &de) {
		return tabular.SourceError(err, prefix, s.redact.redact)
	}
	return errors.New(s.redact.redact(err.Error()))
}

// open starts a fetcher reading spec. conn is required for databases and optional for S3.
func (im *Importer) open(ctx context.Context, spec Spec, conn null.Value[entities.Connection]) (*source, error) {
	switch spec.Kind {
	case "s3":
		return im.openS3(ctx, spec, conn)
	case "postgresql", "mysql":
		c, err := requireKind(conn, spec.Kind)
		if err != nil {
			return nil, err
		}
		table, err := requireTable(spec)
		if err != nil {
			return nil, err
		}
		schema := strings.TrimSpace(spec.Schema.String)
		if spec.Kind == "mysql" {
			schema, _ = c.Params["database"].(string)
		} else if schema == "" {
			schema = "public"
			if s, ok := c.Params["schema"].(string); ok && s != "" {
				schema = s
			}
		}
		src, err := im.attach(ctx, c)
		if err != nil {
			return nil, err
		}
		ref := "src." + duck.Ident(schema) + "." + duck.Ident(table)
		src.read = func(tabular.Text, []tabular.Column, []string) (string, error) { return ref, nil }
		return src, nil
	case "url":
		return nil, errors.New("url sources are downloaded, not fetched")
	}
	return nil, apperr.Invalid("kind must be url, s3, postgresql or mysql")
}

func (im *Importer) openS3(ctx context.Context, spec Spec, conn null.Value[entities.Connection]) (*source, error) {
	u, err := CheckS3URL(spec.URL.String)
	if err != nil {
		return nil, err
	}
	format := FileFormat(spec.Format, u)
	if _, err := tabular.Read(format, u, tabular.Text{}, nil, nil); err != nil {
		return nil, err
	}
	var secretSQL string
	var red redactor
	if conn.Valid {
		c, err := requireKind(conn, "s3")
		if err != nil {
			return nil, err
		}
		secret, err := im.secret(c)
		if err != nil {
			return nil, err
		}
		red = red.with(secret)
		if secretSQL, err = im.s3Secret(ctx, c, secret); err != nil {
			return nil, err
		}
	}
	f, err := im.engine.Fetcher(ctx, duck.ExtHTTPFS)
	if err != nil {
		return nil, err
	}
	src := &source{f: f, format: format, location: u, redact: red}
	// Connection settings never come from the URL; without a secret, requests are anonymous (httpfs
	// reads credentials only from secrets, never from the server's environment).
	_ = f.Exec(ctx, "SET s3_enable_deprecated_url_parameters = false")
	if im.rule != nil {
		// Every connection httpfs makes is checked as it is dialed, by the proxy.
		if src.proxy, err = startProxy(im.rule); err != nil {
			src.close()
			return nil, fmt.Errorf("start the fetch proxy: %w", err)
		}
		if err := f.Exec(ctx, "SET http_proxy = "+duck.String(src.proxy.Addr())); err != nil {
			src.close()
			return nil, fmt.Errorf("use the fetch proxy: %w", err)
		}
	}
	if secretSQL != "" {
		if err := f.Exec(ctx, secretSQL); err != nil {
			src.close()
			return nil, src.explain(err, "Could not use the connection: ")
		}
	}
	src.read = func(text tabular.Text, detected []tabular.Column, asText []string) (string, error) {
		return tabular.Read(format, u, text, detected, asText)
	}
	return src, nil
}

// s3Secret is the CREATE SECRET of an S3 connection, after checking its endpoint's address.
func (im *Importer) s3Secret(ctx context.Context, c entities.Connection, secret string) (string, error) {
	keyID, _ := c.Params["accessKeyId"].(string)
	opts := []string{"TYPE s3", "KEY_ID " + duck.String(keyID), "SECRET " + duck.String(secret)}
	if region, _ := c.Params["region"].(string); region != "" {
		opts = append(opts, "REGION "+duck.String(region))
	}
	if endpoint, _ := c.Params["endpoint"].(string); endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Host == "" {
			return "", apperr.Invalid("The connection's endpoint isn't a valid URL")
		}
		if _, err := im.resolveChecked(ctx, u.Hostname()); err != nil {
			return "", err
		}
		opts = append(opts, "ENDPOINT "+duck.String(u.Host), "URL_STYLE 'path'",
			"USE_SSL "+strconv.FormatBool(!strings.EqualFold(u.Scheme, "http")))
	}
	return "CREATE TEMPORARY SECRET src (" + strings.Join(opts, ", ") + ")", nil
}

// attach starts a fetcher with the connection's database attached read-only as src.
func (im *Importer) attach(ctx context.Context, c entities.Connection) (*source, error) {
	secret, err := im.secret(c)
	if err != nil {
		return nil, err
	}
	p := paramsOf(c, secret)
	ips, err := im.resolveChecked(ctx, p.Host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		p.HostAddrs = append(p.HostAddrs, ip.String())
	}
	// PostgreSQL gets every address in one connection string (libpq tries them in turn); the MySQL
	// extension takes one host, so each address is tried here.
	ext, typ, dsns := duck.ExtPostgres, "postgres", []string{postgresDSN(p)}
	if c.Kind == "mysql" {
		hosts := p.HostAddrs
		if len(hosts) == 0 {
			hosts = []string{p.Host}
		}
		ext, typ, dsns = duck.ExtMySQL, "mysql", nil
		for _, host := range hosts {
			dsns = append(dsns, mysqlDSN(p, host))
		}
	}
	f, err := im.engine.Fetcher(ctx, ext)
	if err != nil {
		return nil, err
	}
	src := &source{f: f, format: c.Kind, redact: redactor{}.with(dsns...).with(secret, mysqlEscaped(secret), postgresEscaped(secret))}
	// ATTACH looks for a default secret of its type in every secret storage, and the persistent one is
	// off: naming an empty temporary secret keeps it to the connection string.
	if err := f.Exec(ctx, "CREATE TEMPORARY SECRET none (TYPE "+typ+")"); err != nil {
		src.close()
		return nil, src.explain(err, "Could not connect: ")
	}
	for _, dsn := range dsns {
		if err = f.Exec(ctx, "ATTACH "+duck.String(dsn)+" AS src (TYPE "+typ+", READ_ONLY, SECRET none)"); err == nil {
			return src, nil
		}
	}
	src.close()
	return nil, src.connectError(err)
}

// connectError is a failed ATTACH as the caller sees it: the whole message, since libpq gives one line
// per address it tried and the first is often not the cause (an IPv6 address the server doesn't listen
// on), with secrets removed.
func (s *source) connectError(err error) error {
	var de *duck.Error
	if !errors.As(err, &de) {
		return s.explain(err, "Could not connect: ")
	}
	var lines []string
	for line := range strings.SplitSeq(de.Message, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return apperr.Invalid("Could not connect: %s", s.redact.redact(strings.Join(lines, "; ")))
}

func postgresEscaped(s string) string { return strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) }

func mysqlEscaped(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }

func paramsOf(c entities.Connection, password string) dbParams {
	p := dbParams{Password: password}
	p.Host, _ = c.Params["host"].(string)
	p.Database, _ = c.Params["database"].(string)
	p.User, _ = c.Params["user"].(string)
	switch v := c.Params["port"].(type) {
	case int64:
		p.Port = v
	case float64:
		p.Port = int64(v)
	case int:
		p.Port = int64(v)
	}
	return p
}

// secret opens a connection's sealed secret.
func (im *Importer) secret(c entities.Connection) (string, error) {
	s, err := im.box.Open(c.Secret, secretContext(c.WorkspaceID, c.Name))
	if err != nil {
		return "", apperr.Conflict("The secret of connection '%s' can't be decrypted: the server's secret key changed. Delete the connection and create it again.", c.Name)
	}
	return s, nil
}

// secretContext binds a sealed secret to its workspace and connection name: a row copied elsewhere
// doesn't decrypt.
func secretContext(workspaceID int64, name string) string {
	return fmt.Sprintf("connection:%d:%s", workspaceID, name)
}

// Preview infers the source's columns (declared types applied, for text and JSON lines) and reads its
// first rows as they will be imported. Delimited text options that aren't given are detected and
// returned resolved.
func (im *Importer) Preview(ctx context.Context, spec Spec, conn null.Value[entities.Connection], text tabular.Text) (Inferred, error) {
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	src, err := im.open(ctx, spec, conn)
	if err != nil {
		return Inferred{}, err
	}
	defer src.close()
	in := Inferred{Format: src.format, Text: text}
	if src.format == "csv" || src.format == "tsv" {
		in.Text, in.Notes = src.sniff(ctx, text)
	}
	typed := tabular.Typed(src.format)
	if in.Columns, err = tabular.Infer(ctx, src.f, src.read, in.Text, typed); err != nil {
		return Inferred{}, src.explain(err, "Could not read the source: ")
	}
	plan, err := tabular.PlanColumns(in.Columns, nil, typed)
	if err != nil {
		return Inferred{}, err
	}
	query, err := plan.Query(src.read, in.Text, in.Columns)
	if err != nil {
		return Inferred{}, err
	}
	if in.Rows, _, err = tabular.Sample(ctx, src.f, "("+query+")", plan.Columns, previewRows); err != nil {
		if tabular.IsSchemaMisfit(err) {
			return Inferred{}, src.explain(err, "The data doesn't fit the schema: ")
		}
		return Inferred{}, src.explain(err, "Could not read the source: ")
	}
	return in, nil
}

// sniff fills in the delimiter, header and lines to skip of delimited text from DuckDB's detection.
func (s *source) sniff(ctx context.Context, text tabular.Text) (tabular.Text, []string) {
	if text.SkipRows.Valid && text.HasHeader.Valid && (s.format == "tsv" || text.Delimiter.Valid) {
		return text, nil
	}
	// Detection is a convenience: when it fails (a glob, say), read_csv still detects on its own.
	rows, err := s.f.Query(ctx, "SELECT Delimiter, SkipRows, HasHeader FROM sniff_csv("+duck.String(s.location)+")")
	if err != nil {
		return text, nil
	}
	defer func() { _ = rows.Close() }()
	var delim string
	var skip int64
	var header bool
	if !rows.Next() || rows.Scan(&delim, &skip, &header) != nil {
		return text, nil
	}
	var notes []string
	if !text.Delimiter.Valid && s.format == "csv" && len([]rune(delim)) == 1 {
		text.Delimiter = null.StringFrom(delim)
	}
	if !text.SkipRows.Valid {
		text.SkipRows = null.IntFrom(skip)
		if skip > 0 {
			notes = append(notes, skippedNote(int(skip)))
		}
	}
	if !text.HasHeader.Valid {
		text.HasHeader = null.BoolFrom(header)
	}
	return text, notes
}

func skippedNote(n int) string {
	if n > 1 {
		return "Skipped " + strconv.Itoa(n) + " lines above the header"
	}
	return "Skipped 1 line above the header"
}

// Exported is what Export wrote.
type Exported struct {
	Format string
	// Columns converted to a type other than the detected one (values that don't convert are NULL).
	Retyped int
}

// Export reads the source with text options and the column choices and writes it to file (a Parquet
// file in the workspace's files directory, which the workspace then loads).
func (im *Importer) Export(ctx context.Context, spec Spec, conn null.Value[entities.Connection], text tabular.Text,
	choices []tabular.Choice, file string,
) (Exported, error) {
	ctx, cancel := context.WithTimeout(ctx, im.exportTimeout)
	defer cancel()
	src, err := im.open(ctx, spec, conn)
	if err != nil {
		return Exported{}, err
	}
	defer src.close()
	typed := tabular.Typed(src.format)
	cols, err := tabular.Infer(ctx, src.f, src.read, text, typed)
	if err != nil {
		return Exported{}, src.explain(err, "Could not read the source: ")
	}
	plan, err := tabular.PlanColumns(cols, choices, typed)
	if err != nil {
		return Exported{}, err
	}
	query, err := plan.Query(src.read, text, cols)
	if err != nil {
		return Exported{}, err
	}
	if err := src.f.Exec(ctx, "COPY ("+query+") TO "+duck.String(file)+" (FORMAT parquet)"); err != nil {
		return Exported{}, src.explain(err, "Import failed: ")
	}
	return Exported{Format: src.format, Retyped: len(plan.Converted)}, nil
}

func requireKind(conn null.Value[entities.Connection], kind string) (entities.Connection, error) {
	if !conn.Valid {
		return entities.Connection{}, apperr.Invalid("A %s connection is required", kind)
	}
	if conn.V.Kind != kind {
		return entities.Connection{}, apperr.Invalid("Connection '%s' is a %s connection", conn.V.Name, conn.V.Kind)
	}
	return conn.V, nil
}

func requireTable(spec Spec) (string, error) {
	t := strings.TrimSpace(spec.Table.String)
	if t == "" {
		return "", apperr.Invalid("table is required")
	}
	return t, nil
}
