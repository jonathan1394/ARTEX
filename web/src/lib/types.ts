// Modelo de dominio de ARTEX: tipos usados en toda la interfaz.
// Derivado de la especificación funcional (sección 7: formas de los datos clave).

export type TaskStatus = "created" | "queued" | "running" | "paused" | "done" | "failed" | "timeout";
export type EngineMode = "exploring" | "paused" | "stalled" | "idle";

export interface Task {
  id: string;
  name?: string; // nombre opcional de la tarea; vacío/ausente = sin nombre, y al mostrarla se recurre a la descripción
  category_id?: number;
  category_name?: string;
  pinned?: boolean;
  pinned_at?: string | null;
  description: string;
  goal: string;
  status: TaskStatus;
  created_at: string;
  created_unix?: number; // created_at en segundos unix (para calcular la duración de la ejecución)
  completed_at?: string; // hora de fin en RFC3339 (done/failed); "" si no ha terminado
  completed_unix?: number; // completed_at en segundos unix (0/undef si no ha terminado)
  last_activity_unix?: number; // segundos unix de la última actividad (0/undef si no hay)
  paused?: boolean;
  queued?: boolean;
  active?: boolean;
  in_flight?: number;
  findings?: { critical: number; high: number; medium: number; low: number }; // cantidad de vulnerabilidades registradas (por nivel de severidad)
  last_activity?: string;
  stalled?: boolean;
  goals_total?: number;
  goals_met?: number;
  engine_mode?: EngineMode;
  tokens?: TokenTotal; // consumo de tokens de toda la tarea
  llm_profile_id?: number; // perfil de LLM usado; ausente = perfil predeterminado
  llm_profile_ids?: number[]; // cadena ordenada de conmutación por error a nivel de tarea
  active_llm_profile_id?: number; // perfil que usará la próxima llamada al LLM
  llm_failover_state?: "default" | "ready" | "chain_exhausted" | string;
  llm_failover_reason?: string;
  source_task_ids?: string[]; // tareas relacionadas directamente, heredadas como contexto de solo lectura
  archive_blocked_by_task_id?: string; // dependiente directo vivo que debe archivarse primero
  company_ids?: number[]; // alcances de empresa asociados; los activos actuales de la empresa se suman a la tarea al crearla
  coverage_enabled?: boolean; // interruptor de la cobertura de activos (se fija al crear, activado por defecto); false = no se calcula ni se muestra
}

export interface TaskCategory {
  id: number;
  name: string;
  task_count: number;
  created_at: string;
  updated_at: string;
}

export interface TaskTemplate {
  id: number;
  name: string;
  description: string;
  goal: string;
  category_id?: number | null; // categoría predefinida; null/ausente = ninguna
  intercept_rules?: AssetInterceptRuleInput[]; // reglas de bloqueo/permiso predefinidas a nivel de tarea
  created_at: string;
  updated_at: string;
}

export interface DeleteTaskOptions {
  delete_assets: boolean;
  delete_traffic: boolean;
  delete_files: boolean;
  delete_findings: boolean;
  delete_llm_records: boolean;
}

export interface DeleteTaskResult {
  deleted: string;
  assets_deleted: number;
  assets_detached: number;
  traffic_deleted: number;
  files_deleted: boolean;
  findings_deleted: number;
  llm_records_deleted: number;
  cleanup_warning?: string;
}

export type TaskArchiveState =
  | "archive_queued"
  | "archiving"
  | "archive_failed"
  | "ready"
  | "restore_queued"
  | "restoring"
  | "restore_failed"
  | "delete_queued"
  | "deleting"
  | "delete_failed";

export interface TaskArchiveTokenStats {
  calls?: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
}

export interface TaskArchive {
  id: number;
  task_id: number;
  state: TaskArchiveState;
  phase: string;
  progress: number;
  error?: string;
  warnings?: string[];
  format_version: number;
  sha256?: string;
  original_size: number;
  compressed_size: number;
  task_name: string;
  task_description: string;
  task_goal: string;
  original_status: TaskStatus;
  category_id?: number;
  category_name?: string;
  source_task_ids: number[];
  remaining_timeout_seconds: number;
  data_counts: Record<string, number>;
  aggregate_stats: {
    tokens?: TaskArchiveTokenStats;
    skills?: Record<string, number>;
    tools?: Record<string, number>;
    findings?: Record<string, number>;
  };
  archived_at?: string;
  requested_at: string;
  created_at: string;
  updated_at: string;
}

export interface TaskArchivePage {
  items: TaskArchive[];
  total: number;
  page: number;
  size: number;
}

export interface ArchiveBatchItem {
  id: string;
  archive_id?: number;
  ok: boolean;
  queued: boolean;
  error?: string;
}

// ---- Grafo de activos (global, compartido entre tareas) ----
export type AssetType =
  | "company"
  | "domain"
  | "ip"
  | "port"
  | "service"
  | "site"
  | "endpoint"
  | "parameter"
  | "tech"
  | "credential"
  | "data";

export type NodeState = "observed" | "confirmed" | "tombstoned";

export interface AssetNode {
  id: string;
  type: AssetType;
  name: string;
  key: string; // nkey
  value?: string;
  company_id?: string; // id del activo empresa al que pertenece; vacío = sin empresa
  state: NodeState;
  confidence: number; // 0..1
  attrs?: Record<string, unknown>;
  first_seen: string;
  last_seen: string;
}

export type AssetRel =
  | "owns"
  | "resolves"
  | "exposes"
  | "runs"
  | "serves"
  | "has_endpoint"
  | "has_param"
  | "fingerprinted"
  | "authenticates_as"
  | "reachable"
  | "has_subdomain";

export interface Edge {
  src: string;
  dst: string;
  rel: AssetRel | ExploreRel;
}

// Vista de activos de una tarea: enriquecida en el servidor y paginada.
export interface TaskAssetRef {
  id: string;
  name?: string;
  key: string;
  attrs?: Record<string, unknown>;
}

export interface TaskAssetItem extends AssetNode {
  techs?: TaskAssetRef[];
  auth?: TaskAssetRef[];
  params?: TaskAssetRef[];
}

export interface TaskAssetView {
  counts: Record<string, number>;
  total: number;
  items: TaskAssetItem[];
}

// ---- Nuevo modelo unificado de activos (backend nuevo) ----
export type NewAssetType = "root_domain" | "ip" | "subdomain" | "app" | "service" | "endpoint";

export interface Asset {
  id: number;
  type: NewAssetType;
  company_id?: number;
  task_ids: number[];
  domain?: string;
  root_domain?: string;
  ip?: string;
  c_segment?: string;
  port?: number;
  icp?: string;
  bound_domains?: string[];
  open_ports?: { port: number; service?: string }[];
  record_type?: string;
  record_value?: string[] | string;
  bundle_id?: string;
  app_name?: string;
  category?: string;
  app_description?: string;
  app_icp?: string;
  url?: string;
  service_type?: string;
  service_name?: string;
  favicon_mmh3?: string;
  status_code?: number;
  content_length?: number;
  page_title?: string;
  technologies?: string[];
  auth?: Record<string, unknown>[];
  method?: string;
  params?: Record<string, unknown>[];
  extra?: Record<string, unknown>;
  last_seen: string;
  task_source?: string;
  task_source_summary?: string;
  task_source_node_id?: number;
}

