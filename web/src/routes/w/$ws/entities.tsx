import { useMemo, useState } from 'react'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertCircleIcon, DownloadIcon, GlobeIcon, PlusIcon, SearchCheckIcon, Trash2Icon, UploadIcon, XIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type EntityCounts, type EntityGroup, type EntityKind, type EntityMatch, type EntityRegistry, type GroupMember, userTables } from '@/lib/api'
import { entityRegistryQuery, tablesQuery } from '@/lib/queries'
import { formatCount } from '@/lib/utils'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'

type Search = { q?: string; tab?: 'entities' | 'groups' | 'match' }

export const Route = createFileRoute('/w/$ws/entities')({
  validateSearch: (s: Record<string, unknown>): Search => ({
    ...(typeof s.q === 'string' ? { q: s.q } : {}),
    ...(s.tab === 'groups' || s.tab === 'match' ? { tab: s.tab } : {}),
  }),
  component: EntitiesPage,
})

const KINDS: EntityKind[] = ['country', 'region', 'aggregate']

function countsText(c: EntityCounts) {
  const parts = [
    c.entities && `${formatCount(c.entities)} entities`,
    c.aliases && `${formatCount(c.aliases)} aliases`,
    c.groups && `${formatCount(c.groups)} groups`,
    c.members && `${formatCount(c.members)} group members`,
  ].filter(Boolean)
  return parts.length ? `Added ${parts.join(', ')}` : 'Nothing new to add'
}

function span(m: GroupMember) {
  if (m.fromYear == null && m.toYear == null) return 'always'
  return `${m.fromYear ?? ''}–${m.toYear ?? ''}`
}

/**
 * The workspace's entity registry: countries, regions and aggregates by code, the names sources give them,
 * and groups with year-bounded members. Registry panels resolve names through it when they're queried.
 */
