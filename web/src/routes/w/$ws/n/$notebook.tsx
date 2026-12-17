import { Link, createFileRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Fragment, useEffect, useMemo, useRef, useState } from 'react'
import { HistoryIcon, MoreHorizontalIcon, PlayIcon, PresentationIcon, SparklesIcon, Trash2Icon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type Cell, type CellKind, type Notebook } from '@/lib/api'
import { llmKeysQuery, notebookQuery, tablesQuery } from '@/lib/queries'
import { paramNames } from '@/lib/query-runner'
import { isRunnable, runCell, showCached } from '@/lib/cube'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter,
  AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader } from '@/components/ui/empty'
import { Spinner } from '@/components/ui/spinner'
import { Toggle } from '@/components/ui/toggle'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { NotebookContext } from '@/components/notebook/context'
import { SqlCell } from '@/components/notebook/sql-cell'
import { ChartCell } from '@/components/notebook/chart-cell'
import { CubeCell } from '@/components/notebook/cube-cell'
import { MarkdownCell } from '@/components/notebook/markdown-cell'
import { AddCell } from '@/components/notebook/add-cell'
import { ParamsBar } from '@/components/notebook/params-bar'
import { HistoryDialog } from '@/components/notebook/history-dialog'
import { AssistantPanel } from '@/components/assistant/assistant-panel'

/** cell: a cell to scroll to and point out (a search hit). */
type Search = { cell?: number }

export const Route = createFileRoute('/w/$ws/n/$notebook')({
  validateSearch: (s: Record<string, unknown>): Search => (typeof s.cell === 'number' ? { cell: s.cell } : {}),
  loader: ({ context, params }) =>
    context.queryClient.ensureQueryData(notebookQuery(Number(params.ws), Number(params.notebook))),
  component: NotebookPage,
})

