// Typed facade over the Workbench Connect services. Components use plain types (numbers, ISO strings,
// lowercase unions, null for unset). Most are the generated messages run through `Plain` below, and
// `plain()` converts at runtime by walking the message's schema, so a new proto field shows up here
// without a hand-written mapper. What isn't a straight transcription (flags, fallbacks, unions of
// cases) is mapped by hand further down.

import {
  createRegistry, fromJson, create, toJson, ScalarType,
  type DescField, type DescMessage, type DescService, type JsonObject, type Message, type MessageInitShape,
} from '@bufbuild/protobuf'
import { timestampDate, ValueSchema } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError, createClient, type Client } from '@connectrpc/connect'
import { createConnectTransport } from '@connectrpc/connect-web'
import * as analysisPb from '@/gen/workbench/v1/analysis_pb'
import * as assistantPb from '@/gen/workbench/v1/assistant_pb'
import * as authPb from '@/gen/workbench/v1/auth_pb'
import * as catalogPb from '@/gen/workbench/v1/catalog_pb'
import * as checksPb from '@/gen/workbench/v1/checks_pb'
import * as commonPb from '@/gen/workbench/v1/common_pb'
import * as cubePb from '@/gen/workbench/v1/cube_pb'
import * as entityPb from '@/gen/workbench/v1/entity_pb'
import * as importPb from '@/gen/workbench/v1/import_pb'
import * as notebookPb from '@/gen/workbench/v1/notebook_pb'
import * as queryPb from '@/gen/workbench/v1/query_pb'
import * as workspacePb from '@/gen/workbench/v1/workspace_pb'

// ---- enums and string unions -------------------------------------------------

export type Role = 'owner' | 'editor' | 'viewer'
export type TableKind = 'source' | 'analysis' | 'table' | 'view'
export type Materialization = 'view' | 'table'
/** Certified: reviewed by an owner, safe to build on. Deprecated: kept for what reads it; building on it warns. */
export type AnalysisStatus = 'certified' | 'deprecated' | null
export type CellKind = 'sql' | 'chart' | 'markdown' | 'ai' | 'cube'
export type SearchHitKind = 'notebook' | 'cell' | 'analysis' | 'cube' | 'macro' | 'table' | 'column' | 'entity'
export type WorkspaceTopic = 'all' | 'data' | 'catalog' | 'notebooks' | 'cubes' | 'connections' | 'workspace' | 'assistant' | 'results'

// Full tables over every proto enum value, so a new enum member fails to compile until it is mapped.
// UNSPECIFIED (0) is also what an unknown value reads as.
const ROLES: Record<commonPb.Role, Role> = {
  [commonPb.Role.UNSPECIFIED]: 'viewer',
  [commonPb.Role.VIEWER]: 'viewer',
  [commonPb.Role.EDITOR]: 'editor',
  [commonPb.Role.OWNER]: 'owner',
}
const TABLE_KINDS: Record<commonPb.TableKind, TableKind> = {
  [commonPb.TableKind.UNSPECIFIED]: 'table',
  [commonPb.TableKind.SOURCE]: 'source',
  [commonPb.TableKind.ANALYSIS]: 'analysis',
  [commonPb.TableKind.TABLE]: 'table',
  [commonPb.TableKind.VIEW]: 'view',
}
const CELL_KINDS: Record<commonPb.CellKind, CellKind> = {
  [commonPb.CellKind.UNSPECIFIED]: 'sql',
  [commonPb.CellKind.SQL]: 'sql',
  [commonPb.CellKind.CHART]: 'chart',
  [commonPb.CellKind.MARKDOWN]: 'markdown',
  [commonPb.CellKind.AI]: 'ai',
  [commonPb.CellKind.CUBE]: 'cube',
}
const MATERIALIZATIONS: Record<commonPb.Materialization, Materialization> = {
  [commonPb.Materialization.UNSPECIFIED]: 'view',
  [commonPb.Materialization.VIEW]: 'view',
  [commonPb.Materialization.TABLE]: 'table',
}
const ANALYSIS_STATUSES: Record<commonPb.AnalysisStatus, AnalysisStatus> = {
  [commonPb.AnalysisStatus.UNSPECIFIED]: null,
  [commonPb.AnalysisStatus.CERTIFIED]: 'certified',
  [commonPb.AnalysisStatus.DEPRECATED]: 'deprecated',
}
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
const SEARCH_HIT_KINDS: Record<catalogPb.SearchHitKind, SearchHitKind> = {
  [catalogPb.SearchHitKind.UNSPECIFIED]: 'notebook',
  [catalogPb.SearchHitKind.NOTEBOOK]: 'notebook',
  [catalogPb.SearchHitKind.CELL]: 'cell',
  [catalogPb.SearchHitKind.ANALYSIS]: 'analysis',
  [catalogPb.SearchHitKind.CUBE]: 'cube',
  [catalogPb.SearchHitKind.MACRO]: 'macro',
  [catalogPb.SearchHitKind.TABLE]: 'table',
  [catalogPb.SearchHitKind.COLUMN]: 'column',
  [catalogPb.SearchHitKind.ENTITY]: 'entity',
}
const ENUMS: Record<string, Record<number, unknown>> = {
  [commonPb.RoleSchema.typeName]: ROLES,
  [commonPb.TableKindSchema.typeName]: TABLE_KINDS,
  [commonPb.CellKindSchema.typeName]: CELL_KINDS,
  [commonPb.MaterializationSchema.typeName]: MATERIALIZATIONS,
  [commonPb.AnalysisStatusSchema.typeName]: ANALYSIS_STATUSES,
  [workspacePb.WorkspaceTopicSchema.typeName]: TOPICS,
  [catalogPb.SearchHitKindSchema.typeName]: SEARCH_HIT_KINDS,
}

// The other direction, for requests.
const ROLE: Record<Role, commonPb.Role> = { owner: commonPb.Role.OWNER, editor: commonPb.Role.EDITOR, viewer: commonPb.Role.VIEWER }
const CELL_KIND: Record<CellKind, commonPb.CellKind> = {
  sql: commonPb.CellKind.SQL,
  chart: commonPb.CellKind.CHART,
  markdown: commonPb.CellKind.MARKDOWN,
  ai: commonPb.CellKind.AI,
  cube: commonPb.CellKind.CUBE,
}
const MATERIALIZATION: Record<Materialization, commonPb.Materialization> = {
  view: commonPb.Materialization.VIEW,
  table: commonPb.Materialization.TABLE,
}
const ANALYSIS_STATUS = { certified: commonPb.AnalysisStatus.CERTIFIED, deprecated: commonPb.AnalysisStatus.DEPRECATED } as const

