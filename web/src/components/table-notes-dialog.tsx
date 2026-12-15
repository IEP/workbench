import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, type TableDetail } from '@/lib/api'
import { invalidateCatalog } from '@/lib/queries'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'

const MAX_NOTE = 2000

/** Edit the notes on a table and its columns. Only the notes that changed are saved. Mount it while open, so it
 * starts from the stored notes each time. */
export function TableNotesDialog({ wsId, detail, open, onOpenChange }: {
  wsId: number
  detail: TableDetail
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const qc = useQueryClient()
  // Key '' is the table's own note.
  const initial = (): Record<string, string> =>
    Object.fromEntries([['', detail.description], ...detail.columns.map((c) => [c.name, c.description])])
  const [notes, setNotes] = useState(initial)
  const changed = Object.entries(notes).filter(([k, v]) => v.trim() !== (initial()[k] ?? '').trim())
  const tooLong = Object.values(notes).some((v) => v.trim().length > MAX_NOTE)

  const save = useMutation({
    mutationFn: async () => {
      for (const [column, text] of changed) await api.setTableNote(wsId, detail.name, column || null, text.trim())
    },
    onSuccess: () => {
      invalidateCatalog(qc, wsId)
      toast.success(`Saved the notes on ${detail.name}`)
      onOpenChange(false)
    },
    // Notes saved before the failure stay saved: show what's stored now.
    onError: (e) => {
      invalidateCatalog(qc, wsId)
      toast.error((e as Error).message)
    },
  })

  const set = (key: string, value: string) => setNotes((n) => ({ ...n, [key]: value }))
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Notes on {detail.name}</DialogTitle>
          <DialogDescription>
            Caveats, units and summing rules. Notes show wherever the table does, including to the assistant. Leave a note empty to remove it.
          </DialogDescription>
        </DialogHeader>
        <div className="flex max-h-[60vh] flex-col gap-4 overflow-y-auto pr-1">
          <Field>
            <FieldLabel htmlFor="note-table">The table</FieldLabel>
            <Textarea id="note-table" value={notes['']} onChange={(e) => set('', e.target.value)} placeholder="e.g. Never sum across entity_type: regions include their countries." />
          </Field>
          {detail.columns.map((c, i) => (
            <Field key={c.name}>
              <FieldLabel htmlFor={`note-col-${i}`}>
                <span className="font-mono">{c.name}</span> <span className="font-normal text-muted-foreground">{c.type}</span>
              </FieldLabel>
              <Textarea id={`note-col-${i}`} className="min-h-9" value={notes[c.name]} onChange={(e) => set(c.name, e.target.value)} />
            </Field>
          ))}
        </div>
        <DialogFooter>
          {tooLong && <span className="mr-auto self-center text-xs text-destructive">A note can have at most {MAX_NOTE} characters.</span>}
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={!changed.length || tooLong || save.isPending}>
            {save.isPending && <Spinner />} Save
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
