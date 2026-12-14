import { useState } from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { CubeEditor } from '@/components/cube/cube-editor'
import { CubeSourcePicker } from '@/components/cube/source-picker'

export const Route = createFileRoute('/w/$ws/cubes/new')({ component: NewCube })

/** A new cube: pick its table and columns, then review (and fine-tune) the YAML that makes, and create it. */
function NewCube() {
  const { workspace } = Route.useRouteContext()
  const [yaml, setYaml] = useState<string | null>(null)
  if (workspace.role === 'viewer') {
    return <div className="p-10 text-sm text-muted-foreground">Only editors of this workspace can create cubes.</div>
  }
  if (yaml == null) return <div className="h-full overflow-y-auto"><CubeSourcePicker wsId={workspace.id} onDone={setYaml} /></div>
  return <CubeEditor key={yaml} wsId={workspace.id} canEdit cube={null} initialYaml={yaml} onChangeSource={() => setYaml(null)} />
}
