"use client";

import * as React from "react";

import { BellIcon, PlusIcon, SendIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import type { NotificationChannel, NotificationFilter, NotificationMeta } from "@/lib/types";

import {
  CHANNEL_FIELDS,
  type ChannelForm,
  emptyForm,
  KIND_LABEL,
  parseIDs,
  parseKeywords,
  parseKV,
  SEVERITY_OPTIONS,
} from "./_components/channel-fields";
import { ConfigField, FilterSummary } from "./_components/channel-form";
import { DeliveryList } from "./_components/delivery-list";
import { formatBacklog, StatTile } from "./_components/stat-tile";

// Esta página solo se encarga de la orquestación: cargar datos, mantener el estado del formulario y llamar a las interfaces.
// La definición y el análisis de los campos están en _components/channel-fields.ts; los controles y el resumen
// de filtros, en _components/channel-form.tsx; y el registro de entregas, en _components/delivery-list.tsx.
// Están separados porque cada uno se entiende por sí solo; todo junto en un archivo, esta página rondaba las 1100 líneas.
export default function NotifyPage() {
  const [meta, setMeta] = React.useState<NotificationMeta | null>(null);
  const [channels, setChannels] = React.useState<NotificationChannel[]>([]);
  const [tab, setTab] = React.useState<"channels" | "deliveries">("channels");

  const [open, setOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<NotificationChannel | null>(null);
  const [form, setForm] = React.useState<ChannelForm>(emptyForm("dingtalk"));
  const [saving, setSaving] = React.useState(false);
  const [testing, setTesting] = React.useState(false);

  const [globalSaving, setGlobalSaving] = React.useState(false);
  const [baseURL, setBaseURL] = React.useState("");
  const [digestMin, setDigestMin] = React.useState("");

  const load = React.useCallback(() => {
    api
      .notifyMeta()
      .then((m) => {
        setMeta(m);
        setBaseURL(m.public_base_url);
        setDigestMin(m.digest_interval_min);
      })
      .catch((e) => toast.error("No se pudo leer la configuración de notificaciones: " + (e as Error).message));
    // Si falla la carga de la lista de canales hay que informarlo: un fallo silencioso se vería como «no hay
    // ningún canal» y el usuario creería que perdió la configuración, lo que alarma más que mostrar el error.
    api
      .notifyChannels()
      .then(setChannels)
      .catch((e) => toast.error("No se pudo leer la lista de canales: " + (e as Error).message));
  }, []);
  React.useEffect(() => {
    load();
  }, [load]);

  function setF(patch: Partial<ChannelForm>) {
    setForm((f) => ({ ...f, ...patch }));
  }
  function setCfg(key: string, value: unknown) {
    setForm((f) => ({ ...f, config: { ...f.config, [key]: value } }));
  }

  function openAdd() {
    setEditing(null);
    setForm(emptyForm(meta?.kinds[0]?.kind ?? "dingtalk"));
    setOpen(true);
  }

  function openEdit(ch: NotificationChannel) {
    setEditing(ch);
    // En el backend filter es un struct de Go y siempre se serializa como objeto (nunca null), así que no necesita respaldo.
    const f = ch.filter;
    setForm({
      name: ch.name,
      kind: ch.kind,
      mode: ch.mode,
      enabled: ch.enabled,
      ratePerMin: String(ch.rate_per_min),
      // En el config que devuelve el backend las credenciales son valores enmascarados; se ponen tal cual en el
      // formulario y se envían de vuelta tal cual, y con eso el backend conserva el valor original de la base de datos.
      config: { ...ch.config },
      minSeverity: f.min_severity ?? "",
      includeText: (f.vulnclass_include ?? []).join("\n"),
      excludeText: (f.vulnclass_exclude ?? []).join("\n"),
      taskIDsText: (f.task_ids ?? []).join(","),
      assetIDsText: (f.asset_ids ?? []).join(","),
      onStatusChange: f.on_status_change ?? false,
    });
    setOpen(true);
  }

  // buildConfig convierte el estado del formulario en el config del canal.
  //
  // La única regla, con dos clases de valores:
  //   - Los valores enmascarados ("__masked__...") se devuelven tal cual → el backend los interpreta como «este campo no cambió, conservar el valor de la base de datos»
  //   - Todo lo demás se envía como lo escribió el usuario; una cadena vacía significa «vaciar este campo»
  //
  // No se da un trato especial a los campos de credenciales (por ejemplo, «si la credencial queda vacía, se
  // omite») porque eso haría que el usuario **no pudiera borrar** una clave mal puesta: ninguna acción de la
  // interfaz podría expresar «quiero eliminarla». Con la regla actual, vaciar el cuadro equivale a vaciar el
  // campo, con una semántica única y bajo control del usuario.
  // Los valores enmascarados no aparecen en el cuadro de entrada (ver ConfigField), así que «hay texto en el
  // cuadro» siempre equivale a «lo escribió el usuario».
  function buildConfig(): Record<string, unknown> {
    const defs = CHANNEL_FIELDS[form.kind] ?? [];
    const out: Record<string, unknown> = {};
    for (const d of defs) {
      const raw = form.config[d.key];
      if (d.kind === "switch") {
        out[d.key] = raw === true;
        continue;
      }
      if (typeof raw === "string" && raw.startsWith("__masked__")) {
        out[d.key] = raw;
        continue;
      }
      if (d.kind === "number") {
        const n = Number(raw);
        out[d.key] = Number.isFinite(n) && n > 0 ? n : 0;
        continue;
      }
      if (d.kind === "kv") {
        out[d.key] = parseKV(String(raw ?? ""));
        continue;
      }
      if (d.kind === "list") {
        out[d.key] = String(raw ?? "")
          .split(/[\s,，]+/)
          .map((s) => s.trim())
          .filter(Boolean);
        continue;
      }
      out[d.key] = String(raw ?? "").trim();
    }
    return out;
  }

  function buildFilter(): NotificationFilter {
    return {
      min_severity: form.minSeverity || undefined,
      vulnclass_include: parseKeywords(form.includeText),
      vulnclass_exclude: parseKeywords(form.excludeText),
      task_ids: parseIDs(form.taskIDsText),
      asset_ids: parseIDs(form.assetIDsText),
      on_status_change: form.onStatusChange,
    };
  }

  async function saveForm() {
    if (!form.name.trim()) {
      toast.error("Ingresa el nombre del canal");
      return;
    }
    setSaving(true);
    try {
      const payload = {
        name: form.name.trim(),
        kind: form.kind,
        mode: form.mode,
        enabled: form.enabled,
        config: buildConfig(),
        filter: buildFilter(),
        rate_per_min: form.ratePerMin.trim() === "" ? undefined : Number(form.ratePerMin),
      };
      if (editing) {
        await api.notifyUpdateChannel(editing.id, payload);
        toast.success("Guardado");
        setOpen(false);
      } else {
        await api.notifyCreateChannel(payload);
        toast.success("Canal agregado");
        setOpen(false);
      }
      load();
    } catch (e) {
      toast.error("No se pudo guardar: " + (e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  async function testChannel() {
    if (!editing) return;
    setTesting(true);
    try {
      const r = await api.notifyTestChannel(editing.id);
      toast.success(`Mensaje de prueba enviado (${r.latency_ms} ms); confírmalo en el grupo`);
    } catch (e) {
      // El backend devuelve fielmente el error original del canal; es la única pista para revisar la configuración, así que se muestra tal cual.
      toast.error("Falló la prueba: " + (e as Error).message, { duration: 12000 });
    } finally {
      setTesting(false);
    }
  }

  async function removeChannel(ch: NotificationChannel) {
    try {
      await api.notifyDeleteChannel(ch.id);
      toast.success(`Eliminada: ${ch.name}`);
      setOpen(false);
      load();
    } catch (e) {
      toast.error("No se pudo eliminar: " + (e as Error).message);
    }
  }

  async function toggleEnabled(ch: NotificationChannel) {
    try {
      await api.notifyUpdateChannel(ch.id, { enabled: !ch.enabled });
      load();
    } catch (e) {
      toast.error("Error en la operación: " + (e as Error).message);
    }
  }

  async function toggleGlobal(on: boolean) {
    setGlobalSaving(true);
    try {
      await api.setSettings({ notify_enabled: on });
      setMeta((m) => (m ? { ...m, enabled: on } : m));
      toast.success(on ? "Notificaciones activadas" : "Notificaciones en pausa");
    } catch (e) {
      toast.error("Error en la operación: " + (e as Error).message);
    } finally {
      setGlobalSaving(false);
    }
  }

  async function saveGlobal() {
    setGlobalSaving(true);
    try {
      const patch: Record<string, unknown> = { notify_public_base_url: baseURL.trim() };
      const n = Number(digestMin);
      if (Number.isFinite(n) && n > 0) patch.notify_digest_interval_min = n;
      await api.setSettings(patch);
      toast.success("Guardado");
      load();
    } catch (e) {
      toast.error("No se pudo guardar: " + (e as Error).message);
    } finally {
      setGlobalSaving(false);
    }
  }

  const fields = CHANNEL_FIELDS[form.kind] ?? [];
  const secretKeys = new Set(meta?.kinds.find((k) => k.kind === form.kind)?.secret_keys ?? []);
  const defaultRate = meta?.kinds.find((k) => k.kind === form.kind)?.default_rate_per_min ?? 0;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Notificaciones</h1>
          <p className="text-muted-foreground text-sm">
            Al detectar una vulnerabilidad, avisa por DingTalk / Feishu / WeCom y otros canales · Cada canal define su
            momento de envío y sus filtros
          </p>
        </div>
        {meta && (
          // Se usa div y no label: Switch ya trae aria-label, y envolverlo en otro label
          // no lo asociaría a ningún control nativo y además daría a entender que hacer clic en el texto lo cambia.
          <div className="flex shrink-0 items-center gap-2 text-sm">
            <span className="text-muted-foreground">Interruptor general</span>
            <Switch
              checked={meta.enabled}
              disabled={globalSaving}
              onCheckedChange={toggleGlobal}
              aria-label="Interruptor general de notificaciones"
            />
          </div>
        )}
      </div>

      {meta && (
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
          <StatTile label="Canal" value={`${meta.stats.channels_on} / ${meta.stats.channels}`} hint="Activos / total" />
          <StatTile label="Enviadas hoy" value={String(meta.stats.sent_today)} />
          <StatTile label="Pendiente" value={String(meta.stats.pending)} />
          <StatTile
            label="Fallida"
            value={String(meta.stats.failed)}
            tone={meta.stats.failed > 0 ? "red" : undefined}
          />
          <StatTile
            label="Mayor espera"
            value={formatBacklog(meta.stats.backlog_age_ms)}
            // La antigüedad del atraso es mucho más útil que la cantidad: 3 elementos atrasados pueden llevar de 3 segundos a 3 horas.
            hint={meta.stats.backlog_age_ms > 5 * 60_000 ? "Los envíos pueden estar detenidos" : undefined}
            tone={meta.stats.backlog_age_ms > 5 * 60_000 ? "red" : undefined}
          />
        </div>
      )}

      <Card className="gap-3">
        <CardHeader>
          <CardTitle className="text-base">Ajustes globales</CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="n-base">URL de acceso</Label>
            <Input
              id="n-base"
              placeholder="https://artex.example.com"
              value={baseURL}
              onChange={(e) => setBaseURL(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">
              Dirección a la que apunta el botón “Ver detalles” de los mensajes. Si la dejas vacía, no se muestra el
              botón.
            </p>
          </div>
          <div className="grid gap-2">
            <Label htmlFor="n-digest">Intervalo de agrupación (minutos)</Label>
            <Input
              id="n-digest"
              type="number"
              min={1}
              max={1440}
              placeholder="30"
              value={digestMin}
              onChange={(e) => setDigestMin(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">Solo se aplica a los canales en modo “agrupado”.</p>
          </div>
          <div className="sm:col-span-2">
            <Button onClick={saveGlobal} disabled={globalSaving}>
              Guardar ajustes globales
            </Button>
          </div>
        </CardContent>
      </Card>

      <Tabs value={tab} onValueChange={(v) => setTab(v as "channels" | "deliveries")} className="flex flex-col gap-4">
        <TabsList>
          <TabsTrigger value="channels">Canal</TabsTrigger>
          <TabsTrigger value="deliveries">Historial de envíos</TabsTrigger>
        </TabsList>

        <TabsContent value="channels">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <button
              type="button"
              onClick={openAdd}
              className="text-foreground/70 border-foreground/70 hover:bg-muted/60 hover:shadow-sm flex min-h-[130px] flex-col items-center justify-center gap-2 rounded-xl border border-dashed transition"
            >
              <PlusIcon className="size-6" />
              <span className="text-sm">Agregar canal</span>
            </button>

            {channels.map((ch) => (
              <Card
                key={ch.id}
                onClick={() => openEdit(ch)}
                className="hover:border-primary/60 cursor-pointer gap-3 transition hover:shadow-sm"
              >
                <CardHeader>
                  <div className="flex items-center gap-2">
                    <BellIcon className="text-muted-foreground size-4 shrink-0" />
                    <CardTitle className="truncate text-base">{ch.name}</CardTitle>
                    {/* Toda la tarjeta admite clic (entra a editar), así que estos dos controles deben detener cada uno la propagación;
                        de lo contrario, activar/desactivar o eliminar también abriría la edición. stopPropagation se pone en el propio control,
                        sobre el elemento mismo, en vez de envolverlo en un div: envolverlo crearía un elemento estático que parece interactivo pero
                        «no tiene role», lo que dispara advertencias de a11y y es semánticamente incorrecto. */}
                    <div className="ml-auto flex items-center gap-2">
                      <Switch
                        checked={ch.enabled}
                        onCheckedChange={() => toggleEnabled(ch)}
                        onClick={(e) => e.stopPropagation()}
                        aria-label="Activar"
                      />
                      <Button
                        size="icon"
                        variant="outline"
                        aria-label="Eliminar"
                        onClick={(e) => {
                          e.stopPropagation();
                          // void descarta la Promise de forma explícita: removeChannel hace su propio catch y muestra el toast,
                          // así que aquí no hace falta await (onClick no es async).
                          void removeChannel(ch);
                        }}
                      >
                        <Trash2Icon className="text-destructive" />
                      </Button>
                    </div>
                  </div>
                </CardHeader>
                <CardContent className="grid gap-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant="outline">{KIND_LABEL[ch.kind] ?? ch.kind}</Badge>
                    <Badge variant="outline">{ch.mode === "digest" ? "Agrupado" : "Tiempo real"}</Badge>
                    {!ch.enabled && <Badge variant="outline">Desactivado</Badge>}
                  </div>
                  <FilterSummary filter={ch.filter} />
                </CardContent>
              </Card>
            ))}
          </div>
        </TabsContent>

        <TabsContent value="deliveries">
          <DeliveryList channels={channels} />
        </TabsContent>
      </Tabs>

      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent side="right" className="w-full data-[side=right]:sm:max-w-lg">
          <SheetHeader>
            <SheetTitle>{editing ? editing.name : "Agregar canal de notificación"}</SheetTitle>
            <SheetDescription>
              {KIND_LABEL[form.kind] ?? form.kind}
              {defaultRate > 0 ? ` · Límite predeterminado: ${defaultRate} mensajes/minuto` : " · Sin límite de envío"}
            </SheetDescription>
          </SheetHeader>

          <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4">
            <div className="grid gap-4 py-4">
              <div className="grid gap-2">
                <Label>Tipo de canal</Label>
                <Select
                  value={form.kind}
                  onValueChange={(v) => {
                    // Cambiar de tipo equivale a cambiar todo el juego de campos de credenciales; no se puede fusionar la configuración anterior.
                    setF({ kind: v, config: {} });
                  }}
                  disabled={!!editing}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(meta?.kinds ?? []).map((k) => (
                      <SelectItem key={k.kind} value={k.kind}>
                        {KIND_LABEL[k.kind] ?? k.kind}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {editing && (
                  <p className="text-muted-foreground text-xs">
                    El tipo de canal no se puede cambiar, porque requiere otras credenciales; crea un canal nuevo.
                  </p>
                )}
              </div>

              <div className="grid gap-2">
                <Label htmlFor="n-name">Nombre del canal</Label>
                <Input
                  id="n-name"
                  placeholder="Grupo de respuesta a incidentes / grupo de resumen diario"
                  value={form.name}
                  onChange={(e) => setF({ name: e.target.value })}
                />
              </div>

              {fields.length === 0 ? (
                <p className="text-muted-foreground text-sm">
                  El formulario de este canal no está definido (falta la entrada CHANNEL_FIELDS en la interfaz);
                  complétala y vuelve a intentarlo.
                </p>
              ) : (
                fields.map((d) => (
                  <ConfigField
                    key={d.key}
                    def={d}
                    value={form.config[d.key]}
                    isSecret={secretKeys.has(d.key)}
                    onChange={(v) => setCfg(d.key, v)}
                  />
                ))
              )}

              <div className="grid gap-2">
                <Label>Momento de envío</Label>
                <Select value={form.mode} onValueChange={(v) => setF({ mode: v as "realtime" | "digest" })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="realtime">Tiempo real · Un mensaje por cada vulnerabilidad</SelectItem>
                    <SelectItem value="digest">Agrupado · Un solo mensaje por intervalo</SelectItem>
                  </SelectContent>
                </Select>
                <p className="text-muted-foreground text-xs">
                  Para recibir “las graves en tiempo real y el resto resumido”, crea dos canales: uno en tiempo real con
                  umbral de severidad alta y otro agrupado sin límite de severidad.
                </p>
              </div>

              <div className="grid gap-2">
                <Label htmlFor="n-rate">Límite de envío (mensajes/minuto)</Label>
                <Input
                  id="n-rate"
                  type="number"
                  min={0}
                  placeholder={defaultRate > 0 ? String(defaultRate) : "0 = sin límite"}
                  value={form.ratePerMin}
                  onChange={(e) => setF({ ratePerMin: e.target.value })}
                />
                <p className="text-muted-foreground text-xs">
                  Vacío = valor predeterminado del canal; 0 = sin límite. Superarlo no descarta mensajes, solo retrasa
                  su envío.
                </p>
              </div>

              <div className="border-t pt-4">
                <p className="mb-3 text-sm font-medium">Filtros (vacío = sin filtro)</p>
                <div className="grid gap-4">
                  <div className="grid gap-2">
                    <Label>Severidad mínima</Label>
                    <Select
                      value={form.minSeverity || "all"}
                      onValueChange={(v) => setF({ minSeverity: v === "all" ? "" : v })}
                    >
                      <SelectTrigger>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {SEVERITY_OPTIONS.map((o) => (
                          <SelectItem key={o.value || "all"} value={o.value || "all"}>
                            {o.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-inc">Enviar solo estos tipos de vulnerabilidad</Label>
                    <Textarea
                      id="n-inc"
                      placeholder={"Inyección SQL\nEjecución de comandos"}
                      value={form.includeText}
                      onChange={(e) => setF({ includeText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      Una palabra clave por línea; coincide con parte del texto, sin distinguir mayúsculas. Vacío =
                      todos los tipos.
                    </p>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-exc">Excluir estos tipos de vulnerabilidad</Label>
                    <Textarea
                      id="n-exc"
                      placeholder={"Fuga de información"}
                      value={form.excludeText}
                      onChange={(e) => setF({ excludeText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      La exclusión tiene prioridad sobre la inclusión; si coinciden ambas, se excluye.
                    </p>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-tasks">Limitar a ID de tareas</Label>
                    <Input
                      id="n-tasks"
                      placeholder="1, 2, 3"
                      value={form.taskIDsText}
                      onChange={(e) => setF({ taskIDsText: e.target.value })}
                    />
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-assets">Limitar a ID de activos</Label>
                    <Input
                      id="n-assets"
                      placeholder="10, 11"
                      value={form.assetIDsText}
                      onChange={(e) => setF({ assetIDsText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      Tareas/activos: vacío = cualquiera; si lo completas, la vulnerabilidad debe coincidir con alguno.
                    </p>
                  </div>
                  <div className="flex items-center gap-2 text-sm">
                    <Switch
                      checked={form.onStatusChange}
                      onCheckedChange={(v) => setF({ onStatusChange: v })}
                      aria-label="Recibir cambios de estado"
                    />
                    Avisar también cuando cambie el estado de una vulnerabilidad (solo en modo tiempo real)
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-2 text-sm">
                <Switch checked={form.enabled} onCheckedChange={(v) => setF({ enabled: v })} aria-label="Activar" />
                Activar este canal
              </div>
            </div>

            <div className="flex gap-2 pt-2 pb-6">
              <Button onClick={saveForm} disabled={saving}>
                {editing ? "Guardar" : "Agregar"}
              </Button>
              {editing && (
                <Button variant="outline" onClick={testChannel} disabled={testing}>
                  <SendIcon /> Enviar mensaje de prueba
                </Button>
              )}
            </div>
          </div>
        </SheetContent>
      </Sheet>
    </div>
  );
}
