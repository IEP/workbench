import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { AlertCircleIcon, FileSpreadsheetIcon, InfoIcon, XIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type ColumnChoice, type ImportOptions, type ImportPreview } from '@/lib/api'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Badge } from '@/components/ui/badge'
import { Checkbox } from '@/components/ui/checkbox'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { ResultGrid } from '@/components/result-grid'
import { cn, formatCount } from '@/lib/utils'
import { invalidateCatalog } from '@/lib/queries'
import { ReplaceNote } from './replace-note'
import { useReplaceTarget } from './use-replace-target'

type Choice = { name: string; type: string; include: boolean }

/**
 * The second step of an import: the server's preview of a staged file, with every detected setting editable.
 * Option changes re-run the preview (debounced); column choices are local until "Import".
 */
export function ImportPreviewPanel({ wsId, initial, onDone }: { wsId: number; initial: ImportPreview; onDone: () => void }) {
  const [preview, setPreview] = useState(initial)
  const [options, setOptions] = useState<ImportOptions>(initial.options)
  // Only what the user changed per column: the rest follows the preview (whose types the schema sets).
  const [choices, setChoices] = useState<Record<string, Partial<Choice>>>({})
  const [tableEdit, setTable] = useState<string | null>(null)
  // Follow the server's suggestion (it changes with the sheet) until the user types their own name.
  const table = tableEdit ?? preview.suggestedTable
  const existing = useReplaceTarget(wsId, table)
  // Ticked for one name only: typing another one asks again.
  const [replaceFor, setReplaceFor] = useState<string | null>(null)
  const replacing = existing !== null && replaceFor === existing ? existing : null
  const [loading, setLoading] = useState(false)
  const remote = preview.kind !== 'file'
  const qc = useQueryClient()
  const seq = useRef(0)

  // Re-preview when options change (debounced; stale responses are ignored).
  // Keyed on the serialized options, so a re-render with equal options doesn't re-preview.
  const optionsKey = JSON.stringify(options)
  const draftId = preview.draftId
  const first = useRef(true)
  useEffect(() => {
    if (first.current) { first.current = false; return }
    const id = ++seq.current
    setLoading(true)
    const t = setTimeout(() => {
      api.previewImport(wsId, draftId, JSON.parse(optionsKey) as ImportOptions)
        .then((p) => { if (id === seq.current) setPreview(p) })
        .catch((e) => toast.error((e as Error).message))
        .finally(() => { if (id === seq.current) setLoading(false) })
    }, 350)
    return () => clearTimeout(t)
  }, [optionsKey, wsId, draftId])

  const set = (patch: ImportOptions) => {
    setOptions((o) => ({ ...o, ...patch }))
    if ('schema' in patch || 'typeDetection' in patch) {
      // The schema decides types now: forget the ones picked per column (names and exclusions stay).
      setChoices((c) => Object.fromEntries(Object.entries(c).map(([k, { type: _type, ...rest }]) => [k, rest])))
    }
  }
  const choice = (key: string): Choice => {
    const col = preview.columns.find((c) => c.key === key)!
    return { name: col.name, type: col.type, include: true, ...choices[key] }
  }
  const setChoice = (key: string, patch: Partial<Choice>) => setChoices((c) => ({ ...c, [key]: { ...c[key], ...patch } }))

  const included = preview.columns.filter((c) => choice(c.key).include)
  const grid = useMemo(() => {
    const pick = (i: number): Choice => {
      const col = preview.columns[i]
      return { name: col.name, type: col.type, include: true, ...choices[col.key] }
    }
    const idx = preview.columns.map((_, i) => (pick(i).include ? i : -1)).filter((i) => i >= 0)
    return {
      columns: idx.map((i) => pick(i).name),
      types: idx.map((i) => pick(i).type),
      // Show what will be stored: a value that doesn't fit a changed type becomes NULL.
      rows: preview.rows.map((r) => idx.map((i) => (fits(r[i], pick(i).type) ? r[i] : null))),
    }
  }, [preview, choices])

  const commit = useMutation({
    mutationFn: () => {
      const cols: ColumnChoice[] = preview.columns.map((c) => {
        const ch = choice(c.key)
        return {
          key: c.key,
          include: ch.include,
          name: ch.name !== c.name ? ch.name : undefined,
          type: ch.type !== c.type ? ch.type : undefined,
        }
      })
      return api.commitImport(wsId, preview.draftId, table, options, cols, !!replacing)
    },
    onSuccess: (r) => {
      toast.success(replacing ? `Replaced the rows of ${r.source.table}: now ${formatCount(r.rows)}` : `Imported ${formatCount(r.rows)} rows into ${r.source.table}`)
      r.warnings.forEach((w) => toast.warning(w, { duration: 10_000 }))
      invalidateCatalog(qc, wsId)
      onDone()
    },
    onError: (e) => toast.error((e as Error).message),
  })

  const discard = () => {
    api.discardImport(wsId, preview.draftId).catch(() => {})
    onDone()
  }

  const isXlsx = preview.format === 'xlsx'
  const isDelimited = preview.format === 'csv' || preview.format === 'tsv'
  const isTyped = isDelimited || isXlsx || preview.format === 'jsonl'

  return (
    <Card className="gap-0 rounded-lg py-0 shadow-none">
      <CardHeader className="flex items-center gap-2 border-b px-4 py-3 [.border-b]:pb-3">
        <FileSpreadsheetIcon className="size-4 text-muted-foreground" />
        <CardTitle className="truncate text-sm">{preview.fileName}</CardTitle>
        <Badge variant="outline" className="uppercase">{preview.format}</Badge>
        {remote ? (
          <Badge variant="outline">{preview.kind}</Badge>
        ) : (
          <span className="text-xs text-muted-foreground">{formatCount(preview.sizeBytes)} bytes</span>
        )}
        {loading && <Spinner className="size-3.5 text-muted-foreground" />}
        <Button variant="ghost" size="icon-sm" className="ml-auto" onClick={discard} aria-label="Discard import">
          <XIcon />
        </Button>
      </CardHeader>

      <CardContent className="grid gap-4 p-4">
        {isXlsx && <SheetOptions preview={preview} options={options} set={set} />}
        {isDelimited && <TextOptions preview={preview} options={options} set={set} />}
        {isTyped && <TypeOptions preview={preview} options={options} set={set} />}
        {remote && (
          <p className="text-xs text-muted-foreground">
            Imported as a snapshot: the data is copied into the workspace now, and can be refreshed from the source later.
          </p>
        )}

        {preview.error && (
          <Alert variant="destructive">
            <AlertCircleIcon />
            <AlertTitle>This file can't be read with these settings.</AlertTitle>
            <AlertDescription className="font-mono text-xs break-words">{preview.error}</AlertDescription>
          </Alert>
        )}
        {preview.notes.length > 0 && (
          <ul className="grid gap-1 text-xs text-muted-foreground">
            {preview.notes.map((n) => (
              <li key={n} className="flex items-center gap-1.5"><InfoIcon className="size-3.5 shrink-0" /> {n}</li>
            ))}
          </ul>
        )}

        {preview.columns.length > 0 && (
          <>
            <ColumnsEditor preview={preview} choice={choice} setChoice={setChoice} />
            <div>
              <div className="mb-1.5 flex items-baseline justify-between">
                <Label>Preview</Label>
                <span className="text-xs text-muted-foreground">
                  first {preview.rows.length} rows
                  {preview.sampledRows != null && ` of ${formatCount(preview.sampledRows)} sampled${preview.partial ? '+' : ''}`}
                </span>
              </div>
              <ResultGrid columns={grid.columns} types={grid.types} rows={grid.rows} maxHeight={320} />
            </div>
          </>
        )}

      </CardContent>
      <CardFooter className="items-end gap-3 border-t p-4 [.border-t]:pt-4">
        <Field className="w-72 gap-1.5">
          <FieldLabel htmlFor="import-table">{replacing ? 'Table to replace' : 'New table name'}</FieldLabel>
          <Input id="import-table" value={table} onChange={(e) => setTable(e.target.value)} className="font-mono" />
        </Field>
        <Button
          variant={replacing ? 'destructive' : 'default'}
          onClick={() => commit.mutate()}
          disabled={!table || !included.length || !!preview.error || commit.isPending || loading}
        >
          {commit.isPending && <Spinner />}
          {replacing ? `Replace rows of ${replacing}` : `Import ${included.length} column${included.length === 1 ? '' : 's'}`}
        </Button>
        {existing && <ReplaceNote table={existing} checked={!!replacing} onCheckedChange={(v) => setReplaceFor(v ? existing : null)} />}
      </CardFooter>
    </Card>
  )
}

