import { useEffect, useMemo, useRef, useState } from 'react'
import { useIsDark } from '@/lib/theme'
import { Link, useNavigate } from '@tanstack/react-router'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import CodeMirror from '@uiw/react-codemirror'
import { yaml as yamlLanguage } from '@codemirror/lang-yaml'
import { type Diagnostic, lintGutter, setDiagnostics } from '@codemirror/lint'
import { type EditorView, keymap } from '@codemirror/view'
import { Prec } from '@codemirror/state'
import {
  AlertCircleIcon, ArrowLeftIcon, BoxIcon, CalendarIcon, CheckCircle2Icon, CodeIcon, CompassIcon, FilterIcon, LayoutGridIcon, LinkIcon, RefreshCwIcon, SaveIcon,
  SigmaIcon, TagIcon, Trash2Icon, TriangleAlertIcon,
} from 'lucide-react'
import { toast } from 'sonner'
import { api, type Cube, type CubeMember, type CubeProblem, type PreAggregation } from '@/lib/api'
import { cubeQuery, invalidateCubes } from '@/lib/queries'
import { CubePreview } from '@/components/cube/cube-preview'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { ago, cn } from '@/lib/utils'
import { VisualBuilder } from './visual-builder'
import { shortcut } from '@/lib/keys'

/**
 * A cube's YAML, checked as you type (problems show on their lines), with the members it defines and
 * its pre-aggregations' state. `cube` null: a new cube, saved under the name its YAML gives.
 * Visual mode (the default) edits the same YAML as chips you drag and drop; YAML mode is the code.
 */
