import { useEffect, useMemo, useState } from 'react'
import { Link, createFileRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertCircleIcon, ArrowRightIcon, CodeIcon, StickyNoteIcon, FilterIcon, GitForkIcon, PencilIcon, RefreshCwIcon, TerminalSquareIcon, Trash2Icon, XIcon, BarChartHorizontalIcon, Grid3x3Icon, LockIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type TableDetail } from '@/lib/api'
import { invalidateCatalog, tableQuery } from '@/lib/queries'
import { getResult, paramNames as orderedParamNames, runQuery, useQueryResult } from '@/lib/query-runner'
import { type Filter, type FilterOp, type Sort, filterSql, tableFrom, tableSql } from '@/lib/sql'
import { ResultGrid } from '@/components/result-grid'
import { QueryStatus } from '@/components/query-status'
import { ExportMenu } from '@/components/export-menu'
import { ProfilePanel } from '@/components/profile-panel'
import { ParamsBar } from '@/components/notebook/params-bar'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Spinner } from '@/components/ui/spinner'
import { Toggle } from '@/components/ui/toggle'
import { ago, formatBytes, formatCount } from '@/lib/utils'
import { openInConsole } from '@/lib/console-store'
import { EditAnalysisDialog } from '@/components/edit-analysis-dialog'
import { TableNotesDialog } from '@/components/table-notes-dialog'
import { AnalysisStatusBadge, AnalysisStatusMenu } from '@/components/analysis-status'
import { ReferenceEditor } from '@/components/reference-editor'
import { TableChecks } from '@/components/table-checks'

export const Route = createFileRoute('/w/$ws/t/$table')({ component: TablePage })

const PAGE = 500
const OPS: { op: FilterOp; label: string; needsValue: boolean }[] = [
  { op: '=', label: '=', needsValue: true },
  { op: '!=', label: '≠', needsValue: true },
  { op: '>', label: '>', needsValue: true },
  { op: '>=', label: '≥', needsValue: true },
  { op: '<', label: '<', needsValue: true },
  { op: '<=', label: '≤', needsValue: true },
  { op: 'contains', label: 'contains', needsValue: true },
  { op: 'is null', label: 'is empty', needsValue: false },
  { op: 'is not null', label: 'is not empty', needsValue: false },
]

function TablePage() {
  const navigate = useNavigate()
  const openTable = (wsId: number, name: string) => {
    openInConsole(wsId, `SELECT * EXCLUDE (_row_id) FROM ${tableFrom(name, [])}`)
    void navigate({ to: '/w/$ws/sql', params: { ws: String(wsId) } })
  }
  const { workspace } = Route.useRouteContext()
  const { table } = Route.useParams()
  const wsId = workspace.id
  const { data: detail, error, isLoading } = useQuery(tableQuery(wsId, table))

  if (isLoading) return <div className="flex items-center gap-1.5 p-10 text-sm text-muted-foreground"><Spinner /> Loading…</div>
  if (error || !detail)
    return (
      <div className="p-10">
        <Alert variant="destructive">
          <AlertCircleIcon />
          <AlertDescription>{(error as Error)?.message ?? 'Not found'}</AlertDescription>
        </Alert>
      </div>
    )
  const canEdit = workspace.role !== 'viewer'
  if (detail.editable)
    return (
      <div key={table} className="flex h-full min-h-0 flex-col">
        <Header wsId={wsId} detail={detail} canEdit={canEdit} isOwner={workspace.role === 'owner'} onOpenSql={() => openTable(wsId, detail.name)} />
        <div className="min-h-0 flex-1 px-6 py-4">
          <ReferenceEditor wsId={wsId} table={detail.name} canEdit={canEdit} />
        </div>
      </div>
    )
  // Remount per table so filters, sort and paging don't leak between tables.
  return <TableView key={table} wsId={wsId} detail={detail} canEdit={canEdit} isOwner={workspace.role === 'owner'} />
}

