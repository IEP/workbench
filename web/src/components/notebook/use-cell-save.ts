import { useCallback, useEffect, useRef } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, type Cell, type Notebook } from '@/lib/api'
import { toast } from 'sonner'

type Patch = { content?: string; config?: object; name?: string }

/** Debounced autosave for a cell: edits coalesce for 600ms, and pending edits flush on unmount. */
export function useCellSave(wsId: number, notebookId: number, cellId: number) {
  const qc = useQueryClient()
  const pending = useRef<Patch | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  const flush = useCallback(async () => {
    clearTimeout(timer.current)
    const patch = pending.current
    if (!patch) return
    pending.current = null
    try {
      const updated = await api.updateCell(wsId, notebookId, cellId, patch)
      qc.setQueryData<Notebook>(['notebook', wsId, notebookId], (nb) =>
        nb ? { ...nb, cells: nb.cells.map((c: Cell) => (c.id === cellId ? updated : c)) } : nb,
      )
    } catch (e) {
      toast.error(`Could not save cell: ${(e as Error).message}`)
    }
  }, [qc, wsId, notebookId, cellId])

  const save = useCallback(
    (patch: Patch, immediate = false) => {
      pending.current = { ...pending.current, ...patch }
      clearTimeout(timer.current)
      if (immediate) void flush()
      else timer.current = setTimeout(() => void flush(), 600)
    },
    [flush],
  )

  useEffect(() => () => void flush(), [flush])
  return { save, flush }
}
