import { useId, useMemo, useState } from 'react'
import {
  ArrowDownIcon, ArrowUpIcon, BoxIcon, CalendarIcon, ChevronRightIcon, FilterIcon, PlusIcon, SearchIcon, SigmaIcon, TagIcon, XIcon,
} from 'lucide-react'
import type { Cube, CubeFilter, CubeOperator, CubeQuery, Granularity } from '@/lib/api'
import {
  GRANULARITIES, OPERATOR_LABELS, type MemberInfo, memberIndex, operatorsFor, outputKeys, pruneOrder, valueArity,
} from '@/lib/cube'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from '@/components/ui/select'
import { cn } from '@/lib/utils'

/**
 * Builds a cube query: members picked by cube (measures, dimensions, time dimensions with a
 * granularity, segments), filters, date ranges, sort and limit. Controlled over a CubeQuery. Explore
 * lays out MemberPicker and QueryControls itself; a notebook cell uses the compact QueryBuilder.
 */

type Props = { cubes: Cube[]; value: CubeQuery; onChange: (q: CubeQuery) => void; disabled?: boolean }

const NO_GRANULARITY = 'none'
const DEFAULT_GRANULARITY: Granularity = 'month'
const short = (name: string) => name.slice(name.indexOf('.') + 1)

/** A member's display name: its title, else its name without the cube. */
function memberLabel(index: Map<string, MemberInfo>, name: string) {
  const m = index.get(name)
  if (m) return m.title || short(name)
  // An output key of a time dimension: cube.member.granularity.
  const dot = name.lastIndexOf('.')
  const base = index.get(name.slice(0, dot))
  return base ? `${base.title || short(base.name)} (${name.slice(dot + 1)})` : name
}

function isSelected(q: CubeQuery, m: MemberInfo) {
  if (m.kind === 'measure') return q.measures.includes(m.name)
  if (m.kind === 'segment') return q.segments.includes(m.name)
  if (m.type === 'time') return q.timeDimensions.some((t) => t.dimension === m.name && t.granularity)
  return q.dimensions.includes(m.name)
}

const toggle = (list: string[], name: string, on: boolean) => (on ? (list.includes(name) ? list : [...list, name]) : list.filter((x) => x !== name))

function setSelected(q: CubeQuery, m: MemberInfo, on: boolean): CubeQuery {
  if (m.kind === 'measure') return pruneOrder({ ...q, measures: toggle(q.measures, m.name, on) })
  if (m.kind === 'segment') return { ...q, segments: toggle(q.segments, m.name, on) }
  if (m.type !== 'time') return pruneOrder({ ...q, dimensions: toggle(q.dimensions, m.name, on) })
  const existing = q.timeDimensions.find((t) => t.dimension === m.name)
  let timeDimensions = q.timeDimensions
  if (on && !existing) timeDimensions = [...timeDimensions, { dimension: m.name, granularity: DEFAULT_GRANULARITY }]
  else if (on && existing) timeDimensions = timeDimensions.map((t) => (t === existing ? { ...t, granularity: t.granularity ?? DEFAULT_GRANULARITY } : t))
  // Unticked: a date range alone still limits the rows, so it stays.
  else if (existing?.dateRange?.some(Boolean)) timeDimensions = timeDimensions.map((t) => (t === existing ? { ...t, granularity: undefined } : t))
  else timeDimensions = timeDimensions.filter((t) => t.dimension !== m.name)
  return pruneOrder({ ...q, timeDimensions })
}

/** Changes a time dimension's granularity; a sort on it follows. */
function setGranularity(q: CubeQuery, dimension: string, granularity: Granularity | undefined): CubeQuery {
  const old = q.timeDimensions.find((t) => t.dimension === dimension)?.granularity
  const timeDimensions = q.timeDimensions.map((t) => (t.dimension === dimension ? { ...t, granularity } : t))
  const order = granularity && old ? q.order.map((o) => (o.member === `${dimension}.${old}` ? { ...o, member: `${dimension}.${granularity}` } : o)) : q.order
  return pruneOrder({ ...q, timeDimensions, order })
}

