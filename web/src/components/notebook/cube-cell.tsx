import { useCallback, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { AlertCircleIcon, CodeIcon, PlayIcon, SquareIcon } from 'lucide-react'
import type { Cell, CubeQuery } from '@/lib/api'
import { cubesQuery } from '@/lib/queries'
import { cancelQuery, cellKey, useQueryResult } from '@/lib/query-runner'
import { cubeQueryJson, isEmptyQuery, parseCubeQuery, runCubeQuery, useBuilderMode, useCompiled } from '@/lib/cube'
import { QueryBuilder } from '@/components/cube/query-builder'
import { BuilderModeToggle, CompactShelves } from '@/components/cube/query-shelves'
import { CubeNotes, PreAggregationBadge } from '@/components/cube/pre-aggregation-badge'
import { ResultGrid } from '@/components/result-grid'
import { QueryStatus } from '@/components/query-status'
import { ExportMenu } from '@/components/export-menu'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Toggle } from '@/components/ui/toggle'
import { CellShell } from './cell-shell'
import { defaultLabel, useNotebook } from './context'
import { useCellSave, useServerCell } from './use-cell-save'

/**
 * A cube query: picked members, filters and sort, kept as JSON in the cell. Running compiles it and runs
 * the SQL under the cell's key, as a SQL cell does, so charts can plot it.
 */
export function CubeCell({ cell, onMove, onDelete }: { cell: Cell; onMove: (d: -1 | 1) => void; onDelete: () => void }) {
  const { wsId, notebookId, cells, canEdit } = useNotebook()
  const { data: cubes = [] } = useQuery(cubesQuery(wsId))
  const [query, setQuery] = useState<CubeQuery>(() => parseCubeQuery(cell.content))
  const json = useMemo(() => cubeQueryJson(query), [query])
  const { save, sync } = useCellSave(wsId, notebookId, cell.id)
  useServerCell(cell, sync, (c) => setQuery(parseCubeQuery(c.content)))
  const key = cellKey(cell.id)
  const result = useQueryResult(key)
  const compiled = useCompiled(key)
  const running = result.status === 'running'
  const empty = isEmptyQuery(query)
  const [showSql, setShowSql] = useState(false)
  const [mode, setMode] = useBuilderMode()

  const change = (q: CubeQuery) => {
    setQuery(q)
    save({ content: cubeQueryJson(q) })
  }
  const run = useCallback(() => {
    if (empty) return
    save({ content: json }, true)
    void runCubeQuery(wsId, key, json, { cellId: cell.id, warn: true })
  }, [empty, save, json, wsId, key, cell.id])

  return (
    <CellShell
      accent="cube"
      canEdit={canEdit}
      onMove={onMove}
      onDelete={onDelete}
      cellId={cell.id}
      name={cell.name}
      fallback={defaultLabel(cell, cells)}
      onRename={(name) => save({ name }, true)}
      label={
        <>
          <QueryStatus result={result} />
          {result.status !== 'idle' && <PreAggregationBadge compiled={compiled} />}
          {result.status !== 'idle' && <CubeNotes compiled={compiled} />}
        </>
      }
      toolbar={
        <div className="flex items-center gap-1">
          {canEdit && cubes.length > 0 && <BuilderModeToggle mode={mode} onChange={setMode} />}
          <Toggle size="sm" className="h-6 min-w-0 gap-1 px-2 text-xs" pressed={showSql} onPressedChange={setShowSql} disabled={!compiled}>
            <CodeIcon className="size-3" /> SQL
          </Toggle>
          <ExportMenu wsId={wsId} sql={compiled?.sql ?? ''} params={compiled?.params} filename={cell.name ?? `cell-${cell.id}`} />
          {running ? (
            <Button size="xs" variant="outline" onClick={() => void cancelQuery(wsId, key)}><SquareIcon className="size-3" /> Stop</Button>
          ) : (
            <Button size="xs" variant="run" onClick={run} disabled={empty}><PlayIcon className="size-3" /> Run</Button>
          )}
        </div>
      }
    >
      {cubes.length === 0 ? (
        <div className="py-2 text-xs text-muted-foreground">
          No cubes in this workspace yet.{' '}
          <Link to="/w/$ws/cubes" params={{ ws: String(wsId) }} className="underline underline-offset-2">Semantic models</Link>
        </div>
      ) : (
        mode === 'shelves'
          ? <CompactShelves cubes={cubes} value={query} onChange={change} disabled={!canEdit} />
          : <QueryBuilder cubes={cubes} value={query} onChange={change} disabled={!canEdit} />
      )}
      {showSql && compiled && (
        <pre className="mt-2 max-h-56 overflow-auto rounded-md border bg-muted/40 p-2 font-mono text-[11.5px] whitespace-pre-wrap">{compiled.sql}</pre>
      )}
      {result.status === 'error' && (
        <Alert variant="destructive" className="mt-2 px-3 py-2.5">
          <AlertCircleIcon />
          <AlertDescription className="min-w-0 font-mono text-xs break-words whitespace-pre-wrap">{result.error}</AlertDescription>
        </Alert>
      )}
      {result.columns.length > 0 && result.status !== 'error' && (
        <div className="mt-2">
          <ResultGrid columns={result.columns} types={result.types} rows={result.rows} labels={Object.fromEntries((compiled?.columns ?? []).map((c) => [c.key, c.title]))} />
        </div>
      )}
    </CellShell>
  )
}
