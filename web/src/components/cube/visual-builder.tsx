import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  AlertCircleIcon, ArrowDownIcon, ArrowUpIcon, BoxIcon, CalendarIcon, CodeIcon, FilterIcon, GripVerticalIcon, HashIcon, LayersIcon, LinkIcon,
  PlusIcon, SigmaIcon, TagIcon, ToggleLeftIcon, Trash2Icon, TypeIcon, XIcon,
} from 'lucide-react'
import type { Cube, CubeProblem } from '@/lib/api'
import { cubesQuery, tablesQuery } from '@/lib/queries'
import {
  addItem, addJoin, addMember, type CubeDoc, type Fields, type Item, itemAtLine, memberNames, type MemberSection, moveItem, readCube, removeItem,
  type Section, setPreAggregation, setTopLevel, uniqueName, updateItem,
} from '@/lib/cube-doc'
import { columnOf, dimensionFromColumn, dimensionType, joinTo, measureFromColumn } from '@/lib/cube-template'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from '@/components/ui/empty'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'

type Parsed = Extract<CubeDoc, { ok: true }>

// Native drag and drop: the kind of thing dragged is its MIME type, since only the types (lower-cased) are
// readable while it's over a zone.
const COLUMN_MIME = 'application/x-workbench-cube-column'
const CUBE_MIME = 'application/x-workbench-cube-cube'
const chipMime = (s: Section) => `application/x-workbench-cube-chip-${s.replace('_', '-')}`
const CHIP_PREFIX = 'application/x-workbench-cube-chip-'

const DIMENSION_TYPES = ['string', 'number', 'time', 'boolean']
const MEASURE_TYPES = ['count', 'count_distinct', 'sum', 'avg', 'min', 'max', 'number']
const RELATIONSHIPS = ['many_to_one', 'one_to_one']
const GRANULARITIES = ['hour', 'day', 'week', 'month', 'quarter', 'year']

const ZONES: { section: Section; title: string; hint: string }[] = [
  { section: 'dimensions', title: 'Dimensions', hint: 'What people group and filter by. Drop columns here.' },
  { section: 'measures', title: 'Measures', hint: 'Numbers to add up. Drop a column: numbers are summed, others counted distinct.' },
  { section: 'joins', title: 'Joins', hint: 'Other cubes whose dimensions break this one down. Drop a cube here.' },
  { section: 'segments', title: 'Segments', hint: 'Named filters, written in SQL.' },
  { section: 'pre_aggregations', title: 'Pre-aggregations', hint: 'Rollup tables that answer matching queries without reading every row.' },
]

const keyOf = (section: Section, index: number) => `${section}:${index}`
const isCount = (i: Item) => i.fields.type === 'count'

/**
 * The cube's YAML as zones of chips: drop the table's columns on dimensions or measures, other cubes on
 * joins; click a chip to edit it. Every change is an edit of the YAML (see cube-doc), so the code view,
 * validation and saving work on the same text.
 */
export function VisualBuilder({ wsId, yaml, onChange, canEdit, isNew, problems, onShowYaml }: {
  wsId: number
  yaml: string
  onChange: (yaml: string) => void
  canEdit: boolean
  /** A cube not saved yet: its name can still change. */
  isNew: boolean
  /** Problems whose lines belong to this very text (null while it's being checked). */
  problems: CubeProblem[] | null
  onShowYaml: () => void
}) {
  const parsed = useMemo(() => readCube(yaml), [yaml])
  if (!parsed.ok) {
    return (
      <Empty className="h-full">
        <EmptyHeader>
          <EmptyTitle>Fix the YAML first</EmptyTitle>
          <EmptyDescription>The visual builder shows the cube once its YAML parses. {parsed.error}</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button size="sm" onClick={onShowYaml}><CodeIcon /> Switch to YAML</Button>
        </EmptyContent>
      </Empty>
    )
  }
  return <Builder wsId={wsId} yaml={yaml} cube={parsed} onChange={onChange} canEdit={canEdit} isNew={isNew} problems={problems} />
}

