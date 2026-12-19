import { useMemo, useRef, useState, useSyncExternalStore } from 'react'
import {
  ArrowDownIcon, ArrowUpDownIcon, ArrowUpIcon, CalendarIcon, CheckIcon, FilterIcon, GripVerticalIcon, LayoutListIcon, ListChecksIcon, SearchIcon, SigmaIcon, TagIcon,
  ToggleLeftIcon, XIcon,
} from 'lucide-react'
import type { Cube, CubeFilter, CubeQuery } from '@/lib/api'
import {
  type BuilderMode, DEFAULT_GRANULARITY, type MemberInfo, baseMeasure, filterText, isSelected, memberIndex, memberLabel, operatorsFor, pruneOrder,
  replaceMeasure, setGranularity, shortName, takesModifiers,
} from '@/lib/cube'
import { CubeGroup, DateRange, FilterEditor, GranularitySelect } from '@/components/cube/query-builder'
import { ModifierPicker } from '@/components/cube/modifier-picker'
import { Badge } from '@/components/ui/badge'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { Input } from '@/components/ui/input'
import { cn } from '@/lib/utils'

/**
 * Builds a cube query by drag and drop, pivot-table style: members are dragged from a palette (grouped
 * by cube) onto shelves (Dimensions, Measures, Time, Filters, Segments). Chips reorder by dragging
 * within a shelf, leave by being dragged off the shelves (or onto the palette) or with ×, and toggle
 * their sort. Without a mouse: Enter on a palette member adds it to its natural shelf; on a chip,
 * Alt+←/→ moves it and Delete removes it. Controlled over the same CubeQuery as the list builder.
 */

type Props = { cubes: Cube[]; value: CubeQuery; onChange: (q: CubeQuery) => void; disabled?: boolean }

type Zone = 'dimensions' | 'measures' | 'time' | 'filters' | 'segments'
/** What is being dragged: a member from the palette (`from` null) or the chip at `index` of a shelf. */
type Drag = { member: string; from: Zone | null; index: number }

const MIME = 'application/x-cube-member'

// One drag at a time, wherever it started: the palette and the shelves may sit in different parts of the page.
let dragging: Drag | null = null
const dragListeners = new Set<() => void>()
function setDragging(d: Drag | null) {
  dragging = d
  dragListeners.forEach((l) => l())
}
function useDragging() {
  return useSyncExternalStore(
    (cb) => {
      dragListeners.add(cb)
      return () => dragListeners.delete(cb)
    },
    () => dragging,
  )
}

function startDrag(e: React.DragEvent, d: Drag, image?: Element | null) {
  e.dataTransfer.setData(MIME, JSON.stringify(d))
  e.dataTransfer.effectAllowed = 'all'
  if (image) e.dataTransfer.setDragImage(image, 8, 8)
  // After this event: changing what renders during dragstart can cancel the drag.
  setTimeout(() => setDragging(d), 0)
}

const isOurs = (e: React.DragEvent) => e.dataTransfer.types.includes(MIME)

// ---- what goes where ----------------------------------------------------------------

const isTime = (m: MemberInfo | undefined) => m?.kind === 'dimension' && m.type === 'time'

function accepts(zone: Zone, m: MemberInfo | undefined): boolean {
  if (!m) return false
  switch (zone) {
    case 'dimensions': return m.kind === 'dimension'
    case 'measures': return m.kind === 'measure'
    case 'time': return isTime(m)
    // A filter on a measure applies to the aggregate (HAVING).
    case 'filters': return m.kind !== 'segment'
    case 'segments': return m.kind === 'segment'
  }
}

/** Where a member lands when dropped on `zone`: a time dimension dropped on Dimensions goes to Time. */
const landing = (zone: Zone, m: MemberInfo | undefined): Zone => (zone === 'dimensions' && isTime(m) ? 'time' : zone)

/** Where clicking (or Enter on) a palette member puts it. */
function naturalZone(m: MemberInfo): Zone {
  if (m.kind === 'measure') return 'measures'
  if (m.kind === 'segment') return 'segments'
  return isTime(m) ? 'time' : 'dimensions'
}

