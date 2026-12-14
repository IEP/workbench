import { createFileRoute } from '@tanstack/react-router'
import { CubeEditor } from '@/components/cube/cube-editor'

export const Route = createFileRoute('/w/$ws/cubes/new')({ component: NewCube })

function NewCube() {
  const { workspace } = Route.useRouteContext()
  if (workspace.role === 'viewer') {
    return <div className="p-10 text-sm text-muted-foreground">Only editors of this workspace can create cubes.</div>
  }
  return <CubeEditor wsId={workspace.id} canEdit cube={null} />
}
