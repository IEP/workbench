import { useMemo } from 'react'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Background, Controls, Handle, MarkerType, Position, ReactFlow, type Edge, type Node, type NodeProps } from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import { Graph, layout } from '@dagrejs/dagre'
import { AlertTriangleIcon, ArchiveIcon, BadgeCheckIcon, BoxIcon, CloudIcon, DatabaseIcon, EyeIcon, ShieldAlertIcon, ShieldCheckIcon, TableIcon, WorkflowIcon } from 'lucide-react'
import type { DataCheck, LineageNode } from '@/lib/api'
import { checksQuery, lineageQuery } from '@/lib/queries'
import { Button } from '@/components/ui/button'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia } from '@/components/ui/empty'
import { Spinner } from '@/components/ui/spinner'
import { cn, formatCount } from '@/lib/utils'

type Search = { focus?: string }

export const Route = createFileRoute('/w/$ws/lineage')({
  validateSearch: (s: Record<string, unknown>): Search => (typeof s.focus === 'string' ? { focus: s.focus } : {}),
  component: LineagePage,
})

const W = 210
const H = 58

const KIND: Record<LineageNode['kind'], { icon: typeof TableIcon; label: string; className: string }> = {
  source: { icon: DatabaseIcon, label: 'imported', className: 'border-sky-500/50' },
  analysis: { icon: WorkflowIcon, label: 'analysis', className: 'border-run/60' },
  table: { icon: TableIcon, label: 'table', className: 'border-border' },
  view: { icon: EyeIcon, label: 'view', className: 'border-border' },
  cube: { icon: BoxIcon, label: 'cube', className: 'border-violet-500/50' },
  external: { icon: CloudIcon, label: 'external', className: 'border-dashed border-muted-foreground/40' },
  missing: { icon: AlertTriangleIcon, label: 'missing', className: 'border-dashed border-destructive/60' },
}

/** A table's checks at a glance: failing if any fails or couldn't run, passing if all that ran pass. */
type Checks = { state: 'failing' | 'passing'; title: string }
type Data = LineageNode & { focused: boolean; dimmed: boolean; checks: Checks | null }

/** By lowercased table name. Checks that haven't run yet don't count. */
function checksByTable(checks: DataCheck[]) {
  const by = new Map<string, { failing: string[]; passing: number }>()
  for (const c of checks) {
    const s = c.latest?.status
    if (!c.definition || !s) continue
    const key = c.definition.table.toLowerCase()
    const t = by.get(key) ?? { failing: [], passing: 0 }
    if (s === 'pass') t.passing++
    else t.failing.push(`${c.description}${s === 'error' ? ' (couldn’t run)' : ''}`)
    by.set(key, t)
  }
  return new Map<string, Checks>([...by].map(([k, t]) => [k, t.failing.length
    ? { state: 'failing', title: `Failing checks:\n${t.failing.join('\n')}` }
    : { state: 'passing', title: `${t.passing} check${t.passing === 1 ? '' : 's'} passing` }]))
}

function LineageCard({ data }: NodeProps<Node<Data>>) {
  const k = KIND[data.kind]
  return (
    <div
      className={cn(
        'rounded-lg border-2 bg-card px-3 py-2 shadow-xs transition-opacity',
        k.className,
        data.focused && 'ring-2 ring-run ring-offset-2 ring-offset-background',
        data.dimmed && 'opacity-35',
        data.broken && 'border-destructive/70',
      )}
      style={{ width: W }}
    >
      <Handle type="target" position={Position.Left} className="!bg-muted-foreground" />
      <div className="flex items-center gap-1.5">
        <k.icon className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="truncate font-mono text-[12.5px] font-medium">{data.label}</span>
        {data.checks && (
          <span className="ml-auto shrink-0" title={data.checks.title}>
            {data.checks.state === 'failing'
              ? <ShieldAlertIcon className="size-3.5 text-destructive" aria-label="failing checks" />
              : <ShieldCheckIcon className="size-3.5 text-muted-foreground" aria-label="checks passing" />}
          </span>
        )}
        {data.status && (
          <span className={cn('shrink-0', !data.checks && 'ml-auto')} title={data.status === 'certified' ? 'Certified' : 'Deprecated'}>
            {data.status === 'certified'
              ? <BadgeCheckIcon className="size-3.5 text-run" aria-label="certified" />
              : <ArchiveIcon className="size-3.5 text-destructive" aria-label="deprecated" />}
          </span>
        )}
      </div>
      <div className="mt-0.5 flex items-center gap-1.5 truncate text-[11px] text-muted-foreground">
        <span>{k.label}</span>
        {data.detail && data.kind !== 'external' && data.kind !== 'cube' && <span className="truncate">· {data.detail}</span>}
        {data.kind === 'external' && data.detail && <span>· {data.detail}</span>}
        {data.rows != null && <span className="ml-auto tabular">{formatCount(data.rows)}</span>}
        {data.broken && <span className="ml-auto text-destructive">broken</span>}
      </div>
      <Handle type="source" position={Position.Right} className="!bg-muted-foreground" />
    </div>
  )
}

