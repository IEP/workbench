import { useCallback, useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, type Cell, type Notebook } from '@/lib/api'
import { toast } from 'sonner'
import { cellLabel, useNotebook } from './context'

type Patch = { content?: string; config?: object; name?: string }

/**
 * Debounced autosave for a cell: edits coalesce for 600ms, and pending edits flush on unmount.
 * `pending` says whether there are edits not sent yet, `saving` whether a save is on its way;
 * `savedHere` whether a version of the cell (its updatedAt) came from this page's own save. `settled`
 * changes each time a save finishes. `restore` drops unsent edits and saves `patch` now.
 */
export function useCellSave(wsId: number, notebookId: number, cellId: number) {
  const qc = useQueryClient()
  const pendingPatch = useRef<Patch | null>(null)
  const inFlight = useRef(0)
  // updatedAt of the versions this page saved: their echoes aren't changes made elsewhere.
  const mine = useRef(new Set<string>())
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const [settled, setSettled] = useState(0)

  const flush = useCallback(async () => {
    clearTimeout(timer.current)
    const patch = pendingPatch.current
    if (!patch) return
    pendingPatch.current = null
    inFlight.current++
    try {
      const updated = await api.updateCell(wsId, notebookId, cellId, patch)
      mine.current.add(updated.updatedAt)
      // A change made elsewhere after this save may already be here: the newer version stays.
      qc.setQueryData<Notebook>(['notebook', wsId, notebookId], (nb) =>
        nb
          ? { ...nb, cells: nb.cells.map((c: Cell) => (c.id === cellId && Date.parse(c.updatedAt) <= Date.parse(updated.updatedAt) ? updated : c)) }
          : nb,
      )
    } catch (e) {
      toast.error(`Could not save cell: ${(e as Error).message}`)
    } finally {
      inFlight.current--
      setSettled((n) => n + 1)
    }
  }, [qc, wsId, notebookId, cellId])

  const save = useCallback(
    (patch: Patch, immediate = false) => {
      pendingPatch.current = { ...pendingPatch.current, ...patch }
      clearTimeout(timer.current)
      if (immediate) void flush()
      else timer.current = setTimeout(() => void flush(), 600)
    },
    [flush],
  )

  const pending = useCallback(() => pendingPatch.current !== null, [])
  const saving = useCallback(() => inFlight.current > 0, [])
  const savedHere = useCallback((updatedAt: string) => mine.current.has(updatedAt), [])
  const restore = useCallback(
    (patch: Patch) => {
      clearTimeout(timer.current)
      pendingPatch.current = patch
      void flush()
    },
    [flush],
  )

  useEffect(() => () => void flush(), [flush])
  return { save, flush, sync: { pending, saving, savedHere, settled, restore } }
}

type CellSync = ReturnType<typeof useCellSave>['sync']

/**
 * Cells keep what's being edited in local state, so a change made elsewhere (the CLI, another tab)
 * wouldn't show. When the cell's server copy changes, `adopt` takes it. With edits here not sent yet,
 * those win: they're saved over it, and a toast says so (the other version stays in the notebook's
 * history). While a save is on its way it waits: the change may have landed after that save.
 */
export function useServerCell(cell: Cell, { pending, saving, savedHere, settled, restore }: CellSync, adopt: (cell: Cell) => void) {
  const { cells } = useNotebook()
  const cellsRef = useRef(cells)
  const adoptRef = useRef(adopt)
  useEffect(() => {
    cellsRef.current = cells
    adoptRef.current = adopt
  })
  // The version local state reflects, and the last one warned about.
  const shown = useRef(cell.updatedAt)
  const warned = useRef<string | null>(null)
  useEffect(() => {
    const at = cell.updatedAt
    if (at === shown.current || savedHere(at)) {
      shown.current = at
      return
    }
    if (pending()) {
      if (warned.current !== at) {
        warned.current = at
        const label = cell.name || cellLabel(cell, cellsRef.current).replace(/^MARKDOWN/, 'Note')
        const theirs = cell
        toast.warning(`${label} was changed elsewhere; your edit replaces that change`, {
          description: 'Edits from the CLI also stay in the notebook’s History.',
          duration: 15_000,
          action: {
            label: 'Use theirs',
            // Saved back as well: by now this page's edit may already have replaced it.
            onClick: () => {
              restore({ content: theirs.content, config: theirs.config, name: theirs.name ?? undefined })
              adoptRef.current(theirs)
            },
          },
        })
      }
      return
    }
    if (saving()) return // decided once the save settles
    shown.current = at
    adoptRef.current(cell)
    // oxlint-disable-next-line react/exhaustive-effect-dependencies -- settled re-runs this once a save finishes
  }, [cell, pending, saving, savedHere, settled, restore])
}
