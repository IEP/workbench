// Package config reads the server's settings: built-in defaults, then an optional TOML file, then
// WORKBENCH_* environment variables (each layer overrides the one before).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/emailallow"
)

// Mode is how the server decides who is calling.
type Mode string

const (
	// ModeSingle has no login: one fixed local user, loopback only.
	ModeSingle Mode = "single"
	// ModeMulti has accounts, workspaces with roles, sessions and tokens.
	ModeMulti Mode = "multi"
)

// Config is every server setting. The toml tags are the file's keys; WORKBENCH_<SECTION>_<KEY> is the
// matching environment variable.
type Config struct {
	Mode Mode `toml:"mode"`
	// HTTP listen address. Loopback by default: single-user mode has no login.
	Addr string `toml:"addr"`
	// Server-side files: the metadata database, the generated secret key, staged uploads.
	DataDir string `toml:"data_dir"`
	// SQLite database file for metadata (default <data_dir>/workbench.db).
	DatabasePath string `toml:"database_path"`
	// Base64 of 32 random bytes; encrypts stored secrets. When empty, one is generated into
	// <DataDir>/secret.key on first use. Back it up: without it, stored keys can't be decrypted.
	SecretKey string `toml:"secret_key"`

	Single  Single  `toml:"single"`
	Multi   Multi   `toml:"multi"`
	OIDC    OIDC    `toml:"oidc"`
	LLM     LLM     `toml:"llm"`
	DuckDB  DuckDB  `toml:"duckdb"`
	Query   Query   `toml:"query"`
	Imports Imports `toml:"imports"`
}

// Single holds the settings of single-user mode.
type Single struct {
	// Single mode exposes arbitrary SQL without auth; non-loopback binds are refused unless allowed.
	AllowRemote bool `toml:"allow_remote"`
	// Host names (besides loopback) a single-mode server answers to. Any other Host header is refused,
	// which defeats DNS rebinding.
	AllowedHosts []string `toml:"allowed_hosts"`
}

// Multi holds the settings of multi-user mode.
type Multi struct {
	// Created as an administrator on first start when no account exists yet (remove afterwards).
	BootstrapAdmin    string `toml:"bootstrap_admin"`
	BootstrapPassword string `toml:"bootstrap_password"`
	// How long a login lasts.
	SessionTTL time.Duration `toml:"session_ttl"`
	// Mark the session cookie Secure (serve over HTTPS, directly or behind a proxy).
	SecureCookie bool `toml:"secure_cookie"`
	// Failed logins allowed per username (and per client address) in 15 minutes.
	MaxFailedLogins int `toml:"max_failed_logins"`
}

// OIDC is organization sign-in (code flow with PKCE). Enabled when Issuer is set.
type OIDC struct {
	Issuer       string `toml:"issuer"`
	ClientID     string `toml:"client_id"`
	ClientSecret string `toml:"client_secret"`
	// Create an account the first time someone signs in through the provider.
	AutoCreate bool `toml:"auto_create"`
	// When set, only verified emails these entries match may sign in: an address (alice@example.com),
	// a domain (example.com) or every subdomain of one (*.example.com).
	AllowedEmails []string `toml:"allowed_emails"`
	// Deprecated: the former name of AllowedEmails, still honored (the two lists are joined).
	AllowedEmailDomains []string `toml:"allowed_email_domains"`
}

// EmailAllowlist is AllowedEmails and the deprecated AllowedEmailDomains together.
func (o OIDC) EmailAllowlist() []string {
	return append(slices.Clone(o.AllowedEmails), o.AllowedEmailDomains...)
}

// Enabled reports whether organization sign-in is configured.
func (o OIDC) Enabled() bool { return o.Issuer != "" }

// LLM holds the assistant's settings. Provider keys are per user and not configured here.
type LLM struct {
	// Let OpenAI-compatible base URLs point at private, loopback or link-local addresses. Unset: allowed
	// in single-user mode, refused in multi-user mode.
	AllowPrivateBaseURLs null.Bool `toml:"allow_private_base_urls"`
	// Tool-use rounds per assistant reply.
	MaxToolRounds int `toml:"max_tool_rounds"`
	// Where Anthropic requests go (tests).
	AnthropicBaseURL string `toml:"anthropic_base_url"`
}

