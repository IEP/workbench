import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ArchiveIcon, BadgeCheckIcon, ShieldIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type AnalysisStatus } from '@/lib/api'
import { invalidateCatalog } from '@/lib/queries'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

const MAX_NOTE = 500

/** Certified or deprecated, with the note as its tooltip; nothing for neither. */
export function AnalysisStatusBadge({ status, note, className }: { status: AnalysisStatus; note?: string | null; className?: string }) {
  if (!status) return null
  const title = status === 'certified'
    ? `Certified by a workspace owner${note ? `: ${note}` : ''}`
    : `Deprecated${note ? `: ${note}` : ': don’t build new work on it'}`
  return status === 'certified' ? (
    <Badge variant="run" title={title} className={className}><BadgeCheckIcon /> certified</Badge>
  ) : (
    <Badge variant="outline" title={title} className={cn('border-destructive/50 text-destructive', className)}><ArchiveIcon /> deprecated</Badge>
  )
}

/** Owners certify or deprecate an analysis, or clear its status. Deprecating asks what to use instead. */
export function AnalysisStatusMenu({ wsId, id, name, status, note }: {
  wsId: number
  id: number
  name: string
  status: AnalysisStatus
  note: string | null
}) {
  const qc = useQueryClient()
  const [editing, setEditing] = useState<Exclude<AnalysisStatus, null> | null>(null)
  const [text, setText] = useState('')
  const set = useMutation({
    mutationFn: (v: { status: AnalysisStatus; note?: string }) => api.setAnalysisStatus(wsId, id, v.status, v.note?.trim() ?? ''),
    onSuccess: (a) => {
      invalidateCatalog(qc, wsId)
      toast.success(a.status ? `${a.name} is ${a.status}` : `Cleared the status of ${a.name}`)
      setEditing(null)
    },
    onError: (e) => toast.error((e as Error).message),
  })
  const open = (s: Exclude<AnalysisStatus, null>) => {
    setText(s === status ? note ?? '' : '')
    setEditing(s)
  }
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button size="sm" variant="outline" disabled={set.isPending}>{set.isPending ? <Spinner /> : <ShieldIcon />} Status</Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuItem onSelect={() => open('certified')}><BadgeCheckIcon /> Certify…</DropdownMenuItem>
          <DropdownMenuItem onSelect={() => open('deprecated')}><ArchiveIcon /> Deprecate…</DropdownMenuItem>
          {status && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={() => set.mutate({ status: null })}>Clear status</DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <Dialog open={editing !== null} onOpenChange={(o) => !o && setEditing(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{editing === 'certified' ? 'Certify' : 'Deprecate'} <span className="font-mono">{name}</span></DialogTitle>
            <DialogDescription>
              {editing === 'certified'
                ? 'Marks it as reviewed and safe to build on. Changing its SQL clears the certification.'
                : 'It keeps working for what reads it, but saving an analysis that reads it shows a warning with this note.'}
            </DialogDescription>
          </DialogHeader>
          <Field>
            <FieldLabel htmlFor="status-note">{editing === 'certified' ? 'Note (optional)' : 'What to use instead (optional)'}</FieldLabel>
            <Textarea
              id="status-note"
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder={editing === 'certified' ? 'Reviewed against the finance ledger' : 'Use monthly_revenue'}
              rows={3}
            />
            {text.trim().length > MAX_NOTE && <FieldDescription className="text-destructive">At most {MAX_NOTE} characters.</FieldDescription>}
          </Field>
          <DialogFooter>
            <Button variant="outline" onClick={() => setEditing(null)}>Cancel</Button>
            <Button
              onClick={() => editing && set.mutate({ status: editing, note: text })}
              disabled={set.isPending || text.trim().length > MAX_NOTE}
            >
              {set.isPending && <Spinner />} {editing === 'certified' ? 'Certify' : 'Deprecate'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
