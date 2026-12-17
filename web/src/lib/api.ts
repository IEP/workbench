// Typed facade over the Workbench Connect services. Components use these plain types (numbers, ISO
// strings, lowercase unions, null for unset); the mappers below convert at the boundary, so a proto
// change that the UI isn't ready for fails `tsc` here.

import { fromJson, toJson, type DescService, type JsonObject, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampDate, ValueSchema, type Timestamp, type Value } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError, createClient, type Client } from '@connectrpc/connect'
import { createConnectTransport } from '@connectrpc/connect-web'
import * as analysisPb from '@/gen/workbench/v1/analysis_pb'
import * as assistantPb from '@/gen/workbench/v1/assistant_pb'
import * as authPb from '@/gen/workbench/v1/auth_pb'
import * as catalogPb from '@/gen/workbench/v1/catalog_pb'
import * as commonPb from '@/gen/workbench/v1/common_pb'
import * as cubePb from '@/gen/workbench/v1/cube_pb'
import * as importPb from '@/gen/workbench/v1/import_pb'
import * as notebookPb from '@/gen/workbench/v1/notebook_pb'
import * as queryPb from '@/gen/workbench/v1/query_pb'
import * as workspacePb from '@/gen/workbench/v1/workspace_pb'

export type Role = 'owner' | 'editor' | 'viewer'
export type Workspace = { id: number; slug: string; name: string; role: Role }
export type Session = {
  mode: 'single' | 'multi'
  user: { id: number; username: string; admin: boolean }
  workspaces: Workspace[]
}
/** description is the column's note (a caveat, a unit, how it may be summed); '' when it has none. */
export type Column = { name: string; type: string; description: string }
export type TableKind = 'source' | 'analysis' | 'table' | 'view'
export type TableInfo = {
  name: string
  kind: TableKind
  engine: string
  rows: number | null
  columns: Column[]
  /** Set when it's a cube's pre-aggregation: that cube's name. */
  cube: string | null
  /** The table's note; '' when it has none. */
  description: string
}
export type Materialization = 'view' | 'table'
/** A workspace macro (CREATE MACRO): a shared function such as yoy(a, b). One signature per overload. */
export type Macro = {
  name: string
  signatures: { params: string[]; definition: string }[]
  /** The macro's note; '' when it has none. */
  description: string
  /** The analyses whose SQL calls it. */
  usedBy: string[]
  /** The notebooks with a SQL cell that calls it, by title. Cubes aren't searched. */
  notebooks: string[]
}
/** What a workspace takes on disk, by part, and the memory its database holds now (null: not open). */
export type WorkspaceUsage = {
  databaseBytes: number
  filesBytes: number
  tempBytes: number
  otherBytes: number
  totalBytes: number
  memoryBytes: number | null
  memoryLimitBytes: number
}
/** Certified: reviewed by an owner, safe to build on. Deprecated: kept for what reads it; building on it warns. */
export type AnalysisStatus = 'certified' | 'deprecated' | null
export type Analysis = {
  id: number
  name: string
  sql: string
  materialization: Materialization
  dependsOn: string[]
  external: string[]
  usedBy: string[]
  cellId: number | null
  notebookId: number | null
  createdAt: string
  updatedAt: string
  refreshedAt: string | null
  warnings: string[]
  /** Placeholder name → type: a parameterized analysis (a table macro), read as name(p1, p2, …) in order of first use. */
  params: Record<string, string>
  /** Set when it is a cube's pre-aggregation: it then changes only through the cube's YAML. */
  cube: string | null
  status: AnalysisStatus
  /** Why it has its status, or what to use instead. */
  statusNote: string | null
  /** The user who gave the status, when that account still exists. */
  statusBy: number | null
  statusAt: string | null
}
export type TableDetail = {
  name: string
  kind: TableKind
  engine: string
  rows: number | null
  bytes: number | null
  columns: Column[]
  source: Source | null
  analysis: {
    id: number
    materialization: Materialization
    sql: string
    refreshedAt: string | null
    params: Record<string, string>
    status: AnalysisStatus
    statusNote: string | null
  } | null
  dependsOn: string[]
  usedBy: string[]
  /** Set for refreshable tables (snapshot imports, table analyses). */
  schedule: RefreshSchedule | null
  /** Set when it's a cube's pre-aggregation: that cube's name (it changes only through the cube's YAML). */
  cube: string | null
  /** The table's note; '' when it has none. */
  description: string
}
export type RefreshSchedule = { everyMinutes: number | null; lastAttemptAt: string | null; lastError: string | null }
export type LineageNode = {
  id: string
  kind: TableKind | 'cube' | 'external' | 'missing'
  label: string
  detail: string | null
  broken: boolean
  rows: number | null
  /** Analyses only. */
  status: AnalysisStatus
}
export type Lineage = { nodes: LineageNode[]; edges: { from: string; to: string }[] }
export type Source = {
  id: number
  table: string
  kind: string
  origin: string | null
  format: string | null
  refreshable: boolean
  rowCount: number | null
  createdAt: string
  refreshedAt: string | null
}
export type CellKind = 'sql' | 'chart' | 'markdown' | 'ai' | 'cube'
export type ChartType = 'bar' | 'line' | 'area' | 'scatter' | 'pie' | 'combo' | 'histogram' | 'heatmap' | 'kpi'
/** Labels, when set, replace column names: axis titles, and value names (legend, tooltip, KPI caption) by y column. */
export type ChartLabels = { xLabel?: string; yLabel?: string; labels?: Record<string, string> }
/**
 * A date marked on a chart whose x axis is a date. An event is a dashed line with its label; a break is a solid
 * line where the data's definition changes, and lines don't join across it.
 */
export type ChartAnnotation = { x: string; label: string; kind?: 'event' | 'break' }
export type ChartConfig = { sourceCellId?: number; type?: ChartType; x?: string; y?: string[]; annotations?: ChartAnnotation[] } & ChartLabels
export type Cell = {
  id: number
  position: number
  kind: CellKind
  name: string | null
  content: string
  config: Record<string, unknown>
  analysisId: number | null
  updatedAt: string
}
export type Revision = {
  id: number
  cellId: number
  action: 'edit' | 'delete' | 'restore'
  kind: CellKind
  position: number
  name: string | null
  content: string
  config: Record<string, unknown>
  createdAt: string
  author: string | null
  cellExists: boolean
}
export type ColumnProfile = {
  name: string
  type: string
  nulls: number
  distinct: number
  min: string | null
  max: string | null
  quartiles: (number | null)[] | null
  top: { value: string; count: number }[] | null
}
export type TableProfile = { rows: number; sampled: boolean; columns: ColumnProfile[] }
export type NotebookSummary = {
  id: number
  title: string
  /** The folder it is in; null at the top level. */
  folderId: number | null
  createdAt: string
  updatedAt: string
  params: Record<string, string>
}
export type Notebook = NotebookSummary & { cells: Cell[] }
/** Folders nest; names are unique among siblings. */
export type Folder = {
  id: number
  name: string
  /** The folder it is in; null at the top level. */
  parentId: number | null
  createdAt: string
  updatedAt: string
}
/** Notebooks most recently changed first; every folder of the workspace, by name. */
export type NotebookList = { notebooks: NotebookSummary[]; folders: Folder[] }

