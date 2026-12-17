import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertCircleIcon, BarChart3Icon, VariableIcon, FileTextIcon, HistoryIcon, PlayIcon, PlusIcon, SquareIcon, TableIcon, WorkflowIcon, XIcon,
} from 'lucide-react'
import { toast } from 'sonner'
import { api, type ChartConfig } from '@/lib/api'
import { notebooksQuery, tablesQuery } from '@/lib/queries'
import { cancelQuery, paramNames, runQuery, useQueryResult } from '@/lib/query-runner'
import { type ConsoleTab, consoleActions, useConsole } from '@/lib/console-store'
import { SqlEditor } from '@/components/sql-editor'
import { ResultGrid } from '@/components/result-grid'
import { QueryStatus } from '@/components/query-status'
import { ExportMenu } from '@/components/export-menu'
import { warnIfLarge } from '@/lib/cost-guard'
import { ChartAxes, ChartLabelsButton, ChartTypePicker, ResultChart } from '@/components/chart-builder'
import { useEffectiveChart } from '@/lib/use-effective-chart'
import { SaveAnalysisDialog } from '@/components/save-analysis-dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Kbd } from '@/components/ui/kbd'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Toggle } from '@/components/ui/toggle'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { ago, cn, formatCount, formatDuration } from '@/lib/utils'
import { shortcut } from '@/lib/keys'

export const Route = createFileRoute('/w/$ws/sql')({ component: SqlConsole })

function SqlConsole() {
  const { workspace } = Route.useRouteContext()
  const wsId = workspace.id
  const state = useConsole(wsId)
  const actions = consoleActions(wsId)
  const tab = state.tabs.find((t) => t.id === state.active) ?? state.tabs[0]
  const [showHistory, setShowHistory] = useState(false)

  return (
    <Tabs value={tab.id} onValueChange={actions.select} className="h-full min-h-0 gap-0">
      <div className="flex items-center gap-1 border-b px-3 pt-2">
        <TabsList variant="line" className="h-8 gap-0 p-0">
          {state.tabs.map((t) => (
            <div key={t.id} className="flex h-full items-center">
              <TabsTrigger value={t.id} className="h-full max-w-48 flex-none pr-1 pl-3 text-[13px] font-normal group-data-[orientation=horizontal]/tabs:after:bottom-0">
                <span className="truncate">{t.title}</span>
              </TabsTrigger>
              <Button variant="ghost" size="icon-xs" className="mr-1 size-5" onClick={() => actions.close(t.id)} aria-label={`Close ${t.title}`}><XIcon className="size-3" /></Button>
            </div>
          ))}
        </TabsList>
        <Button variant="ghost" size="icon-sm" onClick={() => actions.add()} aria-label="New query tab"><PlusIcon /></Button>
        <Toggle size="sm" className="mb-1 ml-auto h-6 min-w-0 gap-1 px-2 text-xs" pressed={showHistory} onPressedChange={setShowHistory}>
          <HistoryIcon className="size-3.5" /> History
        </Toggle>
      </div>
      <div className="flex min-h-0 flex-1">
        <TabsContent value={tab.id} className="flex min-h-0 min-w-0">
          <TabPane key={tab.id} wsId={wsId} tab={tab} canEdit={workspace.role !== 'viewer'} />
        </TabsContent>
        {showHistory && <HistoryPanel wsId={wsId} onPick={(sql) => actions.update(tab.id, { sql })} />}
      </div>
    </Tabs>
  )
}

