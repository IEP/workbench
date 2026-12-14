import { useQuery } from '@tanstack/react-query'
import { AlertCircleIcon } from 'lucide-react'
import { api } from '@/lib/api'
import { formatCount } from '@/lib/utils'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

const num = (v: number | null) => (v === null ? '—' : Math.abs(v) >= 1000 || Number.isInteger(v) ? Math.round(v).toLocaleString() : v.toPrecision(4))

/** Per-column statistics, loaded on request. */
export function ProfilePanel({ wsId, table }: { wsId: number; table: string }) {
  const { data, error, isLoading } = useQuery({
    queryKey: ['profile', wsId, table],
    queryFn: () => api.profileTable(wsId, table),
    staleTime: 60_000,
  })
  if (isLoading)
    return (
      <div className="flex items-center gap-1.5 px-6 py-3 text-xs text-muted-foreground">
        <Spinner className="size-3" /> Profiling…
      </div>
    )
  if (error)
    return (
      <div className="px-6 py-3">
        <Alert variant="destructive" className="py-2">
          <AlertCircleIcon />
          <AlertDescription className="text-xs">{(error as Error).message}</AlertDescription>
        </Alert>
      </div>
    )
  if (!data) return null
  return (
    <div className="max-h-[45vh] overflow-auto border-b px-6 py-3">
      <div className="mb-2 text-xs text-muted-foreground">
        {formatCount(data.rows)} rows{data.sampled && ' (the first rows only: the table has more)'}
      </div>
      <Table className="text-xs [&_td]:py-1.5 [&_td]:pr-3 [&_td]:pl-0 [&_td]:align-top [&_td:last-child]:pr-0 [&_th]:h-auto [&_th]:py-1 [&_th]:pr-3 [&_th]:pl-0 [&_th]:text-muted-foreground">
        <TableHeader>
          <TableRow className="hover:bg-transparent">
            <TableHead>Column</TableHead>
            <TableHead>Nulls</TableHead>
            <TableHead>Distinct</TableHead>
            <TableHead>Min … max</TableHead>
            <TableHead>Quartiles</TableHead>
            <TableHead>Most common</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {data.columns.map((c) => (
            <TableRow key={c.name}>
              <TableCell>
                <div className="font-mono">{c.name}</div>
                <div className="font-mono text-[10px] text-muted-foreground">{c.type}</div>
              </TableCell>
              <TableCell className="tabular-nums">
                {c.nulls ? `${formatCount(c.nulls)} (${((c.nulls / Math.max(1, data.rows)) * 100).toFixed(1)}%)` : '—'}
              </TableCell>
              <TableCell className="tabular-nums">≈ {formatCount(c.distinct)}</TableCell>
              <TableCell className="max-w-56 font-mono whitespace-normal break-words">{c.min === null ? '—' : `${c.min} … ${c.max}`}</TableCell>
              <TableCell className="font-mono tabular-nums">{c.quartiles ? c.quartiles.map(num).join(' · ') : '—'}</TableCell>
              <TableCell>
                {c.top?.length ? (
                  <div className="space-y-0.5">
                    {c.top.map((t) => (
                      <div key={t.value} className="flex items-center gap-2">
                        <div className="h-1.5 rounded-full bg-run/60" style={{ width: `${Math.max(4, (t.count / Math.max(1, data.rows)) * 120)}px` }} />
                        <span className="max-w-48 truncate font-mono" title={t.value}>{t.value === '' ? '(empty)' : t.value}</span>
                        <span className="text-muted-foreground tabular-nums">{formatCount(t.count)}</span>
                      </div>
                    ))}
                  </div>
                ) : '—'}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}
