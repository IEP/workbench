import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ArrowLeftIcon, BoxIcon, ChartLineIcon, CodeIcon, DatabaseIcon, EyeIcon, FileCodeIcon, LinkIcon, SearchIcon, TableIcon, WorkflowIcon } from 'lucide-react'
import { queryEvents, type TableInfo } from '@/lib/api'
import { cubesQuery, tablesQuery } from '@/lib/queries'
import {
  blankYaml, type ColumnMeasure, type CubeSpec, cubeNameFor, cubeSourceTables, cubeYamlFromSpec, defaultSpec, type DimensionType, guessPanelColumns,
  looksLikePanel, PANEL_ROLES, type PanelColumns, panelValuesSql, panelYaml, sqlStarterYaml,
} from '@/lib/cube-template'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { cn, formatCount } from '@/lib/utils'

const GROUPS: { kind: TableInfo['kind']; label: string; icon: typeof TableIcon }[] = [
  { kind: 'source', label: 'Imported data', icon: DatabaseIcon },
  { kind: 'analysis', label: 'Saved analyses', icon: WorkflowIcon },
  { kind: 'table', label: 'Other tables', icon: TableIcon },
  { kind: 'view', label: 'Views', icon: EyeIcon },
]
const TYPES: DimensionType[] = ['string', 'number', 'time', 'boolean']
const MEASURES: { value: ColumnMeasure; label: string }[] = [
  { value: 'none', label: '—' },
  { value: 'sum', label: 'sum' },
  { value: 'avg', label: 'average' },
  { value: 'min', label: 'min' },
  { value: 'max', label: 'max' },
  { value: 'count_distinct', label: 'count distinct' },
]

/**
 * The first step of a new cube: pick the table it describes (an import, a saved analysis, any table or
 * view), choose which columns become dimensions and which numbers get measures, and joins to existing
 * cubes. Produces the cube's YAML, which the editor then shows. Or start from SQL, or a blank cube.
 */
export function CubeSourcePicker({ wsId, onDone }: { wsId: number; onDone: (yaml: string) => void }) {
  const { data: tables = [], isLoading } = useQuery(tablesQuery(wsId))
  const { data: cubes = [] } = useQuery(cubesQuery(wsId))
  const sources = useMemo(() => cubeSourceTables(tables), [tables])
  const [search, setSearch] = useState('')
  const [spec, setSpec] = useState<CubeSpec | null>(null)
  const [panel, setPanel] = useState(false)
  const shown = sources.filter((t) => t.name.toLowerCase().includes(search.trim().toLowerCase()))
  const taken = cubes.map((c) => c.name)
  const table = spec ? sources.find((t) => t.name === spec.table) : undefined

  if (spec && panel && table) {
    return <PanelStep wsId={wsId} table={table} name={spec.name} title={spec.title} taken={taken} onBack={() => setPanel(false)} onDone={onDone} />
  }
  if (spec) {
    return (
      <ColumnsStep spec={spec} taken={taken} onChange={setSpec} onBack={() => setSpec(null)} onDone={onDone}
        panelHint={table ? (looksLikePanel(table) ? 'likely' : 'possible') : null} onPanel={() => setPanel(true)} />
    )
  }

  return (
    <div className="mx-auto w-full max-w-3xl px-6 py-8">
      <h1 className="text-lg font-semibold">New cube</h1>
      <p className="mt-1 text-sm text-muted-foreground">
        A cube describes one table for people who explore it without SQL: dimensions to group and filter by, measures to add up.
        Pick the table it's about.
      </p>
      <div className="relative mt-5">
        <SearchIcon className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search tables…" className="pl-8" autoFocus />
      </div>
      {isLoading ? (
        <div className="flex justify-center py-10"><Spinner /></div>
      ) : sources.length === 0 ? (
        <p className="py-10 text-center text-sm text-muted-foreground">There are no tables yet: import data first, or start from SQL below.</p>
      ) : (
        <div className="mt-4 grid gap-5">
          {GROUPS.map((g) => {
            const items = shown.filter((t) => t.kind === g.kind)
            if (!items.length) return null
            return (
              <section key={g.kind}>
                <h2 className="mb-1.5 flex items-center gap-1.5 text-xs font-medium tracking-wide text-muted-foreground uppercase">
                  <g.icon className="size-3.5" /> {g.label}
                </h2>
                <div className="grid gap-1.5">
                  {items.map((t) => {
                    const used = cubes.filter((c) => c.dependsOn.includes(t.name)).map((c) => c.name)
                    return (
                      <button
                        key={t.name}
                        type="button"
                        onClick={() => setSpec(defaultSpec(t, cubes))}
                        className="grid gap-1 rounded-lg border bg-card px-3 py-2.5 text-left transition-colors hover:border-run/60 hover:bg-accent/40"
                      >
                        <span className="flex items-center gap-2">
                          <span className="font-mono text-[13px] font-medium">{t.name}</span>
                          {t.rows != null && <span className="text-xs text-muted-foreground tabular">{formatCount(t.rows)} rows</span>}
                          {used.length > 0 && <Badge variant="outline" className="ml-auto gap-1 font-normal"><BoxIcon className="size-3" /> {used.join(', ')}</Badge>}
                        </span>
                        <span className="truncate font-mono text-[11.5px] text-muted-foreground">
                          {t.columns.slice(0, 8).map((c) => c.name).join(', ')}{t.columns.length > 8 ? `, +${t.columns.length - 8}` : ''}
                        </span>
                      </button>
                    )
                  })}
                </div>
              </section>
            )
          })}
          {shown.length === 0 && <p className="py-6 text-center text-sm text-muted-foreground">No table matches “{search}”.</p>}
        </div>
      )}
      <div className="mt-8 flex flex-wrap items-center gap-2 border-t pt-4 text-sm text-muted-foreground">
        <span>Or:</span>
        <Button size="sm" variant="outline" onClick={() => onDone(sqlStarterYaml(cubeNameFor('my_cube', taken)))}><CodeIcon /> Start from SQL</Button>
        <Button size="sm" variant="ghost" onClick={() => onDone(blankYaml(cubeNameFor('my_cube', taken), sources[0]?.name ?? 'my_table'))}>
          <FileCodeIcon /> Blank YAML
        </Button>
      </div>
    </div>
  )
}