export interface IntentAsset {
  intent_id: number | string;
  asset_id: number;
  type: NewAssetType;
  label: string;
  source: string;
  source_summary: string;
  source_node_id?: number;
  source_task_id: number;
  inherited: boolean;
}

export interface TaskAssetMutation {
  requested: number;
  attached: number;
  existing: number;
}

export interface TaskAssetScopeMutation {
  requested: number;
  assets_linked: number;
  assets_existing: number;
  scopes_added: number;
  scopes_existing: number;
}

// ---- Mapa de cobertura de activos (por tarea) ----
// Un nodo del «Mapa de cobertura de activos» con layout dirigido por fuerzas. key es única:
// activo="a:<id>", empresa="c:<id>", dominio raíz sin fila de activo="r:<domain>". Los que tienen
// in_scope=false son nodos grises de contexto que solo sirven para las conexiones.
export interface CoverageGraphNode {
  key: string;
  kind: "company" | "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint";
  label: string;
  tested: boolean;
  in_scope: boolean;
  asset_id?: number;
  company_id?: number;
  domain?: string;
  root_domain?: string;
  ip?: string;
  url?: string;
  port?: number;
  service_type?: string;
  app_name?: string;
  page_title?: string;
  status_code?: number;
}

export interface CoverageGraphEdge {
  src: string;
  dst: string;
}

export interface CoverageGraphData {
  nodes: CoverageGraphNode[];
  edges: CoverageGraphEdge[];
}

// Intenciones/hechos/hallazgos a los que se asocia un activo en el grafo de exploración de esta tarea
// (para el panel de los nodos del mapa de cobertura).
export interface CoverageAssetRef {
  id: number;
  kind: string;
  state: string;
  summary: string;
  source_task_id?: string;
  inherited?: boolean;
}
export interface CoverageAssetRefs {
  intents: CoverageAssetRef[];
  facts: CoverageAssetRef[];
  findings: CoverageAssetRef[];
}

// ---- Administrador de archivos del espacio de trabajo (workDir) ----
export interface WorkspaceEntry {
  name: string;
  path: string; // relativa al espacio de trabajo, con barras normales (/)
  dir: boolean;
  size: number;
  mtime: number; // milisegundos unix
}
export interface WorkspaceListing {
  path: string;
  entries: WorkspaceEntry[];
}
export interface WorkspaceFile {
  path: string;
  size: number;
  binary: boolean;
  too_large?: boolean;
  content?: string;
}

// Una entrada del alcance de prueba de la tarea (denominador de la cobertura + límite de la
// autorización).
export interface TaskScopeRow {
  id: number;
  task_id: number;
  kind: "company" | "root_domain" | "subdomain" | "ip" | "cidr" | "icp" | "keyword";
  company_id?: number;
  company_name?: string; // lo resuelve el backend con JOIN companies; solo tiene valor con kind=company
  domain?: string;
  net?: string;
  value?: string;
  source: "auto" | "agent" | "manual";
  reason?: string;
}

export type CompanyScopeKind = "domain" | "ip" | "cidr" | "icp" | "keyword";

// Reglas estructuradas del alcance de activos que se envían al agregar una empresa.
export interface CompanyScopeRule {
  kind: CompanyScopeKind;
  value: string;
}

// Resultado de escribir el alcance de activos. errors son las líneas no válidas de este envío;
// warnings son problemas de datos ya existentes, ajenos a este envío, que harían que la pertenencia
// resulte distinta de la esperada (p. ej., activos con un nombre de host en el campo ip).
export interface CompanyScopeMutation {
  added: number;
  skipped: number;
  invalid: number;
  errors?: string[];
  warnings?: string[];
}

// Una regla del alcance de activos de una empresa (única fuente de verdad de la pertenencia).
export interface ScopeRow {
  id: number;
  company_id: number;
  kind: CompanyScopeKind;
  domain?: string; // con valor cuando kind=domain
  net?: string; // con valor cuando kind=ip|cidr
  value?: string; // puede devolverlo directamente el backend cuando kind=icp|keyword
  raw: string; // entrada original del usuario, para mostrarla y volver a rellenar el formulario
  reason?: string;
}

// Empresa: nodo de activo con type=company + icono + conteo de activos + reglas del alcance de
// activos.
export interface Company {
  id: number;
  name: string;
  logo?: string; // URL de un icono remoto; si está vacía, el frontend usa la inicial del nombre
  asset_count: number;
  scope?: ScopeRow[];
}

// ---- Grafo de exploración (por tarea) ----
export type ExploreKind = "task" | "begin" | "goal" | "intent" | "fact" | "finding" | "hint" | "digest";
export type GoalState = "open" | "met" | "abandoned";
export type IntentState = "open" | "running" | "paused" | "done" | "blocked" | "exhausted" | "stopped";
export type FindingState = "confirmed" | "dismissed";
export type HintState = "active" | "consumed";
export type ExploreRel = "spawns" | "derived_from" | "yields" | "proves" | "covers";

export interface TaskNode {
  id: string;
  type: ExploreKind;
  payload?: string;
  priority: number; // 0..10
  state: string; // GoalState | IntentState | FindingState | HintState
  origin: string;
  ts: string;
  source_task_id?: string;
  inherited?: boolean;
  delete_reason?: string; // motivo del borrado lógico de la intención (state='deleted')
}

// Una página del tablero de transmisión: nodos paginados por orden de creación + las aristas de esta
// página + los nodos del otro extremo (refs, indexados por id). Así cada entrada puede explicar «de
// dónde viene y qué produjo» sin tener que traer todo el grafo.
export interface ExplorationNodePage {
  items: TaskNode[];
  total: number;
  page: number;
  size: number;
  edges: Edge[];
  refs: Record<string, TaskNode>;
  // id de nodo → activos anclados a ese nodo (se muestran de paso al expandir en el tablero de
  // transmisión; incluye los nodos de esta página y sus vecinos).
  assets: Record<string, FindingAsset[]>;
}

export interface ExplorationNodeQuery {
  page?: number;
  size?: number;
  kinds?: ExploreKind[];
  states?: string[];
  q?: string;
  order?: "asc" | "desc";
}

// Objetivo para la tarjeta de gestión de objetivos (el backend ya separó payload en text/vulnclass).
export interface TaskGoal {
  id: string;
  text: string;
  vulnclass?: string;
  state: string; // GoalState
  origin?: string;
  ts: string;
}

