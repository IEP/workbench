import { useEffect, useId, useRef, useState } from 'react'
import { VariableIcon } from 'lucide-react'
import { toast } from 'sonner'
import { useQueryClient } from '@tanstack/react-query'
import { api, type Notebook } from '@/lib/api'
import { notebookQuery } from '@/lib/queries'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'

/**
 * One input per {name:Type} placeholder the notebook's SQL cells use. Editors' values are saved
 * with the notebook (shortly after typing stops); viewers' values stay in this page.
 */
export function ParamsBar({ wsId, notebookId, names, values, canEdit, onChange, hint }: {
  wsId: number
  notebookId: number
  names: string[]
  values: Record<string, string>
  canEdit: boolean
  onChange: (values: Record<string, string>) => void
  /** Replaces the right-hand note. */
  hint?: string
}) {
  const [pending, setPending] = useState(false)
  const qc = useQueryClient()
  const idPrefix = useId()
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(() => () => clearTimeout(timer.current), [])

  if (!names.length) return null
  const set = (name: string, value: string) => {
    const next = { ...values, [name]: value }
    onChange(next)
    if (!canEdit) return
    clearTimeout(timer.current)
    setPending(true)
    timer.current = setTimeout(() => {
      api
        .setNotebookParams(wsId, notebookId, next)
        // The notebook query never goes stale on its own: keep its copy in step, so the report and a
        // revisit use the saved values.
        .then((saved) =>
          qc.setQueryData<Notebook>(notebookQuery(wsId, notebookId).queryKey, (old) =>
            old ? { ...old, params: saved.params } : old,
          ),
        )
        .catch((e) => toast.error((e as Error).message))
        .finally(() => setPending(false))
    }, 600)
  }
  return (
    <div className="mb-4 flex flex-wrap items-center gap-x-4 gap-y-2 rounded-lg border bg-card px-3 py-2">
      <VariableIcon className="size-3.5 text-muted-foreground" aria-hidden />
      {names.map((n) => (
        <Field key={n} orientation="horizontal" className="w-auto gap-1.5">
          <FieldLabel htmlFor={`${idPrefix}-${n}`} className="font-mono text-xs font-normal text-muted-foreground">{n}</FieldLabel>
          <Input
            id={`${idPrefix}-${n}`}
            value={values[n] ?? ''}
            onChange={(e) => set(n, e.target.value)}
            placeholder="value"
            className="h-7 w-36 px-2 font-mono text-xs md:text-xs"
            aria-label={`Parameter ${n}`}
          />
        </Field>
      ))}
      <span className="ml-auto text-[11px] text-muted-foreground">
        {pending ? 'Saving…' : hint ?? (canEdit ? 'Run cells to apply' : 'Run cells to apply (not saved)')}
      </span>
    </div>
  )
}
