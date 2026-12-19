import { useEffect, useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useVirtualizer } from '@tanstack/react-virtual'
import { AlertCircleIcon, HistoryIcon, PlusIcon, Trash2Icon, Undo2Icon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type ReferenceEdit, type ReferenceEditResult, type ReferenceGrid, type ReferenceOp } from '@/lib/api'
import { invalidateCatalog, referenceEditsQuery, referenceRowsQuery } from '@/lib/queries'
import { isNumericType } from '@/lib/query-runner'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { Spinner } from '@/components/ui/spinner'
import { ago, cn, formatCount } from '@/lib/utils'

type Pos = { row: number; col: number }
const ROW_H = 28
const COL_W = 180

/**
 * The grid of a reference table: click a cell and type (or Enter) to edit, Enter or Tab to save, Escape to cancel,
 * arrows to move. Pasting a block copied from a spreadsheet fills cells from the selected one down and right, adding
 * rows past the end. Every save names the value it replaces, so an edit made meanwhile by someone else is a conflict,
 * not overwritten.
 */
export function ReferenceEditor({ wsId, table, canEdit }: { wsId: number; table: string; canEdit: boolean }) {
  const qc = useQueryClient()
  const { data: grid, error, isLoading } = useQuery(referenceRowsQuery(wsId, table))
  const [sel, setSel] = useState<Pos | null>(null)
  const [editing, setEditing] = useState<{ pos: Pos; text: string } | null>(null)
  const [checked, setChecked] = useState<Set<number>>(new Set())
  const [cellErrors, setCellErrors] = useState<Record<string, string>>({})
  const [showHistory, setShowHistory] = useState(false)
  const scrollRef = useRef<HTMLDivElement>(null)
  const gridRef = useRef<HTMLDivElement>(null)
  // Set when a key already saved or cancelled the cell, so the blur that follows doesn't save it again.
  const settled = useRef(false)

  const rows = grid?.rows ?? []
  const cols = grid?.columns ?? []
  // One blank row past the end: typing into it adds a row.
  const count = rows.length + (canEdit ? 1 : 0)
  // oxlint-disable-next-line react/incompatible-library -- TanStack Virtual vs React Compiler; this app doesn't use the compiler
  const virtualizer = useVirtualizer({ count, getScrollElement: () => scrollRef.current, estimateSize: () => ROW_H, overscan: 12 })

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['reference', wsId, table] })
    invalidateCatalog(qc, wsId)
  }
  const edit = useMutation({
    mutationFn: (ops: ReferenceOp[]) => api.editReferenceTable(wsId, table, ops),
    onSuccess: (res, ops) => onResult(res, ops),
    onError: (e) => toast.error((e as Error).message),
  })
  const onResult = (res: ReferenceEditResult, ops: ReferenceOp[]) => {
    if (!res.errors.length) {
      setCellErrors({})
      if (ops.length > 1) toast.success(`Saved ${formatCount(res.edits.length)} changes`)
      refresh()
      return
    }
    const errs: Record<string, string> = {}
    for (const e of res.errors) {
      const op = ops[e.op]
      if (op?.kind === 'set') errs[`${op.key}:${e.column}`] = e.message
    }
    setCellErrors(errs)
    const first = res.errors[0]
    toast.error(`Nothing was saved: ${first.column ? `${first.column}: ` : ''}${first.message}${res.errors.length > 1 ? ` (and ${res.errors.length - 1} more)` : ''}`, { duration: 10_000 })
    if (res.errors.some((e) => e.conflict)) refresh()
  }

  // Keep the selection inside the grid when rows go.
  useEffect(() => {
    if (sel && sel.row >= count) setSel(count ? { row: count - 1, col: sel.col } : null)
  }, [count, sel])

  if (isLoading) return <div className="flex items-center gap-1.5 text-sm text-muted-foreground"><Spinner /> Loading rows…</div>
  if (error || !grid)
    return (
      <Alert variant="destructive" className="px-3">
        <AlertCircleIcon />
        <AlertDescription>{(error as Error)?.message ?? 'No rows'}</AlertDescription>
      </Alert>
    )

  const valueAt = (p: Pos) => (p.row < rows.length ? rows[p.row].values[p.col] : null)
  const opFor = (p: Pos, text: string): ReferenceOp | null => {
    const col = cols[p.col]
    if (p.row < rows.length) {
      const old = rows[p.row].values[p.col]
      if (text === (old ?? '')) return null
      return { kind: 'set', key: rows[p.row].key, column: col.name, old, value: text }
    }
    return text === '' ? null : { kind: 'insert', values: { [col.name]: text } }
  }
  const save = (pos: Pos, text: string) => {
    const op = opFor(pos, text)
    if (op) edit.mutate([op])
  }
  const move = (p: Pos, dr: number, dc: number): Pos => ({
    row: Math.min(Math.max(p.row + dr, 0), count - 1),
    col: Math.min(Math.max(p.col + dc, 0), cols.length - 1),
  })
  const select = (p: Pos) => {
    setSel(p)
    virtualizer.scrollToIndex(p.row)
    gridRef.current?.focus()
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (!sel || editing) return
    const arrows: Record<string, [number, number]> = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] }
    if (arrows[e.key]) {
      e.preventDefault()
      select(move(sel, ...arrows[e.key]))
    } else if (e.key === 'Tab') {
      e.preventDefault()
      select(move(sel, 0, e.shiftKey ? -1 : 1))
    } else if (!canEdit) {
      return
    } else if (e.key === 'Enter' || e.key === 'F2') {
      e.preventDefault()
      setEditing({ pos: sel, text: valueAt(sel) ?? '' })
    } else if ((e.key === 'Delete' || e.key === 'Backspace') && sel.row < rows.length && valueAt(sel) !== null) {
      e.preventDefault()
      edit.mutate([{ kind: 'set', key: rows[sel.row].key, column: cols[sel.col].name, old: valueAt(sel), value: null }])
    } else if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault()
      setEditing({ pos: sel, text: e.key })
    }
  }

  // A block copied from a spreadsheet: tab-separated cells, one row per line.
  const onPaste = (e: React.ClipboardEvent) => {
    if (!canEdit || !sel || editing) return
    const text = e.clipboardData.getData('text/plain')
    if (!text) return
    e.preventDefault()
    const lines = text.replace(/\r\n?/g, '\n').replace(/\n$/, '').split('\n').map((l) => l.split('\t'))
    const ops: ReferenceOp[] = []
    lines.forEach((cells, i) => {
      const r = sel.row + i
      const insert: Record<string, string | null> = {}
      cells.forEach((v, j) => {
        const c = sel.col + j
        if (c >= cols.length) return
        if (r < rows.length) {
          const op = opFor({ row: r, col: c }, v)
          if (op) ops.push(op)
        } else {
          insert[cols[c].name] = v
        }
      })
      if (r >= rows.length && Object.values(insert).some((v) => v !== '')) ops.push({ kind: 'insert', values: insert })
    })
    if (ops.length) edit.mutate(ops)
  }

  const deleteChecked = () => {
    const ops: ReferenceOp[] = [...checked].map((key) => ({ kind: 'delete', key }))
    edit.mutate(ops, { onSuccess: (res) => !res.errors.length && setChecked(new Set()) })
  }
  const width = 44 + (canEdit ? 28 : 0) + cols.length * COL_W

  return (
    <div className="flex min-h-0 flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span className="tabular">{formatCount(rows.length)} of at most {formatCount(grid.maxRows)} rows</span>
        {canEdit && <span>· Click a cell and type; paste a block from a spreadsheet to fill cells and add rows</span>}
        {edit.isPending && <Spinner />}
        <div className="ml-auto flex items-center gap-1">
          {canEdit && checked.size > 0 && (
            <Button size="sm" variant="outline" onClick={deleteChecked} disabled={edit.isPending}>
              <Trash2Icon /> Delete {checked.size} {checked.size === 1 ? 'row' : 'rows'}
            </Button>
          )}
          {canEdit && <AddColumn wsId={wsId} table={table} types={grid.columnTypes} onAdded={refresh} />}
          <Button size="sm" variant="outline" onClick={() => setShowHistory(true)}><HistoryIcon /> History</Button>
        </div>
      </div>
      <div
        ref={scrollRef}
        className="min-h-0 overflow-auto rounded-md border bg-card"
        style={{ maxHeight: 'calc(100vh - 260px)' }}
      >
        <div
          ref={gridRef}
          tabIndex={0}
          role="grid"
          aria-label={`Rows of ${table}`}
          onKeyDown={onKeyDown}
          onPaste={onPaste}
          style={{ width, minWidth: '100%' }}
          className="font-mono text-[12.5px] tabular outline-none"
        >
          <div
            // oxlint-disable-next-line jsx-a11y/prefer-tag-over-role -- a virtualized grid of positioned divs; table elements can't be positioned so
            role="row"
            className="sticky top-0 z-10 flex border-b bg-muted/80 backdrop-blur"
          >
            {canEdit && (
              <div className="flex w-7 shrink-0 items-center justify-center border-r">
                <Checkbox
                  aria-label="Select all rows"
                  checked={rows.length > 0 && checked.size === rows.length}
                  onCheckedChange={(v) => setChecked(v ? new Set(rows.map((r) => r.key)) : new Set())}
                />
              </div>
            )}
            <div className="w-11 shrink-0 border-r px-2 py-1.5 text-right font-sans text-xs text-muted-foreground">#</div>
            {cols.map((c) => (
              <div
                key={c.name}
                // oxlint-disable-next-line jsx-a11y/prefer-tag-over-role -- a virtualized grid of positioned divs; table elements can't be positioned so
                role="columnheader"
                style={{ width: COL_W }}
                className="shrink-0 border-r px-2 py-1.5 last:border-r-0"
              >
                <div className="truncate font-sans text-xs font-medium">{c.name}</div>
                <div className="truncate text-[10.5px] text-muted-foreground">{c.type}</div>
              </div>
            ))}
          </div>
          <div style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
            {virtualizer.getVirtualItems().map((vi) => {
              const r = vi.index
              const row = r < rows.length ? rows[r] : null
              return (
                <div
                  key={row ? row.key : 'new'}
                  // oxlint-disable-next-line jsx-a11y/prefer-tag-over-role -- a virtualized grid of positioned divs; table elements can't be positioned so
                  role="row"
                  className="absolute left-0 flex w-full border-b border-border/60"
                  style={{ height: vi.size, transform: `translateY(${vi.start}px)` }}
                >
                  {canEdit && (
                    <div className="flex w-7 shrink-0 items-center justify-center border-r border-border/60">
                      {row && (
                        <Checkbox
                          aria-label={`Select row ${r + 1}`}
                          checked={checked.has(row.key)}
                          onCheckedChange={(v) => {
                            const next = new Set(checked)
                            if (v) next.add(row.key)
                            else next.delete(row.key)
                            setChecked(next)
                          }}
                        />
                      )}
                    </div>
                  )}
                  <div className="w-11 shrink-0 border-r border-border/60 px-2 text-right leading-7 text-muted-foreground/70">
                    {row ? r + 1 : <PlusIcon className="ml-auto size-3 h-7" />}
                  </div>
                  {cols.map((c, ci) => {
                    const pos = { row: r, col: ci }
                    const isSel = sel?.row === r && sel.col === ci
                    const isEditing = editing?.pos.row === r && editing.pos.col === ci
                    const err = row ? cellErrors[`${row.key}:${c.name}`] : undefined
                    const v = row ? row.values[ci] : null
                    return (
                      <div
                        key={c.name}
                        // oxlint-disable-next-line jsx-a11y/prefer-tag-over-role -- a virtualized grid of positioned divs; table elements can't be positioned so
                        role="gridcell"
                        tabIndex={-1}
                        aria-selected={isSel}
                        title={err}
                        style={{ width: COL_W }}
                        onMouseDown={(e) => { if (!isEditing) { e.preventDefault(); select(pos) } }}
                        onDoubleClick={() => canEdit && setEditing({ pos, text: v ?? '' })}
                        className={cn(
                          'relative shrink-0 truncate border-r border-border/60 px-2 leading-7 last:border-r-0',
                          isNumericType(c.type) && 'text-right',
                          isSel && 'ring-2 ring-primary ring-inset',
                          err && 'bg-destructive/10 ring-2 ring-destructive ring-inset',
                        )}
                      >
                        {isEditing ? (
                          <input
                            autoFocus
                            aria-label={`${c.name}, row ${r + 1}`}
                            className="absolute inset-0 bg-background px-2 outline-none"
                            value={editing.text}
                            onChange={(e) => setEditing({ pos, text: e.target.value })}
                            onBlur={() => {
                              if (!settled.current) save(pos, editing.text)
                              settled.current = false
                              setEditing(null)
                            }}
                            onKeyDown={(e) => {
                              if (e.key === 'Escape') {
                                e.preventDefault()
                                settled.current = true
                                setEditing(null)
                                gridRef.current?.focus()
                              } else if (e.key === 'Enter' || e.key === 'Tab') {
                                e.preventDefault()
                                e.stopPropagation()
                                settled.current = true
                                save(pos, editing.text)
                                setEditing(null)
                                select(e.key === 'Enter' ? move(pos, 1, 0) : move(pos, 0, e.shiftKey ? -1 : 1))
                              }
                            }}
                          />
                        ) : v === null ? (
                          row && <span className="text-muted-foreground/60 italic">NULL</span>
                        ) : (
                          v
                        )}
                      </div>
                    )
                  })}
                </div>
              )
            })}
          </div>
        </div>
      </div>
      <HistorySheet wsId={wsId} table={table} grid={grid} canEdit={canEdit} open={showHistory} onOpenChange={setShowHistory} onReverted={refresh} />
    </div>
  )
}