// Restricción de operación para la tarjeta de gestión de restricciones (allow=permitir /
// deny=prohibir).
export type ConstraintKind = "allow" | "deny";
export interface TaskConstraint {
  id: string;
  kind: ConstraintKind;
  text: string;
  origin?: string;
  ts?: string;
}

// ---- Hallazgos ----
export type Severity = "critical" | "high" | "medium" | "low";

// Estados de gestión de una vulnerabilidad: pendiente / en proceso / confirmada / resuelta /
// corregida / falso positivo / ignorada / duplicada / riesgo aceptado.
export type FindingStatus =
  | "pending"
  | "in_progress"
  | "confirmed"
  | "resolved"
  | "fixed"
  | "false_positive"
  | "ignored"
  | "duplicate"
  | "risk_accepted";

// FindingAsset es un activo vinculado a una vulnerabilidad (label ya viene preparado del backend).
export interface FindingAsset {
  id: string;
  type: string;
  label: string;
}

export interface Finding {
  traffic_count?: number;
  evidence_version?: number;
  report_evidence_version?: number;
  report_stale?: boolean;
  id: string;
  finding_id?: string; // id de fila en la tabla aparte findings, referencia para actualizar el estado (puede faltar en nodos antiguos de la tarea)
  vulnclass: string;
  name?: string; // nombre de la vulnerabilidad; si está vacío, se muestra vulnclass
  severity: Severity;
  status: FindingStatus;
  summary: string;
  evidence: string;
  report?: string; // informe detallado (Markdown); solo lo devuelve el endpoint de detalle, en la lista va vacío
  intent_id?: string;
  param_id?: string;
  task_id?: string;
  task_description?: string;
  source_task_id?: string;
  inherited?: boolean;
  assets?: FindingAsset[];
  ts: string;
}

// FindingsPage es la respuesta paginada en el servidor de la lista de hallazgos.
export interface FindingsPage {
  items: Finding[];
  total: number;
  page: number;
  page_size: number;
}

export interface FindingGroup {
  task_id: string | number | null;
  task_name?: string; // nombre opcional de la tarea; vacío/ausente = sin nombre
  task_description: string;
  task_status: string;
  count: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
  last_found_at: string;
}

export interface FindingGroupsPage {
  items: FindingGroup[];
  total: number;
  finding_total: number;
  page: number;
  page_size: number;
}

export interface FindingDeepenResponse {
  task_id: string;
  intent_id: string;
  state: IntentState;
  queued: boolean;
}

// FindingStats es el agregado de toda la tabla de hallazgos (tarjetas de estadísticas + desplegable
// de tipos de vulnerabilidad); se calcula en el servidor y no depende de la paginación.
export interface FindingStats {
  total: number;
  pending: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
  vulnclasses: string[];
  tasks: FindingTaskOption[];
}

// FindingTaskOption es una opción del desplegable de filtro «por tarea» de la página de hallazgos:
// una tarea con vulnerabilidades (descripción vacía = la tarea fue eliminada y el frontend muestra
// el id) y su cantidad de vulnerabilidades.
export interface FindingTaskOption {
  id: string | number;
  name?: string; // nombre opcional de la tarea; vacío/ausente = sin nombre
  description: string;
  count: number;
}

// FindingQuery son los parámetros de paginación/filtro/orden de la lista de hallazgos.
export interface FindingQuery {
  page: number;
  pageSize: number;
  severity?: "all" | Severity;
  status?: "all" | FindingStatus;
  vulnclass?: string;
  task?: string; // id de la tarea; "all"/vacío = sin filtrar por tarea
  query?: string;
  sort?: "severity" | "time";
  // key del nodo del árbol de activos; elegir un nodo = elegir todo su subárbol. Vacío = sin filtrar
  // por activo.
  assetScope?: string;
}

// ---- Hallazgos por activo (vista de activos) ----
export type FindingAssetKind = "company" | "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint" | "none";

// FindingAssetNode es un nodo del árbol de activos. key tiene la forma a:<id> (activo), c:<id>
// (empresa), r:<domain> (dominio raíz sin fila de activo en la base) o __none__ (sin activo asociado).
export interface FindingAssetNode {
  key: string;
  parent?: string;
  kind: FindingAssetKind;
  label: string;
  asset_id?: number;
  company_id?: number;
  self: number; // hallazgos que cuelgan directamente de este activo
  total: number; // incluye descendientes, sin duplicar hallazgos
  critical: number;
  high: number;
  medium: number;
  low: number;
  last_found_at: string;
}

export interface FindingAssetTree {
  nodes: FindingAssetNode[];
  finding_total: number;
  truncated: boolean;
  dropped_kinds?: string[];
}

// FINDING_UNASSIGNED_ASSET corresponde a db.FindingUnassignedAsset del backend.
export const FINDING_UNASSIGNED_ASSET = "__none__";

// ---- Actividad / sesiones ----
export type ActivityKind =
  | "tool_use"
  | "tool_result"
  | "text"
  | "thinking"
  | "result"
  | "user"
  | "intent" // objetivo de exploración generado por el LLM que encabeza una sesión de worker (sintetizado por la interfaz)
  | "round" // marcador de límite de ronda del planner (lo emite el motor)
  | "usage" // uso acumulado de tokens en vivo (por turno del modelo); no se dibuja
  | "llm_switch" // cambio de LLM automático/manual a nivel de tarea
  | "llm_failover" // evento de auditoría de cambio de proveedor / cadena agotada a nivel de tarea
  | "intercept_request"; // solicitud de aprobación al usuario desde la capa de intercepción

// ChatAttachment es un archivo subido: path es relativo al directorio de trabajo de la sesión/tarea
// (es decir, el CWD del agente).
export interface ChatAttachment {
  name: string;
  path: string;
  size: number;
  abs?: string; // ruta absoluta (se devuelve en subidas temporales con scope=staging; se escribe en la descripción antes de crear la tarea)
}

export interface Activity {
  seq: number;
  intent_id?: string;
  worker: string; // dueño de la sesión: planner | mainagent | work#1 ...
  ts: string;
  kind: ActivityKind;
  tool?: string;
  tool_use_id?: string;
  is_error?: boolean;
  summary: string;
  detail?: string;
  metadata?: {
    llm_transition?: LLMTransition;
  };
  source_task_id?: string;
  inherited?: boolean;
  main_seg?: number; // segmento de conversación del agente principal (solo en filas con worker="mainagent")
  // uso de tokens (presente solo con kind='result')
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
}

export interface LLMAuditProfile {
  id: number;
  name: string;
  format: string;
  model: string;
}

export interface LLMTransition {
  mode: "automatic" | "manual" | "exhausted";
  reason: string;
  previous?: LLMAuditProfile;
  next?: LLMAuditProfile;
}

export interface TaskLLMResolution {
  profile_id?: number;
  name: string;
  format: string;
  model: string;
  source: "task_chain" | "agent_binding" | "global_profile" | "environment" | "global";
  available: boolean;
  reason?: string;
}