function TableView({ wsId, detail, canEdit, isOwner }: { wsId: number; detail: TableDetail; canEdit: boolean; isOwner: boolean }) {
  const navigate = useNavigate()
  const [filters, setFilters] = useState<Filter[]>([])
  const [sort, setSort] = useState<Sort>(null)
  const [pages, setPages] = useState(1)
  const [showSql, setShowSql] = useState(false)
  const [showProfile, setShowProfile] = useState(false)

  const types = useMemo(() => Object.fromEntries(detail.columns.map((c) => [c.name, c.type])), [detail.columns])
  const where = useMemo(() => filters.map((f) => ({ sql: filterSql(f, types[f.column] ?? '') })), [filters, types])
  // A parameterized analysis reads only with values: rows wait until each parameter has one. It's a
  // table macro, which takes its parameters by position: in order of first use in the analysis's SQL.
  const viewParams = useMemo(() => {
    const params = detail.analysis?.params ?? {}
    const order = orderedParamNames(detail.analysis?.sql ?? '')
    const names = [...order.filter((n) => n in params), ...Object.keys(params).filter((n) => !order.includes(n))]
    return names.map((name) => ({ name, type: params[name] }))
  }, [detail.analysis?.params, detail.analysis?.sql])
  const paramNames = viewParams.map((p) => p.name)
  const [values, setValues] = useState<Record<string, string>>({})
  const ready = paramNames.every((n) => (values[n] ?? '') !== '')
  const queryParams = paramNames.length ? values : undefined
  const from = tableFrom(detail.name, viewParams)
  const sql = tableSql(detail.name, where, sort, from)
  const rowsKey = `table:${wsId}:${detail.name}`
  const countKey = `table-count:${wsId}:${detail.name}`
  const result = useQueryResult(rowsKey)
  const count = useQueryResult(countKey)

  useEffect(() => {
    if (!ready) return
    void runQuery(wsId, rowsKey, sql, { limit: PAGE * pages, params: queryParams })
  }, [ready, wsId, rowsKey, sql, pages, queryParams])

  useEffect(() => {
    if (!ready || !filters.length) return
    void runQuery(wsId, countKey, `SELECT count(*) FROM ${from} WHERE ${where.map((w) => w.sql).join(' AND ')}`, { params: queryParams })
  }, [ready, wsId, countKey, from, where, filters.length, queryParams])

  const total = filters.length ? (count.status === 'done' ? Number(count.rows[0]?.[0]) : null) : detail.rows
  const toggleSort = (column: string) => {
    setPages(1)
    setSort((s) => (s?.column !== column ? { column, desc: false } : !s.desc ? { column, desc: true } : null))
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <Header wsId={wsId} detail={detail} canEdit={canEdit} isOwner={isOwner} onOpenSql={() => { openInConsole(wsId, tableSql(detail.name, where, sort, tableFrom(detail.name, viewParams, values))); void navigate({ to: '/w/$ws/sql', params: { ws: String(wsId) } }) }} />
      <div className="flex flex-wrap items-center gap-2 border-b px-6 py-2">
        <FilterIcon className="size-3.5 text-muted-foreground" />
        {filters.map((f, i) => (
          <Badge key={i} variant="outline" className="rounded-md bg-card font-mono font-normal">
            {f.column} {OPS.find((o) => o.op === f.op)?.label} {OPS.find((o) => o.op === f.op)?.needsValue && <span className="text-run">{f.value}</span>}
            <button onClick={() => { setPages(1); setFilters(filters.filter((_, j) => j !== i)) }} aria-label="Remove filter"><XIcon className="size-3 text-muted-foreground" /></button>
          </Badge>
        ))}
        <AddFilter columns={detail.columns.map((c) => c.name)} onAdd={(f) => { setPages(1); setFilters([...filters, f]) }} />
        <div className="ml-auto flex items-center gap-3 text-xs text-muted-foreground">
          <QueryStatus result={result} />
          {total != null && <span className="tabular">{formatCount(total)} {filters.length ? 'matching' : 'total'}</span>}
          <ExportMenu wsId={wsId} sql={ready ? sql : ''} params={queryParams} filename={detail.name} />
          {!paramNames.length && (
            <Toggle size="sm" pressed={showProfile} onPressedChange={setShowProfile} title="Column statistics" className="h-6 min-w-0 gap-1 px-2 text-xs">
              <BarChartHorizontalIcon className="size-3" /> Profile
            </Toggle>
          )}
          <Toggle size="sm" pressed={showSql} onPressedChange={setShowSql} className="h-6 min-w-0 gap-1 px-2 text-xs">
            <CodeIcon className="size-3" /> SQL
          </Toggle>
        </div>
      </div>
      {paramNames.length > 0 && (
        <div className="border-b px-6 pt-3">
          <ParamsBar
            wsId={wsId}
            notebookId={0}
            names={paramNames}
            values={values}
            canEdit={false}
            onChange={(v) => { setPages(1); setValues(v) }}
            hint={ready ? 'Parameterized analysis: rows read with these values' : 'Parameterized analysis: give each parameter a value to read rows'}
          />
        </div>
      )}
      {showProfile && <ProfilePanel wsId={wsId} table={detail.name} />}
      {showSql && (
        <pre className="border-b bg-muted/40 px-6 py-2 font-mono text-xs whitespace-pre-wrap">{sql}{`\nLIMIT ${PAGE * pages}`}</pre>
      )}
      <div className="min-h-0 flex-1 overflow-auto px-6 py-4">
        {result.status === 'error' ? (
          <Alert variant="destructive" className="px-3">
            <AlertCircleIcon />
            <AlertDescription className="min-w-0 font-mono text-xs break-words whitespace-pre-wrap">{result.error}</AlertDescription>
          </Alert>
        ) : (
          <>
            <ResultGrid columns={result.columns} types={result.types} rows={result.rows} maxHeight={10_000} sort={sort} onSort={toggleSort} />
            {result.truncated && result.status === 'done' && (
              <div className="mt-3 flex justify-center">
                <Button variant="outline" size="sm" onClick={() => setPages(pages + 1)}>Load {formatCount(PAGE)} more</Button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  )
}

function Header({ wsId, detail, canEdit, isOwner, onOpenSql }: {
  wsId: number
  detail: TableDetail
  canEdit: boolean
  isOwner: boolean
  onOpenSql: () => void
}) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [deleting, setDeleting] = useState(false)
  const [editing, setEditing] = useState(false)
  const [noting, setNoting] = useState(false)
  const [unmarking, setUnmarking] = useState(false)
  const src = detail.source
  const an = detail.analysis
  // A cube's pre-aggregation changes only through the cube's YAML.
  const cube = detail.cube
  const refresh = useMutation({
    // By name: records the attempt (and clears a scheduled run's error) like the schedule does.
    mutationFn: () => api.refreshTable(wsId, detail.name),
    onSuccess: () => {
      toast.success(`Refreshed ${detail.name}`)
      invalidateCatalog(qc, wsId)
      // the grid re-reads when its SQL changes; force it here
      const key = `table:${wsId}:${detail.name}`
      const r = getResult(key)
      if (r.sql) void runQuery(wsId, key, r.sql, { limit: Math.max(PAGE, r.rows.length) })
    },
    onError: (e) => {
      toast.error((e as Error).message)
      invalidateCatalog(qc, wsId)
    },
  })
  const setEditable = useMutation({
    mutationFn: (editable: boolean) => api.setTableEditable(wsId, detail.name, editable),
    onSuccess: (t) => {
      toast.success(t.editable ? `${detail.name} is editable` : `${detail.name} is a plain table again`)
      setUnmarking(false)
      invalidateCatalog(qc, wsId)
    },
    onError: (e) => toast.error((e as Error).message, { duration: 10_000 }),
  })
  // A reference table isn't rebuilt from its source: that would drop its edits.
  const canRefresh = canEdit && !detail.editable && ((an && an.materialization === 'table') || src?.refreshable)
  const canMakeEditable = canEdit && !detail.editable && !an && !cube && !detail.system && detail.engine === 'Table'
  return (
    <div className="border-b px-6 pt-5 pb-3">
      <div className="flex flex-wrap items-center gap-2">
        <h1 className="font-mono text-xl font-semibold tracking-tight">{detail.name}</h1>
        <Badge variant="outline">{detail.kind}{an ? ` · ${an.materialization}` : ''}</Badge>
        {an && <AnalysisStatusBadge status={an.status} note={an.statusNote} />}
        {detail.editable && <Badge variant="secondary" title="Edited cell by cell; rows keyed by _row_id">reference · editable</Badge>}
        {detail.system && (
          <Badge variant="secondary" asChild title="The entity registry's copy, rebuilt by the server whenever the registry changes">
            <Link to="/w/$ws/entities" params={{ ws: String(wsId) }}>system · entity registry</Link>
          </Badge>
        )}
        {cube && (
          <Badge variant="run" asChild>
            <Link to="/w/$ws/cubes/$cube" params={{ ws: String(wsId), cube }}>pre-aggregation of {cube}</Link>
          </Badge>
        )}
        <span className="text-xs text-muted-foreground tabular">
          {detail.rows != null && `${formatCount(detail.rows)} rows`}
          {detail.bytes != null && detail.bytes > 0 && ` · ${formatBytes(detail.bytes)}`}
          {` · ${detail.columns.length} columns`}
        </span>
        <div className="ml-auto flex items-center gap-1">
          {an && canEdit && !cube && <Button size="sm" variant="outline" onClick={() => setEditing(true)}><PencilIcon /> Edit</Button>}
          {an && isOwner && !cube && <AnalysisStatusMenu wsId={wsId} id={an.id} name={detail.name} status={an.status} note={an.statusNote} />}
          {canEdit && <Button size="sm" variant="outline" onClick={() => setNoting(true)}><StickyNoteIcon /> Notes</Button>}
          {canMakeEditable && (
            <Button size="sm" variant="outline" onClick={() => setEditable.mutate(true)} disabled={setEditable.isPending} title="Edit this table cell by cell, with a history (up to 10,000 rows)">
              {setEditable.isPending ? <Spinner /> : <Grid3x3Icon />} Make editable
            </Button>
          )}
          {canEdit && detail.editable && (
            <Button size="sm" variant="ghost" onClick={() => setUnmarking(true)}><LockIcon /> Stop editing</Button>
          )}
          <Button size="sm" variant="outline" onClick={onOpenSql}><TerminalSquareIcon /> Open in SQL</Button>
          {canRefresh && (
            <Button size="sm" variant="ghost" onClick={() => refresh.mutate()} disabled={refresh.isPending}>
              {refresh.isPending ? <Spinner /> : <RefreshCwIcon />} Refresh
            </Button>
          )}
          {canRefresh && !cube && detail.schedule && <SchedulePicker wsId={wsId} name={detail.name} everyMinutes={detail.schedule.everyMinutes} />}
          <Button size="sm" variant="ghost" asChild>
            <Link to="/w/$ws/lineage" params={{ ws: String(wsId) }} search={{ focus: detail.name }}><GitForkIcon /> Lineage</Link>
          </Button>
          {canEdit && !cube && !detail.system && <Button size="icon-sm" variant="ghost" onClick={() => setDeleting(true)} aria-label="Delete table"><Trash2Icon /></Button>}
        </div>
      </div>
      {detail.description && (
        <p className="mt-2 max-w-3xl text-sm whitespace-pre-line text-foreground/80">{detail.description}</p>
      )}
      <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
        {src && <span>From <span className="font-mono text-foreground/80">{src.origin ?? src.kind}</span>{src.refreshedAt && ` · refreshed ${ago(src.refreshedAt)}`}</span>}
        {an?.refreshedAt && <span>Refreshed {ago(an.refreshedAt)}</span>}
        {detail.schedule?.everyMinutes && <span>Refreshes every {everyLabel(detail.schedule.everyMinutes)}</span>}
        {detail.schedule?.lastError && (
          <span className="text-destructive" title={detail.schedule.lastError}>
            Last refresh failed{detail.schedule.lastAttemptAt && ` ${ago(detail.schedule.lastAttemptAt)}`}: {detail.schedule.lastError.slice(0, 160)}
          </span>
        )}
        {detail.dependsOn.length > 0 && <span className="flex items-center gap-1">Reads <TableLinks wsId={wsId} names={detail.dependsOn} /></span>}
        {detail.usedBy.length > 0 && <span className="flex items-center gap-1"><ArrowRightIcon className="size-3" /> Used by <TableLinks wsId={wsId} names={detail.usedBy} /></span>}
      </div>
      <TableChecks wsId={wsId} detail={detail} canEdit={canEdit} />
      {an && (
        <details className="mt-2">
          <summary className="cursor-pointer text-xs text-muted-foreground">Analysis SQL</summary>
          <pre className="mt-1 max-h-48 overflow-auto rounded-md border bg-muted/40 p-2 font-mono text-xs whitespace-pre-wrap">{an.sql}</pre>
        </details>
      )}
      {an && editing && (
        <EditAnalysisDialog
          wsId={wsId}
          analysis={{ id: an.id, name: detail.name, sql: an.sql, materialization: an.materialization, certified: an.status === 'certified' }}
          usedBy={detail.usedBy}
          open={editing}
          onOpenChange={setEditing}
        />
      )}
      {noting && <TableNotesDialog wsId={wsId} detail={detail} open={noting} onOpenChange={setNoting} />}
      <Dialog open={unmarking} onOpenChange={setUnmarking}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Stop editing {detail.name}?</DialogTitle>
            <DialogDescription>
              It becomes a plain table again, keeping its rows. Its edit history and the _row_id column are removed,
              and it can be refreshed or replaced by an import again.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <DialogClose asChild><Button variant="ghost">Cancel</Button></DialogClose>
            <Button variant="destructive" onClick={() => setEditable.mutate(false)} disabled={setEditable.isPending}>
              {setEditable.isPending && <Spinner />} Stop editing
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <DeleteDialog
        wsId={wsId}
        name={detail.name}
        usedBy={detail.usedBy}
        open={deleting}
        onOpenChange={setDeleting}
        onDeleted={() => void navigate({ to: '/w/$ws', params: { ws: String(wsId) } })}
      />
    </div>
  )
}

function TableLinks({ wsId, names }: { wsId: number; names: string[] }) {
  return (
    <>
      {names.map((n) => (
        <Badge key={n} variant="outline" asChild className="rounded px-1.5 py-0 font-mono font-normal text-foreground/80">
          <Link to="/w/$ws/t/$table" params={{ ws: String(wsId), table: n }}>{n}</Link>
        </Badge>
      ))}
    </>
  )
}

function AddFilter({ columns, onAdd }: { columns: string[]; onAdd: (f: Filter) => void }) {
  const [column, setColumn] = useState(columns[0] ?? '')
  const [op, setOp] = useState<FilterOp>('=')
  const [value, setValue] = useState('')
  const needsValue = OPS.find((o) => o.op === op)?.needsValue
  const add = () => {
    if (!column || (needsValue && !value)) return
    onAdd({ column, op, value })
    setValue('')
  }
  return (
    <div className="flex items-center gap-1">
      <Select value={column} onValueChange={setColumn}>
        <SelectTrigger size="sm" className="w-40 font-mono text-xs data-[size=sm]:h-7"><SelectValue /></SelectTrigger>
        <SelectContent>{columns.map((c) => <SelectItem key={c} value={c} className="font-mono text-xs">{c}</SelectItem>)}</SelectContent>
      </Select>
      <Select value={op} onValueChange={(v) => setOp(v as FilterOp)}>
        <SelectTrigger size="sm" className="w-28 text-xs data-[size=sm]:h-7"><SelectValue /></SelectTrigger>
        <SelectContent>{OPS.map((o) => <SelectItem key={o.op} value={o.op} className="text-xs">{o.label}</SelectItem>)}</SelectContent>
      </Select>
      {needsValue && (
        <Input value={value} onChange={(e) => setValue(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && add()} placeholder="value" className="h-7 w-36 font-mono text-xs" />
      )}
      <Button size="xs" variant="outline" onClick={add} disabled={!column || (needsValue && !value)}>Add filter</Button>
    </div>
  )
}

function DeleteDialog({ wsId, name, usedBy, open, onOpenChange, onDeleted }: {
  wsId: number
  name: string
  usedBy: string[]
  open: boolean
  onOpenChange: (o: boolean) => void
  onDeleted: () => void
}) {
  const qc = useQueryClient()
  const del = useMutation({
    mutationFn: () => api.deleteTable(wsId, name, usedBy.length > 0),
    onSuccess: (r) => {
      toast.success(`Deleted ${r.dropped.join(', ')}`)
      invalidateCatalog(qc, wsId)
      onOpenChange(false)
      onDeleted()
    },
    onError: (e) => toast.error((e as Error).message, { duration: 10_000 }),
  })
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Delete {name}?</DialogTitle>
          <DialogDescription>
            This drops the table from the workspace database and can't be undone.
            {usedBy.length > 0 && <> These analyses use it and will be deleted too, along with anything built on them: <span className="font-mono">{usedBy.join(', ')}</span>.</>}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <DialogClose asChild><Button variant="ghost">Cancel</Button></DialogClose>
          <Button variant="destructive" onClick={() => del.mutate()} disabled={del.isPending}>
            {del.isPending && <Spinner />} Delete{usedBy.length > 0 ? ' all' : ''}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

const EVERY = [
  { minutes: 15, label: '15 minutes' },
  { minutes: 60, label: 'hour' },
  { minutes: 360, label: '6 hours' },
  { minutes: 1440, label: 'day' },
  { minutes: 10080, label: 'week' },
]

function everyLabel(minutes: number) {
  return EVERY.find((e) => e.minutes === minutes)?.label ?? `${minutes} minutes`
}

/** By hand, or every 15 minutes … every week. */
function SchedulePicker({ wsId, name, everyMinutes }: { wsId: number; name: string; everyMinutes: number | null }) {
  const qc = useQueryClient()
  const set = useMutation({
    mutationFn: (minutes: number | null) => api.scheduleTable(wsId, name, minutes),
    onSuccess: (s) => {
      toast.success(s.everyMinutes ? `${name} refreshes every ${everyLabel(s.everyMinutes)}` : `${name} is refreshed by hand`)
      invalidateCatalog(qc, wsId)
    },
    onError: (e) => toast.error((e as Error).message),
  })
  const options = EVERY.some((e) => e.minutes === everyMinutes) || everyMinutes == null ? EVERY : [...EVERY, { minutes: everyMinutes, label: `${everyMinutes} minutes` }]
  return (
    <Select value={everyMinutes ? String(everyMinutes) : 'off'} onValueChange={(v) => set.mutate(v === 'off' ? null : Number(v))} disabled={set.isPending}>
      <SelectTrigger size="sm" className="w-auto text-xs" aria-label="Refresh schedule"><SelectValue /></SelectTrigger>
      <SelectContent>
        <SelectItem value="off">By hand</SelectItem>
        {options.map((e) => <SelectItem key={e.minutes} value={String(e.minutes)}>Every {e.label}</SelectItem>)}
      </SelectContent>
    </Select>
  )
}
