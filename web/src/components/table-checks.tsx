import { type ReactNode, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertCircleIcon, AlertTriangleIcon, CheckIcon, ChevronRightIcon, CircleDashedIcon, HistoryIcon, PencilIcon, PlayIcon, PlusIcon,
  ShieldCheckIcon, Trash2Icon, XIcon,
} from 'lucide-react'
import { toast } from 'sonner'
import {
  api, CHECK_KIND_LIST, type CheckKind, type CheckResult, type CheckSeverity, type CheckStatus, type DataCheck, type NewCheck,
  type TableDetail,
} from '@/lib/api'
import { checkRunsQuery, checksQuery, invalidateChecks } from '@/lib/queries'
import { ago, cn, formatCount, formatDuration } from '@/lib/utils'
import { Alert, AlertDescription } from '@/components/ui/alert'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter,
  AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'

const KINDS: Record<CheckKind, { label: string; hint: string }> = {
  not_null: { label: 'Not null', hint: 'A column never holds NULL.' },
  unique: { label: 'Unique', hint: 'No two rows share these columns’ values.' },
  accepted_values: { label: 'Accepted values', hint: 'A column holds only the listed values (NULL passes).' },
  row_count: { label: 'Row count', hint: 'The table has at least and/or at most so many rows.' },
  freshness: { label: 'Freshness', hint: 'The newest timestamp, or the last build, is recent enough.' },
  sql: { label: 'SQL', hint: 'A SELECT that returns the rows that fail; none returned passes.' },
}

/** pass, fail or error from the latest result; 'none' until it first runs. */
type Shown = CheckStatus | 'none'
const shown = (c: DataCheck): Shown => c.latest?.status ?? 'none'
const failing = (s: Shown) => s === 'fail' || s === 'error'

/** A check's latest status; a failing warn check reads amber, as it holds nothing back. */
export function CheckStatusBadge({ status, severity, className }: { status: Shown; severity?: CheckSeverity; className?: string }) {
  switch (status) {
    case 'pass':
      return <Badge variant="run" className={className}><CheckIcon /> pass</Badge>
    case 'fail':
      return (
        <Badge
          variant="outline"
          className={cn(severity === 'warn' ? 'border-amber-500/50 text-amber-600 dark:text-amber-400' : 'border-destructive/50 text-destructive', className)}
        >
          <XIcon /> fail
        </Badge>
      )
    case 'error':
      return <Badge variant="outline" className={cn('border-destructive/50 text-destructive', className)} title="The check couldn't run"><AlertTriangleIcon /> error</Badge>
    case 'none':
      return <Badge variant="outline" className={cn('text-muted-foreground', className)}><CircleDashedIcon /> not run</Badge>
  }
}

/** What a result measured: "3 failing rows", "2h05m old (…)". */
function outcome(r: CheckResult | null) {
  if (!r) return ''
  if (r.observed) return r.observed
  if (r.failingRows != null) return r.failingRows ? `${formatCount(r.failingRows)} failing row${r.failingRows === 1 ? '' : 's'}` : 'no failing rows'
  return ''
}

