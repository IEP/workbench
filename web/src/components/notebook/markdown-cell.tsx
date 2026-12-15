import { useEffect, useRef, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { Textarea } from '@/components/ui/textarea'
import type { Cell } from '@/lib/api'
import { Button } from '@/components/ui/button'
import { PencilIcon } from 'lucide-react'
import { CellShell } from './cell-shell'
import { useNotebook } from './context'
import { useCellSave, useServerCell } from './use-cell-save'

/** Notes: rendered markdown; click to edit, Escape or blur to finish. */
export function MarkdownCell({ cell, onMove, onDelete }: { cell: Cell; onMove: (d: -1 | 1) => void; onDelete: () => void }) {
  const { wsId, notebookId, canEdit } = useNotebook()
  const [text, setText] = useState(cell.content)
  const [editing, setEditing] = useState(!cell.content && canEdit)
  const { save, flush, sync } = useCellSave(wsId, notebookId, cell.id)
  useServerCell(cell, sync, (c) => setText(c.content))
  const ref = useRef<HTMLTextAreaElement>(null)

  useEffect(() => {
    if (!editing || !ref.current) return
    ref.current.focus()
    ref.current.style.height = 'auto'
    ref.current.style.height = `${ref.current.scrollHeight}px`
  }, [editing])

  const finish = () => {
    void flush()
    if (text.trim()) setEditing(false)
  }

  return (
    <CellShell
      accent="markdown"
      canEdit={canEdit}
      onMove={onMove}
      onDelete={onDelete}
      className="border-transparent bg-transparent shadow-none hover:border-border focus-within:bg-card"
      cellId={cell.id}
      name={cell.name}
      fallback="Note"
      onRename={(name) => save({ name }, true)}
      nameClassName={cell.name ? undefined : 'font-sans font-normal text-muted-foreground opacity-0 transition-opacity group-hover/cell:opacity-100 focus-visible:opacity-100'}
      toolbar={
        canEdit && !editing ? (
          <Button size="xs" variant="ghost" onClick={() => setEditing(true)} className="opacity-0 group-hover/cell:opacity-100 focus-visible:opacity-100">
            <PencilIcon className="size-3" /> Edit
          </Button>
        ) : undefined
      }
    >
      {editing ? (
        <Textarea
          ref={ref}
          value={text}
          placeholder="Write notes in Markdown…"
          className="resize-none font-mono text-[13px]"
          onChange={(e) => {
            setText(e.target.value)
            e.target.style.height = 'auto'
            e.target.style.height = `${e.target.scrollHeight}px`
            save({ content: e.target.value })
          }}
          onBlur={finish}
          onKeyDown={(e) => {
            if (e.key === 'Escape' || ((e.metaKey || e.ctrlKey) && e.key === 'Enter')) finish()
          }}
        />
      ) : (
        // oxlint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-static-element-interactions -- mouse shortcut; keyboard users have the Edit button
        <div className="prose-notes cursor-text" onClick={() => canEdit && setEditing(true)}>
          <ReactMarkdown remarkPlugins={[remarkGfm]}>{text}</ReactMarkdown>
        </div>
      )}
    </CellShell>
  )
}
