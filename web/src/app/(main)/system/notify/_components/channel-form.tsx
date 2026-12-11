"use client";

import { CheckIcon } from "lucide-react";

import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import type { NotificationFilter } from "@/lib/types";

// asText / inputType son funciones auxiliares de lectura de valores de este archivo (muy ligadas al renderizado de los controles), por eso no van en channel-fields.
import { type FieldDef, type FieldKind, SEVERITY_OPTIONS } from "./channel-fields";

// asText convierte cualquier valor de configuración en una cadena apta para el cuadro de entrada.
// config viene de JSON y el valor puede ser string / number / boolean / array / null;
// aquí solo importa «si cabe en un cuadro de texto»; de la serialización concreta se encarga buildConfig.
function asText(v: unknown): string {
  if (typeof v === "string") return v;
  if (v === null || v === undefined) return "";
  return String(v);
}

// inputType asocia el tipo de campo con el atributo type del input.
function inputType(kind: FieldKind): "text" | "password" | "number" {
  if (kind === "password") return "password";
  if (kind === "number") return "number";
  return "text";
}

// ConfigField renderiza el control que corresponde a la definición del campo.
//
// Lo único delicado aquí es el tratamiento de los campos enmascarados: el cuadro de entrada **no muestra**
// el valor enmascarado, solo una línea que indica «Guardado». Así la interfaz tiene una sola regla: si hay
// texto en el cuadro, lo escribió el usuario; si está vacío, el valor es vacío. Si se pusiera
// "__masked__:…abc123" en el cuadro, el usuario creería que es un texto de relleno que debe borrar, y sería
// más fácil que eliminara la credencial por error.
export function ConfigField({
  def,
  value,
  isSecret,
  onChange,
}: {
  def: FieldDef;
  value: unknown;
  isSecret: boolean;
  onChange: (v: unknown) => void;
}) {
  const id = `n-cfg-${def.key}`;
  const raw = asText(value);
  // Valor enmascarado que devuelve el backend: con la forma "__masked__:…abc123"; el final es un fragmento reconocible del valor original.
  const masked = isSecret && raw.startsWith("__masked__");
  const maskedTail = masked ? (raw.split("…")[1] ?? "") : "";

  if (def.kind === "switch") {
    return (
      <div className="flex items-center gap-2 text-sm">
        <Switch checked={value === true} onCheckedChange={onChange} aria-label={def.label} />
        {def.label}
        {def.help && <span className="text-muted-foreground">({def.help})</span>}
      </div>
    );
  }

  if (def.kind === "select") {
    return (
      <div className="grid gap-2">
        <Label>{def.label}</Label>
        <Select value={raw || def.options?.[0]?.value} onValueChange={onChange}>
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {(def.options ?? []).map((o) => (
              <SelectItem key={o.value} value={o.value}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    );
  }

  // El control se elige según el tipo de campo. Se usa una cadena de if en vez de ternarios anidados porque hay
  // que distinguir cuatro tipos de control, y con tres niveles de ternarios ya habría que detenerse a contar paréntesis.
  function control() {
    if (def.kind === "textarea" || def.kind === "kv") {
      return (
        <Textarea
          id={id}
          className="font-mono"
          placeholder={def.placeholder}
          value={masked ? "" : raw}
          onChange={(e) => onChange(e.target.value)}
        />
      );
    }
    if (def.kind === "list") {
      return (
        <Input
          id={id}
          value={Array.isArray(value) ? (value as string[]).join(", ") : raw}
          onChange={(e) => onChange(e.target.value)}
          placeholder={def.placeholder}
        />
      );
    }
    return (
      <Input
        id={id}
        className={def.kind === "text" ? "font-mono" : ""}
        type={inputType(def.kind)}
        placeholder={def.placeholder}
        value={masked ? "" : raw}
        onChange={(e) => onChange(e.target.value)}
      />
    );
  }

  const hint = masked ? (
    <p className="text-muted-foreground flex items-center gap-1 text-xs">
      <CheckIcon className="size-3" />
      Guardado{maskedTail ? ` (termina en ${maskedTail}) ` : ""} · Ingresa un valor nuevo para reemplazarlo; déjalo
      vacío para borrarlo.
    </p>
  ) : (
    def.help && <p className="text-muted-foreground text-xs">{def.help}</p>
  );

  return (
    <div className="grid gap-2">
      <Label htmlFor={id}>{def.label}</Label>
      {control()}
      {hint}
    </div>
  );
}

// FilterSummary resume las condiciones de filtro en una línea, para que se vea qué envía este canal sin desplegar la tarjeta.
export function FilterSummary({ filter }: { filter: NotificationFilter }) {
  const parts: string[] = [];
  if (filter.min_severity) {
    parts.push(SEVERITY_OPTIONS.find((o) => o.value === filter.min_severity)?.label ?? filter.min_severity);
  }
  if (filter.vulnclass_include?.length)
    parts.push(`El tipo contiene ${filter.vulnclass_include.length} palabras clave`);
  if (filter.vulnclass_exclude?.length) parts.push(`Excluye ${filter.vulnclass_exclude.length} palabras clave`);
  if (filter.task_ids?.length) parts.push(`${filter.task_ids.length} tareas`);
  if (filter.asset_ids?.length) parts.push(`${filter.asset_ids.length} activos`);
  if (filter.on_status_change) parts.push("Incluye cambios de estado");
  if (parts.length === 0) {
    return <p className="text-muted-foreground text-sm">Todas las vulnerabilidades</p>;
  }
  return <p className="text-muted-foreground text-sm">{parts.join(" · ")}</p>;
}
