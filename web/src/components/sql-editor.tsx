import { useEffect, useMemo, useRef } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useIsDark } from '@/lib/theme'
import { macrosQuery } from '@/lib/queries'
import CodeMirror from '@uiw/react-codemirror'
import { sql, PostgreSQL, type SQLNamespace } from '@codemirror/lang-sql'
import { keymap, EditorView } from '@codemirror/view'
import { Prec, type StateCommand, type Text } from '@codemirror/state'
import { indentLess, indentMore } from '@codemirror/commands'
import { acceptCompletion, type Completion, type CompletionSource } from '@codemirror/autocomplete'
import { indentUnit } from '@codemirror/language'
import { type Diagnostic, forceLinting, linter } from '@codemirror/lint'
import { api, type QueryProblem, type TableInfo } from '@/lib/api'
import { shortcut } from '@/lib/keys'

/** Common DuckDB functions, for completion on top of the SQL keywords. */
const DUCKDB_FUNCTIONS = [
  'count', 'count_if', 'sum', 'avg', 'min', 'max', 'any_value', 'first', 'last', 'arg_max', 'arg_min',
  'approx_count_distinct', 'quantile_cont', 'quantile_disc', 'median', 'mode', 'stddev', 'list', 'string_agg', 'histogram',
  'date_trunc', 'date_part', 'date_diff', 'date_add', 'strftime', 'strptime', 'make_date', 'epoch_ms', 'now', 'current_date',
  'year', 'month', 'day', 'dayofweek', 'try_cast', 'round', 'floor', 'ceil', 'abs', 'coalesce', 'ifnull', 'nullif', 'greatest', 'least',
  'lower', 'upper', 'trim', 'concat', 'substring', 'split_part', 'string_split', 'replace', 'regexp_matches', 'regexp_extract',
  'regexp_replace', 'contains', 'starts_with', 'length', 'unnest', 'list_contains', 'json_extract', 'json_extract_string',
  'range', 'generate_series',
]

/**
 * Tab inserts an indent unit at the cursor, like a plain text editor. With a multi-line selection it
 * indents the selected lines instead. (CodeMirror's stock indentWithTab always re-indents the whole line.)
 */
const insertIndentAtCursor: StateCommand = ({ state, dispatch }) => {
  if (state.readOnly) return false
  if (state.selection.ranges.some((r) => !r.empty)) return indentMore({ state, dispatch })
  dispatch(state.update(state.replaceSelection(state.facet(indentUnit)), { scrollIntoView: true, userEvent: 'input' }))
  return true
}

/** Where a problem is in the document: its line and column count code points, the document UTF-16. */
function problemRange(doc: Text, p: QueryProblem): { from: number; to: number } {
  if (p.line == null || p.line > doc.lines) return { from: 0, to: doc.length }
  const line = doc.line(p.line)
  const from = line.from + utf16Length(line.text, (p.column ?? 1) - 1)
  const to = from + utf16Length(doc.sliceString(from, Math.min(doc.length, from + 2 * p.length)), p.length)
  if (to > from) return { from, to }
  // Nothing to underline (the end of the text): the character before, if any.
  return from < line.to ? { from, to: from + 1 } : { from: Math.max(line.from, from - 1), to: from }
}

/** UTF-16 units of the first n code points of s. */
function utf16Length(s: string, n: number) {
  let i = 0
  for (let k = 0; k < n && i < s.length; k++) i += s.codePointAt(i)! > 0xffff ? 2 : 1
  return i
}

/**
 * Columns without their table's name: those of the tables (and cells) the statement names anywhere.
 * Qualified ones (`orders.` or an alias) come from the SQL language's schema completion.
 */
