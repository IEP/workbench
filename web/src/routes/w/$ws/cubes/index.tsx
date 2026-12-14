import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { AlertCircleIcon, BoxIcon, CompassIcon, PlusIcon, TriangleAlertIcon } from 'lucide-react'
import { cubesQuery } from '@/lib/queries'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { ago } from '@/lib/utils'

export const Route = createFileRoute('/w/$ws/cubes/')({ component: CubesPage })

/** The workspace's semantic models: what each defines, and whether its YAML and rollups are healthy. */
function CubesPage() {
  const { workspace } = Route.useRouteContext()
  const wsId = workspace.id
  const ws = String(wsId)
  const canEdit = workspace.role !== 'viewer'
  const { data: cubes, error, isPending } = useQuery(cubesQuery(wsId))

  return (
    <div className="mx-auto max-w-5xl px-8 py-6">
      <div className="mb-4 flex items-center gap-2">
        <h1 className="text-xl font-semibold tracking-tight">Semantic models</h1>
        <div className="ml-auto flex items-center gap-1">
          <Button size="sm" variant="ghost" asChild>
            <Link to="/w/$ws/explore" params={{ ws }}><CompassIcon /> Explore</Link>
          </Button>
          {canEdit && (
            <Button size="sm" asChild>
              <Link to="/w/$ws/cubes/new" params={{ ws }}><PlusIcon /> New cube</Link>
            </Button>
          )}
        </div>
      </div>
      <p className="mb-4 max-w-2xl text-sm text-muted-foreground">
        A cube describes a table in YAML: dimensions to group and filter by, measures to aggregate, joins to other cubes, and
        pre-aggregations that keep rollups ready. Anyone in the workspace can then explore it without writing SQL.
      </p>
      {isPending && <div className="flex items-center gap-1.5 text-sm text-muted-foreground"><Spinner /> Loading…</div>}
      {error && <Alert variant="destructive"><AlertCircleIcon /><AlertDescription>{error.message}</AlertDescription></Alert>}
      {cubes && !cubes.length && (
        <Empty className="border p-10 md:p-10">
          <EmptyHeader>
            <EmptyMedia variant="icon"><BoxIcon /></EmptyMedia>
            <EmptyTitle>No cubes yet</EmptyTitle>
            <EmptyDescription>{canEdit ? 'Start from a template over one of your tables.' : 'Editors of this workspace can create them.'}</EmptyDescription>
          </EmptyHeader>
          {canEdit && (
            <EmptyContent>
              <Button size="sm" asChild><Link to="/w/$ws/cubes/new" params={{ ws }}><PlusIcon /> New cube</Link></Button>
            </EmptyContent>
          )}
        </Empty>
      )}
      {cubes && cubes.length > 0 && (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Cube</TableHead>
              <TableHead>Members</TableHead>
              <TableHead>Pre-aggregations</TableHead>
              <TableHead>Reads</TableHead>
              <TableHead className="text-right">Updated</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {cubes.map((c) => {
              const ready = c.preAggregations.filter((p) => p.ready).length
              return (
                <TableRow key={c.name}>
                  <TableCell className="max-w-80 whitespace-normal">
                    <Link to="/w/$ws/cubes/$cube" params={{ ws, cube: c.name }} className="font-mono font-medium hover:underline">{c.name}</Link>
                    {c.title && c.title !== c.name && <span className="ml-2 text-muted-foreground">{c.title}</span>}
                    {c.problems.length > 0 && (
                      <Badge variant="destructive" className="ml-2" title={c.problems.map((p) => p.message).join('\n')}><TriangleAlertIcon /> {c.problems.length} problem{c.problems.length === 1 ? '' : 's'}</Badge>
                    )}
                    {c.description && <div className="line-clamp-2 text-xs text-muted-foreground">{c.description}</div>}
                  </TableCell>
                  <TableCell className="text-xs text-muted-foreground tabular">
                    {c.measures.length} measures · {c.dimensions.length} dimensions{c.segments.length > 0 && ` · ${c.segments.length} segments`}
                  </TableCell>
                  <TableCell className="text-xs">
                    {c.building ? (
                      <span className="flex items-center gap-1 text-muted-foreground"><Spinner className="size-3" /> building…</span>
                    ) : c.preAggregations.length ? (
                      <span className={ready < c.preAggregations.length || c.buildError ? 'text-destructive' : 'text-muted-foreground'} title={c.buildError ?? undefined}>
                        {ready}/{c.preAggregations.length} ready
                      </span>
                    ) : (
                      <span className="text-muted-foreground">—</span>
                    )}
                  </TableCell>
                  <TableCell className="max-w-48 truncate font-mono text-xs text-muted-foreground">{c.dependsOn.join(', ')}</TableCell>
                  <TableCell className="text-right text-xs text-muted-foreground">{ago(c.updatedAt)}</TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      )}
    </div>
  )
}
