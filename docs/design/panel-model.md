# Panel model and entity registry

Status: build steps 1–4 built (the panel block, per-row and per-entity modifiers in `internal/cube/panel.go` and
`internal/cube/modifier.go`; the entity registry and double-counting guard in `internal/registry` and
`internal/cube/registry.go`). Step 5 (units, events) is not built yet. Covers ideas 2.1 (panel model) and 2.2 (entity registry) from the energy-research
review, and leaves room for 2.3 (units) and 2.4 (events and series breaks).

The counts below come from the review. Sheet names, measure names and SQL in the examples are reconstructed to show
the shape of the problem; they are not copied from the energy-research notebooks.

## Why

The energy-research workspace is almost entirely *panel* data: an entity (country or region) × a year × a measure,
one value per row. The workbench sees only tables and columns, so every notebook rebuilds the panel by hand:

- 36 SQL files pivot the long table with `max(value) FILTER (WHERE sheet = '…')`; the sheet name `'CO2 from
  Energy'` alone appears 29 times.
- 11 files use `lag()` or other window functions for year-on-year changes, indexes and growth rates.
- 19 files handle country-name variants (`Viet Nam` / `Vietnam`, `Turkey` / `Türkiye`, Burma / Myanmar), and
  `wb_extract/fetch.py` has its own `OVERRIDES` dict. The World Bank table is unused partly because joining it means
  writing that mapping again.
- "Never sum across `entity_type`" is a rule people remember, not one the tool enforces.

Two concepts would remove most of that SQL:

- A **panel**: a long table declared with entity, year, measure and value columns, so measures are addressed by name
  and time operations (YoY, CAGR, index, peak year, threshold crossing, rank) are modifiers rather than hand-written
  window functions.
- An **entity registry**: one workspace-wide list of entities with codes, aliases and time-bounded group
  memberships, so every source joins on the same key and "SEA-6" means the same thing everywhere.

## What exists today

The cube layer (`internal/cube`) already has most of the plumbing:

- A cube is YAML (`model.go`) stored in SQLite (`0003_cubes.sql`). It has dimensions, measures (including `number`
  measures written over other measures), segments, joins and pre-aggregations, and it is exposed through
  `CubeService`, `workbench cubes …`, the cube editor and notebook cube cells.
- A `Query` (`query.go`) names measures, dimensions, time dimensions, filters, order and limit. `Compile`
  (`compile.go:99`) turns it into **one** flat statement: `SELECT … FROM root LEFT JOIN … WHERE … GROUP BY ALL
  HAVING … ORDER BY … LIMIT` (`compile.go:579-604`).

The limits that matter here:

1. **No window functions and no second pass.** Every time operation needs either a window over the grouped result
   (YoY, index, rank) or a reduction over years (CAGR, peak year, first year above). The compiler can't express
   either.
2. **Time is a timestamp.** A time dimension is `date_trunc(granularity, expr)` (`compile.go:559`), so a year comes
   out as `2025-01-01 00:00:00`, while panel data has an integer `year`.
3. **No parameters on cubes** (`check.go:140`). A base year or a threshold has to come from the query.
4. **Joins are many-to-one or one-to-one only** (`check.go:122`). A group → member countries fan-out, valid between
   two years, can't be modelled as a join.
5. **`ParseQuery` rejects unknown fields** (`query.go:72-80`). A new field breaks old clients that read a saved
   query; a new *member syntax* only breaks old servers.

## Design

### 1. A panel is a cube with a `panel:` block

A panel is not a new kind of object. It reuses the cube's storage, YAML, validation, CLI, editor, cube cells and
pre-aggregations, and adds a `panel:` block:

```yaml
name: ei
sql_table: ei_series
panel:
  entity: country          # column holding the entity name (or code)
  time: year               # integer column
  measure: sheet           # column naming the measure
  value: value             # numeric column
  unit: unit               # optional: carried into measure metadata (see Units)
  entities: registry       # optional: resolve entity names through the registry (see Entity registry)
  measures:                # optional: names and rules per measure value
    co2:       { from: "CO2 from Energy", unit: Mt, additive: true }
    tes:       { from: "Total energy supply", unit: EJ, additive: true }
    solar_twh: { from: "Solar generation", unit: TWh, additive: true }
    elec_twh:  { from: "Electricity generation", unit: TWh, additive: true }
    ci:        { from: "Carbon intensity", unit: t/TJ, additive: false }
```

