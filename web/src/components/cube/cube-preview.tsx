import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { AlertCircleIcon, ChevronDownIcon, CompassIcon, RefreshCwIcon } from 'lucide-react'
import type { Cube, CubeQuery, Granularity } from '@/lib/api'
import { cubeQueryJson, EMPTY_QUERY, GRANULARITIES, runCubeQuery, useCompiled } from '@/lib/cube'
import { cancelQuery, useQueryResult } from '@/lib/query-runner'
import { ResultGrid } from '@/components/result-grid'
import { CubeNotes, PreAggregationBadge } from '@/components/cube/pre-aggregation-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { cn } from '@/lib/utils'

/** Measures shown in the totals; more would crowd the strip (Explore has them all). */
const MAX_TOTALS = 8
const BREAKDOWN_ROWS = 50

/**
 * What the model returns: every measure over the whole cube, and the measures broken down by one
 * dimension (top rows). For unsaved edits it previews the YAML as it is now (draft), so a change can
 * be checked before it's saved; the SQL runs read-only like any query.
 */
export function CubePreview({ wsId, cube, yaml, draft, ready }: {
  wsId: number
  /** The model as it is now (validated draft, or the stored cube). */
  cube: Cube
  yaml: string
  /** Preview yaml rather than the stored cube (unsaved edits, or a new cube). */
  draft: boolean
  /** The YAML on screen validates: only then can it be previewed. */
  ready: boolean
}) {
  const [open, setOpen] = useState(true)
  const measures = useMemo(() => cube.measures.map((m) => m.name), [cube])
  // A panel's non-additive measures (intensities, shares) can't be totalled over every entity.
  const totalled = useMemo(() => cube.measures.filter((m) => !m.nonAdditive).slice(0, MAX_TOTALS), [cube])
  const dims = cube.dimensions
  const firstBy = (dims.find((d) => d.type === 'string') ?? dims.find((d) => d.type === 'time') ?? dims[0])?.name ?? ''
  const [by, setBy] = useState(firstBy)
  const byDim = dims.find((d) => d.name === by) ?? dims.find((d) => d.name === firstBy)
  const [grain, setGrain] = useState<Granularity>('month')

  const totalsKey = `cube-preview:${wsId}:${cube.name}:totals`
  const byKey = `cube-preview:${wsId}:${cube.name}:by`
  const totals = useQueryResult(totalsKey)
  const breakdown = useQueryResult(byKey)
  const compiledTotals = useCompiled(totalsKey)
  const compiledBy = useCompiled(byKey)

  const totalsQuery = useMemo<CubeQuery>(() => ({ ...EMPTY_QUERY, measures: totalled.map((m) => m.name) }), [totalled])
  const byQuery = useMemo<CubeQuery | null>(() => {
    if (!byDim) return null
    const q: CubeQuery = { ...EMPTY_QUERY, measures, limit: BREAKDOWN_ROWS }
    if (byDim.type === 'time') return { ...q, timeDimensions: [{ dimension: byDim.name, granularity: grain }], order: [{ member: `${byDim.name}.${grain}`, desc: true }] }
    return { ...q, dimensions: [byDim.name] }
  }, [byDim, measures, grain])

  // What the shown results were made from: when the model or the choice changes, they're stale.
  const [ranFor, setRanFor] = useState<string | null>(null)
  const signature = `${draft ? yaml : cube.name}\u0000${cubeQueryJson(byQuery ?? EMPTY_QUERY)}`
  const run = useCallback(() => {
    if (!ready || !measures.length) return
    setRanFor(signature)
    const opts = { draftYaml: draft ? yaml : undefined }
    if (totalsQuery.measures.length) void runCubeQuery(wsId, totalsKey, totalsQuery, opts)
    if (byQuery) void runCubeQuery(wsId, byKey, byQuery, { ...opts, limit: BREAKDOWN_ROWS })
  }, [ready, measures.length, signature, draft, yaml, wsId, totalsKey, totalsQuery, byQuery, byKey])

  // Run on open, and when the breakdown changes; edits to the model wait for Refresh (they may be half done).
  const lastBy = useRef<string | null>(null)
  const byChoice = `${by}\u0000${grain}`
  useEffect(() => {
    if (!open || !ready || lastBy.current === byChoice) return
    lastBy.current = byChoice
    run()
  }, [open, ready, byChoice, run])

  const running = totals.status === 'running' || breakdown.status === 'running'
  const stale = ranFor !== null && ranFor !== signature
  const labels = useMemo(() => Object.fromEntries((compiledBy?.columns ?? []).map((c) => [c.key, c.title])), [compiledBy])
  const exploreJson = byQuery ? cubeQueryJson({ ...byQuery, limit: 0 }) : null

  return (
    <div className={cn('flex shrink-0 flex-col border-t bg-background', open ? 'h-[340px]' : 'h-9')}>
      <div className="flex h-9 shrink-0 items-center gap-2 px-3">
        <button type="button" onClick={() => setOpen(!open)} className="flex items-center gap-1 text-xs font-medium" aria-expanded={open}>
          <ChevronDownIcon className={cn('size-3.5 transition-transform', !open && '-rotate-90')} /> Preview
        </button>
        {draft && <span className="text-[11px] text-muted-foreground">of the unsaved model</span>}
        {open && compiledTotals && <PreAggregationBadge compiled={compiledTotals} />}
        {open && compiledTotals && <CubeNotes compiled={compiledTotals} />}
        {open && stale && !running && <span className="text-[11px] text-amber-600 dark:text-amber-400">The model changed: refresh to see it</span>}
        <div className="ml-auto flex items-center gap-1">
          {open && (running ? (
            <Button size="xs" variant="ghost" onClick={() => { void cancelQuery(wsId, totalsKey); void cancelQuery(wsId, byKey) }}>
              <Spinner className="size-3" /> Stop
            </Button>
          ) : (
            <Button size="xs" variant="ghost" onClick={run} disabled={!ready || !measures.length} title={ready ? undefined : 'Fix the problems first'}>
              <RefreshCwIcon /> Refresh
            </Button>
          ))}
          {open && exploreJson && (
            draft ? (
              <Button size="xs" variant="ghost" disabled title="Save the cube to explore it"><CompassIcon /> Open in Explore</Button>
            ) : (
              <Button size="xs" variant="ghost" asChild>
                <Link to="/w/$ws/explore" params={{ ws: String(wsId) }} search={{ q: exploreJson }}><CompassIcon /> Open in Explore</Link>
              </Button>
            )
          )}
        </div>
      </div>
      {open && (
        <div className="min-h-0 flex-1 overflow-auto px-3 pb-3">
          {!ready ? (
            <p className="py-6 text-center text-xs text-muted-foreground">Fix the model's problems to preview its data.</p>
          ) : !measures.length ? (
            <p className="py-6 text-center text-xs text-muted-foreground">Add a measure to preview the model's data.</p>
          ) : (
            <>
              <Totals cube={cube} result={totals} />
              {dims.length > 0 && (
                <div className="mt-3">
                  <div className="mb-1.5 flex items-center gap-2 text-xs text-muted-foreground">
                    <span>By</span>
                    <Select value={byDim?.name ?? ''} onValueChange={setBy}>
                      <SelectTrigger size="sm" className="h-7 w-52 text-xs" aria-label="Break down by"><SelectValue /></SelectTrigger>
                      <SelectContent>
                        {dims.map((d) => <SelectItem key={d.name} value={d.name}>{d.title} <span className="text-muted-foreground">· {d.type}</span></SelectItem>)}
                      </SelectContent>
                    </Select>
                    {byDim?.type === 'time' && (
                      <Select value={grain} onValueChange={(v) => setGrain(v as Granularity)}>
                        <SelectTrigger size="sm" className="h-7 w-28 text-xs" aria-label="Granularity"><SelectValue /></SelectTrigger>
                        <SelectContent>{GRANULARITIES.map((g) => <SelectItem key={g} value={g}>by {g}</SelectItem>)}</SelectContent>
                      </Select>
                    )}
                    <span>{byDim?.type === 'time' ? 'latest first' : 'largest first'}, top {BREAKDOWN_ROWS}</span>
                  </div>
                  {breakdown.status === 'error' ? (
                    <Problem message={breakdown.error} />
                  ) : breakdown.columns.length ? (
                    <ResultGrid columns={breakdown.columns} types={breakdown.types} rows={breakdown.rows} maxHeight={200} labels={labels} />
                  ) : breakdown.status === 'running' ? (
                    <div className="flex justify-center py-6"><Spinner /></div>
                  ) : null}
                </div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  )
}

function Totals({ cube, result }: { cube: Cube; result: ReturnType<typeof useQueryResult> }) {
  if (result.status === 'error') return <Problem message={result.error} />
  const row = result.rows[0]
  const shown = cube.measures.filter((m) => !m.nonAdditive).slice(0, MAX_TOTALS)
  return (
    <div className="grid grid-cols-[repeat(auto-fill,minmax(150px,1fr))] gap-2">
      {shown.map((m, i) => (
        <div key={m.name} className="rounded-md border bg-card px-3 py-2">
          <div className="truncate text-[11px] text-muted-foreground" title={m.name}>{m.title}</div>
          <div className="truncate font-mono text-base font-semibold tabular">
            {result.status === 'running' && !row ? <span className="text-muted-foreground">…</span> : row ? formatValue(row[i]) : '—'}
          </div>
        </div>
      ))}
      {cube.measures.length > MAX_TOTALS && (
        <div className="flex items-center px-2 text-[11px] text-muted-foreground">+{cube.measures.length - MAX_TOTALS} more in Explore</div>
      )}
    </div>
  )
}

/** A number with thousands separators (big integers and decimals arrive as strings); anything else as is. */
function formatValue(v: unknown) {
  if (v === null || v === undefined) return '—'
  const n = typeof v === 'number' ? v : typeof v === 'string' && /^-?\d+(\.\d+)?$/.test(v) ? Number(v) : NaN
  if (Number.isNaN(n)) return String(v)
  return n.toLocaleString(undefined, { maximumFractionDigits: 2 })
}

function Problem({ message }: { message?: string }) {
  return (
    <Alert variant="destructive" className="px-3 py-2">
      <AlertCircleIcon />
      <AlertDescription className="font-mono text-xs break-words whitespace-pre-wrap">{message}</AlertDescription>
    </Alert>
  )
}
