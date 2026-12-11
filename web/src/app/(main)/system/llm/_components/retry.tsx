"use client";

// Piezas compartidas de la configuración de reintentos del LLM: «cantidad + intervalo» de cada una de las cinco capas.
//
// Las cinco capas, de adentro hacia afuera: conexión (SDK) → respuesta vacía (SDK) → ventana segura con el
// mismo provider → corte de circuito de la rotación → repetición de la intención.
// Las tres primeras van con el endpoint, así que cada configuración de modelo puede reemplazar los valores
// globales; las dos últimas son a nivel de proceso y solo existen en una versión global.
//
// Todas las entradas siguen la misma semántica de «vacío = sin configurar», igual que db.RetryRule en el backend:
//   cantidad   vacío/0 = usa el valor integrado | -1 = desactiva esta capa de reintento | >0 = usa esta cantidad
//   intervalo  vacío/0 = usa la espera exponencial propia de esta capa | >0 = usa este intervalo fijo en milisegundos

import * as React from "react";

import { Loader2Icon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import type { LLMRetryOverride, LLMRetryPolicy, LLMRetryRule } from "@/lib/types";

export const ZERO_RULE: LLMRetryRule = { attempts: 0, interval_ms: 0 };
export const ZERO_OVERRIDE: LLMRetryOverride = {
  connect: ZERO_RULE,
  empty: ZERO_RULE,
  stream: ZERO_RULE,
};
const ZERO_POLICY: LLMRetryPolicy = {
  ...ZERO_OVERRIDE,
  breaker: ZERO_RULE,
  intent: ZERO_RULE,
};

type LayerMeta = {
  title: string;
  /** Dónde ocurre esta capa de reintento y quién la ejecuta */
  where: string;
  /** Qué errores llegan a esta capa, con el código de estado concreto para que nadie tenga que adivinar */
  trigger: string;
  /** Errores que se parecen pero NO pasan por esta capa, para que no parezca un bug si se configura y no hace nada */
  skips?: string;
  desc: string;
  attemptsLabel: string;
  /** Valor predeterminado cuando la cantidad queda vacía; se usa en el marcador de posición */
  defAttempts: number;
  /** Estrategia predeterminada cuando el intervalo queda vacío; se usa en el marcador de posición */
  defInterval: string;
  /** Qué significa poner -1 en la cantidad */
  offHint: string;
};

export const RETRY_LAYERS = {
  connect: {
    title: "Reintento de conexión",
    where: "SDK · Antes de recibir 200",
    trigger:
      "No se pudo conectar o no llegó un 200: conexión reiniciada, tiempo de lectura/escritura agotado, fallo de DNS y otros errores de red, además de HTTP 408, 429, 500, 502, 503 y 504.",
    skips:
      "Los demás códigos (400, 401, 403, 404, 413, 422, etc.) son rechazos definitivos: reintentar también fallaría, así que se propagan de inmediato.",
    desc: "Reenvía la misma solicitud sin cambios. Una vez iniciado el flujo (200 recibido), aquí no se gestionan los cortes a mitad de transmisión.",
    attemptsLabel: "Cantidad de reintentos",
    defAttempts: 3,
    defInterval: "0.5s→1s→2s exponencial (tope 8 s)",
    offHint: "-1 = No reintentar nunca; fallar de inmediato.",
  },
  empty: {
    title: "Reintento por respuesta vacía",
    where: "SDK · Solo formato OpenAI",
    trigger:
      "HTTP 200 y finish_reason con cierre normal, pero la respuesta no trae ningún bloque de contenido; lo causan tramas vacías del gateway, la falta del campo thinking o fallos puntuales de muestreo.",
    skips:
      "Se ignoran las respuestas cortadas por max_tokens (se corrige subiendo el límite de salida; reintentar volvería a chocar con el mismo límite).",
    desc: "Reenvía el prompt completo, algo costoso en contextos largos; usa pocos reintentos.",
    attemptsLabel: "Cantidad de reintentos",
    defAttempts: 2,
    defInterval: "0.5s→1s→2s exponencial (tope 8 s)",
    offHint: "-1 = Devolver la respuesta vacía tal cual",
  },
  stream: {
    title: "Reintento seguro con el mismo proveedor",
    where: "Este proyecto · Antes de entregar contenido",
    trigger:
      "Fallos posteriores a establecer el flujo (200 recibido): cortes a mitad de transmisión, proveedor sobrecargado o errores 429/5xx dentro del flujo, cuando aún no se entregó ningún token.",
    skips:
      "Nunca se reintentan la cuota agotada (402/insufficient_quota → cambia de configuración), el contexto demasiado largo (413/context length → comprime) ni los rechazos definitivos (400/401/403/404/422).",
    desc: "Repite la misma solicitud con la misma configuración. Como aún no se entregó nada, no se duplican ni la salida del modelo ni la ejecución de herramientas.",
    attemptsLabel: "Cantidad de reintentos",
    defAttempts: 2,
    defInterval: "0.5s→1s exponencial (tope 4 s)",
    offHint: "-1 = Si el flujo se corta, la intención pasa a la capa externa para repetirse completa.",
  },
  breaker: {
    title: "Corte de circuito en la rotación",
    where: "Este proyecto · A nivel de proceso, una sola instancia global",
    trigger:
      "Los fallos transitorios (429, 5xx, errores de red) abren el circuito al acumularse hasta el umbral; los definitivos, como saldo insuficiente (402), clave no válida (401/403) o modelo inexistente (404), lo abren de inmediato.",
    skips:
      "Una llamada correcta reinicia el contador, por lo que los fallos ocasionales no acaban abriendo el circuito.",
    desc: "Con el circuito abierto empieza un periodo de espera en el que la rotación omite esta configuración. El estado se guarda y no se pierde al reiniciar.",
    attemptsLabel: "Abrir el circuito tras varios fallos seguidos",
    defAttempts: 3,
    defInterval: "1min→5min→30min escalonado",
    offHint: "-1 = Los fallos transitorios nunca abren el circuito (los definitivos sí)",
  },
  intent: {
    title: "Repetición de la intención",
    where: "Este proyecto · A nivel de proceso, una sola instancia global",
    trigger:
      "Las capas anteriores no lo resolvieron: el worker termina con 'model_error' porque se agotaron los reintentos internos o el flujo se cortó después de empezar la salida (no es seguro retomarla; hay que repetir la solicitud completa).",
    skips:
      "La cuota agotada se resuelve cambiando de configuración, no aquí; si la tarea se pausa, termina o está finalizando, se sale de inmediato sin esperar.",
    desc: "Repite toda la intención desde el principio. Es la capa más externa: cada repetición multiplica los reintentos de las capas internas.",
    attemptsLabel: "Cantidad de repeticiones",
    defAttempts: 2,
    defInterval: "Fijo 3 s",
    offHint: "-1 = No repetir; la intención queda bloqueada",
  },
} satisfies Record<string, LayerMeta>;

type LayerKey = keyof typeof RETRY_LAYERS;

/** Milisegundos en lenguaje claro; solo se muestra junto al cuadro de entrada, para no tener que contar ceros. */
function humanMs(ms: number) {
  if (!Number.isFinite(ms) || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  if (ms < 60_000) return `${Number((ms / 1000).toFixed(2))}s`;
  return `${Number((ms / 60_000).toFixed(2))}min`;
}

/** Entrada numérica controlada: cadena vacía ↔ 0; los estados intermedios ("-", "1e") se quedan tal cual en local, sin molestar al padre. */
function NumField({
  id,
  value,
  onChange,
  placeholder,
  min,
}: {
  id: string;
  value: number;
  onChange: (n: number) => void;
  placeholder: string;
  min: number;
}) {
  const [text, setText] = React.useState(value === 0 ? "" : String(value));
  // Se pone al día cuando el padre cambia todos los valores (al leer la estrategia o cambiar de configuración);
  // al escribir no se llega aquí, porque en ese momento value ya es igual al resultado de aplicar parse al texto local.
  React.useEffect(() => {
    const incoming = value === 0 ? "" : String(value);
    setText((cur) => (Number(cur || 0) === value ? cur : incoming));
  }, [value]);
  return (
    <Input
      id={id}
      type="number"
      min={min}
      className="w-28 shrink-0"
      value={text}
      placeholder={placeholder}
      onChange={(e) => {
        setText(e.target.value);
        const n = Number(e.target.value);
        onChange(e.target.value.trim() === "" || !Number.isFinite(n) ? 0 : Math.trunc(n));
      }}
    />
  );
}

/** Los dos controles de una capa de reintento. idPrefix conserva el htmlFor del label cuando aparece varias veces en la misma página. */
export function RetryRuleFields({
  layer,
  idPrefix,
  value,
  onChange,
  compact,
}: {
  layer: LayerKey;
  idPrefix: string;
  value: LLMRetryRule;
  onChange: (r: LLMRetryRule) => void;
  /** true = versión compacta para el panel lateral de configuración: omite la explicación desplegable y deja solo la frase de «qué errores llegan a esta capa» */
  compact?: boolean;
}) {
  const meta = RETRY_LAYERS[layer];
  const human = humanMs(value.interval_ms);
  return (
    <div className={compact ? "grid gap-2" : "grid gap-3 rounded-lg border p-3"}>
      <div className="grid gap-0.5">
        <div className="flex flex-wrap items-baseline gap-2">
          <Label className="text-sm">{meta.title}</Label>
          <span className="text-muted-foreground text-xs">{meta.where}</span>
        </div>
        {/* Qué errores llegan a esta capa, con el código de estado concreto: si se ajusta un control y no se ve ningún efecto, lo más probable es que el error no caiga en esta capa. */}
        <p className="text-muted-foreground text-xs">
          <span className="font-medium text-foreground">Se activa con</span>: {meta.trigger}
        </p>
        {!compact && meta.skips && (
          <p className="text-muted-foreground text-xs">
            <span className="font-medium text-foreground">Omitir esta capa</span>: {meta.skips}
          </p>
        )}
        {!compact && <p className="text-muted-foreground text-xs">{meta.desc}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-n`} className="text-muted-foreground text-xs">
            {meta.attemptsLabel}
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-n`}
            min={-1}
            value={value.attempts}
            placeholder={`Predeterminado ${meta.defAttempts}`}
            onChange={(n) => onChange({ ...value, attempts: n })}
          />
        </div>
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-ms`} className="text-muted-foreground text-xs">
            Intervalo ms
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-ms`}
            min={0}
            value={value.interval_ms}
            placeholder="Espera predeterminada"
            onChange={(n) => onChange({ ...value, interval_ms: n })}
          />
          <span className="text-muted-foreground text-xs">{human ? `Fijo ${human}` : meta.defInterval}</span>
        </div>
      </div>
      {!compact && <p className="text-muted-foreground text-xs">Vacío = valor predeterminado; {meta.offHint}.</p>}
    </div>
  );
}

/** Las tres capas que se pueden reemplazar en el panel lateral de configuración del modelo (las tres que van con el endpoint). */
export function ProfileRetryFields({
  value,
  onChange,
}: {
  value: LLMRetryOverride;
  onChange: (o: LLMRetryOverride) => void;
}) {
  return (
    <div className="grid gap-3 rounded-lg border p-3">
      <div className="grid gap-0.5">
        <Label className="text-sm">Reintentos propios</Label>
        <p className="text-muted-foreground text-xs">
          Solo se aplica a esta configuración y reemplaza los valores globales de “Reintentos y esperas”. Deja un campo
          vacío para usar el global; pon los intentos en -1 para desactivar esa capa. Si defines un intervalo, se usa
          fijo en lugar de la espera exponencial. El corte de circuito y la repetición de intenciones son a nivel de
          proceso y solo se ajustan en la página global.
        </p>
      </div>
      {(["connect", "empty", "stream"] as const).map((k) => (
        <div key={k} className="border-t pt-3 first:border-t-0 first:pt-0">
          <RetryRuleFields
            compact
            layer={k}
            idPrefix="pf"
            value={value[k]}
            onChange={(r) => onChange({ ...value, [k]: r })}
          />
        </div>
      ))}
    </div>
  );
}

/** Pestaña «Reintentos y esperas»: valores globales predeterminados de las cinco capas. */
export function RetryPolicyPanel() {
  const [policy, setPolicy] = React.useState<LLMRetryPolicy>(ZERO_POLICY);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const p = await api.llmRetryPolicy();
      setPolicy({ ...ZERO_POLICY, ...p });
    } catch (e) {
      toast.error(`No se pudo leer la política de reintentos: ${(e as Error).message}`);
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  async function save() {
    if (saving) return;
    setSaving(true);
    try {
      // El backend ajusta al rango los valores fuera de límite y los devuelve; se actualiza directamente con lo devuelto, así lo que se ve es lo que se guardó.
      const saved = await api.saveLLMRetryPolicy(policy);
      setPolicy({ ...ZERO_POLICY, ...saved });
      toast.success("Guardado; se aplica de inmediato (la llamada en curso sigue con los parámetros anteriores)");
    } catch (e) {
      toast.error(`No se pudo guardar: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  }

  const set = (k: LayerKey) => (r: LLMRetryRule) => setPolicy((p) => ({ ...p, [k]: r }));

  if (loading) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-dashed p-10 text-muted-foreground text-sm">
        <Loader2Icon className="size-4 animate-spin" /> Leyendo política de reintentos…
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      <div className="rounded-lg border bg-muted/30 p-3 text-muted-foreground text-xs leading-relaxed">
        Un fallo en la llamada al modelo pasa por cinco capas de reintento, de dentro hacia fuera:{" "}
        <span className="text-foreground">
          {" "}
          Conexión → Respuesta vacía → Reintento seguro con el mismo proveedor → Corte de circuito → Repetición de la
          intención
        </span>
        . Solo se llega a la capa externa cuando se agota la interna, así que los intentos{" "}
        <span className="text-foreground">se multiplican</span>: con todo al máximo, un solo fallo puede consumir
        decenas de solicitudes. Deja todo vacío para usar los valores predeterminados, igual que si esta página no
        existiera. Las tres primeras capas se pueden ajustar por separado en cada modelo.
      </div>

      <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
        {(Object.keys(RETRY_LAYERS) as LayerKey[]).map((k) => (
          <RetryRuleFields key={k} layer={k} idPrefix="gl" value={policy[k]} onChange={set(k)} />
        ))}
      </div>

      <div className="flex gap-2">
        <Button onClick={save} disabled={saving}>
          {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}Guardar
        </Button>
        <Button variant="outline" onClick={() => setPolicy(ZERO_POLICY)} disabled={saving}>
          Restaurar todo
        </Button>
      </div>
    </div>
  );
}