From it the cube derives:

- **Dimensions** `entity` (string) and `year` (number, see §3), plus any dimensions the YAML still declares.
- **One measure per listed measure value.** `co2` compiles to
  `sum({CUBE}.value) FILTER (WHERE {CUBE}.sheet = 'CO2 from Energy')`. With `additive: false` it compiles to `max(…)`
  and the compiler refuses to aggregate it over more than one entity (see §4). This replaces the repeated
  `max(value) FILTER (WHERE sheet = …)` pivot.
- Measure values not listed under `measures:` are reachable by a slug of their value (`sheet` value
  `Wind generation` → `wind_generation`), so a panel works before anyone writes the list. `workbench cubes scaffold
  TABLE --panel` (idea 1.5) writes the full list from the distinct values.

Ordinary `number` measures over panel measures keep working: `share_solar: { type: number, sql: "100.0 *
{solar_twh} / {elec_twh}" }`.

### 2. Time operations as measure modifiers

A modifier is written after the measure with a colon, in the query's `measures` list:

| Modifier | Kind | Meaning |
|---|---|---|
| `ei.co2:yoy` | per row | change from the previous year, in % |
| `ei.co2:diff` | per row | change from the previous year, in the measure's unit |
| `ei.co2:index(1990)` | per row | value ÷ value in 1990 × 100 |
| `ei.co2:share_of(ei.world_co2)` | per row | value ÷ another measure × 100 (also usable without time) |
| `ei.co2:rank` | per row | rank among the entities in the result, per year (1 = largest) |
| `ei.co2:cagr(2015, 2025)` | per entity | compound annual growth between the two years, in % |
| `ei.co2:peak_year` | per entity | the year of the largest value |
| `ei.co2:peak` | per entity | the largest value |
| `ei.share_solar:first_year_above(10)` | per entity | the first year the value is above 10 |
| `ei.share_solar:years_between(1, 10)` | per entity | years from first above 1 to first above 10 |

The colon form keeps queries readable on the command line (`workbench cubes query -m ei.co2:yoy -d ei.entity -d
ei.year`) and in cube cell JSON, and it needs no new `Query` field, so saved queries stay readable by older clients.
The modifier's output column is the full string (`ei.co2:yoy`), titled e.g. "CO2 (YoY %)".

Rules the compiler enforces, each with an error naming the fix:

- A modifier needs the panel's `year` among the query's dimensions, except per-entity modifiers. Those *remove*
  `year` from the output: one row per entity.
- A query mixes per-row and per-entity modifiers only by asking for them in two queries; mixing them in one query
  is refused.
- Modifiers apply to panel measures and to `number` measures built on them.

### 3. Compilation: one SELECT becomes up to three stages

The existing compiler output becomes stage 1. Panel queries wrap it:

```sql
WITH base AS (                       -- stage 1: today's compiler, unchanged; may be served by a pre-aggregation
  SELECT entity, year, sum(value) FILTER (WHERE sheet = 'CO2 from Energy') AS co2, …
  FROM ei_series WHERE entity IN (…) GROUP BY ALL
),
series AS (                          -- stage 2: per-row modifiers, windows partitioned by every non-year dimension
  SELECT *,
    CASE WHEN lag(year) OVER w = year - 1                     -- a gap in the years gives NULL, not a 2-year change
         THEN 100.0 * (co2 / lag(co2) OVER w - 1) END         AS "ei.co2:yoy",
    100.0 * co2 / max(co2) FILTER (WHERE year = 1990) OVER (PARTITION BY entity)
                                                              AS "ei.co2:index(1990)"
  FROM base WINDOW w AS (PARTITION BY entity ORDER BY year)
)
SELECT * FROM series WHERE year BETWEEN 2000 AND 2025 ORDER BY entity, year
```

Per-entity modifiers use stage 3 instead of a final `SELECT *`:

