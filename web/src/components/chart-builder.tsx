import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { AreaChartIcon, BarChart3Icon, FlagIcon, PlusIcon, XIcon, ChartColumnBigIcon, ChartSplineIcon, Grid3x3Icon, HashIcon, LineChartIcon, PieChartIcon, ScatterChartIcon, TypeIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Card } from '@/components/ui/card'
import { Empty, EmptyDescription } from '@/components/ui/empty'
import { Field, FieldLabel, FieldLegend, FieldSet } from '@/components/ui/field'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { Chart } from '@/components/chart'
import { buildOption, displayName } from '@/lib/chart-options'
import type { ChartAnnotation, ChartConfig, ChartLabels, ChartType } from '@/lib/api'
import { cn } from '@/lib/utils'
import { useIsDark } from '@/lib/theme'
import { isTemporalType } from '@/lib/query-runner'

const TYPES: { type: ChartType; icon: typeof BarChart3Icon }[] = [
  { type: 'bar', icon: BarChart3Icon },
  { type: 'line', icon: LineChartIcon },
  { type: 'area', icon: AreaChartIcon },
  { type: 'scatter', icon: ScatterChartIcon },
  { type: 'pie', icon: PieChartIcon },
  { type: 'combo', icon: ChartSplineIcon },
  { type: 'histogram', icon: ChartColumnBigIcon },
  { type: 'heatmap', icon: Grid3x3Icon },
  { type: 'kpi', icon: HashIcon },
]

const TITLES: Record<ChartType, string> = {
  bar: 'Bar',
  line: 'Line',
  area: 'Area',
  scatter: 'Scatter',
  pie: 'Pie',
  combo: 'Bars and lines (second axis)',
  histogram: 'Histogram of one value',
  heatmap: 'Heatmap: x by a row column, coloured by a value',
  kpi: 'Single number',
}

/** What the two pickers mean for each chart type. */
const AXES: Partial<Record<ChartType, { x: string; y: string }>> = {
  pie: { x: 'Labels', y: 'Value' },
  histogram: { x: 'X axis (unused)', y: 'Value to bin' },
  heatmap: { x: 'Columns', y: 'Rows, then value' },
  kpi: { x: 'Order by', y: 'Value' },
  combo: { x: 'X axis', y: 'Bars, then lines' },
}

export function ChartTypePicker({ value, onChange, disabled }: { value?: ChartType; onChange: (t: ChartType) => void; disabled?: boolean }) {
  return (
    <ToggleGroup
      type="single"
      variant="outline"
      size="sm"
      value={value ?? 'bar'}
      onValueChange={(v) => v && onChange(v as ChartType)}
      disabled={disabled}
    >
      {TYPES.map(({ type, icon: Icon }) => (
        <Tooltip key={type}>
          <TooltipTrigger asChild>
            <ToggleGroupItem value={type} aria-label={type} className="h-6 min-w-6 px-1 text-muted-foreground data-[state=on]:text-foreground">
              <Icon className="size-3.5" />
            </ToggleGroupItem>
          </TooltipTrigger>
          <TooltipContent>{TITLES[type]}</TooltipContent>
        </Tooltip>
      ))}
    </ToggleGroup>
  )
}

