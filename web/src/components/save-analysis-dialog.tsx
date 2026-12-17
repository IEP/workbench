import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, type Analysis, type Materialization } from '@/lib/api'
import { invalidateCatalog } from '@/lib/queries'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Field, FieldLabel, FieldLegend, FieldSet } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { paramNames } from '@/lib/query-runner'

/** Name + view/table choice; saves the SQL as a named analysis other queries can use by name. */
export function SaveAnalysisDialog({ wsId, sql, cellId, open, onOpenChange, onSaved }: {
  wsId: number
  sql: string
  cellId?: number
  open: boolean
  onOpenChange: (o: boolean) => void
  onSaved?: (a: Analysis) => void
}) {
  const [name, setName] = useState('')
  const [mat, setMat] = useState<Materialization>('view')
  const qc = useQueryClient()
  const save = useMutation({
    mutationFn: () => api.createAnalysis(wsId, { name: name.trim(), sql, materialization: mat, cellId }),
    onSuccess: (a) => {
      const args = paramNames(a.sql).filter((n) => n in a.params).map((n) => `{${n}:${a.params[n]}}`)
      toast.success(`Saved analysis ${a.name}`, { description: `Use it in SQL as: SELECT * FROM ${a.name}${args.length ? `(${args.join(', ')})` : ''}` })
      // Reading a deprecated analysis is allowed; say what to use instead.
      if (a.warnings.length) toast.warning(`${a.name} reads a deprecated analysis`, { description: a.warnings.join('\n'), duration: 12_000 })
      invalidateCatalog(qc, wsId)
      if (cellId) void qc.invalidateQueries({ queryKey: ['notebook', wsId] })
      onOpenChange(false)
      setName('')
      onSaved?.(a)
    },
    onError: (e) => toast.error((e as Error).message, { duration: 10_000 }),
  })
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Save as analysis</DialogTitle>
          <DialogDescription>Other queries and notebooks can then use it by name, and it shows up in lineage.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <Field className="gap-1.5">
            <FieldLabel htmlFor="analysis-name">Name</FieldLabel>
            <Input
              id="analysis-name"
              autoFocus
              value={name}
              onChange={(e) => setName(e.target.value.replace(/\s+/g, '_'))}
              placeholder="sales_by_region"
              className="font-mono"
              onKeyDown={(e) => e.key === 'Enter' && name.trim() && save.mutate()}
            />
          </Field>
          <FieldSet>
            <FieldLegend variant="label" className="mb-1.5">Keep it as</FieldLegend>
            <ToggleGroup
              type="single"
              variant="outline"
              spacing={2}
              value={mat}
              onValueChange={(v) => v && setMat(v as Materialization)}
              className="grid w-full grid-cols-2"
            >
              {([
                { v: 'view', title: 'View', hint: 'Always current: runs the SQL each time it is used' },
                { v: 'table', title: 'Table', hint: 'Stores the result; fast to use, refresh when inputs change' },
              ] as const).map((o) => (
                <ToggleGroupItem
                  key={o.v}
                  value={o.v}
                  className="h-auto flex-col items-start gap-0 px-3 py-2 text-left text-[13px] whitespace-normal data-[state=on]:border-run/50 data-[state=on]:bg-run/10"
                >
                  <div className="font-medium">{o.title}</div>
                  <div className="text-xs font-normal text-muted-foreground">{o.hint}</div>
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </FieldSet>
          <pre className="max-h-32 overflow-auto rounded-md border bg-muted/40 p-2 font-mono text-xs">{sql}</pre>
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={!name.trim() || !sql.trim() || save.isPending}>
            {save.isPending && <Spinner />} Save analysis
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
