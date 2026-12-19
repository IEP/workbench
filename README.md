# Workbench

A self-hosted data workbench: import data into an embedded DuckDB database per workspace, analyze it with SQL in notebooks, chart the results and keep
notes alongside. A single Go binary serves the API (Connect RPC) and an embedded React UI (Vite, TanStack, shadcn/ui,
Tailwind), and doubles as the command-line client agents and scripts use.

- **Import:** CSV, TSV, JSON lines and Parquet uploads, paste, messy Excel workbooks, web URLs, S3 objects and
  PostgreSQL / MySQL tables, each with a preview step.
- **Notebooks**, organized in nested folders: SQL cells with streamed, virtualized results, charts and markdown notes;
  cells that build on each other (`FROM revenue_by_region` reads the cell above), query parameters, history with
  restore, a report view.
- **Named analyses** (views and tables other SQL uses by name), lineage, scheduled refresh, column profiles, exports.
- **Cubes**: a semantic layer defined in YAML (dimensions, measures, segments, joins, pre-aggregations), explored
  by picking measures and dimensions, in notebooks as cube cells, and from the CLI and the assistant.
- **Panels**: cubes over entity × year × measure data whose measures are addressed by name and take time
  modifiers (YoY, change, index, rank, share, CAGR, peak year, first year above a threshold) instead of
  hand-written pivots and window functions; `workbench cubes scaffold TABLE --panel` writes one.
- **Entity registry**: the workspace's countries, regions and aggregates by code, the names each source gives them,
  and groups with year-bounded members (EU-27 without the UK from 2020), seeded from ISO 3166. Panels resolve
  names through it at query time, group by `group`, and add up only countries across entities; a match report
  lists a column's unknown names with near-miss suggestions (Entities page, `workbench entities`).
- **Reference tables**: small hand-kept tables (mappings, overrides, targets, alias lists) edited cell by cell in a
  grid, with a paste of a spreadsheet block, conflict checks between editors and a revertible change history.
- **Data checks** on tables and analyses (not null, unique, accepted values, row count, freshness, or SQL returning
  the failing rows), run after each refresh and on demand, with failing rows kept as samples. A failing check holds
  back the refreshes of what reads its table, and alerts go to a signed webhook (not email: the server has no mail
  sender).
- **Workspace search** across notebooks, cell SQL and markdown, analyses, cubes, macros, tables, columns and notes
  (Ctrl/⌘ K in the UI, `workbench search` in the CLI).
- **AI assistant** with your own provider key, and plain-language questions in reports answered only from cubes (the only
  mode viewers get); **CLI and agent skill** for the same operations.

## Install

