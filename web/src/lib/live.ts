// Keeps a workspace's pages current with changes made elsewhere (the CLI, another tab, a scheduled
// refresh): the server streams what kind of thing changed, and the matching queries are refetched.

import { useEffect } from 'react'
import { type QueryClient, useQueryClient } from '@tanstack/react-query'
import { ApiError, api, clientId, watchWorkspace, type Notebook, type WorkspaceTopic } from './api'
import { invalidateCatalog, invalidateChecks, invalidateCubes } from './queries'
import { cellKey, getResult, runQuery } from './query-runner'

/** Changes arriving this close together are applied once. */
const SETTLE_MS = 150
const MIN_RETRY_MS = 1_000
const MAX_RETRY_MS = 30_000
/** Without a message for this long (heartbeats come every 25s), the stream is presumed dead. */
const SILENCE_MS = 60_000

type Pending = { topics: Set<WorkspaceTopic>; notebooks: Set<number>; allNotebooks: boolean; results: Set<number> }

/**
 * Watches workspace `wsId` while the page is visible. A hidden tab lets go of its stream (browsers allow
 * only a few connections per server over HTTP/1.1) and, when shown again, refetches everything once,
 * as it does after any reconnect: what changed in between isn't replayed.
 */
export function useWorkspaceLive(wsId: number) {
  const qc = useQueryClient()
  useEffect(() => {
    const empty = (): Pending => ({ topics: new Set(), notebooks: new Set(), allNotebooks: false, results: new Set() })
    let pending = empty()
    let settle: ReturnType<typeof setTimeout> | undefined
    const queue = (topics: WorkspaceTopic[], notebookId: number | null, cellId: number | null = null) => {
      for (const t of topics) pending.topics.add(t)
      if (cellId != null && topics.includes('results')) pending.results.add(cellId)
      if (topics.includes('notebooks') || topics.includes('all')) {
        if (notebookId == null) pending.allNotebooks = true
        else pending.notebooks.add(notebookId)
      }
      clearTimeout(settle)
      settle = setTimeout(() => {
        const p = pending
        pending = empty()
        apply(qc, wsId, p)
      }, SETTLE_MS)
    }

    let run: AbortController | null = null
    // Whether what the page shows is as current as the stream: only for a first connection made as the
    // page loads. One made later (the page loaded hidden) or any reconnect may have missed changes.
    let current = document.visibilityState === 'visible'
    let stopped = false

    const connect = async () => {
      const ctrl = new AbortController()
      run = ctrl
      let retry = MIN_RETRY_MS
      while (!ctrl.signal.aborted) {
        // The server ends a stream it can't keep (lost access, shutting down); a silent one is cut here.
        const conn = new AbortController()
        const onAbort = () => conn.abort()
        ctrl.signal.addEventListener('abort', onAbort)
        let silence = setTimeout(() => conn.abort(), SILENCE_MS)
        try {
          let first = true
          for await (const e of watchWorkspace(wsId, conn.signal)) {
            clearTimeout(silence)
            silence = setTimeout(() => conn.abort(), SILENCE_MS)
            retry = MIN_RETRY_MS
            if (first) {
              first = false
              // Anything may have changed while we weren't listening.
              if (!current) queue(['all'], null)
              current = false
            }
            if (e.kind === 'change' && e.origin !== clientId) queue(e.topics, e.notebookId, e.cellId)
          }
        } catch (err) {
          // Lost access to the workspace (removed, deleted): the next navigation shows it; stop asking.
          if (err instanceof ApiError && [401, 403, 404].includes(err.status)) {
            stopped = true
            return
          }
        } finally {
          clearTimeout(silence)
          ctrl.signal.removeEventListener('abort', onAbort)
        }
        if (ctrl.signal.aborted) return
        await sleep(retry + Math.random() * retry * 0.3, ctrl.signal)
        retry = Math.min(retry * 2, MAX_RETRY_MS)
      }
    }

    const onVisibility = () => {
      if (document.visibilityState === 'visible') {
        if (!run && !stopped) void connect()
      } else {
        run?.abort()
        run = null
      }
    }
    document.addEventListener('visibilitychange', onVisibility)
    onVisibility()
    return () => {
      document.removeEventListener('visibilitychange', onVisibility)
      run?.abort()
      clearTimeout(settle)
    }
    // oxlint-disable-next-line react/exhaustive-effect-dependencies -- qc is stable; react-hooks wants it listed
  }, [qc, wsId])
}

