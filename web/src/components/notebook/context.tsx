import { createContext, useContext } from 'react'
import type { Cell, TableInfo } from '@/lib/api'

export type NotebookCtx = {
  wsId: number
  notebookId: number
  cells: Cell[]
  tables: TableInfo[]
  canEdit: boolean
  /** Values for the cells' {name:Type} placeholders, sent with every query of the notebook. */
  params: Record<string, string>
}

export const NotebookContext = createContext<NotebookCtx | null>(null)

export function useNotebook() {
  const ctx = useContext(NotebookContext)
  if (!ctx) throw new Error('useNotebook outside NotebookContext')
  return ctx
}

/**
 * The name other SQL cells read a SQL cell by (FROM revenue_by_region): its name, else its key, when it
 * is a plain identifier. The server decides what a name reads; this is for completion.
 */
export function readableName(cell: Cell): string | null {
  if (cell.kind !== 'sql') return null
  const ident = /^[A-Za-z_][A-Za-z0-9_]{0,62}$/
  for (const n of [cell.name?.trim(), cell.key]) if (n && ident.test(n)) return n
  return null
}

/** Human label for a cell, used when a chart picks its source. */
export function cellLabel(cell: Cell, cells: Cell[]) {
  return cell.name || defaultLabel(cell, cells)
}

/** What a cell without a name is called: its kind and its number among cells of that kind (SQL 2). */
export function defaultLabel(cell: Cell, cells: Cell[]) {
  const n = cells.filter((c) => c.kind === cell.kind).findIndex((c) => c.id === cell.id) + 1
  return `${cell.kind.toUpperCase()} ${n}`
}