```sql
SELECT entity,
  arg_max(year, co2)                                                        AS "ei.co2:peak_year",
  100.0 * (power(max(co2) FILTER (WHERE year = 2025) / max(co2) FILTER (WHERE year = 2015), 1.0 / 10) - 1)
                                                                            AS "ei.co2:cagr(2015, 2025)",
  min(year) FILTER (WHERE share_solar > 10)                                 AS "ei.share_solar:first_year_above(10)"
FROM series GROUP BY entity
```

Three details:

- **Year filters move after the windows.** A filter on `year` (a `date_range` or an `in`/`gte` filter) is applied in
  the last stage, not in stage 1. Otherwise the first year in range would have no YoY, and `index(1990)` would find
  no base year when the range starts at 2000. Entity and measure filters stay in stage 1, where they shrink the scan.
- **Gaps are not filled.** `lag` reads the previous *row*, so a missing year would make the next YoY span two
  years. Stage 2 uses `lag(co2) OVER w` only when the previous row's year is `year - 1`, as in the example above, and
  NULL otherwise. Gap filling stays out of scope.
- **Year stays an integer.** Panel time is a `number` dimension, not a `time` dimension, so `date_trunc` never
  touches it and outputs stay `2025`, not timestamps. Time-dimension features (granularity, `date_range`) are not
  needed for yearly panels; `in`, `gte` and `lte` filters cover the ranges. A panel with monthly data is out of
  scope for the first version.

Stage 1 is a plain cube query, so pre-aggregations keep working: a rollup by entity × year serves stage 1, and the
windows run over the small rollup.

### 4. Entity registry

A workspace-level registry, stored in the metadata store and mirrored into each workspace's DuckDB so plain SQL can
join it:

```sql
-- SQLite (metadata store)
entity        (workspace_id, code, name, kind)          -- code: ISO3 for countries ("IDN"); kind: country | region | aggregate
entity_alias  (workspace_id, code, alias, source NULL)  -- "Viet Nam", "Vietnam", "Burma"; source NULL = any source
entity_group  (workspace_id, name, title)               -- "sea6", "eu27", "ei_asia_pacific"
group_member  (workspace_id, group_name, code, from_year NULL, to_year NULL)  -- EU-27 without GBR from 2020
```

In DuckDB the registry appears as read-only tables `registry_entities`, `registry_aliases` and `registry_group_members`,
rebuilt when the registry changes. Those names are reserved, the same way `RequireNewName` reserves names ending in `__refresh`.

Using it:

- **Seed.** A built-in list of ISO 3166 countries with common aliases, plus a `workbench entities import FILE` for
  the workspace's own groups and aliases (CSV: `code,alias` / `group,code,from_year,to_year`).
- **Match report.** `workbench entities match TABLE --column country` lists the distinct names that match no alias,
  with near-miss suggestions (case-folded and accent-stripped), and `--add` accepts them as aliases. The same
  report runs after an import when the table is a registry panel, as an import warning.
- **In a panel**, `entities: registry` joins the alias table in stage 1, so `entity` becomes the code and
  `entity_name` the registry name. Two sources on the same panel key (EI and World Bank) can then be joined on
  `(code, year)` with no mapping SQL.
- **Groups** are a panel dimension `ei.group`. Group membership fans out (one country is in many groups) and depends
  on the year, so it is not a cube join (joins are many-to-one only). Stage 1 joins
  `registry_group_members gm ON code = gm.code AND year BETWEEN coalesce(from_year, year) AND coalesce(to_year, year)` and
  groups by the group name.

### 5. The double-counting guard

Entity `kind` makes "never sum across `entity_type`" a rule the compiler enforces. When a query aggregates an
additive measure over several entities (grouping by `group`, or not grouping by `entity`), stage 1 keeps only
`kind = 'country'` rows, and the result says so in its notes. It refuses outright when the panel has no registry
and has an `entity_type`-like column the YAML marks with `kind_column:`. A non-additive measure (an intensity, a
share) is never summed: aggregating it over entities is an error that names the measure.

### 6. Room for units (2.3) and events (2.4)

These are later layers. The design only keeps room for them:

