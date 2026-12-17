import { Link, Outlet, createFileRoute, notFound, useParams, useRouterState } from '@tanstack/react-router'
import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { notebooksQuery, requireSession } from '@/lib/queries'
import { AppSidebar } from '@/components/app-sidebar'
import { SearchDialog } from '@/components/search-dialog'
import { ThemeMenu } from '@/components/theme-menu'
import { storedSidebarWidth } from '@/lib/sidebar-width'
import { useWorkspaceLive } from '@/lib/live'
import { NotebookFoldersProvider } from '@/components/notebook/folders'
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar'
import { Separator } from '@/components/ui/separator'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { Kbd, KbdGroup } from '@/components/ui/kbd'
import { Breadcrumb, BreadcrumbItem, BreadcrumbLink, BreadcrumbList, BreadcrumbPage, BreadcrumbSeparator } from '@/components/ui/breadcrumb'

export const Route = createFileRoute('/w/$ws')({
  beforeLoad: async ({ context, params, location }) => {
    const session = await requireSession(context.queryClient, location.href)
    const workspace = session.workspaces.find((w) => String(w.id) === params.ws)
    if (!workspace) throw notFound()
    return { workspace, session }
  },
  component: WorkspaceLayout,
})

const modKey = /Mac|iPhone|iPad/.test(navigator.userAgent) ? '⌘' : 'Ctrl'

/** Whether the sidebar was expanded last time; the sidebar remembers it in a cookie. */
const sidebarWasOpen = () => !/(?:^|;\s*)sidebar_state=false(?:;|$)/.test(document.cookie)

function WorkspaceLayout() {
  const { workspace, session } = Route.useRouteContext()
  const [sidebarWidth, setSidebarWidth] = useState(storedSidebarWidth)
  const [searchOpen, setSearchOpen] = useState(false)
  useWorkspaceLive(workspace.id)
  return (
    <NotebookFoldersProvider key={workspace.id} wsId={workspace.id} canEdit={workspace.role !== 'viewer'}>
      <SidebarProvider
        defaultOpen={sidebarWasOpen()}
        className="h-svh min-h-0"
        style={{ '--sidebar-width': `${sidebarWidth}px` } as React.CSSProperties}
      >
        <AppSidebar workspace={workspace} session={session} onResize={setSidebarWidth} onSearch={() => setSearchOpen(true)} />
        <SidebarInset className="min-h-0 min-w-0 overflow-hidden">
          <header className="flex h-10 shrink-0 items-center gap-2 border-b px-3 print:hidden">
            <Tooltip>
              <TooltipTrigger asChild>
                <SidebarTrigger className="-ml-1" />
              </TooltipTrigger>
              <TooltipContent side="bottom">
                Toggle sidebar <KbdGroup><Kbd>{modKey}</Kbd><Kbd>B</Kbd></KbdGroup>
              </TooltipContent>
            </Tooltip>
            <Separator orientation="vertical" className="mr-1 data-[orientation=vertical]:h-4" />
            <PageTitle wsId={workspace.id} workspace={workspace.name} />
            <div className="ml-auto">
              <ThemeMenu />
            </div>
          </header>
          {/* Pages scroll here; full-height ones (SQL console, lineage, tables) fill it with h-full. */}
          <div className="min-h-0 flex-1 overflow-y-auto">
            <Outlet />
          </div>
        </SidebarInset>
      </SidebarProvider>
      <SearchDialog key={workspace.id} wsId={workspace.id} open={searchOpen} onOpenChange={setSearchOpen} />
    </NotebookFoldersProvider>
  )
}

const PAGE_TITLES: Record<string, string> = {
  '/w/$ws/sources': 'Import data',
  '/w/$ws/sql': 'SQL console',
  '/w/$ws/explore': 'Explore',
  '/w/$ws/cubes/': 'Semantic models',
  '/w/$ws/cubes/new': 'New cube',
  '/w/$ws/lineage': 'Lineage',
  '/w/$ws/macros': 'Macros',
  '/w/$ws/settings': 'Members & settings',
  '/w/$ws/account': 'Account',
  '/w/$ws/admin': 'Accounts',
}

function PageTitle({ wsId, workspace }: { wsId: number; workspace: string }) {
  const routeId = useRouterState({ select: (s) => s.matches.at(-1)?.routeId ?? '' })
  const params = useParams({ strict: false })
  const { data } = useQuery(notebooksQuery(wsId))
  let page = PAGE_TITLES[routeId]
  if (params.table) page = params.table
  if (params.cube) page = params.cube
  if (params.notebook) {
    const nb = data?.notebooks.find((n) => String(n.id) === params.notebook)
    page = `${nb?.title ?? 'Notebook'}${routeId === '/w/$ws/r/$notebook' ? ' · report' : ''}`
  }
  return (
    <Breadcrumb className="min-w-0">
      <BreadcrumbList className="flex-nowrap">
        <BreadcrumbItem className="min-w-0">
          {page ? (
            <BreadcrumbLink asChild className="truncate">
              <Link to="/w/$ws" params={{ ws: String(wsId) }}>{workspace}</Link>
            </BreadcrumbLink>
          ) : (
            <BreadcrumbPage className="truncate">{workspace}</BreadcrumbPage>
          )}
        </BreadcrumbItem>
        {page && (
          <>
            <BreadcrumbSeparator />
            <BreadcrumbItem className="min-w-0">
              <BreadcrumbPage className="truncate">{page}</BreadcrumbPage>
            </BreadcrumbItem>
          </>
        )}
      </BreadcrumbList>
    </Breadcrumb>
  )
}
