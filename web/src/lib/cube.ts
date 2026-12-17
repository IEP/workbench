import { useSyncExternalStore } from 'react'
import {
  api, isCubeOperator, isGranularity, type Cell, type CompiledCubeQuery, type Cube, type CubeMember, type CubeOperator, type CubeFilter, type CubeQuery,
  type Granularity,
} from './api'
import { cellKey, failQuery, getResult, runQuery } from './query-runner'
import { warnIfLarge } from './cost-guard'

/**
 * Cube queries in the browser: their JSON form (what a cube cell keeps, snake_case as the server reads
 * it), the members of the workspace's cubes, and compile-then-run. A cube query compiles to SQL plus
 * params; that SQL runs through the same runner as SQL cells, under the same key, so charts and exports
 * treat a cube result like any other.
 */

export const GRANULARITIES: Granularity[] = ['hour', 'day', 'week', 'month', 'quarter', 'year']

export const EMPTY_QUERY: CubeQuery = { measures: [], dimensions: [], timeDimensions: [], filters: [], segments: [], order: [], limit: 0 }

const strings = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])
const objects = (v: unknown): Record<string, unknown>[] =>
  Array.isArray(v) ? v.filter((x): x is Record<string, unknown> => !!x && typeof x === 'object' && !Array.isArray(x)) : []

/** Reads a cube query from its JSON; anything unreadable is dropped (an empty cell is the empty query). */
export function parseCubeQuery(json: string): CubeQuery {
  let raw: unknown
  try {
    raw = json.trim() ? JSON.parse(json) : {}
  } catch {
    return EMPTY_QUERY
  }
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return EMPTY_QUERY
  const o = raw as Record<string, unknown>
  return {
    measures: strings(o.measures),
    dimensions: strings(o.dimensions),
    timeDimensions: objects(o.time_dimensions)
      .filter((t) => typeof t.dimension === 'string')
      .map((t) => ({
        dimension: t.dimension as string,
        granularity: typeof t.granularity === 'string' && isGranularity(t.granularity) ? t.granularity : undefined,
        dateRange: strings(t.date_range).length ? strings(t.date_range) : undefined,
      })),
    filters: objects(o.filters)
      .filter((f) => typeof f.member === 'string' && typeof f.operator === 'string' && isCubeOperator(f.operator))
      .map((f) => ({ member: f.member as string, operator: f.operator as CubeOperator, values: strings(f.values) })),
    segments: strings(o.segments),
    order: objects(o.order)
      .filter((x) => typeof x.member === 'string')
      .map((x) => ({ member: x.member as string, desc: x.desc === true })),
    limit: typeof o.limit === 'number' && o.limit > 0 ? Math.floor(o.limit) : 0,
  }
}

/** The query as compact JSON, with only the keys the server knows (it refuses unknown ones) and no empty ones. */
export function cubeQueryJson(q: CubeQuery): string {
  const o: Record<string, unknown> = {}
  if (q.measures.length) o.measures = q.measures
  if (q.dimensions.length) o.dimensions = q.dimensions
  if (q.timeDimensions.length) {
    o.time_dimensions = q.timeDimensions.map((t) => ({
      dimension: t.dimension,
      ...(t.granularity ? { granularity: t.granularity } : {}),
      ...(t.dateRange?.length === 2 && t.dateRange.every(Boolean) ? { date_range: t.dateRange } : {}),
    }))
  }
  if (q.filters.length) o.filters = q.filters.map((f) => ({ member: f.member, operator: f.operator, ...(f.values.length ? { values: f.values } : {}) }))
  if (q.segments.length) o.segments = q.segments
  if (q.order.length) o.order = q.order.map((x) => ({ member: x.member, ...(x.desc ? { desc: true } : {}) }))
  if (q.limit > 0) o.limit = q.limit
  return JSON.stringify(o)
}

/** Selects nothing: nothing to compile (as the server's Query.Empty). */
export const isEmptyQuery = (q: CubeQuery) => !q.measures.length && !q.dimensions.length && !q.timeDimensions.some((t) => t.granularity)

/** The result's columns, in the order the query names them: what `order` may refer to. */
export function outputKeys(q: CubeQuery): string[] {
  return [
    ...q.dimensions,
    ...q.timeDimensions.filter((t) => t.granularity).map((t) => `${t.dimension}.${t.granularity}`),
    ...q.measures,
  ]
}

