import { useCallback, useMemo, useState } from 'react'
import { AlertCircleIcon, CornerLeftUpIcon, PlayIcon, SquareIcon, TriangleAlertIcon, UploadIcon, WorkflowIcon } from 'lucide-react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { SaveAnalysisDialog } from '@/components/save-analysis-dialog'
import { api } from '@/lib/api'
import { analysesQuery, cellDependenciesQuery, invalidateCatalog } from '@/lib/queries'
import { normalizeSql } from '@/lib/sql'
import { Button } from '@/components/ui/button'
import { SqlEditor } from '@/components/sql-editor'
import { ResultGrid } from '@/components/result-grid'
import { cancelQuery, cellKey, getResult, runQuery, useQueryResult } from '@/lib/query-runner'
import type { Cell } from '@/lib/api'
import { QueryStatus } from '@/components/query-status'
import { ExportMenu } from '@/components/export-menu'
import { warnIfLarge } from '@/lib/cost-guard'
import { CellShell } from './cell-shell'
import { cellLabel, defaultLabel, readableName, useNotebook } from './context'
import { useCellSave, useServerCell } from './use-cell-save'

export function SqlCell({ cell, onMove, onDelete }: { cell: Cell; onMove: (d: -1 | 1) => void; onDelete: () => void }) {
  const { wsId, notebookId, tables, cells, canEdit, params } = useNotebook()
  const [sql, setSql] = useState(cell.content)
  const { save, sync } = useCellSave(wsId, notebookId, cell.id)
  useServerCell(cell, sync, (c) => setSql(c.content))
  const key = cellKey(cell.id)
  const result = useQueryResult(key)
  const running = result.status === 'running'

  const [publishing, setPublishing] = useState(false)
  const qc = useQueryClient()
  const { data: analyses = [] } = useQuery(analysesQuery(wsId))
  const analysis = analyses.find((a) => a.id === cell.analysisId)
  const stale = analysis && normalizeSql(analysis.sql) !== normalizeSql(sql)

  // The SQL cells above, which this one can read by name (FROM revenue_by_region), and what it reads.
  const { data: dependencies } = useQuery(cellDependenciesQuery(wsId, notebookId, cells))
  const deps = dependencies?.find((d) => d.cellId === cell.id)
  const readsCells = !!deps?.reads.length
  // A table wins over a cell of the same name, so such a cell isn't offered: its name reads the table.
  const above = useMemo(() => {
    const taken = new Set(tables.map((t) => t.name.toLowerCase()))
    for (const d of dependencies ?? []) for (const c of d.conflicts) taken.add(c.name)
    const out: Record<string, string[]> = {}
    for (const c of cells) {
      if (c.id === cell.id) break
      const name = readableName(c)
      if (name && !taken.has(name.toLowerCase())) out[name] = getResult(cellKey(c.id)).columns
    }
    return out
  }, [cells, cell.id, tables, dependencies])
  const publish = useMutation({
    mutationFn: () => api.updateAnalysis(wsId, analysis!.id, { sql, cellId: cell.id }),
    onSuccess: (a) => {
      invalidateCatalog(qc, wsId)
      if (a.warnings.length) toast.warning(`Updated ${a.name}`, { description: a.warnings.join('\n'), duration: 12_000 })
      else toast.success(`Updated ${a.name}`)
    },
    onError: (e) => toast.error((e as Error).message, { duration: 10_000 }),
  })

  const run = useCallback(() => {
    if (!sql.trim()) return
    save({ content: sql }, true)
    void runQuery(wsId, key, sql, { cellId: cell.id, params })
    void warnIfLarge(wsId, key, sql, params, cell.id)
  }, [sql, save, wsId, key, cell.id, params])

  return (
    <CellShell
      accent="sql"
      canEdit={canEdit}
      onMove={onMove}
      onDelete={onDelete}
      cellId={cell.id}
      name={cell.name}
      fallback={defaultLabel(cell, cells)}
      onRename={(name) => save({ name }, true)}
      label={
        <>
          {analysis && (
            <Link to="/w/$ws/t/$table" params={{ ws: String(wsId), table: analysis.name }} title="Open the analysis">
              <Badge variant="run" className="font-mono">→ {analysis.name} · {analysis.materialization}</Badge>
            </Link>
          )}
          {deps?.reads.map((r) => {
            const src = cells.find((c) => c.id === r.cellId)
            return (
              <Badge key={r.cellId} asChild variant="outline" className="font-mono">
                <a href={`#cell-${r.cellId}`} title={`Reads ${src ? cellLabel(src, cells) : `cell ${r.cellId}`}, above`}>
                  <CornerLeftUpIcon className="size-3" />{r.name}
                </a>
              </Badge>
            )
          })}
          {deps?.error && <Badge variant="destructive" title={deps.error}>Can't read a cell</Badge>}
          {!!deps?.warnings.length && (
            <Badge variant="outline" className="border-amber-500/50 text-amber-600 dark:text-amber-400" title={deps.warnings.join('\n')}>
              <TriangleAlertIcon className="size-3" />Reads a table, not a cell
            </Badge>
          )}
          {deps?.conflicts.map((c) => (
            <Badge
              key={c.name}
              variant="outline"
              className="border-amber-500/50 text-amber-600 dark:text-amber-400"
              title={`A ${c.kind} is named ${c.name} too, so cells below read the ${c.kind} by that name${c.readBy.length ? ` (cells ${c.readBy.join(', ')} do)` : ''}. Rename the cell to read it.`}
            >
              <TriangleAlertIcon className="size-3" />Named like a {c.kind}
            </Badge>
          ))}
          <QueryStatus result={result} />
        </>
      }
      toolbar={
        <div className="flex items-center gap-1">
          {canEdit && !analysis && (
            <Button
              size="xs"
              variant="ghost"
              onClick={() => setPublishing(true)}
              disabled={!sql.trim() || readsCells}
              title={readsCells ? 'It reads other cells, which an analysis can\'t: put them in its WITH first' : 'Save as a named analysis other queries can use'}
            >
              <WorkflowIcon className="size-3" /> Save as analysis
            </Button>
          )}
          {canEdit && stale && (
            <Button
              size="xs"
              variant="outline"
              onClick={() => publish.mutate()}
              disabled={publish.isPending || readsCells}
              title={readsCells ? 'It reads other cells, which an analysis can\'t: put them in its WITH first' : "The cell's SQL differs from the saved analysis"}
            >
              <UploadIcon className="size-3" /> Update {analysis!.name}
            </Button>
          )}
          <ExportMenu wsId={wsId} sql={sql} params={params} cellId={cell.id} filename={analysis?.name ?? cell.name ?? `cell-${cell.id}`} />
          {running ? (
          <Button size="xs" variant="outline" onClick={() => void cancelQuery(wsId, key)}>
            <SquareIcon className="size-3" /> Stop
          </Button>
        ) : (
          <Button size="xs" variant="run" onClick={run} disabled={!sql.trim()}>
            <PlayIcon className="size-3" /> Run
          </Button>
        )}
        </div>
      }
    >
      <div className="-mx-1">
        <SqlEditor
          value={sql}
          tables={tables}
          cells={above}
          wsId={wsId}
          cellId={cell.id}
          onRun={run}
          readOnly={!canEdit}
          autoFocus={!cell.content}
          onChange={(v) => {
            setSql(v)
            save({ content: v })
          }}
        />
      </div>
      <SaveAnalysisDialog wsId={wsId} sql={sql} cellId={cell.id} open={publishing} onOpenChange={setPublishing} />
      {result.status === 'error' && (
        <Alert variant="destructive" className="mt-2 px-3 py-2.5">
          <AlertCircleIcon />
          <AlertDescription className="min-w-0 font-mono text-xs break-words whitespace-pre-wrap">{result.error}</AlertDescription>
        </Alert>
      )}
      {result.columns.length > 0 && result.status !== 'error' && (
        <div className="mt-2">
          <ResultGrid columns={result.columns} types={result.types} rows={result.rows} />
        </div>
      )}
    </CellShell>
  )
}