export function CubeEditor({ wsId, canEdit, cube, initialYaml = '', onChangeSource }: {
  wsId: number
  canEdit: boolean
  cube: Cube | null
  /** A new cube's YAML to start from (the source picker's). */
  initialYaml?: string
  /** A new cube: go back to picking its table. */
  onChangeSource?: () => void
}) {
  const dark = useIsDark()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [yaml, setYaml] = useState(cube?.yaml ?? initialYaml)
  const debounced = useDebounced(yaml, 500)
  const [view, setView] = useState<EditorView | null>(null)
  const [mode, setMode] = useState<'visual' | 'yaml'>('visual')
  const dirty = cube ? yaml !== cube.yaml : !!yaml.trim()
  // Saved elsewhere (the CLI, another tab): show it, unless there are unsaved edits here, which win.
  const [seenYaml, setSeenYaml] = useState(cube?.yaml)
  // A new object per conflict, so the effect below warns once for each.
  const [conflict, setConflict] = useState<{ name: string } | null>(null)
  if (cube && cube.yaml !== seenYaml) {
    setSeenYaml(cube.yaml)
    if (yaml === seenYaml) setYaml(cube.yaml)
    else if (yaml !== cube.yaml) setConflict({ name: cube.name })
  }
  useEffect(() => {
    if (conflict) toast.warning(`${conflict.name} was changed elsewhere; saving replaces that change.`, { duration: 12_000 })
  }, [conflict])

  const validation = useQuery({
    queryKey: ['cube-validate', wsId, cube?.name ?? null, debounced],
    queryFn: () => api.validateCube(wsId, debounced, cube?.name),
    enabled: !!debounced.trim() && canEdit,
    placeholderData: keepPreviousData,
    retry: false,
    staleTime: Infinity,
  })
  // Viewers see the stored cube's problems; editors those of what they're typing (the saved ones until it's checked).
  const problems = useMemo<CubeProblem[]>(
    () => (canEdit && validation.data?.problems) || (!dirty && cube?.problems) || [],
    [canEdit, validation.data, dirty, cube],
  )
  const preview = (canEdit && validation.data?.cube) || cube
  // The data preview: of the stored cube, or (unsaved edits) of the YAML on screen once the server has
  // checked exactly that text and found nothing wrong.
  const checkedNow = debounced === yaml && !!validation.data && !validation.isFetching
  const previewReady = dirty ? checkedNow && validation.data!.problems.length === 0 : !!cube && cube.problems.length === 0
  const previewable = dirty ? (checkedNow ? validation.data?.cube ?? null : preview ?? null) : cube
  // Problems whose line numbers belong to the text on screen (not to an older one still being replaced).
  const currentProblems = !canEdit ? (dirty ? null : problems)
    : yaml === debounced && validation.data && !validation.isPlaceholderData && !validation.isFetching ? problems : null

  // Problems become line diagnostics (line 0, the whole document, marks the first line).
  useEffect(() => {
    if (!view) return
    const doc = view.state.doc
    const diagnostics: Diagnostic[] = problems.map((p) => {
      const line = doc.line(Math.min(Math.max(p.line, 1), doc.lines))
      return { from: line.from, to: line.to, severity: 'error', message: p.message }
    })
    view.dispatch(setDiagnostics(view.state, diagnostics))
  }, [view, problems])

  const save = useMutation({
    mutationFn: () => (cube ? api.updateCube(wsId, cube.name, yaml) : api.createCube(wsId, yaml)),
    onSuccess: ({ cube: saved, warnings }) => {
      qc.setQueryData(cubeQuery(wsId, saved.name).queryKey, saved)
      invalidateCubes(qc, wsId)
      for (const w of warnings) toast.warning(w, { duration: 12_000 })
      if (saved.preAggregations.length && (saved.building || saved.preAggregations.some((p) => !p.ready))) toast.success('Saved — building pre-aggregations in the background')
      else toast.success(`Saved ${saved.name}`)
      if (!cube) void navigate({ to: '/w/$ws/cubes/$cube', params: { ws: String(wsId), cube: saved.name }, replace: true })
    },
    onError: (e) => toast.error(e.message, { duration: 10_000 }),
  })
  const saveRef = useRef<() => void>(() => {})
  useEffect(() => {
    saveRef.current = () => {
      if (canEdit && dirty && !save.isPending) save.mutate()
    }
  }, [canEdit, dirty, save])

  // ⌘S saves in visual mode too (the code editor has its own binding).
  useEffect(() => {
    if (mode !== 'visual') return
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === 's') {
        e.preventDefault()
        saveRef.current()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [mode])

  const extensions = useMemo(
    () => [
      yamlLanguage(),
      lintGutter(),
      // oxlint-disable-next-line react/refs -- read on key press, not during render
      Prec.highest(keymap.of([{ key: 'Mod-s', preventDefault: true, run: () => { saveRef.current(); return true } }])),
    ],
    [],
  )

  const [deleting, setDeleting] = useState(false)
  const jump = (line: number) => {
    if (!view) return
    const go = () => {
      const l = view.state.doc.line(Math.min(Math.max(line, 1), view.state.doc.lines))
      view.dispatch({ selection: { anchor: l.from }, scrollIntoView: true })
      view.focus()
    }
    if (mode === 'yaml') return go()
    // A problem is shown in the code: switch, then jump once the editor is visible.
    setMode('yaml')
    requestAnimationFrame(go)
  }

  const name = preview?.name || cube?.name || 'New cube'
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-12 shrink-0 items-center gap-2 border-b px-4">
        <BoxIcon className="size-4 text-muted-foreground" />
        <h1 className="truncate font-mono text-[15px] font-semibold">{name}</h1>
        {preview?.title && preview.title !== name && <span className="truncate text-sm text-muted-foreground">{preview.title}</span>}
        {!cube && <Badge variant="outline">new</Badge>}
        {!canEdit && <Badge variant="outline" title="Editors of this workspace can change cubes">read only</Badge>}
        {cube && dirty && <Badge variant="outline">unsaved</Badge>}
        {canEdit && validation.isFetching && <Spinner className="size-3 text-muted-foreground" />}
        {canEdit && !validation.isFetching && validation.data && (
          problems.length
            ? <Badge variant="destructive">{problems.length} problem{problems.length === 1 ? '' : 's'}</Badge>
            : <span className="flex items-center gap-1 text-xs text-run"><CheckCircle2Icon className="size-3.5" /> Valid</span>
        )}
        <div className="ml-auto flex items-center gap-1">
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            value={mode}
            onValueChange={(v) => v && setMode(v as 'visual' | 'yaml')}
            aria-label="Editor mode"
            className="mr-2"
          >
            <ToggleGroupItem value="visual" className="px-2.5 text-xs"><LayoutGridIcon /> Visual</ToggleGroupItem>
            <ToggleGroupItem value="yaml" className="px-2.5 text-xs"><CodeIcon /> YAML</ToggleGroupItem>
          </ToggleGroup>
          {!cube && onChangeSource && <Button size="sm" variant="ghost" onClick={onChangeSource}><ArrowLeftIcon /> Change table</Button>}
          {cube && (
            <Button size="sm" variant="ghost" asChild>
              <Link to="/w/$ws/explore" params={{ ws: String(wsId) }}><CompassIcon /> Explore</Link>
            </Button>
          )}
          {cube && canEdit && <Button size="icon-sm" variant="ghost" onClick={() => setDeleting(true)} aria-label="Delete cube"><Trash2Icon /></Button>}
          {canEdit && (
            <Button size="sm" onClick={() => save.mutate()} disabled={!dirty || save.isPending} title={shortcut('S')}>
              {save.isPending ? <Spinner /> : <SaveIcon />} {cube ? 'Save' : 'Create cube'}
            </Button>
          )}
        </div>
      </div>
      <div className="flex min-h-0 flex-1">
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <div className="flex min-h-0 flex-1">
        {mode === 'visual' && (
          <div className="min-h-0 min-w-0 flex-1">
            <VisualBuilder
              wsId={wsId}
              yaml={yaml}
              onChange={setYaml}
              canEdit={canEdit}
              isNew={!cube}
              problems={currentProblems}
              onShowYaml={() => setMode('yaml')}
            />
          </div>
        )}
        {/* Stays mounted in visual mode, so its diagnostics and undo history survive a switch. */}
        <div className={cn('min-h-0 min-w-0 flex-1 overflow-auto', mode !== 'yaml' && 'hidden')}>
          <CodeMirror
            value={yaml}
            onChange={setYaml}
            extensions={extensions}
            readOnly={!canEdit}
            onCreateEditor={(v) => setView(v)}
            theme={dark ? 'dark' : 'light'}
            basicSetup={{ lineNumbers: true, foldGutter: true, highlightActiveLine: false, highlightActiveLineGutter: false }}
            minHeight="100%"
            className="h-full text-[13px]"
            autoFocus={canEdit && !cube && mode === 'yaml'}
          />
        </div>
        </div>
        {previewable && <CubePreview wsId={wsId} cube={previewable} yaml={yaml} draft={dirty} ready={previewReady} />}
        </div>
        {/* Only when it has something to show: in visual mode the chips are the members, so a cube with
            no problems and no pre-aggregations gives the editor and preview the full width. */}
        {(problems.length > 0 || (cube?.preAggregations.length ?? 0) > 0 || mode === 'yaml') && (
        <aside className="w-[360px] shrink-0 overflow-y-auto border-l">
          {problems.length > 0 && (
            <Section title="Problems">
              <ul className="grid gap-1">
                {problems.map((p, i) => (
                  <li key={i}>
                    <button type="button" onClick={() => jump(p.line)} className="flex w-full gap-2 rounded-md px-1.5 py-1 text-left text-xs hover:bg-accent">
                      <AlertCircleIcon className="mt-0.5 size-3.5 shrink-0 text-destructive" />
                      <span className="shrink-0 font-mono text-muted-foreground">{p.line ? `line ${p.line}` : 'document'}</span>
                      <span className="min-w-0 break-words">{p.message}</span>
                    </button>
                  </li>
                ))}
              </ul>
            </Section>
          )}
          {cube && <PreAggregations wsId={wsId} cube={cube} canEdit={canEdit} dirty={dirty} />}
          {mode === 'visual' ? null : preview ? <Members cube={preview} /> : (
            <Section title="Members"><p className="text-xs text-muted-foreground">The cube's members show here once its YAML parses.</p></Section>
          )}
        </aside>
        )}
      </div>
      {cube && <DeleteCubeDialog wsId={wsId} name={cube.name} open={deleting} onOpenChange={setDeleting} />}
    </div>
  )
}

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