export interface TaskLLMResolutions {
  mainagent: TaskLLMResolution;
  planner: TaskLLMResolution;
  worker: TaskLLMResolution;
}

// ---- Disparadores de agentes (programación P3, solo agentes personalizados) ----
export interface AgentTrigger {
  id: number;
  agent_key: string;
  enabled: boolean;
  interval_sec: number; // programado: cada N segundos (0 = sin programar)
  on_finding: boolean; // se activa cuando cualquier tarea descubre un finding
  on_goal_met: boolean; // se activa cuando cualquier tarea cumple un objetivo
  on_task_timeout: boolean; // se activa cuando cualquier tarea agota su tiempo
  on_tool_call: boolean; // se activa cuando se llama a una herramienta elegida (al terminar de ejecutarse)
  on_task_create: boolean; // se activa cuando se crea cualquier tarea
  interval_message: string; // mensaje de usuario propio de cada condición de disparo
  finding_message: string;
  goal_message: string;
  task_timeout_message: string;
  tool_call_message: string;
  task_create_message: string;
  tool_names: string[]; // keys de las herramientas elegidas para on_tool_call (al menos una)
  last_fire?: string;
}

// ---- Conversaciones (página de chat) ----
export interface ActiveFindingRetest {
  id: number;
  finding_id: string;
  conversation_id: number;
  status: "pending" | "running";
}

export interface FindingRetest {
  id: number;
  finding_id: number;
  conversation_id: number | null;
  status: "pending" | "running" | "completed" | "failed" | "stopped";
  verdict: "" | "reproduced" | "fixed" | "inconclusive";
  notes: string;
  summary: string;
  evidence: string;
  error: string;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
}

export interface Conversation {
  id: number;
  running?: boolean; // estado en vivo del servidor, se devuelve con la lista de conversaciones
  agent_key: string;
  title: string;
  llm_profile_id?: number;
  pinned?: boolean;
  pinned_at?: string | null;
  created_at: string;
  updated_at: string;
}

// ---- Registros del backend (página /logs) ----
export interface LogLine {
  seq: number;
  db_id?: number; // server_logs.id; presente en las líneas persistidas en la base de datos
  ts: string;
  level: "info" | "warn" | "error";
  tag: string;
  text: string;
}

export type SessionRole = "mainagent" | "planner" | "worker" | "system";
export type SessionStatus = "running" | "paused" | "done" | "blocked" | "exhausted" | "pending" | "stopped" | "deleted";