function EntitiesPage() {
  const { workspace } = Route.useRouteContext()
  const wsId = workspace.id
  const canEdit = workspace.role !== 'viewer'
  const search = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const qc = useQueryClient()
  const { data: reg, error, isPending } = useQuery(entityRegistryQuery(wsId))
  const [importing, setImporting] = useState(false)
  const [adding, setAdding] = useState(false)
  const refresh = () => void qc.invalidateQueries({ queryKey: ['entities', wsId] })
  const seed = useMutation({
    mutationFn: () => api.seedEntities(wsId),
    onSuccess: (c) => {
      refresh()
      toast.success(countsText(c), c.skipped.length ? { description: `${c.skipped.length} built-in rows conflict with the registry and were left out.` } : undefined)
    },
    onError: (e) => toast.error((e as Error).message),
  })

  return (
    <div className="mx-auto max-w-6xl px-8 py-6">
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <h1 className="text-xl font-semibold tracking-tight">Entities</h1>
        {canEdit && (
          <div className="ml-auto flex gap-2">
            <Button size="sm" variant="outline" onClick={() => seed.mutate()} disabled={seed.isPending}>
              {seed.isPending ? <Spinner /> : <DownloadIcon />} Load ISO countries
            </Button>
            <Button size="sm" variant="outline" onClick={() => setImporting(true)}><UploadIcon /> Import CSV</Button>
            <Button size="sm" onClick={() => setAdding(true)}><PlusIcon /> Entity</Button>
          </div>
        )}
      </div>
      <p className="mb-4 max-w-3xl text-sm text-muted-foreground">
        One list of countries, regions and aggregates, with the names each source uses for them and groups whose members can
        change by year. A panel cube with <code className="font-mono text-xs">entities: registry</code> resolves its names
        through it when it runs: <span className="font-mono text-xs">entity</span> becomes the code, and sums over several entities
        keep only countries. SQL can join <span className="font-mono text-xs">registry_entities</span>,{' '}
        <span className="font-mono text-xs">registry_aliases</span> and <span className="font-mono text-xs">registry_group_members</span>.
      </p>
      {error && (
        <Alert variant="destructive" className="mb-4">
          <AlertCircleIcon />
          <AlertDescription>{(error as Error).message}</AlertDescription>
        </Alert>
      )}
      {isPending && <Spinner />}
      {reg && reg.entities.length === 0 && (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon"><GlobeIcon /></EmptyMedia>
            <EmptyTitle>The registry is empty</EmptyTitle>
            <EmptyDescription>
              Load the ISO 3166 countries with their common spellings (Viet Nam, Türkiye, Burma…), the EU and ASEAN, then add your
              sources' own names and groups.
            </EmptyDescription>
          </EmptyHeader>
          {canEdit && (
            <EmptyContent>
              <Button size="sm" onClick={() => seed.mutate()} disabled={seed.isPending}>{seed.isPending && <Spinner />} Load ISO countries</Button>
            </EmptyContent>
          )}
        </Empty>
      )}
      {reg && reg.entities.length > 0 && (
        <Tabs value={search.tab ?? 'entities'} onValueChange={(tab) => void navigate({ search: (s) => ({ ...s, tab: tab as Search['tab'] }), replace: true })}>
          <TabsList>
            <TabsTrigger value="entities">Entities <Badge variant="secondary" className="ml-1">{formatCount(reg.entities.length)}</Badge></TabsTrigger>
            <TabsTrigger value="groups">Groups <Badge variant="secondary" className="ml-1">{formatCount(reg.groups.length)}</Badge></TabsTrigger>
            <TabsTrigger value="match">Match a column</TabsTrigger>
          </TabsList>
          <TabsContent value="entities">
            <EntitiesTab
              wsId={wsId} reg={reg} canEdit={canEdit} q={search.q ?? ''} onChanged={refresh}
              setQ={(q) => void navigate({ search: (s) => ({ ...s, q: q || undefined }), replace: true })}
            />
          </TabsContent>
          <TabsContent value="groups"><GroupsTab wsId={wsId} reg={reg} canEdit={canEdit} onChanged={refresh} /></TabsContent>
          <TabsContent value="match"><MatchTab wsId={wsId} reg={reg} canEdit={canEdit} onChanged={refresh} /></TabsContent>
        </Tabs>
      )}
      {importing && <ImportDialog wsId={wsId} onClose={() => setImporting(false)} onDone={refresh} />}
      {adding && <EntityDialog wsId={wsId} onClose={() => setAdding(false)} onDone={refresh} />}
    </div>
  )
}

