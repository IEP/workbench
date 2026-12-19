import { useEffect, useState } from 'react'
import { Link, useMatchRoute, useNavigate, useParams, useRouter } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  BoxIcon, ChevronRightIcon, ChevronsUpDownIcon, DatabaseIcon, EyeIcon, FilePlusIcon, FileTextIcon, FolderIcon, FolderOpenIcon,
  FolderPlusIcon, GitForkIcon, HomeIcon, GlobeIcon, KeyRoundIcon, LogOutIcon, MoreHorizontalIcon, PlusIcon, SearchIcon, ShieldIcon, SquareFunctionIcon, TableIcon,
  TerminalSquareIcon, TriangleAlertIcon, UploadIcon, UsersIcon, WorkflowIcon,
} from 'lucide-react'
import { toast } from 'sonner'
import { api, type NotebookSummary, type Session, type TableInfo, type Workspace, userTables } from '@/lib/api'
import { cubesQuery, tablesQuery } from '@/lib/queries'
import type { FolderNode } from '@/lib/folders'
import { FolderMenuContent, NotebookMenuContent } from '@/components/notebook/folders'
import { useNotebookFolders } from '@/components/notebook/folders-context'
import {
  Sidebar, SidebarContent, SidebarFooter, SidebarGroup, SidebarGroupAction, SidebarGroupContent, SidebarGroupLabel, SidebarHeader,
  SidebarMenu, SidebarMenuAction, SidebarMenuButton, SidebarMenuItem, SidebarMenuSkeleton, SidebarMenuSub, useSidebar,
} from '@/components/ui/sidebar'
import { SidebarResizeHandle } from '@/components/sidebar-resize'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Label } from '@/components/ui/label'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { Kbd, KbdGroup } from '@/components/ui/kbd'
import { cn, formatCount } from '@/lib/utils'
import { modKey } from '@/lib/keys'

export function AppSidebar({ workspace, session, onResize, onSearch }: {
  workspace: Workspace
  session: Session
  onResize: (px: number) => void
  onSearch: () => void
}) {
  const { setOpenMobile } = useSidebar()
  const router = useRouter()
  // On a phone the sidebar is a sheet over the page: get it out of the way once something is opened.
  useEffect(() => router.subscribe('onResolved', () => setOpenMobile(false)), [router, setOpenMobile])
  return (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <WorkspaceSwitcher current={workspace} workspaces={session.workspaces} />
      </SidebarHeader>
      <SidebarContent>
        <Destinations wsId={workspace.id} onSearch={onSearch} />
        <Notebooks />
        <SemanticModels wsId={workspace.id} canEdit={workspace.role !== 'viewer'} />
        <Tables wsId={workspace.id} />
      </SidebarContent>
      <SidebarFooter>
        <UserMenu wsId={workspace.id} session={session} />
      </SidebarFooter>
      <SidebarResizeHandle onResize={onResize} />
    </Sidebar>
  )
}

const DESTINATIONS = [
  { to: '/w/$ws', label: 'Overview', icon: HomeIcon, exact: true },
  { to: '/w/$ws/sources', label: 'Import data', icon: UploadIcon },
  { to: '/w/$ws/sql', label: 'SQL console', icon: TerminalSquareIcon },
  { to: '/w/$ws/explore', label: 'Explore', icon: BoxIcon },
  { to: '/w/$ws/lineage', label: 'Lineage', icon: GitForkIcon },
  { to: '/w/$ws/macros', label: 'Macros', icon: SquareFunctionIcon },
  { to: '/w/$ws/entities', label: 'Entities', icon: GlobeIcon },
  { to: '/w/$ws/settings', label: 'Members & settings', icon: UsersIcon },
] as const

function Destinations({ wsId, onSearch }: { wsId: number; onSearch: () => void }) {
  const matchRoute = useMatchRoute()
  const params = { ws: String(wsId) }
  return (
    <SidebarGroup>
      <SidebarMenu>
        <SidebarMenuItem>
          <SidebarMenuButton tooltip={`Search (${modKey} K)`} onClick={onSearch}>
            <SearchIcon />
            <span>Search</span>
            <KbdGroup className="ml-auto group-data-[collapsible=icon]:hidden"><Kbd>{modKey}</Kbd><Kbd>K</Kbd></KbdGroup>
          </SidebarMenuButton>
        </SidebarMenuItem>
        {DESTINATIONS.map((d) => (
          <SidebarMenuItem key={d.to}>
            <SidebarMenuButton asChild tooltip={d.label} isActive={!!matchRoute({ to: d.to, params, fuzzy: !('exact' in d) })}>
              <Link to={d.to} params={params}>
                <d.icon />
                <span>{d.label}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        ))}
      </SidebarMenu>
    </SidebarGroup>
  )
}