/** X axis and value pickers. */
export function ChartAxes({ effective, columns, onChange, disabled }: {
  effective: ChartConfig
  columns: string[]
  onChange: (patch: Partial<ChartConfig>) => void
  disabled?: boolean
}) {
  const xId = useId()
  return (
    <>
      <Field className="gap-1">
        <FieldLabel htmlFor={xId}>{AXES[effective.type ?? 'bar']?.x ?? 'X axis'}</FieldLabel>
        <Select value={effective.x ?? ''} onValueChange={(x) => onChange({ x })} disabled={disabled || !columns.length}>
          <SelectTrigger id={xId} className="w-full"><SelectValue placeholder="—" /></SelectTrigger>
          <SelectContent>
            {columns.map((c) => <SelectItem key={c} value={c}>{c}</SelectItem>)}
          </SelectContent>
        </Select>
      </Field>
      <FieldSet className="min-w-0 gap-1">
        <FieldLegend variant="label" className="mb-0 leading-none">{AXES[effective.type ?? 'bar']?.y ?? 'Values'}</FieldLegend>
        {columns.length ? (
          // Values keep the order they were picked in: for combo and heatmap the first ones mean something else.
          <ToggleGroup
            type="multiple"
            variant="outline"
            size="sm"
            spacing={1}
            value={effective.y ?? []}
            onValueChange={(y) => onChange({ y })}
            disabled={disabled}
            className="min-h-8 w-full flex-wrap"
          >
            {columns.filter((c) => c !== effective.x || effective.type === 'kpi' || effective.type === 'histogram').map((c) => (
              <ToggleGroupItem
                key={c}
                value={c}
                className="h-6 min-w-0 px-2 font-mono text-xs font-normal text-muted-foreground shadow-none data-[state=on]:border-run/40 data-[state=on]:bg-run/10 data-[state=on]:text-foreground"
              >
                {c}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        ) : (
          <div className="flex min-h-8 items-center text-xs text-muted-foreground">Run the query to pick columns</div>
        )}
      </FieldSet>
    </>
  )
}

/**
 * Axis titles and value names, in a popover. Each input saves when it loses focus or on Enter, so a
 * notebook cell isn't saved on every keystroke.
 */
export function ChartLabelsButton({ effective, onChange, disabled }: {
  effective: ChartConfig
  onChange: (patch: ChartLabels) => void
  disabled?: boolean
}) {
  const type = effective.type ?? 'bar'
  const y = effective.y ?? []
  const axes = type !== 'pie' && type !== 'kpi'
  // Only drawn values get a name: pie and KPI draw y[0]; heatmap's y[0] is a row category, so its value
  // is y[1]; a histogram's value is its x axis.
  const named = type === 'heatmap' ? y.slice(1, 2) : type === 'histogram' ? [] : type === 'pie' || type === 'kpi' ? y.slice(0, 1) : y
  const count = [effective.xLabel, effective.yLabel].filter((v) => v?.trim()).length +
    named.filter((c) => effective.labels?.[c]?.trim()).length
  const setName = (col: string, name: string) => {
    const labels = { ...effective.labels, [col]: name }
    if (!name) delete labels[col]
    onChange({ labels: Object.keys(labels).length ? labels : undefined })
  }
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button size="xs" variant="ghost" className="h-6 text-muted-foreground" disabled={disabled || (!axes && !named.length)}>
          <TypeIcon /> Labels{count > 0 && <span className="tabular-nums text-foreground">{count}</span>}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="grid w-72 gap-3 p-3">
        {axes && (
          <>
            <LabelField label="X axis title" value={effective.xLabel} placeholder={type === 'histogram' ? displayName(effective, y[0] ?? '') : 'None'} onCommit={(v) => onChange({ xLabel: v || undefined })} />
            <LabelField label="Y axis title" value={effective.yLabel} placeholder={type === 'histogram' ? 'rows' : 'None'} onCommit={(v) => onChange({ yLabel: v || undefined })} />
          </>
        )}
        {named.map((c) => (
          <LabelField key={c} label={<>Name for <span className="font-mono">{c}</span></>} value={effective.labels?.[c]} placeholder={c} onCommit={(v) => setName(c, v)} />
        ))}
      </PopoverContent>
    </Popover>
  )
}

/** Chart types drawn against an x axis, which annotations mark. */
const ANNOTATED: ChartType[] = ['bar', 'line', 'area', 'scatter', 'combo']

/**
 * Events (dashed lines) and series breaks (solid lines that lines don't join across) at x values, in a popover.
 * Edits are kept as a draft and saved when the popover closes, so a notebook cell isn't saved on every keystroke.
 */
export function ChartAnnotationsButton({ effective, onChange, disabled }: {
  effective: ChartConfig
  onChange: (patch: { annotations?: ChartAnnotation[] }) => void
  disabled?: boolean
}) {
  const saved = effective.annotations ?? []
  const [draft, setDraft] = useState<ChartAnnotation[]>(saved)
  const usable = ANNOTATED.includes(effective.type ?? 'bar') && !!effective.x
  const set = (i: number, patch: Partial<ChartAnnotation>) => setDraft((d) => d.map((a, j) => (j === i ? { ...a, ...patch } : a)))
  const commit = () => {
    const clean = draft.map((a) => ({ x: a.x.trim(), label: a.label.trim(), kind: a.kind ?? 'event' })).filter((a) => a.x)
    if (JSON.stringify(clean) !== JSON.stringify(saved)) onChange({ annotations: clean.length ? clean : undefined })
  }
  return (
    <Popover onOpenChange={(open) => (open ? setDraft(saved) : commit())}>
      <Tooltip>
        <TooltipTrigger asChild>
          <PopoverTrigger asChild>
            <Button size="xs" variant="ghost" className="h-6 text-muted-foreground" disabled={disabled || !usable}>
              <FlagIcon /> Marks{saved.length > 0 && <span className="tabular-nums text-foreground">{saved.length}</span>}
            </Button>
          </PopoverTrigger>
        </TooltipTrigger>
        <TooltipContent>{usable ? 'Mark events and series breaks' : 'Marks need a bar, line, area, scatter or combo chart with an x axis'}</TooltipContent>
      </Tooltip>
      <PopoverContent align="start" className="grid w-96 gap-2 p-3">
        <p className="text-xs text-muted-foreground">
          An event draws a dashed line. A break draws a solid line where the data changes definition, and lines don’t join across it.
          Give the x value as the chart shows it, such as 2020-03-01 or 2022.
        </p>
        {draft.map((a, i) => (
          <div key={i} className="grid grid-cols-[6.5rem_1fr_auto_auto] items-center gap-1.5">
            <Input aria-label="x value" value={a.x} placeholder="2020-03-01" onChange={(e) => set(i, { x: e.target.value })} className="h-7 font-mono text-xs md:text-xs" />
            <Input aria-label="label" value={a.label} placeholder="Label" onChange={(e) => set(i, { label: e.target.value })} className="h-7 text-xs md:text-xs" />
            <ToggleGroup type="single" variant="outline" size="sm" value={a.kind ?? 'event'} onValueChange={(k) => k && set(i, { kind: k as ChartAnnotation['kind'] })}>
              <ToggleGroupItem value="event" className="h-7 px-2 text-xs">Event</ToggleGroupItem>
              <ToggleGroupItem value="break" className="h-7 px-2 text-xs">Break</ToggleGroupItem>
            </ToggleGroup>
            <Button size="icon-xs" variant="ghost" aria-label="Remove mark" onClick={() => setDraft((d) => d.filter((_, j) => j !== i))}><XIcon /></Button>
          </div>
        ))}
        <div>
          <Button size="xs" variant="outline" onClick={() => setDraft((d) => [...d, { x: '', label: '', kind: 'event' }])}><PlusIcon /> Add mark</Button>
        </div>
      </PopoverContent>
    </Popover>
  )
}

function LabelField({ label, value = '', placeholder, onCommit }: {
  label: React.ReactNode
  value?: string
  placeholder: string
  onCommit: (value: string) => void
}) {
  const id = useId()
  const [draft, setDraft] = useState(value)
  const [seen, setSeen] = useState(value)
  if (value !== seen) {
    // Changed elsewhere (another tab, undo): show the new value.
    setSeen(value)
    setDraft(value)
  }
  const commit = () => {
    const v = draft.trim()
    if (v !== value) onCommit(v)
  }
  // Closing the popover unmounts a focused input without a blur: keep what was typed.
  const latest = useRef(commit)
  useEffect(() => {
    latest.current = commit
  })
  useEffect(() => () => latest.current(), [])
  return (
    <Field className="gap-1">
      <FieldLabel htmlFor={id} className="text-xs font-normal text-muted-foreground">{label}</FieldLabel>
      <Input
        id={id}
        value={draft}
        placeholder={placeholder}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => { if (e.key === 'Enter') commit() }}
        className="h-7 text-xs md:text-xs"
      />
    </Field>
  )
}

export function ResultChart({ effective, columns, types, rows, empty }: {
  effective: ChartConfig
  columns: string[]
  types: string[]
  rows: unknown[][]
  empty: React.ReactNode
}) {
  const dark = useIsDark()
  const option = useMemo(
    () => (rows.length && effective.type !== 'kpi' ? buildOption(effective, columns, types, rows, dark) : null),
    [effective, columns, types, rows, dark],
  )
  if (effective.type === 'kpi' && rows.length && effective.y?.length) return <Kpi effective={effective} columns={columns} types={types} rows={rows} />
  return option ? (
    <Chart option={option} />
  ) : (
    <Empty className="h-48 flex-none gap-2 border p-6 md:p-6">
      <EmptyDescription>{empty}</EmptyDescription>
    </Empty>
  )
}

/**
 * One number. Over time (x a date) it's the latest row, with the change from the one before;
 * otherwise the first row, as for `SELECT count(*) …`.
 */
function Kpi({ effective, columns, types, rows }: { effective: ChartConfig; columns: string[]; types: string[]; rows: unknown[][] }) {
  const yi = columns.indexOf(effective.y![0])
  const xi = effective.x ? columns.indexOf(effective.x) : -1
  const overTime = xi >= 0 && xi !== yi && isTemporalType(types[xi] ?? '') && rows.length > 1
  const sorted = overTime ? [...rows].sort((a, b) => String(a[xi]).localeCompare(String(b[xi]))) : rows
  const last = overTime ? sorted[sorted.length - 1] : sorted[0]
  const value = last[yi] === null || last[yi] === undefined ? null : Number(last[yi])
  const prev = overTime ? Number(sorted[sorted.length - 2][yi]) : null
  const change = value !== null && prev !== null && prev !== 0 && Number.isFinite(prev) ? (value - prev) / Math.abs(prev) : null
  return (
    <Card className="h-40 items-center justify-center gap-1 py-0">
      <div className={cn('text-xs text-muted-foreground', !effective.labels?.[columns[yi]]?.trim() && 'font-mono')}>
        {displayName(effective, columns[yi])}{overTime && ` · ${String(last[xi])}`}
      </div>
      <div className="text-5xl font-semibold tracking-tight tabular-nums">
        {value === null || !Number.isFinite(value) ? '—' : value.toLocaleString(undefined, { maximumFractionDigits: 2 })}
      </div>
      {change !== null && (
        <div className={cn('text-xs tabular-nums', change >= 0 ? 'text-run' : 'text-destructive')}>
          {change >= 0 ? '▲' : '▼'} {(Math.abs(change) * 100).toFixed(1)}% vs {String(sorted[sorted.length - 2][xi])}
        </div>
      )}
    </Card>
  )
}