/** Drops sort entries for columns the query no longer has (a member removed, a granularity changed). */
export function pruneOrder(q: CubeQuery): CubeQuery {
  const keys = outputKeys(q)
  const order = q.order.filter((o) => keys.includes(o.member))
  return order.length === q.order.length ? q : { ...q, order }
}

/** Short text for a query, e.g. "revenue, count by country, created_at (month)". */
export function describeCubeQuery(q: CubeQuery): string {
  const short = (m: string) => m.slice(m.indexOf('.') + 1)
  const what = q.measures.map(short).join(', ')
  const by = [...q.dimensions.map(short), ...q.timeDimensions.filter((t) => t.granularity).map((t) => `${short(t.dimension)} (${t.granularity})`)].join(', ')
  return [what, by && `by ${by}`].filter(Boolean).join(' ') || 'Empty query'
}

// ---- members ---------------------------------------------------------------

export type MemberKind = 'dimension' | 'measure' | 'segment'
export type MemberInfo = CubeMember & { kind: MemberKind; cube: Cube }

/** Every member of every cube, by full name (cube.member). */
export function memberIndex(cubes: Cube[]): Map<string, MemberInfo> {
  const m = new Map<string, MemberInfo>()
  for (const cube of cubes) {
    for (const d of cube.dimensions) m.set(d.name, { ...d, kind: 'dimension', cube })
    for (const d of cube.measures) m.set(d.name, { ...d, kind: 'measure', cube })
    for (const d of cube.segments) m.set(d.name, { ...d, kind: 'segment', cube })
  }
  return m
}

/** What a time dimension groups by when it is first picked. */
export const DEFAULT_GRANULARITY: Granularity = 'month'
/** A member's name without its cube. */
export const shortName = (name: string) => name.slice(name.indexOf('.') + 1)

/** A member's display name: its title, else its name without the cube. */
export function memberLabel(index: Map<string, MemberInfo>, name: string): string {
  const mod = parseModifier(name)
  if (mod) return `${memberLabel(index, mod.base)} (${modifierTitle(index, mod)})`
  const m = index.get(name)
  if (m) return m.title || shortName(name)
  // An output key of a time dimension: cube.member.granularity.
  const dot = name.lastIndexOf('.')
  const base = index.get(name.slice(0, dot))
  return base ? `${base.title || shortName(base.name)} (${name.slice(dot + 1)})` : name
}

/** Whether a member shows in the result (a time dimension: grouped by a granularity). */
export function isSelected(q: CubeQuery, m: MemberInfo) {
  if (m.kind === 'measure') return q.measures.includes(m.name)
  if (m.kind === 'segment') return q.segments.includes(m.name)
  if (m.type === 'time') return q.timeDimensions.some((t) => t.dimension === m.name && t.granularity)
  return q.dimensions.includes(m.name)
}

/** Adds or removes a name, keeping the list's order. */
export const toggleIn = (list: string[], name: string, on: boolean) => (on ? (list.includes(name) ? list : [...list, name]) : list.filter((x) => x !== name))

/** Adds a member to the query, or removes it (and any sort on it). */
export function setSelected(q: CubeQuery, m: MemberInfo, on: boolean): CubeQuery {
  if (m.kind === 'measure') return pruneOrder({ ...q, measures: toggleIn(q.measures, m.name, on) })
  if (m.kind === 'segment') return { ...q, segments: toggleIn(q.segments, m.name, on) }
  if (m.type !== 'time') return pruneOrder({ ...q, dimensions: toggleIn(q.dimensions, m.name, on) })
  const existing = q.timeDimensions.find((t) => t.dimension === m.name)
  let timeDimensions = q.timeDimensions
  if (on && !existing) timeDimensions = [...timeDimensions, { dimension: m.name, granularity: DEFAULT_GRANULARITY }]
  else if (on && existing) timeDimensions = timeDimensions.map((t) => (t === existing ? { ...t, granularity: t.granularity ?? DEFAULT_GRANULARITY } : t))
  // Unticked: a date range alone still limits the rows, so it stays.
  else if (existing?.dateRange?.some(Boolean)) timeDimensions = timeDimensions.map((t) => (t === existing ? { ...t, granularity: undefined } : t))
  else timeDimensions = timeDimensions.filter((t) => t.dimension !== m.name)
  return pruneOrder({ ...q, timeDimensions })
}