// DuckDB holds the settings of the embedded database engine. Each workspace is its own DuckDB database
// under <data_dir>/workspaces/<id>, opened on first use and closed when idle.
type DuckDB struct {
	// Memory one workspace's database may use (queries spill to disk past it).
	MemoryLimitBytes int64 `toml:"memory_limit_bytes"`
	// Threads one workspace's database may use; 0 is one per CPU.
	Threads int `toml:"threads"`
	// A workspace database nobody used for this long is closed, giving its memory back.
	IdleClose time.Duration `toml:"idle_close"`
	// Upper bound for long jobs: imports, table refreshes, analysis builds.
	MaxExecutionTimeSeconds int `toml:"max_execution_time_seconds"`
	// A directory of the httpfs, postgres_scanner and mysql_scanner extensions remote imports load, as
	// <name>.duckdb_extension files, to use instead of the ones built into the binary. Default: none.
	ExtensionDir string `toml:"extension_dir"`
}

// Query limits what one query or export may return.
type Query struct {
	// Hard cap on rows returned to a client for one query.
	MaxResultRows           int64 `toml:"max_result_rows"`
	MaxExecutionTimeSeconds int   `toml:"max_execution_time_seconds"`
	// Hard cap on rows in one export; a bigger result is an error, never cut short.
	MaxExportRows int64 `toml:"max_export_rows"`
	// Hard cap on bytes in one export, counted as it streams; SQL can't lift it.
	MaxExportBytes int64 `toml:"max_export_bytes"`
	// Queries estimated to read more rows than this get a warning (never a refusal).
	WarnRows int64 `toml:"warn_rows"`
}

// Imports holds the limits of imports.
type Imports struct {
	// How long an uncommitted import draft (and its staged file) is kept.
	DraftTTL time.Duration `toml:"draft_ttl"`
	// Zip-bomb guard: total uncompressed size of an .xlsx workbook.
	XlsxMaxUncompressedBytes int64 `toml:"xlsx_max_uncompressed_bytes"`
	// Largest accepted upload.
	MaxUploadBytes int64 `toml:"max_upload_bytes"`
	// Let remote imports (URLs, S3 endpoints, PostgreSQL and MySQL hosts) reach private, loopback or
	// link-local addresses. Unset: allowed in single-user mode, refused in multi-user mode.
	AllowPrivateHosts null.Bool `toml:"allow_private_hosts"`
}

// EnvFile names the environment variable holding the config file path.
const EnvFile = "WORKBENCH_CONFIG"

// DataDirName is the data directory's name: under the working directory by default, or under the user's
// home directory when asked for.
const DataDirName = ".workbench"

// Load reads the configuration. path is the TOML file to read ("" for WORKBENCH_CONFIG, and no file
// when that is unset too); unknown keys in it are errors, so a typo isn't silently ignored. useHome puts
// the data directory at ~/.workbench, overriding data_dir from the file and the environment.
func Load(path string, useHome bool) (*Config, error) {
	if path == "" {
		path = strings.TrimSpace(os.Getenv(EnvFile))
	}
	c, err := load(path, os.Getenv)
	if err != nil || !useHome {
		return c, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find the home directory for the data directory: %w", err)
	}
	c.setDataDir(filepath.Join(home, DataDirName))
	return c, nil
}

func defaults() *Config {
	return &Config{
		Mode:    ModeSingle,
		Addr:    "127.0.0.1:8080",
		DataDir: DataDirName, // made absolute against the working directory by load
		Multi:   Multi{SessionTTL: 14 * 24 * time.Hour, MaxFailedLogins: 10},
		OIDC:    OIDC{AutoCreate: true},
		LLM:     LLM{MaxToolRounds: 10},
		DuckDB: DuckDB{
			MemoryLimitBytes:        2 << 30,
			IdleClose:               10 * time.Minute,
			MaxExecutionTimeSeconds: 3600,
		},
		Query: Query{
			MaxResultRows:           100_000,
			MaxExecutionTimeSeconds: 300,
			MaxExportRows:           5_000_000,
			MaxExportBytes:          2 << 30,
			WarnRows:                100_000_000,
		},
		Imports: Imports{
			DraftTTL:                 6 * time.Hour,
			XlsxMaxUncompressedBytes: 2 << 30,
			MaxUploadBytes:           4 << 30,
		},
	}
}

