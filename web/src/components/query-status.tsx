import { Badge } from '@/components/ui/badge'
import { Spinner } from '@/components/ui/spinner'
import type { QueryResult } from '@/lib/query-runner'
import { ago, formatCount, formatDuration } from '@/lib/utils'

export function QueryStatus({ result }: { result: QueryResult }) {
  switch (result.status) {
    case 'running':
      return (
        <span className="flex items-center gap-1 tabular">
          <Spinner className="size-3" />
          {formatCount(result.rows.length)} rows · {formatDuration(result.elapsedMs ?? 0)}
        </span>
      )
    case 'done':
      if (result.cachedAt) {
        const at = new Date(result.cachedAt)
        return (
          <span className="flex items-center gap-1.5 tabular" title={`Kept from the run of ${at.toLocaleString()}; the data hasn't changed since. Run to refresh.`}>
            {formatCount(result.rows.length)} rows
            <Badge variant="outline">cached · {ago(at.toISOString())}</Badge>
            {result.truncated && <Badge variant="outline">truncated</Badge>}
          </span>
        )
      }
      return (
        <span className="flex items-center gap-1.5 tabular">
          {formatCount(result.rows.length)} rows · {formatDuration(result.elapsedMs ?? 0)}
          {result.truncated && <Badge variant="outline">truncated</Badge>}
        </span>
      )
    case 'cancelled':
      return <Badge variant="outline">cancelled</Badge>
    case 'error':
      return <Badge variant="destructive">error</Badge>
    default:
      return null
  }
}