- **Units.** `panel.unit` and the per-measure `unit` are carried into the cube's member metadata (`format` already
  exists there), so charts can label axes. A later `convert` modifier (`ei.tes:to(TWh, basis = substitution)`)
  fits the modifier syntax. Summing measures in different units is refused by the same check as non-additive
  measures.
- **Events and series breaks.** A `panel_event (workspace_id, code NULL, measure NULL, year, kind, label)` table,
  with kind `event` or `break`. Charts of a panel query draw them. A per-entity modifier whose window spans a
  `break` (CAGR across Indonesia's 2022 coal break) adds a warning to the result, the same way the CLI prints import
  warnings.

## Worked examples

These are reconstructed from the patterns the review counted, not copied from the notebooks.

**Pivot for one country (repeated in 36 files).**

```sql
SELECT year,
  max(value) FILTER (WHERE sheet = 'CO2 from Energy')       AS co2,
  max(value) FILTER (WHERE sheet = 'Total energy supply')   AS tes
FROM ei_series WHERE country = 'Indonesia' GROUP BY year ORDER BY year
```
becomes
```sh
workbench cubes query -m ei.co2 -m ei.tes -d ei.year --filter 'ei.entity equals IDN'
```

**Year-on-year change (11 files with `lag()`).**

```sql
SELECT country, year, 100.0 * (co2 / lag(co2) OVER (PARTITION BY country ORDER BY year) - 1) AS co2_yoy
FROM (SELECT country, year, max(value) FILTER (WHERE sheet = 'CO2 from Energy') AS co2 FROM ei_series GROUP BY ALL)
```
becomes `-m ei.co2:yoy -d ei.entity -d ei.year`. It is also more correct: run on a series missing 1992, the
hand-written query reports 1993's change from 1991 as a one-year change, while the modifier returns NULL.

**Solar ramp: years from 1% to 10% of electricity.**

```sql
WITH s AS (SELECT country, year,
  100.0 * max(value) FILTER (WHERE sheet = 'Solar generation') / max(value) FILTER (WHERE sheet = 'Electricity generation') AS share
  FROM ei_series GROUP BY ALL)
SELECT country, min(year) FILTER (WHERE share > 10) - min(year) FILTER (WHERE share > 1) AS years
FROM s GROUP BY country HAVING years IS NOT NULL ORDER BY years
```
becomes `-m ei.share_solar:years_between(1,10) -d ei.entity --order ei.share_solar:years_between(1,10)`.

**SEA-6 total, with names from two sources (19 files with name variants).** Today it is a hand-written `CASE` over
name spellings plus an `IN (…)` list of six countries. With the registry it becomes
`-m ei.co2 -d ei.year --filter 'ei.group equals sea6'`, and the World Bank panel answers the same filter with the
same six codes.

## Decisions

Taken on 2026-12-17, replacing the open questions:

1. **Modifier syntax.** The colon form (`ei.co2:yoy`) in the query's `measures`, with no new `Query` field. The
   visual query builder shows it as a per-measure modifier menu. The output column is the modifier in canonical
   form, without spaces (`ei.co2:cagr(2015,2025)`); an `order` entry may be written with spaces and is
   normalized the same way.
2. **Registry scope.** Per workspace, like everything else; not site-wide.
3. **Where entity matching happens.** At query time, through the alias join. Imports stay untouched, so a
   fixed alias needs no re-import.
4. **Non-annual panels.** Yearly panels only for now; quarterly and monthly panels are deferred until a workspace
   needs them.

Details settled while building steps 1–3:

- `additive` defaults to true. Measure values not listed are reachable by slug, computed in SQL
  (`lower`, runs of other characters as `_`, a leading digit prefixed with `_`); `cubes scaffold --panel`
  uses the same slug.
- A non-additive measure combined over several entities (no `entity` dimension and no `equals` filter on one
  entity) is refused with an error naming it. A pre-aggregation of one must include `entity`. The registry's
  `kind` guard (§5) goes in the same check (`plan.spansEntities`).
- `yoy`, `diff` and `index` need `year` among the dimensions. `share_of` doesn't (as the table says).
  `rank` needs `entity` and ranks within every other dimension; ties share a rank (`rank()`: 1, 1, 3) and a
  NULL value has no rank.
- Per-entity modifiers can't be mixed with plain measures (a plain measure has a value per year). Year filters
  apply before the per-entity reduction, so `peak_year` with `year >= 2000` is the peak since 2000. `peak_year`
  takes the first year on a tie; `cagr` is NULL when the start value isn't positive.
- Modifiers apply to one panel per query, and can't be filtered on.
- Because the compiler can't see the data, any slug-shaped name on a panel resolves as an unlisted measure:
  a typo like `ei.co2_from_enrgy` gives an all-NULL column rather than "no member", and a mistyped
  pre-aggregation measure passes the check. Listing the measures (`cubes scaffold --panel`) keeps the member
  list, the query builder and the assistant to the real ones.
- Modifier arguments are written back into the SQL as Go formats the parsed number (`+1990` → `1990`);
  non-finite numbers are refused.
- Units are carried as member and column metadata (`CubeMember.unit`, `CubeColumn.unit`); `panel.unit` names
  the unit column scaffold reads.

Details settled while building step 4:

- **Seeding is explicit**: `workbench entities seed` (or "Load ISO countries" on the Entities page) adds the
  built-in list (249 ISO 3166 countries with CLDR names and common data spellings, a World aggregate, the EU and
  ASEAN with accession years) where the registry lacks it, and never overwrites. Nothing is seeded behind the
  user's back.
- **Matching** ignores case and surrounding space only; the match report's near misses also ignore accents,
  punctuation, "&"/"and" and a leading "the", or allow one or two letters' difference in longer names. Each
  entity's code and name are aliases for any source; an alias may be limited to one source (a cube or table
  name), and wins there over an alias for any source. The join takes at most one code per name, so a bad
  registry can't multiply rows.
