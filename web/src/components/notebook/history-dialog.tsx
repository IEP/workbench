import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { RotateCcwIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type ChartConfig, type Revision } from '@/lib/api'
import { ago } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Spinner } from '@/components/ui/spinner'

const BEFORE: Record<Revision['action'], string> = { edit: 'before an edit', delete: 'before it was deleted', restore: 'before a restore' }

/** Each cell's earlier states (from the UI, the CLI, API clients or the assistant), with Restore. */
export function HistoryDialog({ wsId, notebookId, open, onOpenChange, canEdit, onRestored }: {
  wsId: number
  notebookId: number
  open: boolean
  onOpenChange: (open: boolean) => void
  canEdit: boolean
  /** Cells hold their text in local state; the page remounts them to show restored content. */
  onRestored: () => void
}) {
  const qc = useQueryClient()
  const { data = [], isLoading } = useQuery({
    queryKey: ['notebook-history', wsId, notebookId],
    queryFn: () => api.notebookHistory(wsId, notebookId),
    enabled: open,
  })
  const restore = useMutation({
    mutationFn: (r: Revision) => api.restoreRevision(wsId, notebookId, r.id),
    onSuccess: async (_, r) => {
      toast.success(r.cellExists ? 'Restored the earlier version' : 'Brought the deleted cell back')
      await qc.invalidateQueries({ queryKey: ['notebook', wsId, notebookId] })
      onRestored()
      void qc.invalidateQueries({ queryKey: ['notebook-history', wsId, notebookId] })
    },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>History</DialogTitle>
          <DialogDescription>Earlier versions of cells, saved before each change or delete, by people and agents.</DialogDescription>
        </DialogHeader>
        <div className="max-h-[60vh] space-y-2 overflow-auto">
          {isLoading && <p className="flex items-center gap-2 text-sm text-muted-foreground"><Spinner /> Loading…</p>}
          {!isLoading && data.length === 0 && <p className="text-sm text-muted-foreground">No earlier versions yet.</p>}
          {data.map((r) => (
            <div key={r.id} className="rounded-md border">
              <div className="flex items-center gap-2 border-b px-2 py-1.5 text-xs">
                <Badge variant="outline">{r.kind}</Badge>
                <span className="text-muted-foreground">
                  {r.name ?? `cell ${r.cellId}`} {BEFORE[r.action]} · {ago(r.createdAt)}{r.author && ` · ${r.author}`}
                </span>
                {!r.cellExists && <Badge variant="destructive">deleted</Badge>}
                {canEdit && (
                  <Button size="xs" variant="outline" className="ml-auto" onClick={() => restore.mutate(r)} disabled={restore.isPending}>
                    <RotateCcwIcon className="size-3" /> {r.cellExists ? 'Restore' : 'Bring back'}
                  </Button>
                )}
              </div>
              <pre className="max-h-32 overflow-auto px-2 py-1.5 font-mono text-[11px] whitespace-pre-wrap">
                {r.kind === 'chart' ? describe(r.config as ChartConfig) : r.content || '(empty)'}
              </pre>
            </div>
          ))}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function describe(c: ChartConfig) {
  return `${c.type ?? 'bar'} chart · x ${c.x ?? '(default)'} · y ${(c.y ?? []).join(', ') || '(default)'}`
}
