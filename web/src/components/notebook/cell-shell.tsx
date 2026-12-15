import { useRef, useState, type ReactNode } from 'react'
import { ArrowDownIcon, ArrowUpIcon, MoreHorizontalIcon, PencilIcon, Trash2Icon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { cn } from '@/lib/utils'

export function CellShell({ cellId, name, fallback, onRename, label, accent, toolbar, children, onMove, onDelete, canEdit, className, nameClassName }: {
  /** The id the CLI and the assistant address the cell by (`cells update NOTEBOOK CELL`). */
  cellId: number
  /** The cell's own name; `fallback` is shown when it has none (SQL 2, Note). */
  name: string | null
  fallback: string
  /** Saves a new name; blank clears it. */
  onRename: (name: string) => void
  /** Shown after the name: badges, run status. */
  label?: ReactNode
  accent?: 'sql' | 'chart' | 'markdown' | 'cube'
  toolbar?: ReactNode
  children: ReactNode
  onMove: (dir: -1 | 1) => void
  onDelete: () => void
  canEdit: boolean
  className?: string
  nameClassName?: string
}) {
  // A draft only while renaming: otherwise the name comes from the cell, so a rename elsewhere shows.
  const [draft, setDraft] = useState<string | null>(null)
  const input = useRef<HTMLInputElement>(null)
  // Set by the menu's Rename: the field takes focus once the menu has let go of it.
  const focusName = useRef(false)
  // Escape removes the field: a blur fired as it goes must not save the draft it closed over.
  const cancelled = useRef(false)
  const commit = () => {
    if (draft === null || cancelled.current) return
    if (draft.trim() !== (name ?? '')) onRename(draft.trim())
    setDraft(null)
  }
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
        <div className="flex min-w-0 flex-1 items-center gap-2 text-xs text-muted-foreground">
          {draft !== null ? (
            <input
              ref={input}
              autoFocus
              aria-label="Cell name"
              value={draft}
              placeholder={fallback}
              className="h-6 w-56 min-w-0 rounded-sm border bg-background px-1.5 font-mono text-xs font-medium text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
              onChange={(e) => setDraft(e.target.value)}
              onBlur={commit}
              onKeyDown={(e) => {
                if (e.key === 'Enter') commit()
                if (e.key === 'Escape') {
                  cancelled.current = true
                  setDraft(null)
                }
              }}
            />
          ) : canEdit ? (
            <button
              type="button"
              title="Rename (double-click)"
              className={cn('max-w-72 truncate rounded-sm font-mono font-medium text-foreground/80 hover:bg-muted', nameClassName)}
              onDoubleClick={() => { cancelled.current = false; setDraft(name ?? '') }}
            >
              {name || fallback}
            </button>
          ) : (
            <span className={cn('truncate font-mono font-medium text-foreground/80', nameClassName)}>{name || fallback}</span>
          )}
          <span className="font-mono text-[11px] text-muted-foreground/70 opacity-0 transition-opacity group-hover/cell:opacity-100" title="Cell id, as the CLI addresses it">
            #{cellId}
          </span>
          {label}
        </div>
        <div className="flex items-center gap-1">
          {toolbar}
          {canEdit && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label="Cell actions">
                  <MoreHorizontalIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent
                align="end"
                onCloseAutoFocus={(e) => {
                  if (!focusName.current) return
                  focusName.current = false
                  e.preventDefault()
                  input.current?.focus()
                }}
              >
                <DropdownMenuItem onSelect={() => { focusName.current = true; cancelled.current = false; setDraft(name ?? '') }}><PencilIcon /> Rename</DropdownMenuItem>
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