/** Changes a time dimension's granularity; a sort on it follows. */
export function setGranularity(q: CubeQuery, dimension: string, granularity: Granularity | undefined): CubeQuery {
  const old = q.timeDimensions.find((t) => t.dimension === dimension)?.granularity
  const timeDimensions = q.timeDimensions.map((t) => (t.dimension === dimension ? { ...t, granularity } : t))
  const order = granularity && old ? q.order.map((o) => (o.member === `${dimension}.${old}` ? { ...o, member: `${dimension}.${granularity}` } : o)) : q.order
  return pruneOrder({ ...q, timeDimensions, order })
}

const DATE_OPS: CubeOperator[] = ['in_date_range', 'before_date', 'after_date', 'equals', 'not_equals', 'set', 'not_set']
const STRING_OPS: CubeOperator[] = ['equals', 'not_equals', 'contains', 'not_contains', 'starts_with', 'set', 'not_set']
const NUMBER_OPS: CubeOperator[] = ['equals', 'not_equals', 'gt', 'gte', 'lt', 'lte', 'set', 'not_set']
const BOOLEAN_OPS: CubeOperator[] = ['equals', 'not_equals', 'set', 'not_set']

/** The operators that make sense on a member (measures compare as numbers). */
export function operatorsFor(m: MemberInfo | undefined): CubeOperator[] {
  if (!m) return STRING_OPS
  if (m.kind === 'measure' || m.type === 'number') return NUMBER_OPS
  if (m.type === 'time') return DATE_OPS
  if (m.type === 'boolean') return BOOLEAN_OPS
  return STRING_OPS
}

export const OPERATOR_LABELS: Record<CubeOperator, string> = {
  equals: 'is',
  not_equals: 'is not',
  contains: 'contains',
  not_contains: 'does not contain',
  starts_with: 'starts with',
  gt: '>',
  gte: '≥',
  lt: '<',
  lte: '≤',
  set: 'is set',
  not_set: 'is not set',
  in_date_range: 'between',
  before_date: 'before',
  after_date: 'after',
}

/** How many values an operator takes: none, one, two (a range) or any number. */
export function valueArity(op: CubeOperator): 0 | 1 | 2 | 'many' {
  switch (op) {
    case 'set':
    case 'not_set':
      return 0
    case 'in_date_range':
      return 2
    case 'before_date':
    case 'after_date':
    case 'gt':
    case 'gte':
    case 'lt':
    case 'lte':
      return 1
    default:
      return 'many'
  }
}

/** A filter as text: "Status is paid, refunded". */
export function filterText(index: Map<string, MemberInfo>, f: CubeFilter) {
  const n = valueArity(f.operator)
  const values = n === 0 ? '' : n === 2 ? ` ${f.values[0] ?? '…'} and ${f.values[1] ?? '…'}` : ` ${f.values.join(', ') || '…'}`
  return `${memberLabel(index, f.member)} ${OPERATOR_LABELS[f.operator]}${values}`
}

// ---- compile, then run ------------------------------------------------------

const compiled = new Map<string, CompiledCubeQuery>()
const listeners = new Map<string, Set<() => void>>()
const latest = new Map<string, number>()
let seq = 0

function setCompiled(key: string, c: CompiledCubeQuery | null) {
  if (c) compiled.set(key, c)
  else compiled.delete(key)
  listeners.get(key)?.forEach((l) => l())
}

/** The compiled form of the cube query last run under `key` (its SQL, params, pre-aggregation). */
export function useCompiled(key: string | undefined): CompiledCubeQuery | null {
  return useSyncExternalStore(
    (cb) => {
      if (!key) return () => {}
      let s = listeners.get(key)
      if (!s) listeners.set(key, (s = new Set()))
      s.add(cb)
      return () => s!.delete(cb)
    },
    () => (key ? compiled.get(key) ?? null : null),
  )
}

/**
 * Compiles a cube query (structured, or a cube cell's JSON) and runs the SQL with its params under
 * `key`, resolving once the run ends. A query that doesn't compile shows as that key's error. `warn`
 * offers to stop a large read.
 */
