import type { ReactNode } from 'react'
import { ArrowDownIcon, ArrowUpIcon, MoreHorizontalIcon, Trash2Icon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { cn } from '@/lib/utils'

export function CellShell({ label, accent, toolbar, children, onMove, onDelete, canEdit, className }: {
  label: ReactNode
  accent?: 'sql' | 'chart' | 'markdown' | 'cube'
  toolbar?: ReactNode
  children: ReactNode
  onMove: (dir: -1 | 1) => void
  onDelete: () => void
  canEdit: boolean
  className?: string
}) {
  return (
    <section
      className={cn(
        'group/cell relative rounded-lg border bg-card shadow-[0_1px_0_rgba(0,0,0,0.02)] transition-colors focus-within:border-ring/50',
        className,
      )}
    >
      <span
        className={cn(
          'absolute top-3 bottom-3 -left-px w-[3px] rounded-full',
          accent === 'sql' && 'bg-run',
          accent === 'chart' && 'bg-[#3b6fb6]',
          accent === 'markdown' && 'bg-transparent',
          accent === 'cube' && 'bg-[#8a5cc4]',
        )}
      />
      <header className="flex h-10 items-center gap-2 border-b border-transparent px-3 group-focus-within/cell:border-border">
        <div className="flex min-w-0 flex-1 items-center gap-2 text-xs text-muted-foreground">{label}</div>
        <div className="flex items-center gap-1">
          {toolbar}
          {canEdit && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label="Cell actions">
                  <MoreHorizontalIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => onMove(-1)}><ArrowUpIcon /> Move up</DropdownMenuItem>
                <DropdownMenuItem onSelect={() => onMove(1)}><ArrowDownIcon /> Move down</DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" onSelect={onDelete}><Trash2Icon /> Delete cell</DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      </header>
      <div className="px-3 pb-3">{children}</div>
    </section>
  )
}