- **Unknown names stay**: an unmatched row keeps its raw name as `entity`, with no `entity_name` or kind, so it
  shows in per-entity results. The guard leaves it out of sums (it has no kind), and the note says so; an import
  into a registry panel's table warns with the count and examples.
- **Dimensions** of a registry panel: `entity` (the code), `entity_name`, `entity_kind`, `group`. `group` joins
  memberships (`LEFT JOIN`, so countries in no group show as NULL) only when it is a dimension; a `group` filter
  without it is an `EXISTS` semi-join, so a country in two picked groups counts once. A code's spans in one group
  can't overlap.
- **The guard** applies when a query sums an additive panel measure over several entities (no `entity` or
  `entity_name` dimension or single-value filter) and doesn't group or filter by `entity_kind`. With the registry,
  stage 1 keeps `entity_kind = 'country'` and `Compiled.Notes` (CompileCubeQueryResponse.notes) says so; with a
  `kind_column:` and no registry the query is refused. A pre-aggregation serves a query only when both or neither
  are guarded, and one with `group` only queries by `group`. A registry change reaches pre-aggregations at their
  next build.
- **The copies** in the workspace database are rebuilt in one transaction when the registry's revision (bumped by
  triggers) differs from the stamp on `registry_entities`, or a table is missing: checked once per data version.
  The names are reserved (new tables, drops, editable tables refuse them); the server rewrites them, so writes
  with SQL don't stick.
- **Two sources** are joined on `(entity, year)` in SQL over two panel queries: two long panels can't be one
  cube join.
- **Search** indexes one document per entity (kind code 6 in `search_doc`): its name, with its code, aliases and
  groups' titles.

## Build plan

Each step ships on its own and is useful without the next.

1. **Panel block, measures by name.** `panel:` in `model.go` and `check.go`, derived dimensions and measures, and
   `cubes scaffold --panel`. No modifiers yet. This already removes the pivot SQL.
2. **Per-row modifiers** (`yoy`, `diff`, `index`, `share_of`, `rank`): stage 2 in the compiler, year filters moved
   after the windows, and the gap rule. Tests against hand-written window SQL on the same data.
3. **Per-entity modifiers** (`cagr`, `peak`, `peak_year`, `first_year_above`, `years_between`): stage 3.
4. **Entity registry:** store tables, DuckDB mirror, seed list, `entities import|match`, `entities: registry` in
   panels, the `group` dimension, and the double-counting guard.
5. **Units, then events** (ideas 2.3 and 2.4), each on top of the metadata the earlier steps carry.
