/**
 * Edits to a cube's YAML that change only the nodes they touch, so comments and layout in hand-written
 * YAML survive. Every edit is `(yaml, …) => yaml`: it parses the text, changes one thing and prints it
 * back. An edit that can't apply (the YAML doesn't parse, an index is out of range) returns the input.
 *
 * Members are addressed by their section and their index in that section's list, not by name: names can
 * repeat, be missing or be half-typed, and items the builder can't show keep their place.
 */
import { isMap, isNode, isScalar, isSeq, parseDocument, type Document, type Pair, type ParsedNode, type YAMLMap, type YAMLSeq } from 'yaml'

export type Section = 'joins' | 'dimensions' | 'measures' | 'segments' | 'pre_aggregations'
export const SECTIONS: Section[] = ['joins', 'dimensions', 'measures', 'segments', 'pre_aggregations']

/** The top-level keys in the order a cube is usually written: a new section goes where it belongs. */
const KEY_ORDER = ['name', 'title', 'description', 'sql_table', 'sql', ...SECTIONS]

/** Field values a member can have: strings, true (primary_key), numbers (refresh_every_minutes), lists of names. */
export type FieldValue = string | number | boolean | string[]
export type Fields = Record<string, FieldValue | undefined>

/** One item of a section, as the builder sees it. */
export type Item = {
  section: Section
  /** Its index in the section's list (which may hold items the builder can't show). */
  index: number
  /** False when the item isn't a map: shown, but only editable in YAML. */
  editable: boolean
  /** Its name, null when it has none (yet). */
  name: string | null
  fields: Fields
  /** 1-based lines the item spans in the YAML. */
  fromLine: number
  toLine: number
}

export type CubeDoc =
  | {
    ok: true; name: string; title: string; description: string; sqlTable: string | null; sql: string | null; items: Record<Section, Item[]>
    /** The panel block's measure names, when the cube is a panel (its entity, year and measures come from that block). */
    panel: string[] | null
  }
  | { ok: false; error: string }

type Doc = Document.Parsed<ParsedNode>

/**
 * How to print the document back so untouched lines stay as written: the source's indent, whether list
 * items are indented under their key, and whether flow collections are padded (`{ a: 1 }` or `{a: 1}`).
 * Long lines aren't folded.
 */
