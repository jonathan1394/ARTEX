"use client";

import * as React from "react";

import { CpuIcon, FlaskConicalIcon, KeyboardIcon, RadioTowerIcon, SearchIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { CHAT_SEND_MODE_OPTIONS, type ChatSendMode, setChatSendMode, useChatSendMode } from "@/lib/chat-send-mode";
import type { Settings } from "@/lib/types";

import { UpdateCard } from "./_components/update-card";

export default function SystemSettingsPage() {
  const [trafficCapture, setTrafficCapture] = React.useState(false);
  const [agentTrafficBinding, setAgentTrafficBinding] = React.useState(false);
  const [webSearch, setWebSearch] = React.useState(false);
  const [backend, setBackend] = React.useState("ddgs");
  const [braveKeySet, setBraveKeySet] = React.useState(false);
  const [braveKeyInput, setBraveKeyInput] = React.useState("");
  const [tavilyKeySet, setTavilyKeySet] = React.useState(false);
  const [tavilyKeyInput, setTavilyKeyInput] = React.useState("");
  const [savingTavilyKey, setSavingTavilyKey] = React.useState(false);
  const [proxyInput, setProxyInput] = React.useState("");
  const [savingProxy, setSavingProxy] = React.useState(false);
  const [globalProxyInput, setGlobalProxyInput] = React.useState("");
  const [savingGlobalProxy, setSavingGlobalProxy] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [loaded, setLoaded] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [savingKey, setSavingKey] = React.useState(false);
  const [pyInterp, setPyInterp] = React.useState("");
  const [workers, setWorkers] = React.useState("3");
  const [savingWorkers, setSavingWorkers] = React.useState(false);
  // Alcance de la inyección de restricciones de operación (todo activado de forma predeterminada).
  const [injectPlanner, setInjectPlanner] = React.useState(true);
  const [injectWorker, setInjectWorker] = React.useState(true);
  // Función experimental: compresión de contexto de noa (desactivada de forma predeterminada).
  const [noaCompaction, setNoaCompaction] = React.useState(false);
  // Preferencia solo del frontend: no pasa por /api/settings, lee y escribe directamente en localStorage.
  const sendMode = useChatSendMode();

  const apply = React.useCallback((s: Settings) => {
    setTrafficCapture(!!s.traffic_capture);
    setAgentTrafficBinding(!!s.agent_traffic_binding);
    setWebSearch(!!s.web_search_enabled);
    setBackend(s.web_search_backend || "ddgs");
    setBraveKeySet(!!s.brave_key_set);
    setTavilyKeySet(!!s.tavily_key_set);
    setProxyInput(s.web_search_proxy ?? "");
    setGlobalProxyInput(s.global_proxy ?? "");
    setPyInterp(s.python_interpreter ?? "");
    setWorkers(String(s.workers ?? 3));
    setInjectPlanner(s.constraints_inject_planner !== false);
    setInjectWorker(s.constraints_inject_worker !== false);
    setNoaCompaction(!!s.noa_compaction);
  }, []);

  const saveWorkers = () => {
    const n = Number(workers);
    if (!Number.isInteger(n) || n <= 0) {
      toast.error("La concurrencia debe ser un entero mayor que 0");
      return;
    }
    setSavingWorkers(true);
    api
      .setSettings({ workers: n })
      .then((s) => {
        apply(s);
        toast.success("Cantidad de agentes simultáneos guardada (se aplica a las tareas que inicies desde ahora)");
      })
      .catch((e) => toast.error("No se pudo guardar: " + (e as Error).message))
      .finally(() => setSavingWorkers(false));
  };

  const savePython = () => {
    setSaving(true);
    api
      .setSettings({ python_interpreter: pyInterp.trim() })
      .then((s) => {
        apply(s);
        toast.success("Intérprete de Python guardado");
      })
      .catch((e) => toast.error("No se pudo guardar: " + (e as Error).message))
      .finally(() => setSaving(false));
  };
  const detectPython = () => {
    setSaving(true);
    api
      .detectPython()
      .then((r) => setPyInterp(r.python_interpreter))
      .catch(() => undefined)
      .finally(() => setSaving(false));
  };

  React.useEffect(() => {
    api
      .settings()
      .then(apply)
      .catch(() => undefined)
      .finally(() => setLoaded(true));
  }, [apply]);

  const toggleTraffic = (v: boolean) => {
    setTrafficCapture(v); // optimista
    setSaving(true);
    api
      .setSettings({ traffic_capture: v })
      .then(apply)
      .catch(() => setTrafficCapture(!v)) // revertir si falla
      .finally(() => setSaving(false));
  };

  const toggleInjectPlanner = (v: boolean) => {
    setInjectPlanner(v); // optimista
    api
      .setSettings({ constraints_inject_planner: v })
      .then(apply)
      .catch(() => setInjectPlanner(!v)); // revertir si falla
  };

  const toggleAgentTrafficBinding = (v: boolean) => {
    setAgentTrafficBinding(v);
    setSaving(true);
    api
      .setSettings({ agent_traffic_binding: v })
      .then((s) => {
        apply(s);
        toast.success(
          v ? "Vinculación automática de tráfico activada" : "Vinculación automática de tráfico desactivada",
        );
      })
      .catch((e) => {
        setAgentTrafficBinding(!v);
        toast.error(`No se pudo guardar: ${(e as Error).message}`);
      })
      .finally(() => setSaving(false));
  };

  const toggleInjectWorker = (v: boolean) => {
    setInjectWorker(v); // optimista
    api
      .setSettings({ constraints_inject_worker: v })
      .then(apply)
      .catch(() => setInjectWorker(!v)); // revertir si falla
  };

  const toggleNoaCompaction = (v: boolean) => {
    setNoaCompaction(v); // optimista
    api
      .setSettings({ noa_compaction: v })
      .then((s) => {
        apply(s);
        toast.success(
          v
            ? "Compresión de contexto noa activada (se aplica a las próximas ejecuciones)"
            : "Compresión de contexto noa desactivada (vuelve la compresión integrada)",
        );
      })
      .catch((e) => {
        setNoaCompaction(!v); // revertir si falla
        toast.error(`No se pudo guardar: ${(e as Error).message}`);
      });
  };

  // Persiste un cambio parcial de la búsqueda web (activación y/o backend). Optimista, con nueva consulta.
  const saveWebSearch = (patch: Partial<Settings>) => {
    setSaving(true);
    api
      .setSettings(patch)
      .then((s) => {
        apply(s);
        toast.success("Configuración de búsqueda web guardada");
      })
      .catch((e) => {
        toast.error("No se pudo guardar: " + (e as Error).message);
        api
          .settings()
          .then(apply)
          .catch(() => undefined);
      })
      .finally(() => setSaving(false));
  };

  const saveBraveKey = () => {
    setSavingKey(true);
    api
      .setSettings({ brave_search_api_key: braveKeyInput })
      .then((s) => {
        apply(s);
        setBraveKeyInput("");
        toast.success("API Key de Brave guardada");
      })
      .catch((e) => toast.error("No se pudo guardar: " + (e as Error).message))
      .finally(() => setSavingKey(false));
  };

  const saveTavilyKey = () => {
    setSavingTavilyKey(true);
    api
      .setSettings({ tavily_search_api_key: tavilyKeyInput })
      .then((s) => {
        apply(s);
        setTavilyKeyInput("");
        toast.success("API Key de Tavily guardada");
      })
      .catch((e) => toast.error("No se pudo guardar: " + (e as Error).message))
      .finally(() => setSavingTavilyKey(false));
  };

  const saveProxy = () => {
    setSavingProxy(true);
    api
      .setSettings({ web_search_proxy: proxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(proxyInput.trim() ? "Proxy de salida guardado" : "Proxy de salida borrado (conexión directa)");
      })
      .catch((e) => toast.error("No se pudo guardar: " + (e as Error).message))
      .finally(() => setSavingProxy(false));
  };

  const saveGlobalProxy = () => {
    setSavingGlobalProxy(true);
    api
      .setSettings({ global_proxy: globalProxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(globalProxyInput.trim() ? "Proxy global guardado" : "Proxy global borrado (conexión directa)");
      })
      .catch((e) => toast.error("No se pudo guardar: " + (e as Error).message))
      .finally(() => setSavingGlobalProxy(false));
  };

  // Ejecuta una búsqueda real de prueba ("test") con los valores ACTUALES del formulario (backend +
  // proxy + clave ingresada), con los valores guardados en el servidor como respaldo. Muestra el resultado en un toast.
  const runTest = () => {
    setTesting(true);
    api
      .testWebSearch({
        web_search_backend: backend,
        web_search_proxy: proxyInput.trim(),
        brave_search_api_key: braveKeyInput,
        tavily_search_api_key: tavilyKeyInput,
      })
      .then((r) => {
        if (r.ok) toast.success(`Búsqueda de prueba correcta · ${r.backend} devolvió ${r.count} resultados`);
        else toast.error("Falló la búsqueda de prueba: " + (r.error || "Error desconocido"));
      })
      .catch((e) => toast.error("Falló la búsqueda de prueba: " + (e as Error).message))
      .finally(() => setTesting(false));
  };

  // brave-free seleccionado, sin clave guardada ni ingresada → la herramienta sigue desactivada.
  const braveNeedsKey = webSearch && backend === "brave-free" && !braveKeySet;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Ajustes del sistema</h1>
        <p className="text-muted-foreground text-sm">Opciones globales de ejecución</p>
      </div>

      {/* Varias columnas en vez de grid: la tarjeta de búsqueda en internet es mucho más alta y su altura varía con el backend (la entrada de Key de
          brave/tavily se renderiza de forma condicional); grid estira toda la fila según la tarjeta más alta y deja un gran espacio en blanco,
          mientras que varias columnas se equilibran solas según la altura del contenido. El espaciado usa margin-bottom en vez de gap:
          column-gap solo controla el espacio entre columnas; el espacio entre filas lo ponen los elementos hijos. */}
      <div className="columns-1 gap-4 md:gap-6 lg:columns-2">
        <UpdateCard />

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              Captura de tráfico
            </CardTitle>
            <CardDescription>
              Al activarla, todo el tráfico HTTP de los agentes se graba a través del proxy, y el agente recibe las
              herramientas traffic_search / traffic_get y la configuración del proxy (el prompt incluye su descripción).
              <br />
              Desactivada (predeterminado), no se graba tráfico: el agente{" "}
              <b>no recibe la configuración del proxy ni las herramientas de tráfico</b> y los prompts no mencionan el
              proxy. Al cambiarla, los agentes se reconstruyen al instante.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="traffic-capture" className="text-sm font-normal text-muted-foreground">
              {trafficCapture
                ? "Activada · Grabando tráfico e inyectando el proxy"
                : "Desactivada · No se graba ni se inyecta el proxy"}
            </Label>
            <Switch
              id="traffic-capture"
              checked={trafficCapture}
              disabled={!loaded || saving}
              onCheckedChange={toggleTraffic}
            />
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              Vinculación automática de tráfico por el agente
            </CardTitle>
            <CardDescription id="agent-traffic-binding-description">
              Desactivada de forma predeterminada. Al activarla, el agente que registra vulnerabilidades revisa las
              solicitudes/respuestas HTTP existentes, vincula el tráfico y luego genera el informe.{" "}
              <b>Consultar paquetes y hacer llamadas adicionales aumenta el consumo de tokens.</b>
              <br /> En casos de TCP, sin captura o sin tráfico coincidente, el informe se genera igual; esta opción no
              afecta la captura, la vinculación manual ni la evidencia guardada. Se aplica en la próxima ronda del
              agente; al desactivarla se rechazan de inmediato las vinculaciones automáticas nuevas.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="agent-traffic-binding" className="text-sm font-normal text-muted-foreground">
              {agentTrafficBinding
                ? "Activada · Aumenta el consumo de tokens"
                : "Desactivada · La vinculación manual sigue disponible"}
            </Label>
            <Switch
              id="agent-traffic-binding"
              aria-describedby="agent-traffic-binding-description"
              checked={agentTrafficBinding}
              disabled={!loaded || saving}
              onCheckedChange={toggleAgentTrafficBinding}
            />
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              Proxy global
            </CardTitle>
            <CardDescription>
              Todo el tráfico de los agentes hacia los objetivos sale por este proxy (para ocultar la IP de origen o
              usar un equipo de salto). Admite http / https / socks5 y puede incluir autenticación{" "}
              <code>user:pass</code>. Vacío = conexión directa.
              <br />
              Con la captura de tráfico activada, actúa como proxy superior del de grabación (todo se registra y luego
              sale por aquí); desactivada, se inyecta directamente en bash/WebFetch del agente. Es independiente del
              proxy de búsqueda web y del de LLM.
              <br />
              Nota: con la captura desactivada, socks5 requiere que las herramientas de línea de comandos admitan{" "}
              <code>ALL_PROXY</code> (curl funciona; otras pueden ignorarlo). Si usas sobre todo socks5, conviene
              activar la captura: el proxy MITM hace la conexión y las herramientas no lo notan, por lo que es más
              estable.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-2">
            <Label htmlFor="global-proxy" className="text-sm font-normal text-muted-foreground">
              Dirección del proxy
            </Label>
            <div className="flex items-center gap-2">
              <Input
                id="global-proxy"
                autoComplete="off"
                placeholder="socks5://user:pass@host:1080 o http://host:port (vacío = conexión directa)"
                value={globalProxyInput}
                disabled={!loaded || savingGlobalProxy}
                onChange={(e) => setGlobalProxyInput(e.target.value)}
              />
              <Button type="button" onClick={saveGlobalProxy} disabled={!loaded || savingGlobalProxy}>
                Guardar
              </Button>
            </div>
            <p className="text-muted-foreground text-xs">
              {globalProxyInput.trim()
                ? "Configurado · Todo el tráfico hacia los objetivos sale por este proxy"
                : "Sin configurar · El tráfico hacia los objetivos sale directamente"}
            </p>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldAlertIcon className="size-4" />
              Inyección de restricciones de operación
            </CardTitle>
            <CardDescription>
              Al activarla, las <b>restricciones de operación</b> de cada tarea (lo permitido/prohibido en
              “Restricciones de operación” del resumen de la tarea) se agregan al prompt del sistema del agente
              correspondiente para delimitar la exploración (p. ej., “probar solo el puerto actual”, “sin fuerza
              bruta”).
              <br />
              La inyección en el <b>planificador</b> y en el <b>ejecutor</b> (worker) se controla por separado. Activada
              de forma predeterminada. Los cambios se aplican en la próxima lectura, sin reconstruir el agente.
              Desactivada, el agente deja de ver las restricciones.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <div className="flex items-center justify-between gap-4">
              <Label htmlFor="inject-planner" className="text-sm font-normal text-muted-foreground">
                Inyectar en el planificador (planner){injectPlanner ? " · Activada" : " · Desactivada"}
              </Label>
              <Switch
                id="inject-planner"
                checked={injectPlanner}
                disabled={!loaded}
                onCheckedChange={toggleInjectPlanner}
              />
            </div>
            <div className="flex items-center justify-between gap-4">
              <Label htmlFor="inject-worker" className="text-sm font-normal text-muted-foreground">
                Inyectar en el ejecutor (worker){injectWorker ? " · Activada" : " · Desactivada"}
              </Label>
              <Switch
                id="inject-worker"
                checked={injectWorker}
                disabled={!loaded}
                onCheckedChange={toggleInjectWorker}
              />
            </div>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <FlaskConicalIcon className="size-4" />
              Función experimental
            </CardTitle>
            <CardDescription>
              Función en pruebas, desactivada de forma predeterminada. Puede cambiar el comportamiento del agente o
              afectar la estabilidad; actívala solo si entiendes el impacto.
              <br />
              <b>Compresión de contexto noa</b>: el modelo comprime por sí mismo las conversaciones largas (norma
              v0.4.0). Al activarla, los cuatro tipos de agente integrados (
              <b>Planificador / Ejecutor / Agente principal / Conversación</b>) usan noa para gestionar el contexto en
              lugar de la compresión integrada, y el texto original comprimido se archiva en el directorio de trabajo de
              la tarea para poder consultarlo. Se aplica a las próximas ejecuciones sin reconstruir el agente; al
              desactivarla vuelve la compresión integrada.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="noa-compaction" className="text-sm font-normal text-muted-foreground">
              Compresión de contexto noa{noaCompaction ? " · Activada" : " · Desactivada"}
            </Label>
            <Switch
              id="noa-compaction"
              checked={noaCompaction}
              disabled={!loaded}
              onCheckedChange={toggleNoaCompaction}
            />
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <SearchIcon className="size-4" />
              Búsqueda web
            </CardTitle>
            <CardDescription>
              Este es el <b>interruptor global y la configuración de fuentes</b> de la búsqueda web. Una vez activada,
              puedes habilitar por separado <b>web_search</b> en <b>la configuración de cada agente</b> (solo devuelve
              título/enlace/resumen, sin leer la página; de eso se encarga WebFetch). La búsqueda web <b>no usa</b> el
              proxy de grabación y es independiente de la captura de tráfico.
              <br />
              Fuentes disponibles: <b>DuckDuckGo (ddgs)</b> (sin clave), <b>Brave (versión gratuita)</b> (requiere API
              Key de Brave), <b>Tavily</b> (requiere API Key de Tavily) o <b>DeepSeek</b> (reutiliza la configuración de
              LLM actual). Con el interruptor global desactivado, la opción de cada agente no está disponible.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <div className="flex items-center justify-between gap-4">
              <Label htmlFor="web-search" className="text-sm font-normal text-muted-foreground">
                {webSearch
                  ? "Interruptor general activado · Se puede habilitar en los ajustes de cada agente"
                  : "Desactivada · Los agentes no pueden usar la búsqueda web"}
              </Label>
              <Switch
                id="web-search"
                checked={webSearch}
                disabled={!loaded || saving}
                onCheckedChange={(v) => {
                  setWebSearch(v); // optimista
                  saveWebSearch({ web_search_enabled: v });
                }}
              />
            </div>

            {webSearch && (
              <div className="flex items-center justify-between gap-4">
                <Label className="text-sm font-normal text-muted-foreground">Fuente de búsqueda</Label>
                <Select
                  value={backend}
                  disabled={!loaded || saving}
                  onValueChange={(v) => {
                    setBackend(v); // optimista
                    saveWebSearch({ web_search_backend: v });
                  }}
                >
                  <SelectTrigger className="w-48 shrink-0">
                    <SelectValue placeholder="Seleccionar fuente" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="ddgs">DuckDuckGo (ddgs · Gratis, sin clave)</SelectItem>
                    <SelectItem value="brave-free">Brave (versión gratuita · Requiere clave)</SelectItem>
                    <SelectItem value="tavily">Tavily (requiere clave)</SelectItem>
                    <SelectItem value="deepseek">DeepSeek (oficial)</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            )}

            {webSearch && backend === "deepseek" && (
              <div className="border-border/60 bg-muted/30 flex flex-col gap-2 rounded-md border p-3">
                <p className="text-sm font-medium">Búsqueda en línea oficial de DeepSeek</p>
                <p className="text-muted-foreground text-xs leading-relaxed">
                  Esta fuente reutiliza directamente la <b>configuración de LLM activa</b>. Por eso{" "}
                  <b>
                    solo funciona con modelos oficiales de DeepSeek, y esa configuración debe usar el protocolo
                    Anthropic
                  </b>
                  : el endpoint de DeepSeek con protocolo OpenAI no admite búsqueda en el servidor. Si cambias la
                  configuración de LLM, esta fuente puede dejar de funcionar.
                </p>
                <p className="text-muted-foreground text-xs leading-relaxed">
                  La búsqueda se hace en el servidor de DeepSeek y cada una consume una llamada adicional al modelo, con
                  sus tokens. Las solicitudes no pasan por el proxy de salida ni se registran como tráfico; los
                  resultados solo traen título y enlace (sin resumen; WebFetch lee el contenido cuando hace falta).
                </p>
                <p className="text-muted-foreground text-xs leading-relaxed">
                  Verifica tú mismo que se cumplan las condiciones; el sistema no lo impide. Usa el botón “Probar
                  búsqueda” de abajo para comprobarlo.
                </p>
              </div>
            )}

            {webSearch && backend === "brave-free" && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="brave-key" className="text-sm font-normal text-muted-foreground">
                  API Key de Brave Search
                  {braveKeySet && <span className="ml-2 text-xs text-emerald-500">Configurado</span>}
                </Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="brave-key"
                    type="password"
                    autoComplete="off"
                    placeholder={
                      braveKeySet ? "Ya configurada (déjala vacía para conservarla)" : "Ingresa la API Key de Brave"
                    }
                    value={braveKeyInput}
                    disabled={!loaded || savingKey}
                    onChange={(e) => setBraveKeyInput(e.target.value)}
                  />
                  <Button
                    type="button"
                    onClick={saveBraveKey}
                    disabled={!loaded || savingKey || braveKeyInput.trim() === ""}
                  >
                    Guardar
                  </Button>
                </div>
                {braveNeedsKey && (
                  <p className="text-xs text-amber-500">
                    Elegiste Brave pero falta la clave: la herramienta de búsqueda sigue desactivada hasta que la
                    guardes.
                  </p>
                )}
                <p className="text-muted-foreground text-xs">
                  Plan gratuito: unas 2000 solicitudes al mes. Obtén la clave en https://brave.com/search/api/
                </p>
              </div>
            )}

            {webSearch && backend === "tavily" && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="tavily-key" className="text-sm font-normal text-muted-foreground">
                  API Key de Tavily Search
                  {tavilyKeySet && <span className="ml-2 text-xs text-emerald-500">Configurado</span>}
                </Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="tavily-key"
                    type="password"
                    autoComplete="off"
                    placeholder={
                      tavilyKeySet
                        ? "Ya configurada (déjala vacía para conservarla)"
                        : "Ingresa la API Key de Tavily (tvly-…)"
                    }
                    value={tavilyKeyInput}
                    disabled={!loaded || savingTavilyKey}
                    onChange={(e) => setTavilyKeyInput(e.target.value)}
                  />
                  <Button
                    type="button"
                    onClick={saveTavilyKey}
                    disabled={!loaded || savingTavilyKey || tavilyKeyInput.trim() === ""}
                  >
                    Guardar
                  </Button>
                </div>
                {webSearch && backend === "tavily" && !tavilyKeySet && (
                  <p className="text-xs text-amber-500">
                    Elegiste Tavily pero falta la clave: la herramienta de búsqueda sigue desactivada hasta que la
                    guardes.
                  </p>
                )}
                <p className="text-muted-foreground text-xs">
                  Regístrate en https://tavily.com para obtener una API Key.
                </p>
              </div>
            )}

            {webSearch && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="ws-proxy" className="text-sm font-normal text-muted-foreground">
                  Proxy de salida (opcional)
                </Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="ws-proxy"
                    autoComplete="off"
                    placeholder="http://host:port o socks5://host:port (vacío = conexión directa)"
                    value={proxyInput}
                    disabled={!loaded || savingProxy}
                    onChange={(e) => setProxyInput(e.target.value)}
                  />
                  <Button type="button" onClick={saveProxy} disabled={!loaded || savingProxy}>
                    Guardar
                  </Button>
                </div>
                <p className="text-muted-foreground text-xs">
                  Proxy de salida independiente, solo para acceder a los buscadores (VPN/SOCKS, etc.). No tiene relación
                  con el proxy MITM que graba el tráfico; úsalo si la red no llega al buscador.
                </p>
              </div>
            )}

            {webSearch && (
              <div className="flex items-center justify-between gap-4 border-t pt-4">
                <p className="text-muted-foreground text-xs">
                  Haz una búsqueda real de “test” con la fuente, el proxy y la clave actuales para comprobar que
                  funciona.
                </p>
                <Button
                  type="button"
                  variant="outline"
                  onClick={runTest}
                  disabled={!loaded || testing}
                  className="shrink-0"
                >
                  {testing ? "Probando…" : "Probar búsqueda"}
                </Button>
              </div>
            )}
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              Scripts personalizados · Intérprete de Python
            </CardTitle>
            <CardDescription>
              Las herramientas de tipo script ejecutan Python; se detecta solo al iniciar (primero python3) y aquí
              puedes indicar un venv o la ruta absoluta de una versión concreta. Vacío = detección automática al
              ejecutar.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <div className="flex items-center gap-2">
              <Input
                className="font-mono text-sm"
                placeholder="/usr/bin/python3 (vacío = detección automática)"
                value={pyInterp}
                disabled={!loaded || saving}
                onChange={(e) => setPyInterp(e.target.value)}
              />
              <Button variant="outline" onClick={detectPython} disabled={!loaded || saving}>
                Volver a detectar
              </Button>
              <Button onClick={savePython} disabled={!loaded || saving}>
                Guardar
              </Button>
            </div>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <CpuIcon className="size-4" />
              Concurrencia · Cantidad de agentes worker
            </CardTitle>
            <CardDescription>
              Cantidad de agentes worker simultáneos por tarea (predeterminado 3). Un valor mayor aumenta la exploración
              en paralelo y también el consumo de recursos. El cambio se aplica{" "}
              <b>solo en las tareas que inicies después; las que ya están en ejecución no cambian.</b>
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <div className="flex items-center gap-2">
              <Input
                type="number"
                min={1}
                className="w-32 font-mono text-sm"
                placeholder="3"
                value={workers}
                disabled={!loaded || savingWorkers}
                onChange={(e) => setWorkers(e.target.value)}
              />
              <Button onClick={saveWorkers} disabled={!loaded || savingWorkers}>
                Guardar
              </Button>
            </div>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <KeyboardIcon className="size-4" />
              Tecla de envío en el cuadro de mensajes
            </CardTitle>
            <CardDescription>
              Vale para la página de conversación y para el agente principal en el detalle de la tarea; se aplica al
              elegirla, sin guardar.
              <br />
              La preferencia se guarda solo en este navegador y no se sincroniza con la cuenta. Si cambias de navegador
              o borras los datos del sitio, tendrás que elegirla de nuevo.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="chat-send-mode" className="text-sm font-normal text-muted-foreground">
              Forma de envío
            </Label>
            <Select value={sendMode} onValueChange={(v) => setChatSendMode(v as ChatSendMode)}>
              <SelectTrigger id="chat-send-mode" className="w-72">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {CHAT_SEND_MODE_OPTIONS.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {option.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
