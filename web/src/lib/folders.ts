import { useState } from 'react'
import type { Folder, NotebookList, NotebookSummary } from '@/lib/api'

/** A folder with its subfolders (by name) and notebooks (by title). */
export type FolderNode = { folder: Folder; folders: FolderNode[]; notebooks: NotebookSummary[] }

/** The workspace's folder tree: top-level folders and notebooks, plus every folder by id. */
export type NotebookTree = { folders: FolderNode[]; notebooks: NotebookSummary[]; byId: Map<number, FolderNode> }

const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true })
const byName = (a: FolderNode, b: FolderNode) => collator.compare(a.folder.name, b.folder.name)
const byTitle = (a: NotebookSummary, b: NotebookSummary) => collator.compare(a.title, b.title)

/**
 * The folder and its ancestors, nearest first. Stops at a missing parent, and at a loop should the data
 * ever have one.
 */
export function folderChain(byId: Map<number, FolderNode>, folderId: number | null): number[] {
  const chain: number[] = []
  for (let id = folderId; id != null && !chain.includes(id); ) {
    const node = byId.get(id)
    if (!node) break
    chain.push(id)
    id = node.folder.parentId
  }
  return chain
}

export function buildNotebookTree(list: NotebookList | undefined): NotebookTree {
  const byId = new Map<number, FolderNode>()
  for (const folder of list?.folders ?? []) byId.set(folder.id, { folder, folders: [], notebooks: [] })
  const tree: NotebookTree = { folders: [], notebooks: [], byId }
  for (const node of byId.values()) {
    const parentId = node.folder.parentId
    // A folder whose parent isn't listed (deleted meanwhile) shows at the top level rather than vanishing.
    const parent = parentId == null || folderChain(byId, parentId).includes(node.folder.id) ? undefined : byId.get(parentId)
    ;(parent ? parent.folders : tree.folders).push(node)
  }
  for (const nb of list?.notebooks ?? []) {
    const folder = nb.folderId == null ? undefined : byId.get(nb.folderId)
    ;(folder ? folder.notebooks : tree.notebooks).push(nb)
  }
  tree.folders.sort(byName)
  tree.notebooks.sort(byTitle)
  for (const node of byId.values()) {
    node.folders.sort(byName)
    node.notebooks.sort(byTitle)
  }
  return tree
}

/** The folder's id and those of every folder inside it, at any depth. */
export function subtreeIds(node: FolderNode): Set<number> {
  const ids = new Set<number>()
  const walk = (n: FolderNode) => {
    ids.add(n.folder.id)
    n.folders.forEach(walk)
  }
  walk(node)
  return ids
}

/** Notebooks in the folder, at any depth. */
export function notebookCount(node: FolderNode): number {
  return node.notebooks.length + node.folders.reduce((sum, f) => sum + notebookCount(f), 0)
}

const expandedKey = (ws: number) => `workbench.folders.${ws}.expanded`

function readExpanded(wsId: number): Set<number> {
  try {
    const ids: unknown = JSON.parse(localStorage.getItem(expandedKey(wsId)) ?? '[]')
    return new Set(Array.isArray(ids) ? ids.filter((id): id is number => typeof id === 'number') : [])
  } catch {
    return new Set()
  }
}

/** Which folders are expanded, kept per workspace in this browser. Mount it once per workspace. */
export function useExpandedFolders(wsId: number) {
  const [expanded, setExpanded] = useState(() => readExpanded(wsId))
  const update = (change: (next: Set<number>) => void) =>
    setExpanded((prev) => {
      const next = new Set(prev)
      change(next)
      try {
        localStorage.setItem(expandedKey(wsId), JSON.stringify([...next]))
      } catch {
        /* storage full or unavailable: the state just isn't remembered */
      }
      return next
    })
  return {
    isExpanded: (id: number) => expanded.has(id),
    setExpanded: (id: number, open: boolean) => update((s) => (open ? s.add(id) : s.delete(id))),
    expand: (ids: number[]) => {
      if (ids.some((id) => !expanded.has(id))) update((s) => ids.forEach((id) => s.add(id)))
    },
  }
}