function moveIn<T>(list: T[], from: number, to: number): T[] {
  const l = [...list]
  const [x] = l.splice(from, 1)
  l.splice(to > from ? to - 1 : to, 0, x)
  return l
}

function insertAt<T>(list: T[], x: T, at: number | undefined): T[] {
  const l = [...list]
  l.splice(at ?? l.length, 0, x)
  return l
}

/** Puts `name` at `at` (the end by default), moving it if the list already has it. */
function placeName(list: string[], name: string, at: number | undefined): string[] {
  const i = list.indexOf(name)
  return i < 0 ? insertAt(list, name, at) : moveIn(list, i, at ?? list.length)
}

function removeAt(q: CubeQuery, zone: Zone, index: number): CubeQuery {
  const without = <T,>(l: T[]) => l.filter((_, i) => i !== index)
  switch (zone) {
    case 'dimensions': return pruneOrder({ ...q, dimensions: without(q.dimensions) })
    case 'measures': return pruneOrder({ ...q, measures: without(q.measures) })
    case 'time': return pruneOrder({ ...q, timeDimensions: without(q.timeDimensions) })
    case 'filters': return { ...q, filters: without(q.filters) }
    case 'segments': return { ...q, segments: without(q.segments) }
  }
}

/** Reorders within a shelf. */
function moveWithin(q: CubeQuery, zone: Zone, from: number, to: number): CubeQuery {
  switch (zone) {
    case 'dimensions': return { ...q, dimensions: moveIn(q.dimensions, from, to) }
    case 'measures': return { ...q, measures: moveIn(q.measures, from, to) }
    case 'time': return { ...q, timeDimensions: moveIn(q.timeDimensions, from, to) }
    case 'filters': return { ...q, filters: moveIn(q.filters, from, to) }
    case 'segments': return { ...q, segments: moveIn(q.segments, from, to) }
  }
}

/**
 * Adds a member to a shelf (not Filters: that opens an editor first). A chip from another shelf moves;
 * from Filters it's copied, since the filter still applies.
 */
function place(q: CubeQuery, d: Drag, zone: Exclude<Zone, 'filters'>, at: number | undefined): CubeQuery {
  if (d.from === zone) return moveWithin(q, zone, d.index, at ?? Number.MAX_SAFE_INTEGER)
  const next = d.from && d.from !== 'filters' ? removeAt(q, d.from, d.index) : q
  switch (zone) {
    case 'dimensions': return { ...next, dimensions: placeName(next.dimensions, d.member, at) }
    case 'measures': return { ...next, measures: placeName(next.measures, d.member, at) }
    case 'segments': return { ...next, segments: placeName(next.segments, d.member, at) }
    case 'time': {
      const i = next.timeDimensions.findIndex((t) => t.dimension === d.member)
      if (i < 0) return { ...next, timeDimensions: insertAt(next.timeDimensions, { dimension: d.member, granularity: DEFAULT_GRANULARITY }, at) }
      // Already there (perhaps only as a date range): make it group, and move it.
      const timeDimensions = next.timeDimensions.map((t, j) => (j === i ? { ...t, granularity: t.granularity ?? DEFAULT_GRANULARITY } : t))
      return { ...next, timeDimensions: moveIn(timeDimensions, i, at ?? timeDimensions.length) }
    }
  }
}

/** Sort: none → descending → ascending → none. Other sorts stay, after it. */
function cycleSort(q: CubeQuery, key: string): CubeQuery {
  const o = q.order.find((x) => x.member === key)
  if (!o) return { ...q, order: [...q.order, { member: key, desc: true }] }
  if (o.desc) return { ...q, order: q.order.map((x) => (x === o ? { ...x, desc: false } : x)) }
  return { ...q, order: q.order.filter((x) => x !== o) }
}

// ---- the palette ----------------------------------------------------------------------

function MemberIcon({ member: m }: { member: MemberInfo | undefined }) {
  const cls = cn('size-3 shrink-0', m?.kind === 'measure' ? 'text-run' : 'text-muted-foreground')
  if (isTime(m)) return <CalendarIcon className={cls} />
  if (m?.kind === 'measure') return <SigmaIcon className={cls} />
  if (m?.kind === 'segment') return <FilterIcon className={cls} />
  return <TagIcon className={cls} />
}

