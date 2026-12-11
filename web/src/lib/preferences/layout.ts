// Variante de la barra lateral
export const SIDEBAR_VARIANT_OPTIONS = [
  { label: "Barra lateral", value: "sidebar" },
  { label: "Integrada", value: "inset" },
  { label: "Flotante", value: "floating" },
] as const;
export const SIDEBAR_VARIANT_VALUES = SIDEBAR_VARIANT_OPTIONS.map((v) => v.value);
export type SidebarVariant = (typeof SIDEBAR_VARIANT_VALUES)[number];

// Modo de contracción de la barra lateral
export const SIDEBAR_COLLAPSIBLE_OPTIONS = [
  { label: "Iconos", value: "icon" },
  { label: "Oculta", value: "offcanvas" },
] as const;
export const SIDEBAR_COLLAPSIBLE_VALUES = SIDEBAR_COLLAPSIBLE_OPTIONS.map((v) => v.value);
export type SidebarCollapsible = (typeof SIDEBAR_COLLAPSIBLE_VALUES)[number];

// Disposición del contenido
export const CONTENT_LAYOUT_OPTIONS = [
  { label: "Centrado", value: "centered" },
  { label: "Ancho completo", value: "full-width" },
] as const;
export const CONTENT_LAYOUT_VALUES = CONTENT_LAYOUT_OPTIONS.map((v) => v.value);
export type ContentLayout = (typeof CONTENT_LAYOUT_VALUES)[number];

// Estilo de la barra de navegación
export const NAVBAR_STYLE_OPTIONS = [
  { label: "Fija", value: "sticky" },
  { label: "Desplazable", value: "scroll" },
] as const;
export const NAVBAR_STYLE_VALUES = NAVBAR_STYLE_OPTIONS.map((v) => v.value);
export type NavbarStyle = (typeof NAVBAR_STYLE_VALUES)[number];