/** A table's checks with their latest results, under its header. Collapsed to a one-line summary. */
export function TableChecks({ wsId, detail, canEdit }: { wsId: number; detail: TableDetail; canEdit: boolean }) {
  const qc = useQueryClient()
  const { data: checks = [], isPending, error } = useQuery(checksQuery(wsId, detail.name))
  // Open while any fails, until toggled.
  const [toggled, setOpen] = useState<boolean | null>(null)
  const [editing, setEditing] = useState<DataCheck | 'new' | null>(null)
  const runAll = useMutation({
    mutationFn: () => api.runChecks(wsId, { table: detail.name }),
    onSuccess: (r) => {
      invalidateChecks(qc, wsId)
      if (r.checks.some((c) => failing(shown(c)))) toast.error(r.summary)
      else toast.success(r.summary)
    },
    onError: (e) => {
      invalidateChecks(qc, wsId)
      toast.error((e as Error).message)
    },
  })

  if (error) return <p className="mt-2 text-xs text-destructive">Checks: {(error as Error).message}</p>
  if (isPending || (!checks.length && !canEdit)) return null
  const counts = { pass: 0, fail: 0, error: 0, none: 0 }
  for (const c of checks) counts[shown(c)]++
  const open = toggled ?? (counts.fail + counts.error > 0)
  const add = () => {
    setOpen(true)
    setEditing('new')
  }
  return (
    <div className="mt-2">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <button
          type="button"
          className="flex items-center gap-1 text-muted-foreground hover:text-foreground"
          onClick={() => setOpen(!open)}
          aria-expanded={open}
          disabled={!checks.length}
        >
          <ChevronRightIcon className={cn('size-3 transition-transform', open && 'rotate-90', !checks.length && 'invisible')} />
          <ShieldCheckIcon className="size-3.5" />
          {checks.length ? `${checks.length} check${checks.length === 1 ? '' : 's'}` : 'No checks'}
        </button>
        {counts.fail > 0 && <span className="text-destructive">{counts.fail} failing</span>}
        {counts.error > 0 && <span className="text-destructive">{counts.error} couldn’t run</span>}
        {counts.pass > 0 && <span className="text-muted-foreground">{counts.pass} passing</span>}
        {counts.none > 0 && <span className="text-muted-foreground">{counts.none} not run</span>}
        {canEdit && (
          <span className="flex items-center gap-1">
            {checks.length > 0 && (
              <Button size="xs" variant="ghost" onClick={() => runAll.mutate()} disabled={runAll.isPending}>
                {runAll.isPending ? <Spinner /> : <PlayIcon />} Run checks
              </Button>
            )}
            <Button size="xs" variant="ghost" onClick={add}><PlusIcon /> Add check</Button>
          </span>
        )}
      </div>
      {open && checks.length > 0 && (
        <div className="mt-2 max-h-[40vh] divide-y overflow-auto rounded-md border">
          {checks.map((c) => (
            <CheckRow key={c.id} wsId={wsId} check={c} canEdit={canEdit} onEdit={() => setEditing(c)} />
          ))}
        </div>
      )}
      {editing && (
        <CheckDialog
          wsId={wsId}
          detail={detail}
          check={editing === 'new' ? null : editing}
          open
          onOpenChange={(o) => !o && setEditing(null)}
        />
      )}
    </div>
  )
}

