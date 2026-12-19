import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { FileDownIcon, NotebookPenIcon, RefreshCwIcon } from 'lucide-react'
import type { Cell, ChartConfig } from '@/lib/api'
import { notebookQuery } from '@/lib/queries'
import { cellKey, paramNames, useQueryResult } from '@/lib/query-runner'
import { isRunnable, runCell, showCached } from '@/lib/cube'
import { effectiveChart } from '@/lib/use-effective-chart'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Empty, EmptyDescription, EmptyHeader } from '@/components/ui/empty'
import { ResultChart } from '@/components/chart-builder'
import { ParamsBar } from '@/components/notebook/params-bar'
import { ReportQuestions } from '@/components/assistant/report-questions'
import { cn } from '@/lib/utils'

/**
 * A notebook as a report: its notes and charts, without the SQL, and questions about its data answered from cubes. Opening it shows the results kept from the
 * last runs of the SQL (and cube) cells the charts plot, and runs those with none, with the notebook's
 * parameter values; anyone in the workspace can try other values
 * here without changing the notebook.
 */
export const Route = createFileRoute('/w/$ws/r/$notebook')({
  loader: ({ context, params }) =>
    context.queryClient.ensureQueryData(notebookQuery(Number(params.ws), Number(params.notebook))),
  component: ReportPage,
})

function ReportPage() {
  const { workspace } = Route.useRouteContext()
  const routeParams = Route.useParams()
  const wsId = workspace.id
  const notebookId = Number(routeParams.notebook)
  const { data: nb } = useQuery(notebookQuery(wsId, notebookId))
  const [values, setValues] = useState<Record<string, string> | null>(null)
  const params = useMemo(() => values ?? nb?.params ?? {}, [values, nb?.params])

  const cells = useMemo(() => nb?.cells ?? [], [nb])
  const sources = useMemo(() => {
    const ids = new Set(cells.filter((c) => c.kind === 'chart').map((c) => (c.config as ChartConfig).sourceCellId))
    return cells.filter((c) => (c.kind === 'sql' || c.kind === 'cube') && ids.has(c.id) && isRunnable(c))
  }, [cells])
  const run = useCallback(() => {
    for (const c of sources) void runCell(wsId, c, params)
  }, [sources, wsId, params])
  // Once on open (kept results first, running the rest); afterwards on request, so typing a value doesn't
  // fire queries.
  const ran = useRef(false)
  useEffect(() => {
    if (!ran.current && sources.length) {
      ran.current = true
      void showCached(wsId, sources, params, { all: true }).then((missing) => {
        for (const c of missing) void runCell(wsId, c, params)
      })
    }
  }, [sources, wsId, params])

  // The browser names the PDF after the page's title.
  const title = nb?.title
  useEffect(() => {
    if (!title) return
    let before = document.title
    const named = () => { before = document.title; document.title = title }
    const restore = () => { document.title = before }
    window.addEventListener('beforeprint', named)
    window.addEventListener('afterprint', restore)
    return () => {
      window.removeEventListener('beforeprint', named)
      window.removeEventListener('afterprint', restore)
    }
  }, [title])

  if (!nb) return null
  const shown = cells.filter((c) => c.kind === 'chart' || (c.kind === 'markdown' && c.content.trim()))
  const names = [...new Set(sources.filter((c) => c.kind === 'sql').flatMap((c) => paramNames(c.content)))]

  // Printed, a hair of side padding: flush with the printable area, the cards' right border was cut off by the
  // page's edge (which falls between pixels).
  return (
    <div className="mx-auto max-w-5xl px-8 py-6 print:max-w-none print:px-1 print:py-0">
      <div className="mb-4 flex items-center gap-2">
        <h1 className="min-w-0 flex-1 truncate text-xl font-semibold tracking-tight print:whitespace-normal">{nb.title}</h1>
        <Button size="sm" variant="outline" className="print:hidden" onClick={run} disabled={!sources.length}>
          <RefreshCwIcon className="size-3.5" /> Run
        </Button>
        <Button size="sm" variant="outline" className="print:hidden" onClick={() => window.print()} disabled={!shown.length}>
          <FileDownIcon className="size-3.5" /> Export PDF
        </Button>
        <Button size="sm" variant="ghost" className="print:hidden" asChild>
          <Link to="/w/$ws/n/$notebook" params={{ ws: String(wsId), notebook: String(notebookId) }}>
            <NotebookPenIcon className="size-3.5" /> Notebook
          </Link>
        </Button>
      </div>
      <div className="print:hidden">
        <ParamsBar wsId={wsId} notebookId={notebookId} names={names} values={params} canEdit={false} onChange={setValues} />
      </div>
      {names.length > 0 && (
        <p className="mb-4 hidden text-sm text-muted-foreground print:block">
          {names.map((n) => `${n} = ${params[n] ?? ''}`).join(' · ')}
        </p>
      )}
      {shown.length === 0 && (
        <Empty className="border p-10 md:p-10">
          <EmptyHeader>
            <EmptyDescription>Nothing to show yet: a report shows the notebook's charts and notes.</EmptyDescription>
          </EmptyHeader>
        </Empty>
      )}
      <div className="grid grid-cols-6 gap-4">
        {shown.map((c) => (
          <Fragment key={c.id}>
            {c.kind === 'markdown' ? (
              <div className="prose-notes col-span-6">
                <ReactMarkdown remarkPlugins={[remarkGfm]}>{c.content}</ReactMarkdown>
              </div>
            ) : (
              <ReportChart cell={c} cells={cells} />
            )}
          </Fragment>
        ))}
      </div>
      <ReportQuestions wsId={wsId} notebookId={notebookId} />
    </div>
  )
}

/** KPIs take a third of the row, so a few sit side by side; other charts the full width. */
function ReportChart({ cell, cells }: { cell: Cell; cells: Cell[] }) {
  const cfg = cell.config as ChartConfig
  const source = cells.find((c) => c.id === cfg.sourceCellId)
  const result = useQueryResult(source ? cellKey(source.id) : undefined)
  const effective = useMemo(() => effectiveChart(cfg, result.columns, result.types), [cfg, result.columns, result.types])
  return (
    <Card className={cn('gap-2 py-3 shadow-none print:break-inside-avoid', cfg.type === 'kpi' ? 'col-span-6 sm:col-span-2' : 'col-span-6')}>
      {cell.name && (
        <CardHeader className="px-3">
          <CardTitle className="text-sm font-medium">{cell.name}</CardTitle>
        </CardHeader>
      )}
      <CardContent className="px-3">
        <ResultChart
          effective={effective}
          columns={result.columns}
          types={result.types}
          rows={result.rows}
          empty={!source ? 'No source query' : result.status === 'error' ? <span className="text-destructive">{result.error}</span> : result.status === 'running' ? 'Running…' : 'No rows'}
        />
      </CardContent>
    </Card>
  )
}