/** Members to drag onto the shelves (or click to add); dropping a chip here takes it out of the query. */
export function MemberPalette({ cubes, value, onChange, disabled, className, compact }: Props & { className?: string; compact?: boolean }) {
  const [search, setSearch] = useState('')
  const term = search.trim().toLowerCase()
  const matches = (m: { name: string; title: string; description: string }) =>
    !term || m.name.toLowerCase().includes(term) || m.title.toLowerCase().includes(term) || m.description.toLowerCase().includes(term)
  const index = useMemo(() => memberIndex(cubes), [cubes])
  const drag = useDragging()
  const [over, setOver] = useState(false)
  const removing = !!drag?.from

  const add = (m: MemberInfo) => {
    const zone = naturalZone(m)
    if (zone !== 'filters') onChange(pruneOrder(place(value, { member: m.name, from: null, index: -1 }, zone, undefined)))
  }

  return (
    <div
      className={cn('relative flex min-h-0 flex-col', className)}
      onDragOver={(e) => {
        if (!removing || !isOurs(e)) return
        e.preventDefault()
        e.dataTransfer.dropEffect = 'move'
        if (!over) setOver(true)
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(false)
      }}
      onDrop={(e) => {
        setOver(false)
        if (!removing || !drag?.from) return
        e.preventDefault()
        onChange(removeAt(value, drag.from, drag.index))
        setDragging(null)
      }}
    >
      {removing && (
        <div className={cn('pointer-events-none absolute inset-1 z-10 grid place-items-center rounded-md border border-dashed text-xs text-muted-foreground', over ? 'border-destructive bg-destructive/10 text-destructive' : 'bg-background/80')}>
          Drop here to remove
        </div>
      )}
      <div className={cn('relative', compact ? 'p-1.5' : 'p-2')}>
        <SearchIcon className={cn('pointer-events-none absolute top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground', compact ? 'left-3.5' : 'left-4')} />
        <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search members…" className={cn('pl-7 text-sm', compact ? 'h-7' : 'h-8')} aria-label="Search members" />
      </div>
      {!compact && !disabled && <p className="px-3 pb-1 text-[11px] text-muted-foreground">Drag onto a shelf, or press Enter to add.</p>}
      <div className={cn('min-h-0 flex-1 overflow-y-auto pb-2', compact ? 'px-1' : 'px-2')}>
        {cubes.map((cube) => {
          const groups = [
            { title: 'Measures', members: cube.measures.filter(matches) },
            { title: 'Dimensions', members: cube.dimensions.filter(matches) },
            { title: 'Segments', members: cube.segments.filter(matches) },
          ].filter((g) => g.members.length)
          if (!groups.length) return null
          return (
            <CubeGroup key={cube.name} cube={cube} forceOpen={!!term} defaultOpen={cubes.length <= 3 || groups.some((g) => g.members.some((m) => isSelected(value, index.get(m.name)!)))}>
              {groups.map((g) => (
                <div key={g.title} className="mt-0.5">
                  <div className="px-1.5 py-0.5 text-[10px] font-medium tracking-wide text-muted-foreground uppercase">{g.title}</div>
                  {g.members.map((m) => (
                    <PaletteItem key={m.name} member={index.get(m.name)!} used={inQuery(value, m.name)} disabled={disabled} compact={compact} onAdd={add} />
                  ))}
                </div>
              ))}
            </CubeGroup>
          )
        })}
        {term && !cubes.some((c) => [...c.measures, ...c.dimensions, ...c.segments].some(matches)) && (
          <div className="px-2 py-4 text-center text-xs text-muted-foreground">No member matches “{search}”</div>
        )}
      </div>
    </div>
  )
}

const inQuery = (q: CubeQuery, name: string) =>
  q.measures.some((m) => baseMeasure(m) === name) || q.dimensions.includes(name) || q.segments.includes(name) || q.timeDimensions.some((t) => t.dimension === name)

