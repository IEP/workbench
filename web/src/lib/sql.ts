// SQL built by the UI from clicks (table view sort/filter). Always shown to the user, never hidden.
import { isNumericType } from './query-runner'

/** Double-quotes an identifier: Excel imports have names like "April 1, 2020 Estimates Base". */
export const ident = (name: string) => '"' + name.replace(/"/g, '""') + '"'

export const literal = (v: string) => "'" + v.replace(/'/g, "''") + "'"

export type FilterOp = '=' | '!=' | '>' | '>=' | '<' | '<=' | 'contains' | 'is null' | 'is not null'
export type Filter = { column: string; op: FilterOp; value: string }
export type Sort = { column: string; desc: boolean } | null

/** A value typed by the user, as a literal of the column's type (numbers bare, everything else quoted). */
function valueFor(type: string, v: string) {
  return isNumericType(type) && /^-?\d+(\.\d+)?([eE][-+]?\d+)?$/.test(v.trim()) ? v.trim() : literal(v)
}

export function filterSql(f: Filter, type: string) {
  const c = ident(f.column)
  switch (f.op) {
    case 'is null':
      return `${c} IS NULL`
    case 'is not null':
      return `${c} IS NOT NULL`
    case 'contains':
      return `contains(lower(CAST(${c} AS VARCHAR)), lower(${literal(f.value)}))`
    default:
      return `${c} ${f.op} ${valueFor(type, f.value)}`
  }
}

/**
 * How to read a table: its name, or for a parameterized analysis (a table macro) a call with one
 * argument per parameter, in order: placeholders of the same names (values travel beside the SQL) or,
 * with {@code values}, literals.
 */
export function tableFrom(table: string, params: { name: string; type: string }[] = [], values?: Record<string, string>) {
  if (!params.length) return ident(table)
  const arg = (p: { name: string; type: string }) =>
    values ? (/^-?\d+(\.\d+)?$/.test(values[p.name] ?? '') ? values[p.name] : literal(values[p.name] ?? '')) : `{${p.name}:${p.type}}`
  return `${ident(table)}(${params.map(arg).join(', ')})`
}

export function tableSql(table: string, filters: { sql: string }[], sort: Sort, from = ident(table)) {
  let sql = `SELECT *\nFROM ${from}`
  if (filters.length) sql += `\nWHERE ${filters.map((f) => f.sql).join('\n  AND ')}`
  if (sort) sql += `\nORDER BY ${ident(sort.column)}${sort.desc ? ' DESC' : ''}`
  return sql
}

/** Same normalization as the server applies to analysis SQL (trailing semicolons and whitespace). */
export const normalizeSql = (sql: string) => sql.trim().replace(/[;\s]+$/, '')
