"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowUpCircleIcon } from "lucide-react";

import { api } from "@/lib/api";

/**
 * Aviso de «nueva versión» en la barra superior: se comprueba una vez en la carga completa de la página; cuando
 * hay una actualización disponible se muestra junto al número de versión, y al pulsarlo se va a la tarjeta
 * «Versión y actualización» de la página de configuración del sistema.
 *
 * El backend guarda en caché durante 30 minutos los resultados de las consultas a GitHub, así que comprobar en
 * cada montaje es seguro: la API de GitHub sin autenticar solo permite 60 solicitudes/hora/IP y, sin esa caché,
 * abrir varias pestañas podría agotar la cuota y ocultar futuras actualizaciones.
 *
 * Silencioso si falla la consulta; los errores solo se muestran cuando el usuario pulsa «Buscar actualizaciones» en la configuración.
 */
export function UpdateBadge() {
  const [latest, setLatest] = React.useState("");

  React.useEffect(() => {
    let alive = true;
    api
      .checkUpdate()
      .then((r) => {
        // has_update ya incluye la evaluación de «el número de versión es comparable»; las compilaciones de
        // desarrollo no muestran este aviso.
        if (alive && r.has_update && r.latest) setLatest(r.latest.replace(/^v(?=\d)/, ""));
      })
      .catch(() => {
        // Silencioso: ni la falta de red ni el límite de velocidad de GitHub deben mostrar un error en la barra
        // superior.
      });
    return () => {
      alive = false;
    };
  }, []);

  if (!latest) return null;

  return (
    <Link
      href="/system/settings"
      title={`Nueva versión ${latest} disponible; haz clic para actualizar`}
      className="inline-flex items-center gap-1.5 rounded-full bg-primary px-2.5 py-1 font-medium text-primary-foreground text-xs transition-opacity hover:opacity-90"
    >
      {/* Punto pulsante: la barra superior tiene muchos elementos y el texto solo pasa inadvertido; la animación hace que se vea de un vistazo. */}
      <span className="relative flex size-1.5">
        <span className="absolute inline-flex size-full animate-ping rounded-full bg-primary-foreground opacity-75" />
        <span className="relative inline-flex size-1.5 rounded-full bg-primary-foreground" />
      </span>
      <ArrowUpCircleIcon className="size-3.5" />
      <span className="hidden sm:inline">Nueva versión {latest}</span>
      <span className="sm:hidden">Nueva versión</span>
    </Link>
  );
}