// Proto string fields the UI reads as a union; any other value reads as the first.
const MODES = ['multi', 'single'] as const
const CHART_TYPES = ['bar', 'line', 'area', 'scatter', 'pie', 'combo', 'histogram', 'heatmap', 'kpi'] as const
const SOURCE_KINDS = ['file', 'url', 's3', 'postgresql', 'mysql'] as const
const CHECK_KINDS = ['not_null', 'unique', 'accepted_values', 'row_count', 'freshness', 'sql'] as const
const UNIONS = {
  'workbench.v1.GetSessionResponse': { mode: MODES },
  'workbench.v1.GetAuthStatusResponse': { mode: MODES },
  'workbench.v1.LineageNode': { kind: ['table', 'source', 'analysis', 'view', 'cube', 'external', 'missing'] },
  'workbench.v1.Revision': { action: ['edit', 'delete', 'restore'] },
  'workbench.v1.Connection': { kind: ['postgresql', 'mysql', 's3'] },
  'workbench.v1.ApiToken': { scope: ['read', 'write', 'admin'] },
  'workbench.v1.ProviderKey': { provider: ['anthropic', 'openai', 'openai_compatible', 'gemini'] },
  'workbench.v1.ImportPreview': { kind: SOURCE_KINDS, format: ['csv', 'tsv', 'jsonl', 'parquet', 'xlsx', 'postgresql', 'mysql'] },
  'workbench.v1.CubeColumn': { kind: ['dimension', 'time', 'measure'] },
  'workbench.v1.ChartSpec': { type: CHART_TYPES },
  'workbench.v1.CheckDefinition': { kind: CHECK_KINDS, severity: ['error', 'warn'] },
  'workbench.v1.CheckResult': { status: ['error', 'pass', 'fail'] },
  'workbench.v1.CheckRun': { trigger: ['manual', 'refresh', 'schedule'] },
} as const satisfies Record<string, Record<string, readonly [string, ...string[]]>>

const GRANULARITIES = ['hour', 'day', 'week', 'month', 'quarter', 'year'] as const
const CUBE_OPERATORS = [
  'equals', 'not_equals', 'contains', 'not_contains', 'starts_with', 'gt', 'gte', 'lt', 'lte', 'set', 'not_set',
  'in_date_range', 'before_date', 'after_date',
] as const
export type Granularity = (typeof GRANULARITIES)[number]
export type CubeOperator = (typeof CUBE_OPERATORS)[number]
export const isGranularity = (g: string): g is Granularity => (GRANULARITIES as readonly string[]).includes(g)
export const isCubeOperator = (o: string): o is CubeOperator => (CUBE_OPERATORS as readonly string[]).includes(o)

// ---- Plain: a generated message as the UI reads it ---------------------------

/** Timestamps every row has; any other unset timestamp reads as null. */
type RequiredTime = 'createdAt' | 'updatedAt'
const REQUIRED_TIMES = new Set<string>(['createdAt', 'updatedAt'] satisfies RequiredTime[])

// `number` and every numeric enum are assignable to each other, but two different enums are not: only
// `number` itself is assignable to both Role and TableKind.
type EnumOf<V> =
  [V, V] extends [commonPb.Role, commonPb.TableKind] ? number
  : V extends commonPb.Role ? Role
  : V extends commonPb.TableKind ? TableKind
  : V extends commonPb.CellKind ? CellKind
  : V extends commonPb.Materialization ? Materialization
  : V extends commonPb.AnalysisStatus ? AnalysisStatus
  : V extends workspacePb.WorkspaceTopic ? WorkspaceTopic
  : V extends catalogPb.SearchHitKind ? SearchHitKind
  : number

type PlainValue<V> =
  V extends bigint ? number
  : V extends number ? EnumOf<V>
  : V extends string | boolean ? V
  : V extends readonly (infer E)[] ? PlainValue<E>[]
  : V extends { $typeName: string } ? Plain<V>
  : V // a map: every map is string → string

type PlainField<V, K> =
  undefined extends V
    ? Exclude<V, undefined> extends { $typeName: 'google.protobuf.Timestamp' } ? (K extends RequiredTime ? string : string | null)
    : Exclude<V, undefined> extends { $typeName: 'google.protobuf.Value' } ? unknown
    : Exclude<V, undefined> extends { $typeName: string } ? Plain<Exclude<V, undefined>> | null
    : Exclude<V, undefined> extends JsonObject ? Record<string, unknown> // a Struct; unset reads as {}
    : PlainValue<Exclude<V, undefined>> | null
    : PlainValue<V>

type Unions = typeof UNIONS
type Plain<T> = {
  -readonly [K in keyof T as K extends `$${string}` ? never : K]-?: T extends { $typeName: infer N extends keyof Unions }
    ? K extends keyof Unions[N] ? Unions[N][K] extends readonly string[] ? Unions[N][K][number] : never : PlainField<T[K], K>
    : PlainField<T[K], K>
}

const registry = createRegistry(
  analysisPb.file_workbench_v1_analysis, assistantPb.file_workbench_v1_assistant, authPb.file_workbench_v1_auth,
  catalogPb.file_workbench_v1_catalog, checksPb.file_workbench_v1_checks, commonPb.file_workbench_v1_common, cubePb.file_workbench_v1_cube,
  entityPb.file_workbench_v1_entity, importPb.file_workbench_v1_import, notebookPb.file_workbench_v1_notebook,
  queryPb.file_workbench_v1_query, workspacePb.file_workbench_v1_workspace,
)
const INT64 = new Set([ScalarType.INT64, ScalarType.UINT64, ScalarType.SINT64, ScalarType.FIXED64, ScalarType.SFIXED64])

/** A message as `Plain` describes it. Oneof members are left out: those messages are read by hand. */
function plain<M extends Message>(m: M): Plain<M> {
  const desc = registry.getMessage(m.$typeName)
  if (!desc) throw new Error(`plain: no schema for ${m.$typeName}`)
  const unions: Partial<Record<string, readonly string[]>> = (UNIONS as Record<string, Record<string, readonly string[]>>)[desc.typeName] ?? {}
  const out: Record<string, unknown> = {}
  for (const f of desc.fields) {
    if (f.oneof) continue
    const v = (m as unknown as Record<string, unknown>)[f.localName]
    const union = unions[f.localName]
    out[f.localName] = union ? (union.includes(v as string) ? v : union[0]) : plainField(f, v)
  }
  return out as Plain<M>
}

function plainField(f: DescField, v: unknown): unknown {
  const scalar = (x: unknown) => (f.scalar !== undefined && INT64.has(f.scalar) ? Number(x) : x)
  const enumValue = (x: unknown) => {
    const t = f.enum && ENUMS[f.enum.typeName]
    return t ? (t[x as number] ?? t[0]) : x
  }
  switch (f.fieldKind) {
    case 'scalar': return v === undefined ? null : scalar(v)
    case 'enum': return enumValue(v)
    case 'map': return { ...(v as object) }
    case 'message': return plainMessage(f.message, v, f.localName)
    case 'list':
      return (v as unknown[]).map((x) =>
        f.listKind === 'scalar' ? scalar(x) : f.listKind === 'enum' ? enumValue(x) : plainMessage(f.message, x, f.localName),
      )
  }
}

function plainMessage(desc: DescMessage, v: unknown, name: string): unknown {
  switch (desc.typeName) {
    case 'google.protobuf.Timestamp': return v ? timestampDate(v as never).toISOString() : REQUIRED_TIMES.has(name) ? '' : null
    case 'google.protobuf.Value': return v ? toJson(ValueSchema, v as never) : null
    case 'google.protobuf.Struct': return v ?? {}
  }
  return v === undefined ? null : plain(v as Message)
}

// ---- the types components use --------------------------------------------------

