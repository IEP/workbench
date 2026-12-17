import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { toast } from 'sonner'
import { api, type Materialization } from '@/lib/api'
import { invalidateCatalog, tablesQuery } from '@/lib/queries'
import { normalizeSql } from '@/lib/sql'
import { SqlEditor } from '@/components/sql-editor'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Field, FieldLabel, FieldLegend, FieldSet, FieldTitle } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'

/** Rename, change the SQL or switch view/table for an analysis, wherever it was saved from. */
export function EditAnalysisDialog({ wsId, analysis, usedBy, open, onOpenChange }: {
  wsId: number
  analysis: { id: number; name: string; sql: string; materialization: Materialization; certified?: boolean }
  usedBy: string[]
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const [name, setName] = useState(analysis.name)
  const [sql, setSql] = useState(analysis.sql)
  const [mat, setMat] = useState<Materialization>(analysis.materialization)
  const { data: tables = [] } = useQuery(tablesQuery(wsId))
  const qc = useQueryClient()
  const navigate = useNavigate()
  const renamed = name.trim() !== analysis.name
  const changed = normalizeSql(sql) !== normalizeSql(analysis.sql) || mat !== analysis.materialization

  const save = useMutation({
    mutationFn: async () => {
      let warnings: string[] = []
      if (changed) warnings = (await api.updateAnalysis(wsId, analysis.id, { sql, materialization: mat })).warnings
      if (renamed) await api.renameAnalysis(wsId, analysis.id, name.trim())
      return warnings
    },
    onSuccess: (warnings) => {
      invalidateCatalog(qc, wsId)
      if (warnings.length) toast.warning(`Saved ${name.trim()}`, { description: warnings.join('\n'), duration: 12_000 })
      else toast.success(`Saved ${name.trim()}`)
      onOpenChange(false)
      if (renamed) void navigate({ to: '/w/$ws/t/$table', params: { ws: String(wsId), table: name.trim() } })
    },
    // A failed rename after a successful update still changed the SQL: refresh what's shown.
    onError: (e) => {
      invalidateCatalog(qc, wsId)
      toast.error((e as Error).message, { duration: 10_000 })
    },
  })

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Edit analysis</DialogTitle>
          <DialogDescription>
            {usedBy.length > 0
              ? `Used by ${usedBy.join(', ')}: it can't be renamed until they stop using it, and you'll be warned if a change breaks them.`
              : 'Nothing else uses this analysis yet.'}
            {analysis.certified && ' It is certified: saving new SQL clears the certification until an owner certifies it again.'}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <Field className="gap-1.5">
            <FieldLabel htmlFor="analysis-name">Name</FieldLabel>
            <Input id="analysis-name" value={name} onChange={(e) => setName(e.target.value.replace(/\s+/g, '_'))} className="font-mono" disabled={usedBy.length > 0} />
          </Field>
          <Field className="gap-1.5">
            <FieldTitle>SQL</FieldTitle>
            <div className="rounded-md border px-1 py-1"><SqlEditor value={sql} tables={tables} wsId={wsId} onChange={setSql} onRun={() => save.mutate()} /></div>
          </Field>
          <FieldSet>
            <FieldLegend variant="label" className="mb-1.5">Keep it as</FieldLegend>
            <ToggleGroup type="single" variant="outline" spacing={2} value={mat} onValueChange={(v) => v && setMat(v as Materialization)}>
              {(['view', 'table'] as const).map((m) => (
                <ToggleGroupItem
                  key={m}
                  value={m}
                  className="h-auto px-3 py-1.5 text-[13px] font-normal capitalize data-[state=on]:border-run/50 data-[state=on]:bg-run/10 data-[state=on]:font-medium"
                >
                  {m}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </FieldSet>
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={(!changed && !renamed) || !name.trim() || !sql.trim() || save.isPending}>
            {save.isPending && <Spinner />} Save
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