function CheckRow({ wsId, check, canEdit, onEdit }: { wsId: number; check: DataCheck; canEdit: boolean; onEdit: () => void }) {
  const qc = useQueryClient()
  const [history, setHistory] = useState(false)
  const [removing, setRemoving] = useState(false)
  const r = check.latest
  const severity = check.definition?.severity ?? 'error'
  const run = useMutation({
    mutationFn: () => api.runChecks(wsId, { id: check.id }),
    onSuccess: (res) => {
      invalidateChecks(qc, wsId)
      const s = res.checks[0]?.latest?.status
      if (s === 'pass') toast.success(`${check.description}: passes`)
      else if (s) toast.error(`${check.description}: ${s === 'fail' ? 'fails' : 'couldn’t run'}`)
    },
    onError: (e) => {
      invalidateChecks(qc, wsId)
      toast.error((e as Error).message)
    },
  })
  const remove = useMutation({
    mutationFn: () => api.removeCheck(wsId, check.id),
    onSuccess: () => {
      invalidateChecks(qc, wsId)
      setRemoving(false)
      toast.success('Removed the check')
    },
    onError: (e) => {
      invalidateChecks(qc, wsId)
      toast.error((e as Error).message)
    },
  })
  return (
    <div className="grid gap-2 px-3 py-2 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <CheckStatusBadge status={shown(check)} severity={severity} />
        <span className="min-w-0 truncate">{check.description}</span>
        {check.definition && <Badge variant="outline" className="font-normal text-muted-foreground">{KINDS[check.definition.kind].label.toLowerCase()}</Badge>}
        {severity === 'warn' && <Badge variant="secondary" title="Only reports: doesn't hold back what reads the table">warn</Badge>}
        <span className="ml-auto flex items-center gap-2 text-xs text-muted-foreground tabular">
          {outcome(r) && <span>{outcome(r)}</span>}
          {r?.ranAt && <span title={new Date(r.ranAt).toLocaleString()}>{ago(r.ranAt)}</span>}
          {r && <span>{formatDuration(r.durationMs)}</span>}
        </span>
        <span className="flex items-center">
          <Button size="icon-xs" variant="ghost" onClick={() => setHistory(!history)} aria-label="Recent runs" title="Recent runs" aria-pressed={history}>
            <HistoryIcon />
          </Button>
          {canEdit && (
            <>
              <Button size="icon-xs" variant="ghost" onClick={() => run.mutate()} disabled={run.isPending} aria-label="Run" title="Run now">
                {run.isPending ? <Spinner /> : <PlayIcon />}
              </Button>
              <Button size="icon-xs" variant="ghost" onClick={onEdit} aria-label="Edit check" title="Edit"><PencilIcon /></Button>
              <Button size="icon-xs" variant="ghost" onClick={() => setRemoving(true)} aria-label="Remove check" title="Remove"><Trash2Icon /></Button>
            </>
          )}
        </span>
      </div>
      {r && failing(r.status) && (
        <>
          {r.error && <p className="font-mono text-xs break-words whitespace-pre-wrap text-destructive">{r.error}</p>}
          {r.sample.length > 0 && <SampleRows sample={r.sample} more={(r.failingRows ?? 0) > r.sample.length} />}
        </>
      )}
      {history && <CheckHistory wsId={wsId} id={check.id} />}
      <AlertDialog open={removing} onOpenChange={setRemoving}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-sm">
          <AlertDialogHeader>
            <AlertDialogTitle>Remove this check?</AlertDialogTitle>
            <AlertDialogDescription>“{check.description}” and its history are deleted.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={(e) => {
                e.preventDefault()
                remove.mutate()
              }}
            >
              {remove.isPending && <Spinner />} Remove
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

/** Failing rows as a small table: the columns are every key the rows have, in order of first appearance. */
function SampleRows({ sample, more }: { sample: string[]; more: boolean }) {
  const rows = sample.map((s): Record<string, unknown> => {
    try {
      const v: unknown = JSON.parse(s)
      return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : { value: v }
    } catch {
      return { value: s }
    }
  })
  const columns = [...new Set(rows.flatMap((r) => Object.keys(r)))]
  const cell = (v: unknown) =>
    v === null || v === undefined ? <span className="text-muted-foreground">NULL</span> : typeof v === 'object' ? JSON.stringify(v) : String(v)
  return (
    <div className="overflow-x-auto rounded-md border bg-muted/30">
      <Table className="font-mono text-xs [&_td]:py-1 [&_th]:h-auto [&_th]:py-1 [&_th]:text-muted-foreground">
        <TableHeader>
          <TableRow className="hover:bg-transparent">{columns.map((c) => <TableHead key={c}>{c}</TableHead>)}</TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((r, i) => (
            <TableRow key={i}>{columns.map((c) => <TableCell key={c}>{cell(r[c])}</TableCell>)}</TableRow>
          ))}
        </TableBody>
      </Table>
      {more && <div className="border-t px-2 py-1 text-[11px] text-muted-foreground">The first {sample.length} failing rows.</div>}
    </div>
  )
}

function CheckHistory({ wsId, id }: { wsId: number; id: number }) {
  const { data: runs, isPending, error } = useQuery(checkRunsQuery(wsId, id))
  if (isPending) return <div className="flex items-center gap-1.5 text-xs text-muted-foreground"><Spinner className="size-3" /> Loading runs…</div>
  if (error) return <p className="text-xs text-destructive">{(error as Error).message}</p>
  if (!runs.length) return <p className="text-xs text-muted-foreground">No runs yet.</p>
  return (
    <div className="rounded-md border bg-muted/30 text-xs">
      <div className="border-b px-2 py-1 text-muted-foreground">Recent runs</div>
      <ul className="divide-y">
        {runs.map((run) => {
          const r = run.result
          return (
            <li key={run.id} className="flex items-center gap-2 px-2 py-1">
              <CheckStatusBadge status={r?.status ?? 'none'} className="px-1.5 py-0" />
              {r?.ranAt && <span className="tabular" title={new Date(r.ranAt).toLocaleString()}>{ago(r.ranAt)}</span>}
              <span className="text-muted-foreground">{run.trigger}</span>
              <span className="min-w-0 flex-1 truncate text-muted-foreground" title={r?.error ?? undefined}>{r?.error ?? outcome(r)}</span>
              {r && <span className="text-muted-foreground tabular">{formatDuration(r.durationMs)}</span>}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

const UNITS = [
  { unit: 'm', label: 'minutes', minutes: 1 },
  { unit: 'h', label: 'hours', minutes: 60 },
  { unit: 'd', label: 'days', minutes: 1440 },
] as const
type Unit = (typeof UNITS)[number]['unit']
/** The freshness option that reads the time the workbench last built the table. */
const BUILT = '__built'

/** '' is unset; anything but a whole number ≥ 0 is NaN. */
const whole = (s: string) => (s.trim() === '' ? null : /^\d+$/.test(s.trim()) ? Number(s.trim()) : NaN)
const splitValues = (text: string) =>
  (text.includes('\n') ? text.split('\n') : text.split(',')).map((v) => v.trim()).filter(Boolean)

/** Add a check on the table, or change one. Mount it while open, so it starts from the stored check. */
function CheckDialog({ wsId, detail, check, open, onOpenChange }: {
  wsId: number
  detail: TableDetail
  check: DataCheck | null
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const qc = useQueryClient()
  const d = check?.definition
  // Without a timestamp column, freshness reads when the workbench last built the table: imports and table analyses.
  const canBuilt = !!detail.source || detail.analysis?.materialization === 'table'
  const columns = detail.columns.map((c) => c.name)
  const age = d?.maxAgeMinutes ?? 1440
  const startUnit: Unit = age % 1440 === 0 ? 'd' : age % 60 === 0 ? 'h' : 'm'

  const [kind, setKind] = useState<CheckKind>(d?.kind ?? 'not_null')
  const [column, setColumn] = useState(d?.columns[0] ?? '')
  const [picked, setPicked] = useState<string[]>(d?.columns ?? [])
  const storedValues = d?.values.join('\n') ?? ''
  const [values, setValues] = useState(storedValues)
  const [minRows, setMinRows] = useState(d?.minRows != null ? String(d.minRows) : '')
  const [maxRows, setMaxRows] = useState(d?.maxRows != null ? String(d.maxRows) : '')
  const [amount, setAmount] = useState(String(age / UNITS.find((u) => u.unit === startUnit)!.minutes))
  const [unit, setUnit] = useState<Unit>(startUnit)
  const [timeColumn, setTimeColumn] = useState(d?.kind === 'freshness' ? (d.columns[0] ?? BUILT) : canBuilt ? BUILT : '')
  const [sql, setSql] = useState(d?.sql ?? '')
  const [severity, setSeverity] = useState<CheckSeverity>(d?.severity ?? 'error')

  const min = whole(minRows)
  const max = whole(maxRows)
  const ageMinutes = Math.round(Number(amount) * UNITS.find((u) => u.unit === unit)!.minutes)
  const def = ((): { check: NewCheck } | { problem: string } => {
    const base = { table: detail.name, kind, severity }
    switch (kind) {
      case 'not_null':
        return column ? { check: { ...base, columns: [column] } } : { problem: 'Pick a column.' }
      case 'unique':
        return picked.length ? { check: { ...base, columns: columns.filter((c) => picked.includes(c)) } } : { problem: 'Pick at least one column.' }
      case 'accepted_values': {
        // Untouched: as stored, so a value with a comma isn't split.
        const vs = values === storedValues && d?.values.length ? d.values : splitValues(values)
        if (!column) return { problem: 'Pick a column.' }
        return vs.length ? { check: { ...base, columns: [column], values: vs } } : { problem: 'List at least one value.' }
      }
      case 'row_count':
        if (Number.isNaN(min) || Number.isNaN(max)) return { problem: 'Row counts are whole numbers.' }
        if (min == null && max == null) return { problem: 'Give a minimum, a maximum or both.' }
        if (min != null && max != null && min > max) return { problem: 'The minimum is above the maximum.' }
        return { check: { ...base, minRows: min, maxRows: max } }
      case 'freshness':
        if (!amount.trim() || !Number.isFinite(ageMinutes) || ageMinutes < 1) return { problem: 'Give a maximum age of at least a minute.' }
        if (!timeColumn) return { problem: 'Pick a timestamp column.' }
        return { check: { ...base, columns: timeColumn === BUILT ? [] : [timeColumn], maxAgeMinutes: ageMinutes } }
      case 'sql':
        return sql.trim() ? { check: { ...base, sql: sql.trim() } } : { problem: 'Write a SELECT that returns the failing rows.' }
    }
  })()

  const save = useMutation({
    mutationFn: (c: NewCheck) => (check ? api.updateCheck(wsId, check.id, c) : api.addCheck(wsId, c)),
    onSuccess: (c) => {
      invalidateChecks(qc, wsId)
      const s = c.latest?.status
      const msg = `${check ? 'Saved' : 'Added'} “${c.description}”`
      if (s && s !== 'pass') toast.error(`${msg}: it ${s === 'fail' ? 'fails' : 'couldn’t run'}`)
      else toast.success(msg)
      onOpenChange(false)
    },
    onError: () => invalidateChecks(qc, wsId),
  })

  const columnSelect = (value: string, onChange: (v: string) => void, id: string, extra?: ReactNode) => (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger id={id} className="w-full font-mono"><SelectValue placeholder="Pick a column" /></SelectTrigger>
      <SelectContent>
        {extra}
        {detail.columns.map((c) => (
          <SelectItem key={c.name} value={c.name} className="font-mono">
            {c.name} <span className="text-xs text-muted-foreground">{c.type}</span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{check ? 'Edit check' : 'Add a check'} on <span className="font-mono">{detail.name}</span></DialogTitle>
          <DialogDescription>
            Checks run after each refresh of the table and when run by hand. While an error check fails, refreshes of what reads the table are held back.
          </DialogDescription>
        </DialogHeader>
        <div className="flex max-h-[60vh] flex-col gap-4 overflow-y-auto pr-1">
          <Field>
            <FieldLabel htmlFor="check-kind">Kind</FieldLabel>
            <Select value={kind} onValueChange={(v) => setKind(v as CheckKind)}>
              <SelectTrigger id="check-kind" className="w-full"><SelectValue /></SelectTrigger>
              <SelectContent>
                {CHECK_KIND_LIST.map((k) => <SelectItem key={k} value={k}>{KINDS[k].label}</SelectItem>)}
              </SelectContent>
            </Select>
            <FieldDescription>{KINDS[kind].hint}</FieldDescription>
          </Field>

          {(kind === 'not_null' || kind === 'accepted_values') && (
            <Field>
              <FieldLabel htmlFor="check-column">Column</FieldLabel>
              {columnSelect(column, setColumn, 'check-column')}
            </Field>
          )}
          {kind === 'accepted_values' && (
            <Field>
              <FieldLabel htmlFor="check-values">Values</FieldLabel>
              <Textarea id="check-values" className="font-mono" rows={4} value={values} onChange={(e) => setValues(e.target.value)} placeholder={'open\nclosed\npending'} />
              <FieldDescription>One per line, or separated by commas.</FieldDescription>
            </Field>
          )}
          {kind === 'unique' && (
            <Field>
              <FieldLabel>Columns</FieldLabel>
              <div className="grid max-h-48 grid-cols-2 gap-x-4 gap-y-1.5 overflow-y-auto rounded-md border p-2">
                {columns.map((c, i) => (
                  <label key={c} htmlFor={`check-unique-${i}`} className="flex items-center gap-2 font-mono text-xs">
                    <Checkbox
                      id={`check-unique-${i}`}
                      checked={picked.includes(c)}
                      onCheckedChange={(v) => setPicked(v === true ? [...picked, c] : picked.filter((p) => p !== c))}
                    />
                    <span className="truncate">{c}</span>
                  </label>
                ))}
              </div>
              <FieldDescription>Together: no two rows share all of them.</FieldDescription>
            </Field>
          )}
          {kind === 'row_count' && (
            <div className="grid grid-cols-2 gap-3">
              <Field>
                <FieldLabel htmlFor="check-min">At least</FieldLabel>
                <Input id="check-min" inputMode="numeric" value={minRows} onChange={(e) => setMinRows(e.target.value)} placeholder="no minimum" className="tabular" />
              </Field>
              <Field>
                <FieldLabel htmlFor="check-max">At most</FieldLabel>
                <Input id="check-max" inputMode="numeric" value={maxRows} onChange={(e) => setMaxRows(e.target.value)} placeholder="no maximum" className="tabular" />
              </Field>
            </div>
          )}
          {kind === 'freshness' && (
            <>
              <Field>
                <FieldLabel htmlFor="check-age">At most this old</FieldLabel>
                <div className="flex gap-2">
                  <Input id="check-age" inputMode="decimal" value={amount} onChange={(e) => setAmount(e.target.value)} className="w-28 tabular" />
                  <Select value={unit} onValueChange={(v) => setUnit(v as Unit)}>
                    <SelectTrigger className="w-32" aria-label="Unit"><SelectValue /></SelectTrigger>
                    <SelectContent>{UNITS.map((u) => <SelectItem key={u.unit} value={u.unit}>{u.label}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
              </Field>
              <Field>
                <FieldLabel htmlFor="check-time">Measured from</FieldLabel>
                {columnSelect(timeColumn, setTimeColumn, 'check-time', canBuilt && <SelectItem value={BUILT}>When the workbench last built it</SelectItem>)}
                <FieldDescription>
                  {canBuilt ? 'The newest value of a timestamp column, or the time of the last import or build.' : 'The newest value of a timestamp column.'}
                </FieldDescription>
              </Field>
            </>
          )}
          {kind === 'sql' && (
            <Field>
              <FieldLabel htmlFor="check-sql">SQL</FieldLabel>
              <Textarea
                id="check-sql"
                className="min-h-28 font-mono text-xs"
                value={sql}
                onChange={(e) => setSql(e.target.value)}
                placeholder={`SELECT * FROM ${detail.name} WHERE amount < 0`}
              />
              <FieldDescription>A SELECT returning the rows that fail. It passes when it returns none.</FieldDescription>
            </Field>
          )}

          <Field>
            <FieldLabel htmlFor="check-severity">Severity</FieldLabel>
            <Select value={severity} onValueChange={(v) => setSeverity(v as CheckSeverity)}>
              <SelectTrigger id="check-severity" className="w-full"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="error">Error <span className="text-xs text-muted-foreground">· holds back what reads the table while failing</span></SelectItem>
                <SelectItem value="warn">Warn <span className="text-xs text-muted-foreground">· only reports</span></SelectItem>
              </SelectContent>
            </Select>
          </Field>

          {save.error && (
            <Alert variant="destructive" className="px-3">
              <AlertCircleIcon />
              <AlertDescription className="min-w-0 text-xs break-words whitespace-pre-wrap">{(save.error as Error).message}</AlertDescription>
            </Alert>
          )}
        </div>
        <DialogFooter>
          {'problem' in def && <span className="mr-auto self-center text-xs text-muted-foreground">{def.problem}</span>}
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => 'check' in def && save.mutate(def.check)} disabled={'problem' in def || save.isPending}>
            {save.isPending && <Spinner />} {check ? 'Save and run' : 'Add and run'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
