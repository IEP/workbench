import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { ClipboardPasteIcon, DatabaseIcon, FileUpIcon, GlobeIcon, Grid3x3Icon } from 'lucide-react'
import { DatabaseCard, UrlCard } from '@/components/import/remote-cards'
import { toast } from 'sonner'
import { api, type ImportPreview, type Source } from '@/lib/api'
import { ImportPreviewPanel } from '@/components/import/import-preview'
import { ReplaceNote } from '@/components/import/replace-note'
import { useReplaceTarget } from '@/components/import/use-replace-target'
import { invalidateCatalog } from '@/lib/queries'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Empty, EmptyDescription, EmptyHeader } from '@/components/ui/empty'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { cn, formatCount } from '@/lib/utils'

export const Route = createFileRoute('/w/$ws/sources')({ component: Sources })

const FORMATS = [
  { value: 'csv', label: 'CSV (with header)' },
  { value: 'tsv', label: 'TSV (with header)' },
  { value: 'jsonl', label: 'JSON lines' },
]

type Tab = 'file' | 'remote' | 'database'

function Sources() {
  const { workspace } = Route.useRouteContext()
  const wsId = workspace.id
  const qc = useQueryClient()
  const [tab, setTab] = useState<Tab>('file')
  const [draft, setDraft] = useState<ImportPreview | null>(null)
  const onImported = (s: Source, replaced = false) => {
    const rows = formatCount(s.rowCount ?? 0)
    toast.success(replaced ? `Replaced the rows of ${s.table}: now ${rows}` : `Imported ${rows} rows into ${s.table}`)
    // A replace changes a table other pages may show: everything about the catalog re-reads.
    invalidateCatalog(qc, wsId)
  }

  return (
    <div className="mx-auto max-w-4xl px-8 py-10">
      <h1 className="text-2xl font-semibold tracking-tight">Import data</h1>
      <p className="mt-1 text-sm text-muted-foreground">
        From files, the web, S3 or another database. You always get a preview first, and every detected setting can be changed.
      </p>
      {workspace.role === 'viewer' ? (
        <Empty className="mt-8 border p-6 md:p-6">
          <EmptyHeader className="max-w-none">
            <EmptyDescription>
              You're a viewer in this workspace: you can browse and query its data, but only editors and owners import.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : draft ? (
        <div className="mt-8">
          <ImportPreviewPanel key={draft.draftId} wsId={wsId} initial={draft} onDone={() => setDraft(null)} />
        </div>
      ) : (
        <Tabs value={tab} onValueChange={(v) => setTab(v as Tab)} className="mt-8 gap-6">
          <TabsList variant="line" className="w-full justify-start border-b">
            {([
              { id: 'file', label: 'File', icon: FileUpIcon },
              { id: 'remote', label: 'URL / S3', icon: GlobeIcon },
              { id: 'database', label: 'Database', icon: DatabaseIcon },
            ] as const).map((t) => (
              <TabsTrigger key={t.id} value={t.id} className="flex-none px-3">
                <t.icon /> {t.label}
              </TabsTrigger>
            ))}
          </TabsList>
          <TabsContent value="file" className="grid gap-6">
            <UploadCard wsId={wsId} onDraft={setDraft} />
            <PasteCard wsId={wsId} onImported={onImported} />
            <ReferenceCard wsId={wsId} />
          </TabsContent>
          <TabsContent value="remote">
            <SourceCard icon={GlobeIcon} title="Read from a URL or S3"><UrlCard wsId={wsId} onDraft={setDraft} /></SourceCard>
          </TabsContent>
          <TabsContent value="database">
            <SourceCard icon={DatabaseIcon} title="Import from PostgreSQL or MySQL"><DatabaseCard wsId={wsId} onDraft={setDraft} /></SourceCard>
          </TabsContent>
        </Tabs>
      )}
    </div>
  )
}

function SourceCard({ icon: Icon, title, children }: { icon: typeof FileUpIcon; title: string; children: React.ReactNode }) {
  return (
    <Card className="gap-0 rounded-lg py-0 shadow-none">
      <CardHeader className="border-b px-4 py-3 [.border-b]:pb-3">
        <CardTitle className="flex items-center gap-2 text-sm">
          <Icon className="size-4 text-muted-foreground" /> {title}
        </CardTitle>
      </CardHeader>
      <CardContent className="grid gap-4 p-4">{children}</CardContent>
    </Card>
  )
}

function UploadCard({ wsId, onDraft }: { wsId: number; onDraft: (p: ImportPreview) => void }) {
  const [dragging, setDragging] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const create = useMutation({
    mutationFn: (file: File) => api.createImport(wsId, file),
    onSuccess: onDraft,
    onError: (e) => toast.error((e as Error).message),
  })
  const pick = (f: File | undefined) => f && create.mutate(f)

  return (
    <SourceCard icon={FileUpIcon} title="Upload a file">
      <button
        type="button"
        onClick={() => input.current?.click()}
        onDragOver={(e) => { e.preventDefault(); setDragging(true) }}
        onDragLeave={() => setDragging(false)}
        onDrop={(e) => { e.preventDefault(); setDragging(false); pick(e.dataTransfer.files[0]) }}
        disabled={create.isPending}
        className={cn(
          'grid h-32 place-items-center rounded-md border border-dashed text-sm text-muted-foreground transition-colors hover:bg-accent/50',
          dragging && 'border-run bg-run/5',
        )}
      >
        {create.isPending ? (
          <span className="flex items-center gap-2"><Spinner /> Reading file…</span>
        ) : (
          <span className="text-center">
            Drop a file here, or click to choose
            <span className="mt-1 block text-xs">Excel (.xlsx), CSV, TSV, JSON lines or Parquet — you'll see a preview before anything is imported</span>
          </span>
        )}
      </button>
      <input
        ref={input}
        type="file"
        accept=".xlsx,.xlsm,.csv,.tsv,.tab,.txt,.json,.jsonl,.ndjson,.parquet"
        className="hidden"
        onChange={(e) => { pick(e.target.files?.[0]); e.target.value = '' }}
      />
    </SourceCard>
  )
}

