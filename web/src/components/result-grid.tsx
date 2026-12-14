import { useMemo, useRef } from 'react'
import { flexRender, getCoreRowModel, useReactTable, type ColumnDef } from '@tanstack/react-table'
import { useVirtualizer } from '@tanstack/react-virtual'
import { baseType, isNumericType } from '@/lib/query-runner'
import { cn } from '@/lib/utils'

type Row = unknown[]

function renderValue(v: unknown) {
  if (v === null || v === undefined) return <span className="text-muted-foreground/60 italic">NULL</span>
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}

/** Virtualized grid: only visible rows are in the DOM, so streaming 100k rows stays smooth. */
export function ResultGrid({ columns, types, rows, maxHeight = 380, sort, onSort, labels }: {
  columns: string[]
  types: string[]
  rows: Row[]
  maxHeight?: number
  /** Header text by column name (a cube result's member titles); the name stays the column's key and tooltip. */
  labels?: Record<string, string>
  /** When given, headers are buttons; the sort itself happens in SQL (the caller re-queries). */
  sort?: { column: string; desc: boolean } | null
  onSort?: (column: string) => void
}) {
  const defs = useMemo<ColumnDef<Row>[]>(
    () => [
      {
        id: '__row',
        header: '#',
        size: 52,
        enableResizing: false,
        // oxlint-disable-next-line react/no-unstable-nested-components -- TanStack cell renderer, memoized with the column defs
        cell: (c) => <span className="text-muted-foreground/70">{c.row.index + 1}</span>,
      },
      ...columns.map<ColumnDef<Row>>((name, i) => ({
        // The name is part of the id so a widened column keeps its width when the query is re-run,
        // and a new result set with different columns starts from the default widths.
        id: `${i}:${name}`,
        header: name,
        accessorFn: (r) => r[i],
        size: Math.min(320, Math.max(96, (labels?.[name] ?? name).length * 9 + 40)),
        minSize: 48,
        maxSize: 2000,
        meta: { type: types[i] ?? '', label: labels?.[name] },
        cell: (c) => renderValue(c.getValue()),
      })),
    ],
    [columns, types, labels],
  )

  // oxlint-disable-next-line react/incompatible-library -- TanStack Table vs React Compiler; this app doesn't use the compiler
  const table = useReactTable({
    data: rows,
    columns: defs,
    getCoreRowModel: getCoreRowModel(),
    enableColumnResizing: true,
    columnResizeMode: 'onChange',
  })
  // A drag that starts on a resize handle and ends over its own header still fires a click on
  // that header, which would sort. Remember when the last drag ended so that click is ignored.
  const resizeEndedAt = useRef(0)
  const startResize = (handler: (e: unknown) => void) => (e: React.MouseEvent | React.TouchEvent) => {
    e.stopPropagation()
    const end = e.type === 'touchstart' ? 'touchend' : 'mouseup'
    document.addEventListener(end, () => (resizeEndedAt.current = performance.now()), { once: true, capture: true })
    handler(e)
  }
  const isResizing = !!table.getState().columnSizingInfo.isResizingColumn
  const scrollRef = useRef<HTMLDivElement>(null)
  const tableRows = table.getRowModel().rows
  const virtualizer = useVirtualizer({
    count: tableRows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 28,
    overscan: 12,
  })
  const items = virtualizer.getVirtualItems()
  const totalWidth = table.getTotalSize()

  return (
    <div ref={scrollRef} className="overflow-auto rounded-md border bg-card" style={{ maxHeight }}>
      <div style={{ width: totalWidth, minWidth: '100%' }} className={cn('font-mono text-[12.5px] tabular', isResizing && 'cursor-col-resize select-none')}>
        <div className="sticky top-0 z-10 flex border-b bg-muted/80 backdrop-blur">
          {table.getFlatHeaders().map((h) => {
            const type = (h.column.columnDef.meta as { type?: string } | undefined)?.type
            return (
              <div
                key={h.id}
                style={{ width: h.getSize() }}
                className={cn('group/th relative shrink-0 border-r px-2 py-1.5 last:border-r-0', onSort && type && 'cursor-pointer hover:bg-accent')}
                {...(onSort && type
                  ? {
                      role: 'button',
                      tabIndex: 0,
                      'aria-sort': sort && sort.column === h.column.columnDef.header ? (sort.desc ? 'descending' : 'ascending') : 'none',
                      title: 'Sort by this column',
                      onClick: () => performance.now() - resizeEndedAt.current > 100 && onSort(String(h.column.columnDef.header)),
                      onKeyDown: (e: React.KeyboardEvent) => (e.key === 'Enter' || e.key === ' ') && onSort(String(h.column.columnDef.header)),
                    } as const
                  : {})}
              >
                <div className="flex items-center gap-1 truncate font-sans text-xs font-medium">
                  {(h.column.columnDef.meta as { label?: string } | undefined)?.label ? (
                    <span className="truncate" title={String(h.column.columnDef.header)}>{(h.column.columnDef.meta as { label: string }).label}</span>
                  ) : (
                    <span className="truncate">{flexRender(h.column.columnDef.header, h.getContext())}</span>
                  )}
                  {sort && type && sort.column === h.column.columnDef.header && <span className="text-run">{sort.desc ? '↓' : '↑'}</span>}
                </div>
                {type ? <div className="truncate text-[10.5px] text-muted-foreground">{baseType(type)}</div> : null}
                {h.column.getCanResize() && (
                  <div
                    aria-hidden
                    title="Drag to resize, double-click to reset"
                    className={cn(
                      'absolute top-0 -right-1 group-last/th:right-0 z-10 h-full w-2 cursor-col-resize touch-none select-none',
                      'after:absolute after:inset-y-0 after:left-1/2 after:w-0.5 after:-translate-x-1/2 hover:after:bg-primary/50',
                      h.column.getIsResizing() && 'after:bg-primary',
                    )}
                    onMouseDown={startResize(h.getResizeHandler())}
                    onTouchStart={startResize(h.getResizeHandler())}
                    onClick={(e) => e.stopPropagation()}
                    onDoubleClick={(e) => { e.stopPropagation(); h.column.resetSize() }}
                  />
                )}
              </div>
            )
          })}
        </div>
        <div style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
          {items.map((vi) => {
            const row = tableRows[vi.index]
            return (
              <div
                key={row.id}
                className="absolute left-0 flex w-full border-b border-border/60 hover:bg-accent/50"
                style={{ height: vi.size, transform: `translateY(${vi.start}px)` }}
              >
                {row.getVisibleCells().map((cell) => {
                  const type = (cell.column.columnDef.meta as { type?: string } | undefined)?.type ?? ''
                  return (
                    <div
                      key={cell.id}
                      style={{ width: cell.column.getSize() }}
                      className={cn(
                        'shrink-0 truncate border-r border-border/60 px-2 leading-7 last:border-r-0',
                        (cell.column.id === '__row' || isNumericType(type)) && 'text-right',
                      )}
                    >
                      {flexRender(cell.column.columnDef.cell, cell.getContext())}
                    </div>
                  )
                })}
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}