function Section({ title, children, action }: { title: string; children: React.ReactNode; action?: React.ReactNode }) {
  return (
    <section className="border-b px-4 py-3">
      <div className="mb-2 flex items-center gap-2 text-xs font-medium text-muted-foreground">
        {title}
        {action && <div className="ml-auto">{action}</div>}
      </div>
      {children}
    </section>
  )
}

function Members({ cube }: { cube: Cube }) {
  const groups: { title: string; members: CubeMember[]; icon: typeof TagIcon }[] = [
    { title: 'Measures', members: cube.measures, icon: SigmaIcon },
    { title: 'Dimensions', members: cube.dimensions, icon: TagIcon },
    { title: 'Segments', members: cube.segments, icon: FilterIcon },
  ]
  return (
    <Section title="Members">
      {cube.description && <p className="mb-2 text-xs text-muted-foreground">{cube.description}</p>}
      {(cube.joins.length > 0 || cube.dependsOn.length > 0) && (
        <div className="mb-2 grid gap-1 text-xs text-muted-foreground">
          {cube.dependsOn.length > 0 && <div>Reads <span className="font-mono text-foreground/80">{cube.dependsOn.join(', ')}</span></div>}
          {cube.joins.length > 0 && <div className="flex items-center gap-1"><LinkIcon className="size-3" /> Joins <span className="font-mono text-foreground/80">{cube.joins.join(', ')}</span></div>}
        </div>
      )}
      {groups.filter((g) => g.members.length).map((g) => (
        <div key={g.title} className="mb-2">
          <div className="py-1 text-[10.5px] font-medium tracking-wide text-muted-foreground uppercase">{g.title}</div>
          <ul className="grid gap-0.5">
            {g.members.map((m) => {
              const Icon = m.type === 'time' ? CalendarIcon : g.icon
              return (
                <li key={m.name} className="flex items-start gap-2 text-xs">
                  <Icon className={cn('mt-0.5 size-3 shrink-0', g.title === 'Measures' ? 'text-run' : 'text-muted-foreground')} />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate font-mono">{m.name}</span>
                      {m.primaryKey && <Badge variant="outline" className="h-4 px-1 text-[10px]">key</Badge>}
                      <span className="ml-auto shrink-0 font-mono text-[10.5px] text-muted-foreground">{m.type}{m.format && ` · ${m.format}`}</span>
                    </div>
                    {(m.title || m.description) && (
                      <div className="text-[11px] text-muted-foreground">{[m.title, m.description].filter(Boolean).join(' — ')}</div>
                    )}
                  </div>
                </li>
              )
            })}
          </ul>
        </div>
      ))}
      {!groups.some((g) => g.members.length) && <p className="text-xs text-muted-foreground">No members yet.</p>}
    </Section>
  )
}

