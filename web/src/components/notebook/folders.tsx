import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from '@tanstack/react-router'
import { CornerLeftUpIcon, FilePlusIcon, FolderIcon, FolderInputIcon, FolderPlusIcon, PencilIcon, PresentationIcon, Trash2Icon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type Folder, type NotebookSummary } from '@/lib/api'
import { notebooksQuery } from '@/lib/queries'
import { buildNotebookTree, folderChain, subtreeIds, useExpandedFolders, type FolderNode, type NotebookTree } from '@/lib/folders'
import { NotebookFoldersContext, useNotebookFolders, type NotebookFolders, type Pending } from '@/components/notebook/folders-context'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from '@/components/ui/alert-dialog'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Label } from '@/components/ui/label'
import { DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator } from '@/components/ui/dropdown-menu'

/**
 * The workspace's notebook tree, which folders are expanded, and the dialogs that change it. One per
 * workspace (key it by the workspace), above the sidebar: the sidebar's content remounts when it turns into
 * a sheet, and the Overview shares the same state and dialogs.
 */
export function NotebookFoldersProvider({ wsId, canEdit, children }: { wsId: number; canEdit: boolean; children: React.ReactNode }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { data, isSuccess } = useQuery(notebooksQuery(wsId))
  const tree = buildNotebookTree(data)
  const { isExpanded, setExpanded, expand } = useExpandedFolders(wsId)
  const [pending, setPending] = useState<Pending | null>(null)

  const params = useParams({ strict: false })
  const activeNotebookId = params.notebook ? Number(params.notebook) : null
  const activeFolderId = data?.notebooks.find((n) => n.id === activeNotebookId)?.folderId ?? null
  // Opening a notebook, or it (or a folder above it) moving, expands the folders it is in, once: they can
  // still be collapsed afterwards.
  const activeChain = folderChain(tree.byId, activeFolderId)
  const revealKey = isSuccess ? `${activeNotebookId}:${activeChain.join('/')}` : null
  const [revealed, setRevealed] = useState<string | null>(null)
  if (revealKey !== revealed) {
    setRevealed(revealKey)
    expand(activeChain)
  }

  const createNotebook = useMutation({
    mutationFn: (folderId: number | null) => api.createNotebook(wsId, undefined, folderId),
    onSuccess: async (nb) => {
      await qc.invalidateQueries({ queryKey: ['notebooks', wsId] })
      void navigate({ to: '/w/$ws/n/$notebook', params: { ws: String(wsId), notebook: String(nb.id) } })
    },
    onError: (e) => toast.error(e.message),
  })

  const value: NotebookFolders = {
    wsId,
    canEdit,
    loaded: isSuccess,
    tree,
    activeNotebookId,
    isExpanded,
    setExpanded,
    creatingNotebook: createNotebook.isPending,
    newNotebook: (folderId) => createNotebook.mutate(folderId),
    ask: setPending,
  }
  const close = () => setPending(null)
  return (
    <NotebookFoldersContext.Provider value={value}>
      {children}
      {canEdit && pending && (
        <FolderDialogs
          key={JSON.stringify(pending)}
          pending={pending}
          tree={tree}
          notebooks={data?.notebooks ?? []}
          wsId={wsId}
          onDone={close}
          onCreated={(f) => f.parentId != null && expand(folderChain(tree.byId, f.parentId))}
        />
      )}
    </NotebookFoldersContext.Provider>
  )
}