function NotebookPage() {
  const { workspace } = Route.useRouteContext()
  const routeParams = Route.useParams()
  const wsId = workspace.id
  const notebookId = Number(routeParams.notebook)
  const qk = notebookQuery(wsId, notebookId).queryKey
  const { data: nb } = useQuery(notebookQuery(wsId, notebookId))
  const { data: tables = [] } = useQuery(tablesQuery(wsId))
  const qc = useQueryClient()
  const navigate = useNavigate()
  const canEdit = workspace.role !== 'viewer'
  const [assistantOpen, setAssistant] = useState(() => localStorage.getItem('wb.assistant.open') === '1')
  // The assistant needs one of the user's own provider keys: without any, it's hidden rather than shown unusable.
  const { data: llmKeys } = useQuery(llmKeysQuery)
  const hasKeys = !!llmKeys?.length
  const assistant = hasKeys && assistantOpen
  // Local copy: viewers may try values without saving; editors' changes are saved by ParamsBar.
  const [historyOpen, setHistoryOpen] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  // Bumped after a restore: cells keep their text in local state, so they're remounted to show it.
  const [version, setVersion] = useState(0)
  const [paramValues, setParamValues] = useState<Record<string, string> | null>(null)
  const params = useMemo(() => paramValues ?? nb?.params ?? {}, [paramValues, nb?.params])
  // Opening the notebook shows each cell's kept result from its last run, if the data hasn't changed since.
  const shownCached = useRef<number | null>(null)
  useEffect(() => {
    if (!nb || shownCached.current === notebookId) return
    shownCached.current = notebookId
    void showCached(wsId, nb.cells, params)
  }, [nb, notebookId, wsId, params])
  // A search hit opened this cell: bring it into view and point it out for a moment.
  const { cell: focusCell } = Route.useSearch()
  const loaded = !!nb
  useEffect(() => {
    const el = loaded && focusCell != null ? document.getElementById(`cell-${focusCell}`) : null
    if (!el) return
    el.scrollIntoView({ block: 'center' })
    el.dataset.pointedOut = ''
    const t = setTimeout(() => delete el.dataset.pointedOut, 2500)
    return () => {
      clearTimeout(t)
      delete el.dataset.pointedOut
    }
  }, [loaded, focusCell])
  const toggleAssistant = (open: boolean) => {
    setAssistant(open)
    localStorage.setItem('wb.assistant.open', open ? '1' : '0')
  }

  const setCells = (fn: (cells: Cell[]) => Cell[]) =>
    qc.setQueryData<Notebook>(qk, (old) => (old ? { ...old, cells: fn(old.cells) } : old))

  const addCell = useMutation({
    mutationFn: ({ kind, position }: { kind: CellKind; position: number }) => {
      const firstSql = nb?.cells.find(isSource)
      const config = kind === 'chart' ? { type: 'bar', sourceCellId: lastSqlBefore(nb!.cells, position)?.id ?? firstSql?.id } : undefined
      return api.addCell(wsId, notebookId, kind, position, '', config)
    },
    // Refetch so positions match the server's renumbering.
    onSuccess: () => qc.invalidateQueries({ queryKey: qk }),
    onError: (e) => toast.error((e as Error).message),
  })

  const deleteCell = useMutation({
    mutationFn: (cellId: number) => api.deleteCell(wsId, notebookId, cellId),
    onMutate: (cellId) => setCells((cells) => cells.filter((c) => c.id !== cellId)),
    onError: (e) => {
      toast.error((e as Error).message)
      void qc.invalidateQueries({ queryKey: qk })
    },
  })

  const move = (cellId: number, dir: -1 | 1) => {
    if (!nb) return
    const ids = nb.cells.map((c) => c.id)
    const i = ids.indexOf(cellId)
    const j = i + dir
    if (j < 0 || j >= ids.length) return
    ;[ids[i], ids[j]] = [ids[j], ids[i]]
    setCells((cells) => ids.map((id) => cells.find((c) => c.id === id)!))
    api.reorderCells(wsId, notebookId, ids).catch((e) => {
      toast.error((e as Error).message)
      void qc.invalidateQueries({ queryKey: qk })
    })
  }

  const runAll = async () => {
    for (const c of nb?.cells ?? []) {
      if (isRunnable(c)) await runCell(wsId, c, params)
    }
  }

  const deleteNotebook = useMutation({
    mutationFn: () => api.deleteNotebook(wsId, notebookId),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ['notebooks', wsId] })
      void navigate({ to: '/w/$ws', params: { ws: String(wsId) } })
    },
    onError: (e) => toast.error((e as Error).message),
  })

  if (!nb) return null
  const insert = (position: number) => (kind: CellKind) => addCell.mutate({ kind, position })

  return (
    <NotebookContext.Provider value={{ wsId, notebookId, cells: nb.cells, tables, canEdit, params }}>
      <div className={assistant ? 'pr-[400px]' : undefined}>
      <div className="sticky top-0 z-20 flex h-12 items-center gap-2 border-b bg-background/85 px-8 backdrop-blur">
        <Title key={nb.title} wsId={wsId} nb={nb} canEdit={canEdit} />
        <div className="ml-auto flex items-center gap-1">
          <Button size="sm" variant="outline" onClick={() => void runAll()}>
            <PlayIcon className="size-3.5" /> Run all
          </Button>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button size="sm" variant="ghost" asChild>
                <Link to="/w/$ws/r/$notebook" params={{ ws: String(wsId), notebook: String(notebookId) }}>
                  <PresentationIcon className="size-3.5" /> Report
                </Link>
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">Charts and notes without the SQL</TooltipContent>
          </Tooltip>
          {hasKeys && (
            <Toggle size="sm" variant="outline" className="gap-1.5 px-2.5" pressed={assistant} onPressedChange={toggleAssistant}>
              <SparklesIcon className="size-3.5" /> Assistant
            </Toggle>
          )}
          {canEdit && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label="Notebook actions"><MoreHorizontalIcon /></Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setHistoryOpen(true)}>
                  <HistoryIcon /> History
                </DropdownMenuItem>
                <DropdownMenuItem variant="destructive" onSelect={() => setConfirmDelete(true)}>
                  <Trash2Icon /> Delete notebook
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      </div>

      <div className="mx-auto max-w-5xl px-8 py-6">
        <ParamsBar
          wsId={wsId}
          notebookId={notebookId}
          names={[...new Set(nb.cells.filter((c) => c.kind === 'sql').flatMap((c) => paramNames(c.content)))]}
          values={params}
          canEdit={canEdit}
          onChange={setParamValues}
        />
        {canEdit && nb.cells.length > 0 && <AddCell onAdd={insert(0)} />}
        {nb.cells.map((cell, i) => (
          <Fragment key={`${cell.id}:${version}`}>
            <div
              id={`cell-${cell.id}`}
              className="scroll-mt-16 rounded-lg transition-shadow duration-500 data-pointed-out:ring-2 data-pointed-out:ring-primary/60 data-pointed-out:ring-offset-4 data-pointed-out:ring-offset-background"
            >
              <CellView cell={cell} onMove={(d) => move(cell.id, d)} onDelete={() => deleteCell.mutate(cell.id)} />
            </div>
            {canEdit && <AddCell onAdd={insert(i + 1)} persistent={i === nb.cells.length - 1} />}
          </Fragment>
        ))}
        {nb.cells.length === 0 && (
          <Empty className="gap-2 border p-10 md:p-10">
            <EmptyHeader>
              <EmptyDescription>An empty notebook. Start with a query, a chart or a note.</EmptyDescription>
            </EmptyHeader>
            {canEdit && <EmptyContent><AddCell onAdd={insert(0)} persistent /></EmptyContent>}
          </Empty>
        )}
      </div>
      </div>
      <AlertDialog open={confirmDelete} onOpenChange={setConfirmDelete}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {nb.title}?</AlertDialogTitle>
            <AlertDialogDescription>Its queries, charts and notes go with it. This can't be undone.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleteNotebook.isPending}
              onClick={(e) => {
                // Stays open until the notebook is gone; success navigates away.
                e.preventDefault()
                deleteNotebook.mutate()
              }}
            >
              {deleteNotebook.isPending && <Spinner />} Delete notebook
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <HistoryDialog wsId={wsId} notebookId={notebookId} open={historyOpen} onOpenChange={setHistoryOpen} canEdit={canEdit} onRestored={() => setVersion((v) => v + 1)} />
      {assistant && (
        <AssistantPanel
          wsId={wsId}
          notebookId={notebookId}
          canEdit={canEdit}
          onClose={() => toggleAssistant(false)}
          onAdded={() => void qc.invalidateQueries({ queryKey: qk })}
        />
      )}
    </NotebookContext.Provider>
  )
}

