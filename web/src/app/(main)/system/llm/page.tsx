"use client";

import * as React from "react";

import {
  Loader2Icon,
  PlugZapIcon,
  PlusIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  SaveIcon,
  StarIcon,
  Trash2Icon,
  ZapIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api } from "@/lib/api";
import type { LLMPoolMember, LLMPoolStatus, LLMProfile, LLMRetryOverride } from "@/lib/types";
import { cn } from "@/lib/utils";

import { ProfileRetryFields, RetryPolicyPanel, ZERO_OVERRIDE } from "./_components/retry";

// El interruptor de razonamiento (thinking.type) y su intensidad (reasoning_effort) son dos campos
// INDEPENDIENTES entre sí y se configuran por separado: algunas interfaces no tienen el campo thinking y
// activan el razonamiento solo con el parámetro de intensidad, por eso hay que desacoplarlos.
// Cadena vacía en la base de datos = ese campo NO SE ENVÍA; el Select de Radix no acepta un value vacío, así
// que la interfaz usa el valor centinela "none" para indicar que no se envía y lo convierte desde y hacia ""
// al leer y guardar (NONE / fromStore / toStore).
const NONE = "none";
const fromStore = (v?: string) => (v ? v : NONE);
const toStore = (v: string) => (v === NONE ? "" : v);
const THINKING_TYPES: { value: string; label: string }[] = [
  { value: NONE, label: "No enviar (predeterminado)" },
  { value: "disabled", label: "Desactivar" },
  { value: "enabled", label: "Activar" },
];
// Nombre del campo de la solicitud que se usa para el límite de salida (solo tiene sentido en el formato openai). NONE ↔ "" usa la misma conversión con valor centinela.
const MAX_TOKENS_FIELDS: { value: string; label: string }[] = [
  { value: NONE, label: "max_tokens (predeterminado)" },
  { value: "max_completion_tokens", label: "max_completion_tokens" },
];
// Los otros dos formatos tienen cada uno su nombre de campo fijo y la opción no les aplica; el texto de ayuda lo explica directamente.
const MAX_TOKENS_FIELD_HINTS: Record<string, string> = {
  openai:
    "Qué campo se usa para enviar el límite. max_tokens es el predeterminado y lo reconocen casi todos los gateways compatibles; los modelos de razonamiento oficiales de OpenAI (serie o / GPT-5) solo aceptan max_completion_tokens y con max_tokens devuelven el error unsupported_parameter.",
  anthropic: "Solo se puede elegir con el formato OpenAI; en Anthropic el campo siempre es max_tokens.",
  "openai-responses":
    "Solo se puede elegir con el formato OpenAI; en Responses API el campo siempre es max_output_tokens.",
};
const EFFORT_LEVELS: { value: string; label: string }[] = [
  { value: NONE, label: "No enviar (predeterminado)" },
  { value: "low", label: "low" },
  { value: "medium", label: "medium" },
  { value: "high", label: "high" },
  { value: "xhigh", label: "xhigh" },
  { value: "max", label: "max" },
];

function cooldownText(secs: number) {
  if (secs <= 0) return "";
  if (secs < 60) return `${secs}s`;
  return `${Math.ceil(secs / 60)}min`;
}

// «Si funciona bien», como se muestra en la tarjeta de una configuración. Sin Key ni siquiera puede enviar
// solicitudes, y eso debe decirse antes que el corte de circuito; los demás estados vienen de los registros
// de corte de la rotación (con la rotación apagada no se generan registros nuevos, y entonces «normal» = sin fallas conocidas).
type Health = { label: string; cls: string; hint?: string };
function healthOf(p: LLMProfile, m?: LLMPoolMember): Health {
  if (!p.api_key_hint) {
    return {
      label: "Sin clave",
      cls: "border-muted-foreground/40 text-muted-foreground",
      hint: "Falta la API Key, no se puede llamar",
    };
  }
  if (m?.state === "tripped") {
    return {
      label: m.cooldown_secs > 0 ? `Circuito abierto · ${cooldownText(m.cooldown_secs)}` : "Circuito abierto",
      cls: "border-destructive/50 text-destructive",
      hint: m.last_error,
    };
  }
  if (m?.state === "degraded") {
    return {
      label: `Error · ${m.fails} fallos`,
      cls: "border-amber-500/50 text-amber-600 dark:text-amber-400",
      hint: m.last_error,
    };
  }
  return { label: "Normal", cls: "border-emerald-500/50 text-emerald-600 dark:text-emerald-400" };
}