function FolderDialogs({ pending, tree, notebooks, wsId, onDone, onCreated }: {
  pending: Pending
  tree: NotebookTree
  notebooks: NotebookSummary[]
  wsId: number
  onDone: () => void
  onCreated: (folder: Folder) => void
}) {
  const qc = useQueryClient()
  const mutation = useMutation({
    mutationFn: (run: () => Promise<unknown>) => run(),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ['notebooks', wsId] })
      onDone()
    },
    onError: (e) => toast.error(e.message),
  })
  const run = (fn: () => Promise<unknown>) => mutation.mutate(fn)
  const dialog = (title: string, description: string, body: React.ReactNode) => (
    <Dialog open onOpenChange={(open) => !open && onDone()}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle className="break-words">{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        {body}
      </DialogContent>
    </Dialog>
  )

  if (pending.kind === 'new-folder') {
    const parent = pending.parentId == null ? undefined : tree.byId.get(pending.parentId)
    return dialog(
      parent ? `New folder in “${parent.folder.name}”` : 'New folder',
      'Folders group notebooks and can hold other folders.',
      <NameForm initial="" action="Create" pending={mutation.isPending} onCancel={onDone} onSubmit={(name) => run(async () => onCreated(await api.createFolder(wsId, name, pending.parentId)))} />,
    )
  }
  if (pending.kind === 'move-notebook') {
    const nb = notebooks.find((n) => n.id === pending.notebookId)
    if (!nb) return null
    return (
      <FolderPicker
        title={`Move “${nb.title}”`}
        description="Pick the folder it goes in."
        tree={tree}
        current={nb.folderId}
        pending={mutation.isPending}
        onPick={(id) => run(() => api.moveNotebook(wsId, nb.id, id))}
        onCancel={onDone}
      />
    )
  }
  const node = tree.byId.get(pending.folderId)
  if (!node) return null
  const { folder } = node
  if (pending.kind === 'rename') {
    return dialog(
      'Rename folder',
      'Names are unique among the folders next to it.',
      <NameForm initial={folder.name} action="Rename" pending={mutation.isPending} onCancel={onDone} onSubmit={(name) => run(() => api.renameFolder(wsId, folder.id, name))} />,
    )
  }
  if (pending.kind === 'move-folder') {
    return (
      <FolderPicker
        title={`Move “${folder.name}”`}
        description="It moves with everything in it."
        tree={tree}
        current={folder.parentId}
        exclude={subtreeIds(node)}
        pending={mutation.isPending}
        onPick={(id) => run(() => api.moveFolder(wsId, folder.id, id))}
        onCancel={onDone}
      />
    )
  }
  const parent = folder.parentId == null ? undefined : tree.byId.get(folder.parentId)
  const destination = parent ? `“${parent.folder.name}”` : 'the top level'
  const contents = [plural(node.notebooks.length, 'notebook'), plural(node.folders.length, 'subfolder')].filter(Boolean).join(' and ')
  return (
    <AlertDialog open onOpenChange={(open) => !open && onDone()}>
      <AlertDialogContent size="sm">
        <AlertDialogHeader>
          <AlertDialogTitle className="break-words">Delete “{folder.name}”?</AlertDialogTitle>
          <AlertDialogDescription>
            {contents ? `Everything in it (${contents}) moves up to ${destination}; nothing else is deleted.` : 'The folder is empty.'}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={mutation.isPending}
            // Stays open until the folder is gone, so a refusal shows while the dialog is still up.
            onClick={(e) => { e.preventDefault(); run(() => api.deleteFolder(wsId, folder.id)) }}
          >
            Delete folder
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

const plural = (n: number, word: string) => (n === 0 ? '' : n === 1 ? `1 ${word}` : `${n} ${word}s`)

function NameForm({ initial, action, pending, onSubmit, onCancel }: {
  initial: string
  action: string
  pending: boolean
  onSubmit: (name: string) => void
  onCancel: () => void
}) {
  const [name, setName] = useState(initial)
  const trimmed = name.trim()
  const submit = () => trimmed && trimmed !== initial && onSubmit(trimmed)
  return (
    <form className="grid gap-4" onSubmit={(e) => { e.preventDefault(); submit() }}>
      <div className="grid gap-2">
        <Label htmlFor="folder-name">Name</Label>
        <Input id="folder-name" autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder="Weekly reports" />
      </div>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onCancel}>Cancel</Button>
        <Button type="submit" disabled={!trimmed || trimmed === initial || pending}>{action}</Button>
      </DialogFooter>
    </form>
  )
}

/** A searchable list of the top level and every folder, indented; picking one moves the item there. */
function FolderPicker({ title, description, tree, current, exclude, pending, onPick, onCancel }: {
  title: string
  description: string
  tree: NotebookTree
  current: number | null
  exclude?: Set<number>
  pending: boolean
  onPick: (folderId: number | null) => void
  onCancel: () => void
}) {
  const rows: { node: FolderNode; depth: number; path: string }[] = []
  const walk = (nodes: FolderNode[], depth: number, path: string) => {
    for (const node of nodes) {
      if (exclude?.has(node.folder.id)) continue
      const here = path ? `${path} / ${node.folder.name}` : node.folder.name
      rows.push({ node, depth, path: here })
      walk(node.folders, depth + 1, here)
    }
  }
  walk(tree.folders, 1, '')
  const item = (folderId: number | null, depth: number, label: string, path: string, Icon: typeof FolderIcon) => {
    const here = folderId === current
    return (
      <CommandItem
        key={folderId ?? 'top'}
        // Names repeat across folders: the id keeps items apart, the path is what the search matches.
        value={String(folderId ?? 'top')}
        keywords={[path]}
        disabled={here || pending}
        onSelect={() => onPick(folderId)}
        style={{ paddingLeft: `${0.5 + depth * 1.125}rem` }}
        title={path}
      >
        <Icon />
        <span className="truncate">{label}</span>
        {here && <span className="ml-auto shrink-0 text-xs text-muted-foreground">current</span>}
      </CommandItem>
    )
  }
  return (
    <Dialog open onOpenChange={(open) => !open && onCancel()}>
      <DialogContent className="gap-0 overflow-hidden p-0 sm:max-w-md">
        <DialogHeader className="px-4 pt-4 pb-3">
          <DialogTitle className="break-words">{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <Command className="border-t">
          <CommandInput placeholder="Search folders…" />
          <CommandList className="max-h-80">
            <CommandEmpty>No folder matches.</CommandEmpty>
            <CommandGroup>
              {item(null, 0, 'Top level', 'Top level', CornerLeftUpIcon)}
              {rows.map(({ node, depth, path }) => item(node.folder.id, depth, node.folder.name, path, FolderIcon))}
            </CommandGroup>
          </CommandList>
        </Command>
      </DialogContent>
    </Dialog>
  )
}

/** Folder actions for editors; render it inside a DropdownMenu. */
export function FolderMenuContent({ node, align = 'start', side }: { node: FolderNode; align?: 'start' | 'end'; side?: 'right' | 'bottom' }) {
  const { ask, newNotebook, setExpanded } = useNotebookFolders()
  const id = node.folder.id
  return (
    <DropdownMenuContent align={align} side={side} className="w-52">
      <DropdownMenuItem onSelect={() => { setExpanded(id, true); newNotebook(id) }}><FilePlusIcon /> New notebook here</DropdownMenuItem>
      <DropdownMenuItem onSelect={() => ask({ kind: 'new-folder', parentId: id })}><FolderPlusIcon /> New subfolder…</DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem onSelect={() => ask({ kind: 'rename', folderId: id })}><PencilIcon /> Rename…</DropdownMenuItem>
      <DropdownMenuItem onSelect={() => ask({ kind: 'move-folder', folderId: id })}><FolderInputIcon /> Move to…</DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem variant="destructive" onSelect={() => ask({ kind: 'delete', folderId: id })}><Trash2Icon /> Delete folder…</DropdownMenuItem>
    </DropdownMenuContent>
  )
}

/** Notebook actions; render it inside a DropdownMenu. Moving needs an editor. */
export function NotebookMenuContent({ notebook, align = 'start', side }: { notebook: NotebookSummary; align?: 'start' | 'end'; side?: 'right' | 'bottom' }) {
  const { wsId, canEdit, ask } = useNotebookFolders()
  return (
    <DropdownMenuContent align={align} side={side} className="w-52">
      <DropdownMenuItem asChild>
        <Link to="/w/$ws/r/$notebook" params={{ ws: String(wsId), notebook: String(notebook.id) }}><PresentationIcon /> Open as report</Link>
      </DropdownMenuItem>
      {canEdit && (
        <DropdownMenuItem onSelect={() => ask({ kind: 'move-notebook', notebookId: notebook.id })}><FolderInputIcon /> Move to…</DropdownMenuItem>
      )}
    </DropdownMenuContent>
  )
}
