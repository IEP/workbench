import { createContext, useContext } from 'react'
import type { NotebookTree } from '@/lib/folders'

/** An action waiting for its dialog. */
export type Pending =
  | { kind: 'new-folder'; parentId: number | null }
  | { kind: 'rename'; folderId: number }
  | { kind: 'move-folder'; folderId: number }
  | { kind: 'delete'; folderId: number }
  | { kind: 'move-notebook'; notebookId: number }

export type NotebookFolders = {
  wsId: number
  canEdit: boolean
  loaded: boolean
  tree: NotebookTree
  /** The notebook open in the editor or as a report. */
  activeNotebookId: number | null
  isExpanded: (folderId: number) => boolean
  setExpanded: (folderId: number, open: boolean) => void
  creatingNotebook: boolean
  /** Creates a notebook (in a folder, or at the top level) and opens it. */
  newNotebook: (folderId: number | null) => void
  /** Opens the dialog for that action. */
  ask: (action: Pending) => void
}

export const NotebookFoldersContext = createContext<NotebookFolders | null>(null)

export function useNotebookFolders() {
  const ctx = useContext(NotebookFoldersContext)
  if (!ctx) throw new Error('useNotebookFolders outside NotebookFoldersProvider')
  return ctx
}