function Notebooks() {
  const { tree, loaded, canEdit, newNotebook, creatingNotebook, ask } = useNotebookFolders()
  const empty = !tree.folders.length && !tree.notebooks.length
  return (
    // Too deep to be useful as icons: collapsed, the Overview lists them.
    <SidebarGroup className="group-data-[collapsible=icon]:hidden">
      <SidebarGroupLabel>Notebooks</SidebarGroupLabel>
      {canEdit && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <SidebarGroupAction title="New notebook or folder">
              <PlusIcon />
              <span className="sr-only">New notebook or folder</span>
            </SidebarGroupAction>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" side="right" className="w-48">
            <DropdownMenuItem disabled={creatingNotebook} onSelect={() => newNotebook(null)}><FilePlusIcon /> New notebook</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => ask({ kind: 'new-folder', parentId: null })}><FolderPlusIcon /> New folder…</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <SidebarGroupContent>
        <SidebarMenu>
          {!loaded && [0, 1, 2].map((i) => <SidebarMenuItem key={i}><SidebarMenuSkeleton showIcon /></SidebarMenuItem>)}
          {tree.folders.map((node) => <FolderItem key={`f${node.folder.id}`} node={node} />)}
          {tree.notebooks.map((nb) => <NotebookItem key={nb.id} notebook={nb} />)}
          {loaded && empty && <li className="px-2 py-1 text-xs text-sidebar-foreground/60">No notebooks yet</li>}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  )
}

function FolderItem({ node }: { node: FolderNode }) {
  const { isExpanded, setExpanded, canEdit } = useNotebookFolders()
  const { folder } = node
  const open = isExpanded(folder.id)
  const FolderGlyph = open ? FolderOpenIcon : FolderIcon
  return (
    // A plain <li>: the row below is the menu item, so hovering a nested row doesn't reveal this folder's menu.
    <li className="min-w-0">
      <Collapsible open={open} onOpenChange={(o) => setExpanded(folder.id, o)}>
        <div data-sidebar="menu-item" className="group/menu-item relative">
          <CollapsibleTrigger asChild>
            <SidebarMenuButton title={folder.name}>
              <ChevronRightIcon className={cn('text-sidebar-foreground/60 transition-transform', open && 'rotate-90')} />
              <FolderGlyph className="text-sidebar-foreground/70" />
              <span>{folder.name}</span>
            </SidebarMenuButton>
          </CollapsibleTrigger>
          {canEdit && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <SidebarMenuAction showOnHover>
                  <MoreHorizontalIcon />
                  <span className="sr-only">Actions for folder {folder.name}</span>
                </SidebarMenuAction>
              </DropdownMenuTrigger>
              <FolderMenuContent node={node} side="right" />
            </DropdownMenu>
          )}
        </div>
        <CollapsibleContent>
          <SidebarMenuSub className="mr-0 pr-0">
            {node.folders.map((child) => <FolderItem key={`f${child.folder.id}`} node={child} />)}
            {node.notebooks.map((nb) => <NotebookItem key={nb.id} notebook={nb} />)}
            {!node.folders.length && !node.notebooks.length && <li className="px-2 py-1 text-xs text-sidebar-foreground/60">Empty</li>}
          </SidebarMenuSub>
        </CollapsibleContent>
      </Collapsible>
    </li>
  )
}

function NotebookItem({ notebook }: { notebook: NotebookSummary }) {
  const { wsId, activeNotebookId } = useNotebookFolders()
  return (
    <SidebarMenuItem>
      <SidebarMenuButton asChild isActive={notebook.id === activeNotebookId} title={notebook.title}>
        <Link to="/w/$ws/n/$notebook" params={{ ws: String(wsId), notebook: String(notebook.id) }}>
          <FileTextIcon className="text-sidebar-foreground/70" />
          <span>{notebook.title}</span>
        </Link>
      </SidebarMenuButton>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <SidebarMenuAction showOnHover>
            <MoreHorizontalIcon />
            <span className="sr-only">Actions for notebook {notebook.title}</span>
          </SidebarMenuAction>
        </DropdownMenuTrigger>
        <NotebookMenuContent notebook={notebook} side="right" />
      </DropdownMenu>
    </SidebarMenuItem>
  )
}

