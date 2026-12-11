// Semántica centralizada de estado → color/etiqueta, reutilizada en toda la aplicación.
// Especificación §8.3: intención / cobertura / tarea / severidad tienen cada una un conjunto
// coherente de colores.

export type Tone = "neutral" | "blue" | "green" | "amber" | "red" | "rose" | "violet" | "slate";

export const toneClasses: Record<Tone, string> = {
  neutral: "bg-muted text-muted-foreground border-transparent",
  blue: "bg-blue-500/15 text-blue-600 dark:text-blue-400 border-blue-500/20",
  green: "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 border-emerald-500/20",
  amber: "bg-amber-500/15 text-amber-600 dark:text-amber-400 border-amber-500/20",
  red: "bg-red-500/15 text-red-600 dark:text-red-400 border-red-500/20",
  // rose se usa para «Crítica»: relleno sólido de alto énfasis, visualmente muy por encima del
  // contorno rojo suave de «Alta».
  rose: "bg-rose-600 text-white border-rose-600 dark:bg-rose-600 dark:text-white",
  violet: "bg-violet-500/15 text-violet-600 dark:text-violet-400 border-violet-500/20",
  slate: "bg-slate-500/15 text-slate-600 dark:text-slate-400 border-slate-500/20",
};

export const toneDot: Record<Tone, string> = {
  neutral: "bg-muted-foreground",
  blue: "bg-blue-500",
  green: "bg-emerald-500",
  amber: "bg-amber-500",
  red: "bg-red-500",
  rose: "bg-white",
  violet: "bg-violet-500",
  slate: "bg-slate-500",
};

interface StatusMeta {
  label: string;
  tone: Tone;
}

const intent: Record<string, StatusMeta> = {
  open: { label: "Por asignar", tone: "slate" },
  running: { label: "En curso", tone: "blue" },
  paused: { label: "En pausa", tone: "amber" },
  done: { label: "Completada", tone: "green" },
  // blocked = se agotaron los reintentos por fallos del modelo/API/red; en la práctica esta intención
  // no llegó a explorarse (no es que el objetivo la haya bloqueado).
  blocked: { label: "Error de ejecución", tone: "red" },
  // exhausted = se cortó a medio camino al llegar al presupuesto de pasos/tiempo y solo se escribieron
  // resultados parciales (no significa que la dirección esté agotada).
  exhausted: { label: "Presupuesto agotado", tone: "violet" },
  // stopped = estado antiguo de borrado lógico (se conserva por los datos históricos).
  stopped: { label: "Detenida", tone: "slate" },
  // deleted = el usuario borró la intención de forma lógica (se conservan el nodo y su linaje; el
  // motivo está en el campo delete_reason).
  deleted: { label: "Eliminada", tone: "slate" },
};

const task: Record<string, StatusMeta> = {
  created: { label: "Creada", tone: "slate" },
  queued: { label: "En cola", tone: "amber" },
  running: { label: "En curso", tone: "blue" },
  paused: { label: "En pausa", tone: "amber" },
  done: { label: "Completada", tone: "green" },
  failed: { label: "Fallida", tone: "red" },
  timeout: { label: "Tiempo agotado", tone: "amber" },
};

const severity: Record<string, StatusMeta> = {
  critical: { label: "Crítica", tone: "rose" },
  high: { label: "Alta", tone: "red" },
  medium: { label: "Media", tone: "amber" },
  low: { label: "Baja", tone: "slate" },
};

const finding: Record<string, StatusMeta> = {
  pending: { label: "Pendiente", tone: "amber" },
  in_progress: { label: "En proceso", tone: "blue" },
  confirmed: { label: "Confirmado", tone: "red" },
  resolved: { label: "Resuelta", tone: "green" },
  fixed: { label: "Corregida", tone: "green" },
  false_positive: { label: "Falso positivo", tone: "slate" },
  ignored: { label: "Ignorada", tone: "neutral" },
  duplicate: { label: "Duplicada", tone: "neutral" },
  risk_accepted: { label: "Riesgo aceptado", tone: "violet" },
};

const engine: Record<string, StatusMeta> = {
  exploring: { label: "Explorando", tone: "blue" },
  paused: { label: "En pausa", tone: "amber" },
  stalled: { label: "Estancada", tone: "red" },
  idle: { label: "Inactiva", tone: "neutral" },
};

const goal: Record<string, StatusMeta> = {
  open: { label: "En curso", tone: "blue" },
  met: { label: "Cumplido", tone: "green" },
  abandoned: { label: "Abandonada", tone: "slate" },
};

const audit: Record<string, StatusMeta> = {
  allow: { label: "Permitir", tone: "green" },
  block: { label: "Bloquear", tone: "red" },
};

const node: Record<string, StatusMeta> = {
  observed: { label: "Observación", tone: "slate" },
  confirmed: { label: "Confirmado", tone: "green" },
  tombstoned: { label: "Obsoleto", tone: "neutral" },
};

// Estado de entrega de las notificaciones. sending usa blue y no amber: no significa «hay un
// problema», sino «ya fue tomada y se está enviando», y debe distinguirse de la espera que expresa
// pending.
const delivery: Record<string, StatusMeta> = {
  pending: { label: "Pendiente", tone: "amber" },
  sending: { label: "Enviando", tone: "blue" },
  sent: { label: "Enviado", tone: "green" },
  failed: { label: "Fallida", tone: "red" },
  skipped: { label: "Omitida", tone: "neutral" },
};

const maps = {
  intent,
  task,
  severity,
  finding,
  engine,
  goal,
  audit,
  node,
  delivery,
} as const;

export type StatusDomain = keyof typeof maps;

export function statusMeta(domain: StatusDomain, key: string): StatusMeta {
  return maps[domain][key] ?? { label: key, tone: "neutral" };
}
