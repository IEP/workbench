import { useQuery } from '@tanstack/react-query'
import { sourcesQuery } from '@/lib/queries'

/**
 * The existing import a new one would replace: the one whose table is `table`, compared without case as
 * DuckDB resolves names. Null when the name is free (or names a table that isn't an import: the server says so).
 */
export function useReplaceTarget(wsId: number, table: string) {
  const { data: sources = [] } = useQuery(sourcesQuery(wsId))
  const name = table.trim().toLowerCase()
  return (name && sources.find((s) => s.table.toLowerCase() === name)?.table) || null
}