/** Cubes, linking to their editor. */
function SemanticModels({ wsId, canEdit }: { wsId: number; canEdit: boolean }) {
  const { data = [], isSuccess } = useQuery(cubesQuery(wsId))
  const params = useParams({ strict: false })
  const ws = String(wsId)
  return (
    <SidebarGroup className="group-data-[collapsible=icon]:hidden">
      <SidebarGroupLabel asChild>
        <Link to="/w/$ws/cubes" params={{ ws }}>Semantic models</Link>
      </SidebarGroupLabel>
      {canEdit && (
        <SidebarGroupAction asChild title="New cube">
          <Link to="/w/$ws/cubes/new" params={{ ws }}>
            <PlusIcon />
            <span className="sr-only">New cube</span>
          </Link>
        </SidebarGroupAction>
      )}
      <SidebarGroupContent>
        <SidebarMenu>
          {data.map((c) => (
            <SidebarMenuItem key={c.name}>
              <SidebarMenuButton asChild isActive={params.cube === c.name} title={c.description || c.title || c.name}>
                <Link to="/w/$ws/cubes/$cube" params={{ ws, cube: c.name }}>
                  <BoxIcon className="text-sidebar-foreground/70" />
                  <span className="min-w-0 flex-1 truncate font-mono text-[12.5px]">{c.name}</span>
                  {(c.problems.length > 0 || c.buildError) && <TriangleAlertIcon className="text-destructive" />}
                </Link>
              </SidebarMenuButton>
            </SidebarMenuItem>
          ))}
          {isSuccess && !data.length && (
            <li className="px-2 py-1 text-xs text-sidebar-foreground/60">{canEdit ? 'Describe a table once, explore it without SQL' : 'No cubes yet'}</li>
          )}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  )
}

const TABLE_ICON = { source: DatabaseIcon, analysis: WorkflowIcon, view: EyeIcon, table: TableIcon } as const

function Tables({ wsId }: { wsId: number }) {
  const { data: all = [], isSuccess } = useQuery(tablesQuery(wsId))
  const data = userTables(all)
  return (
    <SidebarGroup className="group-data-[collapsible=icon]:hidden">
      <SidebarGroupLabel>Tables</SidebarGroupLabel>
      <SidebarGroupContent>
        <SidebarMenu>
          {data.map((t) => <TableItem key={t.name} wsId={wsId} table={t} />)}
          {isSuccess && !data.length && <li className="px-2 py-1 text-xs text-sidebar-foreground/60">Import data to get started</li>}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  )
}

function TableItem({ wsId, table }: { wsId: number; table: TableInfo }) {
  const [open, setOpen] = useState(false)
  const params = useParams({ strict: false })
  const Icon = TABLE_ICON[table.kind] ?? TableIcon
  return (
    <Collapsible asChild open={open} onOpenChange={setOpen}>
      <SidebarMenuItem>
        <SidebarMenuButton asChild isActive={params.table === table.name} title={tableTitle(table)}>
          <Link to="/w/$ws/t/$table" params={{ ws: String(wsId), table: table.name }}>
            {table.cube
              ? <BoxIcon className="text-sidebar-foreground/70" aria-label="cube pre-aggregation" />
              : <Icon className={cn('text-sidebar-foreground/70', table.kind === 'analysis' && 'text-run')} />}
            <span className="min-w-0 flex-1 truncate font-mono text-[12.5px]">{table.name}</span>
            {table.rows != null && <span className="text-[11px] text-sidebar-foreground/60 tabular">{formatCount(table.rows)}</span>}
          </Link>
        </SidebarMenuButton>
        <CollapsibleTrigger asChild>
          <SidebarMenuAction aria-label={open ? 'Hide columns' : 'Show columns'}>
            <ChevronRightIcon className={cn('transition-transform', open && 'rotate-90')} />
          </SidebarMenuAction>
        </CollapsibleTrigger>
        <CollapsibleContent>
          <SidebarMenuSub className="mr-0">
            {table.columns.map((c) => (
              <li key={c.name} className="flex justify-between gap-2 px-2 py-0.5 font-mono text-[11.5px]" title={c.description || undefined}>
                <span className={cn('truncate', c.description && 'underline decoration-dotted underline-offset-2')}>{c.name}</span>
                <span className="truncate text-sidebar-foreground/60">{c.type}</span>
              </li>
            ))}
          </SidebarMenuSub>
        </CollapsibleContent>
      </SidebarMenuItem>
    </Collapsible>
  )
}

/** The table's tooltip: its name and kind, then its note. */
function tableTitle(table: TableInfo) {
  const head = table.cube ? `${table.name} (pre-aggregation of cube ${table.cube})` : `${table.name} (${table.kind})`
  return table.description ? `${head}\n\n${table.description}` : head
}