func load(path string, getenv func(string) string) (*Config, error) {
	c := defaults()
	if path != "" {
		md, err := toml.DecodeFile(path, c)
		if err != nil {
			return nil, fmt.Errorf("config file %s: %w", path, err)
		}
		if undecoded := md.Undecoded(); len(undecoded) > 0 {
			keys := make([]string, len(undecoded))
			for i, k := range undecoded {
				keys[i] = k.String()
			}
			return nil, fmt.Errorf("config file %s: unknown keys: %s", path, strings.Join(keys, ", "))
		}
	}
	e := env{get: getenv}
	c.Mode = Mode(strings.ToLower(e.str("WORKBENCH_MODE", string(c.Mode))))
	c.Addr = e.str("WORKBENCH_ADDR", c.Addr)
	c.DataDir = e.str("WORKBENCH_DATA_DIR", c.DataDir)
	c.DatabasePath = e.str("WORKBENCH_DATABASE_PATH", c.DatabasePath)
	c.SecretKey = e.str("WORKBENCH_SECRET_KEY", c.SecretKey)
	c.Single.AllowRemote = e.bool("WORKBENCH_SINGLE_ALLOW_REMOTE", c.Single.AllowRemote)
	c.Single.AllowedHosts = e.list("WORKBENCH_SINGLE_ALLOWED_HOSTS", c.Single.AllowedHosts)
	c.Multi.BootstrapAdmin = e.str("WORKBENCH_MULTI_BOOTSTRAP_ADMIN", c.Multi.BootstrapAdmin)
	c.Multi.BootstrapPassword = e.str("WORKBENCH_MULTI_BOOTSTRAP_PASSWORD", c.Multi.BootstrapPassword)
	c.Multi.SessionTTL = e.duration("WORKBENCH_MULTI_SESSION_TTL", c.Multi.SessionTTL)
	c.Multi.SecureCookie = e.bool("WORKBENCH_MULTI_SECURE_COOKIE", c.Multi.SecureCookie)
	c.Multi.MaxFailedLogins = e.int("WORKBENCH_MULTI_MAX_FAILED_LOGINS", c.Multi.MaxFailedLogins)
	c.OIDC.Issuer = e.str("WORKBENCH_OIDC_ISSUER", c.OIDC.Issuer)
	c.OIDC.ClientID = e.str("WORKBENCH_OIDC_CLIENT_ID", c.OIDC.ClientID)
	c.OIDC.ClientSecret = e.str("WORKBENCH_OIDC_CLIENT_SECRET", c.OIDC.ClientSecret)
	c.OIDC.AutoCreate = e.bool("WORKBENCH_OIDC_AUTO_CREATE", c.OIDC.AutoCreate)
	c.OIDC.AllowedEmails = e.list("WORKBENCH_OIDC_ALLOWED_EMAILS", c.OIDC.AllowedEmails)
	c.OIDC.AllowedEmailDomains = e.list("WORKBENCH_OIDC_ALLOWED_EMAIL_DOMAINS", c.OIDC.AllowedEmailDomains)
	if b := e.optBool("WORKBENCH_LLM_ALLOW_PRIVATE_BASE_URLS"); b.Valid {
		c.LLM.AllowPrivateBaseURLs = b
	}
	c.LLM.MaxToolRounds = e.int("WORKBENCH_LLM_MAX_TOOL_ROUNDS", c.LLM.MaxToolRounds)
	c.LLM.AnthropicBaseURL = e.str("WORKBENCH_LLM_ANTHROPIC_BASE_URL", c.LLM.AnthropicBaseURL)
	dk := &c.DuckDB
	dk.MemoryLimitBytes = e.int64("WORKBENCH_DUCKDB_MEMORY_LIMIT_BYTES", dk.MemoryLimitBytes)
	dk.Threads = e.int("WORKBENCH_DUCKDB_THREADS", dk.Threads)
	dk.IdleClose = e.duration("WORKBENCH_DUCKDB_IDLE_CLOSE", dk.IdleClose)
	dk.MaxExecutionTimeSeconds = e.int("WORKBENCH_DUCKDB_MAX_EXECUTION_TIME_SECONDS", dk.MaxExecutionTimeSeconds)
	dk.ExtensionDir = e.str("WORKBENCH_DUCKDB_EXTENSION_DIR", dk.ExtensionDir)
	q := &c.Query
	q.MaxResultRows = e.int64("WORKBENCH_QUERY_MAX_RESULT_ROWS", q.MaxResultRows)
	q.MaxExecutionTimeSeconds = e.int("WORKBENCH_QUERY_MAX_EXECUTION_TIME_SECONDS", q.MaxExecutionTimeSeconds)
	q.MaxExportRows = e.int64("WORKBENCH_QUERY_MAX_EXPORT_ROWS", q.MaxExportRows)
	q.MaxExportBytes = e.int64("WORKBENCH_QUERY_MAX_EXPORT_BYTES", q.MaxExportBytes)
	q.WarnRows = e.int64("WORKBENCH_QUERY_WARN_ROWS", q.WarnRows)
	im := &c.Imports
	im.DraftTTL = e.duration("WORKBENCH_IMPORTS_DRAFT_TTL", im.DraftTTL)
	im.XlsxMaxUncompressedBytes = e.int64("WORKBENCH_IMPORTS_XLSX_MAX_UNCOMPRESSED_BYTES", im.XlsxMaxUncompressedBytes)
	im.MaxUploadBytes = e.int64("WORKBENCH_IMPORTS_MAX_UPLOAD_BYTES", im.MaxUploadBytes)
	if b := e.optBool("WORKBENCH_IMPORTS_ALLOW_PRIVATE_HOSTS"); b.Valid {
		im.AllowPrivateHosts = b
	}
	if e.err != nil {
		return nil, e.err
	}

	dataDir, err := filepath.Abs(expandHome(c.DataDir))
	if err != nil {
		return nil, fmt.Errorf("data directory %s: %w", c.DataDir, err)
	}
	c.DatabasePath = expandHome(c.DatabasePath)
	c.DuckDB.ExtensionDir = expandHome(c.DuckDB.ExtensionDir)
	c.setDataDir(dataDir)
	return c, c.validate()
}