export type Workspace = Plain<commonPb.Workspace>
export type Session = Omit<Plain<authPb.GetSessionResponse>, 'user'> & { user: Plain<commonPb.User> }
/** description is the column's note (a caveat, a unit, how it may be summed); '' when it has none. */
export type Column = Plain<commonPb.Column>
export type TableInfo = Plain<commonPb.TableInfo>
/**
 * The tables to browse and pick from: system tables (the entity registry's copy, rebuilt by the server) are left
 * out. SQL completion, the table page and lineage keep them: they're still queryable.
 */
export const userTables = <T extends { system: boolean }>(tables: T[]) => tables.filter((t) => !t.system)
/** A workspace macro (CREATE MACRO): a shared function such as yoy(a, b). One signature per overload. */
export type Macro = Plain<catalogPb.Macro>
/** What a workspace takes on disk, by part, and the memory its database holds now (null: not open). */
export type WorkspaceUsage = Plain<workspacePb.GetWorkspaceUsageResponse>
export type Analysis = Plain<analysisPb.Analysis>
export type TableDetail = Plain<catalogPb.TableDetail>
export type RefreshSchedule = Plain<catalogPb.RefreshSchedule>
/** A reference table's rows by key, values as text (null is NULL), and the types a new column may have. */
export type ReferenceGrid = {
  columns: { name: string; type: string }[]
  rows: { key: number; values: (string | null)[] }[]
  maxRows: number
  columnTypes: string[]
}
/** One change of a reference table. A set names the value the editor saw (`old`), checked by the server. */
export type ReferenceOp =
  | { kind: 'set'; key: number; column: string; old: string | null; value: string | null }
  | { kind: 'insert'; values: Record<string, string | null> }
  | { kind: 'delete'; key: number }
/** Why op (an index into the request) was refused; conflict: the cell or row changed since it was read. */
export type ReferenceOpError = Plain<catalogPb.ReferenceOpError>
export type ReferenceEdit = Omit<Plain<catalogPb.ReferenceEdit>, 'row'> & { row: Record<string, string | null> }
/** Errors set: nothing was changed. */
export type ReferenceEditResult = { errors: ReferenceOpError[]; insertedKeys: number[]; edits: ReferenceEdit[] }
export type LineageNode = Plain<catalogPb.LineageNode>
export type Lineage = Plain<catalogPb.GetLineageResponse>
/** Where text appears: snippet is the matching line (line is 1-based; 0 and '' when only the name matched). */
export type SearchHit = Plain<catalogPb.SearchHit>
export type Source = Plain<commonPb.Source>
export type Cell = Plain<commonPb.Cell>
export type Revision = Plain<notebookPb.Revision>
export type CellDependencies = Plain<notebookPb.CellDependencies>
export type ColumnProfile = Omit<Plain<catalogPb.ColumnProfile>, 'quartiles' | 'hasQuartiles' | 'top' | 'hasTop'> & {
  /** A null entry means no value. */
  quartiles: (number | null)[] | null
  top: Plain<catalogPb.ValueCount>[] | null
}
export type TableProfile = Omit<Plain<catalogPb.ProfileTableResponse>, 'columns'> & { columns: ColumnProfile[] }
export type NotebookSummary = Plain<notebookPb.Notebook>
export type Notebook = NotebookSummary & { cells: Cell[] }
/** Folders nest; names are unique among siblings. */
export type Folder = Plain<notebookPb.Folder>
/** Notebooks most recently changed first; every folder of the workspace, by name. */
export type NotebookList = Plain<notebookPb.ListNotebooksResponse>
export type Connection = Plain<importPb.Connection>
export type TableRef = Plain<importPb.TableRef>
export type ApiToken = Plain<authPb.ApiToken>
export type ProviderKey = Plain<authPb.ProviderKey>
export type Provider = ProviderKey['provider']
export type Member = Plain<workspacePb.Member>
export type AdminUser = Plain<authPb.AdminUser>
export type AuthStatus = Plain<authPb.GetAuthStatusResponse>
export type QueryEstimate = Plain<queryPb.EstimateQueryResponse>
export type QueryProblem = Plain<queryPb.QueryProblem>
/** A tool the assistant called; query_cube carries the cube query that ran (JSON, with its row limit). */
export type ToolUse = { name: string; input: unknown; ok?: boolean; summary?: string; cubeQuery?: string }

// Cubes (the semantic layer).
/** A dimension, measure or segment; `name` is cube.member. */
export type CubeMember = Plain<cubePb.CubeMember>
export type PreAggregation = Plain<cubePb.PreAggregation>
/** Line 0: the whole document. */
export type CubeProblem = Plain<cubePb.CubeProblem>
export type Cube = Plain<cubePb.Cube>
export type CubeColumn = Plain<cubePb.CubeColumn>
export type CompiledCubeQuery = Plain<cubePb.CompileCubeQueryResponse>
export type EntityRegistry = Plain<entityPb.GetEntityRegistryResponse>
export type RegistryEntity = Plain<entityPb.Entity>
export type EntityGroup = Plain<entityPb.EntityGroup>
export type GroupMember = Plain<entityPb.GroupMember>
export type EntityCounts = Plain<entityPb.EntityCounts>
export type EntityMatch = Plain<entityPb.MatchEntitiesResponse>
export type EntityKind = 'country' | 'region' | 'aggregate'

// Data checks.
export type CheckKind = (typeof CHECK_KINDS)[number]
export const CHECK_KIND_LIST: readonly CheckKind[] = CHECK_KINDS
export type CheckDefinition = Plain<checksPb.CheckDefinition>
export type CheckSeverity = CheckDefinition['severity']
/** Unset (null) until the check first runs. sample: up to five failing rows, each a JSON object. */
export type CheckResult = Plain<checksPb.CheckResult>
export type CheckStatus = CheckResult['status']
export type DataCheck = Plain<checksPb.DataCheck>
export type CheckRun = Plain<checksPb.CheckRun>
/** Where check alerts are POSTed, and the last delivery's outcome. The secret itself is never read back. */
export type CheckWebhook = Plain<checksPb.CheckWebhook>
/** What AddCheck and UpdateCheck take; only the kind's own fields are sent. */
export type NewCheck = {
  table: string
  kind: CheckKind
  columns?: string[]
  values?: string[]
  minRows?: number | null
  maxRows?: number | null
  maxAgeMinutes?: number | null
  sql?: string
  severity: CheckSeverity
}

// Imports. ImportOptions is also sent back, so every field is optional.
export type ImportOptions = {
  [K in keyof Omit<Plain<importPb.ImportOptions>, 'hasSkipRowsStartingWith' | 'skipRowsStartingWith'>]?: Plain<importPb.ImportOptions>[K]
} & { skipRowsStartingWith?: string[] | null }
export type PreviewColumn = Plain<importPb.PreviewColumn>
export type SourceKind = (typeof SOURCE_KINDS)[number]
export type ImportPreview = Omit<Plain<importPb.ImportPreview>, 'options' | 'rows'> & { options: ImportOptions; rows: (string | null)[][] }
export type ImportFormat = ImportPreview['format']
export type ImportResult = { source: Source; rows: number; warnings: string[] }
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
export type ColumnChoice = { key: string; name?: string; type?: string; include?: boolean }