function Builder({ wsId, yaml, cube, onChange, canEdit, isNew, problems }: {
  wsId: number
  yaml: string
  cube: Parsed
  onChange: (yaml: string) => void
  canEdit: boolean
  isNew: boolean
  problems: CubeProblem[] | null
}) {
  const { data: tables = [], isPending: tablesLoading } = useQuery(tablesQuery(wsId))
  const { data: cubes = [] } = useQuery(cubesQuery(wsId))
  const table = cube.sqlTable ? tables.find((t) => t.name === cube.sqlTable) ?? null : null
  const [open, setOpen] = useState<string | null>(null)
  const [draggingChip, setDraggingChip] = useState<Section | null>(null)

  // Problems by chip (the innermost item whose lines hold the problem's line).
  const chipProblems = useMemo(() => {
    const m = new Map<string, string[]>()
    for (const p of problems ?? []) {
      const item = itemAtLine(cube, p.line)
      if (!item) continue
      const k = keyOf(item.section, item.index)
      m.set(k, [...(m.get(k) ?? []), p.message])
    }
    return m
  }, [problems, cube])

  // Which zones already read each column.
  const used = useMemo(() => {
    const m = new Map<string, Set<'dimension' | 'measure'>>()
    for (const [s, label] of [['dimensions', 'dimension'], ['measures', 'measure']] as const) {
      for (const i of cube.items[s]) {
        const c = columnOf(i.fields.sql)
        if (c) m.set(c, (m.get(c) ?? new Set()).add(label))
      }
    }
    return m
  }, [cube])

  const focusChip = (section: Section, index: number) =>
    requestAnimationFrame(() => document.querySelector<HTMLElement>(`[data-chip="${keyOf(section, index)}"]`)?.focus())

  const addColumn = (section: 'dimensions' | 'measures', column: { name: string; type: string }, at?: number) => {
    onChange(addMember(yaml, section, section === 'dimensions' ? dimensionFromColumn(column) : measureFromColumn(column), at).yaml)
  }
  const addCubeJoin = (name: string, at?: number) => {
    const target = cubes.find((c) => c.name === name)
    if (target) onChange(addJoin(yaml, joinTo(target, table?.columns ?? null), at))
  }
  const remove = (section: Section, index: number) => {
    setOpen(null)
    onChange(removeItem(yaml, section, index))
  }
  const move = (section: Section, from: number, to: number) => {
    setOpen(null)
    onChange(moveItem(yaml, section, from, to))
    focusChip(section, Math.max(0, Math.min(to, cube.items[section].length - 1)))
  }
  /** Adds an item by hand and opens its editor. */
  const addByHand = (section: Section) => {
    const index = cube.items[section].length
    const taken = memberNames(cube)
    if (section === 'pre_aggregations') {
      const name = uniqueName('rollup', new Set(cube.items.pre_aggregations.map((p) => p.name ?? '')))
      const count = cube.items.measures.find(isCount)?.name
      onChange(setPreAggregation(yaml, null, { name, measures: count ? [count] : [], dimensions: [] }))
    } else if (section === 'joins') {
      onChange(addItem(yaml, 'joins', { name: 'other_cube', relationship: 'many_to_one', sql: '{CUBE}.other_id = {other_cube.id}' }))
    } else {
      const fields: Record<MemberSection, Fields & { name: string }> = {
        dimensions: { name: 'dimension', sql: 'column', type: 'string' },
        measures: { name: 'measure', sql: 'column', type: 'sum' },
        segments: { name: uniqueName('segment', taken), sql: "{CUBE}.column = 'value'" },
      }
      onChange(addMember(yaml, section, fields[section]).yaml)
    }
    setOpen(keyOf(section, index))
  }

  /** A drop on a zone (at: on that chip, which the dropped one takes the place of; else at the end). */
  const drop = (section: Section, e: React.DragEvent, at?: number) => {
    // A chip dragged away may unmount before its dragend fires.
    setDraggingChip(null)
    const dt = e.dataTransfer
    const chip = dt.getData(chipMime(section))
    if (chip !== '') {
      const from = Number(chip)
      const to = at ?? cube.items[section].length - 1
      if (to !== from) move(section, from, to)
      return
    }
    const column = dt.getData(COLUMN_MIME)
    if (column && (section === 'dimensions' || section === 'measures')) addColumn(section, JSON.parse(column) as { name: string; type: string }, at)
    const other = dt.getData(CUBE_MIME)
    if (other && section === 'joins') addCubeJoin(other, at)
  }
  const accepts = (section: Section, types: readonly string[]) =>
    canEdit && (types.includes(chipMime(section))
      || ((section === 'dimensions' || section === 'measures') && types.includes(COLUMN_MIME))
      || (section === 'joins' && types.includes(CUBE_MIME)))

  const countMeasure = cube.items.measures.find(isCount)
  const otherCubes = cubes.filter((c) => c.name !== cube.name)
  const joined = new Set(cube.items.joins.map((j) => j.name))

  return (
    <div className="flex h-full min-h-0">
      {/* The palette; while a chip is dragged it's also where to drop it to remove it. */}
      <div
        className={cn('relative w-64 shrink-0 overflow-y-auto border-r', draggingChip && 'bg-destructive/5')}
        onDragOver={(e) => {
          if (canEdit && e.dataTransfer.types.some((t) => t.startsWith(CHIP_PREFIX))) {
            e.preventDefault()
            e.dataTransfer.dropEffect = 'move'
          }
        }}
        onDrop={(e) => {
          setDraggingChip(null)
          const type = e.dataTransfer.types.find((t) => t.startsWith(CHIP_PREFIX))
          const section = ZONES.find((z) => type === chipMime(z.section))?.section
          if (!section) return
          e.preventDefault()
          const index = Number(e.dataTransfer.getData(type!))
          const item = cube.items[section][index]
          if (item && !(section === 'measures' && item === countMeasure)) remove(section, index)
        }}
      >
        {draggingChip && (
          <div className="pointer-events-none absolute inset-2 z-10 flex items-center justify-center rounded-lg border-2 border-dashed border-destructive/50 bg-background/80 text-sm text-destructive">
            <Trash2Icon className="mr-1.5 size-4" /> Drop here to remove
          </div>
        )}
        <PaletteColumns
          sqlTable={cube.sqlTable}
          sql={cube.sql}
          columns={table?.columns ?? null}
          loading={tablesLoading}
          used={used}
          canEdit={canEdit}
          onAdd={(section, c) => addColumn(section, c)}
        />
        <div className="border-t px-3 py-3">
          <h3 className="mb-1.5 flex items-center gap-1.5 text-[10.5px] font-medium tracking-wide text-muted-foreground uppercase">
            <BoxIcon className="size-3" /> Cubes to join
          </h3>
          {otherCubes.length === 0 ? (
            <p className="text-xs text-muted-foreground">No other cubes in this workspace yet.</p>
          ) : (
            <ul className="grid gap-0.5">
              {otherCubes.map((c) => (
                <li key={c.name}>
                  <PaletteCube cube={c} joined={joined.has(c.name)} canEdit={canEdit} onAdd={() => addCubeJoin(c.name)} />
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>

      <div className="min-w-0 flex-1 overflow-y-auto">
        <CubeHeader yaml={yaml} cube={cube} canEdit={canEdit} isNew={isNew} onChange={onChange} />
        {cube.panel && (
          <div className="mx-4 mt-3 rounded-md border border-run/40 bg-run/5 px-3 py-2 text-xs text-muted-foreground">
            <span className="font-medium text-foreground">A panel.</span> Its dimensions entity and year, and its measures
            {cube.panel.length ? ` (${cube.panel.slice(0, 6).join(', ')}${cube.panel.length > 6 ? `, +${cube.panel.length - 6}` : ''})` : ''}, come from
            the panel block: edit that in YAML. Members added here come on top.
          </div>
        )}
        <div className="grid gap-3 p-4">
          {ZONES.map((z) => (
            <Zone
              key={z.section}
              zone={z}
              empty={cube.items[z.section].length === 0 && z.section !== 'measures'}
              accepts={(types) => accepts(z.section, types)}
              onDrop={(e) => drop(z.section, e)}
              onAdd={canEdit ? () => addByHand(z.section) : undefined}
            >
              {cube.items[z.section].map((item) => {
                const k = keyOf(item.section, item.index)
                const fixed = item === countMeasure
                return (
                  <Chip
                    key={k}
                    item={item}
                    canEdit={canEdit}
                    removable={!fixed}
                    problems={chipProblems.get(k) ?? []}
                    open={open === k}
                    onOpenChange={(o) => setOpen(o ? k : null)}
                    accepts={(types) => accepts(z.section, types)}
                    onDrop={(e) => drop(z.section, e, item.index)}
                    onDragStart={() => setDraggingChip(z.section)}
                    onDragEnd={() => setDraggingChip(null)}
                    onRemove={() => remove(item.section, item.index)}
                    onMove={(delta) => move(item.section, item.index, item.index + delta)}
                    count={cube.items[z.section].length}
                  >
                    <ItemEditor
                      item={item}
                      cube={cube}
                      canEdit={canEdit}
                      problems={chipProblems.get(k) ?? []}
                      onPatch={(patch) => onChange(updateItem(yaml, item.section, item.index, patch))}
                    />
                  </Chip>
                )
              })}
              {z.section === 'measures' && !countMeasure && (
                <button
                  type="button"
                  disabled={!canEdit}
                  onClick={() => onChange(addMember(yaml, 'measures', { name: 'count', type: 'count' }, 0).yaml)}
                  className="inline-flex h-7 items-center gap-1.5 rounded-md border border-dashed px-2 font-mono text-xs text-muted-foreground hover:bg-accent disabled:pointer-events-none"
                  title="Every cube should count its rows: add it"
                >
                  <SigmaIcon className="size-3" /> count <span className="font-sans text-[10.5px]">rows · add</span>
                </button>
              )}
            </Zone>
          ))}
        </div>
      </div>
    </div>
  )
}

function CubeHeader({ yaml, cube, canEdit, isNew, onChange }: { yaml: string; cube: Parsed; canEdit: boolean; isNew: boolean; onChange: (y: string) => void }) {
  return (
    <div className="grid gap-3 border-b p-4">
      <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)] gap-3">
        <label className="grid gap-1">
          <span className="text-xs text-muted-foreground">Name {isNew ? '(members are written name.member; it can\'t change later)' : '(can\'t change)'}</span>
          <Input
            value={cube.name}
            onChange={(e) => onChange(setTopLevel(yaml, 'name', e.target.value.trim()))}
            readOnly={!canEdit || !isNew}
            className="h-8 font-mono"
          />
        </label>
        <label className="grid gap-1">
          <span className="text-xs text-muted-foreground">Title</span>
          <Input value={cube.title} onChange={(e) => onChange(setTopLevel(yaml, 'title', e.target.value))} readOnly={!canEdit} className="h-8" />
        </label>
      </div>
      <label className="grid gap-1">
        <span className="text-xs text-muted-foreground">Description</span>
        <Input value={cube.description} onChange={(e) => onChange(setTopLevel(yaml, 'description', e.target.value))} readOnly={!canEdit} className="h-8" />
      </label>
      <div className="text-xs text-muted-foreground">
        {cube.sqlTable ? <>Reads the table <span className="font-mono text-foreground/80">{cube.sqlTable}</span></>
          : cube.sql ? <>Reads a SQL query (edit it in YAML)</>
            : <>No source yet: set <span className="font-mono">sql_table</span> or <span className="font-mono">sql</span> in YAML.</>}
      </div>
    </div>
  )
}

/** A dimension type's glyph. */
function TypeGlyph({ type, className }: { type: string; className?: string }) {
  if (type === 'time') return <CalendarIcon className={className} />
  if (type === 'number') return <HashIcon className={className} />
  if (type === 'boolean') return <ToggleLeftIcon className={className} />
  return <TypeIcon className={className} />
}

/** A chip's glyph: its type for a dimension, else its zone's. */
function ChipGlyph({ item }: { item: Item }) {
  const className = cn('size-3 shrink-0', item.section === 'measures' ? 'text-run' : 'text-muted-foreground')
  switch (item.section) {
    case 'dimensions': return <TypeGlyph type={String(item.fields.type ?? '')} className={className} />
    case 'measures': return <SigmaIcon className={className} />
    case 'joins': return <LinkIcon className={className} />
    case 'segments': return <FilterIcon className={className} />
    case 'pre_aggregations': return <LayersIcon className={className} />
  }
}

function PaletteColumns({ sqlTable, sql, columns, loading, used, canEdit, onAdd }: {
  sqlTable: string | null
  sql: string | null
  columns: { name: string; type: string }[] | null
  loading: boolean
  used: Map<string, Set<'dimension' | 'measure'>>
  canEdit: boolean
  onAdd: (section: 'dimensions' | 'measures', c: { name: string; type: string }) => void
}) {
  return (
    <div className="px-3 py-3">
      <h3 className="mb-1.5 text-[10.5px] font-medium tracking-wide text-muted-foreground uppercase">
        Columns{sqlTable && <> of <span className="font-mono normal-case">{sqlTable}</span></>}
      </h3>
      {!columns && loading && !sql && sqlTable ? (
        <p className="text-xs text-muted-foreground">Loading columns…</p>
      ) : !columns ? (
        <p className="text-xs text-muted-foreground">
          {sql || !sqlTable
            ? 'This cube reads SQL, so its columns aren\'t known here. Add members by hand with + in each zone.'
            : `There's no table ${sqlTable} in this workspace. Add members by hand with + in each zone.`}
        </p>
      ) : (
        <>
          {canEdit && <p className="mb-2 text-[11px] text-muted-foreground">Drag onto a zone, or click to add as a dimension.</p>}
          <ul className="grid gap-0.5">
            {columns.map((c) => {
              const u = used.get(c.name)
              return (
                <li key={c.name} className="group flex items-center gap-0.5">
                  <button
                    type="button"
                    draggable={canEdit}
                    disabled={!canEdit}
                    onDragStart={(e) => {
                      e.dataTransfer.setData(COLUMN_MIME, JSON.stringify(c))
                      e.dataTransfer.setData('text/plain', c.name)
                      e.dataTransfer.effectAllowed = 'copy'
                    }}
                    onClick={() => onAdd('dimensions', c)}
                    className={cn(
                      'flex min-w-0 flex-1 items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-xs hover:bg-accent disabled:cursor-default disabled:hover:bg-transparent',
                      canEdit && 'cursor-grab active:cursor-grabbing',
                      u && 'text-muted-foreground',
                    )}
                    title={`${c.name} · ${c.type} → ${dimensionType(c.type)}${u ? ` · used as ${[...u].join(' and ')}` : ''}`}
                    aria-label={`Add ${c.name} as a dimension`}
                  >
                    <TypeGlyph type={dimensionType(c.type)} className="size-3 shrink-0 text-muted-foreground" />
                    <span className="truncate font-mono">{c.name}</span>
                    <span className="ml-auto shrink-0 truncate font-mono text-[10px] text-muted-foreground">{c.type.toLowerCase()}</span>
                    {u && <span className="size-1.5 shrink-0 rounded-full bg-run" aria-label="used" />}
                  </button>
                  {canEdit && (
                    <Button
                      size="icon-xs"
                      variant="ghost"
                      className="opacity-0 group-hover:opacity-100 focus-visible:opacity-100"
                      onClick={() => onAdd('measures', c)}
                      aria-label={`Add a measure of ${c.name}`}
                      title={`Add a measure (${measureFromColumn(c).type})`}
                    >
                      <SigmaIcon />
                    </Button>
                  )}
                </li>
              )
            })}
          </ul>
          <p className="mt-2 flex items-center gap-1.5 text-[11px] text-muted-foreground"><span className="size-1.5 rounded-full bg-run" /> already used by a member</p>
        </>
      )}
    </div>
  )
}

function PaletteCube({ cube, joined, canEdit, onAdd }: { cube: Cube; joined: boolean; canEdit: boolean; onAdd: () => void }) {
  const can = canEdit && !joined
  return (
    <button
      type="button"
      draggable={can}
      disabled={!can}
      onDragStart={(e) => {
        e.dataTransfer.setData(CUBE_MIME, cube.name)
        e.dataTransfer.setData('text/plain', cube.name)
        e.dataTransfer.effectAllowed = 'copy'
      }}
      onClick={onAdd}
      className={cn(
        'flex w-full items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-xs hover:bg-accent disabled:cursor-default disabled:hover:bg-transparent',
        can && 'cursor-grab active:cursor-grabbing',
        joined && 'text-muted-foreground',
      )}
      title={joined ? 'Already joined' : cube.title || cube.name}
      aria-label={joined ? `${cube.name} (joined)` : `Join ${cube.name}`}
    >
      <BoxIcon className="size-3 shrink-0 text-muted-foreground" />
      <span className="truncate font-mono">{cube.name}</span>
      {joined && <Badge variant="outline" className="ml-auto h-4 px-1 text-[10px] font-normal">joined</Badge>}
    </button>
  )
}

function ZoneGlyph({ section }: { section: Section }) {
  const className = 'size-3.5 text-muted-foreground'
  switch (section) {
    case 'dimensions': return <TagIcon className={className} />
    case 'measures': return <SigmaIcon className={className} />
    case 'joins': return <LinkIcon className={className} />
    case 'segments': return <FilterIcon className={className} />
    case 'pre_aggregations': return <LayersIcon className={className} />
  }
}

function Zone({ zone, empty, accepts, onDrop, onAdd, children }: {
  zone: (typeof ZONES)[number]
  empty: boolean
  accepts: (types: readonly string[]) => boolean
  onDrop: (e: React.DragEvent) => void
  onAdd?: () => void
  children: React.ReactNode
}) {
  const [over, setOver] = useState(false)
  return (
    <div
      className={cn('rounded-lg border bg-card transition-colors', over && 'border-run bg-run/5')}
      onDragOver={(e) => {
        if (!accepts(e.dataTransfer.types)) return
        e.preventDefault()
        e.dataTransfer.dropEffect = e.dataTransfer.effectAllowed === 'copy' ? 'copy' : 'move'
        setOver(true)
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(false)
      }}
      onDrop={(e) => {
        setOver(false)
        // Already handled by the chip it was dropped on.
        if (e.defaultPrevented || !accepts(e.dataTransfer.types)) return
        e.preventDefault()
        onDrop(e)
      }}
    >
      <div className="flex items-center gap-1.5 px-3 pt-2.5">
        <ZoneGlyph section={zone.section} />
        <h2 className="text-xs font-medium">{zone.title}</h2>
        <span className="truncate text-[11px] text-muted-foreground">{zone.hint}</span>
        {onAdd && (
          <Button size="xs" variant="ghost" className="ml-auto" onClick={onAdd} aria-label={`Add to ${zone.title} by hand`}>
            <PlusIcon /> Add
          </Button>
        )}
      </div>
      <div className="flex min-h-12 flex-wrap items-center gap-1.5 px-3 pt-2 pb-3">
        {children}
        {empty && <span className="text-xs text-muted-foreground/70">Nothing yet.</span>}
      </div>
    </div>
  )
}

function chipLabel(item: Item) {
  const f = item.fields
  if (item.section === 'joins') return typeof f.relationship === 'string' ? f.relationship.replace(/_/g, ' ') : ''
  if (item.section === 'pre_aggregations') {
    const n = (Array.isArray(f.measures) ? f.measures.length : 0) + (Array.isArray(f.dimensions) ? f.dimensions.length : 0)
    return `${n} member${n === 1 ? '' : 's'}${f.granularity ? ` · ${String(f.granularity)}` : ''}`
  }
  return typeof f.type === 'string' ? f.type : ''
}

function Chip({ item, canEdit, removable, problems, open, onOpenChange, accepts, onDrop, onDragStart, onDragEnd, onRemove, onMove, count, children }: {
  item: Item
  canEdit: boolean
  removable: boolean
  problems: string[]
  open: boolean
  onOpenChange: (o: boolean) => void
  accepts: (types: readonly string[]) => boolean
  onDrop: (e: React.DragEvent) => void
  onDragStart: () => void
  onDragEnd: () => void
  onRemove: () => void
  onMove: (delta: number) => void
  count: number
  children: React.ReactNode
}) {
  const [over, setOver] = useState(false)
  const draggable = canEdit && item.editable
  const label = item.editable ? item.name ?? '(unnamed)' : `line ${item.fromLine}`
  return (
    <div
      className={cn(
        'inline-flex h-7 items-center rounded-md border bg-background text-xs shadow-xs transition-shadow',
        problems.length > 0 && 'border-destructive/70',
        over && 'ring-2 ring-run/60',
        !item.editable && 'border-dashed',
      )}
      onDragOver={(e) => {
        if (!accepts(e.dataTransfer.types)) return
        e.preventDefault()
        e.stopPropagation()
        setOver(true)
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e) => {
        setOver(false)
        if (!accepts(e.dataTransfer.types)) return
        e.preventDefault()
        onDrop(e)
      }}
    >
      {item.editable ? (
        <Popover open={open} onOpenChange={onOpenChange}>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-chip={keyOf(item.section, item.index)}
              draggable={draggable}
              onDragStart={(e) => {
                e.dataTransfer.setData(chipMime(item.section), String(item.index))
                e.dataTransfer.setData('text/plain', item.name ?? '')
                e.dataTransfer.effectAllowed = 'move'
                // After the drag has started: changing the page inside dragstart can cancel it.
                setTimeout(onDragStart, 0)
              }}
              onDragEnd={onDragEnd}
              onKeyDown={(e) => {
                if (!canEdit) return
                if (e.altKey && (e.key === 'ArrowLeft' || e.key === 'ArrowUp')) {
                  e.preventDefault()
                  if (item.index > 0) onMove(-1)
                } else if (e.altKey && (e.key === 'ArrowRight' || e.key === 'ArrowDown')) {
                  e.preventDefault()
                  if (item.index < count - 1) onMove(1)
                } else if ((e.key === 'Delete' || e.key === 'Backspace') && removable) {
                  e.preventDefault()
                  onRemove()
                }
              }}
              className={cn('flex h-full items-center gap-1.5 rounded-md pr-2 pl-1 outline-none focus-visible:ring-2 focus-visible:ring-ring/50', draggable && 'cursor-grab active:cursor-grabbing')}
              aria-label={`${item.name ?? 'unnamed'}${problems.length ? `, ${problems.length} problem${problems.length === 1 ? '' : 's'}` : ''}${canEdit ? '. Enter to edit, Alt+arrows to move, Delete to remove' : ''}`}
            >
              {draggable ? <GripVerticalIcon className="size-3 text-muted-foreground/60" /> : <span className="w-0.5" />}
              <ChipGlyph item={item} />
              <span className="font-mono">{label}</span>
              {item.fields.primary_key === true && <Badge variant="outline" className="h-4 px-1 text-[10px]">key</Badge>}
              <span className="font-mono text-[10.5px] text-muted-foreground">{chipLabel(item)}</span>
              {problems.length > 0 && <AlertCircleIcon className="size-3 text-destructive" />}
            </button>
          </PopoverTrigger>
          <PopoverContent align="start" className="w-96 p-3">
            {children}
            {canEdit && (
              <div className="mt-3 flex items-center gap-1 border-t pt-2">
                <Button size="xs" variant="ghost" disabled={item.index === 0} onClick={() => onMove(-1)}><ArrowUpIcon /> Earlier</Button>
                <Button size="xs" variant="ghost" disabled={item.index >= count - 1} onClick={() => onMove(1)}><ArrowDownIcon /> Later</Button>
                {removable
                  ? <Button size="xs" variant="ghost" className="ml-auto text-destructive" onClick={onRemove}><Trash2Icon /> Remove</Button>
                  : <span className="ml-auto text-[11px] text-muted-foreground">The row count stays</span>}
              </div>
            )}
          </PopoverContent>
        </Popover>
      ) : (
        <span className="px-2 text-muted-foreground" title="Not a map: edit it in YAML">{label} · edit in YAML</span>
      )}
      {canEdit && removable && (
        <button
          type="button"
          onClick={onRemove}
          className="flex h-full items-center rounded-r-md border-l px-1 text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
          aria-label={`Remove ${item.name ?? label}`}
        >
          <XIcon className="size-3" />
        </button>
      )}
    </div>
  )
}

const str = (v: unknown) => (typeof v === 'string' ? v : v == null ? '' : String(v))

/** A chip's fields. Every change is written to the YAML at once. */
function ItemEditor({ item, cube, canEdit, problems, onPatch }: {
  item: Item
  cube: Parsed
  canEdit: boolean
  problems: string[]
  onPatch: (patch: Fields) => void
}) {
  const f = item.fields
  const s = item.section
  const text = (key: string, label: string, opts?: { mono?: boolean; area?: boolean; placeholder?: string }) => (
    <label className="grid gap-1">
      <span className="text-[11px] text-muted-foreground">{label}</span>
      {opts?.area ? (
        <Textarea
          value={str(f[key])}
          onChange={(e) => onPatch({ [key]: e.target.value })}
          readOnly={!canEdit}
          rows={2}
          placeholder={opts.placeholder}
          className="min-h-0 font-mono text-xs"
        />
      ) : (
        <Input
          value={str(f[key])}
          onChange={(e) => onPatch({ [key]: e.target.value })}
          readOnly={!canEdit}
          placeholder={opts?.placeholder}
          className={cn('h-7 text-xs', opts?.mono && 'font-mono')}
        />
      )}
    </label>
  )
  const select = (key: string, label: string, options: string[], opts?: { none?: string }) => {
    const value = str(f[key])
    const all = value && !options.includes(value) ? [value, ...options] : options
    return (
      <label className="grid gap-1">
        <span className="text-[11px] text-muted-foreground">{label}</span>
        <Select
          value={value || (opts?.none ? '__none' : '')}
          onValueChange={(v) => onPatch({ [key]: v === '__none' ? undefined : v })}
          disabled={!canEdit}
        >
          <SelectTrigger size="sm" className="h-7 w-full text-xs"><SelectValue placeholder="—" /></SelectTrigger>
          <SelectContent>
            {opts?.none && <SelectItem value="__none">{opts.none}</SelectItem>}
            {all.map((o) => <SelectItem key={o} value={o}>{o}</SelectItem>)}
          </SelectContent>
        </Select>
      </label>
    )
  }

  return (
    <div className="grid gap-2.5">
      {problems.length > 0 && (
        <ul className="grid gap-1 rounded-md bg-destructive/10 px-2 py-1.5 text-xs text-destructive">
          {problems.map((p, i) => <li key={i} className="flex gap-1.5"><AlertCircleIcon className="mt-0.5 size-3 shrink-0" /> {p}</li>)}
        </ul>
      )}
      {s === 'joins' ? (
        <>
          {text('name', 'Cube', { mono: true })}
          {select('relationship', 'Relationship (the other cube is on the "one" side)', RELATIONSHIPS)}
          {text('sql', 'On', { mono: true, area: true, placeholder: '{CUBE}.customer_id = {customers.id}' })}
        </>
      ) : s === 'pre_aggregations' ? (
        <PreAggregationFields item={item} cube={cube} canEdit={canEdit} onPatch={onPatch} />
      ) : (
        <>
          <div className="grid grid-cols-2 gap-2">
            {text('name', 'Name', { mono: true })}
            {s === 'dimensions' && select('type', 'Type', DIMENSION_TYPES)}
            {s === 'measures' && select('type', 'Aggregation', MEASURE_TYPES)}
          </div>
          {text('sql', s === 'segments' ? 'Filter (SQL)' : 'SQL', {
            mono: true,
            area: s === 'segments',
            placeholder: s === 'measures' && f.type === 'count' ? 'empty: counts rows' : s === 'measures' && f.type === 'number' ? '{revenue} / NULLIF({count}, 0)' : 'column',
          })}
          {text('title', 'Title')}
          {text('description', 'Description')}
          {s !== 'segments' && text('format', 'Format', { placeholder: 'e.g. currency, percent' })}
          {s === 'dimensions' && (
            <label className="flex items-center gap-2 text-xs">
              <Checkbox checked={f.primary_key === true} onCheckedChange={(v) => onPatch({ primary_key: v === true })} disabled={!canEdit} />
              Primary key (one row per value)
            </label>
          )}
        </>
      )}
    </div>
  )
}

function PreAggregationFields({ item, cube, canEdit, onPatch }: { item: Item; cube: Parsed; canEdit: boolean; onPatch: (patch: Fields) => void }) {
  const f = item.fields
  const list = (v: unknown) => (Array.isArray(v) ? v.map(String) : [])
  const names = (s: 'measures' | 'dimensions') => cube.items[s].map((i) => i.name).filter((n): n is string => !!n)
  const timeDims = cube.items.dimensions.filter((d) => d.fields.type === 'time' && d.name).map((d) => d.name!)
  const pick = (key: 'measures' | 'dimensions', label: string, options: string[]) => {
    const chosen = list(f[key])
    const all = [...options, ...chosen.filter((c) => !options.includes(c))]
    return (
      <fieldset className="grid gap-1">
        <legend className="mb-1 text-[11px] text-muted-foreground">{label}</legend>
        {all.length === 0 ? <span className="text-xs text-muted-foreground">None defined.</span> : (
          <div className="grid max-h-32 grid-cols-2 gap-x-3 gap-y-1 overflow-y-auto">
            {all.map((n) => (
              <label key={n} className="flex min-w-0 items-center gap-1.5 text-xs">
                <Checkbox
                  checked={chosen.includes(n)}
                  disabled={!canEdit}
                  onCheckedChange={(v) => onPatch({ [key]: v === true ? all.filter((x) => x === n || chosen.includes(x)) : chosen.filter((x) => x !== n) })}
                />
                <span className="truncate font-mono">{n}</span>
              </label>
            ))}
          </div>
        )}
      </fieldset>
    )
  }
  const time = str(f.time_dimension)
  return (
    <>
      <label className="grid gap-1">
        <span className="text-[11px] text-muted-foreground">Name</span>
        <Input value={str(f.name)} onChange={(e) => onPatch({ name: e.target.value })} readOnly={!canEdit} className="h-7 font-mono text-xs" />
      </label>
      {pick('measures', 'Measures', names('measures'))}
      {pick('dimensions', 'Dimensions', names('dimensions').filter((n) => n !== time))}
      <div className="grid grid-cols-2 gap-2">
        <label className="grid gap-1">
          <span className="text-[11px] text-muted-foreground">Time dimension</span>
          <Select
            value={time || '__none'}
            onValueChange={(v) => onPatch(v === '__none' ? { time_dimension: undefined, granularity: undefined } : { time_dimension: v, granularity: str(f.granularity) || 'day' })}
            disabled={!canEdit}
          >
            <SelectTrigger size="sm" className="h-7 w-full text-xs"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="__none">none</SelectItem>
              {[...new Set([...timeDims, ...(time ? [time] : [])])].map((d) => <SelectItem key={d} value={d}>{d}</SelectItem>)}
            </SelectContent>
          </Select>
        </label>
        <label className="grid gap-1">
          <span className="text-[11px] text-muted-foreground">Granularity</span>
          <Select value={str(f.granularity) || 'day'} onValueChange={(v) => onPatch({ granularity: v })} disabled={!canEdit || !time}>
            <SelectTrigger size="sm" className="h-7 w-full text-xs"><SelectValue /></SelectTrigger>
            <SelectContent>{GRANULARITIES.map((g) => <SelectItem key={g} value={g}>{g}</SelectItem>)}</SelectContent>
          </Select>
        </label>
      </div>
      <label className="grid gap-1">
        <span className="text-[11px] text-muted-foreground">Refresh every (minutes, 5–10080; empty: only by hand)</span>
        <Input
          type="number"
          min={5}
          max={10080}
          value={typeof f.refresh_every_minutes === 'number' ? f.refresh_every_minutes : str(f.refresh_every_minutes)}
          onChange={(e) => {
            const n = Number.parseInt(e.target.value, 10)
            onPatch({ refresh_every_minutes: Number.isFinite(n) && n > 0 ? n : undefined })
          }}
          readOnly={!canEdit}
          className="h-7 text-xs"
        />
      </label>
    </>
  )
}