function PaletteItem({ member: m, used, disabled, compact, onAdd }: { member: MemberInfo; used: boolean; disabled?: boolean; compact?: boolean; onAdd: (m: MemberInfo) => void }) {
  return (
    <button
      type="button"
      draggable={!disabled}
      disabled={disabled}
      onDragStart={(e) => startDrag(e, { member: m.name, from: null, index: -1 })}
      onDragEnd={() => setDragging(null)}
      onClick={() => onAdd(m)}
      title={`${m.name}${m.description ? ` — ${m.description}` : ''}`}
      className={cn(
        'flex w-full cursor-grab items-start gap-1.5 rounded-md px-1.5 py-1 text-left hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:outline-none active:cursor-grabbing disabled:cursor-default disabled:hover:bg-transparent',
        compact ? 'text-xs' : 'text-[13px]',
      )}
    >
      <span className="mt-0.5"><MemberIcon member={m} /></span>
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-1 leading-tight">
          <span className="truncate">{m.title || shortName(m.name)}</span>
          {used && <CheckIcon className="size-3 shrink-0 text-run" aria-label="in the query" />}
          <span className="ml-auto shrink-0 font-mono text-[10px] text-muted-foreground">{m.kind === 'segment' ? '' : m.type}</span>
        </span>
        {!compact && m.description && <span className="mt-0.5 line-clamp-1 block text-[11px] leading-snug text-muted-foreground">{m.description}</span>}
      </span>
    </button>
  )
}

// ---- the shelves ------------------------------------------------------------------------

const SHELVES: { zone: Zone; label: string; icon: typeof TagIcon; empty: string }[] = [
  { zone: 'dimensions', label: 'Dimensions', icon: TagIcon, empty: 'Drop dimensions to group by' },
  { zone: 'measures', label: 'Measures', icon: SigmaIcon, empty: 'Drop measures to aggregate' },
  { zone: 'time', label: 'Time', icon: CalendarIcon, empty: 'Drop a time dimension' },
  { zone: 'filters', label: 'Filters', icon: FilterIcon, empty: 'Drop a dimension or measure to filter on' },
  { zone: 'segments', label: 'Segments', icon: ToggleLeftIcon, empty: 'Drop segments' },
]