// Charts: a chart cell's config, kept as JSON.
export type ChartType = (typeof CHART_TYPES)[number]
/** Labels, when set, replace column names: axis titles, and value names (legend, tooltip, KPI caption) by y column. */
export type ChartLabels = { xLabel?: string; yLabel?: string; labels?: Record<string, string> }
/**
 * A date marked on a chart whose x axis is a date. An event is a dashed line with its label; a break is a solid
 * line where the data's definition changes, and lines don't join across it.
 */
export type ChartAnnotation = { x: string; label: string; kind?: 'event' | 'break' }
export type ChartConfig = { sourceCellId?: number; type?: ChartType; x?: string; y?: string[]; annotations?: ChartAnnotation[] } & ChartLabels

// The assistant.
export type ProposedCell =
  | { kind: 'sql' | 'markdown'; content: string; title?: string }
  /** A cube query, as JSON (a cube cell's content). */
  | { kind: 'cube'; content: string; title?: string }
  /** A query plus a chart of its result; adding it adds both cells. */
  | { kind: 'chart'; content: string; title?: string; chart: { type: ChartType; x: string; y: string[] } & ChartLabels }
export type AssistantEntry =
  | { role: 'user'; text: string }
  | { role: 'assistant'; text: string; tools: ToolUse[]; proposals: ProposedCell[]; notices: string[] }
/** notebook: every read-only tool, cells proposed. cubes: only cube queries, nothing proposed (viewers always). */
export type AssistantMode = 'notebook' | 'cubes'
export type AssistantThread = { id: number; notebookId: number | null; mode: AssistantMode; messages: AssistantEntry[] }
export type AssistantEvent =
  | { type: 'text'; text: string }
  | { type: 'tool'; name: string; input: unknown }
  | { type: 'tool_result'; name: string; ok: boolean; summary: string }
  | { type: 'proposal'; cell: ProposedCell }
  | { type: 'cube_query'; query: string }
  | { type: 'notice'; text: string }
  | { type: 'error'; message: string }
  | { type: 'done' }

/** One message of a running query: a header, then row batches, then done or error. */
export type QueryEvent =
  | { type: 'header'; columns: string[]; types: string[] }
  | { type: 'rows'; rows: unknown[][] }
  /** `cachedAt`: the result was kept from an earlier run, started then (ms since the epoch). */
  | { type: 'done'; rows: number; truncated: boolean; cachedAt?: number }
  | { type: 'error'; message: string; code: string }
export type ExportFormat = 'csv' | 'tsv' | 'jsonl' | 'parquet'
/** What the workspace watch stream says: alive, or something changed (never the data itself). */
export type WorkspaceEvent =
  | { kind: 'heartbeat' }
  | { kind: 'change'; topics: WorkspaceTopic[]; notebookId: number | null; cellId: number | null; origin: string }

// A cube query: what the query builder edits. Members are cube.member. Its JSON form (snake_case) is
// what a cube cell keeps: see lib/cube.ts.
/** A time dimension: grouped by a granularity, and/or limited to [from, to] (both included). */
export type CubeTimeDimension = { dimension: string; granularity?: Granularity; dateRange?: string[] }
export type CubeFilter = { member: string; operator: CubeOperator; values: string[] }
/** A selected member; a time dimension with a granularity is cube.member.granularity. */
export type CubeOrder = { member: string; desc: boolean }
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