function EntitiesTab({ wsId, reg, canEdit, q, setQ, onChanged }: {
  wsId: number
  reg: EntityRegistry
  canEdit: boolean
  q: string
  setQ: (q: string) => void
  onChanged: () => void
}) {
  const [kind, setKind] = useState<'all' | EntityKind>('all')
  const groupsOf = useMemo(() => {
    const out = new Map<string, string[]>()
    for (const g of reg.groups) for (const m of g.members) out.set(m.code, [...(out.get(m.code) ?? []), g.name])
    return out
  }, [reg])
  const needle = q.trim().toLowerCase()
  const shown = reg.entities.filter((e) =>
    (kind === 'all' || e.kind === kind) &&
    (!needle || e.code.toLowerCase().includes(needle) || e.name.toLowerCase().includes(needle) ||
      e.aliases.some((a) => a.alias.toLowerCase().includes(needle))))
  const remove = useMutation({
    mutationFn: (code: string) => api.deleteEntity(wsId, code),
    onSuccess: (_, code) => { onChanged(); toast.success(`Removed ${code}`) },
    onError: (e) => toast.error((e as Error).message),
  })
  const unalias = useMutation({
    mutationFn: (a: { alias: string; source: string | null }) => api.deleteEntityAlias(wsId, a.alias, a.source),
    onSuccess: onChanged,
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <div className="grid gap-3 pt-2">
      <div className="flex gap-2">
        <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Find by code, name or alias" className="max-w-xs" />
        <Select value={kind} onValueChange={(v) => setKind(v as typeof kind)}>
          <SelectTrigger className="w-36"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="all">All kinds</SelectItem>
            {KINDS.map((k) => <SelectItem key={k} value={k}>{k}</SelectItem>)}
          </SelectContent>
        </Select>
        <span className="ml-auto self-center text-xs text-muted-foreground">{formatCount(shown.length)} shown</span>
      </div>
      <div className="rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-24">Code</TableHead>
              <TableHead>Name</TableHead>
              <TableHead className="w-24">Kind</TableHead>
              <TableHead>Aliases</TableHead>
              <TableHead>Groups</TableHead>
              {canEdit && <TableHead className="w-10" />}
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.map((e) => (
              <TableRow key={e.code}>
                <TableCell className="font-mono text-xs">{e.code}</TableCell>
                <TableCell>{e.name}</TableCell>
                <TableCell><Badge variant={e.kind === 'country' ? 'secondary' : 'outline'}>{e.kind}</Badge></TableCell>
                <TableCell className="whitespace-normal">
                  <div className="flex flex-wrap items-center gap-1">
                    {e.aliases.map((a) => (
                      <Badge key={`${a.alias}:${a.source ?? ''}`} variant="outline" className="font-normal" title={a.source ? `Only for ${a.source}` : 'For any source'}>
                        {a.alias}
                        {a.source && <span className="text-muted-foreground">· {a.source}</span>}
                        {canEdit && (
                          <button type="button" aria-label={`Remove alias ${a.alias}`} className="-mr-1 rounded hover:text-destructive" onClick={() => unalias.mutate({ alias: a.alias, source: a.source })}>
                            <XIcon className="size-3" />
                          </button>
                        )}
                      </Badge>
                    ))}
                    {canEdit && <AliasPopover wsId={wsId} code={e.code} onAdded={onChanged} />}
                  </div>
                </TableCell>
                <TableCell className="font-mono text-xs text-muted-foreground">{(groupsOf.get(e.code) ?? []).join(', ')}</TableCell>
                {canEdit && (
                  <TableCell>
                    <Button size="icon-xs" variant="ghost" aria-label={`Remove ${e.code}`} onClick={() => remove.mutate(e.code)}><Trash2Icon /></Button>
                  </TableCell>
                )}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    </div>
  )
}

function AliasPopover({ wsId, code, onAdded }: { wsId: number; code: string; onAdded: () => void }) {
  const [open, setOpen] = useState(false)
  const [alias, setAlias] = useState('')
  const [source, setSource] = useState('')
  const add = useMutation({
    mutationFn: () => api.addEntityAlias(wsId, code, alias.trim(), source.trim() || null),
    onSuccess: () => { onAdded(); setAlias(''); setSource(''); setOpen(false) },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button size="xs" variant="ghost" className="h-5 px-1 text-muted-foreground"><PlusIcon /> alias</Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="grid w-72 gap-2">
        <Input autoFocus value={alias} onChange={(e) => setAlias(e.target.value)} placeholder={`Another name for ${code}`} onKeyDown={(e) => e.key === 'Enter' && alias.trim() && add.mutate()} />
        <Input value={source} onChange={(e) => setSource(e.target.value)} placeholder="Only for this cube or table (optional)" className="font-mono text-xs" />
        <Button size="sm" onClick={() => add.mutate()} disabled={!alias.trim() || add.isPending}>{add.isPending && <Spinner />} Add alias</Button>
      </PopoverContent>
    </Popover>
  )
}

function GroupsTab({ wsId, reg, canEdit, onChanged }: { wsId: number; reg: EntityRegistry; canEdit: boolean; onChanged: () => void }) {
  const [name, setName] = useState('')
  const [title, setTitle] = useState('')
  const add = useMutation({
    mutationFn: () => api.putEntityGroup(wsId, name.trim(), title.trim()),
    onSuccess: (g) => { onChanged(); setName(''); setTitle(''); toast.success(`Saved group ${g.name}`) },
    onError: (e) => toast.error((e as Error).message),
  })
  const names = useMemo(() => new Map(reg.entities.map((e) => [e.code, e.name])), [reg])
  return (
    <div className="grid gap-3 pt-2">
      {canEdit && (
        <div className="flex flex-wrap items-center gap-2">
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="group name (sea6)" className="w-44 font-mono" />
          <Input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Title (SEA-6)" className="w-56" onKeyDown={(e) => e.key === 'Enter' && name.trim() && add.mutate()} />
          <Button size="sm" variant="outline" onClick={() => add.mutate()} disabled={!name.trim() || add.isPending}>{add.isPending ? <Spinner /> : <PlusIcon />} Group</Button>
        </div>
      )}
      {reg.groups.length === 0 && <p className="text-sm text-muted-foreground">No groups yet.</p>}
      {reg.groups.map((g) => <GroupCard key={g.name} wsId={wsId} group={g} names={names} canEdit={canEdit} onChanged={onChanged} />)}
    </div>
  )
}

function GroupCard({ wsId, group, names, canEdit, onChanged }: {
  wsId: number
  group: EntityGroup
  names: Map<string, string>
  canEdit: boolean
  onChanged: () => void
}) {
  const [code, setCode] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const year = (s: string) => (s.trim() ? Number(s) : null)
  const join = useMutation({
    mutationFn: () => api.addGroupMember(wsId, group.name, code.trim(), year(from), year(to)),
    onSuccess: () => { onChanged(); setCode(''); setFrom(''); setTo('') },
    onError: (e) => toast.error((e as Error).message),
  })
  const leave = useMutation({
    mutationFn: (c: string) => api.removeGroupMember(wsId, group.name, c),
    onSuccess: onChanged,
    onError: (e) => toast.error((e as Error).message),
  })
  const drop = useMutation({
    mutationFn: () => api.deleteEntityGroup(wsId, group.name),
    onSuccess: () => { onChanged(); toast.success(`Removed group ${group.name}`) },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <section className="rounded-lg border bg-card">
      <div className="flex items-center gap-2 border-b px-4 py-2">
        <span className="font-medium">{group.title}</span>
        <span className="font-mono text-xs text-muted-foreground">{group.name}</span>
        <Badge variant="secondary">{group.members.length} members</Badge>
        {canEdit && (
          <Button size="xs" variant="ghost" className="ml-auto" onClick={() => drop.mutate()} disabled={drop.isPending}><Trash2Icon /> Remove group</Button>
        )}
      </div>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead className="w-24">Code</TableHead>
            <TableHead>Name</TableHead>
            <TableHead className="w-40">Years</TableHead>
            {canEdit && <TableHead className="w-10" />}
          </TableRow>
        </TableHeader>
        <TableBody>
          {group.members.map((m, i) => (
            <TableRow key={`${m.code}:${i}`}>
              <TableCell className="font-mono text-xs">{m.code}</TableCell>
              <TableCell>{names.get(m.code)}</TableCell>
              <TableCell className="tabular-nums">{span(m)}</TableCell>
              {canEdit && (
                <TableCell>
                  <Button size="icon-xs" variant="ghost" aria-label={`Take ${m.code} out of ${group.name}`} onClick={() => leave.mutate(m.code)}><XIcon /></Button>
                </TableCell>
              )}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {canEdit && (
        <div className="flex flex-wrap items-center gap-2 border-t px-4 py-2">
          <Input value={code} onChange={(e) => setCode(e.target.value)} placeholder="Code (IDN)" className="h-8 w-28 font-mono" />
          <Input value={from} onChange={(e) => setFrom(e.target.value)} placeholder="From year" inputMode="numeric" className="h-8 w-24" />
          <Input value={to} onChange={(e) => setTo(e.target.value)} placeholder="To year" inputMode="numeric" className="h-8 w-24" onKeyDown={(e) => e.key === 'Enter' && code.trim() && join.mutate()} />
          <Button size="sm" variant="outline" onClick={() => join.mutate()} disabled={!code.trim() || join.isPending}>{join.isPending ? <Spinner /> : <PlusIcon />} Add member</Button>
          <span className="text-xs text-muted-foreground">Years are included; leave one empty for open-ended.</span>
        </div>
      )}
    </section>
  )
}

function MatchTab({ wsId, reg, canEdit, onChanged }: { wsId: number; reg: EntityRegistry; canEdit: boolean; onChanged: () => void }) {
  const { data: tables } = useQuery(tablesQuery(wsId))
  const [table, setTable] = useState('')
  const [column, setColumn] = useState('')
  const [report, setReport] = useState<EntityMatch | null>(null)
  const columns = tables?.find((t) => t.name === table)?.columns ?? []
  const run = useMutation({
    mutationFn: (add: boolean) => api.matchEntities(wsId, table, column, add),
    onSuccess: (r, add) => {
      setReport(r)
      if (add) {
        onChanged()
        toast.success(r.added.length ? `Added ${r.added.length} aliases` : 'No single suggestions to accept')
      }
    },
    onError: (e) => toast.error((e as Error).message),
  })
  const addAlias = useMutation({
    mutationFn: (a: { code: string; alias: string }) => api.addEntityAlias(wsId, a.code, a.alias),
    onSuccess: (_, a) => {
      onChanged()
      toast.success(`"${a.alias}" now names ${a.code}`)
      setReport((r) => r && { ...r, matched: r.matched + 1, unmatched: r.unmatched.filter((u) => u.name !== a.alias) })
    },
    onError: (e) => toast.error((e as Error).message),
  })
  const names = useMemo(() => new Map(reg.entities.map((e) => [e.code, e.name])), [reg])
  return (
    <div className="grid gap-3 pt-2">
      <p className="max-w-3xl text-sm text-muted-foreground">
        Lists the distinct names in a column that no code, name or alias matches, most rows first, with near misses: the same
        letters once case, accents and punctuation are ignored, or a letter or two apart.
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <Select value={table} onValueChange={(t) => { setTable(t); setColumn(''); setReport(null) }}>
          <SelectTrigger className="w-60"><SelectValue placeholder="Table" /></SelectTrigger>
          <SelectContent>{userTables(tables ?? []).map((t) => <SelectItem key={t.name} value={t.name}>{t.name}</SelectItem>)}</SelectContent>
        </Select>
        <Select value={column} onValueChange={(c) => { setColumn(c); setReport(null) }} disabled={!table}>
          <SelectTrigger className="w-48"><SelectValue placeholder="Column" /></SelectTrigger>
          <SelectContent>{columns.map((c) => <SelectItem key={c.name} value={c.name}>{c.name}</SelectItem>)}</SelectContent>
        </Select>
        <Button size="sm" onClick={() => run.mutate(false)} disabled={!table || !column || run.isPending}>
          {run.isPending ? <Spinner /> : <SearchCheckIcon />} Match
        </Button>
        {canEdit && report && report.unmatched.some((u) => u.suggestions.length === 1) && (
          <Button size="sm" variant="outline" onClick={() => run.mutate(true)} disabled={run.isPending}>Accept every single suggestion</Button>
        )}
      </div>
      {report && (
        <>
          <p className="text-sm">
            <span className="font-medium">{formatCount(report.matched)}</span> of {formatCount(report.names)} names in{' '}
            <span className="font-mono">{report.table}.{report.column}</span> match the registry.
            {report.truncated && ' Only the most frequent names were read.'}
          </p>
          {report.unmatched.length > 0 && (
            <div className="rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Name</TableHead>
                    <TableHead className="w-24 text-right">Rows</TableHead>
                    <TableHead>Suggestions</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {report.unmatched.map((u) => (
                    <TableRow key={u.name}>
                      <TableCell>{u.name}</TableCell>
                      <TableCell className="text-right tabular-nums">{formatCount(u.rows)}</TableCell>
                      <TableCell className="whitespace-normal">
                        <div className="flex flex-wrap items-center gap-1">
                          {u.suggestions.map((s) => canEdit ? (
                            <Button key={s.code} size="xs" variant="outline" title={`Found by ${s.by}`} onClick={() => addAlias.mutate({ code: s.code, alias: u.name })} disabled={addAlias.isPending}>
                              <PlusIcon /> Alias of {s.code} <span className="text-muted-foreground">{s.name}</span>
                            </Button>
                          ) : (
                            <Badge key={s.code} variant="outline" className="font-normal">{s.code} {s.name}</Badge>
                          ))}
                          {canEdit && <PickEntity names={names} onPick={(code) => addAlias.mutate({ code, alias: u.name })} />}
                          {!canEdit && u.suggestions.length === 0 && <span className="text-xs text-muted-foreground">No near miss</span>}
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </>
      )}
    </div>
  )
}

/** Picks any entity by code or name, for a name without a good suggestion. */
function PickEntity({ names, onPick }: { names: Map<string, string>; onPick: (code: string) => void }) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const needle = q.trim().toLowerCase()
  const hits = needle
    ? [...names].filter(([c, n]) => c.toLowerCase().includes(needle) || n.toLowerCase().includes(needle)).slice(0, 8)
    : []
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button size="xs" variant="ghost" className="text-muted-foreground">Other entity…</Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="grid w-72 gap-1">
        <Input autoFocus value={q} onChange={(e) => setQ(e.target.value)} placeholder="Code or name" />
        {hits.map(([c, n]) => (
          <Button key={c} size="sm" variant="ghost" className="justify-start" onClick={() => { onPick(c); setOpen(false) }}>
            <span className="font-mono text-xs">{c}</span> {n}
          </Button>
        ))}
      </PopoverContent>
    </Popover>
  )
}

function EntityDialog({ wsId, onClose, onDone }: { wsId: number; onClose: () => void; onDone: () => void }) {
  const [code, setCode] = useState('')
  const [name, setName] = useState('')
  const [kind, setKind] = useState<EntityKind>('country')
  const save = useMutation({
    mutationFn: () => api.putEntity(wsId, code.trim(), name.trim(), kind),
    onSuccess: (e) => { onDone(); toast.success(`Saved ${e.code}`); onClose() },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Add an entity</DialogTitle>
          <DialogDescription>A code saved again updates its name and kind. Regions and aggregates are left out of sums over countries.</DialogDescription>
        </DialogHeader>
        <Field>
          <FieldLabel htmlFor="entity-code">Code</FieldLabel>
          <Input id="entity-code" value={code} onChange={(e) => setCode(e.target.value)} placeholder="EI_APAC" className="font-mono" />
        </Field>
        <Field>
          <FieldLabel htmlFor="entity-name">Name</FieldLabel>
          <Input id="entity-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Asia Pacific (EI)" />
        </Field>
        <Field>
          <FieldLabel>Kind</FieldLabel>
          <Select value={kind} onValueChange={(v) => setKind(v as EntityKind)}>
            <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>{KINDS.map((k) => <SelectItem key={k} value={k}>{k}</SelectItem>)}</SelectContent>
          </Select>
        </Field>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={!code.trim() || !name.trim() || save.isPending}>{save.isPending && <Spinner />} Save</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

const IMPORT_EXAMPLE = `group,code,from_year,to_year,title
dach,DEU,,,DACH
dach,AUT,,,
dach,CHE,,,`

function ImportDialog({ wsId, onClose, onDone }: { wsId: number; onClose: () => void; onDone: () => void }) {
  const [csv, setCsv] = useState('')
  const run = useMutation({
    mutationFn: () => api.importEntities(wsId, csv),
    onSuccess: (r) => { onDone(); toast.success(`${countsText(r.added)} (${r.shape})`); onClose() },
    onError: (e) => toast.error((e as Error).message),
  })
  const readFile = async (f: File | undefined) => f && setCsv(await f.text())
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>Import entities, aliases or groups</DialogTitle>
          <DialogDescription>
            The header says what the rows are: <span className="font-mono">code,alias[,source]</span>,{' '}
            <span className="font-mono">group,code,from_year,to_year[,title]</span> or <span className="font-mono">code,name[,kind]</span>.
            All rows are added or none; rows already there are skipped.
          </DialogDescription>
        </DialogHeader>
        <Input type="file" accept=".csv,text/csv" onChange={(e) => void readFile(e.target.files?.[0])} />
        <Textarea value={csv} onChange={(e) => setCsv(e.target.value)} rows={8} placeholder={IMPORT_EXAMPLE} className="font-mono text-xs" />
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button onClick={() => run.mutate()} disabled={!csv.trim() || run.isPending}>{run.isPending && <Spinner />} Import</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