Each [release](https://github.com/IEP/workbench/releases) has two builds, with `checksums.txt` beside them:

| Archive | What | Platforms |
| --- | --- | --- |
| `workbench_<version>_<os>_<arch>.tar.gz` | `workbench`: the server (`workbench serve`, with the UI and DuckDB extensions built in) and the CLI | Linux (amd64, arm64) |
| `workbench-client_<version>_<os>_<arch>.tar.gz` / `.zip` | `workbench-client`: the CLI alone, every command but `serve` | Linux, macOS, Windows (amd64, arm64) |

The Linux server needs glibc 2.35 or later (Ubuntu 22.04, Debian 12). There is no macOS or Windows server binary: run
the server in Docker there (or build it from source, below), and use `workbench-client` for the CLI. The image is `ghcr.io/iep/workbench:<version>` (also
`:latest`, and `:main` for the main branch). `workbench --version` and `workbench-client --version` print the release.

## Run (development)

Requirements: Go 1.27+ with a C toolchain (the DuckDB driver uses cgo: Xcode command line tools on macOS, `gcc`/`g++`
on Linux), [bun](https://bun.sh), `curl`, and for code generation [buf](https://buf.build). No database server and no
Docker: DuckDB is linked into the binary.

```sh
make run                                 # builds the UI, server and extensions, serves http://127.0.0.1:8080
make dev                                 # or: the server plus the UI's dev server with hot reload on :5173
```

Everything lives under `.workbench/` in the directory the server starts in (`workbench serve --home` uses
`~/.workbench` instead): metadata (accounts, workspaces, notebooks, …) in SQLite at `workbench.db`, and each workspace's
data in its own DuckDB database at `workspaces/<id>/data.duckdb`, next to its scratch files (`workspaces/<id>/files/`:
staged uploads, remote-import transfers, export files) and spill directory.

Single-user mode (`mode = "single"`, the default) has no login. The server therefore binds to `127.0.0.1` and refuses to
start on any other address unless `single.allow_remote = true`.

## Run (Docker)

```sh
docker compose up -d --build   # http://127.0.0.1:8080
```

Or run a released image instead of building one: `ghcr.io/iep/workbench:<version>`, with the same port, environment and
`/data` volume.

Compose runs just the workbench; there is nothing else to start. The image is the cgo binary on distroless `cc`
(glibc and libstdc++ for DuckDB), with the DuckDB extensions for the image's architecture built in. The container listens on all interfaces with `WORKBENCH_SINGLE_ALLOW_REMOTE=true`, which is
safe only because compose publishes the port on the host's `127.0.0.1`: keep it that way in single-user mode. The
`wbdata` volume holds `/data`: the metadata database, every workspace's DuckDB database and the generated `secret.key`
that encrypts stored provider keys and connection secrets. Back it up.

## Configuration

`workbench serve --config workbench.toml` (or `WORKBENCH_CONFIG`) reads a TOML file; `WORKBENCH_*` environment variables
override it (`duckdb.memory_limit_bytes` → `WORKBENCH_DUCKDB_MEMORY_LIMIT_BYTES`). Every setting, with its default and
meaning, is in [`workbench.example.toml`](workbench.example.toml). Unknown keys are errors, so a typo isn't silently
ignored.

The `[duckdb]` section sizes each workspace's database: `memory_limit_bytes` (past it, queries spill to disk) and
`threads` (0: one per CPU) per workspace; `idle_close`, after which an unused workspace database is closed and its memory
given back; `max_execution_time_seconds`, the upper bound for long jobs (imports, refreshes, analysis builds; queries
have `query.max_execution_time_seconds`); and `extension_dir`, a directory of extensions to load instead of the
built-in ones (default: none, the built-in ones).

## Build and test

```sh
make build       # bin/workbench with the UI and the DuckDB extensions embedded
make client      # bin/workbench-client: the CLI alone, no cgo (GOOS=windows GOARCH=amd64 make client cross-compiles)
make install     # the same, installed into GOBIN (default ~/go/bin)
make extensions  # only the DuckDB extensions, for this machine's platform (DUCKDB_PLATFORM=linux_amd64 for another)
make gen         # after changing proto/ or internal/store/queries: buf generate + sqlc generate
make test        # go test ./... and the UI's lint (DuckDB is embedded, so every test runs without services)
make lint        # go vet, golangci-lint (.golangci.yml), buf lint and the UI's lint
```

**Bundled extensions.** Remote imports (web URLs, S3, PostgreSQL, MySQL) use DuckDB's `httpfs`, `postgres_scanner` and
`mysql_scanner` extensions. The server never downloads them: `make extensions` fetches the builds for DuckDB v2.0.1 and
the host platform (`osx_arm64`, `osx_amd64`, `linux_amd64`, `linux_arm64`) from extensions.duckdb.org, gzipped, into
`internal/duck/extensions/<platform>/` once, and the Go build embeds them (about 44 MB), so the binary is all you deploy.
On first use the server unpacks one, unchanged (DuckDB still checks its signature), into `<data_dir>/extensions/`.
`duckdb.extension_dir` loads `<name>.duckdb_extension` files from a directory of yours instead. A binary built without
them (a plain `go build` before `make extensions`) still does file uploads, paste and everything else; remote imports
say the extension isn't included in this build.

**Versions and releases.** Builds carry a version (`internal/buildinfo`, set with `-ldflags -X`): `make` uses
`git describe` (`VERSION=` overrides it), CI the tag or the short commit. Pushing a `vX.Y.Z` tag publishes a release:
the `binary` workflow attaches both builds to a GitHub release, and the `image` workflow pushes `:X.Y.Z`, `:X.Y` and
`:latest`. A tag with a `-` (`v1.1.0-rc.1`) makes a prerelease and leaves `:latest` alone.

## Code layout

| Path | What |
| --- | --- |
| `cmd/workbench` | The binary: `serve` plus the client commands |
| `cmd/workbench-client` | The client commands alone, without cgo |
| `proto/workbench/v1` | The API contract; `gen/` (Go) and `web/src/gen` (TypeScript) are generated from it |
| `internal/domain/entities` | Entities: plain values, no storage or transport types |
| `internal/domain` | Repository interfaces only |
| `internal/tx` | Transactions carried in the context (`Runner.Execute`; nested calls join the outer one) |
| `internal/store` | SQLite: schema in `migrations/`, queries in `queries/`, sqlc output in `sqlcdb/`, repositories that map rows to entities |
| `internal/duck` | The DuckDB engine: one locked-down database per workspace, the statement gate, and the fetcher for remote sources |
| `internal/<feature>` | Services: `workspace`, `auth`, `query`, `notebook`, `ingest`, `analysis`, `refresh`, `cube`, `search`, `reference`, `assistant` |
| `internal/server` | HTTP server, request guard, uploads and sign-in endpoints; `server/rpc` maps services to Connect |
| `internal/cli` | Cobra commands; `cli/client` is the API client side |
| `internal/buildinfo` | The build's version and the API revision the server and the CLI exchange |
| `skills/workbench` | The agent skill, embedded in the binary |
| `web` | The React app |

Dependency injection is [fx](https://uber-go.github.io/fx/): each package wires itself in its own `fx.go`, and
`internal/cli/serve.go` lists the modules. Nullable values use `guregu/null`, not pointers.

## API

Connect RPC (Connect, gRPC and gRPC-Web protocols) under `/workbench.v1.<Service>/<Method>`; the services and messages are
documented in [`proto/workbench/v1`](proto/workbench/v1). Errors carry a Connect code and a message; DuckDB's error
class (`Parser`, `Binder`, `Catalog`, `Conversion`, …), when there is one, is in the `Workbench-Error-Code` header. Query results and exports stream as server-streaming
RPCs (`QueryService.RunQuery`, `ExportQuery`). `WorkspaceService.WatchWorkspace` streams what kind of thing changed in a workspace
(notebooks, data, catalog, cubes, …), whoever changed it, so the UI refetches what it shows; requests may name their
client in a `Workbench-Client` header, which comes back as the change's origin. Two endpoints are plain HTTP because browsers can't do them over Connect:

- `POST /api/workspaces/{ws}/uploads`: multipart file upload (field `file`, up to `imports.max_upload_bytes`), answering
  with an `ImportPreview` in JSON, or `{"error", "code"}` with an HTTP status.
- `GET /api/auth/oidc/login`: organization sign-in (redirect flow).

Single-user mode needs no authentication (loopback only). Multi-user mode takes a personal access token:

```sh
curl -H "Authorization: Bearer wbk_…" -H 'content-type: application/json' \
     -d '{}' http://localhost:8080/workbench.v1.WorkspaceService/ListWorkspaces
```

Tokens are created under *your account → access tokens*: scope `read` (acts as a viewer, so its SQL runs read-only),
`write` (editor) or `admin` (owner; plus site administration for
administrators), optionally bound to one workspace and expiring. Only a hash is stored. Tokens can't create tokens or
change passwords.

## CLI and agent skill

There is no MCP endpoint: agents use the `workbench` CLI, guided by its skill. A running server explains this to agents
at `/llms.txt` (with its own URL and whether a token is needed), and MCP clients probing `/mcp` are pointed there.

The same binary is the client; `workbench-client` (see [Install](#install)) is the client alone, with the same commands,
for machines that don't run a server. Point either at a server and go:

```sh
export WORKBENCH_URL=http://127.0.0.1:8080   # default
export WORKBENCH_TOKEN=wbk_…                 # multi-user mode
workbench tables list
workbench query run "SELECT region, sum(amount) FROM sales GROUP BY region"
workbench notebooks create "Q1 review" --folder Sales/2026
workbench --help
```

- Every command takes `-w/--workspace` (id or slug; optional when you have one workspace) and `--json`.
- Exit codes: 2 invalid, 3 not signed in or not allowed, 4 not found, 5 server unreachable, 130 interrupted.
- The server and the CLI send each other their version and API revision (`X-Workbench-Version`,
  `X-Workbench-Api-Revision` headers). A CLI newer than the server's API warns once, on stderr: the server may ignore
  options it doesn't know. An older CLI against a newer server just works.
- `workbench skill install` writes the agent skill to `~/.claude/skills/workbench/SKILL.md` (`skill show` prints it).
- Edits made through the CLI are each kept in a notebook's history (an agent's change between two of a person's edits
  never hides the state in between), so they're undoable.
- `tables drop NAME --yes` deletes a table or analysis (`--cascade` also drops the saved analyses that read it), and
  `imports file|remote|paste --replace --table NAME` swaps new rows into an existing import, keeping its name.
- `tables note NAME [--column COL] TEXT` stores a note (a caveat, a unit, a summing rule) on a table or column. Notes show
  in `tables describe`, on the table page and in the sidebar, and in what the assistant sees of the table.
- `tables create NAME COL[:TYPE]…` or `tables editable NAME` makes a reference table, edited with `tables rows`, `set`,
  `add-row`, `remove-rows` and `add-column`, each change kept in `tables history` and undone with `tables revert`.
  Rows are keyed by a `_row_id` column; a refresh, refresh schedule or replacing import of an editable table is
  refused, since it would drop the edits.
- `search WORDS…` finds where text appears (case-insensitive substrings; every word must match, a quoted argument is
  one phrase): `workbench search 'Net revenue'` lists the cells and analyses reading that metric.
- `notebooks push DIR` and `notebooks pull NOTEBOOK DIR` keep a notebook as a folder of `.sql`, `.md`, `.chart.yaml` and
  `.cube.json` files (plus `notebook.yaml`), matched to cells by a per-notebook key, so notebooks can live in git.
- Not offered on purpose: creating connections (their secrets would pass through an agent), dropping cubes, and
  account, token and member management. Use the UI for those.

## Multi-user mode

```sh
WORKBENCH_MODE=multi WORKBENCH_MULTI_BOOTSTRAP_ADMIN=admin WORKBENCH_MULTI_BOOTSTRAP_PASSWORD='…' make run
```

- The bootstrap settings create the first administrator when no account exists (remove them afterwards).
  Administrators create accounts; anyone signed in can create workspaces and owns what they create.
- Roles per workspace: **viewer** (browse, query), **editor** (import, notebooks, analyses, connections), **owner**
  (also members and deletion). The UI hides what a role can't do; the server enforces it (see *Isolation* below).
- Sessions: HttpOnly cookie with a random token (only its hash is stored); `multi.secure_cookie = true` behind HTTPS.
  Failed sign-ins are throttled per username and address.
- Each workspace is its own DuckDB database with its own memory and thread limits (`[duckdb]`); a query can't name
  another workspace's database or file. There are no hourly quotas: queries are bounded by
  `query.max_execution_time_seconds` and the memory limit.
- **Sign in with your organization (OIDC):** set `oidc.issuer`, `oidc.client_id`, `oidc.client_secret`, and register
  `https://<host>/api/auth/oidc/login` as redirect URI. Code flow with PKCE; the user then gets a normal workbench
  session. Accounts are matched by issuer + subject (never by username or email); first sign-ins create an account
  unless `oidc.auto_create = false`. With a provider that isn't your organization's own (Google, for example), set
  `oidc.allowed_emails` (verified emails only): each entry is an address (`alice@example.com`), a domain
  (`example.com`) or every subdomain of one (`*.example.com`). An entry that could never match stops the server
  from starting. `oidc.allowed_email_domains`, its former name, still works.
- Connections are used only by imports and refreshes (editors), never by SQL a person writes: no one can query or
  write through a connection directly. Its account still decides what editors can import.

## AI assistant (bring your own key)

- Add a key under *your account → AI assistant keys* (single-user mode: click your name in the sidebar):
  **Anthropic** (official Go SDK; default model `claude-opus-5-5`), **OpenAI**, **Google Gemini** (its
  OpenAI-compatible endpoint) or any **OpenAI-compatible** server (Ollama, vLLM, LM Studio…: give the base URL up to
  `/v1`). For providers other than Anthropic, type the model id.
- Open **Assistant** in a notebook. It sees the notebook's cells and can list and describe tables, sample rows and run
  SELECTs, always **read-only** (like a viewer), whatever your role.
- **It reuses what the workspace agreed on before writing SQL.** `search_workspace` searches notebooks, analyses, cubes,
  macros, entities and table notes; `lineage` shows what a table, analysis or cube reads and what reads it, with
  certified and deprecated analyses, broken reads, failing data checks and the notebook cells that mention it;
  `describe_cube` gives one cube in full (titles, descriptions, units, additivity, a panel's entity and year
  dimensions and its modifiers, joins); `entities` resolves a name or alias to its registry code and lists a group's
  members with their years. It is told to prefer a certified analysis or a cube measure over new SQL, and to say so
  when the only source is deprecated. `query_cube` results carry the double-counting guard's notes ("added up over
  countries only"), which the assistant passes on. It never changes anything
  itself: it suggests cells (SQL, notes, or a query with a chart of its result, its columns checked against the query),
  and you click *Add to notebook*. The conversation is kept per notebook and user; switching to another key carries a
  summary of it over.
- **Questions over cubes in reports.** Under a report, *Ask about this data* answers in **cube-only mode**: the
  assistant may only read the workspace's cubes and its entity registry (`list_cubes`, `describe_cube`, `entities`,
  `query_cube`), so answers stay inside the agreed measures and joins instead of free SQL, and nothing is proposed.
  `search_workspace` and `lineage` are left out: they point at tables and SQL this mode can't use. The server
  enforces it: only those tools are offered to the model, and any other call it makes anyway is refused without running. Each answer shows
  the cube queries it came from (measures, dimensions, filters, date ranges) with their results as a table or chart,
  so it can be checked. **Viewers always get cube-only mode**, in the report and in the notebook's assistant panel;
  editors get it in the report and keep the full assistant in the notebook. Each mode keeps its own conversation per
  report and user. A workspace with no cubes says so instead of offering the box. The asker's own provider key pays:
  a viewer adds one in their account settings like anyone else (there are no shared workspace keys).
- Keys are encrypted with AES-256-GCM under the server's secret key (`secret_key`, or a file generated at
  `<data_dir>/secret.key`), as are connection passwords and S3 secret keys. **Back it up**: without it stored keys and
  connections can't be decrypted and must be entered again. Keys are
  never returned (only their last four characters) and can't be read or used with a `read` token.
- In multi-user mode, OpenAI-compatible base URLs must resolve to public unicast addresses only (no loopback, private,
  link-local, CGNAT, reserved or IPv4-embedding IPv6 ranges); the server then connects to exactly the address it
  checked, so a DNS answer can't change in between, and doesn't follow redirects. Allow private endpoints with
  `llm.allow_private_base_urls = true` when every user is trusted.
- Remote imports follow the same rule in multi-user mode: web URLs, S3 endpoints and PostgreSQL / MySQL hosts must be
  public addresses unless `imports.allow_private_hosts = true` (the default in single-user mode; set it for a team
  server whose databases are on the internal network). The check happens when each connection is dialed: URL downloads
  use a client that checks every address, redirects included (at most 5); S3 requests from DuckDB go through a
  loopback proxy in the server that does the same; database connections are made to the exact address that was
  checked (`hostaddr=` for PostgreSQL), so a DNS answer can't change in between.
- A workspace's check-alert webhook follows that rule too (`imports.allow_private_hosts`): checked when an owner sets
  it and again as each delivery is dialed, with no redirects. Its signing secret is encrypted like connection secrets
  and never returned.
- Assistant replies never render images (a prompt-injected reply could leak data through an image URL), and HTML pages
  carry `Content-Security-Policy: img-src 'self' data: blob:`.

## Architecture notes

Design proposals for work not built yet live in `docs/design/` (for now: [the panel model and entity registry](docs/design/panel-model.md)).

- **Embedded DuckDB** (`internal/duck`, driver `github.com/duckdb/duckdb-go/v2`, DuckDB v2.0.1): each workspace's
  database is opened on first use and closed after `duckdb.idle_close` unused. Results are read row by row and
  written as JSON arrays: BIGINT, UBIGINT, HUGEINT and DECIMAL values, and non-finite floats, are strings so nothing
  loses precision in JavaScript. Column types are DuckDB's names (`BIGINT`, `VARCHAR`, `DECIMAL(18,3)`,
  `TIMESTAMP WITH TIME ZONE`, `INTEGER[]`, `STRUCT(…)`); there is no `Nullable` wrapper.
- **Query stream** (`QueryService.RunQuery`): a header (query id, column names and types), batches of rows, then
  exactly one `done` (rows, truncated) or `error`. Errors before the first message are ordinary RPC errors.
  `CancelQuery` interrupts a query; a client that goes away has its query interrupted too. One statement per request.
- **SQL dialect**: DuckDB's, which is close to PostgreSQL's (`"double-quoted"` identifiers, `'single-quoted'` strings,
  `date_trunc`, `count(*) FILTER (WHERE …)`, `list`, `unnest`). Notebooks written for the ClickHouse version of the
  workbench (`toStartOfMonth`, `countIf`, `{x:String}`, backticks, …) need editing.
- **Query parameters**: notebook SQL cells use typed placeholders with DuckDB types, `WHERE region = {region:VARCHAR}`
  or `{since:DATE}`. The notebook keeps one value per name; before a query runs, each placeholder becomes
  `CAST($name AS Type)` and its value is bound, so nothing is spliced into SQL. Only a DuckDB type name makes a
  placeholder: braces with anything else (`{k: 1}`, `{'k': date}`) are struct literals and stay as written. Viewers can
  try values without saving them.
- **Cells that build on each other** (`internal/notebook/chain.go`): a SQL cell reads a SQL cell above it as a table, by
  the cell's name or key when that is a plain identifier (any case). Run, export, estimate and chart checks send the
  cell's id, and the server puts the cells it reads, and those they read, first in its `WITH` as CTEs, in position
  order: still one read-only SELECT, nothing stored in between, kept results keyed by the compiled text (so editing an
  upstream cell makes them stale). Only cells above count: a name only a cell below has is an error naming both cells,
  as is a name two cells above share. A table (or view) wins over a cell of the same name: the name reads the table,
  exactly as before cells could be read, so no existing notebook changes its results; the cells below that read it
  get a warning naming the cell (rename the cell to read it), shown as a chip and, while editing, as a warning
  underline from `CheckQuery`. `workbench cells conflicts [NOTEBOOK]` lists the cells named like a table, and which
  cells below read the name. Names are found in DuckDB's parse tree, not by pattern.
  `NotebookService.GetCellDependencies` (and `workbench cells reads`) lists what reads what, with those warnings; the
  notebook shows it as chips on each cell. An analysis can't read cells: creating or updating one
  from a cell (`cell_id`) is refused, naming the cells, when the SQL reads any there; without a cell the server
  can't tell, and an unknown name fails as a missing table.
- **Parameterized analyses**: a *view* analysis with placeholders becomes a DuckDB table macro, the way to reuse a
  parameterized query across notebooks. Arguments go by position, in order of first use in its SQL:
  `region_daily('North')` or, from a notebook, `region_daily({region:VARCHAR})`. A *table* analysis can't have
  placeholders.
- **Folders** nest; names are unique among siblings. Deleting a folder moves its notebooks and subfolders up to its
  parent; a folder can't move into its own subtree.
- **History**: a cell's previous state is saved before every change and delete. Autosave bursts by one person within
  5 minutes count once; CLI changes are always kept. Restoring saves the current state first (so it can be undone) or
  brings a deleted cell back at its old position. The last 500 states per notebook are kept.
- **Report** (`/w/{ws}/r/{notebook}`): the notebook's notes and charts without the SQL. Opening it runs the SQL cells
  the charts plot with the notebook's parameter values; anyone in the workspace can try other values there.
- **Checking as you type** (`QueryService.CheckQuery`, `workbench query check`): half a second after typing stops,
  the SQL editor sends its text to be prepared, which parses and binds it (tables, columns, functions and macros
  resolved) with the person's role in a read-only session; nothing runs. A problem is underlined where DuckDB points,
  with its message and "Did you mean" hints on hover. Placeholders need no values; a notebook cell's check compiles in
  the cells it reads, so their names aren't errors. Completion offers tables, analyses, cells above, their columns
  (after `table.` or an alias, or unqualified for the tables the statement names, with types and notes) and the
  workspace's macros. Cube members are picked in the cube query builder: cubes aren't queryable from SQL.
- **Cost guard** (`QueryService.EstimateQuery`): running a query also asks DuckDB's `EXPLAIN` for the estimated rows of
  each table scan; past `query.warn_rows` a warning offers to stop it. A warning, never a refusal, and an estimate,
  not a bound.
- **Export** (`QueryService.ExportQuery`): CSV, TSV, JSON lines or Parquet, written by DuckDB's `COPY` into the
  workspace's scratch directory, then streamed and deleted. The file is complete before the first chunk, so every
  error, including more than `query.max_export_rows`, arrives before any data. `query.max_export_bytes` is counted by the
  server as it streams and can't be lifted by SQL.
- **Imports** are drafts: upload (or describe a remote source), preview, adjust and commit. DuckDB reads CSV, TSV, JSON
  lines and Parquet from the staged file (`read_csv`, `read_json`, `read_parquet`; columns inferred by `DESCRIBE`,
  retyped ones converted with `TRY_CAST`, so a value that doesn't fit becomes NULL); column types to choose from are
  `VARCHAR`, `BIGINT`, `DOUBLE`, `DECIMAL(38,10)`, `BOOLEAN`, `DATE` and `TIMESTAMP`. Excel workbooks are read by the
  server, which detects the table layout (titles, multi-row headers, gapped and side-by-side tables, totals) with every
  choice overridable.
- **Remote imports are snapshots**: a web URL is downloaded by the server (size-capped like an upload) and imported as
  a file. S3 objects and PostgreSQL / MySQL tables are read by a separate short-lived in-memory DuckDB instance (the
  *fetcher*), with network access and the bundled extensions, using SQL the server builds from the import's
  description (never SQL a person wrote), which hands the data to the workspace as Parquet. Refreshing re-reads
  the source into a new table swapped in within one transaction. Connection secrets are stored encrypted in the
  metadata database and given only to the fetcher, as temporary secrets.
- **Named analyses**: a SELECT saved as a view (always current) or a table (refreshed on demand, swapped in within one
  transaction). Dependencies come from DuckDB's parse tree (`json_serialize_sql`); loops are refused; rename and
  delete are refused while other analyses use the object (`DeleteTable` with `cascade` drops dependents deepest first).
  The table page shows each object's engine: `Table`, `View` or `Macro` (a parameterized analysis); DuckDB doesn't
  always report a byte size.
- **Cubes** (`internal/cube`): YAML per cube in the metadata database, parsed strictly (unknown keys are errors,
  problems carry their line) and checked against the workspace on save: one probe SELECT of every member through the
  same dependency check analyses use. A query (measures, dimensions, time dimensions with a granularity, filters,
  segments, order, limit) compiles to **one SELECT** that runs through the ordinary query path, so viewers stay
  read-only and the statement gate applies; the compiler itself never touches a database. Filter values never enter
  the SQL text: they become typed parameters (`{cube__p1:VARCHAR}`) sent with the query. Joins follow `many_to_one`
  and `one_to_one` relationships from the cube owning the measures; measures of a cube on the "one" side of a join
  are refused (they'd be counted once per row). **Pre-aggregations** are table analyses the cube owns
  (`<cube>__<name>`), built in the background after a save (a save never waits for them; a failure is shown on the
  cube, and a save during a build queues one more from the latest YAML) and refreshed like any table analysis (by hand or on their schedule), and changed
  only through the YAML. A query is served from one only when it's built from the current YAML and covers the query:
  its dimensions, additive measures (`avg` is kept as sum and count; `count_distinct` only at the rollup's own grain),
  a granularity derivable from the rollup's (a week rollup serves only weeks), and date ranges on its grain;
  otherwise the cube's own tables answer. Renaming or dropping a table a cube reads is refused, as for analyses.
  A **panel** (`panel:` block, `panel.go`) derives `entity`, an integer `year` and one `sum(value) FILTER (WHERE
  measure = …)` measure per measure value (`max` and never combined over entities when `additive: false`); values
  not listed resolve by slug in SQL. Measure **modifiers** (`modifier.go`, `kpi.revenue:yoy`) wrap the ordinary query
  as stage 1 (still served by pre-aggregations) in a CTE: per-row windows partitioned by every dimension but the
  year, with NULL across a missing year, then year filters, order and limit; or a per-entity GROUP BY. With
  `entities: registry` (`registry.go`) the cube's rows are a subquery joining the **entity registry**
  (`internal/registry`, SQLite tables from `0010_entity_registry.sql`) through its copies in the workspace database
  (`registry_entities`, `registry_aliases`, `registry_group_members`, reserved names, rebuilt when the registry's
  trigger-kept revision changes or the copy goes missing; each carries a marker comment, and a table of the user's
  under one of those names is never replaced: registry changes and panels are refused until it's renamed): `entity` becomes the code, unknown names keep their raw
  text, `group` fans out by year-bounded membership (a group filter alone is a semi-join), and a sum over several
  entities keeps `kind = 'country'` rows with a note in the compiled query. Design:
  [docs/design/panel-model.md](docs/design/panel-model.md).
- **Search** (`internal/search`, `CatalogService.SearchWorkspace`): an SQLite FTS5 index with the trigram tokenizer
  over notebook titles, cells, analyses, cubes and macro notes, kept current by triggers, so a quoted phrase is a
  case-insensitive substring match (a sheet name inside a string literal, part of an identifier). Table and column
  names and notes are matched against the live DuckDB catalog at query time, so a dropped table never shows up.
- **Scheduled refresh**: snapshot imports and table analyses can refresh every 5 minutes to 7 days. A sweep each minute
  starts what's due (at most 4 at once, one per workspace). Each run acts as whoever set the schedule and first
  re-checks they're still an active editor; if not, the schedule is cleared.
- **One identity seam.** `auth.Identity` produces the caller for every request (RPC, uploads, UI). Nothing else knows
  whether the server runs in single or multi mode.
- **Isolation is enforced in the server**, around DuckDB, since all workspaces share one process:
  - *A database per workspace.* Each workspace's DuckDB database is its own file; there is nothing to grant or revoke.
  - *External access off, configuration locked.* When a workspace database opens, the server sets its memory and
    thread limits, turns off extension autoloading and autoinstalling, limits file access to that workspace's scratch
    directory (`allowed_directories`), turns off external access (no other files, `..`, `ATTACH` of other databases,
    http(s), `INSTALL` or `LOAD`) and then locks the configuration, so no `SET` can undo any of it.
  - *Statement checks.* Every request is prepared on its own first: more than one statement is refused before anything
    runs. Editors' statements must be of an allowed type (no `ATTACH`/`DETACH`, `COPY`, `EXPORT`, `LOAD`, `SET`,
    transaction control or `CALL`).
  - *Viewers are read-only.* Viewers, `read` tokens, the assistant and previews may run only `SELECT`, and it runs
    inside a transaction that is always rolled back, so even a data-changing CTE (`WITH d AS (DELETE … RETURNING *)`)
    leaves nothing behind.
- **No live remote views, no hourly quotas.** Workspace SQL has no network, so remote sources are always imported as
  snapshots (refresh them, or schedule a refresh); the ClickHouse version's live views and per-workspace hourly quotas
  are gone.
- **Browser request guard.** In every mode a state-changing request with a foreign `Origin` is refused (CSRF); in
  single-user mode only loopback `Host` names (plus `single.allowed_hosts`) are answered, which defeats DNS rebinding.

## License

[MIT](LICENSE). Builds embed third-party code under its own licenses: DuckDB and its httpfs, postgres_scanner and
mysql_scanner extensions (MIT), which bundle curl, OpenSSL (Apache-2.0), libpq (PostgreSQL License) and MariaDB
Connector/C (LGPL-2.1, inside mysql_scanner, which `duckdb.extension_dir` can replace); the web UI bundles the Geist
fonts (OFL-1.1). Publish those licenses alongside any binary or image you distribute.