export async function runCubeQuery(
  wsId: number,
  key: string,
  query: CubeQuery | string,
  opts: { cellId?: number; warn?: boolean; limit?: number; draftYaml?: string; cachedOnly?: boolean } = {},
): Promise<CompiledCubeQuery | null> {
  const mine = ++seq
  latest.set(key, mine)
  let c: CompiledCubeQuery
  try {
    c = await api.compileCubeQuery(wsId, query, opts.draftYaml)
  } catch (e) {
    if (latest.get(key) !== mine) return null
    setCompiled(key, null)
    // Showing a kept result is best effort: a query that no longer compiles just hasn't run.
    if (!opts.cachedOnly) await failQuery(wsId, key, (e as Error).message)
    return null
  }
  // A newer run of the same key started while this one compiled: it wins.
  if (latest.get(key) !== mine) return null
  setCompiled(key, c)
  const running = runQuery(wsId, key, c.sql, { cellId: opts.cellId, params: c.params, limit: opts.limit, cachedOnly: opts.cachedOnly })
  if (opts.warn && !opts.cachedOnly) void warnIfLarge(wsId, key, c.sql, c.params)
  await running
  // Nothing kept: as before any run, no compiled form to show.
  if (opts.cachedOnly && latest.get(key) === mine && getResult(key).status === 'idle') setCompiled(key, null)
  return c
}

/** Whether a cell has a query to run (SQL text, or a cube query that selects something). */
export function isRunnable(cell: Cell) {
  if (cell.kind === 'sql') return !!cell.content.trim()
  if (cell.kind === 'cube') return !isEmptyQuery(parseCubeQuery(cell.content))
  return false
}

/**
 * Runs a SQL or cube cell under its cell key; SQL cells get the notebook's parameter values. With
 * `cachedOnly`, shows the server's kept result of the cell's last run instead, if still valid.
 */
export function runCell(wsId: number, cell: Cell, params: Record<string, string>, opts: { cachedOnly?: boolean } = {}) {
  if (cell.kind === 'cube') return runCubeQuery(wsId, cellKey(cell.id), cell.content, { cellId: cell.id, cachedOnly: opts.cachedOnly })
  return runQuery(wsId, cellKey(cell.id), cell.content, { cellId: cell.id, params, cachedOnly: opts.cachedOnly })
}

/**
 * Shows the kept results of cells without running anything: by default only of cells that haven't run in
 * this page yet (a notebook opened again); with `all`, of every cell, replacing what this page shows for
 * it (which may be from SQL or values edited since). Resolves to the cells that had none, now idle.
 */
export async function showCached(wsId: number, cells: Cell[], params: Record<string, string>, opts: { all?: boolean } = {}): Promise<Cell[]> {
  const todo = cells.filter((c) => isRunnable(c) && (opts.all || getResult(cellKey(c.id)).status === 'idle'))
  await Promise.all(todo.map((c) => runCell(wsId, c, params, { cachedOnly: true })))
  return todo.filter((c) => getResult(cellKey(c.id)).status === 'idle')
}

// ---- builder mode -----------------------------------------------------------

/** How cube queries are built: drag-and-drop shelves (the default) or the checkbox list. Kept in this browser. */
export type BuilderMode = 'shelves' | 'list'
const MODE_KEY = 'wb.cube.builder'
const modeListeners = new Set<() => void>()
let chosen: BuilderMode | null = null
function readMode(): BuilderMode {
  if (chosen) return chosen
  try {
    return localStorage.getItem(MODE_KEY) === 'list' ? 'list' : 'shelves'
  } catch {
    return 'shelves'
  }
}

export function useBuilderMode(): [BuilderMode, (m: BuilderMode) => void] {
  const mode = useSyncExternalStore(
    (cb) => {
      modeListeners.add(cb)
      return () => modeListeners.delete(cb)
    },
    readMode,
  )
  const set = (m: BuilderMode) => {
    chosen = m
    try {
      localStorage.setItem(MODE_KEY, m)
    } catch {
      // storage disabled: the choice lasts until reload
    }
    modeListeners.forEach((l) => l())
  }
  return [mode, set]
}

// ---- panel modifiers ----------------------------------------------------------

/**
 * A panel's measures take a modifier after a colon in the query's measures (ei.co2:yoy,
 * ei.co2:cagr(2015,2025)): time operations the server compiles to window functions. The key, without
 * spaces, is also the result column's name and what `order` refers to.
 */
