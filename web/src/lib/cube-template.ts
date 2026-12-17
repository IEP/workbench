import { type Cube, type TableInfo, userTables } from './api'
import { isNumericType, isTemporalType } from './query-runner'

const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/

/** A member (or cube) name for a column or table: lower case, letters, digits and underscores. */
export const memberName = (s: string) =>
  s.toLowerCase().replace(/[^a-z0-9_]+/g, '_').replace(/^_+|_+$/g, '').replace(/^(\d)/, '_$1') || 'column'

/** A YAML scalar: bare when it's a plain identifier, otherwise double-quoted (JSON strings are YAML). */
const scalar = (s: string) => (IDENT.test(s) ? s : JSON.stringify(s))

/** A column as SQL: bare when it's a plain identifier (it then means {CUBE}.column), else quoted. */
export const columnSql = (c: string) => (IDENT.test(c) ? c : `{CUBE}."${c.replace(/"/g, '""')}"`)

export type DimensionType = 'string' | 'number' | 'time' | 'boolean'
export type ColumnMeasure = 'none' | 'sum' | 'avg' | 'min' | 'max' | 'count_distinct'

export function dimensionType(duckType: string): DimensionType {
  if (isTemporalType(duckType)) return 'time'
  if (isNumericType(duckType)) return 'number'
  if (/^BOOL/i.test(duckType.trim())) return 'boolean'
  return 'string'
}

/** What to make of one column of the source table. */
export type ColumnSpec = {
  column: string
  duckType: string
  member: string
  dimension: boolean
  type: DimensionType
  primaryKey: boolean
  measure: ColumnMeasure
}

/** A join to an existing cube, guessed from a *_id column. */
export type JoinSpec = { cube: string; column: string; key: string; selected: boolean }

export type CubeSpec = {
  name: string
  title: string
  table: string
  columns: ColumnSpec[]
  joins: JoinSpec[]
  /** Add a daily pre-aggregation of the measures over this time dimension (member name), if set. */
  rollupBy: string | null
}

const isKey = (c: string) => /(^id$|_id$|^id_)/i.test(c)

/** Tables a cube can be built on: not a cube's own rollup, not a parameterized analysis, with columns. */
export const cubeSourceTables = (tables: TableInfo[]) => userTables(tables).filter((t) => !t.cube && t.engine !== 'Macro' && t.columns.length > 0)

/** A unique cube name for table (not taken by a cube, and not "new", the editor's own address). */
export function cubeNameFor(table: string, taken: string[]) {
  const base = memberName(table) === 'new' ? 'new_cube' : memberName(table)
  let name = base
  for (let i = 2; taken.includes(name); i++) name = `${base}_${i}`
  return name
}

/** A first guess for a table: every column a dimension (id-like ones as keys), sums of numeric measures, joins from *_id columns. */
export function defaultSpec(table: TableInfo, cubes: Cube[]): CubeSpec {
  const name = cubeNameFor(table.name, cubes.map((c) => c.name))
  const used = new Set<string>(['count'])
  const columns = table.columns.map((c): ColumnSpec => {
    let member = memberName(c.name)
    while (used.has(member)) member += '_'
    used.add(member)
    const type = dimensionType(c.type)
    const key = isKey(c.name)
    return {
      column: c.name, duckType: c.type, member, dimension: true, type, primaryKey: member === 'id',
      measure: type === 'number' && !key ? 'sum' : 'none',
    }
  })
  const joins: JoinSpec[] = []
  for (const c of table.columns) {
    const m = /^(.*)_id$/i.exec(c.name)
    if (!m) continue
    const base = memberName(m[1])
    const candidates = [base, `${base}s`, `${base}es`, base.replace(/y$/, 'ies')]
    const target = cubes.find((cb) => candidates.includes(cb.name) && cb.name !== name)
    if (!target) continue
    const pk = target.dimensions.find((d) => d.primaryKey) ?? target.dimensions.find((d) => d.name.endsWith('.id'))
    if (!pk) continue
    joins.push({ cube: target.name, column: c.name, key: pk.name.slice(target.name.length + 1), selected: true })
  }
  return {
    name, title: name.replace(/_/g, ' ').replace(/^./, (x) => x.toUpperCase()), table: table.name, columns, joins,
    rollupBy: null,
  }
}

const measureName = (m: ColumnMeasure, member: string) =>
  m === 'sum' ? `total_${member}` : m === 'avg' ? `avg_${member}` : m === 'count_distinct' ? `unique_${member}` : `${m}_${member}`

