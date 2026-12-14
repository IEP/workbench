import { useSyncExternalStore } from 'react'
import { api, queryEvents } from './api'

/**
 * Streams query results (a header, row batches, then done or error) into a small external store keyed
 * by cell id, so a chart cell can read the result of the SQL cell it visualizes.
 */

export type QueryResult = {
  status: 'idle' | 'running' | 'done' | 'error' | 'cancelled'
  columns: string[]
  types: string[]
  rows: unknown[][]
  truncated: boolean
  error?: string
  startedAt?: number
  elapsedMs?: number
  queryId?: string
  sql?: string
  /** Shown from the server's cache instead of run: when the run that produced it started (ms since the epoch). */
  cachedAt?: number
}

const EMPTY: QueryResult = { status: 'idle', columns: [], types: [], rows: [], truncated: false }

const results = new Map<string, QueryResult>()
const listeners = new Map<string, Set<() => void>>()
const controllers = new Map<string, AbortController>()

function set(key: string, value: QueryResult) {
  results.set(key, value)
  listeners.get(key)?.forEach((l) => l())
}

export function getResult(key: string): QueryResult {
  return results.get(key) ?? EMPTY
}

export function useQueryResult(key: string | undefined): QueryResult {
  return useSyncExternalStore(
    (cb) => {
      if (!key) return () => {}
      let s = listeners.get(key)
      if (!s) listeners.set(key, (s = new Set()))
      s.add(cb)
      return () => s!.delete(cb)
    },
    () => (key ? getResult(key) : EMPTY),
  )
}

export const cellKey = (cellId: number) => `cell:${cellId}`

/**
 * Runs SQL and streams rows into the store under `key`. Re-running a key cancels the previous run.
 * `cachedOnly` runs nothing: it shows the result the server kept from the last run of the same SQL and
 * values, if the data hasn't changed since, and otherwise leaves the key idle.
 */
export async function runQuery(
  wsId: number,
  key: string,
  sql: string,
  opts: { limit?: number; cellId?: number; params?: Record<string, string>; cachedOnly?: boolean; keepOnMiss?: boolean } = {},
) {
  await cancelQuery(wsId, key, false)
  const controller = new AbortController()
  controllers.set(key, controller)
  const queryId = crypto.randomUUID()
  const startedAt = performance.now()
  // A superseded run (re-run or cancel) must never overwrite the state of the run that replaced it.
  const update = (v: QueryResult) => {
    const current = results.get(key)
    if (!current || current.queryId === queryId) set(key, v)
  }
  let state: QueryResult = { ...EMPTY, status: 'running', startedAt, queryId, sql }
  // A lookup of a kept result shows no spinner: what's shown stays until the result (or the miss) arrives.
  set(key, opts.cachedOnly ? { ...getResult(key), queryId } : state)

  // Rows arrive faster than React should re-render; publish at most every 80ms.
  let rows: unknown[][] = []
  let lastPublish = 0
  const publish = (force = false) => {
    const now = performance.now()
    if (!force && now - lastPublish < 80) return
    lastPublish = now
    state = { ...state, rows: rows.slice(), elapsedMs: now - startedAt }
    update(state)
  }

  try {
    const events = queryEvents(
      wsId,
      { sql, limit: opts.limit ?? 10_000, queryId, cellId: opts.cellId, params: opts.params, cachedOnly: opts.cachedOnly },
      controller.signal,
    )
    for await (const e of events) {
      switch (e.type) {
        case 'header': state = { ...state, columns: e.columns, types: e.types }; break
        case 'rows': for (const r of e.rows) rows.push(r); break
        case 'done': state = { ...state, truncated: e.truncated, cachedAt: e.cachedAt }; break
        case 'error': throw new Error(e.message)
      }
      publish()
    }
    publish(true)
    update({ ...state, status: 'done', elapsedMs: performance.now() - startedAt })
  } catch (e) {
    if (controller.signal.aborted) {
      update({ ...getResult(key), rows, status: 'cancelled', elapsedMs: performance.now() - startedAt })
    } else if (opts.cachedOnly) {
      // Nothing kept (or no longer valid): the cell just hasn't run, or (keepOnMiss) shows what it showed.
      if (!opts.keepOnMiss) update({ ...EMPTY, queryId })
    } else {
      update({ ...state, rows, status: 'error', error: (e as Error).message, elapsedMs: performance.now() - startedAt })
    }
  } finally {
    if (controllers.get(key) === controller) controllers.delete(key)
  }
}

