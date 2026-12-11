/**
 * Cómo debe guardarse cada preferencia.
 *
 * "client-cookie"  → escribe la cookie solo en el navegador.
 * "server-cookie"  → escribe la cookie mediante una Server Action.
 * "localStorage"   → guarda solo en el cliente (lo que no es de layout).
 * "none"           → no guarda; se reinicia al recargar.
 *
 * Las preferencias críticas del layout (sidebar_variant / sidebar_collapsible)
 * deben mantenerse coherentes durante el SSR → por eso no pueden usar localStorage.
 * Las demás son flexibles y pueden usar cualquier persistencia.
 */

import type { FontKey } from "@/lib/fonts/registry";

import type { ContentLayout, NavbarStyle, SidebarCollapsible, SidebarVariant } from "./layout";
import type { ThemeMode, ThemePreset } from "./theme";

export type PreferencePersistence = "none" | "client-cookie" | "server-cookie" | "localStorage";

/**
 * Todas las claves de preferencia disponibles y sus tipos de valor.
 */
export type PreferenceValueMap = {
  theme_mode: ThemeMode;
  theme_preset: ThemePreset;
  font: FontKey;
  content_layout: ContentLayout;
  navbar_style: NavbarStyle;
  sidebar_variant: SidebarVariant;
  sidebar_collapsible: SidebarCollapsible;
};

export type PreferenceKey = keyof PreferenceValueMap;

/**
 * Claves críticas del layout → afectan la interfaz en SSR (forma de la barra lateral),
 * así que deben ser accesibles en el servidor.
 */
export const LAYOUT_CRITICAL_KEYS = ["sidebar_variant", "sidebar_collapsible"] as const;
export type LayoutCriticalKey = (typeof LAYOUT_CRITICAL_KEYS)[number];

/**
 * Todo lo demás no es crítico y se puede leer desde el cliente.
 */
export type NonCriticalKey = Exclude<PreferenceKey, LayoutCriticalKey>;

/**
 * Las críticas del layout no pueden usar "localStorage" porque el SSR necesita el valor.
 * Por eso se quita de los tipos de persistencia permitidos para esas claves.
 */
type LayoutCriticalPersistence = Exclude<PreferencePersistence, "localStorage">;

/**
 * Configuración final:
 * - claves críticas del layout → persistencia restringida
 * - claves no críticas → pueden usar cualquier persistencia
 */
type PreferencePersistenceConfig = {
  [K in LayoutCriticalKey]: LayoutCriticalPersistence;
} & {
  [K in NonCriticalKey]: PreferencePersistence;
};

/**
 * Valores predeterminados de las preferencias en la primera carga.
 */
export const PREFERENCE_DEFAULTS: PreferenceValueMap = {
  theme_mode: "light",
  theme_preset: "default",
  font: "geist",
  content_layout: "full-width",
  navbar_style: "sticky",
  sidebar_variant: "floating",
  sidebar_collapsible: "icon",
};

/**
 * Cómo se persiste cada preferencia.
 * Se puede cambiar por clave.
 */
export const PREFERENCE_PERSISTENCE: PreferencePersistenceConfig = {
  theme_mode: "client-cookie",
  theme_preset: "client-cookie",
  font: "client-cookie",
  content_layout: "client-cookie",
  navbar_style: "client-cookie",
  sidebar_variant: "client-cookie", // crítica del layout → no puede ser "localStorage"
  sidebar_collapsible: "client-cookie", // crítica del layout → no puede ser "localStorage"
};
