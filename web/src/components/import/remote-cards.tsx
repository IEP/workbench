import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertCircleIcon, DatabaseIcon, GlobeIcon, PlusIcon, SearchIcon, Trash2Icon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type Connection, type ImportPreview, type NewConnection, type RemoteSpec } from '@/lib/api'
import { connectionTablesQuery, connectionsQuery } from '@/lib/queries'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia } from '@/components/ui/empty'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Badge } from '@/components/ui/badge'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { cn } from '@/lib/utils'

function useRemoteDraft(wsId: number, onDraft: (p: ImportPreview) => void) {
  return useMutation({
    mutationFn: (spec: RemoteSpec) => api.createRemoteImport(wsId, spec),
    onSuccess: onDraft,
    onError: (e) => toast.error((e as Error).message, { duration: 12_000 }),
  })
}

/** Import from a web URL or an S3 object/glob, with an optional S3 connection for private buckets. */
export function UrlCard({ wsId, onDraft }: { wsId: number; onDraft: (p: ImportPreview) => void }) {
  const [kind, setKind] = useState<'url' | 's3'>('url')
  const [url, setUrl] = useState('')
  const [format, setFormat] = useState('auto')
  const [conn, setConn] = useState('none')
  const { data: connections = [] } = useQuery(connectionsQuery(wsId))
  const s3Connections = connections.filter((c) => c.kind === 's3')
  const draft = useRemoteDraft(wsId, onDraft)

  const go = () =>
    draft.mutate({
      kind,
      url: url.trim(),
      format: format === 'auto' ? undefined : format,
      connectionId: kind === 's3' && conn !== 'none' ? Number(conn) : undefined,
    })

  return (
    <div className="grid gap-4">
      <ToggleGroup
        type="single"
        variant="outline"
        size="sm"
        value={kind}
        onValueChange={(v) => v && setKind(v as 'url' | 's3')}
        className="justify-self-start"
      >
        {(['url', 's3'] as const).map((k) => (
          <ToggleGroupItem key={k} value={k} className="text-[13px] font-normal data-[state=on]:font-medium">
            {k === 'url' ? 'Web URL' : 'S3'}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
      <Field className="gap-1.5">
        <FieldLabel htmlFor="remote-url">{kind === 'url' ? 'File URL' : 'Object URL (globs like *.parquet allowed)'}</FieldLabel>
        <Input
          id="remote-url"
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          placeholder={kind === 'url' ? 'https://example.org/data/sales.csv' : 'https://bucket.s3.eu-west-1.amazonaws.com/events/*.parquet'}
          className="font-mono"
          onKeyDown={(e) => e.key === 'Enter' && url.trim() && go()}
        />
      </Field>
      <div className="flex flex-wrap items-end gap-3">
        <Field className="w-44 gap-1.5">
          <FieldLabel htmlFor="remote-format">Format</FieldLabel>
          <Select value={format} onValueChange={setFormat}>
            <SelectTrigger id="remote-format"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="auto">From the file name</SelectItem>
              <SelectItem value="csv">CSV</SelectItem>
              <SelectItem value="tsv">TSV</SelectItem>
              <SelectItem value="jsonl">JSON lines</SelectItem>
              <SelectItem value="parquet">Parquet</SelectItem>
            </SelectContent>
          </Select>
        </Field>
        {kind === 's3' && (
          <Field className="w-56 gap-1.5">
            <FieldLabel htmlFor="remote-credentials">Credentials</FieldLabel>
            <Select value={conn} onValueChange={setConn}>
              <SelectTrigger id="remote-credentials"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="none">None (public bucket)</SelectItem>
                {s3Connections.map((c) => <SelectItem key={c.id} value={String(c.id)}>{c.name}</SelectItem>)}
              </SelectContent>
            </Select>
          </Field>
        )}
        <Button onClick={go} disabled={!url.trim() || draft.isPending}>
          {draft.isPending ? <Spinner /> : <GlobeIcon />} Preview
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">
        The server reads the source and copies it into the workspace as a snapshot you can refresh later.
        {kind === 's3' && ' Add S3 credentials under the Database tab.'}
      </p>
    </div>
  )
}

/** Database and S3 connections on the left, the selected database's tables on the right. */
export function DatabaseCard({ wsId, onDraft }: { wsId: number; onDraft: (p: ImportPreview) => void }) {
  const { data: connections = [], isLoading } = useQuery(connectionsQuery(wsId))
  const [selected, setSelected] = useState<number | null>(null)
  const [adding, setAdding] = useState(false)
  const qc = useQueryClient()
  const remove = useMutation({
    mutationFn: (id: number) => api.deleteConnection(wsId, id),
    onSuccess: () => {
      setSelected(null)
      void qc.invalidateQueries({ queryKey: ['connections', wsId] })
    },
    onError: (e) => toast.error((e as Error).message),
  })
  const current = connections.find((c) => c.id === selected) ?? null

  return (
    <div className="grid grid-cols-[240px_1fr] gap-4">
      <div className="grid content-start gap-1">
        <div className="mb-1 flex items-center justify-between">
          <Label>Connections</Label>
          <Button variant="ghost" size="xs" onClick={() => setAdding(true)}><PlusIcon /> Add</Button>
        </div>
        {isLoading && <Spinner className="text-muted-foreground" />}
        {connections.map((c) => (
          <button
            key={c.id}
            onClick={() => { setSelected(c.id); setAdding(false) }}
            className={cn('flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-[13px] hover:bg-accent', selected === c.id && 'bg-accent font-medium')}
          >
            <DatabaseIcon className="size-4 shrink-0 text-muted-foreground" />
            <span className="truncate font-mono">{c.name}</span>
            <Badge variant="outline" className="ml-auto">{c.kind}</Badge>
          </button>
        ))}
        {!isLoading && !connections.length && <div className="px-2 text-xs text-muted-foreground">No connections yet</div>}
      </div>
      <div className="min-w-0">
        {adding ? (
          <NewConnectionForm wsId={wsId} onCreated={(c) => { setAdding(false); setSelected(c.id) }} onCancel={() => setAdding(false)} />
        ) : current ? (
          <ConnectionDetail wsId={wsId} connection={current} onDraft={onDraft} onDelete={() => remove.mutate(current.id)} />
        ) : (
          <Empty className="h-40 border p-6 md:p-6">
            <EmptyHeader>
              <EmptyMedia variant="icon"><DatabaseIcon /></EmptyMedia>
              <EmptyDescription>Pick a connection, or add one for Postgres, MySQL or S3</EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
      </div>
    </div>
  )
}

function ConnectionDetail({ wsId, connection, onDraft, onDelete }: {
  wsId: number
  connection: Connection
  onDraft: (p: ImportPreview) => void
  onDelete: () => void
}) {
  const isDb = connection.kind !== 's3'
  const { data: tables = [], isLoading, error } = useQuery({ ...connectionTablesQuery(wsId, connection.id), enabled: isDb })
  const [filter, setFilter] = useState('')
  const draft = useRemoteDraft(wsId, onDraft)
  const shown = useMemo(
    () => tables.filter((t) => `${t.schema}.${t.name}`.toLowerCase().includes(filter.toLowerCase())).slice(0, 300),
    [tables, filter],
  )
  const p = connection.params
  return (
    <div className="grid gap-3">
      <div className="flex items-center gap-2 text-sm">
        <span className="font-mono font-medium">{connection.name}</span>
        <span className="truncate text-xs text-muted-foreground">
          {isDb ? `${p.user}@${p.host}:${p.port}/${p.database}` : `${p.endpoint ?? 'AWS S3'} · key ${p.accessKeyId}`}
        </span>
        <Button variant="ghost" size="icon-sm" className="ml-auto" onClick={onDelete} aria-label="Delete connection">
          <Trash2Icon />
        </Button>
      </div>
      {!isDb && <p className="text-sm text-muted-foreground">Use this connection from the URL / S3 tab to read private objects.</p>}
      {isDb && (
        <>
          <div className="relative">
            <SearchIcon className="absolute top-2.5 left-2.5 size-4 text-muted-foreground" />
            <Input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Filter tables" className="pl-8" />
          </div>
          {error && (
            <Alert variant="destructive">
              <AlertCircleIcon />
              <AlertDescription>{(error as Error).message}</AlertDescription>
            </Alert>
          )}
          <div className="max-h-80 overflow-auto rounded-md border">
            {isLoading && <div className="flex items-center gap-2 p-3 text-sm text-muted-foreground"><Spinner /> Listing tables…</div>}
            {shown.map((t) => (
              <button
                key={`${t.schema}.${t.name}`}
                disabled={draft.isPending}
                onClick={() => draft.mutate({ kind: connection.kind as 'postgresql' | 'mysql', connectionId: connection.id, schema: t.schema, table: t.name })}
                className="flex w-full items-center gap-2 border-b px-3 py-1.5 text-left text-[13px] last:border-b-0 hover:bg-accent"
              >
                <span className="text-muted-foreground">{t.schema}.</span>
                <span className="font-mono">{t.name}</span>
                {t.type && /view/i.test(t.type) && <Badge variant="outline" className="ml-auto">view</Badge>}
              </button>
            ))}
            {!isLoading && !shown.length && <div className="p-3 text-sm text-muted-foreground">No tables</div>}
          </div>
        </>
      )}
    </div>
  )
}

function NewConnectionForm({ wsId, onCreated, onCancel }: { wsId: number; onCreated: (c: Connection) => void; onCancel: () => void }) {
  const [c, setC] = useState<NewConnection>({ name: '', kind: 'postgresql' })
  const set = (patch: Partial<NewConnection>) => setC((x) => ({ ...x, ...patch }))
  const qc = useQueryClient()
  const create = useMutation({
    mutationFn: () => api.createConnection(wsId, c),
    onSuccess: (conn) => {
      toast.success(`Connected: ${conn.name}`)
      void qc.invalidateQueries({ queryKey: ['connections', wsId] })
      onCreated(conn)
    },
    onError: (e) => toast.error((e as Error).message, { duration: 12_000 }),
  })
  const db = c.kind !== 's3'
  return (
    <div className="grid gap-3 rounded-md border p-4">
      <div className="flex flex-wrap gap-3">
        <Field className="w-40 gap-1.5">
          <FieldLabel htmlFor="conn-kind">Type</FieldLabel>
          <Select value={c.kind} onValueChange={(kind) => set({ kind: kind as NewConnection['kind'] })}>
            <SelectTrigger id="conn-kind"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="postgresql">PostgreSQL</SelectItem>
              <SelectItem value="mysql">MySQL</SelectItem>
              <SelectItem value="s3">S3 credentials</SelectItem>
            </SelectContent>
          </Select>
        </Field>
        <Field className="w-48 gap-1.5">
          <FieldLabel htmlFor="conn-name">Name</FieldLabel>
          <Input id="conn-name" value={c.name} onChange={(e) => set({ name: e.target.value })} placeholder="crm" className="font-mono" />
        </Field>
      </div>
      {db ? (
        <div className="grid grid-cols-4 gap-3">
          <Field className="col-span-2 gap-1.5">
            <FieldLabel htmlFor="conn-host">Host</FieldLabel>
            <Input id="conn-host" value={c.host ?? ''} onChange={(e) => set({ host: e.target.value })} placeholder="db.internal" />
          </Field>
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-port">Port</FieldLabel>
            <Input id="conn-port" type="number" value={c.port ?? ''} onChange={(e) => set({ port: e.target.value ? Number(e.target.value) : undefined })} placeholder={c.kind === 'mysql' ? '3306' : '5432'} />
          </Field>
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-database">Database</FieldLabel>
            <Input id="conn-database" value={c.database ?? ''} onChange={(e) => set({ database: e.target.value })} />
          </Field>
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-user">User</FieldLabel>
            <Input id="conn-user" value={c.user ?? ''} onChange={(e) => set({ user: e.target.value })} autoComplete="off" />
          </Field>
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-password">Password</FieldLabel>
            <Input id="conn-password" type="password" value={c.password ?? ''} onChange={(e) => set({ password: e.target.value })} autoComplete="new-password" />
          </Field>
          {c.kind === 'postgresql' && (
            <Field className="gap-1.5">
              <FieldLabel htmlFor="conn-schema">Schema</FieldLabel>
              <Input id="conn-schema" value={c.schema ?? ''} onChange={(e) => set({ schema: e.target.value })} placeholder="public" />
            </Field>
          )}
        </div>
      ) : (
        <div className="grid grid-cols-2 gap-3">
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-region">Region (optional)</FieldLabel>
            <Input id="conn-region" value={c.region ?? ''} onChange={(e) => set({ region: e.target.value })} placeholder="us-east-1" />
          </Field>
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-endpoint">Endpoint (optional)</FieldLabel>
            <Input id="conn-endpoint" value={c.endpoint ?? ''} onChange={(e) => set({ endpoint: e.target.value })} placeholder="https://s3.amazonaws.com" />
          </Field>
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-access-key-id">Access key id</FieldLabel>
            <Input id="conn-access-key-id" value={c.accessKeyId ?? ''} onChange={(e) => set({ accessKeyId: e.target.value })} autoComplete="off" />
          </Field>
          <Field className="gap-1.5">
            <FieldLabel htmlFor="conn-secret-access-key">Secret access key</FieldLabel>
            <Input id="conn-secret-access-key" type="password" value={c.secretAccessKey ?? ''} onChange={(e) => set({ secretAccessKey: e.target.value })} autoComplete="new-password" />
          </Field>
        </div>
      )}
      <p className="text-xs text-muted-foreground">
        The {db ? 'password' : 'secret key'} is stored encrypted by the server, used only to read sources for imports and refreshes,
        and never shown again. Every editor of this workspace can import anything this {db ? 'database account' : 'key'} can read:
        use a read-only {db ? 'account limited to the tables' : 'key limited to the buckets'} you want to share.
      </p>
      <div className="flex gap-2">
        <Button onClick={() => create.mutate()} disabled={!c.name || create.isPending}>
          {create.isPending && <Spinner />} {db ? 'Test & save' : 'Save'}
        </Button>
        <Button variant="ghost" onClick={onCancel}>Cancel</Button>
      </div>
    </div>
  )
}
