import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, createFileRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertCircleIcon, BarChart3Icon, BoxIcon, CodeIcon, FilePlusIcon, FileTextIcon, PlayIcon, PlusIcon, SquareIcon, TableIcon, TerminalSquareIcon,
} from 'lucide-react'
import { toast } from 'sonner'
import { api, type ChartConfig, type Cube } from '@/lib/api'
import { cubesQuery, notebooksQuery } from '@/lib/queries'
import { cancelQuery, getResult, useQueryResult } from '@/lib/query-runner'
import { EMPTY_QUERY, cubeQueryJson, isEmptyQuery, parseCubeQuery, runCubeQuery, useBuilderMode, useCompiled } from '@/lib/cube'
import { openInConsole } from '@/lib/console-store'
import { useEffectiveChart } from '@/lib/use-effective-chart'
import { MemberPicker, QueryControls } from '@/components/cube/query-builder'
import { BuilderModeToggle, MemberPalette, QueryShelves } from '@/components/cube/query-shelves'
import { CubeNotes, PreAggregationBadge } from '@/components/cube/pre-aggregation-badge'
import { ResultGrid } from '@/components/result-grid'
import { QueryStatus } from '@/components/query-status'
import { ExportMenu } from '@/components/export-menu'
import { ChartAxes, ChartLabelsButton, ChartTypePicker, ResultChart } from '@/components/chart-builder'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Spinner } from '@/components/ui/spinner'
import { Toggle } from '@/components/ui/toggle'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'

/** The query lives in the URL (as the JSON a cube cell keeps), so an exploration can be shared as a link. */
type Search = { q?: string }

export const Route = createFileRoute('/w/$ws/explore')({
  validateSearch: (s: Record<string, unknown>): Search => (typeof s.q === 'string' ? { q: s.q } : {}),
  component: ExplorePage,
})

function ExplorePage() {
  const { workspace } = Route.useRouteContext()
  const wsId = workspace.id
  const canEdit = workspace.role !== 'viewer'
  const { data: cubes, isPending, error } = useQuery(cubesQuery(wsId))

  if (isPending) return <div className="flex items-center gap-1.5 p-10 text-sm text-muted-foreground"><Spinner /> Loading…</div>
  if (error) {
    return (
      <div className="p-10">
        <Alert variant="destructive"><AlertCircleIcon /><AlertDescription>{error.message}</AlertDescription></Alert>
      </div>
    )
  }
  if (!cubes.length) {
    return (
      <Empty className="m-10 border p-10 md:p-10">
        <EmptyHeader>
          <EmptyMedia variant="icon"><BoxIcon /></EmptyMedia>
          <EmptyTitle>No semantic models yet</EmptyTitle>
          <EmptyDescription>
            A cube describes a table once (its dimensions, measures and joins), so anyone can explore it here without writing SQL.
            {!canEdit && ' Ask an editor of this workspace to create one.'}
          </EmptyDescription>
        </EmptyHeader>
        {canEdit && (
          <EmptyContent>
            <Button size="sm" asChild>
              <Link to="/w/$ws/cubes/new" params={{ ws: String(wsId) }}><PlusIcon /> New cube</Link>
            </Button>
          </EmptyContent>
        )}
      </Empty>
    )
  }
  return <Explorer wsId={wsId} canEdit={canEdit} cubes={cubes} />
}