export type ModifierArgs = 'none' | 'year' | 'years' | 'number' | 'numbers' | 'measure'
export type ModifierDef = { name: string; label: string; perEntity: boolean; args: ModifierArgs; help: string }

export const MODIFIERS: ModifierDef[] = [
  { name: 'yoy', label: 'Change from previous year, %', perEntity: false, args: 'none', help: 'Needs the year dimension; empty after a missing year.' },
  { name: 'diff', label: 'Change from previous year', perEntity: false, args: 'none', help: "In the measure's unit. Needs the year dimension." },
  { name: 'index', label: 'Index to a base year', perEntity: false, args: 'year', help: 'Value ÷ the base year\'s × 100. Needs the year dimension.' },
  { name: 'share_of', label: 'Share of another measure, %', perEntity: false, args: 'measure', help: 'Value ÷ the other measure × 100.' },
  { name: 'rank', label: 'Rank among entities', perEntity: false, args: 'none', help: '1 = largest, per year. Needs the entity dimension.' },
  { name: 'cagr', label: 'Annual growth (CAGR), %', perEntity: true, args: 'years', help: 'One row per entity.' },
  { name: 'peak', label: 'Peak value', perEntity: true, args: 'none', help: 'One row per entity.' },
  { name: 'peak_year', label: 'Peak year', perEntity: true, args: 'none', help: 'One row per entity; the first year on a tie.' },
  { name: 'first_year_above', label: 'First year above…', perEntity: true, args: 'number', help: 'One row per entity.' },
  { name: 'years_between', label: 'Years from one threshold to another', perEntity: true, args: 'numbers', help: 'One row per entity.' },
]

export type Modifier = { base: string; name: string; args: string[] }

/** A query measure's modifier, if it has one. */
export function parseModifier(key: string): Modifier | null {
  const colon = key.indexOf(':')
  if (colon < 0) return null
  const base = key.slice(0, colon)
  const rest = key.slice(colon + 1).trim()
  const open = rest.indexOf('(')
  if (open < 0) return { base, name: rest, args: [] }
  return { base, name: rest.slice(0, open).trim(), args: rest.slice(open + 1).replace(/\)\s*$/, '').split(',').map((a) => a.trim()) }
}

/** The measure a query measure reads: itself, or the one its modifier applies to. */
export const baseMeasure = (key: string) => (key.includes(':') ? key.slice(0, key.indexOf(':')) : key)

/** A modifier as the query writes it, in the server's canonical form (no spaces). */
export const modifierKey = (m: Modifier) => `${m.base}:${m.name}${m.args.length ? `(${m.args.join(',')})` : ''}`

export const modifierDef = (name: string) => MODIFIERS.find((d) => d.name === name)

/** Short words for a modifier, as the server titles its column: "YoY %", "index, 1990 = 100". */
export function modifierTitle(index: Map<string, MemberInfo>, m: Modifier): string {
  const [a = '…', b = '…'] = m.args
  switch (m.name) {
    case 'yoy': return 'YoY %'
    case 'diff': return 'change'
    case 'index': return `index, ${a} = 100`
    case 'share_of': return `% of ${memberLabel(index, a.includes('.') ? a : `${m.base.slice(0, m.base.indexOf('.'))}.${a}`)}`
    case 'rank': return 'rank'
    case 'cagr': return `CAGR ${a}–${b}, %`
    case 'peak': return 'peak'
    case 'peak_year': return 'peak year'
    case 'first_year_above': return `first year above ${a}`
    case 'years_between': return `years from ${a} to ${b}`
  }
  return m.name
}

/** Replaces the query measure `from` with `to` (a modifier added, changed or removed); a sort on it follows. */
export function replaceMeasure(q: CubeQuery, from: string, to: string): CubeQuery {
  if (from === to) return q
  const measures = q.measures.includes(to) ? q.measures.filter((x) => x !== from) : q.measures.map((x) => (x === from ? to : x))
  const order = q.order.map((o) => (o.member === from ? { ...o, member: to } : o))
  return pruneOrder({ ...q, measures, order })
}

/** Whether a member is a panel's measure: it takes modifiers. */
export const takesModifiers = (m: MemberInfo | undefined) => m?.kind === 'measure' && !!m.cube.panel
