import { useSyncExternalStore } from 'react'
import {
  api, isCubeOperator, isGranularity, type Cell, type CompiledCubeQuery, type Cube, type CubeMember, type CubeOperator, type CubeQuery,
  type Granularity,
} from './api'
import { cellKey, failQuery, runQuery } from './query-runner'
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
  opts: { cellId?: number; warn?: boolean } = {},
): Promise<CompiledCubeQuery | null> {
  const mine = ++seq
  latest.set(key, mine)
  let c: CompiledCubeQuery
  try {
    c = await api.compileCubeQuery(wsId, query)
  } catch (e) {
    if (latest.get(key) !== mine) return null
    setCompiled(key, null)
    await failQuery(wsId, key, (e as Error).message)
    return null
  }
  // A newer run of the same key started while this one compiled: it wins.
  if (latest.get(key) !== mine) return null
  setCompiled(key, c)
  const running = runQuery(wsId, key, c.sql, { cellId: opts.cellId, params: c.params })
  if (opts.warn) void warnIfLarge(wsId, key, c.sql, c.params)
  await running
  return c
}

/** Whether a cell has a query to run (SQL text, or a cube query that selects something). */
export function isRunnable(cell: Cell) {
  if (cell.kind === 'sql') return !!cell.content.trim()
  if (cell.kind === 'cube') return !isEmptyQuery(parseCubeQuery(cell.content))
  return false
}

/** Runs a SQL or cube cell under its cell key; SQL cells get the notebook's parameter values. */
export function runCell(wsId: number, cell: Cell, params: Record<string, string>) {
  if (cell.kind === 'cube') return runCubeQuery(wsId, cellKey(cell.id), cell.content, { cellId: cell.id })
  return runQuery(wsId, cellKey(cell.id), cell.content, { cellId: cell.id, params })
}