// Agregado diario de tokens (GET /api/tokens/daily).
export interface DailyTokenBucket {
  date: string; // "YYYY-MM-DD"
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// Uso de tokens por worker (GET /api/exploration/tokens).
export interface TokenUsage {
  worker: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface SessionTokenUsage {
  session: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface BatchControlItem {
  id: string;
  ok: boolean;
  status?: string;
  queued?: boolean;
  error?: string;
}

// Resultado por tarea del cambio de categoría en lote. Solo puede fallar porque la tarea ya fue
// eliminada; la escritura de la categoría en sí es atómica.
export interface BatchCategoryItem {
  id: string;
  ok: boolean;
  error?: string;
}

// Agregado de tokens de toda la tarea (todos los agentes).
export interface TokenTotal {
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// Gasto global de tokens por perfil, según el registro llm_usage (GET /api/tokens/usage).
export interface ProfileUsage {
  profile_name: string;
  calls: number;
  tasks: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// Un grupo de tokens (perfil, día UTC) para el gráfico diario del panel (fuente nueva).
export interface ProfileDayUsage {
  profile_name: string;
  date: string; // YYYY-MM-DD
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
}

// Respuesta de GET /api/tokens/usage: la vista de tokens "nueva" (llm_usage) del panel.
export interface UsageStats {
  by_profile: ProfileUsage[];
  daily: ProfileDayUsage[];
}

// Uso de tokens por modelo de una tarea (GET /api/llm/records/by-model), según el registro de
// medición llm_usage, siempre activo. calls = cantidad de llamadas al LLM con este modelo.
export interface ModelTokenStat {
  model: string;
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface Session {
  id: string;
  role: SessionRole;
  title: string;
  status: SessionStatus;
  live: boolean;
  last_activity: string;
  intent_id?: string;
  source_task_id?: string;
  inherited?: boolean;
  seg?: number; // sesión del agente principal: qué segmento de conversación (0 = original)
}

// ---- Seguridad ----
export interface AuditEntry {
  ts: string;
  tool: string;
  action: "allow" | "block";
  reason?: string;
  command?: string;
}

export interface Audit {
  entries?: AuditEntry[];
  attributions?: Record<string, number>;
}

// ---- Tráfico ----
export interface TrafficExchange {
  id: string;
  ts: string;
  host: string;
  method: string;
  url: string;
  status: number;
  content_type: string;
  resp_len: number;
}

export interface TrafficResp {
  enabled: boolean;
  proxy?: string;
  count?: number; // total global (sin filtrar)
  total?: number; // filas que coinciden con el filtro actual (para la paginación)
  page?: number;
  size?: number;
  exchanges?: TrafficExchange[];
  gaps?: TrafficGap[]; // hosts con períodos que no se registraron
}

export interface TrafficGap {
  host: string;
  since: number; // milisegundos unix
  until: number;
  active: boolean;
  failures: number;
}

// Petición/respuesta originales completas de un intercambio (carga diferida al elegir la fila).
export interface TrafficDetail {
  req: string;
  resp: string;
}

// Un host distinto registrado, con su cantidad de intercambios (selector de objetivo).
export interface TrafficHost {
  host: string;
  count: number;
}

// ---- Ajustes de la aplicación (interruptores en tiempo de ejecución) ----
export interface Settings {
  traffic_capture: boolean;
  agent_traffic_binding: boolean; // el agente vincula automáticamente evidencia de tráfico, desactivado por defecto; no afecta los vínculos manuales
  llm_record: boolean; // interruptor de grabación de LLM (desactivado por defecto); apagado, no se registra ninguna llamada al LLM
  // Búsqueda web. brave_key_set / tavily_key_set indican si hay una clave guardada (los valores nunca
  // se devuelven). En PUT, envía el campo correspondiente para fijarla/borrarla.
  web_search_enabled: boolean;
  web_search_backend: string; // "ddgs" | "brave-free" | "tavily" | "deepseek"
  brave_key_set: boolean;
  tavily_key_set: boolean;
  // solo escritura: se envía únicamente en PUT para guardar/borrar la clave.
  brave_search_api_key?: string;
  tavily_search_api_key?: string;
  // Proxy de salida independiente (http/https/socks5) para acceder a los endpoints de búsqueda; no
  // tiene relación con el proxy MITM que registra el tráfico. Vacío = conexión directa.
  web_search_proxy?: string;
  // Proxy de salida global (http/https/socks5, admite user:pass); por él pasa todo el tráfico hacia
  // los objetivos. Con la captura de tráfico activada hace de upstream del MITM; con la captura
  // desactivada se inyecta directo en bash/WebFetch del agente. Vacío = conexión directa.
  global_proxy?: string;
  python_interpreter?: string; // ruta del intérprete de python para las herramientas de script personalizadas (vacío = se detecta en tiempo de ejecución)
  workers?: number; // cantidad de agentes de trabajo en paralelo (3 por defecto); aplica a las tareas que se inicien después
  // Límite de tareas en paralelo: tope de tareas «en curso» a la vez. Desactivado = sin límite;
  // activado, si al crear una tarea se supera el tope, queda en cola y arranca sola cuando hay lugar.
  task_concurrency_enabled?: boolean; // false por defecto
  task_concurrency_limit?: number; // 5 por defecto al activarlo
  // Rotación de LLM (conmutación por error). Desactivada por defecto; al activarla, los agentes «sin
  // modelo asignado» pasan automáticamente a la siguiente configuración cuando la actual no está
  // disponible (saldo insuficiente/key no válida/límite de velocidad/servicio con fallos).
  llm_pool_enabled?: boolean; // false por defecto
  // Si los agentes/tareas vinculados a una configuración concreta también recurren a la cadena de
  // rotación cuando fallan. Por defecto false = el vínculo es exclusivo.
  llm_pool_bind_fallback?: boolean;
  // Alcance de inyección de las restricciones de operación (todo activado por defecto): agrega las
  // restricciones allow/deny de la tarea al prompt de sistema del agente correspondiente.
  constraints_inject_planner?: boolean;
  constraints_inject_worker?: boolean;
  // Función experimental: compresión de contexto dirigida por el modelo con noa (desactivada por
  // defecto). Al activarla, en los cuatro tipos de agente de la plataforma (planner/worker/agente
  // principal/conversación) noa se encarga de comprimir el contexto en lugar de la compaction
  // integrada; se lee una vez por run y aplica a los run que se inicien después.
  noa_compaction?: boolean;
  // ---- Notificaciones de vulnerabilidades por IM (los canales son recursos aparte, ver /api/notify/*;
  // aquí solo están las tres opciones globales) ----
  notify_enabled?: boolean; // interruptor general de notificaciones, activado por defecto; sirve para cortarlas de golpe en mantenimiento
  notify_public_base_url?: string; // dirección de acceso externo para el enlace al detalle de la vulnerabilidad; vacío = el mensaje va sin enlace
  notify_digest_interval_min?: number; // período del modo resumen (minutos), 30 por defecto
}

// ---- Notificaciones de vulnerabilidades por IM ----

// NotificationFilter son las condiciones de filtro de un canal; todos los campos son opcionales y,
// si faltan, no se filtra. El backend no valida ningún campo: si la configuración está mal formada
// se trata como «coincide» (mejor enviar de más que omitir).
export interface NotificationFilter {
  min_severity?: string; // "" | low | medium | high | critical
  task_ids?: number[]; // vacío = sin límite; si no, debe haber intersección con las tareas de la vulnerabilidad
  asset_ids?: number[]; // vacío = sin límite; si no, debe haber intersección con los activos anclados a la vulnerabilidad
  vulnclass_include?: string[]; // vacío = se recibe todo; si no, el tipo de vulnerabilidad debe contener alguna palabra clave (subcadena, sin distinguir mayúsculas)
  vulnclass_exclude?: string[]; // se excluye si coincide alguna palabra clave (excluir tiene prioridad sobre incluir)
  on_status_change?: boolean; // si también recibe los eventos de cambio de estado de gestión de las vulnerabilidades
}

// NotificationChannel es una instancia de canal. Los campos de config dependen de kind, y al leer,
// los campos de credenciales se reemplazan por un valor enmascarado que empieza con "__masked__":
// devolverlo tal cual significa «no cambiar».
export interface NotificationChannel {
  id: number;
  name: string;
  kind: string;
  enabled: boolean;
  mode: "realtime" | "digest";
  config: Record<string, unknown>;
  filter: NotificationFilter;
  rate_per_min: number;
  created_at: string;
  updated_at: string;
  // secret_keys lo da el backend según el tipo de canal; con eso el frontend dibuja los campos de
  // contraseña y el aviso «vacío = sin cambios», sin fijar en el código nada específico de un canal.
  secret_keys: string[];
}

// NotificationKind son los metadatos del tipo de canal que devuelve /api/notify/meta.
export interface NotificationKind {
  kind: string;
  default_rate_per_min: number;
  secret_keys: string[];
}

export interface NotificationMeta {
  kinds: NotificationKind[];
  enabled: boolean;
  public_base_url: string;
  digest_interval_min: string;
  defaults: { digest_interval_min: number };
  stats: {
    channels: number;
    channels_on: number;
    pending: number;
    failed: number;
    sent_today: number;
    backlog_age_ms: number;
  };
}

// NotificationDelivery es un registro de entrega, para el historial de entregas y el reenvío de las
// fallidas.
export interface NotificationDelivery {
  id: number;
  finding_id: string;
  event_kind: string; // finding_created | finding_status_changed
  channel_id: number;
  channel_name: string;
  channel_kind: string;
  state: "pending" | "sending" | "sent" | "failed" | "skipped";
  attempts: number;
  last_error: string;
  batch_id?: number;
  created_at: string;
  sent_at?: string;
  next_attempt_at: string;
  title: string;
  severity: string;
}

// ---- Configuración de LLM ----
export interface LLMProfile {
  id: string;
  name: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url?: string;
  proxy?: string;
  model: string;
  api_key_hint?: string;
  rate_per_second: number;
  rate_per_minute: number;
  context_window_k?: number;
  // Interruptor de razonamiento (thinking.type): "" = no se envía (predeterminado) | "disabled" =
  // desactivado | "enabled" = activado
  thinking_type?: string;
  // Intensidad de razonamiento: "" = no se envía (predeterminado) | "low"/"medium"/"high"/"xhigh"/"max"
  reasoning_effort?: string;
  is_default: boolean;
  // Prioridad en la rotación: a mayor valor, antes se elige. La configuración activa siempre encabeza
  // la cadena, sin importar este valor.
  priority?: number;
  // true = no sirve como destino de conmutación por error (aun así, un agente/tarea puede vincularla
  // de forma explícita).
  pool_exclude?: boolean;
  // true (predeterminado) = streaming (SSE) | false = sin streaming de verdad (stream:false, se
  // devuelve todo de una vez).
  streaming?: boolean;
  // Tope de salida de una respuesta (token). 0 = no se envía el campo y decide el valor predeterminado
  // del servidor.
  // No confundir con context_window_k: ese es la capacidad total del modelo y solo se usa localmente
  // para el umbral de compresión.
  max_tokens?: number;
  // Qué nombre de campo de la petición lleva el tope; solo tiene sentido con format="openai":
  // "" = max_tokens (predeterminado) | "max_completion_tokens" (lo único que aceptan los modelos de
  // razonamiento de OpenAI)
  max_tokens_field?: string;
  // Nombre de la cabecera de sesión personalizada: si no está vacío, cada petición lleva esa cabecera
  // HTTP, con el session id de la sesión/intención actual como valor. "" = no se envía. Es para
  // gateways que usan la cabecera de session-id para caché de prompts/enrutamiento persistente.
  session_header_key?: string;
  // Reemplazos de reintentos de esta configuración (conexión/respuesta vacía/ventana segura con el
  // mismo proveedor). Vacío/todo en 0 = seguir la política global.
  retry?: LLMRetryOverride;
}

// ---- Política de reintentos de LLM ----
// Los dos controles de una capa de reintentos. En ambos, «0 = sin configurar»:
//   attempts    0 = cantidad predeterminada | -1 = desactiva los reintentos de esta capa | >0 = cantidad
//   interval_ms 0 = espera progresiva exponencial predeterminada | >0 = este intervalo fijo en ms
export interface LLMRetryRule {
  attempts: number;
  interval_ms: number;
}

// Las tres capas que puede reemplazar una configuración de LLM (todas son reintentos «propios del
// endpoint»).
export interface LLMRetryOverride {
  connect: LLMRetryRule; // reintento de conexión: conexión restablecida/tiempo agotado/429/5xx, antes de que empiece el stream
  empty: LLMRetryRule; // reintento por respuesta vacía: terminó sin ningún contenido (solo formato openai)
  stream: LLMRetryRule; // reintento en la ventana segura con el mismo proveedor: repite un stream cortado antes de entregar salida
}

// Política global = valores predeterminados de las tres capas de arriba + dos capas solo globales:
//   breaker cortacircuitos de la rotación (attempts = cuántos fallos transitorios seguidos lo abren,
//           interval_ms = tiempo fijo de enfriamiento)
//   intent  repetición de la intención (se vuelve a ejecutar entera si el worker terminó con
//           model_error)
export interface LLMRetryPolicy extends LLMRetryOverride {
  breaker: LLMRetryRule;
  intent: LLMRetryRule;
}

// ---- Rotación de LLM (conmutación por error) ----
// Posición y estado de salud de una configuración en la cadena de rotación. state:
//   ok       normal
//   degraded tiene fallos seguidos, pero sin llegar al umbral del cortacircuitos
//   tripped  cortacircuitos abierto; se omite durante el enfriamiento (cooldown_secs son los
//            segundos restantes)
export interface LLMPoolMember {
  profile_id: string;
  name: string;
  model: string;
  format: string;
  priority: number;
  active: boolean; // si es la configuración activa actual (siempre encabeza la cadena)
  excluded: boolean; // pool_exclude: no participa en la rotación
  state: "ok" | "degraded" | "tripped";
  fails: number;
  trips: number;
  cooldown_secs: number;
  last_error?: string;
  last_at?: string;
}

export interface LLMPoolStatus {
  enabled: boolean;
  bind_fallback: boolean;
  chain: LLMPoolMember[];
}

// ---- Agentes ----
export interface Agent {
  id: string;
  key: string; // los integrados son goals/planner/mainagent/worker; los personalizados usan la key definida por el usuario
  name: string;
  description?: string;
  role: string;
  builtin: boolean;
  enabled: boolean;
  llm_profile_id?: number | null; // configuración de LLM vinculada; null/ausente = seguir la tarea/sesión/global
  max_turns?: number; // 0 = sin límite
  run_seconds?: number; // tope de tiempo real de una ejecución del worker (segundos); 0 = sin límite
  web_search?: boolean; // si la búsqueda web está activada (sujeta al interruptor global del sistema)
  interactive_shell?: boolean; // si la shell interactiva está activada (familia de herramientas de sesión PTY persistente)
  // Política de procesamiento tras el disparo P3 (solo tiene sentido en agentes personalizados)
  trigger_run_mode?: "serial" | "parallel"; // cola en serie / una sesión en paralelo por cada disparo
  trigger_merge_mode?: "by_task" | "all" | "none"; // solo serial: combinar por tarea / combinar todo / no combinar
  trigger_max_parallel?: number; // solo parallel: tope de ejecuciones en paralelo por agente; 0 = sin límite
  // Cantidad de vínculos (solo la devuelve el endpoint de lista): MCP visibles / Skill visibles /
  // herramientas vinculadas
  mcp_count?: number;
  skill_count?: number;
  tool_count?: number;
}

export interface PromptVar {
  name: string;
  description: string;
  example: string;
  source: "exploration" | "runtime" | "distilled";
}

export interface PromptVersion {
  version: number;
  ts: string;
  note: string;
  template_text: string;
}

export interface AgentDetail {
  agent: Agent;
  prompt: string;
  variables: PromptVar[];
  versions: PromptVersion[];
  visibility: { mcp: number[]; skill: string[] };
  // Configuraciones de LLM que se pueden vincular (para el desplegable «Modelo predeterminado»); el
  // vínculo actual está en agent.llm_profile_id
  llm_profiles?: { id: number; name: string; model: string; is_default: boolean }[];
  wrapup_prompt?: string; // prompt de cierre guardado (vacío = usar el predeterminado integrado)
  wrapup_default?: string; // prompt de cierre predeterminado integrado (placeholder/restaurar el predeterminado)
  wrapup_max_turns?: number; // cantidad de turnos de cierre guardada (0 = usar la predeterminada integrada)
  wrapup_max_turns_default?: number; // cantidad de turnos de cierre predeterminada integrada (para el aviso "0 = N por defecto")
  // Prompt de cierre por tiempo límite de la tarea (solo worker/planner; la sección se muestra solo
  // con task_timeout_wrapup_supported=true)
  task_timeout_wrapup_supported?: boolean;
  task_timeout_wrapup_prompt?: string;
  task_timeout_wrapup_default?: string;
  task_timeout_wrapup_max_turns?: number;
  task_timeout_wrapup_max_turns_default?: number;
}

// ---- MCP ----
export interface MCPServer {
  id: number;
  name: string;
  transport: "stdio" | "http" | "sse";
  command?: string;
  args: string[];
  env: Record<string, string>;
  url?: string;
  enabled: boolean;
  insecure?: boolean; // http: omite la verificación del certificado TLS (servidores con certificado autofirmado)
  tools?: string[]; // mcp_tools_cache (solo los nombres, para el conteo)
}

export interface MCPTool {
  name: string;
  description: string;
}

// ---- Skills ----
// Los campos siguen la especificación abierta de agentskills.io.
// description abarca tanto "qué hace el skill" como "cuándo usarlo".
export interface SkillItem {
  name: string; // clave única = nombre del directorio
  description?: string; // obligatorio según la especificación; abarca qué hace + cuándo usarlo
  license?: string; // opcional: identificador SPDX o texto libre
  compatibility?: string; // opcional: requisitos del entorno
  mcps?: string[]; // nombres de los servidores MCP que este skill habilita al cargarse
  files: string[]; // archivos del directorio del skill
  // Estadísticas de llamadas (registro skill_usage). Un skill nunca llamado: calls=0 y sin last_used.
  calls: number;
  tasks: number; // cantidad de tareas que lo han cargado (no cuentan las sesiones de chat)
  usage_agents: string[]; // keys de los agentes que lo han cargado
  last_used?: string;
}

// SkillCall es una llamada a Skill() (lista de llamadas recientes de un solo skill).
export interface SkillCall {
  ts: string;
  agent_key: string;
  task_id: number; // 0 = fuera de una tarea (sesión de conversación)
  session_id: string;
  args_len: number;
}

// MissingSkill es un skill pedido por su nombre que no existe: el faltante de «se quiso usar, pero
// no está».
export interface MissingSkill {
  skill: string;
  calls: number;
  agents: string[];
  last_used?: string;
}

// ---- Herramientas (catálogo de herramientas integradas) ----
// key + manejador viven en Go; solo estos campos se editan en la página. Las herramientas system
// bloquean la key y la *estructura* de los parámetros (name/type/required); lo que cambia es la
// description/default de cada parámetro y el vínculo con agentes.
export interface Tool {
  key: string;
  system: boolean;
  description: string;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  schema: Record<string, any>; // JSON-Schema completo (objeto con properties)
  agents: string[]; // keys de los agentes vinculados
  enabled: boolean;
  kind?: "builtin" | "shell" | "command" | "script" | "http"; // tipo de herramienta personalizada
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  exec?: Record<string, any>; // especificación de ejecución de la herramienta personalizada (kind!=builtin)
  deferred?: boolean; // schema diferido (SearchExtraTools/ExecuteExtraTool)
  calls?: number; // conteo persistente de invocaciones en tiempo de ejecución (las API antiguas pueden omitirlo)
}

// ---- Estadísticas ----
export interface Stats {
  assets: number;
  engine_mode: EngineMode;
  llm_configured: boolean;
  roe_enabled: boolean;
  findings_confirmed: number;
  active_task?: Partial<Task>;
}

// ---- Reglas de intercepción ----
export type InterceptAction = "allow" | "deny" | "ask";
export type InterceptMatchTarget = "tool_name" | "tool_input";
export type InterceptMatchType = "string" | "regex";

export interface InterceptRule {
  id: number;
  name: string;
  enabled: boolean;
  priority: number;
  match_target: InterceptMatchTarget;
  match_type: InterceptMatchType;
  pattern: string;
  action: InterceptAction;
  message: string;
  timeout_enabled: boolean;
  timeout_seconds: number;
  timeout_action: "deny" | "allow";
  created_at: string;
  updated_at: string;
}

// ---- Reglas de intercepción de activos (bloqueo de activos: lista negra global) ----
export type AssetInterceptKind =
  | "exact_domain"
  | "exact_ip"
  | "exact_url"
  | "fuzzy_domain"
  | "fuzzy_ip"
  | "fuzzy_url"
  | "cidr";

// action se usa solo en reglas a nivel de tarea: block=bloquear (prohibido probar) allow=permitir
// (lista blanca).
export type AssetInterceptAction = "block" | "allow";

// Entrada de una regla de bloqueo/permiso de activos a nivel de tarea (para crear la tarea y para
// editarla en su detalle).
export interface AssetInterceptRuleInput {
  action: AssetInterceptAction;
  kind: AssetInterceptKind;
  pattern: string;
  note: string;
  enabled: boolean;
}

export interface AssetInterceptRule {
  id: number;
  enabled: boolean;
  action?: AssetInterceptAction; // las reglas globales no llevan este campo (siempre bloquean); las de tarea distinguen block/allow
  kind: AssetInterceptKind;
  pattern: string;
  note: string;
  builtin: boolean;
  created_at: string;
  updated_at: string;
}

export interface InterceptPending {
  decision_source?: "rule" | "model" | "unknown" | "";
  id: number;
  rule_id?: number;
  conversation_id?: number;
  task_id?: string;
  agent_name: string;
  tool_name: string;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  tool_input: Record<string, any>;
  status: "pending" | "allowed" | "denied" | "timeout";
  reason: string; // message de la regla o motivo del fallo del modelo (en este caso lleva el prefijo [Modelo])
  decided_at?: string;
  created_at: string;
}

// JudgeConfig: configuración global de la aprobación de respaldo por modelo (el modelo decide solo
// cuando no coincide ninguna regla de intercepción).
export interface JudgeConfig {
  enabled: boolean;
  profile_id: number; // 0 = seguir la configuración activa/predeterminada
  prompt: string; // prompt de evaluación; si no está configurado, en GET el backend devuelve el texto completo de la plantilla integrada
  timeout_seconds: number; // tiempo límite de la llamada al modelo
  fail_action: "allow" | "ask" | "deny"; // respaldo si el modelo falla/agota el tiempo/da una respuesta que no se puede interpretar
  ask_timeout_seconds: number; // tiempo límite de espera de la aprobación humana cuando el modelo decide ask
  ask_timeout_action: "allow" | "deny"; // acción predeterminada al agotarse el tiempo de aprobación
}

// JudgeUsage: uso acumulado de tokens de la aprobación de respaldo por modelo (canal judge) + serie
// diaria de los últimos N días.
export interface JudgeDayUsage {
  date: string; // YYYY-MM-DD (UTC)
  calls: number;
  input_tokens: number;
  output_tokens: number;
}
export interface JudgeUsage {
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  daily: JudgeDayUsage[];
}

export interface InterceptApprovalFilter {
  status?: InterceptPending["status"];
  decision_source?: "rule" | "model" | "unknown";
}

// InterceptApprovalRow amplía InterceptPending con el contexto de la conversación/tarea y de la regla.
export interface InterceptApprovalRow extends InterceptPending {
  conv_title: string; // "" si no hay conversación vinculada
  conv_agent_key: string; // "" si no hay conversación vinculada
  rule_name: string; // "" si la regla fue eliminada
}

// ── Sincronización de activos (fuente de datos ScopeSentry) ────────────────────
export interface SSProject {
  id: string; // ObjectID de MongoDB: se usa como filter.project
  name: string;
  logo?: string;
  AssetCount?: number;
  tag?: string;
}

export interface SSTask {
  id: string;
  name: string; // se usa como filter.task
  status?: number;
  progress?: number;
  creatTime?: string;
  endTime?: string;
}

// ConvTokenSummary: total de tokens de una conversación (+ perfil/fecha) para sumar el uso del chat
// a las estadísticas de tokens del panel. GET /api/tokens/conversations.
export interface ConvTokenSummary {
  llm_profile_id: number | null;
  created_at: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// ---- Registro de comandos (historial de ejecución de Bash) ----
export interface CommandRecord {
  id: number;
  exploration_id: number;
  worker: string;
  tool: string;
  command: string; // entrada original de la herramienta (JSON)
  output: string;
  is_error: boolean;
  created_at: string;
}

// Estadísticas de llamadas de una herramienta (/commands/stats); errors es cuántas de ellas fallaron.
export interface ToolStat {
  tool: string;
  total: number;
  errors: number;
}

// ---- Grabación de LLM ----
export interface LLMRecordItem {
  id: number;
  ts: string;
  model: string;
  profile_name: string;
  session_id: string;
  task_id: string;
  worker: string;
  latency_ms: number;
  input_tokens: number;
  output_tokens: number;
  cache_read: number;
  cache_write: number;
  status: string;
  error?: string;
}

export interface LLMRecordDetail extends LLMRecordItem {
  request_body: string;
  response_body: string;
  // HTTP original que el proveedor envió y recibió de verdad: la petición es el body completo que
  // emite buildBody() (incluye el schema de las herramientas) y la respuesta son los frames SSE
  // originales. request_body/response_body de arriba son la vista normalizada, que descarta el schema
  // de las herramientas y los bloques tool_use. En registros antiguos está vacío.
  raw_request?: string;
  raw_response?: string;
}

// Una tarea distinta con su cantidad de registros de LLM (selector de tarea en la página de
// registros).
export interface LLMTask {
  task_id: string;
  count: number;
}

// El JSON exacto enviado al modelo revisor, conservado para todos los veredictos del modelo.
export interface InterceptReviewInput {
  version: number;
  background?: {
    // worker_summary se conserva solo para las capturas inmutables v2/v3.
    source: "user_message" | "worker_summary";
    text: string;
    truncated?: boolean;
  };
  // Las capturas de la versión 1 son inmutables y se pueden seguir leyendo en auditorías históricas.
  task?: {
    task_id: number;
    description: string;
    goal: string;
    constraints: { id: number; kind: string; text: string; origin: string; created_at: number }[];
    truncated?: boolean;
  };
  working_directory?: string;
  worker_intent?: string;
  turn_input?: string;
  background_truncated?: boolean;
  // Solo en capturas antiguas v1/v2; v3 nunca envía el historial de ejecución.
  history?: {
    tool_use_id: string;
    tool: string;
    arguments_preview: string;
    result: string;
    status: "succeeded" | "failed";
    truncated?: boolean;
  }[];
  history_truncated?: boolean;
  correlation?: "exact" | "ambiguous" | "unavailable";
  tool_name: string;
  arguments: Record<string, unknown>;
}

// Captura inmutable de la revisión más el resultado de la ejecución, registrado aparte.
export interface InterceptAudit {
  model_input?: InterceptReviewInput;
  model_input_digest?: string;
  run_id?: string;
  tool_use_id?: string;
  correlation: "exact" | "ambiguous" | "unavailable";
  input_digest: string;
  user_message: string;
  user_truncated?: boolean;
  context:
    | { kind: string; tool?: string; tool_use_id?: string; text: string; is_error?: boolean; truncated?: boolean }[]
    | null;
  context_truncated?: boolean;
  captured_at: string;
  model_fallback?: boolean;
  initial_action: "allow" | "ask" | "deny";
  initial_reason: string;
  effective_action?: "allow" | "deny";
  decision_reason?: string;
  rule_name?: string;
  config_digest?: string;
  profile_id?: number;
  execution_status: "not_started" | "not_executed" | "awaiting_result" | "succeeded" | "failed" | "unknown";
  output?: string;
  output_truncated?: boolean;
  execution_ended_at?: string;
}
export interface InterceptDetail extends InterceptApprovalRow {
  audit: InterceptAudit | null;
}

export type TrafficEvidenceRole = "baseline" | "proof" | "verification" | "supporting";
export interface TrafficEvidenceRef {
  traffic_id: string;
  role?: TrafficEvidenceRole;
  note?: string;
}
export interface TrafficEvidenceSnapshot {
  id: string;
  source_traffic_id: string;
  captured_at: number;
  url: string;
  method: string;
  status: number;
  content_type: string;
  req_head?: string;
  resp_head?: string;
  req_hash: string;
  resp_hash: string;
  req_len: number;
  resp_len: number;
}
export interface FindingTrafficBinding {
  id: string;
  finding_id: string;
  snapshot_id: string;
  role: TrafficEvidenceRole;
  note: string;
  position: number;
  created_at: string;
  snapshot: TrafficEvidenceSnapshot;
}
export interface FindingTraffic {
  finding_id: string;
  version: number;
  report_version: number;
  bindings: FindingTrafficBinding[];
}
export interface EvidenceBodyPreview {
  content: string;
  offset: number;
  total: number;
  next_offset: number;
  truncated: boolean;
  binary: boolean;
}
export interface FindingTrafficDetail {
  binding: FindingTrafficBinding;
  request: EvidenceBodyPreview;
  response: EvidenceBodyPreview;
}

/** GET /api/update/check: comparación entre la versión actual y la última versión estable en GitHub. */
export interface UpdateCheck {
  /** Versión en ejecución; en compilaciones de desarrollo es "dev" o la forma con sufijo de git describe. */
  current: string;
  /** Forma de ejecución. En docker, el reemplazo solo afecta la capa de escritura del contenedor; al recrearlo se vuelve a la versión de la imagen. */
  mode: "docker" | "binary";
  os: string;
  arch: string;
  repo: string;
  /** Si existe una versión anterior a la que se pueda volver (artex.old). */
  has_backup: boolean;
  /** Conclusión del arranque de la autoactualización en este inicio (falló el reemplazo / ya se revirtió, etc.); vacío si no pasó nada. */
  boot_notice?: string;
  rolled_back?: boolean;
  /** Motivo cuando falla la consulta a GitHub; en ese caso no viene ninguno de los campos siguientes. */
  error?: string;
  latest?: string;
  notes?: string;
  html_url?: string;
  published_at?: string;
  /** Nombre del paquete de la versión para la plataforma actual y si ese Release realmente lo incluye. */
  asset?: string;
  asset_available?: boolean;
  size?: number;
  has_update?: boolean;
  /** Si ambas versiones se pueden comparar; en compilaciones de desarrollo es false y se deshabilita la actualización con un clic. */
  comparable?: boolean;
  /** Explicación cuando comparable es false. */
  reason?: string;
}

/** Un avance de la actualización enviado por /api/update/stream. */
export interface UpdateProgress {
  phase: "idle" | "downloading" | "verifying" | "extracting" | "staged" | "failed";
  /** Solo tiene sentido en la etapa de descarga (0-100); en las demás etapas es -1. */
  percent: number;
  message: string;
  version?: string;
  error?: string;
}

// Ejecución original elegida desde una aprobación; nunca se envía al revisor.
export interface InterceptExecution {
  conversation_id: number | null;
  task_id: string | null;
  session: string;
  seq: number;
  items: Activity[];
}