function TabPane({ wsId, tab, canEdit }: { wsId: number; tab: ConsoleTab; canEdit: boolean }) {
  const actions = useMemo(() => consoleActions(wsId), [wsId])
  const { data: tables = [] } = useQuery(tablesQuery(wsId))
  const [sql, setSql] = useState(tab.sql)
  const [saving, setSaving] = useState(false)
  const key = `console:${wsId}:${tab.id}`
  const result = useQueryResult(key)
  const running = result.status === 'running'

  // "Open in SQL" can replace the tab's text from outside: adopt it while rendering (no extra effect pass).
  const [seenTabSql, setSeenTabSql] = useState(tab.sql)
  if (tab.sql !== seenTabSql) {
    setSeenTabSql(tab.sql)
    setSql(tab.sql)
  }
  // Persist edits shortly after typing stops.
  useEffect(() => {
    if (sql === tab.sql) return
    const t = setTimeout(() => actions.update(tab.id, { sql }), 400)
    return () => clearTimeout(t)
  }, [sql, tab.sql, tab.id, actions])

  // One history entry per finished run.
  const recorded = useRef<string | undefined>(undefined)
  useEffect(() => {
    if ((result.status === 'done' || result.status === 'error') && result.queryId !== recorded.current && result.sql) {
      recorded.current = result.queryId
      actions.record({ id: result.queryId, sql: result.sql, at: Date.now(), ok: result.status === 'done', rows: result.rows.length, ms: result.elapsedMs })
    }
  }, [result, actions])

  // Values for the SQL's {name:Type} placeholders: sent with the query, never written into it.
  const names = useMemo(() => paramNames(sql), [sql])
  const params = useMemo(() => {
    const all = tab.params ?? {}
    return Object.fromEntries(names.filter((n) => n in all).map((n) => [n, all[n]]))
  }, [names, tab.params])
  const setParam = (name: string, value: string) => actions.update(tab.id, { params: { ...tab.params, [name]: value } })

  const run = useCallback(() => {
    if (!sql.trim()) return
    actions.update(tab.id, { sql })
    void runQuery(wsId, key, sql, { params })
    void warnIfLarge(wsId, key, sql, params)
  }, [sql, actions, tab.id, wsId, key, params])

  const cfg = tab.chart as ChartConfig
  const effective = useEffectiveChart(cfg, result.columns, result.types)
  const setChart = (patch: Partial<ChartConfig>) => actions.update(tab.id, { chart: { ...cfg, ...patch } })

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <div className="border-b px-4 py-3">
        <SqlEditor value={sql} tables={tables} wsId={wsId} onRun={run} autoFocus onChange={setSql} />
        {names.length > 0 && (
          <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-2">
            <VariableIcon className="size-3.5 text-muted-foreground" aria-hidden />
            {names.map((n) => (
              <label key={n} className="flex items-center gap-1.5">
                <span className="font-mono text-xs text-muted-foreground">{n}</span>
                <Input
                  value={params[n] ?? ''}
                  onChange={(e) => setParam(n, e.target.value)}
                  onKeyDown={(e) => { if (e.key === 'Enter') run() }}
                  placeholder="value"
                  className="h-7 w-40 px-2 font-mono text-xs md:text-xs"
                  aria-label={`Parameter ${n}`}
                />
              </label>
            ))}
            <span className="ml-auto text-[11px] text-muted-foreground">Parameter values are sent with the query, cast to their type</span>
          </div>
        )}
        <div className="mt-2 flex items-center gap-2">
          {running ? (
            <Button size="sm" variant="outline" onClick={() => void cancelQuery(wsId, key)}><SquareIcon className="size-3" /> Stop</Button>
          ) : (
            <Button size="sm" variant="run" onClick={run} disabled={!sql.trim()}><PlayIcon className="size-3" /> Run <Kbd className="ml-1 h-auto min-w-0 bg-transparent px-0 text-[10px] font-normal text-current opacity-70">{shortcut('↵')}</Kbd></Button>
          )}
          <QueryStatus result={result} />
          <div className="ml-auto flex items-center gap-1">
            <ExportMenu wsId={wsId} sql={sql} params={params} filename={tab.title} size="sm" />
            {canEdit && <SaveToNotebook wsId={wsId} sql={sql} />}
            {canEdit && <Button size="sm" variant="ghost" onClick={() => setSaving(true)} disabled={!sql.trim()}><WorkflowIcon /> Save as analysis</Button>}
          </div>
        </div>
      </div>
      <SaveAnalysisDialog wsId={wsId} sql={sql} open={saving} onOpenChange={setSaving} onSaved={(a) => actions.update(tab.id, { title: a.name })} />
      <div className="min-h-0 flex-1 overflow-auto px-4 py-3">
        {result.status === 'error' ? (
          <Alert variant="destructive" className="px-3">
            <AlertCircleIcon />
            <AlertDescription className="min-w-0 font-mono text-xs break-words whitespace-pre-wrap">{result.error}</AlertDescription>
          </Alert>
        ) : result.columns.length ? (
          <>
            <div className="mb-2 flex items-center gap-2">
              <ToggleGroup
                type="single"
                variant="outline"
                size="sm"
                value={tab.view}
                onValueChange={(v) => v && actions.update(tab.id, { view: v as ConsoleTab['view'] })}
              >
                {([['table', TableIcon], ['chart', BarChart3Icon]] as const).map(([v, Icon]) => (
                  <ToggleGroupItem key={v} value={v} className="h-6 gap-1 px-2 text-xs font-normal capitalize data-[state=on]:font-medium">
                    <Icon className="size-3.5" /> {v}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
              {tab.view === 'chart' && (
                <>
                  <ChartTypePicker value={cfg.type} onChange={(type) => setChart({ type })} />
                  <ChartLabelsButton effective={effective} onChange={setChart} />
                </>
              )}
            </div>
            {tab.view === 'table' ? (
              <ResultGrid columns={result.columns} types={result.types} rows={result.rows} maxHeight={10_000} />
            ) : (
              <>
                <div className="mb-3 grid grid-cols-[1fr_2fr] gap-2"><ChartAxes effective={effective} columns={result.columns} onChange={setChart} /></div>
                <ResultChart effective={effective} columns={result.columns} types={result.types} rows={result.rows} empty="Pick at least one value column" />
              </>
            )}
          </>
        ) : (
          <div className="grid h-40 place-items-center text-sm text-muted-foreground">
            {running ? 'Running…' : `Write a query and press ${shortcut('↵')}. Nothing here is saved to a notebook unless you choose to.`}
          </div>
        )}
      </div>
    </div>
  )
}

function SaveToNotebook({ wsId, sql }: { wsId: number; sql: string }) {
  const { data } = useQuery(notebooksQuery(wsId))
  const notebooks = data?.notebooks ?? []
  const qc = useQueryClient()
  const navigate = useNavigate()
  const add = useMutation({
    mutationFn: async (notebookId: number | null) => {
      const id = notebookId ?? (await api.createNotebook(wsId)).id
      await api.addCell(wsId, id, 'sql', undefined, sql)
      return id
    },
    onSuccess: (id) => {
      void qc.invalidateQueries({ queryKey: ['notebooks', wsId] })
      void qc.invalidateQueries({ queryKey: ['notebook', wsId, id] })
      toast.success('Added to notebook', { action: { label: 'Open', onClick: () => void navigate({ to: '/w/$ws/n/$notebook', params: { ws: String(wsId), notebook: String(id) } }) } })
    },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size="sm" variant="ghost" disabled={!sql.trim()}><FileTextIcon /> Save to notebook</Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-60">
        <DropdownMenuItem onSelect={() => add.mutate(null)}><PlusIcon /> New notebook</DropdownMenuItem>
        {notebooks.length > 0 && <DropdownMenuSeparator />}
        {notebooks.length > 0 && <DropdownMenuLabel>Add as a cell to</DropdownMenuLabel>}
        {notebooks.map((nb) => (
          <DropdownMenuItem key={nb.id} onSelect={() => add.mutate(nb.id)}><FileTextIcon /> <span className="truncate">{nb.title}</span></DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function HistoryPanel({ wsId, onPick }: { wsId: number; onPick: (sql: string) => void }) {
  const { history } = useConsole(wsId)
  return (
    <aside className="flex w-80 shrink-0 flex-col border-l">
      <div className="flex items-center justify-between border-b px-3 py-2 text-xs font-medium text-muted-foreground">
        Recent queries (this browser)
        {history.length > 0 && <button className="hover:text-foreground" onClick={() => consoleActions(wsId).clearHistory()}>Clear</button>}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {history.map((h, i) => (
          <button key={i} onClick={() => onPick(h.sql)} className="block w-full border-b px-3 py-2 text-left hover:bg-accent">
            <pre className="line-clamp-3 font-mono text-[11.5px] whitespace-pre-wrap">{h.sql}</pre>
            <div className={cn('mt-1 text-[11px] text-muted-foreground', !h.ok && 'text-destructive')}>
              {ago(new Date(h.at).toISOString())} · {h.ok ? `${formatCount(h.rows ?? 0)} rows · ${formatDuration(h.ms ?? 0)}` : 'failed'}
            </div>
          </button>
        ))}
        {!history.length && <div className="p-3 text-xs text-muted-foreground">Queries you run show up here.</div>}
      </div>
    </aside>
  )
}