function AddColumn({ wsId, table, types, onAdded }: { wsId: number; table: string; types: string[]; onAdded: () => void }) {
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [type, setType] = useState('VARCHAR')
  const add = useMutation({
    mutationFn: () => api.addReferenceColumn(wsId, table, name.trim(), type),
    onSuccess: () => {
      toast.success(`Added column ${name.trim()}`)
      setOpen(false)
      setName('')
      onAdded()
    },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button size="sm" variant="outline"><PlusIcon /> Column</Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="grid w-72 gap-2">
        <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="column_name" className="font-mono" onKeyDown={(e) => e.key === 'Enter' && name.trim() && add.mutate()} />
        <Select value={type} onValueChange={setType}>
          <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
          <SelectContent>{types.map((t) => <SelectItem key={t} value={t}>{t}</SelectItem>)}</SelectContent>
        </Select>
        <Button size="sm" onClick={() => add.mutate()} disabled={!name.trim() || add.isPending}>{add.isPending && <Spinner />} Add column</Button>
      </PopoverContent>
    </Popover>
  )
}

function HistorySheet({ wsId, table, grid, canEdit, open, onOpenChange, onReverted }: {
  wsId: number
  table: string
  grid: ReferenceGrid
  canEdit: boolean
  open: boolean
  onOpenChange: (o: boolean) => void
  onReverted: () => void
}) {
  const { data: edits, isLoading } = useQuery({ ...referenceEditsQuery(wsId, table), enabled: open })
  const revert = useMutation({
    mutationFn: (id: number) => api.revertReferenceEdit(wsId, table, id),
    onSuccess: (res) => {
      if (res.errors.length) toast.error(`Not reverted: ${res.errors[0].message}`, { duration: 10_000 })
      else toast.success('Reverted')
      onReverted()
    },
    onError: (e) => toast.error((e as Error).message),
  })
  const keys = useMemo(() => new Map(grid.rows.map((r, i) => [r.key, i + 1])), [grid.rows])
  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className="w-full gap-0 sm:max-w-lg">
        <SheetHeader className="border-b">
          <SheetTitle>History of {table}</SheetTitle>
          <SheetDescription>Edits made in this grid or with the CLI, latest first. Changes made with SQL aren't listed.</SheetDescription>
        </SheetHeader>
        <div className="min-h-0 flex-1 overflow-auto">
          {isLoading && <div className="flex items-center gap-1.5 p-4 text-sm text-muted-foreground"><Spinner /> Loading…</div>}
          {edits && !edits.length && <p className="p-4 text-sm text-muted-foreground">No edits yet.</p>}
          <ul className="divide-y">
            {edits?.map((e) => (
              <li key={e.id} className="flex items-start gap-3 px-4 py-2.5 text-sm">
                <div className="min-w-0 flex-1">
                  <div className="break-words">{describe(e, keys)}</div>
                  <div className="mt-0.5 text-xs text-muted-foreground">
                    {e.author ?? 'someone'} · {ago(e.editedAt ?? '')}{e.reverts != null && ` · reverts #${e.reverts}`}
                  </div>
                </div>
                {canEdit && e.kind !== 'add_column' && (
                  <Button size="xs" variant="ghost" onClick={() => revert.mutate(e.id)} disabled={revert.isPending} title="Undo this edit">
                    <Undo2Icon /> Revert
                  </Button>
                )}
              </li>
            ))}
          </ul>
        </div>
      </SheetContent>
    </Sheet>
  )
}

const show = (v: string | null) => (v === null ? 'NULL' : `“${v}”`)

function describe(e: ReferenceEdit, keys: Map<number, number>) {
  const row = keys.has(e.rowKey) ? `row ${keys.get(e.rowKey)}` : `row #${e.rowKey}`
  const values = (r: Record<string, string | null>) => Object.entries(r).map(([k, v]) => `${k} ${show(v)}`).join(', ')
  switch (e.kind) {
    case 'set':
      return <><span className="font-mono">{e.column}</span> of {row}: {show(e.oldValue)} → {show(e.newValue)}</>
    case 'insert':
      return <>Added {row}: <span className="text-muted-foreground">{values(e.row)}</span></>
    case 'delete':
      return <>Deleted a row: <span className="text-muted-foreground">{values(e.row)}</span></>
    case 'add_column':
      return <>Added column <span className="font-mono">{e.column}</span> {e.newValue}</>
  }
  return e.kind
}