function printOptions(src: string) {
  const indent = /^[^\s#].*:[ \t]*\n( +)\S/m.exec(src)?.[1].length ?? 2
  const unindentedSeq = /^([ \t]*)[^\s#-][^\n]*:[ \t]*\n\1- /m.test(src)
  const flow = /(?:^|[:,-][ \t]+)[{[]([ \t]?)[^\s\]}]/m.exec(src)
  return { lineWidth: 0, indent, indentSeq: !unindentedSeq, flowCollectionPadding: flow ? flow[1] !== '' : true }
}

/** The document when it's one a cube can be: it parses, it's a map, and each section present is a list. */
function load(yaml: string): Doc | string {
  const doc = parseDocument(yaml)
  if (doc.errors.length) return doc.errors[0].message
  if (doc.contents == null) return 'The YAML is empty'
  if (!isMap(doc.contents)) return 'A cube is a map of keys (name, sql_table, dimensions…)'
  for (const s of SECTIONS) {
    const v = doc.get(s, true)
    if (v != null && !isSeq(v) && !(isScalar(v) && v.value == null)) return `${s} must be a list`
  }
  return doc
}

/** Applies fn to the parsed document; the input text back when it doesn't parse or fn changes nothing. */
function edit(yaml: string, fn: (doc: Doc) => boolean): string {
  const doc = load(yaml)
  if (typeof doc === 'string') return yaml
  return fn(doc) ? doc.toString(printOptions(yaml)) : yaml
}

/** The order fields are usually written in: a new field goes where it belongs among its siblings. */
const FIELD_ORDER = [
  'name', 'title', 'description', 'relationship', 'sql', 'type', 'primary_key', 'format',
  'measures', 'dimensions', 'time_dimension', 'granularity', 'refresh_every_minutes',
]

/** Sets key in map; a new key is placed by `order` (unknown keys go last). */
function setOrdered(doc: Doc, map: YAMLMap, key: string, value: unknown, order: string[]) {
  if (map.has(key)) {
    map.set(key, value)
    return
  }
  const rank = order.indexOf(key)
  const keyName = (p: Pair) => (isScalar(p.key) ? String(p.key.value) : String(p.key))
  const before = rank < 0 ? -1 : map.items.findIndex((p) => {
    const r = order.indexOf(keyName(p))
    return r > rank
  })
  const pair = doc.createPair(key, value) as Pair
  if (before < 0) map.items.push(pair)
  else map.items.splice(before, 0, pair)
}

/**
 * The comment above a list's first item belongs to the list in the parsed document; it moves (or goes)
 * with that item, so it doesn't end up above another.
 */
function detachLeadingComment(seq: YAMLSeq, index: number, node: unknown) {
  if (index !== 0 || !seq.commentBefore) return
  if (isNode(node)) node.commentBefore = [seq.commentBefore, node.commentBefore].filter(Boolean).join('\n')
  seq.commentBefore = undefined
}

const lineStarts = (text: string) => {
  const starts = [0]
  for (let i = 0; i < text.length; i++) if (text[i] === '\n') starts.push(i + 1)
  return starts
}
/** The 1-based line of an offset. */
function lineOf(starts: number[], offset: number) {
  let lo = 0
  let hi = starts.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (starts[mid] <= offset) lo = mid
    else hi = mid - 1
  }
  return lo + 1
}

const plain = (v: unknown): FieldValue | undefined => {
  if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') return v
  if (Array.isArray(v)) return v.map(String)
  return undefined
}

/** Reads a cube's YAML for the builder. */
export function readCube(yaml: string): CubeDoc {
  const doc = load(yaml)
  if (typeof doc === 'string') return { ok: false, error: doc }
  const starts = lineStarts(yaml)
  const str = (k: string) => {
    const v = doc.get(k)
    return typeof v === 'string' ? v : v == null ? '' : String(v)
  }
  const items = {} as Record<Section, Item[]>
  for (const s of SECTIONS) {
    const seq = doc.get(s, true)
    items[s] = !isSeq(seq) ? [] : seq.items.map((node, index): Item => {
      const range = (node as ParsedNode | null)?.range
      const fromLine = range ? lineOf(starts, range[0]) : 0
      // The end offset is exclusive (it can be the start of the next line).
      const toLine = range ? Math.max(fromLine, lineOf(starts, Math.max(range[0], range[2] - 1))) : 0
      if (!isMap(node)) return { section: s, index, editable: false, name: null, fields: {}, fromLine, toLine }
      const fields: Fields = {}
      for (const pair of node.items) {
        const key = isScalar(pair.key) ? String(pair.key.value) : String(pair.key)
        const value = pair.value
        fields[key] = plain(isScalar(value) ? value.value : isSeq(value) ? value.toJSON() : undefined)
      }
      const name = typeof fields.name === 'string' && fields.name ? fields.name : null
      return { section: s, index, editable: true, name, fields, fromLine, toLine }
    })
  }
  const sqlTable = doc.get('sql_table')
  const sql = doc.get('sql')
  const panelNode = doc.get('panel', true)
  const panelMeasures = isMap(panelNode) ? panelNode.get('measures', true) : null
  return {
    panel: doc.has('panel') ? (isMap(panelMeasures) ? panelMeasures.items.map((p) => String(isScalar(p.key) ? p.key.value : p.key)) : []) : null,
    ok: true, name: str('name'), title: str('title'), description: str('description'),
    sqlTable: typeof sqlTable === 'string' && sqlTable ? sqlTable : null,
    sql: typeof sql === 'string' && sql ? sql : null,
    items,
  }
}

/** The section's list, made (in its usual place) when missing, and turned into a block list when it's `[]` or empty. */
function sectionSeq(doc: Doc, section: Section): YAMLSeq {
  const root = doc.contents as unknown as YAMLMap
  const existing = doc.get(section, true)
  if (isSeq(existing)) {
    if (existing.flow && existing.items.length === 0) existing.flow = false
    return existing
  }
  const seq = doc.createNode([]) as YAMLSeq
  seq.flow = false
  const pairIndex = root.items.findIndex((p) => (isScalar(p.key) ? p.key.value : p.key) === section)
  if (pairIndex >= 0) {
    // `dimensions:` with no value.
    root.items[pairIndex].value = seq
    return seq
  }
  setOrdered(doc, root, section, seq, KEY_ORDER)
  return seq
}

/** A new item as a map, written like its siblings (`- { name: …, … }` unless they're block maps). */
function newItem(doc: Doc, seq: YAMLSeq, fields: Fields): YAMLMap {
  const clean = Object.fromEntries(Object.entries(fields).filter(([, v]) => v !== undefined && v !== '' && v !== false))
  const node = doc.createNode(clean) as YAMLMap
  const sibling = seq.items.find(isMap)
  node.flow = sibling ? sibling.flow === true : true
  for (const p of node.items) if (isSeq(p.value)) p.value.flow = true
  return node
}

const itemAt = (doc: Doc, section: Section, index: number) => {
  const seq = doc.get(section, true)
  if (!isSeq(seq) || index < 0 || index >= seq.items.length) return null
  return { seq, node: seq.items[index] }
}

/** Adds an item to the end of a section (or at `at`). */
export function addItem(yaml: string, section: Section, fields: Fields, at?: number): string {
  return edit(yaml, (doc) => {
    const seq = sectionSeq(doc, section)
    const node = newItem(doc, seq, fields)
    if (at == null || at >= seq.items.length) seq.items.push(node)
    else seq.items.splice(Math.max(0, at), 0, node)
    return true
  })
}

/** Removes the item at index. */
export function removeItem(yaml: string, section: Section, index: number): string {
  return edit(yaml, (doc) => {
    const found = itemAt(doc, section, index)
    if (!found) return false
    detachLeadingComment(found.seq, index, null)
    found.seq.items.splice(index, 1)
    return true
  })
}

/** Moves the item at `from` so it ends up at index `to` (the comments above it move with it). */
export function moveItem(yaml: string, section: Section, from: number, to: number): string {
  return edit(yaml, (doc) => {
    const found = itemAt(doc, section, from)
    const target = Math.max(0, Math.min(to, (found?.seq.items.length ?? 1) - 1))
    if (!found || target === from) return false
    detachLeadingComment(found.seq, from, found.node)
    const [node] = found.seq.items.splice(from, 1)
    found.seq.items.splice(target, 0, node)
    return true
  })
}

/**
 * Sets fields of the item at index: a value replaces the field's (keeping its quoting and comments when
 * it stays a scalar), and undefined, '' or false removes it. Lists (pre-aggregation members) are written `[a, b]`.
 */
export function updateItem(yaml: string, section: Section, index: number, patch: Fields): string {
  return edit(yaml, (doc) => {
    const found = itemAt(doc, section, index)
    if (!found || !isMap(found.node)) return false
    const map = found.node
    let changed = false
    for (const [key, value] of Object.entries(patch)) {
      if (value === undefined || value === '' || value === false) {
        if (map.has(key)) {
          map.delete(key)
          changed = true
        }
        continue
      }
      const prev = map.get(key, true)
      if (Array.isArray(value)) {
        if (isSeq(prev) && JSON.stringify(prev.toJSON()) === JSON.stringify(value)) continue
        const seq = doc.createNode(value) as YAMLSeq
        seq.flow = true
        setOrdered(doc, map, key, seq, FIELD_ORDER)
      } else {
        if (isScalar(prev) && prev.value === value) continue
        setOrdered(doc, map, key, value, FIELD_ORDER)
      }
      changed = true
    }
    return changed
  })
}

/** Sets (or, with '', removes) a top-level scalar: name, title, description. */
export function setTopLevel(yaml: string, key: 'name' | 'title' | 'description', value: string): string {
  return edit(yaml, (doc) => {
    const prev = doc.get(key, true)
    if (!value) {
      if (!doc.has(key)) return false
      doc.delete(key)
      return true
    }
    if (isScalar(prev) && prev.value === value) return false
    setOrdered(doc, doc.contents as unknown as YAMLMap, key, value, KEY_ORDER)
    return true
  })
}

// ---- the builder's verbs -----------------------------------------------------------------------------

/** Names taken by members: dimensions, measures and segments share one namespace. */
export function memberNames(cube: Extract<CubeDoc, { ok: true }>): Set<string> {
  const names = new Set<string>()
  for (const s of ['dimensions', 'measures', 'segments'] as const) for (const i of cube.items[s]) if (i.name) names.add(i.name)
  return names
}

/** base, or base_2, base_3… when it's taken. */
export function uniqueName(base: string, taken: Set<string>): string {
  let name = base
  for (let i = 2; taken.has(name); i++) name = `${base}_${i}`
  return name
}

export type MemberSection = 'dimensions' | 'measures' | 'segments'

/** Adds a dimension, measure or segment, renamed when its name is taken. Returns the new YAML and the name used. */
export function addMember(yaml: string, section: MemberSection, fields: Fields & { name: string }, at?: number) {
  const cube = readCube(yaml)
  if (!cube.ok) return { yaml, name: fields.name }
  const name = uniqueName(fields.name, memberNames(cube))
  return { yaml: addItem(yaml, section, { ...fields, name }, at), name }
}

export const removeMember = (yaml: string, section: MemberSection, index: number) => removeItem(yaml, section, index)
export const moveMember = (yaml: string, section: MemberSection, from: number, to: number) => moveItem(yaml, section, from, to)
export const updateMember = (yaml: string, section: MemberSection, index: number, patch: Fields) => updateItem(yaml, section, index, patch)

export type Relationship = 'many_to_one' | 'one_to_one'

/** Adds a join to another cube, unless it's already joined. */
export function addJoin(yaml: string, join: { name: string; relationship: Relationship; sql: string }, at?: number): string {
  const cube = readCube(yaml)
  if (!cube.ok || cube.items.joins.some((j) => j.name === join.name)) return yaml
  return addItem(yaml, 'joins', join, at)
}
export const removeJoin = (yaml: string, index: number) => removeItem(yaml, 'joins', index)

export type PreAggregationFields = {
  name: string
  measures: string[]
  dimensions: string[]
  time_dimension?: string
  granularity?: string
  refresh_every_minutes?: number
}

/** Adds a pre-aggregation (index null) or sets the fields of the one at index. Empty lists are written `[]`. */
export function setPreAggregation(yaml: string, index: number | null, p: PreAggregationFields): string {
  const fields: Fields = {
    name: p.name, measures: p.measures, dimensions: p.dimensions, time_dimension: p.time_dimension || undefined,
    granularity: p.time_dimension ? p.granularity || undefined : undefined, refresh_every_minutes: p.refresh_every_minutes || undefined,
  }
  return index == null ? addItem(yaml, 'pre_aggregations', fields) : updateItem(yaml, 'pre_aggregations', index, fields)
}
export const removePreAggregation = (yaml: string, index: number) => removeItem(yaml, 'pre_aggregations', index)

// ---- problems on items ------------------------------------------------------------------------------

/** The item a YAML line belongs to (the innermost, so a pre-aggregation line isn't a member's). */
export function itemAtLine(cube: Extract<CubeDoc, { ok: true }>, line: number): Item | null {
  if (line <= 0) return null
  for (const s of SECTIONS) for (const i of cube.items[s]) if (i.fromLine && line >= i.fromLine && line <= i.toLine) return i
  return null
}