/** Mirrors the server's conversion closely enough for the preview; the server stays the source of truth. */
function fits(v: string | null, type: string): boolean {
  if (v === null) return true
  const t = v.trim()
  switch (type.replace(/\s+/g, '').toUpperCase()) {
    case 'BIGINT': return /^[-+]?\d+(\.0*)?$/.test(t)
    case 'DOUBLE':
    case 'DECIMAL(38,10)': return t !== '' && !Number.isNaN(Number(t))
    case 'BOOLEAN': return /^(true|false|yes|no|y|n|1|0)$/i.test(t)
    case 'DATE':
    case 'TIMESTAMP': return /^\d{4}-\d{2}-\d{2}/.test(t)
    default: return true
  }
}

function CheckOption({ label, checked, onChange, title }: { label: string; checked: boolean; onChange: (v: boolean) => void; title?: string }) {
  const id = useId()
  return (
    <Field orientation="horizontal" className="w-auto gap-2" title={title}>
      <Checkbox id={id} checked={checked} onCheckedChange={(v) => onChange(v === true)} />
      <FieldLabel htmlFor={id} className="cursor-pointer text-[13px] font-normal">{label}</FieldLabel>
    </Field>
  )
}

function NumberInput({ id, value, onChange, min = 0, max = 1000 }: { id: string; value: number; onChange: (v: number) => void; min?: number; max?: number }) {
  return (
    <Input
      id={id}
      type="number"
      min={min}
      max={max}
      value={value}
      onChange={(e) => onChange(Math.max(min, Math.min(max, Number(e.target.value) || 0)))}
      className="h-8 min-w-20 tabular"
    />
  )
}