function columnsInScope(columns: Record<string, Completion[]>): CompletionSource {
  return (ctx) => {
    const word = ctx.matchBefore(/[\p{L}_][\p{L}\p{N}_]*/u)
    if (!word && !ctx.explicit) return null
    const from = word?.from ?? ctx.pos
    if (ctx.state.sliceDoc(from - 1, from) === '.') return null
    const doc = ctx.state.doc
    const text = (doc.sliceString(0, from) + ' ' + doc.sliceString(ctx.pos)).toLowerCase()
    const named = new Set(text.match(/[\p{L}_][\p{L}\p{N}_]*|"[^"]+"/gu)?.map((w) => w.replace(/^"|"$/g, '')))
    const options = Object.entries(columns)
      .filter(([table]) => named.has(table.toLowerCase()))
      .flatMap(([table, cols]) => cols.map((c) => ({ ...c, detail: c.detail ? `${table} · ${c.detail}` : table, boost: 2 })))
    return options.length ? { from, options, validFor: /^[\p{L}\p{N}_]*$/u } : null
  }
}

export function SqlEditor({ value, onChange, onRun, tables, cells, wsId, cellId, autoFocus, readOnly }: {
  value: string
  onChange: (v: string) => void
  onRun?: () => void
  tables?: TableInfo[]
  /** Notebook cells this one can read by name, with their result columns, completed like tables. */
  cells?: Record<string, string[]>
  /** The workspace whose macros complete as functions, and that the SQL is checked against as it's typed. */
  wsId?: number
  /** The notebook cell the SQL is the text of: the cells it reads are compiled in when it's checked. */
  cellId?: number
  autoFocus?: boolean
  readOnly?: boolean
}) {
  const dark = useIsDark()
  const { data: macros } = useQuery({ ...macrosQuery(wsId ?? 0), enabled: wsId != null })
  // onRun changes with every keystroke (it closes over the SQL); read it through a ref so the
  // extensions, and with them the whole editor state, aren't rebuilt on each change.
  const onRunRef = useRef(onRun)
  useEffect(() => {
    onRunRef.current = onRun
  }, [onRun])
  // Likewise what the SQL is checked against.
  const targetRef = useRef({ wsId, cellId })
  useEffect(() => {
    targetRef.current = { wsId, cellId }
  }, [wsId, cellId])
  const checking = wsId != null && !readOnly

  // A new catalog (a table created or dropped, a cell above renamed) can fix or break the SQL as it
  // stands. Only names count: every edit above changing it would check every cell below.
  const viewRef = useRef<EditorView | null>(null)
  const cellNames = Object.keys(cells ?? {}).join(',')
  useEffect(() => {
    if (viewRef.current && checking) forceLinting(viewRef.current)
    // oxlint-disable-next-line react/exhaustive-effect-dependencies -- a new catalog is what triggers it
  }, [tables, cellNames, checking])

  // oxlint-disable-next-line react/refs -- targetRef is read when a check runs, not during render
  const extensions = useMemo(() => {
    const columns: Record<string, Completion[]> = {
      ...Object.fromEntries((tables ?? []).map((t) => [t.name, t.columns.map((c) => ({
        label: c.name, type: 'property', detail: c.type.toLowerCase(), info: c.description || undefined,
      }))])),
      ...Object.fromEntries(Object.entries(cells ?? {}).map(([name, cols]) => [name, cols.map((c) => ({ label: c, type: 'property' }))])),
    }
    const kinds: Record<string, string> = { source: 'import', analysis: 'analysis', view: 'view', table: 'table' }
    const schema: SQLNamespace = {
      ...Object.fromEntries((tables ?? []).map((t) => [t.name, {
        self: { label: t.name, type: 'type', detail: t.cube ? `${t.cube} pre-aggregation` : kinds[t.kind], info: t.description || undefined },
        children: columns[t.name],
      }])),
      ...Object.fromEntries(Object.keys(cells ?? {}).map((name) => [name, {
        self: { label: name, type: 'type', detail: 'cell above' }, children: columns[name],
      }])),
    }
    // Checks only the newest text: a check still under way when the text changes is dropped.
    let inflight: AbortController | null = null
    const check = linter(async (view): Promise<Diagnostic[]> => {
      inflight?.abort()
      const ctl = new AbortController()
      inflight = ctl
      const doc = view.state.doc
      const { wsId: ws, cellId: cell } = targetRef.current
      if (ws == null || !doc.toString().trim()) return []
      try {
        const problems = await api.checkQuery(ws, doc.toString(), cell, ctl.signal)
        return problems.map((p) => ({
          ...problemRange(doc, p), severity: p.kind === 'Warning' ? 'warning' : 'error', source: p.kind, message: p.message,
        }))
      } catch {
        // Stopped by newer text, or the server is away: no underline rather than a wrong one.
        return []
      }
    }, { delay: 500 })
    // No DuckDB dialect ships with CodeMirror; DuckDB follows PostgreSQL's syntax (double-quoted names).
    const dialect = PostgreSQL
    return [
      sql({ dialect, schema, upperCaseKeywords: true }),
      ...(checking ? [check] : []),
      dialect.language.data.of({ autocomplete: columnsInScope(columns) }),
      dialect.language.data.of({
        autocomplete: [
          // The workspace's macros first: its shared functions, with their parameters and note.
          ...(macros ?? []).map((m) => ({
            label: m.name,
            type: 'function',
            apply: `${m.name}(`,
            detail: m.signatures.map((s) => `(${s.params.join(', ')})`).join(' | '),
            info: m.description || undefined,
            boost: 1,
          })),
          ...DUCKDB_FUNCTIONS.map((f) => ({ label: f, type: 'function', apply: `${f}(` })),
        ],
      }),
      Prec.highest(
        // oxlint-disable-next-line react/refs -- read on key press, not during render
        keymap.of([{ key: 'Mod-Enter', run: () => { onRunRef.current?.(); return true } },
                   { key: 'Shift-Enter', run: () => { onRunRef.current?.(); return true } },
                   { key: 'Tab', run: (view) => acceptCompletion(view) || insertIndentAtCursor(view), shift: indentLess }]),
      ),
      EditorView.lineWrapping,
    ]
  }, [tables, cells, macros, checking])

  return (
    <CodeMirror
      value={value}
      onChange={onChange}
      onCreateEditor={(view) => { viewRef.current = view }}
      extensions={extensions}
      autoFocus={autoFocus}
      readOnly={readOnly}
      indentWithTab={false}
      theme={dark ? 'dark' : 'light'}
      basicSetup={{ lineNumbers: true, foldGutter: false, highlightActiveLine: false, highlightActiveLineGutter: false }}
      minHeight="64px"
      placeholder={`SELECT … — ${shortcut('↵')} to run`}
    />
  )
}