const every = (m: number) => (m % 1440 === 0 ? `${m / 1440} d` : m % 60 === 0 ? `${m / 60} h` : `${m} min`)

/** The saved cube's rollups: whether each is built and current, when it was refreshed, and a way to rebuild it. */
function PreAggregations({ wsId, cube, canEdit, dirty }: { wsId: number; cube: Cube; canEdit: boolean; dirty: boolean }) {
  const qc = useQueryClient()
  // Polls while a background build runs (see cubeQuery); when it ends, the tables and the list change too.
  const building = cube.building
  const wasBuilding = useRef(building)
  useEffect(() => {
    if (wasBuilding.current && !building) invalidateCubes(qc, wsId)
    wasBuilding.current = building
  }, [building, qc, wsId])

  const refresh = useMutation({
    mutationFn: (name: string) => api.refreshPreAggregation(wsId, cube.name, name),
    onSuccess: ({ message, cube: updated }) => {
      qc.setQueryData(cubeQuery(wsId, cube.name).queryKey, updated)
      invalidateCubes(qc, wsId)
      toast.success(message || 'Refreshed')
    },
    onError: (e) => toast.error(e.message, { duration: 10_000 }),
  })
  if (!cube.preAggregations.length && !cube.buildError) return null
  return (
    <Section title="Pre-aggregations" action={building && <span className="flex items-center gap-1 font-normal"><Spinner className="size-3" /> Building…</span>}>
      {cube.buildError && (
        <Alert variant="destructive" className="mb-2 px-3 py-2">
          <TriangleAlertIcon />
          <AlertTitle className="text-xs">The last build failed</AlertTitle>
          <AlertDescription className="text-xs break-words">{cube.buildError}</AlertDescription>
        </Alert>
      )}
      {dirty && <p className="mb-2 text-[11px] text-muted-foreground">As saved: saving your changes rebuilds the ones that change.</p>}
      {cube.preAggregations.length > 0 && (
        <Table className="text-xs">
          <TableHeader>
            <TableRow>
              <TableHead className="h-7 px-1">Name</TableHead>
              <TableHead className="h-7 px-1">Status</TableHead>
              <TableHead className="h-7 px-1">Schedule</TableHead>
              {canEdit && <TableHead className="h-7 px-1" />}
            </TableRow>
          </TableHeader>
          <TableBody>
            {cube.preAggregations.map((p) => (
              <TableRow key={p.name} className="align-top">
                <TableCell className="px-1 py-1.5 whitespace-normal">
                  <Link to="/w/$ws/t/$table" params={{ ws: String(wsId), table: p.table }} className="font-mono hover:underline" title={`Kept in ${p.table}`}>{p.name}</Link>
                  <div className="text-[11px] text-muted-foreground" title={[...p.measures, ...p.dimensions].join(', ')}>{grain(p)}</div>
                </TableCell>
                <TableCell className="px-1 py-1.5 whitespace-normal">
                  <PreAggregationStatus p={p} building={building} />
                </TableCell>
                <TableCell className="px-1 py-1.5 text-muted-foreground">{p.refreshEveryMinutes ? `every ${every(p.refreshEveryMinutes)}` : 'manual'}</TableCell>
                {canEdit && (
                  <TableCell className="px-1 py-1.5 text-right">
                    <Button
                      size="xs"
                      variant="ghost"
                      disabled={refresh.isPending}
                      onClick={() => refresh.mutate(p.name)}
                      title={p.ready ? 'Rebuild it now from the tables' : 'Build it now'}
                    >
                      {refresh.isPending && refresh.variables === p.name ? <Spinner className="size-3" /> : <RefreshCwIcon />} Refresh now
                    </Button>
                  </TableCell>
                )}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Section>
  )
}

function grain(p: PreAggregation) {
  const parts = [`${p.measures.length} measure${p.measures.length === 1 ? '' : 's'}`]
  if (p.dimensions.length) parts.push(`${p.dimensions.length} dimension${p.dimensions.length === 1 ? '' : 's'}`)
  if (p.timeDimension) parts.push(`${p.timeDimension.slice(p.timeDimension.indexOf('.') + 1)} by ${p.granularity || '—'}`)
  return parts.join(' · ')
}

function PreAggregationStatus({ p, building }: { p: PreAggregation; building: boolean }) {
  return (
    <div className="grid gap-0.5">
      {p.ready ? (
        <Badge variant="run" className="font-normal">ready</Badge>
      ) : building ? (
        <Badge variant="outline" className="font-normal"><Spinner className="size-3" /> building…</Badge>
      ) : (
        <Badge variant="outline" className="font-normal" title="Not built from the current YAML: queries read the tables instead">not built</Badge>
      )}
      {p.refreshedAt && <span className="text-[11px] text-muted-foreground">refreshed {ago(p.refreshedAt)}</span>}
      {p.refreshError && <span className="text-[11px] break-words text-destructive" title={p.refreshError}>Last refresh failed: {p.refreshError.slice(0, 160)}</span>}
    </div>
  )
}

function DeleteCubeDialog({ wsId, name, open, onOpenChange }: { wsId: number; name: string; open: boolean; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const del = useMutation({
    mutationFn: () => api.deleteCube(wsId, name),
    onSuccess: ({ warnings }) => {
      qc.removeQueries({ queryKey: cubeQuery(wsId, name).queryKey })
      invalidateCubes(qc, wsId)
      if (warnings.length) toast.warning(`Deleted ${name}`, { description: warnings.join('\n'), duration: 15_000 })
      else toast.success(`Deleted ${name}`)
      onOpenChange(false)
      void navigate({ to: '/w/$ws/cubes', params: { ws: String(wsId) } })
    },
    onError: (e) => toast.error(e.message, { duration: 10_000 }),
  })
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent className="data-[size=default]:sm:max-w-md">
        <AlertDialogHeader>
          <AlertDialogTitle>Delete {name}?</AlertDialogTitle>
          <AlertDialogDescription>
            Its pre-aggregation tables are dropped with it. Notebook cells that query it stop working. This can't be undone.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={del.isPending}
            onClick={(e) => {
              // Stays open until the cube is gone, so a refusal shows while it's still up.
              e.preventDefault()
              del.mutate()
            }}
          >
            {del.isPending && <Spinner />} Delete cube
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