// setDataDir moves the data directory, and with it the metadata database unless that was set on its
// own. Workspace databases and staged files always live under the data directory.
func (c *Config) setDataDir(dir string) {
	if c.DatabasePath == "" || c.DatabasePath == filepath.Join(c.DataDir, "workbench.db") {
		c.DatabasePath = filepath.Join(dir, "workbench.db")
	}
	c.DataDir = dir
}

// expandHome replaces a leading "~/" with the user's home directory.
func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}

func (c *Config) validate() error {
	if c.Mode != ModeSingle && c.Mode != ModeMulti {
		return fmt.Errorf("mode must be single or multi, not %q", c.Mode)
	}
	if c.OIDC.Enabled() && (c.OIDC.ClientID == "" || c.OIDC.ClientSecret == "") {
		return errors.New("oidc.issuer needs oidc.client_id and oidc.client_secret")
	}
	if _, err := emailallow.Parse(c.OIDC.EmailAllowlist()); err != nil {
		return fmt.Errorf("oidc.allowed_emails: %w", err)
	}
	return nil
}

// AllowPrivateImportHosts resolves the imports setting's mode-dependent default.
func (c *Config) AllowPrivateImportHosts() bool {
	return c.Imports.AllowPrivateHosts.ValueOr(c.Mode == ModeSingle)
}

// AllowPrivateBaseURLs resolves the LLM setting's mode-dependent default.
func (c *Config) AllowPrivateBaseURLs() bool {
	return c.LLM.AllowPrivateBaseURLs.ValueOr(c.Mode == ModeSingle)
}

type env struct {
	get func(string) string
	err error
}

func (e *env) str(key, def string) string {
	if v := strings.TrimSpace(e.get(key)); v != "" {
		return v
	}
	return def
}

func (e *env) list(key string, def []string) []string {
	v := strings.TrimSpace(e.get(key))
	if v == "" {
		return def
	}
	var out []string
	for s := range strings.SplitSeq(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (e *env) bool(key string, def bool) bool {
	return e.optBool(key).ValueOr(def)
}

func (e *env) optBool(key string) null.Bool {
	v := strings.TrimSpace(e.get(key))
	if v == "" {
		return null.Bool{}
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		e.fail(key, v)
		return null.Bool{}
	}
	return null.BoolFrom(b)
}

func (e *env) int(key string, def int) int {
	return int(e.int64(key, int64(def)))
}

func (e *env) int64(key string, def int64) int64 {
	v := strings.TrimSpace(e.get(key))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		e.fail(key, v)
		return def
	}
	return n
}

func (e *env) duration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(e.get(key))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		e.fail(key, v)
		return def
	}
	return d
}

func (e *env) fail(key, value string) {
	if e.err == nil {
		e.err = fmt.Errorf("invalid %s: %q", key, value)
	}
}
