import { useState } from 'react'
import { Link, createFileRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertCircleIcon, PencilIcon, SquareFunctionIcon, TerminalSquareIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type Macro } from '@/lib/api'
import { macrosQuery } from '@/lib/queries'
import { openInConsole } from '@/lib/console-store'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Field, FieldLabel } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'

export const Route = createFileRoute('/w/$ws/macros')({ component: MacrosPage })

const MAX_NOTE = 2000
const EXAMPLE = `-- A shared function every query can call: yoy(revenue, lag(revenue) OVER (ORDER BY year))
CREATE OR REPLACE MACRO yoy(value, previous) AS value / nullif(previous, 0) - 1`

/** The workspace's macros: shared SQL functions, what each expands to, its note and the analyses calling it. */
function MacrosPage() {
  const { workspace } = Route.useRouteContext()
  const wsId = workspace.id
  const canEdit = workspace.role !== 'viewer'
  const navigate = useNavigate()
  const { data: macros, error, isPending } = useQuery(macrosQuery(wsId))
  const [noting, setNoting] = useState<Macro | null>(null)
  const create = () => {
    openInConsole(wsId, EXAMPLE)
    void navigate({ to: '/w/$ws/sql', params: { ws: String(wsId) } })
  }

  return (
    <div className="mx-auto max-w-5xl px-8 py-6">
      <div className="mb-4 flex items-center gap-2">
        <h1 className="text-xl font-semibold tracking-tight">Macros</h1>
        {canEdit && (
          <Button size="sm" variant="outline" className="ml-auto" onClick={create}><TerminalSquareIcon /> New macro in SQL</Button>
        )}
      </div>
      <p className="mb-4 max-w-2xl text-sm text-muted-foreground">
        A macro is a function the workspace shares, made with <code className="font-mono text-xs">CREATE MACRO</code>. Queries and
        analyses call it instead of writing the formula again, so a growth rate or an index means the same thing everywhere.
      </p>
      {error && (
        <Alert variant="destructive">
          <AlertCircleIcon />
          <AlertDescription>{(error as Error).message}</AlertDescription>
        </Alert>
      )}
      {isPending && <Spinner />}
      {macros && macros.length === 0 && (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon"><SquareFunctionIcon /></EmptyMedia>
            <EmptyTitle>No macros yet</EmptyTitle>
            <EmptyDescription>Create one with CREATE MACRO in the SQL console; it shows up here with its definition.</EmptyDescription>
          </EmptyHeader>
          {canEdit && <EmptyContent><Button size="sm" onClick={create}><TerminalSquareIcon /> Start from an example</Button></EmptyContent>}
        </Empty>
      )}
      <div className="grid gap-3">
        {macros?.map((m) => (
          <section key={m.name} className="rounded-lg border bg-card p-4">
            <div className="flex items-start gap-2">
              <div className="grid min-w-0 flex-1 gap-1">
                {m.signatures.map((s, i) => (
                  <div key={i} className="font-mono text-sm">
                    <span className="font-semibold">{m.name}</span>
                    <span className="text-muted-foreground">({s.params.join(', ')})</span>
                    <span className="text-muted-foreground"> = </span>
                    <span className="break-all text-foreground/80">{s.definition}</span>
                  </div>
                ))}
              </div>
              {canEdit && (
                <Button size="xs" variant="ghost" onClick={() => setNoting(m)}><PencilIcon /> Note</Button>
              )}
            </div>
            {m.description && <p className="mt-2 max-w-3xl text-sm whitespace-pre-line text-foreground/80">{m.description}</p>}
            <div className="mt-2 flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
              {m.usedBy.length > 0 && (
                <>
                  Used by
                  {m.usedBy.map((n) => (
                    <Badge key={n} variant="outline" asChild className="rounded px-1.5 py-0 font-mono font-normal text-foreground/80">
                      <Link to="/w/$ws/t/$table" params={{ ws: String(wsId), table: n }}>{n}</Link>
                    </Badge>
                  ))}
                </>
              )}
              {m.notebooks.length > 0 && <span className={m.usedBy.length ? 'ml-2' : ''}>In notebooks {m.notebooks.join(', ')}</span>}
              {!m.usedBy.length && !m.notebooks.length && 'No analysis or notebook calls it (cubes aren’t checked)'}
            </div>
          </section>
        ))}
      </div>
      {noting && <MacroNoteDialog wsId={wsId} macro={noting} onClose={() => setNoting(null)} />}
    </div>
  )
}

function MacroNoteDialog({ wsId, macro, onClose }: { wsId: number; macro: Macro; onClose: () => void }) {
  const qc = useQueryClient()
  const [text, setText] = useState(macro.description)
  const save = useMutation({
    mutationFn: () => api.setMacroNote(wsId, macro.name, text.trim()),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['macros', wsId] })
      toast.success(text.trim() ? `Saved the note on ${macro.name}` : `Cleared the note on ${macro.name}`)
      onClose()
    },
    onError: (e) => toast.error((e as Error).message),
  })
  const tooLong = text.trim().length > MAX_NOTE
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Note on <span className="font-mono">{macro.name}</span></DialogTitle>
          <DialogDescription>What it computes and how to call it. The SQL editor and the assistant show it with the macro.</DialogDescription>
        </DialogHeader>
        <Field>
          <FieldLabel htmlFor="macro-note" className="sr-only">Note</FieldLabel>
          <Textarea id="macro-note" value={text} onChange={(e) => setText(e.target.value)} rows={4} placeholder="Growth over the previous value: yoy(v, lag(v) OVER (ORDER BY year))" />
          {tooLong && <p className="text-xs text-destructive">At most {MAX_NOTE} characters.</p>}
        </Field>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || tooLong || text.trim() === macro.description}>
            {save.isPending && <Spinner />} Save
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