export type ImportOptions = {
  sheet?: number | null
  range?: string | null
  headerRows?: number | null
  skipBlankRows?: boolean | null
  stopAfterBlankRows?: number | null
  skipHiddenRows?: boolean | null
  fillMerged?: boolean | null
  raw?: boolean | null
  includeRowNumber?: boolean | null
  excludeRows?: string | null
  excludeCells?: string | null
  skipRowsStartingWith?: string[] | null
  skipRepeatedHeaders?: boolean | null
  sectionRows?: boolean | null
  skipRows?: number | null
  hasHeader?: boolean | null
  delimiter?: string | null
  /** CSV/TSV, JSON lines and Excel: sample (default) | full | none. */
  typeDetection?: string | null
  /** Declared column types by name, in any form the server reads ("id int, joined date", SQL, JSON). */
  schema?: string | null
}
export type PreviewColumn = {
  key: string
  name: string
  /** The type the column is imported as: declared by the schema or the detection, else detectedType. */
  type: string
  detectedType: string
  nonEmpty: number | null
  nulls: number | null
  errors: number | null
  summary: string | null
  examples: string[]
}
export type SourceKind = 'file' | 'url' | 's3' | 'postgresql' | 'mysql'
export type ImportFormat = 'csv' | 'tsv' | 'jsonl' | 'parquet' | 'xlsx' | 'postgresql' | 'mysql'
export type ImportPreview = {
  draftId: string
  kind: SourceKind
  fileName: string
  format: ImportFormat
  sizeBytes: number
  options: ImportOptions
  sheets: { index: number; name: string; hidden: boolean }[]
  candidates: { range: string; headerRows: number; dataRows: number; notes: string[] }[]
  columns: PreviewColumn[]
  rows: (string | null)[][]
  sampledRows: number | null
  partial: boolean
  notes: string[]
  suggestedTable: string
  typeChoices: string[]
  error: string | null
}
export type Connection = {
  id: number
  name: string
  kind: 'postgresql' | 'mysql' | 's3'
  params: Record<string, string | number>
  createdAt: string
}
export type NewConnection = {
  name: string
  kind: Connection['kind']
  host?: string
  port?: number
  database?: string
  schema?: string
  user?: string
  password?: string
  endpoint?: string
  accessKeyId?: string
  secretAccessKey?: string
  region?: string
}
export type RemoteSpec = {
  kind: Exclude<SourceKind, 'file'>
  url?: string
  format?: string
  connectionId?: number
  schema?: string
  table?: string
}
export type TableRef = { schema: string; name: string; type: string | null }

export type ColumnChoice = { key: string; name?: string; type?: string; include?: boolean }
export type ImportResult = { source: Source; rows: number; warnings: string[] }

export type ApiToken = {
  id: number
  name: string
  scope: 'read' | 'write' | 'admin'
  workspaceId: number | null
  createdAt: string
  expiresAt: string | null
  lastUsedAt: string | null
}

export type Provider = 'anthropic' | 'openai' | 'openai_compatible' | 'gemini'
export type ProviderKey = {
  id: number
  provider: Provider
  label: string
  model: string
  baseUrl: string | null
  keyLast4: string
  createdAt: string
}
export type ProposedCell =
  | { kind: 'sql' | 'markdown'; content: string; title?: string }
  /** A cube query, as JSON (a cube cell's content). */
  | { kind: 'cube'; content: string; title?: string }
  /** A query plus a chart of its result; adding it adds both cells. */
  | { kind: 'chart'; content: string; title?: string; chart: { type: ChartType; x: string; y: string[] } & ChartLabels }
export type ToolUse = { name: string; input: unknown; ok?: boolean; summary?: string }
export type AssistantEntry =
  | { role: 'user'; text: string }
  | { role: 'assistant'; text: string; tools: ToolUse[]; proposals: ProposedCell[]; notices: string[] }
export type AssistantThread = { id: number; notebookId: number | null; messages: AssistantEntry[] }
export type AssistantEvent =
  | { type: 'text'; text: string }
  | { type: 'tool'; name: string; input: unknown }
  | { type: 'tool_result'; name: string; ok: boolean; summary: string }
  | { type: 'proposal'; cell: ProposedCell }
  | { type: 'notice'; text: string }
  | { type: 'error'; message: string }
  | { type: 'done' }

export type Member = { userId: number; username: string; displayName: string; role: Role }
export type AdminUser = { id: number; username: string; displayName: string; admin: boolean; disabled: boolean; createdAt: string }
export type AuthStatus = { mode: 'single' | 'multi'; authenticated: boolean; oidc: boolean }
export type QueryEstimate = { known: boolean; rows: number; large: boolean; tables: { table: string; rows: number }[]; note: string | null }

/** One message of a running query: a header, then row batches, then done or error. */
export type QueryEvent =
  | { type: 'header'; columns: string[]; types: string[] }
  | { type: 'rows'; rows: unknown[][] }
  /** `cachedAt`: the result was kept from an earlier run, started then (ms since the epoch). */
  | { type: 'done'; rows: number; truncated: boolean; cachedAt?: number }
  | { type: 'error'; message: string; code: string }

export type ExportFormat = 'csv' | 'tsv' | 'jsonl' | 'parquet'

// ---- cubes (the semantic layer) ----------------------------------------------

/** A dimension, measure or segment; `name` is cube.member. */
export type CubeMember = {
  name: string
  title: string
  description: string
  /** Dimensions: string, number, time or boolean. Measures: count, count_distinct, sum, avg, min, max or number. Segments: empty. */
  type: string
  format: string
  primaryKey: boolean
}
export type PreAggregation = {
  name: string
  /** The table analysis it is kept in (cube__name). */
  table: string
  measures: string[]
  dimensions: string[]
  timeDimension: string
  granularity: string
  /** Built from the current YAML: queries may be served from it. */
  ready: boolean
  refreshedAt: string | null
  refreshEveryMinutes: number | null
  refreshError: string | null
}
/** Line 0: the whole document. */
export type CubeProblem = { line: number; message: string }
export type Cube = {
  id: number
  name: string
  title: string
  description: string
  yaml: string
  dimensions: CubeMember[]
  measures: CubeMember[]
  segments: CubeMember[]
  joins: string[]
  preAggregations: PreAggregation[]
  dependsOn: string[]
  createdAt: string
  updatedAt: string
  /** Set when the stored YAML no longer validates. */
  problems: CubeProblem[]
  /** Its pre-aggregations are being built in the background (after a save or a first refresh). */
  building: boolean
  /** Why the last background build failed. */
  buildError: string | null
}
export type Granularity = 'hour' | 'day' | 'week' | 'month' | 'quarter' | 'year'
export type CubeOperator =
  | 'equals' | 'not_equals' | 'contains' | 'not_contains' | 'starts_with' | 'gt' | 'gte' | 'lt' | 'lte'
  | 'set' | 'not_set' | 'in_date_range' | 'before_date' | 'after_date'
/** A time dimension: grouped by a granularity, and/or limited to [from, to] (both included). */
export type CubeTimeDimension = { dimension: string; granularity?: Granularity; dateRange?: string[] }
export type CubeFilter = { member: string; operator: CubeOperator; values: string[] }
/** A selected member; a time dimension with a granularity is cube.member.granularity. */
export type CubeOrder = { member: string; desc: boolean }
/** A cube query. Members are cube.member. Its JSON form (snake_case) is what a cube cell keeps: see lib/cube.ts. */
export type CubeQuery = {
  measures: string[]
  dimensions: string[]
  timeDimensions: CubeTimeDimension[]
  filters: CubeFilter[]
  segments: string[]
  order: CubeOrder[]
  /** 0: none. */
  limit: number
}
export type CubeColumn = { key: string; title: string; type: string; format: string; kind: 'dimension' | 'time' | 'measure' }
export type CompiledCubeQuery = {
  sql: string
  /** Pass these with the SQL: filter values are bound, never in the SQL. */
  params: Record<string, string>
  columns: CubeColumn[]
  /** cube.name of the pre-aggregation serving it, if any. */
  preAggregation: string | null
  refreshedAt: string | null
  /** The query as JSON (for a cube cell). */
  json: string
}

// ---- errors ---------------------------------------------------------------

