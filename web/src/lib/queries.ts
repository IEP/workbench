import { type QueryClient, keepPreviousData, queryOptions } from '@tanstack/react-query'
import { redirect } from '@tanstack/react-router'
import { ApiError, api, type AssistantMode, type Cell } from './api'

export const sessionQuery = queryOptions({ queryKey: ['session'], queryFn: api.session, staleTime: 60_000 })
export const tablesQuery = (ws: number) => queryOptions({ queryKey: ['tables', ws], queryFn: () => api.tables(ws) })
export const sourcesQuery = (ws: number) => queryOptions({ queryKey: ['sources', ws], queryFn: () => api.sources(ws) })
export const notebooksQuery = (ws: number) => queryOptions({ queryKey: ['notebooks', ws], queryFn: () => api.notebooks(ws) })
export const notebookQuery = (ws: number, id: number) =>
  queryOptions({ queryKey: ['notebook', ws, id], queryFn: () => api.notebook(ws, id), staleTime: Infinity })
export const connectionsQuery = (ws: number) => queryOptions({ queryKey: ['connections', ws], queryFn: () => api.connections(ws) })
export const connectionTablesQuery = (ws: number, id: number) =>
  queryOptions({ queryKey: ['connection-tables', ws, id], queryFn: () => api.connectionTables(ws, id), staleTime: 60_000 })
export const analysesQuery = (ws: number) => queryOptions({ queryKey: ['analyses', ws], queryFn: () => api.analyses(ws) })
export const tableQuery = (ws: number, name: string) =>
  queryOptions({ queryKey: ['table', ws, name], queryFn: () => api.table(ws, name) })
export const referenceRowsQuery = (ws: number, name: string) =>
  queryOptions({ queryKey: ['reference', ws, name, 'rows'], queryFn: () => api.referenceRows(ws, name) })
export const referenceEditsQuery = (ws: number, name: string) =>
  queryOptions({ queryKey: ['reference', ws, name, 'edits'], queryFn: () => api.referenceEdits(ws, name) })
export const lineageQuery = (ws: number) => queryOptions({ queryKey: ['lineage', ws], queryFn: () => api.lineage(ws) })

/** A table's checks with their latest results; table '' is every table's. */
export const checksQuery = (ws: number, table = '') =>
  queryOptions({ queryKey: ['checks', ws, table], queryFn: () => api.checks(ws, table) })
export const checkRunsQuery = (ws: number, id: number) =>
  queryOptions({ queryKey: ['check-runs', ws, id], queryFn: () => api.checkRuns(ws, id, 20) })
/** Owners only: others get permission denied. */
export const checkWebhookQuery = (ws: number) =>
  queryOptions({ queryKey: ['check-webhook', ws], queryFn: () => api.checkWebhook(ws) })

/** After anything that creates, changes or drops tables: every view of the catalog is stale. Checks run on refresh. */
export function invalidateCatalog(qc: QueryClient, ws: number) {
  // Cell dependencies too: a table created or dropped changes which names read a cell.
  for (const key of ['tables', 'sources', 'analyses', 'lineage', 'table', 'usage', 'macros', 'reference', 'checks', 'check-runs', 'cell-dependencies']) {
    void qc.invalidateQueries({ queryKey: [key, ws] })
  }
}

/** After a check is added, changed, removed or run: its results, and the webhook's delivery status. */
export function invalidateChecks(qc: QueryClient, ws: number) {
  for (const key of ['checks', 'check-runs', 'check-webhook']) void qc.invalidateQueries({ queryKey: [key, ws] })
}
export const authStatusQuery = queryOptions({ queryKey: ['auth-status'], queryFn: api.authStatus, staleTime: 60_000 })
export const macrosQuery = (ws: number) => queryOptions({ queryKey: ['macros', ws], queryFn: () => api.macros(ws) })
export const entityRegistryQuery = (ws: number) => queryOptions({ queryKey: ['entities', ws], queryFn: () => api.entityRegistry(ws) })
export const workspaceUsageQuery = (ws: number) => queryOptions({ queryKey: ['usage', ws], queryFn: () => api.workspaceUsage(ws) })
export const membersQuery = (ws: number) => queryOptions({ queryKey: ['members', ws], queryFn: () => api.members(ws) })
export const adminUsersQuery = queryOptions({ queryKey: ['admin-users'], queryFn: api.adminUsers })

/** For beforeLoad: the session, or a redirect to sign in when there is none (multi-user mode). */
export async function requireSession(qc: QueryClient, next?: string) {
  try {
    return await qc.ensureQueryData(sessionQuery)
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) {
      throw redirect({ to: '/login', search: next ? { next } : {} })
    }
    throw e
  }
}
export const tokensQuery = queryOptions({ queryKey: ['tokens'], queryFn: api.tokens })
export const llmKeysQuery = queryOptions({ queryKey: ['llm-keys'], queryFn: api.llmKeys })
export const assistantThreadQuery = (wsId: number, notebookId?: number, mode?: AssistantMode) =>
  queryOptions({ queryKey: ['assistant', wsId, notebookId ?? null, mode ?? null], queryFn: () => api.assistantThread(wsId, notebookId, mode) })
export const cubesQuery = (ws: number) =>
  queryOptions({
    queryKey: ['cubes', ws],
    queryFn: () => api.cubes(ws),
    refetchInterval: (q) => (q.state.data?.some((c) => c.building) ? 3000 : false),
  })
/** Polls while the cube's pre-aggregations build in the background. */
export const cubeQuery = (ws: number, name: string) =>
  queryOptions({
    queryKey: ['cube', ws, name],
    queryFn: () => api.cube(ws, name),
    refetchInterval: (q) => (q.state.data?.building ? 2000 : false),
  })

/** After a cube changes: its pre-aggregation tables may have appeared, changed or gone too. */
export function invalidateCubes(qc: QueryClient, ws: number) {
  for (const key of ['cubes', 'cube', 'cube-compile']) void qc.invalidateQueries({ queryKey: [key, ws] })
  invalidateCatalog(qc, ws)
}

/**
 * Which SQL cells each SQL cell reads by name. Keyed by the cells' names and SQL, so an edit that could
 * change what reads what fetches it again; the previous answer shows meanwhile.
 */
export const cellDependenciesQuery = (ws: number, nb: number, cells: Cell[]) =>
  queryOptions({
    queryKey: ['cell-dependencies', ws, nb, cellsSignature(cells)],
    queryFn: () => api.cellDependencies(ws, nb),
    staleTime: Infinity,
    placeholderData: keepPreviousData,
  })

/** A short hash of the SQL cells' ids, names, keys and SQL. */
function cellsSignature(cells: Cell[]) {
  let h = 0x811c9dc5
  for (const c of cells) {
    if (c.kind !== 'sql') continue
    for (const ch of `${c.id}\u0000${c.name ?? ''}\u0000${c.key ?? ''}\u0000${c.content}\u0001`) {
      h = Math.imul(h ^ ch.charCodeAt(0), 0x01000193)
    }
  }
  return (h >>> 0).toString(36)
}
