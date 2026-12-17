import { useState } from 'react'
import { PlayIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Field, FieldLabel } from '@/components/ui/field'
import { ChartAnnotationsButton, ChartAxes, ChartLabelsButton, ChartTypePicker, ResultChart } from '@/components/chart-builder'
import { useEffectiveChart } from '@/lib/use-effective-chart'
import { cellKey, useQueryResult } from '@/lib/query-runner'
import { runCell } from '@/lib/cube'
import type { Cell, ChartConfig } from '@/lib/api'
import { CellShell } from './cell-shell'
import { cellLabel, defaultLabel, useNotebook } from './context'
import { useCellSave, useServerCell } from './use-cell-save'

/** Visualizes another SQL or cube cell's result. Config: source cell, chart type, x column, y columns. */
export function ChartCell({ cell, onMove, onDelete }: { cell: Cell; onMove: (d: -1 | 1) => void; onDelete: () => void }) {
  const { wsId, notebookId, cells, canEdit, params } = useNotebook()
  const [cfg, setCfg] = useState<ChartConfig>(cell.config as ChartConfig)
  const { save, sync } = useCellSave(wsId, notebookId, cell.id)
  useServerCell(cell, sync, (c) => setCfg(c.config as ChartConfig))
  const sqlCells = cells.filter((c) => c.kind === 'sql' || c.kind === 'cube')
  const source = sqlCells.find((c) => c.id === cfg.sourceCellId)
  const result = useQueryResult(source ? cellKey(source.id) : undefined)

  const update = (patch: Partial<ChartConfig>) => {
    const next = { ...cfg, ...patch }
    setCfg(next)
    save({ config: next }, true)
  }

  const columns = result.columns
  const effective = useEffectiveChart(cfg, columns, result.types)

  return (
    <CellShell
      accent="chart"
      canEdit={canEdit}
      onMove={onMove}
      onDelete={onDelete}
      cellId={cell.id}
      name={cell.name}
      fallback={defaultLabel(cell, cells)}
      onRename={(name) => save({ name }, true)}
      toolbar={
        <div className="flex items-center gap-1">
          <ChartLabelsButton effective={effective} onChange={update} disabled={!canEdit} />
          <ChartAnnotationsButton effective={effective} onChange={update} disabled={!canEdit} />
          <ChartTypePicker value={cfg.type} onChange={(type) => update({ type })} disabled={!canEdit} />
        </div>
      }
    >
      <div className="mb-3 grid grid-cols-[1.2fr_1fr_2fr] gap-2">
        <Field className="gap-1">
          <FieldLabel htmlFor={`chart-${cell.id}-source`}>Source</FieldLabel>
          <Select value={cfg.sourceCellId ? String(cfg.sourceCellId) : ''} onValueChange={(v) => update({ sourceCellId: Number(v), x: undefined, y: [] })} disabled={!canEdit}>
            <SelectTrigger id={`chart-${cell.id}-source`} className="w-full"><SelectValue placeholder="Pick a SQL or cube cell" /></SelectTrigger>
            <SelectContent>
              {sqlCells.map((c) => (
                <SelectItem key={c.id} value={String(c.id)}>{cellLabel(c, cells)}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <ChartAxes effective={effective} columns={columns} onChange={update} disabled={!canEdit} />
      </div>

      <ResultChart
        effective={effective}
        columns={result.columns}
        types={result.types}
        rows={result.rows}
        empty={
          !source ? (
            'Pick a SQL or cube cell to visualize'
          ) : result.status === 'running' ? (
            'Running…'
          ) : result.rows.length ? (
            'Pick at least one value column'
          ) : (
            <Button size="xs" variant="outline" onClick={() => void runCell(wsId, source, params)}>
              <PlayIcon className="size-3" /> Run {cellLabel(source, cells)}
            </Button>
          )
        }
      />
    </CellShell>
  )
}
