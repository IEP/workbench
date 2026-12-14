import { BarChart3Icon, BoxIcon, DatabaseIcon, TextIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import type { CellKind } from '@/lib/api'
import { cn } from '@/lib/utils'

/** The thin "+ SQL / + Cube / + Chart / + Note" strip between cells; fully visible on hover or when it's the last one. */
export function AddCell({ onAdd, persistent }: { onAdd: (kind: CellKind) => void; persistent?: boolean }) {
  return (
    <div className={cn('group/add relative flex h-8 items-center justify-center', persistent && 'h-12')}>
      <div className="absolute inset-x-0 top-1/2 h-px bg-border opacity-0 transition-opacity group-hover/add:opacity-100" />
      <div
        className={cn(
          'relative flex gap-1 rounded-md bg-background px-1 opacity-0 transition-opacity group-hover/add:opacity-100',
          persistent && 'opacity-100',
        )}
      >
        <Button variant="outline" size="xs" onClick={() => onAdd('sql')}><DatabaseIcon /> SQL</Button>
        <Button variant="outline" size="xs" onClick={() => onAdd('cube')} title="A query over a semantic model, without SQL"><BoxIcon /> Cube</Button>
        <Button variant="outline" size="xs" onClick={() => onAdd('chart')}><BarChart3Icon /> Chart</Button>
        <Button variant="outline" size="xs" onClick={() => onAdd('markdown')}><TextIcon /> Note</Button>
      </div>
    </div>
  )
}