/** The shelves for a query; `compact` for a notebook cell. */
export function QueryShelves({ cubes, value, onChange, disabled, compact }: Props & { compact?: boolean }) {
  const index = useMemo(() => memberIndex(cubes), [cubes])
  const drag = useDragging()
  const dragged = drag ? index.get(drag.member) : undefined
  const root = useRef<HTMLDivElement>(null)
  const [over, setOver] = useState<{ zone: Zone; at: number } | null>(null)
  // A member dropped on Filters: its editor is open until the filter is added or dismissed.
  const [pendingFilter, setPendingFilter] = useState<string | null>(null)

  const drop = (zone: Zone, at: number | undefined) => {
    setOver(null)
    const d = dragging
    setDragging(null)
    if (!d) return
    const m = index.get(d.member)
    if (!accepts(zone, m)) return
    const z = landing(zone, m)
    if (z === 'filters') {
      if (d.from === 'filters') onChange(moveWithin(value, 'filters', d.index, at ?? value.filters.length))
      else setPendingFilter(d.member)
      return
    }
    onChange(pruneOrder(place(value, d, z, z === zone ? at : undefined)))
  }

  /** A chip dragged off the shelves and dropped nowhere leaves the query. */
  const dragEnd = (e: React.DragEvent, zone: Zone, i: number) => {
    setDragging(null)
    setOver(null)
    // Browsers that report no position (0, 0) at drag end only remove via the palette or ×.
    if (e.dataTransfer.dropEffect !== 'none' || (!e.clientX && !e.clientY) || !root.current) return
    const r = root.current.getBoundingClientRect()
    const inside = e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom
    if (!inside) onChange(removeAt(value, zone, i))
  }

  const chipProps = (zone: Zone, i: number, member: string, count: number) => ({
    disabled,
    onDragStart: (e: React.DragEvent) => startDrag(e, { member, from: zone, index: i }, (e.currentTarget as HTMLElement).closest('[data-chip]')),
    onDragEnd: (e: React.DragEvent) => dragEnd(e, zone, i),
    onRemove: () => onChange(removeAt(value, zone, i)),
    onMove: (dir: -1 | 1) => {
      const to = i + dir
      if (to >= 0 && to < count) onChange(moveWithin(value, zone, i, dir > 0 ? to + 1 : to))
    },
  })

  const sortButton = (key: string | null) => {
    if (!key) return null
    const pos = value.order.findIndex((o) => o.member === key)
    const o = value.order[pos]
    const Icon = !o ? ArrowUpDownIcon : o.desc ? ArrowDownIcon : ArrowUpIcon
    const what = !o ? 'Not sorted' : o.desc ? 'Sorted descending' : 'Sorted ascending'
    return (
      <button
        type="button"
        disabled={disabled}
        onClick={() => onChange(cycleSort(value, key))}
        className={cn('flex items-center rounded-sm p-0.5 hover:bg-accent disabled:hover:bg-transparent', o ? 'text-foreground' : 'text-muted-foreground/60')}
        aria-label={`${what}: change the sort`}
        title={`${what} (click to change)`}
      >
        <Icon className="size-3" />
        {o && value.order.length > 1 && <span className="text-[9px] tabular-nums">{pos + 1}</span>}
      </button>
    )
  }

  const items = (zone: Zone): React.ReactNode[] => {
    switch (zone) {
      case 'dimensions':
      case 'measures':
      case 'segments': {
        const list = value[zone]
        return list.map((name, i) => {
          // A panel measure may carry a modifier (ei.co2:yoy): the chip is its measure's, with a menu for it.
          const m = index.get(zone === 'measures' ? baseMeasure(name) : name)
          return (
            <ShelfChip key={name} label={memberLabel(index, name)} title={m?.description || name} member={m} invalid={!m} {...chipProps(zone, i, name, list.length)}>
              {zone === 'measures' && takesModifiers(m) && (
                <ModifierPicker index={index} measure={name} disabled={disabled} onChange={(next) => onChange(replaceMeasure(value, name, next))} />
              )}
              {zone !== 'segments' && sortButton(name)}
            </ShelfChip>
          )
        })
      }
      case 'time':
        return value.timeDimensions.map((t, i) => (
          <ShelfChip key={t.dimension} label={memberLabel(index, t.dimension)} title={t.dimension} member={index.get(t.dimension)} invalid={!index.has(t.dimension)} {...chipProps('time', i, t.dimension, value.timeDimensions.length)}>
            <GranularitySelect value={t.granularity} onChange={(g) => onChange(setGranularity(value, t.dimension, g))} disabled={disabled} allowNone />
            <DateRange
              value={t.dateRange ?? []}
              disabled={disabled}
              onChange={(r) => onChange({ ...value, timeDimensions: value.timeDimensions.map((x, j) => (j === i ? { ...x, dateRange: r.length ? r : undefined } : x)) })}
            />
            {sortButton(t.granularity ? `${t.dimension}.${t.granularity}` : null)}
          </ShelfChip>
        ))
      case 'filters': {
        const chips = value.filters.map((f, i) => (
          <FilterShelfChip
            key={i}
            filter={f}
            index={index}
            cubes={cubes}
            onChange={(nf) => onChange({ ...value, filters: value.filters.map((x, j) => (j === i ? nf : x)) })}
            {...chipProps('filters', i, f.member, value.filters.length)}
          />
        ))
        if (pendingFilter) {
          const m = index.get(pendingFilter)
          chips.push(
            <FilterEditor
              key={`new:${pendingFilter}`}
              cubes={cubes}
              index={index}
              initial={{ member: pendingFilter, operator: operatorsFor(m)[0], values: [] }}
              trigger={`${memberLabel(index, pendingFilter)} …`}
              isNew
              defaultOpen
              onClose={() => setPendingFilter(null)}
              onSave={(f) => {
                onChange({ ...value, filters: [...value.filters, f] })
                setPendingFilter(null)
              }}
            />,
          )
        }
        return chips
      }
    }
  }

  return (
    <div ref={root} className={cn('grid text-xs', compact ? 'gap-1' : 'gap-1.5')}>
      {SHELVES.map((s) => {
        // Dragging: shelves that take it light up, the others fade.
        const valid = drag ? accepts(s.zone, dragged) : null
        const children = items(s.zone)
        const at = over?.zone === s.zone ? over.at : null
        return (
          <div key={s.zone} className="flex items-start gap-2">
            <span className={cn('flex shrink-0 items-center gap-1 pt-1.5 text-muted-foreground', compact ? 'w-20' : 'w-24')}>
              <s.icon className="size-3" /> {s.label}
            </span>
            {/* oxlint-disable-next-line jsx-a11y/no-static-element-interactions -- a drop target; its chips and the palette are the keyboard path */}
            <div
              aria-label={`${s.label} shelf`}
              className={cn(
                'flex min-w-0 flex-1 flex-wrap items-center gap-1 rounded-md border border-dashed px-1 py-1 transition-colors',
                compact ? 'min-h-8' : 'min-h-9',
                valid === true && 'border-run/60 bg-run/5',
                valid === true && at !== null && 'border-run bg-run/10',
                valid === false && 'opacity-40',
              )}
              onDragOver={(e) => {
                if (!isOurs(e) || !valid) return
                e.preventDefault()
                e.dataTransfer.dropEffect = drag?.from ? 'move' : 'copy'
                const next = insertionIndex(e, children.length)
                if (over?.zone !== s.zone || over.at !== next) setOver({ zone: s.zone, at: next })
              }}
              onDragLeave={(e) => {
                if (!e.currentTarget.contains(e.relatedTarget as Node | null) && over?.zone === s.zone) setOver(null)
              }}
              onDrop={(e) => {
                if (!isOurs(e)) return
                e.preventDefault()
                drop(s.zone, insertionIndex(e, children.length))
              }}
            >
              {children.flatMap((c, i) => (at === i ? [<InsertMark key="insert" />, c] : [c]))}
              {at === children.length && children.length > 0 && <InsertMark />}
              {!children.length && <span className="px-1 text-muted-foreground/70">{disabled ? 'None' : s.empty}</span>}
              {s.zone === 'filters' && !disabled && !pendingFilter && (
                <FilterEditor cubes={cubes} index={index} onSave={(f) => onChange({ ...value, filters: [...value.filters, f] })} />
              )}
            </div>
          </div>
        )
      })}
      <div className="flex items-center gap-2">
        <span className={cn('shrink-0 text-muted-foreground', compact ? 'w-20' : 'w-24')}>Limit</span>
        <Input
          type="number"
          min={0}
          inputMode="numeric"
          value={value.limit || ''}
          placeholder="none"
          disabled={disabled}
          onChange={(e) => onChange({ ...value, limit: Math.max(0, Math.floor(Number(e.target.value) || 0)) })}
          className="h-6 w-20 px-2 text-xs md:text-xs"
          aria-label="Row limit"
        />
      </div>
    </div>
  )
}

