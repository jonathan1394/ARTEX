"use client";

import * as React from "react";

import { SearchIcon } from "lucide-react";

import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";

// ── Autocompletado del DSL ────────────────────────────────────────────────────
// Compartido por la vista global de activos (/function/assets) y la búsqueda de «Activos de
// prueba» de cada tarea, para que ambos buscadores se vean y se comporten igual.

const DSL_FIELDS: { name: string; desc: string; ops: { op: string; desc: string }[] }[] = [
  {
    name: "domain",
    desc: "Dominio (raíz/subdominio/dominio del servicio)",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "ip",
    desc: "Dirección IPv4/IPv6",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "url",
    desc: "URL completa (servicio/endpoint)",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "root_domain",
    desc: "Dominio raíz",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "page_title",
    desc: "Título de la página (servicio HTTP)",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "icp",
    desc: "Número de registro ICP",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "service_name",
    desc: "Nombre del servicio (no HTTP)",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "app_name",
    desc: "Nombre de la aplicación",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "bundle_id",
    desc: "Bundle ID de la aplicación",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "category",
    desc: "Categoría de la aplicación",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "app_icp",
    desc: "Registro ICP de la aplicación",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "method",
    desc: "Método HTTP GET/POST/PUT/…",
    ops: [
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "service_type",
    desc: "Tipo de servicio: http | other",
    ops: [
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "record_type",
    desc: "Tipo de registro DNS A/CNAME/MX/…",
    ops: [
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "technology",
    desc: "Huella tecnológica (lista)",
    ops: [
      { op: "=", desc: "Coincidencia aproximada" },
      { op: "==", desc: "Coincidencia exacta" },
      { op: "!=", desc: "Excluir" },
    ],
  },
  {
    name: "port",
    desc: "Puerto (entero)",
    ops: [
      { op: "==", desc: "Igual a" },
      { op: "!=", desc: "Distinto de" },
      { op: ">", desc: "Mayor que" },
      { op: ">=", desc: "Mayor o igual que" },
      { op: "<", desc: "Menor que" },
      { op: "<=", desc: "Menor o igual que" },
    ],
  },
  {
    name: "status_code",
    desc: "Código de estado HTTP (entero)",
    ops: [
      { op: "==", desc: "Igual a" },
      { op: "!=", desc: "Distinto de" },
      { op: ">", desc: "Mayor que" },
      { op: ">=", desc: "Mayor o igual que" },
      { op: "<", desc: "Menor que" },
      { op: "<=", desc: "Menor o igual que" },
    ],
  },
  { name: "company_id", desc: "ID de empresa (entero)", ops: [{ op: "==", desc: "Igual a" }] },
  { name: "task_id", desc: "ID de la tarea de origen (entero)", ops: [{ op: "==", desc: "Igual a" }] },
];

const LOGIC_OPS = [
  { label: "AND", desc: "AND (se cumplen ambas)" },
  { label: "OR", desc: "OR (se cumple alguna)" },
];

interface DslSuggestion {
  kind: "field" | "operator" | "logic";
  label: string;
  desc: string;
  replaceStart: number;
  replaceEnd: number;
  insertText: string;
}

function getDslSuggestions(text: string, cursor: number): DslSuggestion[] {
  const before = text.slice(0, cursor);
  // Token actual: secuencia sin espacios ni paréntesis que termina en el cursor
  const tokenMatch = before.match(/([^\s()]*$)/);
  const currentToken = tokenMatch?.[1] ?? "";
  const tokenStart = cursor - currentToken.length;

  // El token ya contiene campo+operador → se está escribiendo un valor, sin sugerencias
  if (/^[a-z_]+(==|!=|>=|<=|=|>|<)/.test(currentToken)) return [];

  // Nombre de campo conocido y completo → sugerir operadores para ese campo
  const exactField = DSL_FIELDS.find((f) => f.name === currentToken.toLowerCase());
  if (exactField) {
    return exactField.ops.map(({ op, desc }) => ({
      kind: "operator",
      label: `${exactField.name}${op}`,
      desc,
      replaceStart: tokenStart,
      replaceEnd: cursor,
      insertText: `${exactField.name}${op}`,
    }));
  }

  // Todo lo anterior al token actual (sin espacios al borde)
  const beforeToken = before.slice(0, tokenStart).trimEnd();
  const afterExpression = beforeToken.length > 0 && !/\b(AND|OR)\s*$/i.test(beforeToken) && !beforeToken.endsWith("(");

  // El token actual es prefijo de AND/OR y sigue a una expresión completa
  if (/^(a|an|and|o|or)$/i.test(currentToken) && afterExpression) {
    return LOGIC_OPS.filter((l) => l.label.startsWith(currentToken.toUpperCase())).map(({ label, desc }) => ({
      kind: "logic",
      label,
      desc,
      replaceStart: tokenStart,
      replaceEnd: cursor,
      insertText: `${label} `,
    }));
  }

  // Sin token actual, tras una expresión completa → sugerir AND/OR
  if (!currentToken && afterExpression) {
    return LOGIC_OPS.map(({ label, desc }) => ({
      kind: "logic",
      label,
      desc,
      replaceStart: cursor,
      replaceEnd: cursor,
      insertText: `${label} `,
    }));
  }

  // Por defecto: sugerir campos filtrados por prefijo
  const prefix = currentToken.toLowerCase();
  return DSL_FIELDS.filter((f) => f.name.startsWith(prefix)).map((f) => ({
    kind: "field",
    label: f.name,
    desc: f.desc,
    replaceStart: tokenStart,
    replaceEnd: cursor,
    insertText: f.name,
  }));
}

function applyDslSuggestion(text: string, s: DslSuggestion): { text: string; cursor: number } {
  const newText = text.slice(0, s.replaceStart) + s.insertText + text.slice(s.replaceEnd);
  return { text: newText, cursor: s.replaceStart + s.insertText.length };
}

const KIND_STYLE: Record<string, string> = {
  field: "text-blue-500 dark:text-blue-400",
  operator: "text-amber-500 dark:text-amber-400",
  logic: "text-emerald-500 dark:text-emerald-400",
};

// AssetDslSearch es el buscador DSL compartido: un input monoespaciado con un popover de
// autocompletado de campo/operador/lógica y una línea de estado (cantidad de resultados /
// error / cargando). Lo usan tanto la vista global de activos como la vista por tarea.
export function AssetDslSearch({
  query,
  onChange,
  loading,
  error,
  count,
}: {
  query: string;
  onChange: (v: string) => void;
  loading: boolean;
  error: string;
  count?: number;
}) {
  const inputRef = React.useRef<HTMLInputElement>(null);
  const [suggestions, setSuggestions] = React.useState<DslSuggestion[]>([]);
  const [selIdx, setSelIdx] = React.useState(0);
  const [open, setOpen] = React.useState(false);

  const refresh = React.useCallback((val: string, pos: number) => {
    const suggs = getDslSuggestions(val, pos);
    setSuggestions(suggs);
    setSelIdx(0);
    setOpen(suggs.length > 0);
  }, []);

  const handleChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const val = e.target.value;
    onChange(val);
    refresh(val, e.target.selectionStart ?? val.length);
  };

  const apply = React.useCallback(
    (s: DslSuggestion) => {
      const cursor = inputRef.current?.selectionStart ?? query.length;
      // usa el cursor para el tipo logic (inserta en el cursor) y replaceStart/End para los demás
      const adjusted: DslSuggestion =
        s.kind === "logic" && !query.slice(s.replaceStart, s.replaceEnd)
          ? { ...s, replaceStart: cursor, replaceEnd: cursor }
          : s;
      const { text: newText, cursor: newCursor } = applyDslSuggestion(query, adjusted);
      onChange(newText);
      requestAnimationFrame(() => {
        if (!inputRef.current) return;
        inputRef.current.setSelectionRange(newCursor, newCursor);
        inputRef.current.focus();
        refresh(newText, newCursor);
      });
    },
    [query, onChange, refresh],
  );

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (!open || suggestions.length === 0) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setSelIdx((i) => Math.min(i + 1, suggestions.length - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setSelIdx((i) => Math.max(i - 1, 0));
    } else if (e.key === "Tab" || e.key === "Enter") {
      const s = suggestions[selIdx];
      if (s) {
        e.preventDefault();
        apply(s);
      }
    } else if (e.key === "Escape") {
      setOpen(false);
    }
  };

  const cursorPos = () => inputRef.current?.selectionStart ?? query.length;

  return (
    <div className="flex flex-col gap-1">
      <div className="relative max-w-lg">
        <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input
          ref={inputRef}
          placeholder="Búsqueda DSL: domain=example AND status_code>=400"
          value={query}
          onChange={handleChange}
          onKeyDown={handleKeyDown}
          onFocus={() => refresh(query, cursorPos())}
          onClick={() => refresh(query, cursorPos())}
          onBlur={() => setTimeout(() => setOpen(false), 120)}
          className="h-8 pl-8 font-mono text-xs"
        />
        {open && suggestions.length > 0 && (
          <div className="absolute top-full left-0 z-50 mt-1 w-max min-w-full max-w-sm rounded-md border bg-popover py-1 shadow-md">
            {suggestions.map((s, i) => (
              <button
                type="button"
                key={i}
                className={cn(
                  "flex w-full cursor-pointer items-center gap-3 px-3 py-1.5 text-left",
                  i === selIdx ? "bg-accent" : "hover:bg-accent/50",
                )}
                onMouseEnter={() => setSelIdx(i)}
                onMouseDown={(e) => {
                  e.preventDefault();
                  apply(s);
                }}
              >
                <span className={cn("shrink-0 font-mono text-xs font-semibold", KIND_STYLE[s.kind])}>{s.label}</span>
                <span className="text-xs text-muted-foreground">{s.desc}</span>
              </button>
            ))}
          </div>
        )}
      </div>
      {query.trim() && !open && (
        <p className="pl-1 text-[11px] text-muted-foreground">
          {loading ? (
            "Buscando…"
          ) : error ? (
            <span className="text-destructive">{error}</span>
          ) : (
            `${count ?? 0} encontrados`
          )}
        </p>
      )}
    </div>
  );
}
