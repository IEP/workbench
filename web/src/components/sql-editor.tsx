import { useEffect, useMemo, useRef } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useIsDark } from '@/lib/theme'
import { macrosQuery } from '@/lib/queries'
import CodeMirror from '@uiw/react-codemirror'
import { sql, PostgreSQL } from '@codemirror/lang-sql'
import { keymap, EditorView } from '@codemirror/view'
import { Prec, type StateCommand } from '@codemirror/state'
import { indentLess, indentMore } from '@codemirror/commands'
import { acceptCompletion } from '@codemirror/autocomplete'
import { indentUnit } from '@codemirror/language'
import type { TableInfo } from '@/lib/api'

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

export function SqlEditor({ value, onChange, onRun, tables, cells, wsId, autoFocus, readOnly }: {
  value: string
  onChange: (v: string) => void
  onRun?: () => void
  tables?: TableInfo[]
  /** Notebook cells this one can read by name, with their result columns, completed like tables. */
  cells?: Record<string, string[]>
  /** The workspace whose macros complete as functions. */
  wsId?: number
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

  const extensions = useMemo(() => {
    const schema = { ...Object.fromEntries((tables ?? []).map((t) => [t.name, t.columns.map((c) => c.name)])), ...cells }
    // No DuckDB dialect ships with CodeMirror; DuckDB follows PostgreSQL's syntax (double-quoted names).
    const dialect = PostgreSQL
    return [
      sql({ dialect, schema, upperCaseKeywords: true }),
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
  }, [tables, cells, macros])

  return (
    <CodeMirror
      value={value}
      onChange={onChange}
      extensions={extensions}
      autoFocus={autoFocus}
      readOnly={readOnly}
      indentWithTab={false}
      theme={dark ? 'dark' : 'light'}
      basicSetup={{ lineNumbers: true, foldGutter: false, highlightActiveLine: false, highlightActiveLineGutter: false }}
      minHeight="64px"
      placeholder="SELECT … — ⌘↵ to run"
    />
  )
}