const nodeTypes = { card: LineageCard }

/** Everything upstream and downstream of `focus`. */
function connected(focus: string, edges: { from: string; to: string }[]) {
  const keep = new Set([focus])
  for (const dir of ['up', 'down'] as const) {
    const stack = [focus]
    while (stack.length) {
      const n = stack.pop()!
      for (const e of edges) {
        const next = dir === 'up' ? (e.to === n ? e.from : null) : e.from === n ? e.to : null
        if (next && !keep.has(next)) {
          keep.add(next)
          stack.push(next)
        }
      }
    }
  }
  return keep
}

function LineagePage() {
  const { workspace } = Route.useRouteContext()
  const { focus } = Route.useSearch()
  const navigate = useNavigate({ from: '/w/$ws/lineage' })
  const { data, isLoading } = useQuery(lineageQuery(workspace.id))
  const { data: checks } = useQuery(checksQuery(workspace.id))

  const { nodes, edges } = useMemo(() => {
    if (!data) return { nodes: [] as Node<Data>[], edges: [] as Edge[] }
    const byTable = checksByTable(checks ?? [])
    const checked = (n: LineageNode) =>
      n.kind === 'cube' || n.kind === 'external' || n.kind === 'missing' ? null : (byTable.get(n.id.toLowerCase()) ?? null)
    const near = focus && data.nodes.some((n) => n.id === focus) ? connected(focus, data.edges) : null
    const g = new Graph()
    g.setGraph({ rankdir: 'LR', nodesep: 24, ranksep: 70 })
    g.setDefaultEdgeLabel(() => ({}))
    for (const n of data.nodes) g.setNode(n.id, { width: W, height: H })
    for (const e of data.edges) g.setEdge(e.from, e.to)
    layout(g)
    return {
      nodes: data.nodes.map<Node<Data>>((n) => {
        const p = g.node(n.id)
        return {
          id: n.id,
          type: 'card',
          position: { x: p.x - W / 2, y: p.y - H / 2 },
          data: { ...n, focused: n.id === focus, dimmed: !!near && !near.has(n.id), checks: checked(n) },
          draggable: true,
        }
      }),
      edges: data.edges.map<Edge>((e) => ({
        id: `${e.from}->${e.to}`,
        source: e.from,
        target: e.to,
        markerEnd: { type: MarkerType.ArrowClosed },
        animated: !!near && near.has(e.from) && near.has(e.to),
        style: { opacity: near && !(near.has(e.from) && near.has(e.to)) ? 0.25 : 1 },
      })),
    }
  }, [data, focus, checks])

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-3 border-b px-6 py-3">
        <h1 className="text-lg font-semibold tracking-tight">Lineage</h1>
        <span className="text-xs text-muted-foreground">
          Click a node to highlight what it comes from and what uses it; double-click to open it.
        </span>
        {focus && (
          <Button variant="ghost" size="xs" className="ml-auto text-muted-foreground" onClick={() => void navigate({ search: {} })}>
            Clear highlight
          </Button>
        )}
      </div>
      <div className="min-h-0 flex-1">
        {isLoading ? (
          <div className="flex items-center gap-2 p-10 text-sm text-muted-foreground"><Spinner /> Loading…</div>
        ) : !nodes.length ? (
          <Empty className="h-full">
            <EmptyHeader>
              <EmptyMedia variant="icon"><WorkflowIcon /></EmptyMedia>
              <EmptyDescription>Nothing yet: import data and save analyses to see how they connect.</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <ReactFlow
            nodes={nodes}
            edges={edges}
            nodeTypes={nodeTypes}
            fitView
            minZoom={0.2}
            proOptions={{ hideAttribution: true }}
            onNodeClick={(_, n) => void navigate({ search: n.id === focus ? {} : { focus: n.id } })}
            onNodeDoubleClick={(_, n) => {
              const d = n.data as Data
              if (d.kind === 'cube') {
                void navigate({ to: '/w/$ws/cubes/$cube', params: { ws: String(workspace.id), cube: d.label } })
              } else if (d.kind !== 'external' && d.kind !== 'missing') {
                void navigate({ to: '/w/$ws/t/$table', params: { ws: String(workspace.id), table: n.id } })
              }
            }}
          >
            <Background gap={20} />
            <Controls showInteractive={false} />
          </ReactFlow>
        )}
      </div>
    </div>
  )
}
