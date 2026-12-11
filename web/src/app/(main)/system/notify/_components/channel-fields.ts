// Tabla de campos de los canales y utilidades para analizar los valores de configuración.
//
// Está separada de la página porque esto son **datos** y no una vista: describe qué campos tiene cada tipo
// de canal, qué control le corresponde a cada uno y la conversión en ambos sentidos entre el texto del
// formulario y el valor de configuración (JSON).
// Al estar en un archivo aparte, para agregar un canal solo hay que tocar aquí, sin cambiar la página.
// Nombre visible y descripción de cada tipo de canal. Van en el frontend porque solo afectan los textos y el backend no necesita conocerlos.
export const KIND_LABEL: Record<string, string> = {
  dingtalk: "DingTalk",
  feishu: "Feishu",
  wecom: "WeCom",
  webhook: "Webhook genérico",
  telegram: "Telegram",
  email: "Correo",
};

// Definición de los campos de configuración de cada canal.
//
// A propósito se mantiene aquí una tabla de campos en el frontend en vez de que el backend envíe un schema:
// el backend solo se encarga de Validate (obligatorio/formato) y la interfaz necesita el diseño y el tipo de
// control; no se ocupan de lo mismo.
// El único punto de acoplamiento es secret_keys: el backend indica qué campos se muestran como contraseña,
// porque solo la implementación del canal sabe qué valores cuentan como credenciales (en WeCom todo el
// Webhook es una credencial, mientras que en DingTalk solo lo es uno de ellos, secret). Al agregar un canal,
// si falta una entrada aquí el formulario solo queda en blanco, no falla en silencio (hasFields, más abajo, lo avisa).
export type FieldKind = "text" | "password" | "number" | "select" | "textarea" | "switch" | "kv" | "list";
export interface FieldDef {
  key: string;
  label: string;
  kind: FieldKind;
  placeholder?: string;
  help?: string;
  options?: { value: string; label: string }[];
}
export const CHANNEL_FIELDS: Record<string, FieldDef[]> = {
  dingtalk: [
    {
      key: "webhook",
      label: "Dirección del webhook",
      kind: "text",
      placeholder: "https://oapi.dingtalk.com/robot/send?access_token=...",
    },
    {
      key: "secret",
      label: "Clave de firma",
      kind: "password",
      help: "Complétala si la seguridad del bot es por “firma”; déjala vacía si usas “palabra clave” o no tiene seguridad.",
    },
  ],
  feishu: [
    {
      key: "webhook",
      label: "Dirección del webhook",
      kind: "text",
      placeholder: "https://open.feishu.cn/open-apis/bot/v2/hook/...",
    },
    {
      key: "secret",
      label: "Clave de verificación de firma",
      kind: "password",
      help: "Complétala si el bot tiene activada la “verificación de firma”; si no, déjala vacía.",
    },
  ],
  wecom: [
    {
      key: "webhook",
      label: "Dirección del webhook",
      kind: "text",
      placeholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...",
    },
  ],
  webhook: [
    { key: "url", label: "URL de destino", kind: "text", placeholder: "https://your-endpoint.example.com/hook" },
    {
      key: "method",
      label: "Método de la solicitud",
      kind: "select",
      options: [
        { value: "POST", label: "POST (con cuerpo)" },
        { value: "PUT", label: "PUT (con cuerpo)" },
        { value: "PATCH", label: "PATCH (con cuerpo)" },
        { value: "GET", label: "GET (sin cuerpo)" },
      ],
    },
    {
      key: "headers",
      label: "Cabeceras personalizadas",
      kind: "kv",
      help: "Una CLAVE=VALOR por línea, p. ej., Authorization=Bearer xxx",
    },
    {
      key: "body_template",
      label: "Plantilla del cuerpo",
      kind: "textarea",
      help:
        "Déjala vacía para usar la plantilla integrada. Variables: {{.Title}} {{.Batch}} {{.Count}} {{.HomeURL}} {{.SentAt}}, " +
        "y dentro de range .Items: .Name/.VulnClass/.Severity/.Summary/.Assets/.DetailURL/.StatusLabel." +
        "Para insertar textos usa {{json .Xxx}} y no {{.Xxx}}; de lo contrario, unas comillas en el título rompen el JSON.",
    },
  ],
  telegram: [
    { key: "bot_token", label: "Token del bot", kind: "password", placeholder: "123456:ABC-DEF..." },
    { key: "chat_id", label: "ID del chat", kind: "text", placeholder: "-1001234567890" },
    {
      key: "base_url",
      label: "Dirección de la API",
      kind: "text",
      placeholder: "https://api.telegram.org",
      help: "Vacío = dirección oficial; complétala si usas un proxy propio de la Bot API.",
    },
  ],
  email: [
    { key: "host", label: "Servidor SMTP", kind: "text", placeholder: "smtp.example.com" },
    {
      key: "port",
      label: "Puerto",
      kind: "number",
      placeholder: "587",
      help: "587 usa STARTTLS; para el puerto 465 activa “TLS implícito”.",
    },
    { key: "username", label: "Cuenta", kind: "text" },
    { key: "password", label: "Contraseña / código de autorización", kind: "password" },
    { key: "from", label: "Remitente", kind: "text", placeholder: "artex@example.com" },
    { key: "to", label: "Destinatarios", kind: "list", help: "Separa varias direcciones con comas" },
    {
      key: "tls",
      label: "TLS implícito",
      kind: "switch",
      help: "Actívalo para el puerto 465; déjalo desactivado para 587 (STARTTLS automático)",
    },
  ],
};

export const SEVERITY_OPTIONS = [
  { value: "", label: "Sin límite" },
  { value: "low", label: "Severidad baja o superior" },
  { value: "medium", label: "Severidad media o superior" },
  { value: "high", label: "Severidad alta o superior" },
  { value: "critical", label: "Solo crítica" },
];

export type ChannelForm = {
  name: string;
  kind: string;
  mode: "realtime" | "digest";
  enabled: boolean;
  ratePerMin: string;
  config: Record<string, unknown>;
  minSeverity: string;
  includeText: string;
  excludeText: string;
  taskIDsText: string;
  assetIDsText: string;
  onStatusChange: boolean;
};

export const emptyForm = (kind: string): ChannelForm => ({
  name: "",
  kind,
  mode: "realtime",
  enabled: true,
  ratePerMin: "",
  config: {},
  minSeverity: "",
  includeText: "",
  excludeText: "",
  taskIDsText: "",
  assetIDsText: "",
  onStatusChange: false,
});

// parseKV analiza el área de texto con «un KEY=VALUE por línea».
export function parseKV(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split("\n")) {
    const t = line.trim();
    if (!t) continue;
    const i = t.indexOf("=");
    if (i > 0) out[t.slice(0, i).trim()] = t.slice(i + 1).trim();
  }
  return out;
}
// parseIDs analiza una lista de ids separados por comas/espacios en blanco.
export function parseIDs(text: string): number[] {
  return text
    .split(/[\s,，]+/)
    .map((s) => s.trim())
    .filter(Boolean)
    .map((s) => Number(s))
    .filter((n) => Number.isFinite(n) && n > 0);
}
// parseKeywords analiza una lista de palabras clave separadas por líneas/comas (los nombres de tipos de vulnerabilidad pueden llevar espacios, por eso se corta por línea o coma).
export function parseKeywords(text: string): string[] {
  return text
    .split(/[\n,，]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}
