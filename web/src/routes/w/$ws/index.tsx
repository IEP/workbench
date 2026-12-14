import { Link, createFileRoute } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { DatabaseIcon, FileTextIcon, FolderIcon, FolderPlusIcon, MoreHorizontalIcon, NotebookIcon, PlusIcon, RefreshCwIcon, UploadIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type NotebookSummary } from '@/lib/api'
import { notebookCount, type FolderNode } from '@/lib/folders'
import { FolderMenuContent, NotebookMenuContent } from '@/components/notebook/folders'
import { useNotebookFolders } from '@/components/notebook/folders-context'
import { sourcesQuery } from '@/lib/queries'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { DropdownMenu, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Item, ItemActions, ItemContent, ItemDescription, ItemMedia, ItemTitle } from '@/components/ui/item'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { ago, formatCount } from '@/lib/utils'

export const Route = createFileRoute('/w/$ws/')({ component: Overview })

function Overview() {
  const { workspace } = Route.useRouteContext()
  const wsId = workspace.id
  const { data: sources = [] } = useQuery(sourcesQuery(wsId))
  const { tree, loaded, canEdit, newNotebook, creatingNotebook, ask } = useNotebookFolders()

  return (
    <div className="mx-auto max-w-4xl px-4 py-8 sm:px-8 sm:py-10">
      <h1 className="text-2xl font-semibold tracking-tight">{workspace.name}</h1>
      <p className="mt-1 text-sm text-muted-foreground">
        Import data, explore it with SQL, and keep charts and notes together in notebooks.
      </p>

      <section className="mt-8">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">Notebooks</h2>
          {canEdit && (
            <div className="flex gap-2">
              <Button size="sm" variant="outline" onClick={() => ask({ kind: 'new-folder', parentId: null })}>
                <FolderPlusIcon /> New folder
              </Button>
              <Button size="sm" onClick={() => newNotebook(null)} disabled={creatingNotebook}>
                <PlusIcon /> New notebook
              </Button>
            </div>
          )}
        </div>
        {tree.folders.length || tree.notebooks.length ? (
          <div className="grid gap-5">
            {tree.folders.map((node) => <FolderSection key={node.folder.id} node={node} />)}
            {tree.notebooks.length > 0 && <NotebookGrid notebooks={tree.notebooks} />}
          </div>
        ) : (
          loaded && (
            <Empty className="border">
              <EmptyHeader>
                <EmptyMedia variant="icon"><NotebookIcon /></EmptyMedia>
                <EmptyTitle>No notebooks yet</EmptyTitle>
                <EmptyDescription>Create one to start querying.</EmptyDescription>
              </EmptyHeader>
            </Empty>
          )
        )}
      </section>

      <section className="mt-10">
        <div className="mb-3 flex items-center justify-between">
          <h2 className="text-sm font-semibold">Data sources</h2>
          <Button size="sm" variant="outline" asChild>
            <Link to="/w/$ws/sources" params={{ ws: String(wsId) }}><UploadIcon /> Import</Link>
          </Button>
        </div>
        {sources.length ? (
          <div className="overflow-hidden rounded-lg border bg-card">
            <Table>
              <TableHeader className="bg-muted/60">
                <TableRow>
                  <TableHead>Table</TableHead>
                  <TableHead>Origin</TableHead>
                  <TableHead className="text-right">Rows</TableHead>
                  <TableHead className="text-right">Updated</TableHead>
                  <TableHead className="w-10"><span className="sr-only">Actions</span></TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {sources.map((s) => (
                  <TableRow key={s.id}>
                    <TableCell className="font-mono text-[13px]">{s.table}</TableCell>
                    <TableCell className="text-muted-foreground">
                      <Badge variant="outline" className="mr-1.5">{s.kind}</Badge>
                      {s.origin}
                    </TableCell>
                    <TableCell className="text-right tabular">
                      {s.rowCount != null ? formatCount(s.rowCount) : '—'}
                    </TableCell>
                    <TableCell className="text-right text-muted-foreground">{ago(s.refreshedAt ?? s.createdAt)}</TableCell>
                    <TableCell className="py-1 text-right">
                      {s.refreshable && <RefreshButton wsId={wsId} id={s.id} />}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        ) : (
          <Empty className="border">
            <EmptyHeader>
              <EmptyMedia variant="icon"><DatabaseIcon /></EmptyMedia>
              <EmptyTitle>No data yet</EmptyTitle>
              <EmptyDescription>Upload a CSV, TSV or JSONL file, or paste some rows.</EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
      </section>
    </div>
  )
}

/** A folder's heading, then its subfolders (indented) and its notebooks. */
function FolderSection({ node }: { node: FolderNode }) {
  const { canEdit } = useNotebookFolders()
  const count = notebookCount(node)
  return (
    <div className="grid gap-2">
      <div className="flex min-w-0 items-center gap-2 text-sm">
        <FolderIcon className="size-4 shrink-0 text-muted-foreground" />
        <span className="truncate font-medium">{node.folder.name}</span>
        <span className="shrink-0 text-xs text-muted-foreground">{count === 1 ? '1 notebook' : `${count} notebooks`}</span>
        {canEdit && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-xs" aria-label={`Actions for folder ${node.folder.name}`}>
                <MoreHorizontalIcon />
              </Button>
            </DropdownMenuTrigger>
            <FolderMenuContent node={node} />
          </DropdownMenu>
        )}
      </div>
      {node.folders.length || node.notebooks.length ? (
        <div className="grid gap-4">
          {node.folders.length > 0 && (
            <div className="ml-2 grid gap-4 border-l pl-4">
              {node.folders.map((child) => <FolderSection key={child.folder.id} node={child} />)}
            </div>
          )}
          {node.notebooks.length > 0 && <NotebookGrid notebooks={node.notebooks} />}
        </div>
      ) : (
        <Item variant="muted" size="sm" className="border-dashed border-border text-xs text-muted-foreground">Empty folder</Item>
      )}
    </div>
  )
}

function NotebookGrid({ notebooks }: { notebooks: NotebookSummary[] }) {
  const { wsId } = useNotebookFolders()
  return (
    <ul className="grid gap-2 sm:grid-cols-2">
      {notebooks.map((nb) => (
        <Item key={nb.id} asChild variant="outline" size="sm" className="relative bg-card hover:border-ring/40">
          <li>
            <ItemMedia variant="icon"><FileTextIcon /></ItemMedia>
            <ItemContent className="min-w-0">
              <ItemTitle className="w-full">
                {/* The whole card opens it; the menu sits above the link. */}
                <Link to="/w/$ws/n/$notebook" params={{ ws: String(wsId), notebook: String(nb.id) }} className="truncate after:absolute after:inset-0">
                  {nb.title}
                </Link>
              </ItemTitle>
              <ItemDescription>edited {ago(nb.updatedAt)}</ItemDescription>
            </ItemContent>
            <ItemActions className="relative">
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button variant="ghost" size="icon-sm" aria-label={`Actions for notebook ${nb.title}`}>
                    <MoreHorizontalIcon />
                  </Button>
                </DropdownMenuTrigger>
                <NotebookMenuContent notebook={nb} align="end" />
              </DropdownMenu>
            </ItemActions>
          </li>
        </Item>
      ))}
    </ul>
  )
}

function RefreshButton({ wsId, id }: { wsId: number; id: number }) {
  const qc = useQueryClient()
  const refresh = useMutation({
    mutationFn: () => api.refreshSource(wsId, id),
    onSuccess: (s) => {
      toast.success(`Refreshed ${s.table}: ${formatCount(s.rowCount ?? 0)} rows`)
      void qc.invalidateQueries({ queryKey: ['sources', wsId] })
      void qc.invalidateQueries({ queryKey: ['tables', wsId] })
    },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <Button variant="ghost" size="icon-sm" onClick={() => refresh.mutate()} disabled={refresh.isPending} aria-label="Refresh from source" title="Refresh from source">
      {refresh.isPending ? <Spinner /> : <RefreshCwIcon />}
    </Button>
  )
}
