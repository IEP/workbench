import { toast } from 'sonner'
import { api } from '@/lib/api'
import { cancelQuery, getResult } from '@/lib/query-runner'

/**
 * Asks the server how many rows the query will read (DuckDB's EXPLAIN estimate, alongside the run) and, if
 * that's past the server's warn-rows while the query still runs, offers to stop it. A warning,
 * never a refusal; failures to estimate are ignored.
 */
export async function warnIfLarge(wsId: number, key: string, sql: string, params?: Record<string, string>, cellId?: number) {
  try {
    const e = await api.estimateQuery(wsId, sql, params, cellId)
    if (!e.large || getResult(key).status !== 'running') return
    const where = e.tables.map((t) => t.table).join(', ')
    toast.warning(`This query reads about ${e.rows.toLocaleString()} rows`, {
      description: where ? `From ${where}. Filter or add a LIMIT if that isn't intended.` : undefined,
      duration: 15_000,
      action: { label: 'Stop', onClick: () => void cancelQuery(wsId, key) },
    })
  } catch {
    /* no estimate: nothing to warn about */
  }
}