// ---- the member picker --------------------------------------------------------

/** Members grouped by cube, searchable; ticking one adds it to the query. */
export function MemberPicker({ cubes, value, onChange, disabled, className }: Props & { className?: string }) {
  const [search, setSearch] = useState('')
  const term = search.trim().toLowerCase()
  const matches = (m: { name: string; title: string; description: string }) =>
    !term || m.name.toLowerCase().includes(term) || m.title.toLowerCase().includes(term) || m.description.toLowerCase().includes(term)
  const index = useMemo(() => memberIndex(cubes), [cubes])
  return (
    <div className={cn('flex min-h-0 flex-col', className)}>
      <div className="relative p-2">
        <SearchIcon className="pointer-events-none absolute top-1/2 left-4 size-3.5 -translate-y-1/2 text-muted-foreground" />
        <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search members…" className="h-8 pl-7 text-sm" aria-label="Search members" />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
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
                <div key={g.title} className="mt-1">
                  <div className="px-1.5 py-1 text-[10.5px] font-medium tracking-wide text-muted-foreground uppercase">{g.title}</div>
                  {g.members.map((m) => (
                    <MemberRow key={m.name} member={index.get(m.name)!} value={value} onChange={onChange} disabled={disabled} />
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

function CubeGroup({ cube, forceOpen, defaultOpen, children }: { cube: Cube; forceOpen: boolean; defaultOpen: boolean; children: React.ReactNode }) {
  const [open, setOpen] = useState(defaultOpen)
  const shown = forceOpen || open
  return (
    <Collapsible open={shown} onOpenChange={setOpen} className="border-b py-1 last:border-b-0">
      <CollapsibleTrigger className="flex w-full items-center gap-1.5 rounded-md px-1 py-1.5 text-left text-[13px] font-medium hover:bg-accent" title={cube.description || cube.name}>
        <ChevronRightIcon className={cn('size-3.5 text-muted-foreground transition-transform', shown && 'rotate-90')} />
        <BoxIcon className="size-3.5 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate">{cube.title || cube.name}</span>
        {cube.title && cube.title !== cube.name && <span className="font-mono text-[10.5px] font-normal text-muted-foreground">{cube.name}</span>}
      </CollapsibleTrigger>
      <CollapsibleContent>{children}</CollapsibleContent>
    </Collapsible>
  )
}

const KIND_ICON = { measure: SigmaIcon, dimension: TagIcon, segment: FilterIcon } as const

function MemberRow({ member: m, value, onChange, disabled }: { member: MemberInfo; value: CubeQuery; onChange: (q: CubeQuery) => void; disabled?: boolean }) {
  const id = useId()
  const checked = isSelected(value, m)
  const time = m.kind === 'dimension' && m.type === 'time'
  const Icon = time ? CalendarIcon : KIND_ICON[m.kind]
  const granularity = value.timeDimensions.find((t) => t.dimension === m.name)?.granularity
  return (
    <div className="rounded-md hover:bg-accent/60">
      <div className="flex items-start gap-2 px-1.5 py-1" title={m.name}>
        <Checkbox id={id} className="mt-0.5" checked={checked} disabled={disabled} onCheckedChange={(c) => onChange(setSelected(value, m, c === true))} />
        <label htmlFor={id} className="min-w-0 flex-1 cursor-pointer">
          <span className="flex items-center gap-1.5 text-[13px] leading-tight">
            <Icon className={cn('size-3 shrink-0', m.kind === 'measure' ? 'text-run' : 'text-muted-foreground')} />
            <span className="truncate">{m.title || short(m.name)}</span>
            <span className="ml-auto shrink-0 font-mono text-[10px] text-muted-foreground">{m.kind === 'segment' ? '' : m.type}</span>
          </span>
          {m.description && <span className="mt-0.5 line-clamp-2 block text-[11px] leading-snug text-muted-foreground">{m.description}</span>}
        </label>
      </div>
      {time && checked && (
        <div className="pb-1.5 pl-7">
          <GranularitySelect value={granularity} onChange={(g) => onChange(setGranularity(value, m.name, g ?? DEFAULT_GRANULARITY))} disabled={disabled} allowNone={false} />
        </div>
      )}
    </div>
  )
}

function GranularitySelect({ value, onChange, disabled, allowNone }: { value?: Granularity; onChange: (g: Granularity | undefined) => void; disabled?: boolean; allowNone: boolean }) {
  return (
    <Select value={value ?? NO_GRANULARITY} onValueChange={(v) => onChange(v === NO_GRANULARITY ? undefined : (v as Granularity))} disabled={disabled}>
      <SelectTrigger size="sm" className="h-6 gap-1 px-2 text-xs data-[size=sm]:h-6" aria-label="Granularity"><SelectValue /></SelectTrigger>
      <SelectContent>
        {allowNone && <SelectItem value={NO_GRANULARITY}>no grouping</SelectItem>}
        {GRANULARITIES.map((g) => <SelectItem key={g} value={g}>by {g}</SelectItem>)}
      </SelectContent>
    </Select>
  )
}

// ---- the rest of the query ------------------------------------------------------

/**
 * Time dimensions (granularity and date range), filters, sort and limit. With `showSelection` it also
 * lists the picked measures, dimensions and segments, with a popover to pick more (the compact form).
 */
export function QueryControls({ cubes, value, onChange, disabled, showSelection }: Props & { showSelection?: boolean }) {
  const index = useMemo(() => memberIndex(cubes), [cubes])
  const remove = (name: string) => {
    const m = index.get(name)
    if (m) return onChange(setSelected(value, m, false))
    // A member no cube has any more: drop it wherever it is.
    onChange(pruneOrder({ ...value, measures: toggle(value.measures, name, false), dimensions: toggle(value.dimensions, name, false), segments: toggle(value.segments, name, false) }))
  }
  const selection = [...value.measures, ...value.dimensions, ...value.segments]
  return (
    <div className="grid gap-2 text-xs">
      {showSelection && (
        <Row label="Show">
          {selection.map((name) => {
            const m = index.get(name)
            const Icon = m ? KIND_ICON[m.kind] : TagIcon
            return (
              <Chip key={name} title={m?.description || name} onRemove={disabled ? undefined : () => remove(name)} invalid={!m}>
                <Icon className={cn('size-3', m?.kind === 'measure' ? 'text-run' : 'text-muted-foreground')} />
                {memberLabel(index, name)}
              </Chip>
            )
          })}
          {!disabled && (
            <Popover>
              <PopoverTrigger asChild>
                <Button size="xs" variant="outline" className="h-6 border-dashed"><PlusIcon /> Members</Button>
              </PopoverTrigger>
              <PopoverContent align="start" className="flex h-96 w-80 flex-col p-0">
                <MemberPicker cubes={cubes} value={value} onChange={onChange} className="h-full" />
              </PopoverContent>
            </Popover>
          )}
          {disabled && !selection.length && <span className="text-muted-foreground">Nothing picked</span>}
        </Row>
      )}
      {value.timeDimensions.length > 0 && (
        <Row label="Time">
          {value.timeDimensions.map((t) => (
            <div key={t.dimension} className={cn('flex items-center gap-1 rounded-md border bg-background py-0.5 pr-0.5 pl-2', !index.has(t.dimension) && 'border-destructive/50')}>
              <CalendarIcon className="size-3 text-muted-foreground" />
              <span title={t.dimension}>{memberLabel(index, t.dimension)}</span>
              <GranularitySelect value={t.granularity} onChange={(g) => onChange(setGranularity(value, t.dimension, g))} disabled={disabled} allowNone />
              <DateRange
                value={t.dateRange ?? []}
                disabled={disabled}
                onChange={(r) => onChange({ ...value, timeDimensions: value.timeDimensions.map((x) => (x === t ? { ...x, dateRange: r.some(Boolean) ? r : undefined } : x)) })}
              />
              {!disabled && (
                <Button size="icon-xs" variant="ghost" aria-label={`Remove ${t.dimension}`} onClick={() => onChange(pruneOrder({ ...value, timeDimensions: value.timeDimensions.filter((x) => x !== t) }))}>
                  <XIcon />
                </Button>
              )}
            </div>
          ))}
        </Row>
      )}
      <Row label="Filter">
        {value.filters.map((f, i) => (
          <FilterChip
            key={i}
            index={index}
            cubes={cubes}
            filter={f}
            disabled={disabled}
            onChange={(nf) => onChange({ ...value, filters: value.filters.map((x, j) => (j === i ? nf : x)) })}
            onRemove={() => onChange({ ...value, filters: value.filters.filter((_, j) => j !== i) })}
          />
        ))}
        {!disabled && <FilterEditor cubes={cubes} index={index} onSave={(f) => onChange({ ...value, filters: [...value.filters, f] })} />}
        {disabled && !value.filters.length && <span className="text-muted-foreground">None</span>}
      </Row>
      <Row label="Sort">
        <SortPicker index={index} value={value} onChange={onChange} disabled={disabled} />
        <span className="ml-3 text-muted-foreground">Limit</span>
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
      </Row>
    </div>
  )
}

/** The compact builder, for a notebook cell: everything in a few rows. */
export function QueryBuilder(props: Props) {
  return <QueryControls {...props} showSelection />
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-start gap-2">
      <span className="w-10 shrink-0 pt-1 text-muted-foreground">{label}</span>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1">{children}</div>
    </div>
  )
}

function Chip({ children, title, onRemove, invalid, onClick }: { children: React.ReactNode; title?: string; onRemove?: () => void; invalid?: boolean; onClick?: () => void }) {
  return (
    <Badge variant="outline" className={cn('h-6 gap-1 pr-0.5 font-normal', !onRemove && 'pr-2', invalid && 'border-destructive/50 text-destructive')} title={title}>
      {onClick ? <button type="button" className="flex items-center gap-1" onClick={onClick}>{children}</button> : children}
      {onRemove && (
        <button type="button" onClick={onRemove} className="rounded-sm p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground" aria-label="Remove">
          <XIcon className="size-3" />
        </button>
      )}
    </Badge>
  )
}

/** From and to, both included. A half-filled range stays here until it has both ends (or neither). */
function DateRange({ value, onChange, disabled }: { value: string[]; onChange: (r: string[]) => void; disabled?: boolean }) {
  const [draft, setDraft] = useState(value)
  const [seen, setSeen] = useState(value)
  if (seen !== value) {
    setSeen(value)
    setDraft(value)
  }
  const [from = '', to = ''] = draft
  const set = (r: string[]) => {
    setDraft(r)
    if (r.every(Boolean)) onChange(r)
    else if (!r.some(Boolean)) onChange([])
  }
  const cls = 'h-6 w-[8.5rem] px-1.5 text-xs md:text-xs'
  return (
    <span className="flex items-center gap-1">
      <Input type="date" value={from} onChange={(e) => set([e.target.value, to])} disabled={disabled} className={cls} aria-label="From" />
      <span className="text-muted-foreground">–</span>
      <Input type="date" value={to} onChange={(e) => set([from, e.target.value])} disabled={disabled} className={cls} aria-label="To (included)" />
    </span>
  )
}

function SortPicker({ index, value, onChange, disabled }: { index: Map<string, MemberInfo>; value: CubeQuery; onChange: (q: CubeQuery) => void; disabled?: boolean }) {
  const keys = outputKeys(value)
  const current = value.order[0]
  const NONE = '__none'
  return (
    <>
      <Select
        value={current?.member ?? NONE}
        onValueChange={(v) => onChange({ ...value, order: v === NONE ? [] : [{ member: v, desc: current?.desc ?? true }] })}
        disabled={disabled || !keys.length}
      >
        <SelectTrigger size="sm" className="h-6 max-w-56 gap-1 px-2 text-xs data-[size=sm]:h-6" aria-label="Sort by"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value={NONE}>default</SelectItem>
          {keys.map((k) => <SelectItem key={k} value={k}>{memberLabel(index, k)}</SelectItem>)}
        </SelectContent>
      </Select>
      {current && (
        <Button
          size="icon-xs"
          variant="ghost"
          disabled={disabled}
          aria-label={current.desc ? 'Descending' : 'Ascending'}
          title={current.desc ? 'Descending' : 'Ascending'}
          onClick={() => onChange({ ...value, order: [{ ...current, desc: !current.desc }, ...value.order.slice(1)] })}
        >
          {current.desc ? <ArrowDownIcon /> : <ArrowUpIcon />}
        </Button>
      )}
    </>
  )
}

// ---- filters ----------------------------------------------------------------------

function filterText(index: Map<string, MemberInfo>, f: CubeFilter) {
  const n = valueArity(f.operator)
  const values = n === 0 ? '' : n === 2 ? ` ${f.values[0] ?? '…'} and ${f.values[1] ?? '…'}` : ` ${f.values.join(', ') || '…'}`
  return `${memberLabel(index, f.member)} ${OPERATOR_LABELS[f.operator]}${values}`
}

function FilterChip({ index, cubes, filter, onChange, onRemove, disabled }: {
  index: Map<string, MemberInfo>
  cubes: Cube[]
  filter: CubeFilter
  onChange: (f: CubeFilter) => void
  onRemove: () => void
  disabled?: boolean
}) {
  const text = filterText(index, filter)
  if (disabled) return <Chip title={filter.member} invalid={!index.has(filter.member)}><FilterIcon className="size-3 text-muted-foreground" />{text}</Chip>
  return <FilterEditor cubes={cubes} index={index} initial={filter} onSave={onChange} onRemove={onRemove} trigger={text} />
}

/** A popover to add a filter, or (with `initial`) to change one. */
function FilterEditor({ cubes, index, initial, onSave, onRemove, trigger }: {
  cubes: Cube[]
  index: Map<string, MemberInfo>
  initial?: CubeFilter
  onSave: (f: CubeFilter) => void
  onRemove?: () => void
  trigger?: string
}) {
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState<CubeFilter>(initial ?? { member: '', operator: 'equals', values: [] })
  // A value typed but not yet added with Enter still counts.
  const [pending, setPending] = useState('')
  const member = index.get(draft.member)
  const ops = operatorsFor(member)
  const arity = valueArity(draft.operator)
  const withPending = (f: CubeFilter): CubeFilter =>
    arity === 'many' && pending.trim() && !f.values.includes(pending.trim()) ? { ...f, values: [...f.values, pending.trim()] } : f
  const ready = !!draft.member && (arity === 0 || (arity === 'many' ? withPending(draft).values.length > 0 : draft.values.filter(Boolean).length === arity))
  const onOpenChange = (o: boolean) => {
    // Opening starts from the filter as it is now (or a blank one).
    if (o) {
      setDraft(initial ?? { member: '', operator: 'equals', values: [] })
      setPending('')
    }
    setOpen(o)
  }
  const setMember = (name: string) => {
    const nextOps = operatorsFor(index.get(name))
    setDraft((d) => (nextOps.includes(d.operator) ? { ...d, member: name } : { member: name, operator: nextOps[0], values: [] }))
  }
  const setOperator = (op: CubeOperator) => {
    const n = valueArity(op)
    setDraft((d) => ({ ...d, operator: op, values: n === 0 ? [] : n === 'many' ? d.values : d.values.slice(0, n) }))
  }
  const dateInput = member?.type === 'time' || draft.operator === 'in_date_range' || draft.operator === 'before_date' || draft.operator === 'after_date'
  const numeric = member?.kind === 'measure' || member?.type === 'number'

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger asChild>
        {trigger ? (
          <Badge asChild variant="outline" className={cn('h-6 cursor-pointer gap-1 font-normal hover:bg-accent', !index.has(initial!.member) && 'border-destructive/50 text-destructive')}>
            <button type="button" title={initial!.member}><FilterIcon className="size-3 text-muted-foreground" />{trigger}</button>
          </Badge>
        ) : (
          <Button size="xs" variant="outline" className="h-6 border-dashed"><PlusIcon /> Filter</Button>
        )}
      </PopoverTrigger>
      <PopoverContent align="start" className="grid w-80 gap-2 p-3 text-xs">
        <Select value={draft.member} onValueChange={setMember}>
          <SelectTrigger size="sm" className="w-full text-xs" aria-label="Member"><SelectValue placeholder="Member…" /></SelectTrigger>
          <SelectContent>
            {cubes.map((c) => (
              <SelectGroup key={c.name}>
                <SelectLabel>{c.title || c.name}</SelectLabel>
                {[...c.dimensions, ...c.measures].map((m) => (
                  <SelectItem key={m.name} value={m.name}>{m.title || short(m.name)} <span className="font-mono text-[10px] text-muted-foreground">{m.name}</span></SelectItem>
                ))}
              </SelectGroup>
            ))}
          </SelectContent>
        </Select>
        <Select value={draft.operator} onValueChange={(v) => setOperator(v as CubeOperator)} disabled={!draft.member}>
          <SelectTrigger size="sm" className="w-full text-xs" aria-label="Operator"><SelectValue /></SelectTrigger>
          <SelectContent>
            {ops.map((op) => <SelectItem key={op} value={op}>{OPERATOR_LABELS[op]}</SelectItem>)}
          </SelectContent>
        </Select>
        {arity === 2 && <DateRange value={draft.values} onChange={(values) => setDraft((d) => ({ ...d, values }))} />}
        {arity === 1 && (
          <Input
            type={dateInput ? 'date' : numeric ? 'number' : 'text'}
            value={draft.values[0] ?? ''}
            onChange={(e) => setDraft((d) => ({ ...d, values: e.target.value ? [e.target.value] : [] }))}
            className="h-8 text-xs md:text-xs"
            aria-label="Value"
          />
        )}
        {arity === 'many' && <ValuesInput values={draft.values} onChange={(values) => setDraft((d) => ({ ...d, values }))} text={pending} onText={setPending} type={dateInput ? 'date' : numeric ? 'number' : 'text'} />}
        <p className="text-[11px] text-muted-foreground">Values are sent as query parameters, never written into the SQL.</p>
        <div className="flex items-center gap-1">
          {onRemove && <Button size="xs" variant="ghost" className="text-destructive" onClick={() => { onRemove(); setOpen(false) }}>Remove</Button>}
          <Button size="xs" className="ml-auto" disabled={!ready} onClick={() => { onSave(withPending(draft)); setOpen(false) }}>{initial ? 'Update' : 'Add filter'}</Button>
        </div>
      </PopoverContent>
    </Popover>
  )
}

/** Any number of values: Enter adds the one typed. */
function ValuesInput({ values, onChange, text, onText: setText, type }: {
  values: string[]
  onChange: (v: string[]) => void
  text: string
  onText: (t: string) => void
  type: string
}) {
  const add = () => {
    const v = text.trim()
    if (v && !values.includes(v)) onChange([...values, v])
    setText('')
  }
  return (
    <div className="grid gap-1">
      {values.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {values.map((v) => (
            <Chip key={v} onRemove={() => onChange(values.filter((x) => x !== v))}>{v}</Chip>
          ))}
        </div>
      )}
      <Input
        type={type}
        value={text}
        placeholder={values.length ? 'Another value… (Enter)' : 'A value… (Enter to add)'}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault()
            add()
          }
        }}
        className="h-8 text-xs md:text-xs"
        aria-label="Values"
      />
    </div>
  )
}