/** A cell a chart can plot: SQL or a cube query. */
const isSource = (c: Cell) => c.kind === 'sql' || c.kind === 'cube'

function lastSqlBefore(cells: Cell[], position: number) {
  return cells.slice(0, position).reverse().find(isSource)
}

function CellView({ cell, onMove, onDelete }: { cell: Cell; onMove: (d: -1 | 1) => void; onDelete: () => void }) {
  switch (cell.kind) {
    case 'sql':
      return <SqlCell cell={cell} onMove={onMove} onDelete={onDelete} />
    case 'cube':
      return <CubeCell cell={cell} onMove={onMove} onDelete={onDelete} />
    case 'chart':
      return <ChartCell cell={cell} onMove={onMove} onDelete={onDelete} />
    case 'markdown':
      return <MarkdownCell cell={cell} onMove={onMove} onDelete={onDelete} />
    default:
      return null
  }
}

function Title({ wsId, nb, canEdit }: { wsId: number; nb: Notebook; canEdit: boolean }) {
  const [title, setTitle] = useState(nb.title)
  const qc = useQueryClient()
  const commit = async () => {
    const t = title.trim()
    if (!t || t === nb.title) return setTitle(nb.title)
    await api.renameNotebook(wsId, nb.id, t)
    void qc.invalidateQueries({ queryKey: ['notebooks', wsId] })
    void qc.invalidateQueries({ queryKey: ['notebook', wsId, nb.id] })
  }
  return (
    <input
      value={title}
      readOnly={!canEdit}
      onChange={(e) => setTitle(e.target.value)}
      onBlur={() => void commit()}
      onKeyDown={(e) => e.key === 'Enter' && e.currentTarget.blur()}
      className="min-w-0 flex-1 truncate rounded-md bg-transparent px-1 py-0.5 text-[15px] font-semibold outline-none hover:bg-accent/60 focus:bg-accent/60"
      aria-label="Notebook title"
    />
  )
}