// ─────────────────────────────────────────────────────────────────────────────
// Panel lateral de configuración de la rotación
// ─────────────────────────────────────────────────────────────────────────────

function PoolSheet({
  open,
  onOpenChange,
  pool,
  onReload,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  pool: LLMPoolStatus | null;
  onReload: () => Promise<void>;
}) {
  const [busy, setBusy] = React.useState(false);

  // La cuenta regresiva del enfriamiento son los segundos restantes que calcula el backend: solo se consulta periódicamente con el panel abierto y alguna configuración con problemas, para que avance.
  React.useEffect(() => {
    if (!open || !pool?.enabled || !pool.chain.some((m) => m.state !== "ok")) return;
    const t = setInterval(() => void onReload(), 10_000);
    return () => clearInterval(t);
  }, [open, pool, onReload]);

  async function toggle(patch: { llm_pool_enabled?: boolean; llm_pool_bind_fallback?: boolean }) {
    if (busy) return;
    setBusy(true);
    try {
      await api.setSettings(patch);
      await onReload();
      if (patch.llm_pool_enabled !== undefined) {
        toast.success(patch.llm_pool_enabled ? "Rotación de LLM activada" : "Rotación de LLM desactivada");
      } else {
        toast.success("Ajuste de respaldo actualizado");
      }
    } catch (e) {
      toast.error(`No se pudo ajustar: ${(e as Error).message}`);
    } finally {
      setBusy(false);
    }
  }

  async function recover(id?: string) {
    try {
      await api.resetLLMPool(id);
      await onReload();
      toast.success(id ? "Configuración restablecida" : "Todas las configuraciones restablecidas");
    } catch (e) {
      toast.error(`No se pudo restaurar: ${(e as Error).message}`);
    }
  }

  const enabled = pool?.enabled ?? false;
  const chain = pool?.chain ?? [];
  // Miembros que participan en la rotación (se excluyen los marcados como «no participa en la rotación»); el orden es el orden real en que el backend los intenta.
  const inChain = chain.filter((m) => m.active || !m.excluded);
  const tripped = chain.filter((m) => m.state === "tripped");

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex flex-col gap-0 p-0 data-[side=right]:sm:max-w-lg">
        <SheetHeader className="px-4">
          <SheetTitle className="flex items-center gap-2">
            <ZapIcon className="size-4" /> Rotación de LLM · Conmutación por error
          </SheetTitle>
          <SheetDescription>
            Al activarla, los agentes sin un modelo asignado pasan automáticamente a la siguiente configuración cuando
            la actual no está disponible (saldo insuficiente / clave no válida / límite de solicitudes / error del
            servicio).
          </SheetDescription>
        </SheetHeader>

        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-6">
          <div className="flex items-center justify-between gap-4 rounded-lg border p-3">
            <div className="grid gap-0.5">
              <Label className="text-sm">Activar rotación</Label>
              <p className="text-muted-foreground text-xs">
                Desactivada de forma predeterminada. En ese caso solo se usa la configuración activa y un fallo es
                definitivo.
              </p>
            </div>
            <Switch
              checked={enabled}
              disabled={busy}
              onCheckedChange={(v) => void toggle({ llm_pool_enabled: v })}
              aria-label="Interruptor de rotación de LLM"
            />
          </div>

          {enabled && (
            <>
              <div className="flex items-center justify-between gap-4 rounded-lg border p-3">
                <div className="grid gap-0.5">
                  <Label className="text-sm">Usar respaldo también si falla el modelo asignado</Label>
                  <p className="text-muted-foreground text-xs">
                    Desactivado de forma predeterminada: si un agente o tarea tiene una configuración asignada, solo se
                    usa esa y un fallo es definitivo (no se cambia de modelo sin avisar). Al activarlo, si la
                    configuración asignada falla se recurre a la cadena de rotación.
                  </p>
                </div>
                <Switch
                  checked={pool?.bind_fallback ?? false}
                  disabled={busy}
                  onCheckedChange={(v) => void toggle({ llm_pool_bind_fallback: v })}
                  aria-label="Interruptor de respaldo del modelo asignado"
                />
              </div>

              <Separator />

              <div className="grid gap-2">
                <div className="flex items-center justify-between">
                  <Label className="text-sm">Orden de rotación</Label>
                  {tripped.length > 0 && (
                    <Button size="sm" variant="ghost" onClick={() => void recover()}>
                      <RotateCcwIcon /> Restablecer todas
                    </Button>
                  )}
                </div>
                {inChain.length < 2 && (
                  <p className="text-muted-foreground text-xs">
                    Solo hay {inChain.length} configuraciones disponibles, así que la rotación no tendrá efecto: se
                    necesitan al menos 2 con API Key que participen en ella.
                  </p>
                )}
                {chain.map((m) => {
                  const excluded = m.excluded && !m.active;
                  const order = excluded ? null : inChain.findIndex((x) => x.profile_id === m.profile_id) + 1;
                  return (
                    <div
                      key={m.profile_id}
                      className={cn(
                        "grid gap-1 rounded-lg border p-2.5 text-sm",
                        excluded && "opacity-55",
                        m.state === "tripped" && "border-destructive/40",
                      )}
                    >
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span className="w-5 shrink-0 text-center font-mono text-muted-foreground text-xs">
                          {order ?? "—"}
                        </span>
                        <span className="font-medium">{m.name}</span>
                        {m.active && (
                          <Badge variant="outline" className="border-amber-400/50 text-amber-500">
                            Activa
                          </Badge>
                        )}
                        {excluded && <Badge variant="outline">No participa en la rotación</Badge>}
                        <div className="ml-auto flex items-center gap-2">
                          {m.state === "tripped" && m.cooldown_secs > 0 && (
                            <span className="text-muted-foreground text-xs">
                              En espera {cooldownText(m.cooldown_secs)}
                            </span>
                          )}
                          {m.state === "degraded" && (
                            <span className="text-muted-foreground text-xs">{m.fails} fallos seguidos</span>
                          )}
                          {m.state !== "ok" && (
                            <Button
                              size="icon"
                              variant="ghost"
                              className="size-7"
                              aria-label="Restablecer ahora"
                              title="Restablecer ahora: cierra el circuito y la próxima llamada volverá a probar esta configuración"
                              onClick={() => void recover(m.profile_id)}
                            >
                              <RotateCcwIcon className="size-3.5" />
                            </Button>
                          )}
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center gap-x-3 pl-7 text-muted-foreground text-xs">
                        <code className="truncate font-mono">{m.model}</code>
                        {!m.active && <span>Prioridad {m.priority}</span>}
                      </div>
                      {m.last_error && (
                        <p className="truncate pl-7 font-mono text-muted-foreground text-xs" title={m.last_error}>
                          {m.last_error}
                        </p>
                      )}
                    </div>
                  );
                })}
                {chain.length === 0 && (
                  <div className="rounded-lg border border-dashed p-4 text-center text-muted-foreground text-sm">
                    Sin configuraciones
                  </div>
                )}
              </div>

              <div className="rounded-lg border border-dashed p-3 text-muted-foreground text-xs leading-relaxed">
                La configuración activa siempre va primero; las demás se ordenan por prioridad de mayor a menor (se
                define en cada una). Tras un fallo entra en espera (60s → 5min → 30min), durante la cual se omite, y
                luego vuelve sola. Se omiten las configuraciones cuya ventana de contexto no alcanza. Los agentes y
                tareas con un modelo asignado no participan en la rotación de forma predeterminada.
              </div>
            </>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}

// ─────────────────────────────────────────────────────────────────────────────
// Panel lateral de configuración de modelo (crear / editar comparten el mismo formulario)
// ─────────────────────────────────────────────────────────────────────────────

function ProfileSheet({
  profile,
  open,
  onOpenChange,
  onSaved,
}: {
  profile: LLMProfile | null; // null = nueva
  open: boolean;
  onOpenChange: (o: boolean) => void;
  onSaved: (id: string) => void;
}) {
  const isNew = !profile;
  const [name, setName] = React.useState("");
  const [format, setFormat] = React.useState<"anthropic" | "openai" | "openai-responses">("anthropic");
  const [model, setModel] = React.useState("");
  const [baseUrl, setBaseUrl] = React.useState("");
  const [proxy, setProxy] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [keyHint, setKeyHint] = React.useState("");
  const [rps, setRps] = React.useState("0");
  const [rpm, setRpm] = React.useState("0");
  const [cw, setCw] = React.useState("0"); // ventana de contexto (K tokens); 0 = 200K de forma predeterminada
  const [thinkingType, setThinkingType] = React.useState(NONE);
  const [effort, setEffort] = React.useState(NONE);
  const [priority, setPriority] = React.useState("0"); // posición en la rotación; cuanto mayor, antes va
  const [poolExclude, setPoolExclude] = React.useState(false);
  const [streaming, setStreaming] = React.useState(true); // true = streaming (predeterminado); false = sin streaming
  const [maxTokens, setMaxTokens] = React.useState("0"); // límite de salida por respuesta; 0 = no se envía
  const [maxTokensField, setMaxTokensField] = React.useState(NONE); // nombre del campo que se usa para el límite; NONE = max_tokens
  const [sessionHeaderKey, setSessionHeaderKey] = React.useState(""); // nombre de la cabecera de sesión personalizada; vacío = no se envía
  const [retry, setRetry] = React.useState<LLMRetryOverride>(ZERO_OVERRIDE); // reintentos propios de esta configuración; todo en 0 = sigue los globales
  const [testing, setTesting] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [models, setModels] = React.useState<string[]>([]);
  const [loadingModels, setLoadingModels] = React.useState(false);
  const [modelsOpen, setModelsOpen] = React.useState(false);

  // Cada vez que se abre, el formulario se llena con el profile recibido (si es nueva, se restablece a los
  // valores predeterminados). Cerrar y volver a abrir el panel es un comienzo limpio, sin restos de la configuración anterior.
  React.useEffect(() => {
    if (!open) return;
    setName(profile?.name ?? "");
    setFormat(profile?.format === "openai" || profile?.format === "openai-responses" ? profile.format : "anthropic");
    setModel(profile?.model ?? "");
    setBaseUrl(profile?.base_url ?? "");
    setProxy(profile?.proxy ?? "");
    setRps(String(profile?.rate_per_second ?? 0));
    setRpm(String(profile?.rate_per_minute ?? 0));
    setCw(String(profile?.context_window_k ?? 0));
    setThinkingType(fromStore(profile?.thinking_type));
    setEffort(fromStore(profile?.reasoning_effort));
    setPriority(String(profile?.priority ?? 0));
    setPoolExclude(profile?.pool_exclude ?? false);
    setStreaming(profile?.streaming ?? true);
    setMaxTokens(String(profile?.max_tokens ?? 0));
    setMaxTokensField(fromStore(profile?.max_tokens_field));
    setSessionHeaderKey(profile?.session_header_key ?? "");
    setRetry(profile?.retry ?? ZERO_OVERRIDE);
    setApiKey("");
    setKeyHint(profile?.api_key_hint ?? "");
    setModels([]);
    setModelsOpen(false);
  }, [open, profile]);

  const profileId = profile ? Number(profile.id) : undefined;

  async function loadModels() {
    if (loadingModels) return;
    setLoadingModels(true);
    setModels([]);
    try {
      const r = await api.fetchLLMModels(format, baseUrl, apiKey, proxy, profileId);
      if (r.ok && r.models && r.models.length > 0) {
        setModels(r.models);
        setModelsOpen(true);
        toast.success(`${r.models.length} modelos cargados`);
      } else {
        toast.error(`No se pudieron cargar los modelos: ${r.error ?? "No se obtuvieron modelos"}`);
      }
    } catch (e) {
      toast.error(`Error al cargar los modelos: ${(e as Error).message}`);
    } finally {
      setLoadingModels(false);
    }
  }

  async function testConnection() {
    if (testing) return;
    setTesting(true);
    try {
      // Prueba con los parámetros de razonamiento que la configuración usará de verdad, para que un modelo que no
      // admite ese campo falle aquí y no recién al ejecutar una tarea. Se envía el profile id: si el cuadro de Key queda vacío, se usa la Key guardada.
      const r = await api.testLLM(
        format,
        model,
        baseUrl,
        apiKey,
        proxy,
        toStore(thinkingType),
        toStore(effort),
        profileId,
        streaming,
        sessionHeaderKey.trim(),
      );
      // También se muestra el contenido de la respuesta: solo si se ve que el modelo de verdad contestó equivale a que funcione en una sesión.
      if (r.ok)
        toast.success(`Conexión correcta · ${r.latency_ms ?? "?"}ms · ${r.model ?? model}`, {
          description: r.reply ? `Respuesta: ${r.reply}` : undefined,
        });
      else toast.error(`Error de conexión: ${r.error ?? "Desconocido"}`);
    } catch (e) {
      toast.error(`Error en la prueba: ${(e as Error).message}`);
    } finally {
      setTesting(false);
    }
  }

  async function save() {
    if (!name.trim() || !model.trim()) {
      toast.error("Ingresa el nombre y el modelo");
      return;
    }
    if (saving) return;
    setSaving(true);
    try {
      const { id } = await api.saveLLMProfile({
        ...(profile ? { id: Number(profile.id) } : {}),
        name: name.trim(),
        format,
        model: model.trim(),
        base_url: baseUrl.trim(),
        proxy: proxy.trim(),
        api_key: apiKey,
        rate_per_second: Number(rps) || 0,
        rate_per_minute: Number(rpm) || 0,
        context_window_k: Number(cw) || 0,
        thinking_type: toStore(thinkingType),
        reasoning_effort: toStore(effort),
        priority: Number(priority) || 0,
        pool_exclude: poolExclude,
        streaming,
        max_tokens: Math.max(0, Number(maxTokens) || 0),
        // El nombre del campo solo tiene sentido en openai (Chat Completions); los demás formatos vuelven siempre al
        // valor predeterminado. El backend repite la misma normalización; aquí solo se evita que la interfaz envíe valores contradictorios.
        max_tokens_field: format === "openai" ? toStore(maxTokensField) : "",
        session_header_key: sessionHeaderKey.trim(),
        retry,
      });
      if (isNew) toast.success(`Creada: ${name.trim()} (para usarla, márcala como activa en su tarjeta) `);
      else
        toast.success(
          profile?.is_default ? "Guardado; la configuración activa se aplica de inmediato, sin reiniciar" : "Guardado",
        );
      onSaved(String(id));
      onOpenChange(false);
    } catch (e) {
      toast.error(`No se pudo guardar: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        className="flex flex-col gap-0 p-0 data-[side=right]:min-w-[420px] data-[side=right]:sm:max-w-xl"
      >
        <SheetHeader className="px-4">
          <SheetTitle className="flex items-center gap-2">
            {isNew ? "Nueva configuración de modelo" : `Editar: ${profile?.name}`}
            {profile?.is_default && (
              <Badge variant="outline" className="border-amber-400/50 text-amber-500">
                Activa
              </Badge>
            )}
          </SheetTitle>
          <SheetDescription>
            {isNew
              ? "Las configuraciones nuevas no se activan solas; haz clic en “Marcar como activa” en la tarjeta."
              : "Después de editar, haz clic en Guardar; la configuración activa se aplica de inmediato a todos los agentes."}
          </SheetDescription>
        </SheetHeader>

        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="grid gap-2">
              <Label htmlFor="p-name">Nombre</Label>
              <Input
                id="p-name"
                placeholder="p. ej., OpenAI producción"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <div className="grid gap-2">
              <Label>Formato</Label>
              <Select value={format} onValueChange={(v) => setFormat(v as "anthropic" | "openai" | "openai-responses")}>
                <SelectTrigger>
                  <SelectValue placeholder="Seleccionar formato" />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="anthropic">Anthropic</SelectItem>
                  <SelectItem value="openai">OpenAI (Chat Completions)</SelectItem>
                  <SelectItem value="openai-responses">OpenAI (Responses API)</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-model">Modelo</Label>
            <div className="flex gap-2">
              <Input
                id="p-model"
                className="font-mono"
                placeholder="claude-opus-4-8"
                value={model}
                onChange={(e) => setModel(e.target.value)}
              />
              {/* modal: el contenido de este Popover se envía mediante portal a <body>, fuera del bloqueo de desplazamiento del Sheet;
                  sin modal, la lista se muestra pero no se puede desplazar. Con modal pasa a tener el bloqueo de desplazamiento superior. */}
              <Popover open={modelsOpen} onOpenChange={setModelsOpen} modal>
                <PopoverTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="icon"
                    className="shrink-0"
                    disabled={loadingModels}
                    onClick={loadModels}
                    title="Cargar los modelos disponibles desde la API"
                  >
                    {loadingModels ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />}
                  </Button>
                </PopoverTrigger>
                {models.length > 0 && (
                  <PopoverContent className="max-h-72 w-72 gap-0 overflow-y-auto overscroll-contain p-1" align="end">
                    {models.map((m) => (
                      <button
                        key={m}
                        type="button"
                        className="w-full shrink-0 rounded-md px-2 py-1.5 text-left font-mono text-xs hover:bg-accent hover:text-accent-foreground"
                        onClick={() => {
                          setModel(m);
                          setModelsOpen(false);
                        }}
                      >
                        {m}
                      </button>
                    ))}
                  </PopoverContent>
                )}
              </Popover>
            </div>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-base-url">Base URL (opcional)</Label>
            <Input
              id="p-base-url"
              className="font-mono"
              placeholder="https://api.openai.com/v1"
              value={baseUrl}
              onChange={(e) => setBaseUrl(e.target.value)}
            />
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-proxy">Proxy (opcional)</Label>
            <Input
              id="p-proxy"
              className="font-mono"
              placeholder="socks5://user:pass@127.0.0.1:1080 · http://127.0.0.1:8080"
              value={proxy}
              onChange={(e) => setProxy(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">
              Solo las solicitudes salientes al LLM usan este proxy; admite http/https/socks5 y puede incluir
              usuario/contraseña (p. ej., socks5://user:pass@host:port; las contraseñas con caracteres especiales deben
              ir codificadas para URL); vacío = sin proxy (conexión directa).
            </p>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-session-header">Cabecera de sesión personalizada (opcional)</Label>
            <Input
              id="p-session-header"
              className="font-mono"
              placeholder="p. ej., x-session-id (vacío = no enviar)"
              value={sessionHeaderKey}
              onChange={(e) => setSessionHeaderKey(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">
              Si ingresas el nombre de la cabecera, cada solicitud la incluirá con el valor{" "}
              <b>el ID de la sesión actual</b> (p. ej., conv-12 en conversaciones o exp3-worker-i87 en workers). Sirve
              para gateways que usan la cabecera para la caché de prompts o el enrutamiento fijo; el valor se mantiene
              entre rondas de una misma sesión y cambia entre sesiones. Vacío = no enviar.
            </p>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-api-key">API Key</Label>
            <Input
              id="p-api-key"
              type="password"
              placeholder={keyHint ? `Ya definida (${keyHint}); déjala vacía para conservarla` : "sk-…"}
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
            />
          </div>

          <div className="grid gap-4 sm:grid-cols-3">
            <div className="grid gap-2">
              <Label htmlFor="p-rps">Límite por segundo</Label>
              <Input id="p-rps" type="number" min={0} value={rps} onChange={(e) => setRps(e.target.value)} />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="p-rpm">Límite por minuto</Label>
              <Input id="p-rpm" type="number" min={0} value={rpm} onChange={(e) => setRpm(e.target.value)} />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="p-cw">Ventana de contexto (K)</Label>
              <Input
                id="p-cw"
                type="number"
                min={0}
                max={1000}
                value={cw}
                onChange={(e) => setCw(e.target.value)}
                placeholder="200"
              />
            </div>
          </div>
          <p className="-mt-2 text-muted-foreground text-xs">
            Límite 0 = sin límite, compartido por todos los agentes. La ventana de contexto se mide en K (miles de
            tokens): 0 = 200K predeterminado, máximo 1000 (1M). Define el umbral de compresión: si es demasiado alta,
            puede que nunca se comprima.
          </p>

          <div className="grid gap-3 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-4">
              <div className="grid gap-0.5">
                <Label htmlFor="p-priority" className="text-sm">
                  Prioridad en la rotación
                </Label>
                <p className="text-muted-foreground text-xs">
                  Se eligen primero los números más altos; la configuración activa siempre va primera, sin importar este
                  valor. Las de igual prioridad se alternan y reparten la cuota.
                </p>
              </div>
              <Input
                id="p-priority"
                type="number"
                className="w-24 shrink-0"
                value={priority}
                onChange={(e) => setPriority(e.target.value)}
              />
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">No participa en la rotación</Label>
                <p className="text-muted-foreground text-xs">
                  Al activarlo, no se usa como destino de conmutación (aunque un agente o tarea puede asignarla
                  explícitamente). Útil para configuraciones dedicadas a un agente o costosas que no quieres que otros
                  consuman cuando fallan.
                </p>
              </div>
              <Switch checked={poolExclude} onCheckedChange={setPoolExclude} aria-label="No participa en la rotación" />
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">Salida por streaming · streaming</Label>
                <p className="text-muted-foreground text-xs">
                  Activado (predeterminado): usa SSE, con progreso y conteo de tokens en tiempo real. Desactivado: usa
                  una respuesta normal (stream:false, llega completa de una vez), que evita las malas implementaciones
                  de SSE de algunos gateways (tramas vacías / falta del campo thinking), a cambio de perder el progreso
                  en tiempo real.
                </p>
              </div>
              <Switch checked={streaming} onCheckedChange={setStreaming} aria-label="Salida por streaming" />
            </div>
          </div>

          <div className="grid gap-3 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-4">
              <div className="grid gap-0.5">
                <Label htmlFor="p-max-tokens" className="text-sm">
                  Límite de salida · max tokens
                </Label>
                <p className="text-muted-foreground text-xs">
                  Máximo de tokens por respuesta, enviado en cada solicitud. 0 (predeterminado) = omitir el campo y usar
                  el valor del servidor. No es lo mismo que la “ventana de contexto” de arriba, que es la capacidad
                  total del modelo y solo se usa localmente para calcular el umbral de compresión. Si es demasiado bajo,
                  un modelo de razonamiento puede cortarse mientras piensa y no responder nada.
                </p>
              </div>
              <Input
                id="p-max-tokens"
                type="number"
                min={0}
                className="w-28 shrink-0"
                value={maxTokens}
                onChange={(e) => setMaxTokens(e.target.value)}
                placeholder="0"
              />
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">Nombre del campo de límite</Label>
                <p className="text-muted-foreground text-xs">{MAX_TOKENS_FIELD_HINTS[format]}</p>
              </div>
              <Select
                value={format === "openai" ? maxTokensField : NONE}
                onValueChange={setMaxTokensField}
                disabled={format !== "openai"}
              >
                <SelectTrigger className="w-56 shrink-0">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {MAX_TOKENS_FIELDS.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="grid gap-3 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-4">
              <div className="grid gap-0.5">
                <Label className="text-sm">Interruptor de razonamiento · thinking.type</Label>
                <p className="text-muted-foreground text-xs">
                  Define si se envía el campo thinking. No enviar = se omite (compatible con MiniMax, etc.); desactivar
                  = envía disabled; activar = envía enabled. Es independiente de la intensidad de abajo.
                </p>
              </div>
              <Select value={thinkingType} onValueChange={setThinkingType}>
                <SelectTrigger className="w-32 shrink-0">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {THINKING_TYPES.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">Intensidad de razonamiento · reasoning_effort</Label>
                <p className="text-muted-foreground text-xs">
                  Nivel de intensidad independiente (OpenAI 'reasoning_effort' / Anthropic 'output_config.effort').
                  Algunas API no tienen el campo thinking y activan el razonamiento solo con la intensidad, así que
                  puedes definirla sola sin enviar el interruptor.
                </p>
              </div>
              <Select value={effort} onValueChange={setEffort}>
                <SelectTrigger className="w-32 shrink-0">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {EFFORT_LEVELS.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <ProfileRetryFields value={retry} onChange={setRetry} />
        </div>

        <div className="flex gap-2 border-t px-4 py-3">
          <Button variant="outline" onClick={testConnection} disabled={testing}>
            {testing ? <Loader2Icon className="animate-spin" /> : <PlugZapIcon />}
            {testing ? "Probando…" : "Probar conexión"}
          </Button>
          <Button onClick={save} disabled={saving} className="flex-1">
            {saving && <Loader2Icon className="animate-spin" />}
            {!saving && (isNew ? <PlusIcon /> : <SaveIcon />)}
            {isNew ? "Crear" : "Guardar"}
          </Button>
        </div>
      </SheetContent>
    </Sheet>
  );
}

// ─────────────────────────────────────────────────────────────────────────────

export default function LLMPage() {
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  const [pool, setPool] = React.useState<LLMPoolStatus | null>(null);
  const [poolOpen, setPoolOpen] = React.useState(false);
  // El estado abierto/cerrado del panel y su contenido se guardan por separado: al cerrar, editing no cambia; si
  // no, durante la animación de cierre el título pasaría de «Editar: X» a «Nueva» por un instante. editing = null significa nueva.
  const [editOpen, setEditOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<LLMProfile | null>(null);
  const openEditor = React.useCallback((p: LLMProfile | null) => {
    setEditing(p);
    setEditOpen(true);
  }, []);

  const loadPool = React.useCallback(async () => {
    try {
      setPool(await api.llmPool());
    } catch {
      /* ignorar */
    }
  }, []);

  const load = React.useCallback(async () => {
    try {
      setProfiles(await api.llmProfiles());
    } catch {
      /* ignorar */
    }
    await loadPool();
  }, [loadPool]);

  React.useEffect(() => {
    void load();
  }, [load]);

  // La insignia de salud de la tarjeta toma el estado de la rotación por profile id.
  const health = React.useMemo(() => {
    const m = new Map<string, LLMPoolMember>();
    for (const c of pool?.chain ?? []) m.set(c.profile_id, c);
    return m;
  }, [pool]);

  async function activate(id: string, name: string) {
    try {
      await api.activateLLMProfile(id);
      toast.success(`Activada: ${name}`);
      await load();
    } catch (e) {
      toast.error(`No se pudo activar: ${(e as Error).message}`);
    }
  }

  async function remove(p: LLMProfile) {
    if (p.is_default) {
      toast.error("No se puede eliminar la configuración activa");
      return;
    }
    try {
      await api.deleteLLMProfile(p.id);
      toast.success(`Eliminada: ${p.name}`);
      await load();
    } catch (e) {
      toast.error(`No se pudo eliminar: ${(e as Error).message}`);
    }
  }

  const poolOn = pool?.enabled ?? false;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="font-semibold text-xl tracking-tight">LLM</h1>
          <p className="text-muted-foreground text-sm">
            Formato, modelo y límites compartidos por todos los agentes. Haz clic en una tarjeta para editarla; la que
            tiene estrella es la activa.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="outline" onClick={() => setPoolOpen(true)}>
            <ZapIcon /> Rotación
            {poolOn && (
              <Badge variant="outline" className="ml-1 border-emerald-500/50 text-emerald-600 dark:text-emerald-400">
                Activado
              </Badge>
            )}
          </Button>
          <Button size="sm" variant="outline" onClick={() => openEditor(null)}>
            <PlusIcon /> Nueva
          </Button>
        </div>
      </div>

      <Tabs defaultValue="profiles" className="flex-1">
        <TabsList>
          <TabsTrigger value="profiles">Configuración del modelo</TabsTrigger>
          <TabsTrigger value="retry">Reintentos y esperas</TabsTrigger>
        </TabsList>

        <TabsContent value="profiles" className="mt-4">
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {profiles.map((p) => {
              const h = healthOf(p, health.get(p.id));
              return (
                // biome-ignore lint/a11y/useSemanticElements: la tarjeta contiene sus propios botones; un <button> nativo los anidaría (HTML no válido)
                <Card
                  key={p.id}
                  role="button"
                  tabIndex={0}
                  onClick={() => openEditor(p)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      openEditor(p);
                    }
                  }}
                  className={cn(
                    "cursor-pointer gap-0 py-4 outline-none transition-colors hover:border-foreground/30",
                    p.is_default && "border-amber-400/50 bg-amber-400/5",
                  )}
                >
                  <CardContent className="grid gap-2 px-4">
                    <div className="flex items-start gap-2">
                      <StarIcon
                        className={cn(
                          "mt-0.5 size-4 shrink-0",
                          p.is_default ? "fill-amber-400 text-amber-400" : "text-muted-foreground",
                        )}
                      />
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="truncate font-medium text-sm">{p.name}</span>
                          <Badge variant="outline" className="uppercase">
                            {p.format}
                          </Badge>
                          <Badge variant="outline" className={cn("ml-auto", h.cls)} title={h.hint}>
                            {h.label}
                          </Badge>
                        </div>
                        <code className="mt-1 block truncate font-mono text-muted-foreground text-xs">{p.model}</code>
                      </div>
                    </div>

                    <div className="flex flex-wrap gap-x-3 gap-y-0.5 pl-6 text-muted-foreground text-xs">
                      {p.api_key_hint && <span>{p.api_key_hint}</span>}
                      <span>
                        {p.rate_per_second}/s · {p.rate_per_minute}/min
                      </span>
                      {p.proxy && <span className="truncate">Proxy {p.proxy}</span>}
                      {p.reasoning_effort && (
                        <span>Razonamiento {p.reasoning_effort === "off" ? "desactivado" : p.reasoning_effort}</span>
                      )}
                      {/* Los dos campos de la rotación solo tienen sentido con la rotación encendida; apagada, no ocupan espacio */}
                      {poolOn &&
                        !p.is_default &&
                        (p.pool_exclude ? <span>Fuera de la rotación</span> : <span>Prioridad {p.priority ?? 0}</span>)}
                    </div>

                    <div className="mt-1 flex gap-2">
                      <Button
                        size="sm"
                        variant="outline"
                        className="flex-1"
                        disabled={p.is_default}
                        onClick={(e) => {
                          e.stopPropagation();
                          void activate(p.id, p.name);
                        }}
                      >
                        {p.is_default ? "Activa" : "Marcar como activa"}
                      </Button>
                      <Button
                        size="icon"
                        variant="outline"
                        aria-label="Eliminar configuración"
                        onClick={(e) => {
                          e.stopPropagation();
                          void remove(p);
                        }}
                      >
                        <Trash2Icon className="text-destructive" />
                      </Button>
                    </div>
                  </CardContent>
                </Card>
              );
            })}
            {profiles.length === 0 && (
              <div className="col-span-full rounded-lg border border-dashed p-10 text-center text-muted-foreground text-sm">
                Aún no hay configuraciones de modelo; haz clic en “Nueva” arriba a la derecha para crear la primera.
              </div>
            )}
          </div>
        </TabsContent>

        <TabsContent value="retry" className="mt-4">
          <RetryPolicyPanel />
        </TabsContent>
      </Tabs>

      <ProfileSheet profile={editing} open={editOpen} onOpenChange={setEditOpen} onSaved={() => void load()} />
      <PoolSheet open={poolOpen} onOpenChange={setPoolOpen} pool={pool} onReload={loadPool} />
    </div>
  );
}
