import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { AlertCircleIcon } from 'lucide-react'
import { cubeQuery } from '@/lib/queries'
import { CubeEditor } from '@/components/cube/cube-editor'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Spinner } from '@/components/ui/spinner'

export const Route = createFileRoute('/w/$ws/cubes/$cube')({ component: CubePage })

function CubePage() {
  const { workspace } = Route.useRouteContext()
  const { cube: name } = Route.useParams()
  const { data: cube, error, isPending } = useQuery(cubeQuery(workspace.id, name))
  if (isPending) return <div className="flex items-center gap-1.5 p-10 text-sm text-muted-foreground"><Spinner /> Loading…</div>
  if (error) {
    return (
      <div className="p-10">
        <Alert variant="destructive"><AlertCircleIcon /><AlertDescription>{error.message}</AlertDescription></Alert>
      </div>
    )
  }
  // Remount per cube, so one cube's unsaved text never shows on another.
  return <CubeEditor key={cube.name} wsId={workspace.id} canEdit={workspace.role !== 'viewer'} cube={cube} />
}
