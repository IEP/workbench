---
name: workbench
description: Drive a Workbench data server with the `workbench` CLI (or `workbench-client`, the same commands without the server). Covers browsing a workspace's tables, running DuckDB SQL, editing notebooks (cells, charts, parameters, history), importing files, URLs, S3 and databases, saving named analyses, and defining and querying cubes (a semantic layer of measures and dimensions in YAML). Use when asked to query or analyze data in Workbench, change a Workbench notebook, import data into Workbench, save an analysis there, or define or query metrics in Workbench.
---

# Workbench CLI

Workbench stores data in DuckDB, one database per workspace. Each workspace has tables, notebooks (SQL, markdown, chart and cube cells, grouped in folders), named analyses (SQL saved as a view or table), and cubes (metrics defined in YAML). The `workbench` CLI drives a running server.

The CLI comes in two builds with the same commands: `workbench`, which also runs the server (`workbench serve`), and `workbench-client`, which only talks to one (the only build on Windows). This skill writes `workbench`; if that isn't on the PATH, run `workbench-client` in its place.

## Connect

Point the CLI at the server once with environment variables. The same values also work as flags.

```sh
export WORKBENCH_URL=https://workbench.example.com   # --server, default http://127.0.0.1:8080
export WORKBENCH_TOKEN=wbk_...                        # --token, multi-user servers only
export WORKBENCH_WORKSPACE=sales                      # -w/--workspace, an id or slug
```

- A single-user server needs no token.
- On a multi-user server, the person creates a token in the web UI on their account page. A token has a scope (`read` for viewer, `write` for editor, `admin` for owner) and can be bound to one workspace. If a command fails with "not signed in" or "permission denied", ask the person for a token with the right scope. Never ask for their password.
- Without `-w`, the CLI uses your only workspace. If you have several, it errors and lists them. Run `workbench workspaces list` to see them.

## Workflow

1. Find the data. Read the schema before you write SQL.
   ```sh
   workbench tables list
   workbench tables describe orders     # columns, notes, kind, rows, dependencies, schedule
   workbench tables profile orders      # nulls, distinct values, min/max, quartiles, top values
   workbench lineage                    # what feeds what
   workbench search revenue region      # where text appears: notebooks, cells, analyses, cubes, macros, tables, columns, notes
   workbench cubes list                 # agreed metrics, if the workspace defines any
   ```
   Before you build something, search for existing work on it: `workbench search` matches case-insensitive substrings, every word must appear, and an argument quoted in the shell is one phrase (`workbench search 'Net revenue'` finds SQL reading that metric). Each hit says where it is (notebook and cell, analysis, table.column) with the matching line.

   Notes on a table or column (`note:` lines and the NOTE column of `describe`) are caveats from the people who know the data: units, series breaks, what must not be summed. Follow them, and mention one when it affects the answer.

   If a cube defines the metric you're asked about, query it with `workbench cubes query` (see Cubes) instead of writing the SQL yourself: its measures are the workspace's agreed definitions.

   If no cube defines it yet, propose one to the person before you write the same SQL again, when:
   - you're about to pivot long entity × year × measure data by hand (`max(value) FILTER (WHERE metric = …)`): suggest `workbench cubes scaffold TABLE --panel`;
   - the metric you're computing already appears in other notebooks or analyses (`workbench search` shows it);
   - the person, or others, will ask about the metric again.

   Ask first: a cube is a shared definition, and defining one needs editor rights. Then see Cubes.