const InsertMark = () => <span className="h-5 w-0.5 shrink-0 rounded-full bg-run" aria-hidden />

/** Where in a shelf a drop lands: before the first chip the pointer is left of (or above), else the end. */
function insertionIndex(e: React.DragEvent, count: number): number {
  const chips = e.currentTarget.querySelectorAll<HTMLElement>('[data-chip]')
  for (let i = 0; i < chips.length && i < count; i++) {
    const r = chips[i].getBoundingClientRect()
    if (e.clientY < r.top || (e.clientY <= r.bottom && e.clientX < r.left + r.width / 2)) return i
  }
  return count
}

type ChipDnd = {
  disabled?: boolean
  onDragStart: (e: React.DragEvent) => void
  onDragEnd: (e: React.DragEvent) => void
  onRemove: () => void
  onMove: (dir: -1 | 1) => void
}

/** Keys on a chip's handle: Alt+←/→ moves it within its shelf, Delete or Backspace removes it. */
function handleKeys({ onRemove, onMove }: Pick<ChipDnd, 'onRemove' | 'onMove'>) {
  return (e: React.KeyboardEvent) => {
    if (e.key === 'Delete' || e.key === 'Backspace') {
      e.preventDefault()
      onRemove()
    } else if (e.altKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
      e.preventDefault()
      onMove(e.key === 'ArrowLeft' ? -1 : 1)
    }
  }
}