function WorkspaceSwitcher({ current, workspaces }: { current: Workspace; workspaces: Workspace[] }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { isMobile } = useSidebar()
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  const create = useMutation({
    mutationFn: () => api.createWorkspace(name.trim()),
    onSuccess: async (w) => {
      await qc.invalidateQueries({ queryKey: ['session'] })
      setCreating(false)
      setName('')
      void navigate({ to: '/w/$ws', params: { ws: String(w.id) } })
    },
    onError: (e) => toast.error(e.message),
  })
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <SidebarMenuButton size="lg" className="data-[state=open]:bg-sidebar-accent">
              <Avatar className="size-8 rounded-lg">
                <AvatarFallback className="rounded-lg bg-sidebar-primary text-xs font-bold text-sidebar-primary-foreground">{initials(current.name)}</AvatarFallback>
              </Avatar>
              <div className="grid min-w-0 flex-1 text-left leading-tight">
                <span className="truncate text-sm font-semibold">{current.name}</span>
                <span className="truncate text-xs text-sidebar-foreground/60">{current.role}</span>
              </div>
              <ChevronsUpDownIcon className="ml-auto text-sidebar-foreground/60" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" side={isMobile ? 'bottom' : 'right'} className="w-60">
            <DropdownMenuLabel>Workspaces</DropdownMenuLabel>
            {workspaces.map((w) => (
              <DropdownMenuItem key={w.id} onSelect={() => void navigate({ to: '/w/$ws', params: { ws: String(w.id) } })}>
                <span className="truncate">{w.name}</span>
                <span className="ml-auto text-[11px] text-muted-foreground">{w.role}</span>
              </DropdownMenuItem>
            ))}
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => setCreating(true)}><PlusIcon /> New workspace</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Dialog open={creating} onOpenChange={setCreating}>
          <DialogContent className="sm:max-w-sm">
            <DialogHeader>
              <DialogTitle>New workspace</DialogTitle>
              <DialogDescription>Its data, notebooks and connections are separate from other workspaces. You'll be its owner.</DialogDescription>
            </DialogHeader>
            <form className="grid gap-4" onSubmit={(e) => { e.preventDefault(); if (name.trim()) create.mutate() }}>
              <div className="grid gap-2">
                <Label htmlFor="workspace-name">Name</Label>
                <Input id="workspace-name" autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder="Marketing analytics" />
              </div>
              <DialogFooter>
                <DialogClose asChild><Button type="button" variant="outline">Cancel</Button></DialogClose>
                <Button type="submit" disabled={!name.trim() || create.isPending}>Create</Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}

function UserMenu({ wsId, session }: { wsId: number; session: Session }) {
  const navigate = useNavigate()
  const matchRoute = useMatchRoute()
  const { isMobile } = useSidebar()
  const logout = useMutation({
    mutationFn: api.logout,
    onSuccess: () => window.location.assign('/login'),
  })
  const params = { ws: String(wsId) }
  if (session.mode === 'single') {
    return (
      <SidebarMenu>
        <SidebarMenuItem>
          <SidebarMenuButton asChild tooltip="AI assistant keys" isActive={!!matchRoute({ to: '/w/$ws/account', params })}>
            <Link to="/w/$ws/account" params={params}>
              <KeyRoundIcon />
              <span className="min-w-0 flex-1 truncate">{session.user.username}</span>
              <Badge variant="run" className="group-data-[collapsible=icon]:hidden">single-user</Badge>
            </Link>
          </SidebarMenuButton>
        </SidebarMenuItem>
      </SidebarMenu>
    )
  }
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <SidebarMenuButton size="lg" className="data-[state=open]:bg-sidebar-accent">
              <UserAvatar name={session.user.username} />
              <div className="grid min-w-0 flex-1 text-left leading-tight">
                <span className="truncate text-sm font-medium">{session.user.username}</span>
                <span className="truncate text-xs text-sidebar-foreground/60">{session.user.admin ? 'administrator' : 'signed in'}</span>
              </div>
              <ChevronsUpDownIcon className="ml-auto text-sidebar-foreground/60" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" side={isMobile ? 'top' : 'right'} className="w-56">
            <DropdownMenuLabel className="flex items-center gap-2 font-normal">
              <UserAvatar name={session.user.username} />
              <span className="truncate font-medium text-foreground">{session.user.username}</span>
              {session.user.admin && <Badge variant="outline" className="ml-auto">admin</Badge>}
            </DropdownMenuLabel>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => void navigate({ to: '/w/$ws/account', params })}><KeyRoundIcon /> Password, tokens &amp; AI keys</DropdownMenuItem>
            {session.user.admin && (
              <DropdownMenuItem onSelect={() => void navigate({ to: '/w/$ws/admin', params })}><ShieldIcon /> Manage accounts</DropdownMenuItem>
            )}
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => logout.mutate()}><LogOutIcon /> Sign out</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}

const initials = (name: string) => name.trim().slice(0, 1).toUpperCase() || '?'

function UserAvatar({ name }: { name: string }) {
  return (
    <Avatar className="size-8 rounded-lg">
      <AvatarFallback className="rounded-lg text-xs">{initials(name)}</AvatarFallback>
    </Avatar>
  )
}