/** The YAML for a spec. */
export function cubeYamlFromSpec(spec: CubeSpec): string {
  const dims = spec.columns.filter((c) => c.dimension)
  const measures = spec.columns.filter((c) => c.measure !== 'none')
  const joins = spec.joins.filter((j) => j.selected)
  const lines = [
    `name: ${spec.name}`,
    `title: ${scalar(spec.title || spec.name)}`,
    `sql_table: ${scalar(spec.table)}`,
  ]
  if (joins.length) {
    lines.push('', '# Cubes this one points to: their dimensions can break down this cube\'s measures.', 'joins:')
    for (const j of joins) {
      lines.push(`  - { name: ${j.cube}, relationship: many_to_one, sql: ${JSON.stringify(`{CUBE}.${columnSql(j.column).replace(/^\{CUBE\}\./, '')} = {${j.cube}.${j.key}}`)} }`)
    }
  }
  lines.push('', '# Types: string, number, time or boolean. A bare column belongs to this cube.', 'dimensions:')
  if (!dims.length) lines.push('  []')
  for (const d of dims) {
    lines.push(`  - { name: ${d.member}, sql: ${scalar(columnSql(d.column))}, type: ${d.type}${d.primaryKey ? ', primary_key: true' : ''} }`)
  }
  lines.push('', '# Types: count, count_distinct, sum, avg, min, max, or number (a formula over other measures).', 'measures:')
  lines.push('  - { name: count, type: count }')
  const measureNames: string[] = ['count']
  for (const m of measures) {
    const n = measureName(m.measure, m.member)
    measureNames.push(n)
    lines.push(`  - { name: ${n}, sql: ${scalar(columnSql(m.column))}, type: ${m.measure} }`)
  }
  const rollupDim = spec.rollupBy ? dims.find((d) => d.member === spec.rollupBy && d.type === 'time') : undefined
  if (rollupDim) {
    const additive = measures.filter((m) => m.measure !== 'count_distinct').map((m) => measureName(m.measure, m.member))
    lines.push(
      '',
      '# Rollup tables that answer matching queries without reading every row (built in the background).',
      'pre_aggregations:',
      '  - name: daily',
      `    measures: [${['count', ...additive].join(', ')}]`,
      '    dimensions: []',
      `    time_dimension: ${rollupDim.member}`,
      '    granularity: day',
      '    refresh_every_minutes: 60',
    )
  }
  lines.push('')
  return lines.join('\n')
}

/** A cube over a SELECT, for data no single table holds. */
export function sqlStarterYaml(name: string): string {
  return [
    `name: ${name}`,
    'sql: |',
    '  SELECT o.*, c.country',
    '  FROM orders o JOIN customers c ON c.id = o.customer_id',
    '',
    'dimensions:',
    '  - { name: country, sql: country, type: string }',
    '',
    'measures:',
    '  - { name: count, type: count }',
    '',
  ].join('\n')
}

/** The smallest valid cube, to write by hand. */
export function blankYaml(name: string, table: string): string {
  return [`name: ${name}`, `sql_table: ${scalar(table)}`, 'dimensions: []', 'measures:', '  - { name: count, type: count }', ''].join('\n')
}

// ---- the visual builder's guesses -------------------------------------------------------------------

/** The column a member's sql reads, when it's just a column of this cube (`col`, `{CUBE}.col`, `{CUBE}."col"`). */
export function columnOf(sql: unknown): string | null {
  if (typeof sql !== 'string') return null
  const s = sql.trim().replace(/^\{CUBE\}\./, '')
  if (IDENT.test(s)) return s
  const quoted = /^"((?:[^"]|"")+)"$/.exec(s)
  return quoted ? quoted[1].replace(/""/g, '"') : null
}

/** A dimension for a column: named after it, typed from its DuckDB type. */
export const dimensionFromColumn = (c: { name: string; type: string }) => ({ name: memberName(c.name), sql: columnSql(c.name), type: dimensionType(c.type) })

/** A measure for a column: the sum of a number, else the count of its distinct values. */
export function measureFromColumn(c: { name: string; type: string }) {
  // Numbers add up, except keys (id, customer_id…): summing ids means nothing; counting distinct ones does.
  const sum = dimensionType(c.type) === 'number' && !isKey(c.name)
  return { name: `${sum ? 'total' : 'unique'}_${memberName(c.name)}`, sql: columnSql(c.name), type: sum ? 'sum' : 'count_distinct' }
}

/** A join to another cube: this cube's <singular>_id column (when there is one) to that cube's primary key (or id). */
export function joinTo(target: Cube, columns: { name: string }[] | null) {
  const n = target.name.toLowerCase()
  const singulars = [...new Set([n.replace(/ies$/, 'y'), n.replace(/es$/, ''), n.replace(/s$/, ''), n])]
  const found = columns?.find((c) => singulars.some((s) => c.name.toLowerCase() === `${s}_id`))
  const column = found?.name ?? `${singulars.find((s) => s !== n) ?? n}_id`
  const pk = target.dimensions.find((d) => d.primaryKey)?.name.slice(target.name.length + 1) ?? 'id'
  return {
    name: target.name,
    relationship: 'many_to_one' as const,
    sql: `{CUBE}.${columnSql(column).replace(/^\{CUBE\}\./, '')} = {${target.name}.${pk}}`,
  }
}