function Explorer({ wsId, canEdit, cubes }: { wsId: number; canEdit: boolean; cubes: Cube[] }) {
  const { q } = Route.useSearch()
  const navigate = Route.useNavigate()
  const query = useMemo(() => parseCubeQuery(q ?? ''), [q])
  const json = useMemo(() => cubeQueryJson(query), [query])
  const empty = isEmptyQuery(query)
  const setQuery = useCallback(
    (next: typeof query) => {
      const j = cubeQueryJson(next)
      void navigate({ search: j === '{}' ? {} : { q: j }, replace: true })
    },
    [navigate],
  )

  const key = `explore:${wsId}`
  const result = useQueryResult(key)
  const lastRun = useCompiled(key)
  // Headers show the members' titles; hovering shows the column's key (what SQL, exports and charts use).
  const labels = useMemo(() => Object.fromEntries((lastRun?.columns ?? []).map((c) => [c.key, c.title])), [lastRun])
  const running = result.status === 'running'
  // The query whose result shows: the last one run under this key (it outlives the page).
  const [ranJson, setRanJson] = useState<string | null>(null)
  const shownJson = ranJson ?? (lastRun ? cubeQueryJson(parseCubeQuery(lastRun.json)) : null)
  // A link (or coming back) runs the query on open unless its result already shows; afterwards on request.
  const [autoRun] = useState(() => !empty && (getResult(key).status === 'idle' || shownJson !== json))
  const [showSql, setShowSql] = useState(false)
  // Drag-and-drop shelves by default; the checkbox list stays a click away.
  const [mode, setMode] = useBuilderMode()
  const [view, setView] = useState<'table' | 'chart'>('table')
  const [chart, setChart] = useState<ChartConfig>({})
  const effective = useEffectiveChart(chart, result.columns, result.types)

  // The SQL of the query as it is now (Show SQL, Open in SQL console, Export), whether or not it ran.
  const preview = useQuery({
    queryKey: ['cube-compile', wsId, json],
    queryFn: () => api.compileCubeQuery(wsId, json),
    enabled: !empty,
    retry: false,
    staleTime: 30_000,
  })
  const current = empty ? null : preview.data ?? null

  const run = useCallback(() => {
    if (empty) return
    setRanJson(json)
    void runCubeQuery(wsId, key, json, { warn: true })
  }, [empty, json, wsId, key])

  const ran = useRef(false)
  useEffect(() => {
    if (autoRun && !ran.current) {
      ran.current = true
      void runCubeQuery(wsId, key, json, { warn: true })
      // oxlint-disable-next-line react/set-state-in-effect -- records the run just started, once
      setRanJson(json)
    }
  }, [autoRun, wsId, key, json])

  const changed = result.status !== 'idle' && shownJson !== null && shownJson !== json

  return (
    <div className="flex h-full min-h-0">
      <aside className="flex w-72 shrink-0 flex-col border-r">
        <div className="flex h-10 items-center gap-2 border-b px-3 text-xs font-medium text-muted-foreground">
          Members
          <BuilderModeToggle mode={mode} onChange={setMode} />
          <Link to="/w/$ws/cubes" params={{ ws: String(wsId) }} className="ml-auto font-normal hover:text-foreground">Models</Link>
        </div>
        {mode === 'shelves'
          ? <MemberPalette cubes={cubes} value={query} onChange={setQuery} className="min-h-0 flex-1" />
          : <MemberPicker cubes={cubes} value={query} onChange={setQuery} className="min-h-0 flex-1" />}
      </aside>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <div className="border-b px-4 py-3">
          {mode === 'shelves'
            ? <QueryShelves cubes={cubes} value={query} onChange={setQuery} />
            : <QueryControls cubes={cubes} value={query} onChange={setQuery} />}
          <div className="mt-3 flex flex-wrap items-center gap-2">
            {running ? (
              <Button size="sm" variant="outline" onClick={() => void cancelQuery(wsId, key)}><SquareIcon className="size-3" /> Stop</Button>
            ) : (
              <Button size="sm" variant="run" onClick={run} disabled={empty}><PlayIcon className="size-3" /> Run</Button>
            )}
            <Button size="sm" variant="ghost" onClick={() => setQuery(EMPTY_QUERY)} disabled={json === '{}'} title="Start over with an empty query">Clear</Button>
            <QueryStatus result={result} />
            {changed && !running && <span className="text-xs text-muted-foreground">The query changed: run it to update</span>}
            {result.status !== 'idle' && <PreAggregationBadge compiled={lastRun} />}
            {result.status !== 'idle' && <CubeNotes compiled={lastRun} />}
            <div className="ml-auto flex items-center gap-1">
              <Toggle size="sm" className="h-8 gap-1 px-2 text-xs" pressed={showSql} onPressedChange={setShowSql} disabled={empty}>
                <CodeIcon className="size-3.5" /> Show SQL
              </Toggle>
              <Button
                size="sm"
                variant="ghost"
                disabled={!current}
                onClick={() => {
                  if (!current) return
                  // The filter values come along as the console tab's parameter values.
                  openInConsole(wsId, current.sql, current.params)
                  void navigate({ to: '/w/$ws/sql', params: { ws: String(wsId) } })
                }}
              >
                <TerminalSquareIcon /> Open in SQL console
              </Button>
              <ExportMenu wsId={wsId} sql={current?.sql ?? ''} params={current?.params} filename="explore" size="sm" />
              {canEdit && <AddToNotebook wsId={wsId} json={json} disabled={empty} />}
            </div>
          </div>
          {showSql && !empty && (
            <div className="mt-2">
              {preview.error ? (
                <Alert variant="destructive" className="px-3 py-2">
                  <AlertCircleIcon />
                  <AlertDescription className="font-mono text-xs whitespace-pre-wrap">{preview.error.message}</AlertDescription>
                </Alert>
              ) : current ? (
                <>
                  <pre className="max-h-64 overflow-auto rounded-md border bg-muted/40 p-2 font-mono text-xs whitespace-pre-wrap">{current.sql}</pre>
                  {Object.keys(current.params).length > 0 && (
                    <div className="mt-1 text-[11px] text-muted-foreground">
                      Parameters (bound, never written into the SQL):{' '}
                      {Object.entries(current.params).map(([k, v]) => <span key={k} className="mr-2 font-mono">{k} = {JSON.stringify(v)}</span>)}
                    </div>
                  )}
                </>
              ) : (
                <div className="flex items-center gap-1.5 text-xs text-muted-foreground"><Spinner className="size-3" /> Compiling…</div>
              )}
            </div>
          )}
        </div>
        <div className="min-h-0 flex-1 overflow-auto px-4 py-3">
          {result.status === 'error' ? (
            <Alert variant="destructive" className="px-3">
              <AlertCircleIcon />
              <AlertDescription className="min-w-0 font-mono text-xs break-words whitespace-pre-wrap">{result.error}</AlertDescription>
            </Alert>
          ) : result.columns.length ? (
            <>
              <div className="mb-2 flex items-center gap-2">
                <ToggleGroup type="single" variant="outline" size="sm" value={view} onValueChange={(v) => v && setView(v as 'table' | 'chart')}>
                  {([['table', TableIcon], ['chart', BarChart3Icon]] as const).map(([v, Icon]) => (
                    <ToggleGroupItem key={v} value={v} className="h-6 gap-1 px-2 text-xs font-normal capitalize data-[state=on]:font-medium">
                      <Icon className="size-3.5" /> {v}
                    </ToggleGroupItem>
                  ))}
                </ToggleGroup>
                {view === 'chart' && (
                  <>
                    <ChartTypePicker value={chart.type} onChange={(type) => setChart((c) => ({ ...c, type }))} />
                    <ChartLabelsButton effective={effective} onChange={(p) => setChart((c) => ({ ...c, ...p }))} />
                  </>
                )}
              </div>
              {view === 'table' ? (
                <ResultGrid columns={result.columns} types={result.types} rows={result.rows} maxHeight={10_000} labels={labels} />
              ) : (
                <>
                  <div className="mb-3 grid grid-cols-[1fr_2fr] gap-2">
                    <ChartAxes effective={effective} columns={result.columns} onChange={(p) => setChart((c) => ({ ...c, ...p }))} />
                  </div>
                  <ResultChart effective={effective} columns={result.columns} types={result.types} rows={result.rows} empty="Pick at least one value column" />
                </>
              )}
            </>
          ) : (
            <div className="grid h-40 place-items-center text-sm text-muted-foreground">
              {running ? 'Running…' : empty ? (mode === 'shelves' ? 'Drag a measure or a dimension onto the shelves (or press Enter on one), then run.' : 'Pick a measure or a dimension on the left, then run.') : 'Press Run to see the result.'}
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

function AddToNotebook({ wsId, json, disabled }: { wsId: number; json: string; disabled: boolean }) {
  const { data } = useQuery(notebooksQuery(wsId))
  const notebooks = data?.notebooks ?? []
  const qc = useQueryClient()
  const navigate = useNavigate()
  const add = useMutation({
    mutationFn: async (notebookId: number | null) => {
      const id = notebookId ?? (await api.createNotebook(wsId)).id
      await api.addCell(wsId, id, 'cube', undefined, json)
      return id
    },
    onSuccess: (id) => {
      void qc.invalidateQueries({ queryKey: ['notebooks', wsId] })
      void qc.invalidateQueries({ queryKey: ['notebook', wsId, id] })
      toast.success('Added to notebook', { action: { label: 'Open', onClick: () => void navigate({ to: '/w/$ws/n/$notebook', params: { ws: String(wsId), notebook: String(id) } }) } })
    },
    onError: (e) => toast.error(e.message),
  })
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size="sm" variant="ghost" disabled={disabled || add.isPending}><FileTextIcon /> Add to notebook</Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-60">
        <DropdownMenuItem onSelect={() => add.mutate(null)}><FilePlusIcon /> New notebook</DropdownMenuItem>
        {notebooks.length > 0 && <DropdownMenuSeparator />}
        {notebooks.length > 0 && <DropdownMenuLabel>Add as a cube cell to</DropdownMenuLabel>}
        {notebooks.map((nb) => (
          <DropdownMenuItem key={nb.id} onSelect={() => add.mutate(nb.id)}><FileTextIcon /> <span className="truncate">{nb.title}</span></DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
