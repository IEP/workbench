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

/** Human label for a cell, used when a chart picks its source. */
export function cellLabel(cell: Cell, cells: Cell[]) {
  if (cell.name) return cell.name
  const n = cells.filter((c) => c.kind === cell.kind).findIndex((c) => c.id === cell.id) + 1
  return `${cell.kind.toUpperCase()} ${n}`
}
