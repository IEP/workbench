import { useState } from 'react'
import { DownloadIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { downloadExport, type ExportFormat } from '@/lib/api'

const FORMATS: { format: ExportFormat; label: string }[] = [
  { format: 'csv', label: 'CSV' },
  { format: 'tsv', label: 'TSV' },
  { format: 'jsonl', label: 'JSON lines' },
  { format: 'parquet', label: 'Parquet' },
]

/** Downloads the query's whole result (not just the rows shown), written by DuckDB. */
export function ExportMenu({ wsId, sql, filename, params, cellId, size = 'xs' }: {
  wsId: number
  sql: string
  filename: string
  params?: Record<string, string>
  /** The notebook SQL cell the SQL is: the cells it reads by name are compiled in. */
  cellId?: number
  size?: 'xs' | 'sm'
}) {
  const [busy, setBusy] = useState(false)
  const run = async (format: ExportFormat) => {
    setBusy(true)
    try {
      await downloadExport(wsId, sql, format, filename, params, cellId)
    } catch (e) {
      toast.error((e as Error).message, { duration: 10_000 })
    } finally {
      setBusy(false)
    }
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size={size} variant="ghost" disabled={!sql.trim() || busy} title="Download the whole result">
          {busy ? <Spinner className="size-3" /> : <DownloadIcon className="size-3" />} Export
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {FORMATS.map((f) => (
          <DropdownMenuItem key={f.format} onSelect={() => void run(f.format)}>{f.label}</DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