function SheetOptions({ preview, options, set }: { preview: ImportPreview; options: ImportOptions; set: (o: ImportOptions) => void }) {
  const raw = !!options.raw
  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-end gap-3">
        {preview.sheets.length > 1 && (
          <Field className="w-48 gap-1.5">
            <FieldLabel htmlFor="import-sheet">Sheet</FieldLabel>
            <Select value={String(preview.options.sheet ?? 0)} onValueChange={(v) => set({ sheet: Number(v), range: null, headerRows: null })}>
              <SelectTrigger id="import-sheet"><SelectValue /></SelectTrigger>
              <SelectContent>
                {preview.sheets.map((s) => (
                  <SelectItem key={s.index} value={String(s.index)}>{s.name}{s.hidden ? ' (hidden)' : ''}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        )}
        <Field className="w-56 gap-1.5">
          <FieldLabel htmlFor="import-range">Range (one or more)</FieldLabel>
          {/* keyed by the server-resolved range so a new detection resets the text */}
          <CommitInput id="import-range" key={preview.options.range ?? ''} value={preview.options.range ?? ''} disabled={raw} upper
            placeholder="B4:F20, B30:F55"
            onCommit={(r) => set({ range: r || null, headerRows: null })} />
        </Field>
        <Field className="w-auto gap-1.5">
          <FieldLabel htmlFor="import-header-rows">Header rows</FieldLabel>
          <NumberInput id="import-header-rows" value={preview.options.headerRows ?? 0} max={5} onChange={(v) => set({ headerRows: v })} />
        </Field>
        <Field className="w-auto gap-1.5">
          <FieldLabel htmlFor="import-stop-blank">Stop after blank rows</FieldLabel>
          <NumberInput id="import-stop-blank" value={options.stopAfterBlankRows ?? 0} max={100} onChange={(v) => set({ stopAfterBlankRows: v })} />
        </Field>
      </div>
      {preview.candidates.length > 1 && !raw && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span id="import-candidates" className="text-xs text-muted-foreground">Tables found:</span>
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            spacing={1.5}
            aria-labelledby="import-candidates"
            value={preview.options.range ?? ''}
            onValueChange={(range) => {
              // Clicking the selected chip reports no value: it re-applies that range (and its header rows).
              const c = preview.candidates.find((x) => x.range === (range || preview.options.range))
              if (c) set({ range: c.range, headerRows: c.headerRows })
            }}
            className="flex-wrap"
          >
            {preview.candidates.map((c) => (
              <ToggleGroupItem
                key={c.range}
                value={c.range}
                title={c.notes.join('\n')}
                className="h-auto min-w-0 px-2 py-0.5 font-mono text-xs font-normal data-[state=on]:border-run/50 data-[state=on]:bg-run/10"
              >
                {c.range} <span className="text-muted-foreground">· {formatCount(c.dataRows)} rows</span>
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        </div>
      )}
      {!raw && (
        <div className="flex flex-wrap items-end gap-3">
          <Field className="w-36 gap-1.5">
            <FieldLabel htmlFor="import-exclude-rows">Exclude rows</FieldLabel>
            <CommitInput id="import-exclude-rows" key={options.excludeRows ?? ''} value={options.excludeRows ?? ''} placeholder="10-12, 25"
              onCommit={(v) => set({ excludeRows: v || null })} />
          </Field>
          <Field className="w-40 gap-1.5">
            <FieldLabel htmlFor="import-exclude-cells">Blank out cells</FieldLabel>
            <CommitInput id="import-exclude-cells" key={options.excludeCells ?? ''} value={options.excludeCells ?? ''} placeholder="D10:F12" upper
              onCommit={(v) => set({ excludeCells: v || null })} />
          </Field>
          <Field className="w-56 gap-1.5">
            <FieldLabel htmlFor="import-skip-prefix">Skip rows starting with</FieldLabel>
            <CommitInput id="import-skip-prefix" key={(options.skipRowsStartingWith ?? []).join(', ')} value={(options.skipRowsStartingWith ?? []).join(', ')}
              placeholder="Subtotal, Jumlah"
              onCommit={(v) => set({ skipRowsStartingWith: v ? v.split(',').map((w) => w.trim()).filter(Boolean) : null })} />
          </Field>
        </div>
      )}
      <div className="flex flex-wrap gap-x-5 gap-y-2">
        <CheckOption label="Skip blank rows" checked={options.skipBlankRows !== false} onChange={(v) => set({ skipBlankRows: v })} />
        <CheckOption label="Skip hidden rows" checked={!!options.skipHiddenRows} onChange={(v) => set({ skipHiddenRows: v })} />
        <CheckOption label="Fill merged cells" checked={options.fillMerged !== false} onChange={(v) => set({ fillMerged: v })} />
        <CheckOption label="Add sheet row number" checked={options.includeRowNumber ?? raw} onChange={(v) => set({ includeRowNumber: v })} />
        {!raw && (
          <>
            <CheckOption label="Skip repeated headers" checked={options.skipRepeatedHeaders !== false}
              onChange={(v) => set({ skipRepeatedHeaders: v })} />
            <CheckOption label="Section labels → column" title="A row with a single label (e.g. 'Region: North') becomes a 'section' value for the rows below it"
              checked={!!preview.options.sectionRows} onChange={(v) => set({ sectionRows: v })} />
          </>
        )}
        <CheckOption
          label="Raw: every column as text"
          title="Ignore the detected layout: import all cells as text, columns named A, B, C…"
          checked={raw}
          onChange={(v) => set({ raw: v, range: null, headerRows: null })}
        />
      </div>
    </div>
  )
}

/** Text input that reports its value on blur/Enter; keyed by the parent so server-side changes reset it. */
function CommitInput({ id, value, disabled, onCommit, placeholder, upper }: {
  id: string
  value: string
  disabled?: boolean
  onCommit: (v: string) => void
  placeholder?: string
  upper?: boolean
}) {
  const [text, setText] = useState(value)
  return (
    <Input
      id={id}
      value={text}
      disabled={disabled}
      onChange={(e) => setText(upper ? e.target.value.toUpperCase() : e.target.value)}
      onBlur={() => text !== value && onCommit(text.trim())}
      onKeyDown={(e) => e.key === 'Enter' && e.currentTarget.blur()}
      placeholder={placeholder}
      className="h-8 font-mono"
    />
  )
}

const DELIMITERS = [
  { value: ',', label: 'Comma ,' },
  { value: ';', label: 'Semicolon ;' },
  { value: '\t', label: 'Tab' },
  { value: '|', label: 'Pipe |' },
]

function TextOptions({ preview, options, set }: { preview: ImportPreview; options: ImportOptions; set: (o: ImportOptions) => void }) {
  return (
    <div className="flex flex-wrap items-end gap-3">
      {preview.format === 'csv' && (
        <Field className="w-40 gap-1.5">
          <FieldLabel htmlFor="import-delimiter">Delimiter</FieldLabel>
          <Select value={preview.options.delimiter ?? ','} onValueChange={(v) => set({ delimiter: v })}>
            <SelectTrigger id="import-delimiter"><SelectValue /></SelectTrigger>
            <SelectContent>
              {DELIMITERS.map((d) => <SelectItem key={d.label} value={d.value}>{d.label}</SelectItem>)}
            </SelectContent>
          </Select>
        </Field>
      )}
      <Field className="w-auto gap-1.5">
        <FieldLabel htmlFor="import-skip-lines">Skip lines at the top</FieldLabel>
        <NumberInput id="import-skip-lines" value={preview.options.skipRows ?? options.skipRows ?? 0} max={1000} onChange={(v) => set({ skipRows: v })} />
      </Field>
      <div className="pb-1.5">
        <CheckOption label="First line is a header" checked={options.hasHeader !== false} onChange={(v) => set({ hasHeader: v })} />
      </div>
    </div>
  )
}

const DETECTION = [
  { value: 'sample', label: 'From the first rows' },
  { value: 'full', label: 'From the whole file (slower)' },
  { value: 'none', label: 'Off: undeclared columns are text' },
]

/**
 * A schema line per column, quoting names that aren't plain identifiers (as JSON when they hold a quote).
 * A type the schema can't declare (lists, structs, TIME…) is written as auto: detected, as now.
 */
function schemaOf(columns: { name: string; type: string }[], offered: string[]): string {
  const declarable = (t: string) => offered.includes(t) || /^DECIMAL\(\d+,\s*\d+\)$/i.test(t)
  if (columns.some((c) => c.name.includes('"') || c.name.includes('\n'))) {
    return JSON.stringify(Object.fromEntries(columns.map((c) => [c.name, declarable(c.type) ? c.type : 'auto'])), null, 1)
  }
  return columns
    .map((c) => `${/^[A-Za-z_][A-Za-z0-9_]*$/.test(c.name) ? c.name : `"${c.name}"`} ${declarable(c.type) ? c.type : 'auto'}`)
    .join('\n')
}

function TypeOptions({ preview, options, set }: { preview: ImportPreview; options: ImportOptions; set: (o: ImportOptions) => void }) {
  const isXlsx = preview.format === 'xlsx'
  const schema = options.schema ?? ''
  const detection = DETECTION.filter((d) => !(isXlsx && d.value === 'full'))
  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-end gap-3">
        <Field className="w-64 gap-1.5">
          <FieldLabel htmlFor="import-detection">Detect column types</FieldLabel>
          <Select value={options.typeDetection ?? 'sample'} onValueChange={(v) => set({ typeDetection: v === 'sample' ? null : v })}>
            <SelectTrigger id="import-detection"><SelectValue /></SelectTrigger>
            <SelectContent>
              {detection.map((d) => <SelectItem key={d.value} value={d.value}>{d.label}</SelectItem>)}
            </SelectContent>
          </Select>
        </Field>
        {preview.columns.length > 0 && (
          <Button variant="outline" size="sm" className="mb-0.5"
            title="Write every column with its current type into the schema, to edit from there"
            onClick={() => set({ schema: schemaOf(preview.columns, preview.typeChoices) })}>
            Fill schema from columns
          </Button>
        )}
      </div>
      <Field className="gap-1.5">
        <FieldLabel htmlFor="import-schema">Schema (optional)</FieldLabel>
        {/* keyed by the applied schema so a server-side change (or "fill") resets the text */}
        <SchemaInput key={schema} id="import-schema" value={schema} onCommit={(v) => set({ schema: v || null })} />
        <p className="text-xs text-muted-foreground">
          Declare types by column name: <code className="font-mono">id int, joined date, notes</code>, a <code className="font-mono">CREATE TABLE</code>,
          or JSON (<code className="font-mono">{'{"id": "integer"}'}</code>, BigQuery fields, JSON Schema). Columns left out, without a type or
          typed <code className="font-mono">auto</code> are detected. A value that doesn't fit a declared type stops the import.
        </p>
      </Field>
    </div>
  )
}

/** Multi-line schema text, applied on blur or Ctrl/⌘+Enter. */
function SchemaInput({ id, value, onCommit }: { id: string; value: string; onCommit: (v: string) => void }) {
  const [text, setText] = useState(value)
  return (
    <Textarea
      id={id}
      value={text}
      rows={Math.min(8, Math.max(2, text.split('\n').length))}
      onChange={(e) => setText(e.target.value)}
      onBlur={() => text.trim() !== value.trim() && onCommit(text.trim())}
      onKeyDown={(e) => (e.metaKey || e.ctrlKey) && e.key === 'Enter' && e.currentTarget.blur()}
      placeholder={'id int\njoined date\namount decimal(10,2)'}
      className="min-h-14 font-mono text-[12.5px]"
      spellCheck={false}
    />
  )
}

function ColumnsEditor({ preview, choice, setChoice }: {
  preview: ImportPreview
  choice: (key: string) => Choice
  setChoice: (key: string, patch: Partial<Choice>) => void
}) {
  return (
    <div>
      <Label>Columns</Label>
      {/* The table's own container scrolls horizontally, which would pin the sticky header to it instead of this box. */}
      <div className="mt-1.5 max-h-72 overflow-auto rounded-md border [&>[data-slot=table-container]]:overflow-visible">
        <Table className="text-[13px]">
          <TableHeader className="sticky top-0 bg-muted/80 backdrop-blur">
            <TableRow className="hover:bg-transparent">
              <TableHead className="h-auto w-8 px-2 py-1.5"><span className="sr-only">Include</span></TableHead>
              <TableHead className="h-auto px-2 py-1.5 text-xs text-muted-foreground">Source</TableHead>
              <TableHead className="h-auto px-2 py-1.5 text-xs text-muted-foreground">Name</TableHead>
              <TableHead className="h-auto w-48 px-2 py-1.5 text-xs text-muted-foreground">Type</TableHead>
              <TableHead className="h-auto px-2 py-1.5 text-xs text-muted-foreground">Contents</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {preview.columns.map((c) => {
              const ch = choice(c.key)
              const types = [...new Set([c.type, c.detectedType, ...preview.typeChoices])]
              const declared = c.type !== c.detectedType
              return (
                <TableRow key={c.key} className={cn(!ch.include && 'opacity-50')}>
                  <TableCell className="px-2 py-1">
                    <Checkbox checked={ch.include} onCheckedChange={(v) => setChoice(c.key, { include: v === true })} aria-label={`Include ${c.name}`} />
                  </TableCell>
                  <TableCell className="px-2 py-1 font-mono text-xs text-muted-foreground">{c.key}</TableCell>
                  <TableCell className="px-2 py-1">
                    <Input value={ch.name} onChange={(e) => setChoice(c.key, { name: e.target.value })} className="h-7 font-mono text-[12.5px]" aria-label={`Name for column ${c.key}`} />
                  </TableCell>
                  <TableCell className="px-2 py-1">
                    <Select value={ch.type} onValueChange={(type) => setChoice(c.key, { type })}>
                      <SelectTrigger size="sm" className="w-full font-mono text-[12px] data-[size=sm]:h-7" aria-label={`Type for column ${c.key}`}><SelectValue /></SelectTrigger>
                      <SelectContent>
                        {types.map((t) => (
                          <SelectItem key={t} value={t} className="font-mono text-[12px]">
                            {t}{t === c.detectedType ? ' (detected)' : t === c.type ? ' (schema)' : ''}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </TableCell>
                  <TableCell className="px-2 py-1 text-xs whitespace-normal text-muted-foreground">
                    {c.summary ?? '—'}
                    {c.errors ? <span className="text-destructive"> · {c.errors} Excel errors</span> : null}
                    {ch.type !== c.type && ch.type !== c.detectedType && <span className="text-foreground"> · values that don't fit become NULL</span>}
                    {declared && ch.type === c.type && <span className="text-foreground"> · declared: values that don't fit stop the import</span>}
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      </div>
    </div>
  )
}