function ShelfChip({ label, title, member, invalid, children, disabled, onDragStart, onDragEnd, onRemove, onMove }: ChipDnd & {
  label: string
  title: string
  member: MemberInfo | undefined
  invalid?: boolean
  children?: React.ReactNode
}) {
  return (
    <Badge variant="outline" data-chip className={cn('h-auto min-h-6 gap-1 bg-background py-0.5 pr-0.5 pl-0.5 font-normal', invalid && 'border-destructive/50 text-destructive')}>
      <button
        type="button"
        draggable={!disabled}
        disabled={disabled}
        onDragStart={onDragStart}
        onDragEnd={onDragEnd}
        onKeyDown={handleKeys({ onRemove, onMove })}
        title={disabled ? title : `${title}\nDrag to move or off the shelves to remove · Alt+←/→ moves · Delete removes`}
        aria-label={label}
        className="flex cursor-grab items-center gap-1 rounded-sm px-1 py-0.5 focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:outline-none active:cursor-grabbing disabled:cursor-default"
      >
        {!disabled && <GripVerticalIcon className="size-3 text-muted-foreground/60" />}
        <MemberIcon member={member} />
        {label}
      </button>
      {children}
      {!disabled && (
        <button type="button" onClick={onRemove} className="rounded-sm p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground" aria-label={`Remove ${label}`}>
          <XIcon className="size-3" />
        </button>
      )}
    </Badge>
  )
}

/** A filter on the shelf: click to edit it, drag to reorder or remove it. */
function FilterShelfChip({ filter, index, cubes, onChange, ...dnd }: ChipDnd & {
  filter: CubeFilter
  index: Map<string, MemberInfo>
  cubes: Cube[]
  onChange: (f: CubeFilter) => void
}) {
  const text = filterText(index, filter)
  if (dnd.disabled) {
    return (
      <Badge variant="outline" data-chip className={cn('h-6 gap-1 font-normal', !index.has(filter.member) && 'border-destructive/50 text-destructive')} title={filter.member}>
        <FilterIcon className="size-3 text-muted-foreground" />{text}
      </Badge>
    )
  }
  return (
    <span data-chip className="flex items-center rounded-md">
      <button
        type="button"
        draggable
        onDragStart={dnd.onDragStart}
        onDragEnd={dnd.onDragEnd}
        onKeyDown={handleKeys(dnd)}
        className="cursor-grab rounded-sm py-1 text-muted-foreground/60 focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:outline-none active:cursor-grabbing"
        aria-label={`Move filter ${text}`}
        title="Drag to move or off the shelves to remove · Alt+←/→ moves · Delete removes"
      >
        <GripVerticalIcon className="size-3" />
      </button>
      <FilterEditor cubes={cubes} index={index} initial={filter} onSave={onChange} onRemove={dnd.onRemove} trigger={text} />
    </span>
  )
}

/** Palette and shelves side by side, for a notebook cell. */
export function CompactShelves(props: Props) {
  return (
    <div className={cn('grid gap-3', !props.disabled && 'sm:grid-cols-[13rem_1fr]')}>
      {!props.disabled && <MemberPalette {...props} compact className="max-h-72 rounded-md border" />}
      <QueryShelves {...props} compact />
    </div>
  )
}

/** "Shelves | List": which builder to show. */
export function BuilderModeToggle({ mode, onChange }: { mode: BuilderMode; onChange: (m: BuilderMode) => void }) {
  return (
    <ToggleGroup type="single" variant="outline" size="sm" value={mode} onValueChange={(v) => v && onChange(v as BuilderMode)} aria-label="Query builder">
      <ToggleGroupItem value="shelves" className="h-6 gap-1 px-2 text-[11px] font-normal data-[state=on]:font-medium" title="Drag members onto shelves">
        <LayoutListIcon className="size-3" /> Shelves
      </ToggleGroupItem>
      <ToggleGroupItem value="list" className="h-6 gap-1 px-2 text-[11px] font-normal data-[state=on]:font-medium" title="Tick members in a list">
        <ListChecksIcon className="size-3" /> List
      </ToggleGroupItem>
    </ToggleGroup>
  )
}