function PasteCard({ wsId, onImported }: { wsId: number; onImported: (s: Source, replaced: boolean) => void }) {
  const [table, setTable] = useState('')
  const [format, setFormat] = useState('csv')
  const [data, setData] = useState('')
  const existing = useReplaceTarget(wsId, table)
  // Ticked for one name only: typing another one asks again.
  const [replaceFor, setReplaceFor] = useState<string | null>(null)
  const replacing = existing !== null && replaceFor === existing ? existing : null
  const paste = useMutation({
    mutationFn: () => api.paste(wsId, table, format, data, !!replacing),
    onSuccess: (s) => {
      onImported(s, !!replacing)
      setData('')
      setTable('')
    },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <SourceCard icon={ClipboardPasteIcon} title="Paste rows">
      <div className="grid grid-cols-2 gap-3">
        <Field className="gap-1.5">
          <FieldLabel htmlFor="ptable">Table name</FieldLabel>
          <Input id="ptable" value={table} onChange={(e) => setTable(e.target.value)} placeholder="targets" className="font-mono" />
        </Field>
        <Field className="gap-1.5">
          <FieldLabel htmlFor="pformat">Format</FieldLabel>
          <Select value={format} onValueChange={setFormat}>
            <SelectTrigger id="pformat"><SelectValue /></SelectTrigger>
            <SelectContent>
              {FORMATS.map((f) => <SelectItem key={f.value} value={f.value}>{f.label}</SelectItem>)}
            </SelectContent>
          </Select>
        </Field>
      </div>
      <Textarea
        value={data}
        onChange={(e) => setData(e.target.value)}
        placeholder={'region,target\nnorth,20\nsouth,10'}
        className="min-h-36 font-mono text-[13px]"
      />
      <div className="flex items-center gap-3">
        <Button variant={replacing ? 'destructive' : 'default'} onClick={() => paste.mutate()} disabled={!table || !data.trim() || paste.isPending}>
          {paste.isPending && <Spinner />} {replacing ? `Replace rows of ${replacing}` : 'Create table'}
        </Button>
        {existing && <ReplaceNote table={existing} checked={!!replacing} onCheckedChange={(v) => setReplaceFor(v ? existing : null)} />}
      </div>
    </SourceCard>
  )
}

/** An empty table edited cell by cell: columns as `name` or `name:TYPE`, separated by commas. */
function ReferenceCard({ wsId }: { wsId: number }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [table, setTable] = useState('')
  const [columns, setColumns] = useState('')
  // Commas inside a type's parentheses (DECIMAL(38,10)) don't separate columns.
  const parsed = columns.split(/,(?![^(]*\))/).map((c) => c.trim()).filter(Boolean).map((c) => {
    const [name, type = ''] = c.split(':').map((p) => p.trim())
    return { name, type }
  })
  const create = useMutation({
    mutationFn: () => api.createReferenceTable(wsId, table.trim(), parsed),
    onSuccess: (t) => {
      toast.success(`Created ${t.name}`)
      invalidateCatalog(qc, wsId)
      void navigate({ to: '/w/$ws/t/$table', params: { ws: String(wsId), table: t.name } })
    },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <SourceCard icon={Grid3x3Icon} title="New reference table">
      <p className="text-sm text-muted-foreground">
        A small table you keep by hand (a mapping, overrides, targets, an alias list), edited cell by cell with a history.
        Any table of up to 10,000 rows can also be made editable from its page.
      </p>
      <div className="grid grid-cols-[1fr_2fr] gap-3">
        <Field className="gap-1.5">
          <FieldLabel htmlFor="rtable">Table name</FieldLabel>
          <Input id="rtable" value={table} onChange={(e) => setTable(e.target.value)} placeholder="region_targets" className="font-mono" />
        </Field>
        <Field className="gap-1.5">
          <FieldLabel htmlFor="rcolumns">Columns</FieldLabel>
          <Input id="rcolumns" value={columns} onChange={(e) => setColumns(e.target.value)} placeholder="region, target:DOUBLE" className="font-mono" />
        </Field>
      </div>
      <div className="flex items-center gap-3">
        <Button onClick={() => create.mutate()} disabled={!table.trim() || !parsed.length || create.isPending}>
          {create.isPending && <Spinner />} Create table
        </Button>
        <span className="text-xs text-muted-foreground">Types: VARCHAR (default), BIGINT, DOUBLE, DECIMAL(38,10), BOOLEAN, DATE, TIMESTAMP</span>
      </div>
    </SourceCard>
  )
}