function sleep(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    const t = setTimeout(resolve, ms)
    signal.addEventListener('abort', () => { clearTimeout(t); resolve() }, { once: true })
  })
}

function apply(qc: QueryClient, ws: number, p: Pending) {
  const has = (t: WorkspaceTopic) => p.topics.has('all') || p.topics.has(t)
  if (p.topics.has('all')) {
    // Every query of this workspace but the notebooks themselves, which are merged below.
    void qc.invalidateQueries({ predicate: (q) => q.queryKey[1] === ws && q.queryKey[0] !== 'notebook' })
    void qc.invalidateQueries({ queryKey: ['session'] })
  }
  if (has('data') || has('catalog')) invalidateCatalog(qc, ws)
  if (has('cubes')) invalidateCubes(qc, ws)
  if (has('connections')) {
    void qc.invalidateQueries({ queryKey: ['connections', ws] })
    void qc.invalidateQueries({ queryKey: ['connection-tables', ws] })
  }
  if (has('workspace')) {
    void qc.invalidateQueries({ queryKey: ['session'] })
    void qc.invalidateQueries({ queryKey: ['members', ws] })
  }
  // Checks' results and check alerts' delivery come on either.
  if (has('catalog') || has('workspace')) invalidateChecks(qc, ws)
  if (has('assistant')) void qc.invalidateQueries({ queryKey: ['assistant', ws] })
  if (p.topics.has('all')) showResults(qc, ws, null)
  else if (p.results.size) showResults(qc, ws, p.results)
  if (has('notebooks')) {
    void qc.invalidateQueries({ queryKey: ['notebooks', ws] })
    const ids = p.allNotebooks
      ? qc.getQueriesData<Notebook>({ queryKey: ['notebook', ws] }).map(([key]) => Number(key[2]))
      : [...p.notebooks]
    for (const id of ids) {
      void qc.invalidateQueries({ queryKey: ['notebook-history', ws, id] })
      void syncNotebook(qc, ws, id)
    }
  }
}

/**
 * Shows the kept results of SQL cells run elsewhere (another tab, `workbench cells run`) in open
 * notebooks (`cellIds` null: of every cell, after missing changes): the server replays what it kept for
 * the cell's saved SQL and the notebook's saved values. A cell with nothing kept for those keeps showing
 * what it showed. Cube cells are left alone.
 */
function showResults(qc: QueryClient, ws: number, cellIds: Set<number> | null) {
  for (const q of qc.getQueryCache().findAll({ queryKey: ['notebook', ws] })) {
    const nb = q.state.data as Notebook | undefined
    if (!nb || q.getObserversCount() === 0) continue
    for (const cell of nb.cells) {
      if (cell.kind !== 'sql' || !cell.content.trim() || (cellIds && !cellIds.has(cell.id))) continue
      if (getResult(cellKey(cell.id)).status === 'running') continue
      void runQuery(ws, cellKey(cell.id), cell.content, { cellId: cell.id, params: nb.params, cachedOnly: true, keepOnMiss: true })
    }
  }
}

/**
 * Brings a cached notebook up to date without losing this page's own saves: refetching it outright
 * could land a copy older than a cell save that finished meanwhile. Each cell keeps whichever copy is
 * newer; the cell list, its order and the notebook's own fields come from the server.
 */
async function syncNotebook(qc: QueryClient, ws: number, id: number) {
  const key = ['notebook', ws, id]
  const state = qc.getQueryState(key)
  if (!state?.data) return
  if (!qc.isFetching({ queryKey: key }) && qc.getQueryCache().find({ queryKey: key })?.getObserversCount() === 0) {
    // Not on screen: fetch again the next time it's opened.
    void qc.invalidateQueries({ queryKey: key, refetchType: 'none' })
    return
  }
  let fresh: Notebook
  try {
    fresh = await api.notebook(ws, id)
  } catch {
    return // deleted meanwhile, or offline: the notebook list shows what happened
  }
  qc.setQueryData<Notebook>(key, (old) => {
    if (!old) return fresh
    const mine = new Map(old.cells.map((c) => [c.id, c]))
    return {
      ...fresh,
      cells: fresh.cells.map((c) => {
        const m = mine.get(c.id)
        return m && Date.parse(m.updatedAt) > Date.parse(c.updatedAt) ? m : c
      }),
    }
  })
}
