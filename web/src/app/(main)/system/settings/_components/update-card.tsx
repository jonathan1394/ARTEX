"use client";

import * as React from "react";

import {
  CheckCircle2Icon,
  DownloadIcon,
  ExternalLinkIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { api, sseUrl } from "@/lib/api";
import type { UpdateCheck, UpdateProgress } from "@/lib/types";

/** Tiempo máximo de espera para que aparezca una versión nueva. Una actualización requiere tres arranques del proceso (temporal → Reload → nueva),
 *  de unos segundos cada uno; tres minutos alcanzan para cubrir discos lentos y la reconstrucción de contenedores Docker. */
const RESTART_TIMEOUT_MS = 180_000;

function humanSize(n?: number): string {
  if (!n || n <= 0) return "";
  const units = ["B", "KB", "MB", "GB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

export function UpdateCard() {
  const [info, setInfo] = React.useState<UpdateCheck | null>(null);
  const [checking, setChecking] = React.useState(true);
  const [progress, setProgress] = React.useState<UpdateProgress | null>(null);
  // Separado de progress: al terminar la preparación el proceso ya no existe y el SSE se corta; en ese momento hay que pasar a sondear /api/health.
  const [restarting, setRestarting] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  // quiet decide también si se omite la caché del backend: la comprobación automática al entrar a la página usa
  // la caché (la barra superior acaba de consultar); si el usuario hace clic en «Buscar actualizaciones», se
  // fuerza la consulta al origen, porque si no, una versión recién publicada no se vería hasta que venza la caché.
  const check = React.useCallback((quiet = false) => {
    setChecking(true);
    api
      .checkUpdate(!quiet)
      .then((r) => {
        setInfo(r);
        if (!quiet) {
          if (r.error) toast.error("No se pudo buscar actualizaciones: " + r.error);
          else if (r.has_update) toast.success(`Nueva versión ${r.latest} disponible`);
          else if (r.comparable) toast.success("Ya tienes la versión más reciente");
        }
      })
      .catch((e) => {
        if (!quiet) toast.error("No se pudo buscar actualizaciones: " + (e as Error).message);
      })
      .finally(() => setChecking(false));
  }, []);

  React.useEffect(() => {
    check(true);
  }, [check]);

  // Sondea /api/health hasta que cambie el número de versión.
  //
  // El criterio debe ser «la versión cambió» y no «se puede conectar»: durante el reemplazo la versión anterior
  // vuelve a arrancar por un momento (esa vez solo pone artex.new en su lugar y sale enseguida), y mirar solo
  // la conectividad daría un éxito falso.
  const waitForNewVersion = React.useCallback(async (fromVersion: string) => {
    setRestarting(true);
    const deadline = Date.now() + RESTART_TIMEOUT_MS;
    while (Date.now() < deadline) {
      await sleep(2000);
      try {
        const r = await fetch("/api/health", { cache: "no-store" });
        if (r.ok) {
          const j = (await r.json()) as { version?: string };
          if (j.version && j.version !== fromVersion) {
            toast.success(`Actualizado a ${j.version}, recargando la página`);
            await sleep(800);
            window.location.reload();
            return;
          }
        }
      } catch {
        // Durante la ventana de reinicio es normal no poder conectar; se sigue sondeando.
      }
    }
    setRestarting(false);
    toast.error(
      "El servicio tardó demasiado en reiniciarse. Revisa los registros del servidor o confirma que artex se inició con start.sh / start.bat.",
    );
  }, []);

  // Se suscribe al progreso de la actualización. El SSE no pasa por la reescritura /api de Next (esa capa usa búfer y los eventos no llegan a salir).
  const openStream = React.useCallback(
    (fromVersion: string) => {
      const es = new EventSource(sseUrl("/api/update/stream"));
      es.onmessage = (ev) => {
        let p: UpdateProgress;
        try {
          p = JSON.parse(ev.data) as UpdateProgress;
        } catch {
          return;
        }
        setProgress(p);
        if (p.phase === "failed") {
          es.close();
          setBusy(false);
          toast.error("No se pudo actualizar: " + (p.error || p.message));
          return;
        }
        if (p.phase === "staged") {
          es.close();
          void waitForNewVersion(fromVersion);
        }
      };
      es.onerror = () => {
        // Cuando el proceso sale, el SSE se corta sin falta. Si ya se está esperando el reinicio, es algo normal
        // y basta con dejar que el sondeo de /api/health siga decidiendo.
        es.close();
      };
      return es;
    },
    [waitForNewVersion],
  );

  const doUpdate = () => {
    if (!info) return;
    const from = info.current;
    const ok = window.confirm(
      `¿Actualizar a ${info.latest}?

` +
        "La actualización reinicia el programa; las tareas en ejecución se interrumpirán.\n" +
        (info.mode === "docker"
          ? "\nNota: la actualización dentro del contenedor solo reemplaza el programa; no actualiza herramientas como playwright / nmap de la imagen; " +
            "si la nueva versión depende de herramientas nuevas, usa docker compose pull."
          : ""),
    );
    if (!ok) return;

    setBusy(true);
    setProgress({ phase: "downloading", percent: 0, message: "Preparando…" });
    const es = openStream(from);
    api.applyUpdate().catch((e) => {
      es.close();
      setBusy(false);
      setProgress(null);
      toast.error("No se pudo iniciar la actualización: " + (e as Error).message);
    });
  };

  const doRollback = () => {
    if (!info) return;
    if (
      !window.confirm(
        "¿Volver a la versión anterior?\n\nEl programa se reiniciará y las tareas en ejecución se interrumpirán.\nNota: el esquema de la base de datos no se revierte; una versión anterior puede no reconocer datos escritos por la nueva.",
      )
    )
      return;
    const from = info.current;
    setBusy(true);
    api
      .rollbackUpdate()
      .then(() => {
        toast.success("Se volvió a la versión anterior, reiniciando…");
        void waitForNewVersion(from);
      })
      .catch((e) => {
        setBusy(false);
        toast.error("No se pudo volver a la versión anterior: " + (e as Error).message);
      });
  };

  const phase = progress?.phase;
  const showProgress = busy || restarting;
  // Solo la etapa de descarga tiene un porcentaje real (calculado con Content-Length). Verificar/descomprimir/
  // esperar el reinicio son etapas de duración desconocida: la barra se muestra llena y con una animación de
  // pulso para indicar «ocupado, pero sin saber cuánto falta».
  const downloading = !restarting && phase === "downloading";
  const pct = downloading ? Math.max(progress?.percent ?? 0, 0) : 100;

  return (
    // La página de ajustes usa un diseño en cascada de varias columnas; cada tarjeta se encarga de su espacio entre filas y evita cortarse entre columnas (ver el comentario de page.tsx).
    <Card className="mb-4 break-inside-avoid md:mb-6">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <DownloadIcon className="size-4" />
          Versión y actualizaciones
        </CardTitle>
        <CardDescription>
          Consulta GitHub e instala la nueva versión. La actualización reinicia el programa; las tareas en ejecución se
          interrumpirán.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">Versión actual</span>
          <Badge variant="secondary" className="font-mono">
            {info?.current ?? "…"}
          </Badge>
          {info && (
            <>
              <Badge variant="outline" className="font-mono">
                {info.os}/{info.arch}
              </Badge>
              <Badge variant="outline">{info.mode === "docker" ? "Docker" : "Programa independiente"}</Badge>
            </>
          )}
          {info?.latest && (
            <>
              <span className="text-muted-foreground">Versión más reciente</span>
              <Badge variant={info.has_update ? "default" : "secondary"} className="font-mono">
                {info.latest}
              </Badge>
            </>
          )}
          {info?.html_url && (
            <a
              href={info.html_url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-xs text-muted-foreground underline-offset-4 hover:underline"
            >
              Novedades <ExternalLinkIcon className="size-3" />
            </a>
          )}
        </div>

        {info?.boot_notice && (
          <p className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-xs text-amber-700 dark:text-amber-400">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.boot_notice}
          </p>
        )}

        {info?.error && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-xs text-destructive">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            No se pudo conectar con GitHub: {info.error}. Configura un proxy global arriba y vuelve a intentarlo.
          </p>
        )}

        {info && !info.comparable && info.reason && <p className="text-xs text-muted-foreground">{info.reason}</p>}

        {info?.has_update && info.asset_available === false && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-xs text-destructive">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.latest} no ofrece un paquete para {info.os}/{info.arch} (falta {info.asset}), por lo que no se puede
            actualizar automáticamente.
          </p>
        )}

        {info?.has_update && info.asset_available !== false && (
          <p className="text-xs text-muted-foreground">
            Se descargará <span className="font-mono">{info.asset}</span>
            {info.size ? ` (${humanSize(info.size)}) ` : ""} y se instalará tras verificar el SHA256 y pasar una prueba
            básica; si falla, se conserva la versión actual.
          </p>
        )}

        {info && !info.has_update && info.comparable && !info.error && (
          <p className="flex items-center gap-2 text-xs text-muted-foreground">
            <CheckCircle2Icon className="size-3.5 text-emerald-600" />
            Ya tienes la versión más reciente.
          </p>
        )}

        {info?.mode === "docker" && info.has_update && (
          <p className="text-xs text-muted-foreground">
            En Docker solo se reemplaza el programa; no se actualizan herramientas como playwright / nmap de la imagen,
            y <span className="font-mono"> docker compose up -d </span>al recrear el contenedor se vuelve a la versión
            de la imagen. Para actualizar también la imagen, ejecuta{" "}
            <span className="font-mono"> docker compose pull artex &amp;&amp; docker compose up -d artex</span>.
          </p>
        )}

        {showProgress && (
          <div className="space-y-1.5">
            <Progress value={pct} className={downloading ? undefined : "animate-pulse"} />
            <p className="text-xs text-muted-foreground">
              {restarting
                ? "Reiniciando para aplicar la nueva versión; espera un momento (la página se actualizará sola)…"
                : progress?.message}
            </p>
          </div>
        )}

        <div className="flex flex-wrap gap-2">
          <Button variant="outline" size="sm" onClick={() => check(false)} disabled={checking || busy || restarting}>
            <RefreshCwIcon className={checking ? "size-4 animate-spin" : "size-4"} />
            Buscar actualizaciones
          </Button>
          <Button
            size="sm"
            onClick={doUpdate}
            disabled={busy || restarting || !info?.has_update || info?.asset_available === false}
          >
            <DownloadIcon className="size-4" />
            {info?.has_update ? `Actualizar a ${info.latest}` : "Actualizar ahora"}
          </Button>
          {info?.has_backup && (
            <Button variant="ghost" size="sm" onClick={doRollback} disabled={busy || restarting}>
              <RotateCcwIcon className="size-4" />
              Volver a la versión anterior
            </Button>
          )}
        </div>

        <p className="text-xs text-muted-foreground">
          La actualización con un clic depende del script que reinicia el programa. Inicia ARTEX con{" "}
          <span className="font-mono">start.sh</span> (en Windows, <span className="font-mono"> start.bat</span>); si
          ejecutas directamente el binario artex, no volverá a arrancar solo al cerrarse.
        </p>
      </CardContent>
    </Card>
  );
}