/**
 * Records a failure that happened before any SQL ran (a cube query that doesn't compile), so whatever
 * shows the result under `key` shows the error. Cancels a run still going under it.
 */
export async function failQuery(wsId: number, key: string, message: string) {
  await cancelQuery(wsId, key)
  set(key, { ...EMPTY, status: 'error', error: message, queryId: crypto.randomUUID() })
}

export async function cancelQuery(wsId: number, key: string, notifyServer = true) {
  const controller = controllers.get(key)
  if (!controller) return
  const queryId = getResult(key).queryId
  controller.abort()
  controllers.delete(key)
  if (notifyServer && queryId) await api.cancelQuery(wsId, queryId).catch(() => {})
}

// ---- value helpers -------------------------------------------------------

/** A DuckDB type name as shown in headers: trimmed, single-spaced, upper case ("DECIMAL(18,3)", "INTEGER[]"). */
export function baseType(t: string): string {
  return t.trim().replace(/\s+/g, ' ').toUpperCase()
}

const NUMERIC = /^(TINYINT|SMALLINT|INTEGER|BIGINT|HUGEINT|UTINYINT|USMALLINT|UINTEGER|UBIGINT|UHUGEINT|FLOAT|DOUBLE|DECIMAL|NUMERIC|REAL|INT[1248]?|FLOAT[48])(\(\s*\d+\s*(,\s*\d+\s*)?\))?$/

/** Scalar numbers (not lists or structs of them). */
export function isNumericType(t: string) {
  return NUMERIC.test(baseType(t))
}

/** Dates and timestamps (any precision, with or without time zone); not TIME or INTERVAL. */
export function isTemporalType(t: string) {
  return /^(DATE|TIMESTAMP(_S|_MS|_NS)?|TIMESTAMPTZ|TIMESTAMP WITH TIME ZONE|DATETIME)$/.test(baseType(t))
}

// The DuckDB type names (and aliases) a placeholder may have; mirrors the server (internal/query/params.go).
const TYPE_NAMES = new Set([
  'VARCHAR', 'TEXT', 'STRING', 'CHAR', 'BPCHAR', 'BOOLEAN', 'BOOL', 'LOGICAL',
  'TINYINT', 'INT1', 'SMALLINT', 'INT2', 'SHORT', 'INTEGER', 'INT', 'INT4', 'SIGNED', 'BIGINT', 'INT8', 'LONG',
  'HUGEINT', 'INT128', 'UTINYINT', 'USMALLINT', 'UINTEGER', 'UBIGINT', 'UHUGEINT',
  'FLOAT', 'FLOAT4', 'REAL', 'DOUBLE', 'FLOAT8', 'DECIMAL', 'NUMERIC',
  'DATE', 'TIME', 'TIMESTAMP', 'DATETIME', 'TIMESTAMPTZ', 'TIMESTAMP WITH TIME ZONE', 'INTERVAL', 'UUID', 'BLOB', 'JSON',
])

/** Whether a {name:Type} type is a DuckDB type; braces with anything else ({k: 1}) are struct literals. */
function isParamType(t: string) {
  const m = /^([A-Za-z][A-Za-z0-9_ ]*?)\s*(\(\s*\d+(\s*,\s*\d+)?\s*\))?(\[\])*$/.exec(t.trim())
  return !!m && TYPE_NAMES.has(m[1].split(/\s+/).join(' ').toUpperCase())
}

/** Names of query parameters ({name:Type}, Type a DuckDB type) in SQL, in order of first use. */
export function paramNames(sql: string): string[] {
  const names: string[] = []
  for (const m of sql.matchAll(/\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*:\s*([^{}]+?)\s*\}/g)) {
    if (isParamType(m[2]) && !names.includes(m[1])) names.push(m[1])
  }
  return names
}
