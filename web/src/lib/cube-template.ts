import type { TableInfo } from './api'
import { isNumericType, isTemporalType } from './query-runner'

const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/

/** A member name for a column: lower case, letters, digits and underscores. */
const memberName = (column: string) => column.toLowerCase().replace(/[^a-z0-9_]+/g, '_').replace(/^_+|_+$/g, '').replace(/^(\d)/, '_$1') || 'column'

/** A YAML scalar: bare when it's a plain identifier, otherwise double-quoted (JSON strings are YAML). */
const scalar = (s: string) => (IDENT.test(s) ? s : JSON.stringify(s))

function dimensionType(t: string) {
  if (isTemporalType(t)) return 'time'
  if (isNumericType(t)) return 'number'
  if (/^BOOL/i.test(t.trim())) return 'boolean'
  return 'string'
}

/**
 * A starting point for a new cube: over the first workspace table that isn't a cube's own rollup, with a
 * dimension per column and a count, and the rest (joins, sums, segments, pre-aggregations) as comments.
 */
export function starterCubeYaml(tables: TableInfo[]): string {
  const table = tables.find((t) => !t.name.includes('__') && t.columns.length) ?? null
  const name = table ? memberName(table.name) : 'orders'
  const title = name.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase())
  const columns = table?.columns.slice(0, 30) ?? [
    { name: 'id', type: 'BIGINT' },
    { name: 'status', type: 'VARCHAR' },
    { name: 'amount', type: 'DOUBLE' },
    { name: 'created_at', type: 'TIMESTAMP' },
  ]
  const used = new Set<string>()
  const dims = columns.map((c) => {
    let n = memberName(c.name)
    while (used.has(n)) n += '_'
    used.add(n)
    // A column that isn't a plain identifier is quoted in the SQL.
    const sql = IDENT.test(c.name) ? c.name : `"${c.name.replace(/"/g, '""')}"`
    const pk = n === 'id' ? ', primary_key: true' : ''
    return { n, sql, type: dimensionType(c.type), pk }
  })
  const numeric = dims.filter((d) => d.type === 'number' && !d.pk).slice(0, 2)
  const time = dims.find((d) => d.type === 'time')
  return [
    '# A cube describes a table once, for people who explore it without SQL: dimensions to group and',
    `# filter by, measures to aggregate. Queries name members as cube.member (e.g. ${name}.count).`,
    `name: ${name}`,
    `title: ${scalar(title)}`,
    `description: ${table ? scalar(`One row per ${table.name} row.`) : 'One row per order.'}`,
    `sql_table: ${scalar(table?.name ?? 'orders')}        # or: sql: SELECT … (exactly one of the two)`,
    '',
    '# joins:                      # cubes this one points to (it is on their many side)',
    '#   - name: customers',
    '#     relationship: many_to_one   # or one_to_one',
    '#     sql: "{CUBE}.customer_id = {customers}.id"',
    '',
    '# Types: string, number, time or boolean. {CUBE} is this cube; a bare column is {CUBE}.column.',
    'dimensions:',
    ...dims.map((d) => `  - { name: ${d.n}, sql: ${scalar(d.sql)}, type: ${d.type}${d.pk} }`),
    '',
    '# Types: count, count_distinct, sum, avg, min, max, or number (a formula over other measures: {count}).',
    'measures:',
    '  - { name: count, type: count }',
    ...(numeric.length
      ? numeric.map((d) => `  # - { name: total_${d.n}, sql: ${scalar(d.sql)}, type: sum }`)
      : ['  # - { name: revenue, sql: amount, type: sum, format: currency }']),
    '  # - { name: average, type: number, sql: "{total} / NULLIF({count}, 0)" }',
    '',
    '# segments:                   # named filters people can apply',
    `#   - { name: recent, sql: "{CUBE}.${time && IDENT.test(time.sql) ? time.sql : 'created_at'} >= current_date - INTERVAL 30 DAY" }`,
    '',
    '# pre_aggregations:           # rollup tables that answer matching queries without reading every row',
    '#   - name: daily',
    '#     measures: [count]',
    '#     dimensions: []',
    `#     time_dimension: ${time?.n ?? 'created_at'}`,
    '#     granularity: day          # hour, day, week, month, quarter or year',
    '#     refresh_every_minutes: 60 # optional: 5 to 10080',
    '',
  ].join('\n')
}