function must<T>(v: T | null | undefined, what: string): T {
  if (v == null) throw new ApiError(500, `The server sent no ${what}`)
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

/** A service's unary methods answer in Plain form and fail with ApiError; streaming methods are left as they are. */
type PlainClient<S extends DescService> = {
  [M in keyof Client<S>]: Client<S>[M] extends (...args: infer A) => Promise<infer O extends Message>
    ? (...args: A) => Promise<Plain<O>>
    : Client<S>[M]
}

/** `quiet`: methods whose 401 must not send the user to the sign-in page. */
function service<S extends DescService>(s: S, quiet: readonly (keyof Client<S>)[] = []): PlainClient<S> {
  const raw = createClient(s, transport) as unknown as Record<string, (...args: unknown[]) => unknown>
  const out: Record<string, unknown> = {}
  for (const m of s.methods) {
    const fn = raw[m.localName]
    out[m.localName] = m.methodKind === 'unary'
      ? (...args: unknown[]) => call(async () => plain((await fn(...args)) as Message), !quiet.includes(m.localName as keyof Client<S>))
      : fn
  }
  return out as PlainClient<S>
}

// Signing in and out must never bounce to the sign-in page, nor must a wrong current password; a 401
// from getSession means "not signed in", which the caller handles (see requireSession).
const rpc = {
  auth: service(authPb.AuthService, ['getAuthStatus', 'login', 'logout']),
  session: service(authPb.SessionService, ['getSession']),
  account: service(authPb.AccountService, ['changePassword']),
  admin: service(authPb.AdminService),
  workspace: service(workspacePb.WorkspaceService),
  catalog: service(catalogPb.CatalogService),
  imports: service(importPb.ImportService),
  connection: service(importPb.ConnectionService),
  analysis: service(analysisPb.AnalysisService),
  notebook: service(notebookPb.NotebookService),
  query: service(queryPb.QueryService),
  assistant: service(assistantPb.AssistantService),
  cube: service(cubePb.CubeService),
  entity: service(entityPb.EntityService),
  checks: service(checksPb.CheckService),
}

// ---- requests and what plain() can't map -------------------------------------

const big = (n: number) => BigInt(n)
const optBig = (n: number | null | undefined) => (n == null ? undefined : BigInt(n))
const und = <T>(v: T | null | undefined): T | undefined => (v == null ? undefined : v)
const W = (wsId: number) => ({ workspaceId: big(wsId) })

const refValues = (values: Record<string, string | null>) =>
  Object.fromEntries(Object.entries(values).map(([k, v]) => [k, { value: und(v) }]))

function checkDefinition(c: NewCheck) {
  const base = { table: c.table, kind: c.kind, severity: c.severity }
  switch (c.kind) {
    case 'not_null':
    case 'unique':
      return { ...base, columns: c.columns ?? [] }
    case 'accepted_values':
      return { ...base, columns: c.columns ?? [], values: c.values ?? [] }
    case 'row_count':
      return { ...base, minRows: optBig(c.minRows), maxRows: optBig(c.maxRows) }
    case 'freshness':
      return { ...base, columns: c.columns ?? [], maxAgeMinutes: optBig(c.maxAgeMinutes) }
    case 'sql':
      return { ...base, sql: c.sql ?? '' }
  }
}

function referenceOp(op: ReferenceOp) {
  switch (op.kind) {
    case 'set':
      return { op: { case: 'set' as const, value: { key: big(op.key), column: op.column, oldValue: und(op.old), newValue: und(op.value) } } }
    case 'insert':
      return { op: { case: 'insert' as const, value: { values: refValues(op.values) } } }
    case 'delete':
      return { op: { case: 'delete' as const, value: { key: big(op.key) } } }
  }
}

/** plain() leaves map values as messages: a row's are ReferenceValues. */
function referenceEdit(e: Plain<catalogPb.ReferenceEdit>): ReferenceEdit {
  const row = e.row as unknown as Record<string, { value?: string }>
  return { ...e, row: Object.fromEntries(Object.entries(row).map(([k, v]) => [k, v.value ?? null])) }
}

/** A plain object as a Struct: undefined members are dropped (Struct has no "undefined"). */
const toStruct = (o: object): JsonObject => JSON.parse(JSON.stringify(o)) as JsonObject

function toImportPreview(p: Plain<importPb.ImportPreview>): ImportPreview {
  const { hasSkipRowsStartingWith, skipRowsStartingWith, ...options } = p.options ?? plain(create(importPb.ImportOptionsSchema))
  return {
    ...p,
    options: { ...options, skipRowsStartingWith: hasSkipRowsStartingWith ? skipRowsStartingWith : null },
    columns: p.columns.map((c) => ({ ...c, detectedType: c.detectedType || c.type })),
    rows: p.rows.map((r) => r.cells.map((c) => c.value)),
  }
}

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

const toImportResult = (r: { source: Source | null; rows: number; warnings: string[] }): ImportResult =>
  ({ source: must(r.source, 'source'), rows: r.rows, warnings: r.warnings })

const toColumnProfile = ({ hasQuartiles, quartiles, hasTop, top, ...c }: Plain<catalogPb.ColumnProfile>): ColumnProfile => ({
  ...c,
  quartiles: hasQuartiles ? quartiles.map((q) => (Number.isNaN(q) ? null : q)) : null,
  top: hasTop ? top : null,
})

function toProposedCell(p: Plain<assistantPb.ProposedCell>): ProposedCell {
  const title = und(p.title)
  if (p.kind === 'chart' && p.chart) {
    const { type, x, y, xLabel, yLabel, labels } = p.chart
    return {
      kind: 'chart',
      content: p.content,
      title,
      chart: { type, x, y, ...(xLabel && { xLabel }), ...(yLabel && { yLabel }), ...(Object.keys(labels).length && { labels }) },
    }
  }
  if (p.kind === 'cube') return { kind: 'cube', content: p.content, title }
  return { kind: p.kind === 'markdown' ? 'markdown' : 'sql', content: p.content, title }
}

const toAssistantEntry = (e: Plain<assistantPb.AssistantEntry>): AssistantEntry =>
  e.role === 'user'
    ? { role: 'user', text: e.text }
    : { role: 'assistant', text: e.text, tools: e.tools.map((t) => ({ ...t, ok: und(t.ok), summary: und(t.summary), cubeQuery: und(t.cubeQuery) })), proposals: e.proposals.map(toProposedCell), notices: e.notices }

const toMode = (m?: AssistantMode) =>
  m === 'cubes' ? assistantPb.AssistantMode.CUBES : m === 'notebook' ? assistantPb.AssistantMode.NOTEBOOK : assistantPb.AssistantMode.UNSPECIFIED

function toAssistantEvent(e: assistantPb.AskResponse['event']): AssistantEvent | null {
  switch (e.case) {
    case 'text': return { type: 'text', text: e.value }
    case 'tool': return { type: 'tool', name: e.value.name, input: plain(e.value).input }
    case 'toolResult': return { type: 'tool_result', name: e.value.name, ok: e.value.ok, summary: e.value.summary }
    case 'proposal': return { type: 'proposal', cell: toProposedCell(plain(e.value)) }
    case 'cubeQuery': return { type: 'cube_query', query: e.value }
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
    case 'done': return { type: 'done', rows: Number(e.value.rows), truncated: e.value.truncated, cachedAt: e.value.cachedAt && timestampDate(e.value.cachedAt).getTime() }
    case 'error': return { type: 'error', message: e.value.message, code: e.value.code }
    case undefined: return null
    default: return e satisfies never
  }
}

const fromCubeQuery = (q: CubeQuery): MessageInitShape<typeof cubePb.CubeQuerySchema> => ({
  measures: q.measures,
  dimensions: q.dimensions,
  timeDimensions: q.timeDimensions.map((t) => ({ dimension: t.dimension, granularity: t.granularity ?? '', dateRange: t.dateRange ?? [] })),
  filters: q.filters,
  segments: q.segments,
  order: q.order,
  limit: big(q.limit),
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

/** Streams what changes in the workspace until `signal` aborts or the server ends it. */
export async function* watchWorkspace(wsId: number, signal: AbortSignal): AsyncGenerator<WorkspaceEvent> {
  // No timeout: the stream is meant to stay open; heartbeats show it's alive.
  const messages = rpc.workspace.watchWorkspace({ workspaceId: big(wsId) }, { signal, timeoutMs: 0 })
  for await (const m of stream(messages)) {
    if (m.event.case === 'heartbeat') yield { kind: 'heartbeat' }
    else if (m.event.case === 'change') {
      const { topics, notebookId, cellId, origin } = plain(m.event.value)
      yield { kind: 'change', topics, notebookId, cellId, origin }
    }
  }
}

/**
 * Runs the SQL for its whole result as a file and saves it. The server finishes the query before
 * sending, and the file is only saved once the stream ends cleanly, so an error never leaves a
 * truncated download.
 */
export async function downloadExport(wsId: number, sql: string, format: ExportFormat, filename: string, params?: Record<string, string>, cellId?: number) {
  let name = `result.${format}`
  let type = 'application/octet-stream'
  const chunks: Uint8Array<ArrayBuffer>[] = []
  const messages = rpc.query.exportQuery({ workspaceId: big(wsId), sql, format, filename, params: params ?? {}, cellId: optBig(cellId) })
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
  body: { keyId: number; message: string; notebookId?: number; mode?: AssistantMode },
  onEvent: (e: AssistantEvent) => void,
  signal: AbortSignal,
) {
  const messages = rpc.assistant.ask(
    { workspaceId: big(wsId), keyId: big(body.keyId), message: body.message, notebookId: optBig(body.notebookId), mode: toMode(body.mode) },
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
  return toImportPreview(plain(fromJson(importPb.ImportPreviewSchema, await res.json(), { ignoreUnknownFields: true })))
}

// ---- the facade -------------------------------------------------------------

export const api = {
  authStatus: async (): Promise<AuthStatus> => rpc.auth.getAuthStatus({}),
  login: async (username: string, password: string) => void (await rpc.auth.login({ username, password })),
  logout: async () => void (await rpc.auth.logout({})),
  changePassword: async (currentPassword: string, newPassword: string) =>
    void (await rpc.account.changePassword({ currentPassword, newPassword })),

  tokens: async () => (await rpc.account.listTokens({})).tokens,
  createToken: async (t: { name: string; scope: ApiToken['scope']; workspaceId?: number; expiresInDays?: number }) => {
    const r = await rpc.account.createToken({ name: t.name, scope: t.scope, workspaceId: optBig(t.workspaceId), expiresInDays: t.expiresInDays })
    return { info: must(r.info, 'token'), token: r.token }
  },
  revokeToken: async (id: number) => void (await rpc.account.revokeToken({ id: big(id) })),

  llmKeys: async () => (await rpc.account.listProviderKeys({})).keys,
  addLlmKey: async (k: { provider: Provider; label?: string; model?: string; baseUrl?: string; apiKey: string }) =>
    must((await rpc.account.addProviderKey(k)).key, 'key'),
  deleteLlmKey: async (id: number) => void (await rpc.account.deleteProviderKey({ id: big(id) })),
  assistantThread: async (wsId: number, notebookId?: number, mode?: AssistantMode): Promise<AssistantThread> => {
    const { thread } = await rpc.assistant.getThread({ ...W(wsId), notebookId: optBig(notebookId), mode: toMode(mode) })
    return thread
      ? {
          id: thread.id, notebookId: thread.notebookId, messages: thread.messages.map(toAssistantEntry),
          mode: thread.mode === assistantPb.AssistantMode.CUBES ? 'cubes' : 'notebook',
        }
      : { id: 0, notebookId: notebookId ?? null, mode: mode ?? 'notebook', messages: [] }
  },
  resetAssistant: async (wsId: number, notebookId?: number, mode?: AssistantMode) =>
    void (await rpc.assistant.resetThread({ ...W(wsId), notebookId: optBig(notebookId), mode: toMode(mode) })),

  adminUsers: async () => (await rpc.admin.listUsers({})).users,
  createUser: async (u: { username: string; displayName?: string; password: string; admin: boolean }) =>
    must((await rpc.admin.createUser(u)).user, 'user'),
  updateUser: async (id: number, p: { displayName?: string; admin?: boolean; disabled?: boolean; password?: string }) =>
    must((await rpc.admin.updateUser({ id: big(id), ...p })).user, 'user'),
  deleteUser: async (id: number) => void (await rpc.admin.deleteUser({ id: big(id) })),

  createWorkspace: async (name: string) => must((await rpc.workspace.createWorkspace({ name })).workspace, 'workspace'),
  renameWorkspace: async (wsId: number, name: string) =>
    must((await rpc.workspace.renameWorkspace({ ...W(wsId), name })).workspace, 'workspace'),
  deleteWorkspace: async (wsId: number) => void (await rpc.workspace.deleteWorkspace(W(wsId))),
  workspaceUsage: async (wsId: number): Promise<WorkspaceUsage> => rpc.workspace.getWorkspaceUsage(W(wsId)),
  members: async (wsId: number) => (await rpc.workspace.listMembers(W(wsId))).members,
  addMember: async (wsId: number, username: string, role: Role) =>
    must((await rpc.workspace.addMember({ ...W(wsId), username, role: ROLE[role] })).member, 'member'),
  setMemberRole: async (wsId: number, userId: number, role: Role) =>
    must((await rpc.workspace.setMemberRole({ ...W(wsId), userId: big(userId), role: ROLE[role] })).member, 'member'),
  removeMember: async (wsId: number, userId: number) => void (await rpc.workspace.removeMember({ ...W(wsId), userId: big(userId) })),

  session: async (): Promise<Session> => {
    const s = await rpc.session.getSession({})
    return { ...s, user: must(s.user, 'user') }
  },

  tables: async (wsId: number) => (await rpc.workspace.listTables(W(wsId))).tables,
  sources: async (wsId: number) => (await rpc.catalog.listSources(W(wsId))).sources,
  paste: async (wsId: number, table: string, format: string, data: string, replace = false) =>
    toImportResult(await rpc.imports.pasteImport({ ...W(wsId), table, format, data, replace })).source,

  createImport: (wsId: number, file: File) => uploadFile(wsId, file),
  previewImport: async (wsId: number, id: string, options: ImportOptions) =>
    toImportPreview(must((await rpc.imports.previewImport({ ...W(wsId), draftId: id, options: fromImportOptions(options) })).preview, 'preview')),
  commitImport: async (wsId: number, id: string, table: string, options: ImportOptions, columns: ColumnChoice[], replace = false) =>
    toImportResult(await rpc.imports.commitImport({ ...W(wsId), draftId: id, table, options: fromImportOptions(options), columns, replace })),
  createRemoteImport: async (wsId: number, spec: RemoteSpec) => {
    const r = await rpc.imports.createRemoteImport({ ...W(wsId), spec: { ...spec, connectionId: optBig(spec.connectionId) } })
    return toImportPreview(must(r.preview, 'preview'))
  },
  refreshSource: async (wsId: number, id: number) =>
    must((await rpc.catalog.refreshSource({ ...W(wsId), sourceId: big(id) })).source, 'source'),

  analyses: async (wsId: number) => (await rpc.analysis.listAnalyses(W(wsId))).analyses,
  createAnalysis: async (wsId: number, a: { name: string; sql: string; materialization: Materialization; cellId?: number }) => {
    const r = await rpc.analysis.createAnalysis({ ...W(wsId), name: a.name, sql: a.sql, materialization: MATERIALIZATION[a.materialization], cellId: optBig(a.cellId) })
    return must(r.analysis, 'analysis')
  },
  /** cellId: the notebook cell sql comes from; the server refuses SQL that reads other cells there. */
  updateAnalysis: async (wsId: number, id: number, a: { sql?: string; materialization?: Materialization; cellId?: number }) => {
    const materialization = a.materialization ? MATERIALIZATION[a.materialization] : commonPb.Materialization.UNSPECIFIED
    return must((await rpc.analysis.updateAnalysis({ ...W(wsId), analysisId: big(id), sql: a.sql, materialization, cellId: optBig(a.cellId) })).analysis, 'analysis')
  },
  refreshAnalysis: async (wsId: number, id: number) =>
    must((await rpc.analysis.refreshAnalysis({ ...W(wsId), analysisId: big(id) })).analysis, 'analysis'),
  /** Owners only; null clears the status. The note goes with a status. */
  setAnalysisStatus: async (wsId: number, id: number, status: AnalysisStatus, note = '') => {
    const r = await rpc.analysis.setAnalysisStatus({
      ...W(wsId),
      analysisId: big(id),
      status: status ? ANALYSIS_STATUS[status] : commonPb.AnalysisStatus.UNSPECIFIED,
      note,
    })
    return must(r.analysis, 'analysis')
  },
  renameAnalysis: async (wsId: number, id: number, name: string) =>
    must((await rpc.analysis.renameAnalysis({ ...W(wsId), analysisId: big(id), name })).analysis, 'analysis'),
  table: async (wsId: number, name: string) => must((await rpc.catalog.getTable({ ...W(wsId), name })).table, 'table'),
  profileTable: async (wsId: number, name: string): Promise<TableProfile> => {
    const p = await rpc.catalog.profileTable({ ...W(wsId), name })
    return { ...p, columns: p.columns.map(toColumnProfile) }
  },
  refreshTable: async (wsId: number, name: string) => ({ message: (await rpc.catalog.refreshTable({ ...W(wsId), name })).message }),
  scheduleTable: async (wsId: number, name: string, everyMinutes: number | null): Promise<RefreshSchedule> => {
    const { schedule } = await rpc.catalog.scheduleTable({ ...W(wsId), name, everyMinutes: und(everyMinutes) })
    return schedule ?? { everyMinutes: null, lastAttemptAt: null, lastError: null }
  },
  /** Sets the note on a table (column null) or one of its columns; '' clears it. */
  setTableNote: async (wsId: number, table: string, column: string | null, description: string) =>
    must((await rpc.catalog.setTableNote({ ...W(wsId), table, column: und(column), description })).table, 'table'),
  deleteTable: async (wsId: number, name: string, cascade = false) =>
    ({ dropped: (await rpc.catalog.deleteTable({ ...W(wsId), name, cascade })).dropped }),
  setTableEditable: async (wsId: number, name: string, editable: boolean) =>
    must((await rpc.catalog.setTableEditable({ ...W(wsId), name, editable })).table, 'table'),
  createReferenceTable: async (wsId: number, name: string, columns: { name: string; type: string }[]) =>
    must((await rpc.catalog.createReferenceTable({ ...W(wsId), name, columns })).table, 'table'),
  referenceRows: async (wsId: number, name: string): Promise<ReferenceGrid> => {
    const r = await rpc.catalog.getReferenceRows({ ...W(wsId), name })
    return {
      columns: r.columns,
      rows: r.rows.map((row) => ({ key: row.key, values: row.values.map((v) => v.value) })),
      maxRows: r.maxRows,
      columnTypes: r.columnTypes,
    }
  },
  editReferenceTable: async (wsId: number, name: string, ops: ReferenceOp[]): Promise<ReferenceEditResult> => {
    const r = await rpc.catalog.editReferenceTable({ ...W(wsId), name, ops: ops.map(referenceOp) })
    return { errors: r.errors, insertedKeys: r.insertedKeys, edits: r.edits.map(referenceEdit) }
  },
  addReferenceColumn: async (wsId: number, name: string, column: string, type: string) =>
    must((await rpc.catalog.addReferenceColumn({ ...W(wsId), name, column: { name: column, type } })).table, 'table'),
  referenceEdits: async (wsId: number, name: string, limit = 0) =>
    (await rpc.catalog.listReferenceEdits({ ...W(wsId), name, limit })).edits.map(referenceEdit),
  revertReferenceEdit: async (wsId: number, name: string, editId: number) => {
    const r = await rpc.catalog.revertReferenceEdit({ ...W(wsId), name, editId: big(editId) })
    return { errors: r.errors, edits: r.edits.map(referenceEdit) }
  },
  lineage: async (wsId: number): Promise<Lineage> => rpc.catalog.getLineage(W(wsId)),
  macros: async (wsId: number) => (await rpc.catalog.listMacros(W(wsId))).macros,
  /** Case-insensitive substrings; every word must match, quoted text is one phrase. Name matches first. */
  search: async (wsId: number, query: string, limit = 0) => (await rpc.catalog.searchWorkspace({ ...W(wsId), query, limit })).hits,
  /** Editors; an empty description clears the note. */
  setMacroNote: async (wsId: number, name: string, description: string) =>
    must((await rpc.catalog.setMacroNote({ ...W(wsId), name, description })).macro, 'macro'),

  /** table '' lists every table's checks. */
  checks: async (wsId: number, table = ''): Promise<DataCheck[]> => (await rpc.checks.listChecks({ ...W(wsId), table })).checks,
  /** Editors. Runs it once before answering. */
  addCheck: async (wsId: number, c: NewCheck) => must((await rpc.checks.addCheck({ ...W(wsId), check: checkDefinition(c) })).check, 'check'),
  /** Editors. Its table can't change; runs it again. */
  updateCheck: async (wsId: number, id: number, c: NewCheck) =>
    must((await rpc.checks.updateCheck({ ...W(wsId), id: big(id), check: checkDefinition(c) })).check, 'check'),
  removeCheck: async (wsId: number, id: number) => void (await rpc.checks.removeCheck({ ...W(wsId), id: big(id) })),
  /** Editors: one check (id), else a table's checks, else every check. */
  runChecks: async (wsId: number, target: { id?: number; table?: string }) => {
    const r = await rpc.checks.runChecks({ ...W(wsId), id: optBig(target.id), table: target.table ?? '' })
    return { checks: r.checks, summary: r.summary }
  },
  /** Newest first; limit 0: all kept (at most 50). */
  checkRuns: async (wsId: number, checkId: number, limit = 0): Promise<CheckRun[]> =>
    (await rpc.checks.listCheckRuns({ ...W(wsId), checkId: big(checkId), limit })).runs,
  /** Owners; null when there is none. */
  checkWebhook: async (wsId: number): Promise<CheckWebhook | null> => (await rpc.checks.getCheckWebhook(W(wsId))).webhook,
  /** Owners. url '' removes the webhook; secret undefined keeps the current one, '' removes it. */
  setCheckWebhook: async (wsId: number, url: string, secret?: string): Promise<CheckWebhook | null> =>
    (await rpc.checks.setCheckWebhook({ ...W(wsId), url, secret })).webhook,
  /** Owners. Posts a test delivery now; the outcome is on the returned webhook. */
  testCheckWebhook: async (wsId: number) => must((await rpc.checks.testCheckWebhook(W(wsId))).webhook, 'webhook'),

  connections: async (wsId: number) => (await rpc.connection.listConnections(W(wsId))).connections,
  createConnection: async (wsId: number, c: NewConnection) =>
    must((await rpc.connection.createConnection({ ...W(wsId), ...c })).connection, 'connection'),
  deleteConnection: async (wsId: number, id: number) => void (await rpc.connection.deleteConnection({ ...W(wsId), connectionId: big(id) })),
  connectionTables: async (wsId: number, id: number) =>
    (await rpc.connection.listConnectionTables({ ...W(wsId), connectionId: big(id) })).tables,
  discardImport: async (wsId: number, id: string) => void (await rpc.imports.discardImport({ ...W(wsId), draftId: id })),

  notebooks: async (wsId: number): Promise<NotebookList> => rpc.notebook.listNotebooks(W(wsId)),
  createNotebook: async (wsId: number, title?: string, folderId?: number | null) =>
    must((await rpc.notebook.createNotebook({ ...W(wsId), title, folderId: optBig(folderId) })).notebook, 'notebook'),
  notebook: async (wsId: number, id: number): Promise<Notebook> => {
    const r = await rpc.notebook.getNotebook({ ...W(wsId), notebookId: big(id) })
    return { ...must(r.notebook, 'notebook'), cells: r.cells }
  },
  renameNotebook: async (wsId: number, id: number, title: string) =>
    must((await rpc.notebook.updateNotebook({ ...W(wsId), notebookId: big(id), title })).notebook, 'notebook'),
  moveNotebook: async (wsId: number, id: number, folderId: number | null) =>
    must((await rpc.notebook.moveNotebook({ ...W(wsId), notebookId: big(id), folderId: optBig(folderId) })).notebook, 'notebook'),
  notebookHistory: async (wsId: number, id: number) =>
    (await rpc.notebook.getHistory({ ...W(wsId), notebookId: big(id) })).revisions,
  /** Which SQL cells each SQL cell of the notebook reads by name, by position. */
  cellDependencies: async (wsId: number, id: number): Promise<CellDependencies[]> =>
    (await rpc.notebook.getCellDependencies({ ...W(wsId), notebookId: big(id) })).cells,
  restoreRevision: async (wsId: number, id: number, revision: number) =>
    must((await rpc.notebook.restoreRevision({ ...W(wsId), notebookId: big(id), revisionId: big(revision) })).cell, 'cell'),
  /** Replaces every parameter value of the notebook. */
  setNotebookParams: async (wsId: number, id: number, params: Record<string, string>) =>
    must((await rpc.notebook.updateNotebook({ ...W(wsId), notebookId: big(id), params: { values: params } })).notebook, 'notebook'),
  deleteNotebook: async (wsId: number, id: number) => void (await rpc.notebook.deleteNotebook({ ...W(wsId), notebookId: big(id) })),

  /** Without a parent, at the top level. */
  createFolder: async (wsId: number, name: string, parentId?: number | null) =>
    must((await rpc.notebook.createFolder({ ...W(wsId), name, parentId: optBig(parentId) })).folder, 'folder'),
  renameFolder: async (wsId: number, id: number, name: string) =>
    must((await rpc.notebook.renameFolder({ ...W(wsId), folderId: big(id), name })).folder, 'folder'),
  /** Puts the folder, with everything in it, inside another folder or (null) at the top level. */
  moveFolder: async (wsId: number, id: number, parentId: number | null) =>
    must((await rpc.notebook.moveFolder({ ...W(wsId), folderId: big(id), parentId: optBig(parentId) })).folder, 'folder'),
  /** Its notebooks and subfolders move up to its parent. */
  deleteFolder: async (wsId: number, id: number) => void (await rpc.notebook.deleteFolder({ ...W(wsId), folderId: big(id) })),

  addCell: async (wsId: number, nb: number, kind: CellKind, position?: number, content?: string, config?: object) => {
    const r = await rpc.notebook.addCell({
      ...W(wsId),
      notebookId: big(nb),
      kind: CELL_KIND[kind],
      position,
      content,
      config: config ? toStruct(config) : undefined,
    })
    return must(r.cell, 'cell')
  },
  updateCell: async (wsId: number, nb: number, cell: number, patch: { content?: string; config?: object; name?: string }) => {
    const r = await rpc.notebook.updateCell({
      ...W(wsId),
      notebookId: big(nb),
      cellId: big(cell),
      content: patch.content,
      name: patch.name,
      config: patch.config ? toStruct(patch.config) : undefined,
    })
    return must(r.cell, 'cell')
  },
  deleteCell: async (wsId: number, nb: number, cell: number) =>
    void (await rpc.notebook.deleteCell({ ...W(wsId), notebookId: big(nb), cellId: big(cell) })),
  reorderCells: async (wsId: number, nb: number, orderedIds: number[]) =>
    (await rpc.notebook.reorderCells({ ...W(wsId), notebookId: big(nb), orderedIds: orderedIds.map(big) })).cells,

  /** `cellId`: the SQL is that notebook cell's, so the cells it reads by name are compiled in. */
  estimateQuery: async (wsId: number, sql: string, params?: Record<string, string>, cellId?: number): Promise<QueryEstimate> =>
    rpc.query.estimateQuery({ ...W(wsId), sql, params: params ?? {}, cellId: optBig(cellId) }),
  /** What keeps SQL from running, without running it. `cellId` as for estimateQuery. */
  checkQuery: async (wsId: number, sql: string, cellId?: number, signal?: AbortSignal): Promise<QueryProblem[]> =>
    (await rpc.query.checkQuery({ ...W(wsId), sql, cellId: optBig(cellId) }, { signal })).problems,
  cancelQuery: async (wsId: number, queryId: string) => void (await rpc.query.cancelQuery({ ...W(wsId), queryId })),

  cubes: async (wsId: number) => (await rpc.cube.listCubes(W(wsId))).cubes,
  cube: async (wsId: number, name: string) => must((await rpc.cube.getCube({ ...W(wsId), name })).cube, 'cube'),
  /** Checks YAML without saving it; `name` is the cube it is a new version of (unset for a new cube). */
  validateCube: async (wsId: number, yaml: string, name?: string) => {
    const r = await rpc.cube.validateCube({ ...W(wsId), yaml, name })
    return { problems: r.problems, cube: r.cube }
  },
  /** Warnings: pre-aggregations that couldn't be built (the cube is saved). */
  createCube: async (wsId: number, yaml: string) => {
    const r = await rpc.cube.createCube({ ...W(wsId), yaml })
    return { cube: must(r.cube, 'cube'), warnings: r.warnings }
  },
  updateCube: async (wsId: number, name: string, yaml: string) => {
    const r = await rpc.cube.updateCube({ ...W(wsId), name, yaml })
    return { cube: must(r.cube, 'cube'), warnings: r.warnings }
  },
  /** Warnings: notebooks with cells querying it. */
  deleteCube: async (wsId: number, name: string) => ({ warnings: (await rpc.cube.deleteCube({ ...W(wsId), name })).warnings }),
  refreshPreAggregation: async (wsId: number, cube: string, name: string) => {
    const r = await rpc.cube.refreshPreAggregation({ ...W(wsId), cube, name })
    return { message: r.message, cube: must(r.cube, 'cube') }
  },
  /** The SQL (and params) for a cube query: a structured query, or a cube cell's JSON. draftYaml compiles against an unsaved model. */
  compileCubeQuery: async (wsId: number, query: CubeQuery | string, draftYaml?: string): Promise<CompiledCubeQuery> =>
    rpc.cube.compileCubeQuery({
      ...W(wsId),
      query: typeof query === 'string' ? { case: 'json', value: query } : { case: 'cubeQuery', value: fromCubeQuery(query) },
      draftYaml,
    }),

  entityRegistry: async (wsId: number): Promise<EntityRegistry> => rpc.entity.getEntityRegistry(W(wsId)),
  /** Editors: the built-in ISO countries, aliases, EU and ASEAN, where missing. */
  seedEntities: async (wsId: number) => must((await rpc.entity.seedEntities(W(wsId))).added, 'added'),
  putEntity: async (wsId: number, code: string, name: string, kind: EntityKind) =>
    must((await rpc.entity.putEntity({ ...W(wsId), code, name, kind })).entity, 'entity'),
  deleteEntity: async (wsId: number, code: string) => void (await rpc.entity.deleteEntity({ ...W(wsId), code })),
  /** source: the cube or table the alias holds for; null for any source. */
  addEntityAlias: async (wsId: number, code: string, alias: string, source: string | null = null) =>
    void (await rpc.entity.addEntityAlias({ ...W(wsId), code, alias, source: und(source) })),
  deleteEntityAlias: async (wsId: number, alias: string, source: string | null = null) =>
    void (await rpc.entity.deleteEntityAlias({ ...W(wsId), alias, source: und(source) })),
  putEntityGroup: async (wsId: number, name: string, title: string) =>
    must((await rpc.entity.putEntityGroup({ ...W(wsId), name, title })).group, 'group'),
  deleteEntityGroup: async (wsId: number, name: string) => void (await rpc.entity.deleteEntityGroup({ ...W(wsId), name })),
  /** Years are inclusive; null is open-ended. */
  addGroupMember: async (wsId: number, group: string, code: string, fromYear: number | null, toYear: number | null) =>
    void (await rpc.entity.addGroupMember({ ...W(wsId), group, code, fromYear: und(fromYear), toYear: und(toYear) })),
  removeGroupMember: async (wsId: number, group: string, code: string) =>
    void (await rpc.entity.removeGroupMember({ ...W(wsId), group, code })),
  importEntities: async (wsId: number, csv: string) => {
    const r = await rpc.entity.importEntities({ ...W(wsId), csv })
    return { shape: r.shape, added: must(r.added, 'added') }
  },
  /** The names in table.column the registry doesn't resolve, with suggestions; add (editors) accepts single suggestions. */
  matchEntities: async (wsId: number, table: string, column: string, add = false): Promise<EntityMatch> =>
    rpc.entity.matchEntities({ ...W(wsId), table, column, add }),
}
