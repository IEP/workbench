import { useSyncExternalStore } from 'react'

/**
 * SQL console tabs and history, per workspace, kept in this browser (localStorage). Nothing reaches the server
 * until the user saves a query to a notebook or as an analysis.
 */
export type ConsoleTab = {
  id: string
  title: string
  sql: string
  view: 'table' | 'chart'
  chart: Record<string, unknown>
  /** Values for the SQL's {name:Type} placeholders, by name (sent with the query, never written into it). */
  params?: Record<string, string>
}
export type HistoryEntry = { id?: string; sql: string; at: number; ok: boolean; rows?: number; ms?: number }
type State = { tabs: ConsoleTab[]; active: string; history: HistoryEntry[] }

const MAX_HISTORY = 100
const key = (ws: number) => `workbench.console.${ws}`
const states = new Map<number, State>()
const listeners = new Set<() => void>()

function newTab(sql = '', n = 1, params: Record<string, string> = {}): ConsoleTab {
  return { id: crypto.randomUUID(), title: `Query ${n}`, sql, view: 'table', chart: {}, params }
}

function load(ws: number): State {
  const cached = states.get(ws)
  if (cached) return cached
  let s: State | null = null
  try {
    s = JSON.parse(localStorage.getItem(key(ws)) ?? 'null')
  } catch {
    s = null
  }
  if (!s || !Array.isArray(s.tabs) || !s.tabs.length) {
    const t = newTab()
    s = { tabs: [t], active: t.id, history: [] }
  }
  states.set(ws, s)
  return s
}

function save(ws: number, s: State) {
  states.set(ws, s)
  try {
    localStorage.setItem(key(ws), JSON.stringify(s))
  } catch {
    // storage full or disabled: keep the in-memory copy
  }
  listeners.forEach((l) => l())
}

export function useConsole(ws: number) {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
    () => load(ws),
  )
}

export const consoleActions = (ws: number) => ({
  select: (id: string) => save(ws, { ...load(ws), active: id }),
  add: (sql = '', params: Record<string, string> = {}) => {
    const s = load(ws)
    const n = Math.max(0, ...s.tabs.map((t) => Number(/^Query (\d+)$/.exec(t.title)?.[1] ?? 0))) + 1
    const t = newTab(sql, n, params)
    save(ws, { ...s, tabs: [...s.tabs, t], active: t.id })
    return t
  },
  close: (id: string) => {
    const s = load(ws)
    const tabs = s.tabs.filter((t) => t.id !== id)
    if (!tabs.length) tabs.push(newTab())
    const active = s.active === id ? tabs[Math.max(0, s.tabs.findIndex((t) => t.id === id) - 1)]?.id ?? tabs[0].id : s.active
    save(ws, { ...s, tabs, active })
  },
  update: (id: string, patch: Partial<ConsoleTab>) => {
    const s = load(ws)
    save(ws, { ...s, tabs: s.tabs.map((t) => (t.id === id ? { ...t, ...patch } : t)) })
  },
  record: (e: HistoryEntry) => {
    const s = load(ws)
    // A tab remounting shows its last result again; that's not a new run.
    if (e.id && s.history.some((h) => h.id === e.id)) return
    const history = [e, ...s.history.filter((h) => h.sql !== e.sql)].slice(0, MAX_HISTORY)
    save(ws, { ...s, history })
  },
  clearHistory: () => save(ws, { ...load(ws), history: [] }),
})

/** Opens SQL in a new console tab (or the current one if it's empty). */
/** Opens SQL in the console: in the current tab when it's empty, else in a new one. params fill its placeholders. */
export function openInConsole(ws: number, sql: string, params: Record<string, string> = {}) {
  const s = load(ws)
  const current = s.tabs.find((t) => t.id === s.active)
  if (current && !current.sql.trim()) consoleActions(ws).update(current.id, { sql, params })
  else consoleActions(ws).add(sql, params)
}