function ColumnsStep({ spec, taken, onChange, onBack, onDone, panelHint, onPanel }: {
  spec: CubeSpec
  taken: string[]
  onChange: (s: CubeSpec) => void
  onBack: () => void
  onDone: (yaml: string) => void
  /** Whether the table may be a panel (one value per entity, year and measure); null: can't tell. */
  panelHint: 'likely' | 'possible' | null
  onPanel: () => void
}) {
  const setColumn = (i: number, patch: Partial<CubeSpec['columns'][number]>) =>
    onChange({ ...spec, columns: spec.columns.map((c, j) => (j === i ? { ...c, ...patch } : c)) })
  const nameProblem = !/^[A-Za-z_][A-Za-z0-9_]{0,62}$/.test(spec.name)
    ? 'Letters, digits and _, starting with a letter or _'
    : spec.name.toLowerCase() === 'new' ? '"new" is reserved'
      : taken.includes(spec.name) ? 'A cube already has this name' : null
  const timeDims = spec.columns.filter((c) => c.dimension && c.type === 'time')
  const dims = spec.columns.filter((c) => c.dimension).length
  const measures = 1 + spec.columns.filter((c) => c.measure !== 'none').length

  return (
    <div className="mx-auto w-full max-w-4xl px-6 py-8">
      <Button size="sm" variant="ghost" className="-ml-2" onClick={onBack}><ArrowLeftIcon /> Pick another table</Button>
      <h1 className="mt-2 text-lg font-semibold">
        New cube on <span className="font-mono">{spec.table}</span>
      </h1>
      {panelHint === 'likely' && (
        <div className="mt-3 flex items-center gap-3 rounded-lg border border-run/50 bg-run/5 px-3 py-2 text-sm">
          <ChartLineIcon className="size-4 shrink-0 text-run" />
          <span className="flex-1 text-xs text-muted-foreground">
            This looks like a long table: one value per entity, year and measure. As a panel, every measure is named and
            queries get year-on-year change, indexes, ranks and growth rates.
          </span>
          <Button size="sm" onClick={onPanel}>Make it a panel</Button>
        </div>
      )}
      <div className="mt-4 grid grid-cols-2 gap-3">
        <label className="grid gap-1 text-sm">
          <span className="text-xs text-muted-foreground">Cube name (members are written name.member; it can't change later)</span>
          <Input value={spec.name} onChange={(e) => onChange({ ...spec, name: e.target.value.trim() })} className="font-mono" aria-invalid={!!nameProblem} />
          {nameProblem && <span className="text-xs text-destructive">{nameProblem}</span>}
        </label>
        <label className="grid gap-1 text-sm">
          <span className="text-xs text-muted-foreground">Title</span>
          <Input value={spec.title} onChange={(e) => onChange({ ...spec, title: e.target.value })} />
        </label>
      </div>

      <h2 className="mt-6 mb-2 text-sm font-medium">Columns</h2>
      <p className="mb-2 text-xs text-muted-foreground">
        Dimensions are what people group and filter by. A measure adds the column up; every cube also gets a row count.
      </p>
      <div className="overflow-hidden rounded-lg border">
        <table className="w-full text-sm">
          <thead className="bg-muted/40 text-xs text-muted-foreground">
            <tr>
              <th className="px-3 py-1.5 text-left font-medium">Column</th>
              <th className="px-3 py-1.5 text-left font-medium">Dimension</th>
              <th className="px-3 py-1.5 text-left font-medium">Type</th>
              <th className="px-3 py-1.5 text-left font-medium">Measure</th>
            </tr>
          </thead>
          <tbody>
            {spec.columns.map((c, i) => (
              <tr key={c.column} className="border-t">
                <td className="px-3 py-1.5">
                  <div className="font-mono text-[12.5px]">{c.column}</div>
                  <div className="text-[11px] text-muted-foreground">{c.duckType}</div>
                </td>
                <td className="px-3 py-1.5">
                  <Checkbox checked={c.dimension} onCheckedChange={(v) => setColumn(i, { dimension: v === true })} aria-label={`${c.column} as a dimension`} />
                </td>
                <td className="px-3 py-1.5">
                  <Select value={c.type} onValueChange={(v) => setColumn(i, { type: v as DimensionType })} disabled={!c.dimension}>
                    <SelectTrigger size="sm" className="h-7 w-28 text-xs" aria-label={`${c.column} type`}><SelectValue /></SelectTrigger>
                    <SelectContent>{TYPES.map((t) => <SelectItem key={t} value={t}>{t}</SelectItem>)}</SelectContent>
                  </Select>
                </td>
                <td className="px-3 py-1.5">
                  <Select value={c.measure} onValueChange={(v) => setColumn(i, { measure: v as ColumnMeasure })}>
                    <SelectTrigger size="sm" className={cn('h-7 w-36 text-xs', c.measure === 'none' && 'text-muted-foreground')} aria-label={`${c.column} measure`}><SelectValue /></SelectTrigger>
                    <SelectContent>{MEASURES.map((m) => <SelectItem key={m.value} value={m.value}>{m.label}</SelectItem>)}</SelectContent>
                  </Select>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {spec.joins.length > 0 && (
        <>
          <h2 className="mt-6 mb-2 flex items-center gap-1.5 text-sm font-medium"><LinkIcon className="size-3.5" /> Joins</h2>
          <p className="mb-2 text-xs text-muted-foreground">These columns point to existing cubes: join them to break this cube's measures down by their dimensions.</p>
          <div className="grid gap-1.5">
            {spec.joins.map((j, i) => (
              <label key={j.cube} className="flex items-center gap-2 text-sm">
                <Checkbox
                  checked={j.selected}
                  onCheckedChange={(v) => onChange({ ...spec, joins: spec.joins.map((x, k) => (k === i ? { ...x, selected: v === true } : x)) })}
                />
                <span className="font-mono text-[12.5px]">{j.column}</span> → <span className="font-mono text-[12.5px]">{j.cube}.{j.key}</span>
              </label>
            ))}
          </div>
        </>
      )}

      {timeDims.length > 0 && (
        <>
          <h2 className="mt-6 mb-2 text-sm font-medium">Speed up (optional)</h2>
          <div className="flex items-center gap-2 text-sm">
            <span className="text-xs text-muted-foreground">Keep a daily rollup by</span>
            <Select value={spec.rollupBy ?? 'none'} onValueChange={(v) => onChange({ ...spec, rollupBy: v === 'none' ? null : v })}>
              <SelectTrigger size="sm" className="h-7 w-44 text-xs" aria-label="Rollup time dimension"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="none">no rollup</SelectItem>
                {timeDims.map((d) => <SelectItem key={d.member} value={d.member}>{d.column}</SelectItem>)}
              </SelectContent>
            </Select>
            <span className="text-xs text-muted-foreground">Answers daily, weekly, monthly… totals without reading every row; refreshed hourly.</span>
          </div>
        </>
      )}

      <div className="mt-8 flex items-center gap-3 border-t pt-4">
        <Button onClick={() => onDone(cubeYamlFromSpec(spec))} disabled={!!nameProblem}>
          Continue to review
        </Button>
        <span className="text-xs text-muted-foreground">
          {dims} dimension{dims === 1 ? '' : 's'}, {measures} measure{measures === 1 ? '' : 's'}. You can fine-tune it before creating it.
        </span>
        {panelHint === 'possible' && (
          <Button size="sm" variant="ghost" className="ml-auto" onClick={onPanel} title="One value per entity, year and measure">
            <ChartLineIcon /> Make it a panel instead
          </Button>
        )}
      </div>
    </div>
  )
}

/** A panel instead of a plain cube: which column is the entity, the year, the measure name, the value and the unit. */
function PanelStep({ wsId, table, name: initialName, title, taken, onBack, onDone }: {
  wsId: number
  table: TableInfo
  name: string
  title: string
  taken: string[]
  onBack: () => void
  onDone: (yaml: string) => void
}) {
  const [cols, setCols] = useState<PanelColumns>(() => guessPanelColumns(table))
  const [name, setName] = useState(initialName)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const missing = PANEL_ROLES.filter((r) => !r.optional && !cols[r.role])
  const nameProblem = !/^[A-Za-z_][A-Za-z0-9_]{0,62}$/.test(name) ? 'Letters, digits and _, starting with a letter or _' : taken.includes(name) ? 'A cube already has this name' : null

  // Lists the measure values from the data, so each one is a named measure in the query builder.
  const create = async () => {
    setBusy(true)
    setError(null)
    try {
      const rows: unknown[][] = []
      for await (const e of queryEvents(wsId, { sql: panelValuesSql(table.name, cols), limit: 2000, queryId: crypto.randomUUID() }, new AbortController().signal)) {
        if (e.type === 'rows') rows.push(...e.rows)
        if (e.type === 'error') throw new Error(e.message)
      }
      onDone(panelYaml(name, title, table.name, cols, rows.map((r) => ({ from: String(r[0]), unit: r[1] == null ? null : String(r[1]) }))))
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="mx-auto w-full max-w-3xl px-6 py-8">
      <Button size="sm" variant="ghost" className="-ml-2" onClick={onBack}><ArrowLeftIcon /> Back to columns</Button>
      <h1 className="mt-2 text-lg font-semibold">New panel on <span className="font-mono">{table.name}</span></h1>
      <p className="mt-1 text-sm text-muted-foreground">
        One value per entity, year and measure. The panel gets an entity and a year dimension, and a measure for every value of the measure column.
      </p>
      <label className="mt-4 grid max-w-sm gap-1 text-sm">
        <span className="text-xs text-muted-foreground">Cube name</span>
        <Input value={name} onChange={(e) => setName(e.target.value.trim())} className="font-mono" aria-invalid={!!nameProblem} />
        {nameProblem && <span className="text-xs text-destructive">{nameProblem}</span>}
      </label>
      <div className="mt-4 grid gap-2">
        {PANEL_ROLES.map((r) => (
          <div key={r.role} className="flex items-center gap-3 text-sm">
            <span className="w-32 shrink-0">{r.label}</span>
            <Select value={cols[r.role] || 'none'} onValueChange={(v) => setCols({ ...cols, [r.role]: v === 'none' ? '' : v })}>
              <SelectTrigger size="sm" className="h-7 w-56 font-mono text-xs" aria-label={`${r.label} column`}><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="none">—</SelectItem>
                {table.columns.map((c) => <SelectItem key={c.name} value={c.name}>{c.name}</SelectItem>)}
              </SelectContent>
            </Select>
            <span className="text-xs text-muted-foreground">{r.hint}</span>
          </div>
        ))}
      </div>
      {error && <p className="mt-3 text-sm text-destructive">{error}</p>}
      <div className="mt-8 flex items-center gap-3 border-t pt-4">
        <Button onClick={() => void create()} disabled={busy || missing.length > 0 || !!nameProblem}>
          {busy && <Spinner />} Continue to review
        </Button>
        <span className="text-xs text-muted-foreground">
          {missing.length ? `Pick the ${missing.map((r) => r.label.toLowerCase()).join(', ')} column.` : 'Mark intensities and shares additive: false in the YAML next.'}
        </span>
      </div>
    </div>
  )
}