export class ApiError extends Error {
  status: number
  code?: string
  constructor(status: number, message: string, code?: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

/** For the plain HTTP endpoints (uploads): failures carry `{"error", "code"}`. */
export async function throwIfError(res: Response) {
  if (res.ok) return
  let message = res.statusText
  let code: string | undefined
  try {
    const body = await res.json()
    message = body.error ?? message
    code = body.code
  } catch {
    /* not JSON */
  }
  throw new ApiError(res.status, message, code)
}

/** HTTP-style status for each Connect code, so callers can tell a 401 or a 409 apart. */
const STATUS: Partial<Record<Code, number>> = {
  [Code.Canceled]: 499,
  [Code.InvalidArgument]: 400,
  [Code.FailedPrecondition]: 400,
  [Code.OutOfRange]: 400,
  [Code.Unauthenticated]: 401,
  [Code.PermissionDenied]: 403,
  [Code.NotFound]: 404,
  [Code.AlreadyExists]: 409,
  [Code.Aborted]: 409,
  [Code.ResourceExhausted]: 413,
  [Code.Unimplemented]: 501,
  [Code.Unavailable]: 503,
  [Code.DeadlineExceeded]: 504,
}

/** A session that ends mid-use (expired, signed out elsewhere) sends the user to sign in again. */
function onUnauthorized() {
  if (window.location.pathname === '/login') return
  const next = window.location.pathname + window.location.search
  window.location.assign(`/login?next=${encodeURIComponent(next)}`)
}

/** Every RPC failure reaches components as an ApiError; `redirect` sends a 401 to the sign-in page. */
function toApiError(e: unknown, redirect: boolean): unknown {
  if (!(e instanceof ConnectError)) return e
  const status = STATUS[e.code] ?? 500
  if (status === 401 && redirect) onUnauthorized()
  return new ApiError(status, e.rawMessage || Code[e.code], undefined)
}

async function call<T>(fn: () => Promise<T>, redirect = true): Promise<T> {
  try {
    return await fn()
  } catch (e) {
    throw toApiError(e, redirect)
  }
}

async function* stream<T>(messages: AsyncIterable<T>): AsyncGenerator<T> {
  try {
    for await (const m of messages) yield m
  } catch (e) {
    throw toApiError(e, true)
  }
}

function must<T>(v: T | undefined, what: string): T {
  if (v === undefined) throw new ApiError(500, `The server sent no ${what}`)
  return v
}

// ---- clients --------------------------------------------------------------

/**
 * This page's id, sent with every request: the changes it makes come back on its workspace watch
 * stream with it as their origin, so it can skip them (it already shows them). Not a secret.
 */
export const clientId: string =
  typeof crypto.randomUUID === 'function'
    ? crypto.randomUUID() // secure contexts only (https, localhost)
    : Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('')

const transport = createConnectTransport({
  baseUrl: window.location.origin,
  interceptors: [(next) => (req) => {
    req.header.set('Workbench-Client', clientId)
    return next(req)
  }],
})
const client = <S extends DescService>(s: S): Client<S> => createClient(s, transport)
const rpc = {
  auth: client(authPb.AuthService),
  session: client(authPb.SessionService),
  account: client(authPb.AccountService),
  admin: client(authPb.AdminService),
  workspace: client(workspacePb.WorkspaceService),
  catalog: client(catalogPb.CatalogService),
  imports: client(importPb.ImportService),
  connection: client(importPb.ConnectionService),
  analysis: client(analysisPb.AnalysisService),
  notebook: client(notebookPb.NotebookService),
  query: client(queryPb.QueryService),
  assistant: client(assistantPb.AssistantService),
  cube: client(cubePb.CubeService),
}

// ---- scalar conversions ---------------------------------------------------

const big = (n: number) => BigInt(n)
const optBig = (n: number | null | undefined) => (n == null ? undefined : BigInt(n))
const num = (b: bigint) => Number(b)
const optNum = (b: bigint | undefined): number | null => (b === undefined ? null : Number(b))
const opt = <T>(v: T | undefined): T | null => (v === undefined ? null : v)
const und = <T>(v: T | null | undefined): T | undefined => (v == null ? undefined : v)
const iso = (ts: Timestamp | undefined): string | null => (ts ? timestampDate(ts).toISOString() : null)
const isoReq = (ts: Timestamp | undefined): string => iso(ts) ?? ''

/** Narrows a proto string to one of the facade's literal values. */
function oneOf<T extends string>(values: readonly T[], v: string, fallback: T): T {
  return (values as readonly string[]).includes(v) ? (v as T) : fallback
}

/** A plain object as a Struct: undefined members are dropped (Struct has no "undefined"). */
const toStruct = (o: object): JsonObject => JSON.parse(JSON.stringify(o)) as JsonObject
const fromValue = (v: Value | undefined): unknown => (v ? toJson(ValueSchema, v) : null)

// ---- enums ----------------------------------------------------------------

// Full tables over every proto enum value, so a new enum member fails to compile until it is mapped.
const ROLES: Record<commonPb.Role, Role> = {
  [commonPb.Role.UNSPECIFIED]: 'viewer',
  [commonPb.Role.VIEWER]: 'viewer',
  [commonPb.Role.EDITOR]: 'editor',
  [commonPb.Role.OWNER]: 'owner',
}
const toRole = (r: commonPb.Role): Role => ROLES[r] ?? 'viewer'
const ROLE: Record<Role, commonPb.Role> = { owner: commonPb.Role.OWNER, editor: commonPb.Role.EDITOR, viewer: commonPb.Role.VIEWER }

const TABLE_KINDS: Record<commonPb.TableKind, TableKind> = {
  [commonPb.TableKind.UNSPECIFIED]: 'table',
  [commonPb.TableKind.SOURCE]: 'source',
  [commonPb.TableKind.ANALYSIS]: 'analysis',
  [commonPb.TableKind.TABLE]: 'table',
  [commonPb.TableKind.VIEW]: 'view',
}
const toTableKind = (k: commonPb.TableKind): TableKind => TABLE_KINDS[k] ?? 'table'

const CELL_KINDS: Record<commonPb.CellKind, CellKind> = {
  [commonPb.CellKind.UNSPECIFIED]: 'sql',
  [commonPb.CellKind.SQL]: 'sql',
  [commonPb.CellKind.CHART]: 'chart',
  [commonPb.CellKind.MARKDOWN]: 'markdown',
  [commonPb.CellKind.AI]: 'ai',
  [commonPb.CellKind.CUBE]: 'cube',
}
const toCellKind = (k: commonPb.CellKind): CellKind => CELL_KINDS[k] ?? 'sql'
const CELL_KIND: Record<CellKind, commonPb.CellKind> = {
  sql: commonPb.CellKind.SQL,
  chart: commonPb.CellKind.CHART,
  markdown: commonPb.CellKind.MARKDOWN,
  ai: commonPb.CellKind.AI,
  cube: commonPb.CellKind.CUBE,
}

const MATERIALIZATIONS: Record<commonPb.Materialization, Materialization> = {
  [commonPb.Materialization.UNSPECIFIED]: 'view',
  [commonPb.Materialization.VIEW]: 'view',
  [commonPb.Materialization.TABLE]: 'table',
}
const toMaterialization = (m: commonPb.Materialization): Materialization => MATERIALIZATIONS[m] ?? 'view'
const toAnalysisStatus = (s: commonPb.AnalysisStatus): AnalysisStatus =>
  s === commonPb.AnalysisStatus.CERTIFIED ? 'certified' : s === commonPb.AnalysisStatus.DEPRECATED ? 'deprecated' : null
const ANALYSIS_STATUS = {
  certified: commonPb.AnalysisStatus.CERTIFIED,
  deprecated: commonPb.AnalysisStatus.DEPRECATED,
} as const
const MATERIALIZATION: Record<Materialization, commonPb.Materialization> = {
  view: commonPb.Materialization.VIEW,
  table: commonPb.Materialization.TABLE,
}

const MODES = ['single', 'multi'] as const
const CHART_TYPES = ['bar', 'line', 'area', 'scatter', 'pie', 'combo', 'histogram', 'heatmap', 'kpi'] as const
const SCOPES = ['read', 'write', 'admin'] as const
const PROVIDERS = ['anthropic', 'openai', 'openai_compatible', 'gemini'] as const
const ACTIONS = ['edit', 'delete', 'restore'] as const
const SOURCE_KINDS = ['file', 'url', 's3', 'postgresql', 'mysql'] as const
const IMPORT_FORMATS = ['csv', 'tsv', 'jsonl', 'parquet', 'xlsx', 'postgresql', 'mysql'] as const
const CONNECTION_KINDS = ['postgresql', 'mysql', 's3'] as const
const LINEAGE_KINDS = ['source', 'analysis', 'table', 'view', 'cube', 'external', 'missing'] as const
const GRANULARITIES = ['hour', 'day', 'week', 'month', 'quarter', 'year'] as const
const CUBE_OPERATORS = [
  'equals', 'not_equals', 'contains', 'not_contains', 'starts_with', 'gt', 'gte', 'lt', 'lte', 'set', 'not_set',
  'in_date_range', 'before_date', 'after_date',
] as const
const CUBE_COLUMN_KINDS = ['dimension', 'time', 'measure'] as const

// ---- message mappers ------------------------------------------------------

const toWorkspace = (w: commonPb.Workspace): Workspace => ({
  id: num(w.id),
  slug: w.slug,
  name: w.name,
  role: toRole(w.role),
})

function toSession(s: authPb.GetSessionResponse): Session {
  const user = must(s.user, 'user')
  return {
    mode: oneOf(MODES, s.mode, 'multi'),
    user: { id: num(user.id), username: user.username, admin: user.admin },
    workspaces: s.workspaces.map(toWorkspace),
  }
}

const toAuthStatus = (s: authPb.GetAuthStatusResponse): AuthStatus => ({
  mode: oneOf(MODES, s.mode, 'multi'),
  authenticated: s.authenticated,
  oidc: s.oidc,
})

const toColumn = (c: commonPb.Column): Column => ({ name: c.name, type: c.type, description: c.description })

const toTableInfo = (t: commonPb.TableInfo): TableInfo => ({
  name: t.name,
  kind: toTableKind(t.kind),
  engine: t.engine,
  rows: optNum(t.rows),
  columns: t.columns.map(toColumn),
  cube: opt(t.cube),
  description: t.description,
})

const toSource = (s: commonPb.Source): Source => ({
  id: num(s.id),
  table: s.table,
  kind: s.kind,
  origin: opt(s.origin),
  format: opt(s.format),
  refreshable: s.refreshable,
  rowCount: optNum(s.rowCount),
  createdAt: isoReq(s.createdAt),
  refreshedAt: iso(s.refreshedAt),
})

const toAnalysis = (a: analysisPb.Analysis): Analysis => ({
  id: num(a.id),
  name: a.name,
  sql: a.sql,
  materialization: toMaterialization(a.materialization),
  dependsOn: a.dependsOn,
  external: a.external,
  usedBy: a.usedBy,
  cellId: optNum(a.cellId),
  notebookId: optNum(a.notebookId),
  createdAt: isoReq(a.createdAt),
  updatedAt: isoReq(a.updatedAt),
  refreshedAt: iso(a.refreshedAt),
  warnings: a.warnings,
  params: { ...a.params },
  cube: opt(a.cube),
  status: toAnalysisStatus(a.status),
  statusNote: opt(a.statusNote),
  statusBy: optNum(a.statusBy),
  statusAt: iso(a.statusAt),
})

const toSchedule = (s: catalogPb.RefreshSchedule): RefreshSchedule => ({
  everyMinutes: opt(s.everyMinutes),
  lastAttemptAt: iso(s.lastAttemptAt),
  lastError: opt(s.lastError),
})

const toTableDetail = (t: catalogPb.TableDetail): TableDetail => ({
  cube: opt(t.cube),
  description: t.description,
  name: t.name,
  kind: toTableKind(t.kind),
  engine: t.engine,
  rows: optNum(t.rows),
  bytes: optNum(t.bytes),
  columns: t.columns.map(toColumn),
  source: t.source ? toSource(t.source) : null,
  analysis: t.analysis
    ? {
        id: num(t.analysis.id),
        materialization: toMaterialization(t.analysis.materialization),
        sql: t.analysis.sql,
        refreshedAt: iso(t.analysis.refreshedAt),
        params: { ...t.analysis.params },
        status: toAnalysisStatus(t.analysis.status),
        statusNote: opt(t.analysis.statusNote),
      }
    : null,
  dependsOn: t.dependsOn,
  usedBy: t.usedBy,
  schedule: t.schedule ? toSchedule(t.schedule) : null,
})

const toColumnProfile = (c: catalogPb.ColumnProfile): ColumnProfile => ({
  name: c.name,
  type: c.type,
  nulls: num(c.nulls),
  distinct: num(c.distinct),
  min: opt(c.min),
  max: opt(c.max),
  quartiles: c.hasQuartiles ? c.quartiles.map((q) => (Number.isNaN(q) ? null : q)) : null,
  top: c.hasTop ? c.top.map((t) => ({ value: t.value, count: num(t.count) })) : null,
})

const toMacro = (m: catalogPb.Macro): Macro => ({
  name: m.name,
  signatures: m.signatures.map((s) => ({ params: s.params, definition: s.definition })),
  description: m.description,
  usedBy: m.usedBy,
  notebooks: m.notebooks,
})

const toLineage = (l: catalogPb.GetLineageResponse): Lineage => ({
  nodes: l.nodes.map((n): LineageNode => ({
    id: n.id,
    kind: oneOf(LINEAGE_KINDS, n.kind, 'table'),
    label: n.label,
    detail: opt(n.detail),
    broken: n.broken,
    rows: optNum(n.rows),
    status: toAnalysisStatus(n.status),
  })),
  edges: l.edges.map((e) => ({ from: e.from, to: e.to })),
})

const toCell = (c: commonPb.Cell): Cell => ({
  id: num(c.id),
  position: c.position,
  kind: toCellKind(c.kind),
  name: opt(c.name),
  content: c.content,
  config: c.config ?? {},
  analysisId: optNum(c.analysisId),
  updatedAt: isoReq(c.updatedAt),
})

const toRevision = (r: notebookPb.Revision): Revision => ({
  id: num(r.id),
  cellId: num(r.cellId),
  action: oneOf(ACTIONS, r.action, 'edit'),
  kind: toCellKind(r.kind),
  position: r.position,
  name: opt(r.name),
  content: r.content,
  config: r.config ?? {},
  createdAt: isoReq(r.createdAt),
  author: opt(r.author),
  cellExists: r.cellExists,
})

const toNotebookSummary = (n: notebookPb.Notebook): NotebookSummary => ({
  id: num(n.id),
  title: n.title,
  folderId: optNum(n.folderId),
  createdAt: isoReq(n.createdAt),
  updatedAt: isoReq(n.updatedAt),
  params: { ...n.params },
})

const toFolder = (f: notebookPb.Folder): Folder => ({
  id: num(f.id),
  name: f.name,
  parentId: optNum(f.parentId),
  createdAt: isoReq(f.createdAt),
  updatedAt: isoReq(f.updatedAt),
})

const toImportOptions = (o: importPb.ImportOptions | undefined): ImportOptions => ({
  sheet: opt(o?.sheet),
  range: opt(o?.range),
  headerRows: opt(o?.headerRows),
  skipBlankRows: opt(o?.skipBlankRows),
  stopAfterBlankRows: opt(o?.stopAfterBlankRows),
  skipHiddenRows: opt(o?.skipHiddenRows),
  fillMerged: opt(o?.fillMerged),
  raw: opt(o?.raw),
  includeRowNumber: opt(o?.includeRowNumber),
  excludeRows: opt(o?.excludeRows),
  excludeCells: opt(o?.excludeCells),
  skipRowsStartingWith: o?.hasSkipRowsStartingWith ? o.skipRowsStartingWith : null,
  skipRepeatedHeaders: opt(o?.skipRepeatedHeaders),
  sectionRows: opt(o?.sectionRows),
  skipRows: opt(o?.skipRows),
  hasHeader: opt(o?.hasHeader),
  delimiter: opt(o?.delimiter),
  typeDetection: opt(o?.typeDetection),
  schema: opt(o?.schema),
})

const fromImportOptions = (o: ImportOptions): MessageInitShape<typeof importPb.ImportOptionsSchema> => ({
  sheet: und(o.sheet),
  range: und(o.range),
  headerRows: und(o.headerRows),
  skipBlankRows: und(o.skipBlankRows),
  stopAfterBlankRows: und(o.stopAfterBlankRows),
  skipHiddenRows: und(o.skipHiddenRows),
  fillMerged: und(o.fillMerged),
  raw: und(o.raw),
  includeRowNumber: und(o.includeRowNumber),
  excludeRows: und(o.excludeRows),
  excludeCells: und(o.excludeCells),
  skipRowsStartingWith: o.skipRowsStartingWith ?? [],
  hasSkipRowsStartingWith: o.skipRowsStartingWith != null,
  skipRepeatedHeaders: und(o.skipRepeatedHeaders),
  sectionRows: und(o.sectionRows),
  skipRows: und(o.skipRows),
  hasHeader: und(o.hasHeader),
  delimiter: und(o.delimiter),
  typeDetection: und(o.typeDetection),
  schema: und(o.schema),
})

const toPreviewColumn = (c: importPb.PreviewColumn): PreviewColumn => ({
  key: c.key,
  name: c.name,
  type: c.type,
  detectedType: c.detectedType || c.type,
  nonEmpty: optNum(c.nonEmpty),
  nulls: optNum(c.nulls),
  errors: optNum(c.errors),
  summary: opt(c.summary),
  examples: c.examples,
})

const toImportPreview = (p: importPb.ImportPreview): ImportPreview => ({
  draftId: p.draftId,
  kind: oneOf(SOURCE_KINDS, p.kind, 'file'),
  fileName: p.fileName,
  format: oneOf(IMPORT_FORMATS, p.format, 'csv'),
  sizeBytes: num(p.sizeBytes),
  options: toImportOptions(p.options),
  sheets: p.sheets.map((s) => ({ index: s.index, name: s.name, hidden: s.hidden })),
  candidates: p.candidates.map((c) => ({ range: c.range, headerRows: c.headerRows, dataRows: c.dataRows, notes: c.notes })),
  columns: p.columns.map(toPreviewColumn),
  rows: p.rows.map((r) => r.cells.map((c) => opt(c.value))),
  sampledRows: optNum(p.sampledRows),
  partial: p.partial,
  notes: p.notes,
  suggestedTable: p.suggestedTable,
  typeChoices: p.typeChoices,
  error: opt(p.error),
})

const toImportResult = (r: { source?: commonPb.Source; rows: bigint; warnings: string[] }): ImportResult => ({
  source: toSource(must(r.source, 'source')),
  rows: num(r.rows),
  warnings: r.warnings,
})

const toConnection = (c: importPb.Connection): Connection => ({
  id: num(c.id),
  name: c.name,
  kind: oneOf(CONNECTION_KINDS, c.kind, 'postgresql'),
  params: { ...c.params },
  createdAt: isoReq(c.createdAt),
})

const toTableRef = (t: importPb.TableRef): TableRef => ({ schema: t.schema, name: t.name, type: opt(t.type) })

const toToken = (t: authPb.ApiToken): ApiToken => ({
  id: num(t.id),
  name: t.name,
  scope: oneOf(SCOPES, t.scope, 'read'),
  workspaceId: optNum(t.workspaceId),
  createdAt: isoReq(t.createdAt),
  expiresAt: iso(t.expiresAt),
  lastUsedAt: iso(t.lastUsedAt),
})

const toProviderKey = (k: authPb.ProviderKey): ProviderKey => ({
  id: num(k.id),
  provider: oneOf(PROVIDERS, k.provider, 'anthropic'),
  label: k.label,
  model: k.model,
  baseUrl: opt(k.baseUrl),
  keyLast4: k.keyLast4,
  createdAt: isoReq(k.createdAt),
})

const toMember = (m: workspacePb.Member): Member => ({
  userId: num(m.userId),
  username: m.username,
  displayName: m.displayName,
  role: toRole(m.role),
})

const toAdminUser = (u: authPb.AdminUser): AdminUser => ({
  id: num(u.id),
  username: u.username,
  displayName: u.displayName,
  admin: u.admin,
  disabled: u.disabled,
  createdAt: isoReq(u.createdAt),
})

function toProposedCell(p: assistantPb.ProposedCell): ProposedCell {
  const title = p.title
  if (p.kind === 'chart' && p.chart) {
    return {
      kind: 'chart',
      content: p.content,
      title,
      chart: {
        type: oneOf(CHART_TYPES, p.chart.type, 'bar'),
        x: p.chart.x,
        y: p.chart.y,
        ...(p.chart.xLabel && { xLabel: p.chart.xLabel }),
        ...(p.chart.yLabel && { yLabel: p.chart.yLabel }),
        ...(Object.keys(p.chart.labels).length && { labels: p.chart.labels }),
      },
    }
  }
  if (p.kind === 'cube') return { kind: 'cube', content: p.content, title }
  return { kind: p.kind === 'markdown' ? 'markdown' : 'sql', content: p.content, title }
}

const toToolUse = (t: assistantPb.ToolUse): ToolUse => ({
  name: t.name,
  input: fromValue(t.input),
  ok: t.ok,
  summary: t.summary,
})

const toAssistantEntry = (e: assistantPb.AssistantEntry): AssistantEntry =>
  e.role === 'user'
    ? { role: 'user', text: e.text }
    : { role: 'assistant', text: e.text, tools: e.tools.map(toToolUse), proposals: e.proposals.map(toProposedCell), notices: e.notices }

const toThread = (t: assistantPb.Thread): AssistantThread => ({
  id: num(t.id),
  notebookId: optNum(t.notebookId),
  messages: t.messages.map(toAssistantEntry),
})

function toAssistantEvent(e: assistantPb.AskResponse['event']): AssistantEvent | null {
  switch (e.case) {
    case 'text': return { type: 'text', text: e.value }
    case 'tool': return { type: 'tool', name: e.value.name, input: fromValue(e.value.input) }
    case 'toolResult': return { type: 'tool_result', name: e.value.name, ok: e.value.ok, summary: e.value.summary }
    case 'proposal': return { type: 'proposal', cell: toProposedCell(e.value) }
    case 'notice': return { type: 'notice', text: e.value }
    case 'error': return { type: 'error', message: e.value }
    case 'done': return { type: 'done' }
    case undefined: return null
    default: return e satisfies never
  }
}

function toQueryEvent(e: queryPb.RunQueryResponse['event']): QueryEvent | null {
  switch (e.case) {
    case 'header': return { type: 'header', columns: e.value.columns, types: e.value.types }
    case 'rows': return { type: 'rows', rows: e.value.jsonRows.map((r) => JSON.parse(r) as unknown[]) }
    case 'done': return { type: 'done', rows: num(e.value.rows), truncated: e.value.truncated, cachedAt: e.value.cachedAt && timestampDate(e.value.cachedAt).getTime() }
    case 'error': return { type: 'error', message: e.value.message, code: e.value.code }
    case undefined: return null
    default: return e satisfies never
  }
}

const toCubeMember = (m: cubePb.CubeMember): CubeMember => ({
  name: m.name,
  title: m.title,
  description: m.description,
  type: m.type,
  format: m.format,
  primaryKey: m.primaryKey,
})

const toPreAggregation = (p: cubePb.PreAggregation): PreAggregation => ({
  name: p.name,
  table: p.table,
  measures: p.measures,
  dimensions: p.dimensions,
  timeDimension: p.timeDimension,
  granularity: p.granularity,
  ready: p.ready,
  refreshedAt: iso(p.refreshedAt),
  refreshEveryMinutes: opt(p.refreshEveryMinutes),
  refreshError: opt(p.refreshError),
})

const toCubeProblem = (p: cubePb.CubeProblem): CubeProblem => ({ line: p.line, message: p.message })

const toCube = (c: cubePb.Cube): Cube => ({
  id: num(c.id),
  name: c.name,
  title: c.title,
  description: c.description,
  yaml: c.yaml,
  dimensions: c.dimensions.map(toCubeMember),
  measures: c.measures.map(toCubeMember),
  segments: c.segments.map(toCubeMember),
  joins: c.joins,
  preAggregations: c.preAggregations.map(toPreAggregation),
  dependsOn: c.dependsOn,
  createdAt: isoReq(c.createdAt),
  updatedAt: isoReq(c.updatedAt),
  problems: c.problems.map(toCubeProblem),
  building: c.building,
  buildError: opt(c.buildError),
})

const fromCubeQuery = (q: CubeQuery): MessageInitShape<typeof cubePb.CubeQuerySchema> => ({
  measures: q.measures,
  dimensions: q.dimensions,
  timeDimensions: q.timeDimensions.map((t) => ({ dimension: t.dimension, granularity: t.granularity ?? '', dateRange: t.dateRange ?? [] })),
  filters: q.filters.map((f) => ({ member: f.member, operator: f.operator, values: f.values })),
  segments: q.segments,
  order: q.order.map((o) => ({ member: o.member, desc: o.desc })),
  limit: big(q.limit),
})

const toCompiled = (r: cubePb.CompileCubeQueryResponse): CompiledCubeQuery => ({
  sql: r.sql,
  params: { ...r.params },
  columns: r.columns.map((c) => ({ key: c.key, title: c.title, type: c.type, format: c.format, kind: oneOf(CUBE_COLUMN_KINDS, c.kind, 'dimension') })),
  preAggregation: opt(r.preAggregation),
  refreshedAt: iso(r.refreshedAt),
  json: r.json,
})

export const isGranularity = (g: string): g is Granularity => (GRANULARITIES as readonly string[]).includes(g)
export const isCubeOperator = (o: string): o is CubeOperator => (CUBE_OPERATORS as readonly string[]).includes(o)

const toEstimate = (e: queryPb.EstimateQueryResponse): QueryEstimate => ({
  known: e.known,
  rows: num(e.rows),
  large: e.large,
  tables: e.tables.map((t) => ({ table: t.table, rows: num(t.rows) })),
  note: opt(e.note),
})

// ---- streams and plain HTTP -------------------------------------------------

/**
 * Runs SQL and yields its result as it streams in. Aborting `signal` stops the query. A cell's run
 * (`cellId`) is kept by the server; `cachedOnly` runs nothing and yields that kept result, if the data
 * hasn't changed since, or fails with status 404.
 */
export async function* queryEvents(
  wsId: number,
  req: { sql: string; limit: number; queryId: string; cellId?: number; params?: Record<string, string>; cachedOnly?: boolean },
  signal: AbortSignal,
): AsyncGenerator<QueryEvent> {
  const messages = rpc.query.runQuery(
    {
      workspaceId: big(wsId), sql: req.sql, limit: big(req.limit), queryId: req.queryId, cellId: optBig(req.cellId),
      params: req.params ?? {}, cachedOnly: req.cachedOnly ?? false,
    },
    { signal },
  )
  for await (const m of stream(messages)) {
    const e = toQueryEvent(m.event)
    if (e) yield e
  }
}

export type WorkspaceTopic = 'all' | 'data' | 'catalog' | 'notebooks' | 'cubes' | 'connections' | 'workspace' | 'assistant' | 'results'
/** What the workspace watch stream says: alive, or something changed (never the data itself). */
export type WorkspaceEvent =
  | { kind: 'heartbeat' }
  | { kind: 'change'; topics: WorkspaceTopic[]; notebookId: number | null; cellId: number | null; origin: string }

const TOPICS: Record<workspacePb.WorkspaceTopic, WorkspaceTopic> = {
  [workspacePb.WorkspaceTopic.UNSPECIFIED]: 'all',
  [workspacePb.WorkspaceTopic.ALL]: 'all',
  [workspacePb.WorkspaceTopic.DATA]: 'data',
  [workspacePb.WorkspaceTopic.CATALOG]: 'catalog',
  [workspacePb.WorkspaceTopic.NOTEBOOKS]: 'notebooks',
  [workspacePb.WorkspaceTopic.CUBES]: 'cubes',
  [workspacePb.WorkspaceTopic.CONNECTIONS]: 'connections',
  [workspacePb.WorkspaceTopic.WORKSPACE]: 'workspace',
  [workspacePb.WorkspaceTopic.ASSISTANT]: 'assistant',
  [workspacePb.WorkspaceTopic.RESULTS]: 'results',
}

/** Streams what changes in the workspace until `signal` aborts or the server ends it. */
export async function* watchWorkspace(wsId: number, signal: AbortSignal): AsyncGenerator<WorkspaceEvent> {
  // No timeout: the stream is meant to stay open; heartbeats show it's alive.
  const messages = rpc.workspace.watchWorkspace({ workspaceId: big(wsId) }, { signal, timeoutMs: 0 })
  for await (const m of stream(messages)) {
    if (m.event.case === 'heartbeat') yield { kind: 'heartbeat' }
    else if (m.event.case === 'change') {
      const c = m.event.value
      yield { kind: 'change', topics: c.topics.map((t) => TOPICS[t] ?? 'all'), notebookId: optNum(c.notebookId), cellId: optNum(c.cellId), origin: c.origin }
    }
  }
}

/**
 * Runs the SQL for its whole result as a file and saves it. The server finishes the query before
 * sending, and the file is only saved once the stream ends cleanly, so an error never leaves a
 * truncated download.
 */
export async function downloadExport(wsId: number, sql: string, format: ExportFormat, filename: string, params?: Record<string, string>) {
  let name = `result.${format}`
  let type = 'application/octet-stream'
  const chunks: Uint8Array<ArrayBuffer>[] = []
  const messages = rpc.query.exportQuery({ workspaceId: big(wsId), sql, format, filename, params: params ?? {} })
  for await (const m of stream(messages)) {
    if (m.event.case === 'header') {
      name = m.event.value.filename || name
      type = m.event.value.contentType || type
    } else if (m.event.case === 'chunk') {
      chunks.push(m.event.value as Uint8Array<ArrayBuffer>)
    }
  }
  const url = URL.createObjectURL(new Blob(chunks, { type }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}

/** Streams the assistant's reply, one event per message. */
export async function askAssistant(
  wsId: number,
  body: { keyId: number; message: string; notebookId?: number },
  onEvent: (e: AssistantEvent) => void,
  signal: AbortSignal,
) {
  const messages = rpc.assistant.ask(
    { workspaceId: big(wsId), keyId: big(body.keyId), message: body.message, notebookId: optBig(body.notebookId) },
    { signal },
  )
  for await (const m of stream(messages)) {
    const e = toAssistantEvent(m.event)
    if (e) onEvent(e)
  }
}

/** Uploads a file as an import draft (a plain multipart POST; the answer is an ImportPreview in JSON). */
async function uploadFile(wsId: number, file: File): Promise<ImportPreview> {
  const form = new FormData()
  form.append('file', file)
  const res = await fetch(`/api/workspaces/${wsId}/uploads`, { method: 'POST', body: form })
  if (res.status === 401) onUnauthorized()
  await throwIfError(res)
  return toImportPreview(fromJson(importPb.ImportPreviewSchema, await res.json(), { ignoreUnknownFields: true }))
}

// ---- the facade -------------------------------------------------------------

const W = (wsId: number) => ({ workspaceId: big(wsId) })

export const api = {
  // Signing in and out must never bounce to the sign-in page, nor must a wrong current password.
  authStatus: () => call(async () => toAuthStatus(await rpc.auth.getAuthStatus({})), false),
  login: (username: string, password: string) => call(async () => void (await rpc.auth.login({ username, password })), false),
  logout: () => call(async () => void (await rpc.auth.logout({})), false),
  changePassword: (currentPassword: string, newPassword: string) =>
    call(async () => void (await rpc.account.changePassword({ currentPassword, newPassword })), false),

  tokens: () => call(async () => (await rpc.account.listTokens({})).tokens.map(toToken)),
  createToken: (t: { name: string; scope: ApiToken['scope']; workspaceId?: number; expiresInDays?: number }) =>
    call(async () => {
      const r = await rpc.account.createToken({ name: t.name, scope: t.scope, workspaceId: optBig(t.workspaceId), expiresInDays: t.expiresInDays })
      return { info: toToken(must(r.info, 'token')), token: r.token }
    }),
  revokeToken: (id: number) => call(async () => void (await rpc.account.revokeToken({ id: big(id) }))),

  llmKeys: () => call(async () => (await rpc.account.listProviderKeys({})).keys.map(toProviderKey)),
  addLlmKey: (k: { provider: Provider; label?: string; model?: string; baseUrl?: string; apiKey: string }) =>
    call(async () => {
      const r = await rpc.account.addProviderKey({ provider: k.provider, label: k.label, model: k.model, baseUrl: k.baseUrl, apiKey: k.apiKey })
      return toProviderKey(must(r.key, 'key'))
    }),
  deleteLlmKey: (id: number) => call(async () => void (await rpc.account.deleteProviderKey({ id: big(id) }))),
  assistantThread: (wsId: number, notebookId?: number) =>
    call(async (): Promise<AssistantThread> => {
      const { thread } = await rpc.assistant.getThread({ ...W(wsId), notebookId: optBig(notebookId) })
      return thread ? toThread(thread) : { id: 0, notebookId: notebookId ?? null, messages: [] }
    }),
  resetAssistant: (wsId: number, notebookId?: number) =>
    call(async () => void (await rpc.assistant.resetThread({ ...W(wsId), notebookId: optBig(notebookId) }))),

  adminUsers: () => call(async () => (await rpc.admin.listUsers({})).users.map(toAdminUser)),
  createUser: (u: { username: string; displayName?: string; password: string; admin: boolean }) =>
    call(async () => {
      const r = await rpc.admin.createUser({ username: u.username, displayName: u.displayName, password: u.password, admin: u.admin })
      return toAdminUser(must(r.user, 'user'))
    }),
  updateUser: (id: number, p: { displayName?: string; admin?: boolean; disabled?: boolean; password?: string }) =>
    call(async () => {
      const r = await rpc.admin.updateUser({ id: big(id), displayName: p.displayName, admin: p.admin, disabled: p.disabled, password: p.password })
      return toAdminUser(must(r.user, 'user'))
    }),
  deleteUser: (id: number) => call(async () => void (await rpc.admin.deleteUser({ id: big(id) }))),

  createWorkspace: (name: string) => call(async () => toWorkspace(must((await rpc.workspace.createWorkspace({ name })).workspace, 'workspace'))),
  renameWorkspace: (wsId: number, name: string) =>
    call(async () => toWorkspace(must((await rpc.workspace.renameWorkspace({ ...W(wsId), name })).workspace, 'workspace'))),
  deleteWorkspace: (wsId: number) => call(async () => void (await rpc.workspace.deleteWorkspace(W(wsId)))),
  workspaceUsage: (wsId: number) =>
    call(async (): Promise<WorkspaceUsage> => {
      const u = await rpc.workspace.getWorkspaceUsage(W(wsId))
      return {
        databaseBytes: num(u.databaseBytes),
        filesBytes: num(u.filesBytes),
        tempBytes: num(u.tempBytes),
        otherBytes: num(u.otherBytes),
        totalBytes: num(u.totalBytes),
        memoryBytes: optNum(u.memoryBytes),
        memoryLimitBytes: num(u.memoryLimitBytes),
      }
    }),
  members: (wsId: number) => call(async () => (await rpc.workspace.listMembers(W(wsId))).members.map(toMember)),
  addMember: (wsId: number, username: string, role: Role) =>
    call(async () => toMember(must((await rpc.workspace.addMember({ ...W(wsId), username, role: ROLE[role] })).member, 'member'))),
  setMemberRole: (wsId: number, userId: number, role: Role) =>
    call(async () => toMember(must((await rpc.workspace.setMemberRole({ ...W(wsId), userId: big(userId), role: ROLE[role] })).member, 'member'))),
  removeMember: (wsId: number, userId: number) => call(async () => void (await rpc.workspace.removeMember({ ...W(wsId), userId: big(userId) }))),

  // A 401 here means "not signed in", which the caller handles (see requireSession).
  session: () => call(async () => toSession(await rpc.session.getSession({})), false),

  tables: (wsId: number) => call(async () => (await rpc.workspace.listTables(W(wsId))).tables.map(toTableInfo)),
  sources: (wsId: number) => call(async () => (await rpc.catalog.listSources(W(wsId))).sources.map(toSource)),
  paste: (wsId: number, table: string, format: string, data: string, replace = false) =>
    call(async () => toImportResult(await rpc.imports.pasteImport({ ...W(wsId), table, format, data, replace })).source),

  createImport: (wsId: number, file: File) => uploadFile(wsId, file),
  previewImport: (wsId: number, id: string, options: ImportOptions) =>
    call(async () => toImportPreview(must((await rpc.imports.previewImport({ ...W(wsId), draftId: id, options: fromImportOptions(options) })).preview, 'preview'))),
  commitImport: (wsId: number, id: string, table: string, options: ImportOptions, columns: ColumnChoice[], replace = false) =>
    call(async () => {
      const r = await rpc.imports.commitImport({
        ...W(wsId),
        draftId: id,
        table,
        options: fromImportOptions(options),
        columns: columns.map((c) => ({ key: c.key, name: c.name, type: c.type, include: c.include })),
        replace,
      })
      return toImportResult(r)
    }),
  createRemoteImport: (wsId: number, spec: RemoteSpec) =>
    call(async () => {
      const r = await rpc.imports.createRemoteImport({
        ...W(wsId),
        spec: { kind: spec.kind, url: spec.url, format: spec.format, connectionId: optBig(spec.connectionId), schema: spec.schema, table: spec.table },
      })
      return toImportPreview(must(r.preview, 'preview'))
    }),
  refreshSource: (wsId: number, id: number) =>
    call(async () => toSource(must((await rpc.catalog.refreshSource({ ...W(wsId), sourceId: big(id) })).source, 'source'))),

  analyses: (wsId: number) => call(async () => (await rpc.analysis.listAnalyses(W(wsId))).analyses.map(toAnalysis)),
  createAnalysis: (wsId: number, a: { name: string; sql: string; materialization: Materialization; cellId?: number }) =>
    call(async () => {
      const r = await rpc.analysis.createAnalysis({ ...W(wsId), name: a.name, sql: a.sql, materialization: MATERIALIZATION[a.materialization], cellId: optBig(a.cellId) })
      return toAnalysis(must(r.analysis, 'analysis'))
    }),
  updateAnalysis: (wsId: number, id: number, a: { sql?: string; materialization?: Materialization }) =>
    call(async () => {
      const materialization = a.materialization ? MATERIALIZATION[a.materialization] : commonPb.Materialization.UNSPECIFIED
      const r = await rpc.analysis.updateAnalysis({ ...W(wsId), analysisId: big(id), sql: a.sql, materialization })
      return toAnalysis(must(r.analysis, 'analysis'))
    }),
  refreshAnalysis: (wsId: number, id: number) =>
    call(async () => toAnalysis(must((await rpc.analysis.refreshAnalysis({ ...W(wsId), analysisId: big(id) })).analysis, 'analysis'))),
  /** Owners only; null clears the status. The note goes with a status. */
  setAnalysisStatus: (wsId: number, id: number, status: AnalysisStatus, note = '') =>
    call(async () => {
      const r = await rpc.analysis.setAnalysisStatus({
        ...W(wsId),
        analysisId: big(id),
        status: status ? ANALYSIS_STATUS[status] : commonPb.AnalysisStatus.UNSPECIFIED,
        note,
      })
      return toAnalysis(must(r.analysis, 'analysis'))
    }),
  renameAnalysis: (wsId: number, id: number, name: string) =>
    call(async () => toAnalysis(must((await rpc.analysis.renameAnalysis({ ...W(wsId), analysisId: big(id), name })).analysis, 'analysis'))),
  table: (wsId: number, name: string) => call(async () => toTableDetail(must((await rpc.catalog.getTable({ ...W(wsId), name })).table, 'table'))),
  profileTable: (wsId: number, name: string) =>
    call(async (): Promise<TableProfile> => {
      const p = await rpc.catalog.profileTable({ ...W(wsId), name })
      return { rows: num(p.rows), sampled: p.sampled, columns: p.columns.map(toColumnProfile) }
    }),
  refreshTable: (wsId: number, name: string) =>
    call(async () => ({ message: (await rpc.catalog.refreshTable({ ...W(wsId), name })).message })),
  scheduleTable: (wsId: number, name: string, everyMinutes: number | null) =>
    call(async (): Promise<RefreshSchedule> => {
      const { schedule } = await rpc.catalog.scheduleTable({ ...W(wsId), name, everyMinutes: und(everyMinutes) })
      return schedule ? toSchedule(schedule) : { everyMinutes: null, lastAttemptAt: null, lastError: null }
    }),
  /** Sets the note on a table (column null) or one of its columns; '' clears it. */
  setTableNote: (wsId: number, table: string, column: string | null, description: string) =>
    call(async () => toTableDetail(must((await rpc.catalog.setTableNote({ ...W(wsId), table, column: und(column), description })).table, 'table'))),
  deleteTable: (wsId: number, name: string, cascade = false) =>
    call(async () => ({ dropped: (await rpc.catalog.deleteTable({ ...W(wsId), name, cascade })).dropped })),
  lineage: (wsId: number) => call(async () => toLineage(await rpc.catalog.getLineage(W(wsId)))),
  macros: (wsId: number) => call(async () => (await rpc.catalog.listMacros(W(wsId))).macros.map(toMacro)),
  /** Editors; an empty description clears the note. */
  setMacroNote: (wsId: number, name: string, description: string) =>
    call(async () => toMacro(must((await rpc.catalog.setMacroNote({ ...W(wsId), name, description })).macro, 'macro'))),

  connections: (wsId: number) => call(async () => (await rpc.connection.listConnections(W(wsId))).connections.map(toConnection)),
  createConnection: (wsId: number, c: NewConnection) =>
    call(async () => {
      const r = await rpc.connection.createConnection({
        ...W(wsId),
        name: c.name,
        kind: c.kind,
        host: c.host,
        port: c.port,
        database: c.database,
        schema: c.schema,
        user: c.user,
        password: c.password,
        endpoint: c.endpoint,
        accessKeyId: c.accessKeyId,
        secretAccessKey: c.secretAccessKey,
        region: c.region,
      })
      return toConnection(must(r.connection, 'connection'))
    }),
  deleteConnection: (wsId: number, id: number) => call(async () => void (await rpc.connection.deleteConnection({ ...W(wsId), connectionId: big(id) }))),
  connectionTables: (wsId: number, id: number) =>
    call(async () => (await rpc.connection.listConnectionTables({ ...W(wsId), connectionId: big(id) })).tables.map(toTableRef)),
  discardImport: (wsId: number, id: string) => call(async () => void (await rpc.imports.discardImport({ ...W(wsId), draftId: id }))),

  notebooks: (wsId: number) =>
    call(async (): Promise<NotebookList> => {
      const r = await rpc.notebook.listNotebooks(W(wsId))
      return { notebooks: r.notebooks.map(toNotebookSummary), folders: r.folders.map(toFolder) }
    }),
  createNotebook: (wsId: number, title?: string, folderId?: number | null) =>
    call(async () => {
      const r = await rpc.notebook.createNotebook({ ...W(wsId), title, folderId: optBig(folderId) })
      return toNotebookSummary(must(r.notebook, 'notebook'))
    }),
  notebook: (wsId: number, id: number) =>
    call(async (): Promise<Notebook> => {
      const r = await rpc.notebook.getNotebook({ ...W(wsId), notebookId: big(id) })
      return { ...toNotebookSummary(must(r.notebook, 'notebook')), cells: r.cells.map(toCell) }
    }),
  renameNotebook: (wsId: number, id: number, title: string) =>
    call(async () => toNotebookSummary(must((await rpc.notebook.updateNotebook({ ...W(wsId), notebookId: big(id), title })).notebook, 'notebook'))),
  moveNotebook: (wsId: number, id: number, folderId: number | null) =>
    call(async () => toNotebookSummary(must((await rpc.notebook.moveNotebook({ ...W(wsId), notebookId: big(id), folderId: optBig(folderId) })).notebook, 'notebook'))),
  notebookHistory: (wsId: number, id: number) =>
    call(async () => (await rpc.notebook.getHistory({ ...W(wsId), notebookId: big(id) })).revisions.map(toRevision)),
  restoreRevision: (wsId: number, id: number, revision: number) =>
    call(async () => toCell(must((await rpc.notebook.restoreRevision({ ...W(wsId), notebookId: big(id), revisionId: big(revision) })).cell, 'cell'))),
  /** Replaces every parameter value of the notebook. */
  setNotebookParams: (wsId: number, id: number, params: Record<string, string>) =>
    call(async () => {
      const r = await rpc.notebook.updateNotebook({ ...W(wsId), notebookId: big(id), params: { values: params } })
      return toNotebookSummary(must(r.notebook, 'notebook'))
    }),
  deleteNotebook: (wsId: number, id: number) => call(async () => void (await rpc.notebook.deleteNotebook({ ...W(wsId), notebookId: big(id) }))),

  /** Without a parent, at the top level. */
  createFolder: (wsId: number, name: string, parentId?: number | null) =>
    call(async () => toFolder(must((await rpc.notebook.createFolder({ ...W(wsId), name, parentId: optBig(parentId) })).folder, 'folder'))),
  renameFolder: (wsId: number, id: number, name: string) =>
    call(async () => toFolder(must((await rpc.notebook.renameFolder({ ...W(wsId), folderId: big(id), name })).folder, 'folder'))),
  /** Puts the folder, with everything in it, inside another folder or (null) at the top level. */
  moveFolder: (wsId: number, id: number, parentId: number | null) =>
    call(async () => toFolder(must((await rpc.notebook.moveFolder({ ...W(wsId), folderId: big(id), parentId: optBig(parentId) })).folder, 'folder'))),
  /** Its notebooks and subfolders move up to its parent. */
  deleteFolder: (wsId: number, id: number) => call(async () => void (await rpc.notebook.deleteFolder({ ...W(wsId), folderId: big(id) }))),

  addCell: (wsId: number, nb: number, kind: CellKind, position?: number, content?: string, config?: object) =>
    call(async () => {
      const r = await rpc.notebook.addCell({
        ...W(wsId),
        notebookId: big(nb),
        kind: CELL_KIND[kind],
        position,
        content,
        config: config ? toStruct(config) : undefined,
      })
      return toCell(must(r.cell, 'cell'))
    }),
  updateCell: (wsId: number, nb: number, cell: number, patch: { content?: string; config?: object; name?: string }) =>
    call(async () => {
      const r = await rpc.notebook.updateCell({
        ...W(wsId),
        notebookId: big(nb),
        cellId: big(cell),
        content: patch.content,
        name: patch.name,
        config: patch.config ? toStruct(patch.config) : undefined,
      })
      return toCell(must(r.cell, 'cell'))
    }),
  deleteCell: (wsId: number, nb: number, cell: number) =>
    call(async () => void (await rpc.notebook.deleteCell({ ...W(wsId), notebookId: big(nb), cellId: big(cell) }))),
  reorderCells: (wsId: number, nb: number, orderedIds: number[]) =>
    call(async () => (await rpc.notebook.reorderCells({ ...W(wsId), notebookId: big(nb), orderedIds: orderedIds.map(big) })).cells.map(toCell)),

  estimateQuery: (wsId: number, sql: string, params?: Record<string, string>) =>
    call(async () => toEstimate(await rpc.query.estimateQuery({ ...W(wsId), sql, params: params ?? {} }))),
  cancelQuery: (wsId: number, queryId: string) => call(async () => void (await rpc.query.cancelQuery({ ...W(wsId), queryId }))),

  cubes: (wsId: number) => call(async () => (await rpc.cube.listCubes(W(wsId))).cubes.map(toCube)),
  cube: (wsId: number, name: string) => call(async () => toCube(must((await rpc.cube.getCube({ ...W(wsId), name })).cube, 'cube'))),
  /** Checks YAML without saving it; `name` is the cube it is a new version of (unset for a new cube). */
  validateCube: (wsId: number, yaml: string, name?: string) =>
    call(async () => {
      const r = await rpc.cube.validateCube({ ...W(wsId), yaml, name })
      return { problems: r.problems.map(toCubeProblem), cube: r.cube ? toCube(r.cube) : null }
    }),
  /** Warnings: pre-aggregations that couldn't be built (the cube is saved). */
  createCube: (wsId: number, yaml: string) =>
    call(async () => {
      const r = await rpc.cube.createCube({ ...W(wsId), yaml })
      return { cube: toCube(must(r.cube, 'cube')), warnings: r.warnings }
    }),
  updateCube: (wsId: number, name: string, yaml: string) =>
    call(async () => {
      const r = await rpc.cube.updateCube({ ...W(wsId), name, yaml })
      return { cube: toCube(must(r.cube, 'cube')), warnings: r.warnings }
    }),
  /** Warnings: notebooks with cells querying it. */
  deleteCube: (wsId: number, name: string) => call(async () => ({ warnings: (await rpc.cube.deleteCube({ ...W(wsId), name })).warnings })),
  refreshPreAggregation: (wsId: number, cube: string, name: string) =>
    call(async () => {
      const r = await rpc.cube.refreshPreAggregation({ ...W(wsId), cube, name })
      return { message: r.message, cube: toCube(must(r.cube, 'cube')) }
    }),
  /** The SQL (and params) for a cube query: a structured query, or a cube cell's JSON. draftYaml compiles against an unsaved model. */
  compileCubeQuery: (wsId: number, query: CubeQuery | string, draftYaml?: string) =>
    call(async () =>
      toCompiled(
        await rpc.cube.compileCubeQuery({
          ...W(wsId),
          query: typeof query === 'string' ? { case: 'json', value: query } : { case: 'cubeQuery', value: fromCubeQuery(query) },
          draftYaml,
        }),
      ),
    ),
}