// ---- panels ------------------------------------------------------------------------------------------

/** The columns a panel names: entity, year, measure name and value, and optionally the unit. */
export type PanelColumns = { entity: string; time: string; measure: string; value: string; unit: string }
export const PANEL_ROLES: { role: keyof PanelColumns; label: string; hint: string; optional?: boolean }[] = [
  { role: 'entity', label: 'Entity', hint: 'country, region…' },
  { role: 'time', label: 'Year', hint: 'an integer year' },
  { role: 'measure', label: 'Measure name', hint: 'which series a row belongs to' },
  { role: 'value', label: 'Value', hint: 'the number' },
  { role: 'unit', label: 'Unit', hint: 'optional', optional: true },
]

const PANEL_GUESSES: Record<keyof PanelColumns, string[]> = {
  entity: ['country', 'entity', 'region', 'iso3', 'code', 'country_name', 'area'],
  time: ['year', 'yr', 'period', 'time'],
  measure: ['sheet', 'measure', 'indicator', 'variable', 'series', 'metric'],
  value: ['value', 'val', 'amount', 'obs_value'],
  unit: ['unit', 'units', 'uom'],
}

/** The panel columns guessed from a table's column names (as `workbench cubes scaffold --panel`); '' when unknown. */
export function guessPanelColumns(table: TableInfo): PanelColumns {
  const pick = (role: keyof PanelColumns) =>
    PANEL_GUESSES[role].map((g) => table.columns.find((c) => c.name.toLowerCase() === g)?.name).find(Boolean) ?? ''
  return { entity: pick('entity'), time: pick('time'), measure: pick('measure'), value: pick('value'), unit: pick('unit') }
}

/** Whether a table looks like a panel: its entity, year, measure and value columns can all be guessed. */
export const looksLikePanel = (table: TableInfo) => {
  const g = guessPanelColumns(table)
  return !!(g.entity && g.time && g.measure && g.value)
}

/** A measure value as a member name, as the server slugs it: "Wind generation" → wind_generation. */
export const measureSlug = (v: string) => {
  const s = v.toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^_+|_+$/g, '')
  return /^[0-9]/.test(s) ? `_${s}` : s
}

/** The distinct measure values (with their unit, when it's the same on every row) of a panel's table. */
export function panelValuesSql(table: string, cols: PanelColumns) {
  const q = (c: string) => `"${c.replace(/"/g, '""')}"`
  const unit = cols.unit ? `CASE WHEN count(DISTINCT ${q(cols.unit)}) = 1 THEN any_value(${q(cols.unit)}) END` : 'NULL'
  return `SELECT CAST(${q(cols.measure)} AS VARCHAR) AS m, CAST(${unit} AS VARCHAR) AS u FROM ${q(table)} WHERE ${q(cols.measure)} IS NOT NULL GROUP BY 1 ORDER BY 1`
}

/** A panel cube's YAML: the panel block, with one measure per value (named by its slug). */
export function panelYaml(name: string, title: string, table: string, cols: PanelColumns, values: { from: string; unit: string | null }[]): string {
  const lines = [`name: ${name}`, `title: ${scalar(title || name)}`, `sql_table: ${scalar(table)}`, '',
    '# One value per entity, year and measure. Gives the dimensions entity and year, and a measure per value below;',
    '# values not listed are reachable by their slug. Queries can add modifiers: co2:yoy, co2:cagr(2015,2025)…',
    'panel:']
  for (const r of PANEL_ROLES) if (cols[r.role]) lines.push(`  ${r.role}: ${scalar(cols[r.role])}`)
  if (values.length) {
    lines.push('  # Set additive: false on intensities and shares: they are never summed over entities.', '  measures:')
    const used = new Set<string>()
    for (const v of values) {
      let base = measureSlug(v.from) || 'measure'
      if (base === 'entity' || base === 'year') base += '_measure'
      if (base.length > 60) base = base.slice(0, 60).replace(/_+$/, '')
      let n = base
      for (let i = 2; used.has(n); i++) n = `${base}_${i}`
      used.add(n)
      lines.push(`    ${n}: { from: ${JSON.stringify(v.from)}${v.unit ? `, unit: ${JSON.stringify(v.unit)}` : ''} }`)
    }
  }
  lines.push('')
  return lines.join('\n')
}
