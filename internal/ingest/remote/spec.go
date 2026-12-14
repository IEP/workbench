// Package remote imports from a URL, S3 or an external PostgreSQL / MySQL database, and keeps the
// connections those sources need (their secrets sealed in the metadata database).
//
// A URL is downloaded by the server itself, through a client that refuses private addresses, and then
// imported like an uploaded file. S3 objects and database tables are read by a short-lived DuckDB
// fetcher (duck.Fetcher) with the bundled extensions, running only SQL built here from the Spec: it
// previews the source, or writes the planned columns to a Parquet file in the workspace's files
// directory, which the workspace database then loads. Every import is a snapshot; its Definition is
// what a refresh needs to read it again.
package remote

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
)

// Spec is where a remote import reads from.
type Spec struct {
	// url | s3 | postgresql | mysql
	Kind string `json:"kind"`
	// url: the http(s) URL; s3: the s3:// URL (globs such as s3://bucket/data/*.parquet allowed).
	URL null.String `json:"url"`
	// url and s3: csv | tsv | jsonl | parquet (default: from the URL's extension).
	Format null.String `json:"format"`
	// s3 (optional: public buckets need none), postgresql, mysql.
	ConnectionID null.Int `json:"connectionId"`
	// postgresql: schema (default: the connection's, else public).
	Schema null.String `json:"schema"`
	// postgresql and mysql: table or view name.
	Table null.String `json:"table"`
}

// IsDatabase says whether the spec reads a database table.
func (s Spec) IsDatabase() bool { return s.Kind == "postgresql" || s.Kind == "mysql" }

// Label names the source: schema.table for databases, the URL otherwise (empty when unknown).
func (s Spec) Label() string {
	if s.IsDatabase() {
		if strings.TrimSpace(s.Schema.String) != "" {
			return s.Schema.String + "." + s.Table.String
		}
		return s.Table.String
	}
	return s.URL.String
}

// BaseName is what a table name is suggested from: the table, or the URL's last path segment.
func (s Spec) BaseName() string {
	if s.IsDatabase() {
		return s.Table.String
	}
	u := s.URL.String
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndexByte(u, '/'); i >= 0 {
		u = u[i+1:]
	}
	return u
}

// Characters a URL can't contain unencoded.
const urlIllegal = " \"<>\\^`{|}"

// CheckURL accepts only http(s) URLs without credentials: the source's origin is visible to everyone
// in the workspace. Private objects go through an S3 connection.
func CheckURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", apperr.Invalid("url is required")
	}
	u, err := url.Parse(s)
	if err != nil || strings.ContainsAny(s, urlIllegal) || strings.ContainsFunc(s, isControl) {
		return "", apperr.Invalid("Not a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", apperr.Invalid("Only http and https URLs are supported")
	}
	if u.User != nil {
		return "", apperr.Invalid("Don't put credentials in the URL (everyone in the workspace can see it). Use an S3 connection instead.")
	}
	if u.Hostname() == "" {
		return "", apperr.Invalid("The URL has no host")
	}
	return s, nil
}

// CheckS3URL accepts s3://bucket/key URLs (globs allowed). A query string or fragment is refused:
// DuckDB has read connection settings (endpoint, keys) from S3 URL parameters.
func CheckS3URL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", apperr.Invalid("url is required")
	}
	rest, ok := strings.CutPrefix(s, "s3://")
	if !ok {
		return "", apperr.Invalid("S3 sources take an s3://bucket/key URL")
	}
	if strings.ContainsAny(s, "?#\\ \"'") || strings.ContainsFunc(s, isControl) {
		return "", apperr.Invalid("Not a valid S3 URL (no query string, quotes or spaces)")
	}
	bucket, key, _ := strings.Cut(rest, "/")
	if bucket == "" || key == "" {
		return "", apperr.Invalid("S3 sources take an s3://bucket/key URL")
	}
	return s, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

var compressed = regexp.MustCompile(`\.(gz|zst|bz2|xz)$`)

// IsCompressed says whether the URL names a compressed file (.gz, .zst, .bz2, .xz).
func IsCompressed(rawURL string) bool {
	path := rawURL
	if u, err := url.Parse(rawURL); err == nil {
		path = u.Path
	}
	return compressed.MatchString(strings.ToLower(path))
}

// FileFormat is the given format, or the one the URL's extension implies (csv by default).
func FileFormat(given null.String, rawURL string) string {
	if g := strings.TrimSpace(given.String); g != "" {
		return strings.ToLower(g)
	}
	path := rawURL
	if u, err := url.Parse(rawURL); err == nil {
		path = u.Path
	}
	path = compressed.ReplaceAllString(strings.ToLower(path), "")
	switch {
	case strings.HasSuffix(path, ".parquet"):
		return "parquet"
	case strings.HasSuffix(path, ".tsv"), strings.HasSuffix(path, ".tab"):
		return "tsv"
	case strings.HasSuffix(path, ".jsonl"), strings.HasSuffix(path, ".ndjson"), strings.HasSuffix(path, ".json"):
		return "jsonl"
	}
	return "csv"
}