2. Check a query you wrote, estimate it before running it on a big table, then run it with a limit.
   ```sh
   workbench query check --file report.sql   # nothing runs; exit 1 with LINE:COLUMN: Kind: message
   workbench query estimate 'SELECT * FROM events WHERE day >= current_date - 7'
   workbench query run --limit 50 'SELECT country, count(*) AS orders FROM orders GROUP BY country ORDER BY orders DESC'
   ```
   `query check` parses and binds the SQL as `query run` would with your role, so it catches syntax errors and unknown tables, columns and functions (with DuckDB's "Did you mean" hints) cheaply; placeholders need no values. For a notebook cell's text, add `--cell ID` so the cells it reads by name count. `--limit` defaults to 100 and goes up to 500 in table output. If stderr says the result was truncated, aggregate or filter it instead of raising the limit. Use `query export` when you need a whole result.
3. Keep durable work where the person can see it. Put it in a notebook (SQL cells, notes and charts), or save SQL that others should reuse as a named analysis.

Use `--json` when you parse output. Most commands then print the response as JSON. `query run` and `cells run` print NDJSON: one object per row, keyed by column name, in column order. 64-bit and larger integers (BIGINT, UBIGINT, HUGEINT), decimals and non-finite floats arrive as strings.

## DuckDB SQL rules

- Use query parameters for values, and never splice values into SQL text. Write placeholders as `{name:Type}` with a DuckDB type: `{country:VARCHAR}`, `{since:DATE}`, `{n:INTEGER}`, `{amount:DECIMAL(18,2)}`. Pass values with `--param name=value` on `query run`/`estimate`/`export`. For notebook cells, use the notebook's parameters (`workbench params set`). Each value is cast to its type.
  ```sh
  workbench query run --param country=DE --param since=2026-01-01 \
    'SELECT count(*) FROM orders WHERE country = {country:VARCHAR} AND day >= {since:DATE}'
  ```
- Braces whose part after the colon isn't a DuckDB type are struct literals, not placeholders: `{k: 1}` stays a struct. Quote the key (`{'k': date}`) when a struct value is a column named like a type.
- Send one statement per request. Viewers and `read` tokens may only run `SELECT`, and it changes nothing.
- An analysis with placeholders is a table macro. Call it with one argument per parameter, in order of first use in its SQL: `SELECT * FROM revenue_by_country('DE')`, or `revenue_by_country({country:VARCHAR})` with a parameter. `workbench analyses show NAME` lists its parameters.
- Use DuckDB dialect (close to PostgreSQL): `"double-quoted"` identifiers, `count(*)`, `date_trunc('month', day)`, `count(DISTINCT user_id)`, `quantile_cont(x, 0.9)`, `coalesce(x, 0)`, `count(*) FILTER (WHERE …)`, `unnest(list)`. Workspace SQL can't read files or URLs: import data first.

## Notebooks

You can address a notebook by id or exact title, and a cell by id. `notebooks show` lists cell ids. Folders nest. Address a folder by id, by its path from the top (`Sales/2026`), or by a bare name when only one folder has it; an ambiguous name fails and lists the candidate paths. Names are unique among siblings, ignoring case.

```sh
workbench notebooks list                          # folders and the notebooks in each
workbench notebooks show 12                       # cells: id, position, kind, content
workbench notebooks show 12 --markdown            # the notebook as a markdown document
workbench notebooks create 'Churn deep dive' --folder Sales/2026
workbench notebooks rename 12 'Churn, Q4'
workbench notebooks move 12 --folder Sales/2026   # or --top for the top level
workbench folders list                            # the tree, with each folder's path
workbench folders create Sales
workbench folders create 2026 --parent Sales
workbench folders move Sales/2026 --parent Archive   # with everything in it; or --top
workbench folders rename Sales/2026 FY2026
workbench folders delete Archive                  # its notebooks and subfolders move up to its parent
```

To edit cells, pass content as an argument, with `--file PATH`, or on stdin with `-`. If the content starts with `-` (a markdown list, a `-- comment` line), the CLI would read it as a flag. Put `--` before it, or send it through stdin or `--file`:

```sh
workbench cells add 12 "SELECT date_trunc('month', day) AS month, sum(total) AS revenue FROM orders GROUP BY month ORDER BY month"
workbench cells add 12 --kind markdown --position 0 'Revenue by month, all countries.'
workbench cells update 12 41 --file query.sql
workbench cells update 12 41 --name monthly_revenue
workbench cells move 12 41 0                       # 0-based position
workbench cells run 12 41                          # runs the cell's SQL with the notebook's params; an open notebook shows the result
workbench cells reads 12                           # which SQL cells each SQL cell reads by name
workbench cells conflicts                          # SQL cells named like a table (cells below read the table)
workbench cells note 12 'March dips because of the outage on 2026-03-14.'   # markdown at the end
workbench cells note 12 -- '- churn is up 3% since the EU plan change'
workbench cells delete 12 44
workbench params show 12
workbench params set 12 country DE
workbench params clear 12 country
```

A SQL cell can read a SQL cell above it as a table: `SELECT region, sum(total) FROM paid_orders GROUP BY region` reads the cell named (or keyed) `paid_orders`. Running it runs the cells it reads as CTEs of one statement, with the notebook's parameters. Only cells above count, and a table (or view) wins over a cell of the same name: `FROM orders` reads the table even below a cell named `orders`, with a warning (in `cells reads` and `query check --cell`); rename the cell to read it. Name cells with plain identifiers (`--name paid_orders`) to build on them. `query run` doesn't know cells, nor do analyses: saving a cell that reads other cells as an analysis is refused; put what it reads in its `WITH` first.

Run a SQL cell before you build a chart on it. When you finish, leave a short note that explains what you found.

## Charts

A chart cell plots the result of a SQL cell in the same notebook. Chart types are `bar`, `line`, `area`, `scatter`, `pie`, `combo`, `histogram`, `heatmap` and `kpi`. The server checks the column names against the cell's result. `x` defaults to the first column and `y` to the first numeric column.

```sh
workbench charts create 12 --source 41 --type line --x month --y revenue,orders
workbench charts create 12 --source 42 --type pie --x country --y orders
workbench charts update 12 43 --type bar           # options you leave out stay as they are
```

Charts show column names unless you label them. `--x-label` and `--y-label` set the axis titles. `--label COL=NAME` names a value column in the legend, the tooltip and a KPI's caption, and can be repeated. `COL` must be one of the chart's `y` columns. On update, labels you don't give stay; an empty value (`--y-label ''`, `--label orders=`) removes one. The chart's title is the cell's name.

```sh
workbench charts update 12 43 --x-label Month --y-label USD --label 'revenue=Net revenue'
```

## Notebooks as files

A notebook can live in git as a folder of cell files. `notebooks push` makes the notebook match the folder; `notebooks pull` writes the folder from the notebook. Prefer this to adding cells one by one when a notebook has more than a few cells or is kept in a repository.

```sh
workbench notebooks pull 12 ./notebooks/churn          # writes the files; gives cells without a key one
workbench notebooks push ./notebooks/churn --dry-run   # what would change
workbench notebooks push ./notebooks/churn --create    # the notebook named by notebook.yaml's title
workbench notebooks push ./notebooks/churn --notebook 12 --prune   # also delete keyed cells with no file
```

Files are cells in file-name order: `NN_key.sql` (a first line `-- name: Title` names the cell), `NN_key.md` (`<!-- name: Title -->`), `NN_key.chart.yaml` (`title`, `source` as a cell key, `type`, `x`, `y`, `x_label`, `y_label`, `labels`) and `NN_key.cube.json`. `notebook.yaml` holds `title:` and `params:`. A cell's key is the file name without its extension and leading number, so renumbering files reorders cells. Push updates only what changed, so pushing the same folder twice changes nothing. Cells without a key, such as ones the person added in the UI, are never touched. A `README.md` in the folder is not a cell. Pull refuses to overwrite a folder holding cell files the notebook has no cell for; ask the person before adding `--force`, which deletes them.

## History and undo

The CLI marks its requests with the `X-Workbench-Via: cli` header. The server uses it to save every CLI edit to a cell as its own revision. It never merges your edits with a person's autosave burst, so each change you make can be undone. Deleted cells can be restored too.

```sh
workbench history list 12 --limit 20
workbench history restore 12 311                   # the current state is saved first
```

## Named analyses

An analysis is SQL saved under a name. Other SQL reads it like a table. Commands address analyses by name. A `view` (the default) is always current. A `table` is a stored copy that you refresh.

```sh
workbench analyses list
workbench analyses show monthly_revenue
workbench analyses save monthly_revenue --notebook 12 --cell 41      # links the cell to it
workbench analyses save active_users --materialization table --sql 'SELECT ...'
workbench analyses update monthly_revenue --file monthly_revenue.sql # prints analyses it broke
workbench analyses refresh active_users
workbench analyses rename active_users weekly_active_users           # refused while others use it
workbench analyses status monthly_revenue certified                  # owners only
workbench analyses status old_revenue deprecated --note "Use monthly_revenue"
```

When `update` prints warnings, other analyses that use this one have stopped working. Fix them, or put the old SQL back.

An analysis can be `certified` (reviewed, safe to build on) or `deprecated` (kept for what still reads it). `list` and `show` print the status. Prefer certified analyses, and don't build new SQL on deprecated ones: `save` and `update` warn when the SQL reads one, with the owner's note on what to use instead. Changing a certified analysis's SQL clears its certification.

## Macros

A macro is a shared SQL function the workspace keeps, created with `CREATE MACRO` (for example `CREATE MACRO yoy(v, prev) AS v / prev - 1`). Before you write a growth rate, an index or a unit conversion by hand, check whether a macro already does it, and call it.

```sh
workbench macros list                      # signatures, notes and the analyses that call each
workbench macros note yoy "Growth over the previous value: yoy(v, lag(v) OVER (ORDER BY year))"
```

## Cubes

A cube is a semantic model in YAML over workspace tables. It defines dimensions (to group and filter by), measures (aggregates, or `number` formulas over other measures), segments (named filters), joins to other cubes, and pre-aggregations (rollup tables that serve matching queries faster). Members are named `cube.member`.

```sh
workbench cubes list
workbench cubes show orders                 # members, types, pre-aggregations: built, building, or why a build failed
workbench cubes query -m orders.revenue -d customers.country
workbench cubes query -m orders.count -t orders.created_at:month --filter orders.status=paid,shipped
workbench cubes query -m orders.revenue -t orders.created_at:day:2026-01-01..2026-01-31 --order orders.revenue:desc -n 10
workbench cubes query -m orders.revenue -d orders.status --sql    # the compiled SQL and its parameters
```

- `-t member:granularity[:from..to]` groups a time dimension by hour, day, week, month, quarter or year. With `member::from..to`, it only filters by date. Both dates are included.
- Filters: `member=a,b`, `!=`, `>`, `>=`, `<`, `<=`, `~text` (contains), `!~text`, `^=prefix`, `member:set`, `member:not_set`, `member:in_date_range:from,to`. A filter on a measure applies to the aggregate (HAVING).
- Measures are aggregated over the cube that owns them. The CLI refuses to mix measures of two cubes joined many-to-one, because the "one" side would be counted once per row. Query each cube separately.
- Result columns are named by member: `orders.revenue`, or `orders.created_at.month` for a time dimension.
- Stderr says when a pre-aggregation served the query and when it was built. Its data can be older than the tables.

Defining cubes needs editor (a `write` token):

```sh
workbench cubes show orders --yaml                 # save it as orders.yaml, edit, then:
workbench cubes validate -f orders.yaml            # problems with their YAML line
workbench cubes apply -f orders.yaml               # creates or updates it; pre-aggregations build in the background
workbench cubes refresh orders daily               # rebuild a pre-aggregation now
```

```yaml
name: orders
sql_table: orders              # or sql: SELECT …
joins:
  - {name: customers, relationship: many_to_one, sql: "{CUBE}.customer_id = {customers}.id"}
dimensions:
  - {name: status, sql: status, type: string}            # string | number | time | boolean
  - {name: created_at, sql: created_at, type: time}
measures:
  - {name: count, type: count}                            # count | count_distinct | sum | avg | min | max | number
  - {name: revenue, sql: amount, type: sum}
  - {name: aov, type: number, sql: "{revenue} / NULLIF({count}, 0)"}
segments:
  - {name: paid, sql: "{CUBE}.status = 'paid'"}
pre_aggregations:
  - {name: daily, measures: [count, revenue], dimensions: [status], time_dimension: created_at, granularity: day, refresh_every_minutes: 60}
```

In `sql`, a bare column belongs to the cube. `{CUBE}` is the cube itself, `{member}` is another of its members, and `{customers}` or `{customers.country}` refer to a joined cube. A cube's name can't change. A cube can't be deleted from the CLI.

### Panels and modifiers

A panel is a cube over a long table with one value per entity, year and measure (for example country × year × metric → value). Its `panel:` block derives the dimensions `entity` and `year` (an integer, never truncated to a date) and one measure per measure value, so you never pivot with `max(value) FILTER (WHERE metric = …)` by hand:

```sh
workbench cubes scaffold kpi_long --panel -o kpi.yaml   # lists every measure value; guesses the columns unless given (--entity, --time, --measure, --value, --unit)
workbench cubes apply -f kpi.yaml
```

```yaml
name: kpi
sql_table: kpi_long
panel:
  entity: country      # columns of the table
  time: year
  measure: metric
  value: value
  measures:            # optional: values not listed are reachable by slug ("Online revenue" → kpi.online_revenue)
    revenue: { from: "Net revenue", unit: USD m }
    margin:  { from: "Gross margin", unit: "%", additive: false }   # never summed: refused over several entities
measures:
  - {name: online_share, type: number, sql: "100.0 * {online_revenue} / {revenue}"}
```

A panel's measures take a modifier after a colon instead of hand-written window functions. Quote the ones with parentheses:

```sh
workbench cubes query -m kpi.revenue -m kpi.revenue:yoy -d kpi.entity -d kpi.year --filter 'kpi.year>=2020'
workbench cubes query -m 'kpi.revenue:index(2019)' -m kpi.revenue:rank -d kpi.entity -d kpi.year
workbench cubes query -m 'kpi.revenue:cagr(2020,2025)' -m kpi.revenue:peak_year -d kpi.entity --order 'kpi.revenue:cagr(2020,2025):desc'
workbench cubes query -m 'kpi.online_share:years_between(10,50)' -d kpi.entity
```

- Per row, by year (needs `-d kpi.year`): `yoy` (change from the previous year, %), `diff` (in the measure's unit), `index(2019)` (value ÷ 2019's × 100), `rank` (1 = largest among entities, per year; needs `-d kpi.entity`), `share_of(kpi.other)` (value ÷ another measure × 100; no year needed).
- One row per entity: `cagr(2020,2025)` (%), `peak`, `peak_year` (the first on a tie), `first_year_above(10)`, `years_between(10,50)`.
- Year filters apply after the modifiers, so a YoY for 2020 still compares with 2019 and `index(2019)` works with `kpi.year>=2020`. A missing year gives NULL (no change across a gap), never a two-year change.
- Per-row and per-entity modifiers go in separate queries; per-entity ones can't sit next to plain measures. Modifiers can't be filtered on; order by them with their full name. The result column is the measure with its modifier (`kpi.revenue:yoy`).
- A measure marked `additive: false` is refused when a row would combine several entities: group by `kpi.entity` or filter it to one entity.

### Entity registry

The workspace keeps one list of entities (countries by ISO 3166 alpha-3 code, regions, aggregates), the names sources give them, and groups with year-bounded members. A panel with `entities: registry` resolves its entity names through it when queried, so two sources spelling a country differently share one code:

```sh
workbench entities seed                                   # ISO countries with common aliases (Viet Nam, Türkiye/Turkey, Czechia…), World, EU, ASEAN; safe to rerun
workbench entities match kpi_long --column country        # names the registry doesn't know, with near-miss suggestions
workbench entities match kpi_long --column country --add  # accept each single suggestion as an alias
workbench entities alias add COD Congo --source crm_accounts   # an alias for one cube or table only
workbench entities add LATAM "Latin America" --kind region
workbench entities group add dach --title DACH
workbench entities group join eu GBR --from 1973 --to 2019   # years included; leave one out for open-ended
workbench entities import dach.csv                        # header code,alias[,source] | group,code,from_year,to_year[,title] | code,name[,kind]
workbench entities show VNM
workbench cubes query -m kpi.revenue -d kpi.year --filter kpi.group=dach
```

- In a registry panel `entity` is the code; `entity_name`, `entity_kind` (country, region, aggregate) and `group` are dimensions too. A name the registry doesn't know keeps its raw text, with no name or kind.
- Summing over several entities (no `entity` dimension, or by `group`) keeps only countries, and the result says so in a note (stderr in the CLI). Group or filter by `entity_kind` to choose kinds yourself.
- Without the registry, a panel may name a `kind_column:`; such a sum is then refused unless the query groups or filters by `entity_kind` or `entity`.
- Plain SQL can join the read-only copies `registry_entities`, `registry_aliases` (every code and name too) and `registry_group_members`; changes go through `workbench entities`, never SQL. A table of your own under one of those names is left alone, and the registry refuses to work until you rename it.
- Join two registry panels in SQL on `(entity, year)`: their entities are the same codes.

## Imports

```sh
workbench imports file ./orders.csv --table orders        # csv, tsv, jsonl, parquet, xlsx
workbench imports file ./budget.xlsx --dry-run            # preview only, nothing imported
workbench imports file ./orders.csv --types 'id int, placed date, amount decimal(10,2)' --exclude notes
workbench imports file ./events.jsonl --types-file events.schema.json --type-detection full
printf 'city,population\nBerlin,3850000\n' | workbench imports paste --table cities -
workbench imports paste --table events ./events.jsonl     # csv, tsv, jsonl text; format from the extension
workbench imports remote --kind url --url https://example.com/cities.csv --table cities
workbench imports remote --kind s3 --url 's3://bucket/events/*.parquet' --connection lake --table events
workbench imports remote --kind postgresql --connection crm --remote-table accounts
workbench connections list
workbench sources list
workbench tables refresh events                           # re-read a snapshot now
workbench tables schedule events --every 60               # minutes; --clear removes it
workbench imports file ./orders.csv --table orders --replace   # new rows for an existing import
workbench tables drop orders_old --yes                    # only when the person asked for it
workbench tables note orders "Amounts are in EUR, net of refunds."
workbench tables note orders --column region "Renamed EMEA → Europe in 2025."   # --clear removes it
```

Column types of CSV, TSV, JSON-lines and Excel imports are detected from the first rows. `--types` (or `--types-file`) declares some or all of them by column name: `'id int, name string, notes'`, a `CREATE TABLE`, `{"id": "integer"}`, a BigQuery/Frictionless field list or a JSON Schema. Type names from SQL, BigQuery, Spark and pandas work; a column without a type, typed `auto`, or left out is detected. A value that doesn't fit a declared type fails the import, with the column and value in the message. `--type-detection full` scans the whole file instead of a sample, `none` makes undeclared columns text. `--exclude a,b` leaves columns out; they're read as text, so their values never fail the import. Check with `--dry-run` first.

If you leave out `--table`, the table gets the preview's suggested name. `--replace` (on `file`, `remote` and `paste`) swaps in new rows for an existing import in one step: the table keeps its name, so views that read it keep working. Table analyses built on it keep their old rows until they are refreshed; the import warns which ones. Remote imports are snapshots: the data is copied once. Refresh it, or schedule a refresh, to pick up changes.

## Reference tables

A reference table is a small table kept by hand (a mapping, overrides, targets, an alias list) and edited cell by cell instead of re-imported. Any plain table of up to 10,000 rows can be made editable, or one can be created empty:

```sh
workbench tables create region_targets region target:DOUBLE    # types: VARCHAR (default), BIGINT, DOUBLE, DECIMAL(38,10), BOOLEAN, DATE, TIMESTAMP
workbench tables editable country_codes                         # an existing table; --off makes it plain again
workbench tables rows region_targets                            # rows with their KEY
workbench tables add-row region_targets region=North target=12.5
workbench tables set region_targets 3 target 13 --expect 12.5   # refused if the cell no longer holds 12.5
workbench tables remove-rows region_targets 4 7
workbench tables add-column region_targets owner                # optional TYPE, default VARCHAR
workbench tables history region_targets                         # who changed what, latest first, with edit ids
workbench tables revert region_targets 42                       # undo one edit
```

Rows are keyed by a `_row_id` column, which SQL sees like any other (`SELECT * EXCLUDE (_row_id)` leaves it out). Edits are all or nothing: a value that doesn't fit its column, or a cell that changed since it was read, is reported and nothing changes. Prefer `--expect` with the value you read, so you never overwrite someone else's edit. Changes made with raw SQL (`UPDATE`, `INSERT`) work but skip the history. While a table is editable, refreshing it, scheduling a refresh or replacing it with an import is refused, since that would drop its edits.

## Data checks

A check asserts something about a table or analysis. Checks run after each refresh of their table (for the registry copies `registry_*`, after each registry change) and on demand. While a check of severity `error` (the default) fails, or can't run, refreshes of everything that reads its table are held back ("Held back by failing check on …"); `--warn` only reports. Check a table before building on it, and after you change what feeds it.

```sh
workbench checks list orders                                       # checks with their latest result; no table: all
workbench checks add orders not_null -c customer_id
workbench checks add orders unique -c order_id                     # repeat -c for a key of several columns
workbench checks add orders accepted_values -c status --values open,shipped,cancelled
workbench checks add daily_sales row_count --min 1 --max 100000
workbench checks add fx_rates freshness --max-age 26h              # built that recently; -c ts checks a timestamp column instead
workbench checks add orders sql --warn --sql "SELECT * FROM orders WHERE total < 0"
workbench checks run orders                                        # failing rows are printed; exits 1 when any check fails
workbench checks history 3                                         # a check's latest runs
workbench checks edit 3 row_count --min 10                         # replaces the definition; the table stays
workbench checks remove 3
```

A `sql` check is a SELECT returning the failing rows: it passes when it returns none. Freshness without `-c` works for imports and table analyses, whose builds the workbench records. Owners point alerts at a webhook with `workbench checks webhook --url URL --secret S`; leave that to the person.

## Export

```sh
workbench query export 'SELECT * FROM orders' -o orders.parquet    # format from the extension
workbench query export --file report.sql --format csv -o report.csv
```

The CLI writes the file only after the export succeeds, so a failed export never leaves a partial file.

## Errors

Errors go to stderr with a non-zero exit code:

| Code | Meaning |
|------|---------|
| 2 | Invalid request or arguments |
| 3 | Not signed in, or not allowed |
| 4 | Not found |
| 5 | Server unreachable |
| 130 | Interrupted |

Ctrl-C stops a running query on the server.

## Dropping tables

`workbench tables drop NAME --yes` deletes a table, or a saved analysis of that name, for good. Data loss is the person's decision: run it only when they have asked for that table or analysis to be dropped. While saved analyses read it, the drop is refused and names them; tell the person those names and ask before adding `--cascade`, which drops them too. Tables that cubes read can't be dropped here.

## Not available here

The CLI leaves these out on purpose. If one is needed, ask the person to do it in the web UI:

- **Creating connections.** Their passwords and secret keys would pass through your context. You can list connections and use them by name.
- **Dropping cubes.**
- **Accounts, tokens, members and administration.**
