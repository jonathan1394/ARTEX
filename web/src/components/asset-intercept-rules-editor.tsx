"use client";

import * as React from "react";

import { PlusIcon, Trash2Icon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import type { AssetInterceptKind, AssetInterceptRuleInput } from "@/lib/types";

// Se usa NativeSelect (el <select> nativo) y no el Select de shadcn: este editor se usa dentro de
// un panel lateral Sheet; el desplegable del Select de shadcn se monta con un portal en body y un
// clic fuera activa el «cerrar al hacer clic fuera» del panel, que se cierra por error. El
// desplegable nativo no tiene este problema.
export const ASSET_INTERCEPT_KIND_OPTIONS: {
  value: AssetInterceptKind;
  label: string;
  placeholder: string;
}[] = [
  { value: "exact_domain", label: "Dominio (exacto)", placeholder: "example.gov.cn" },
  { value: "exact_ip", label: "IP (exacta)", placeholder: "203.0.113.10" },
  { value: "exact_url", label: "URL (exacta)", placeholder: "https://example.com/login" },
  { value: "fuzzy_domain", label: "Dominio (aproximado)", placeholder: ".gov.cn" },
  { value: "fuzzy_ip", label: "IP (aproximada)", placeholder: "203.0.113." },
  { value: "fuzzy_url", label: "URL (aproximada)", placeholder: "/admin" },
  { value: "cidr", label: "Segmento de red CIDR", placeholder: "192.168.0.0/16" },
];

// AssetInterceptRulesEditor es el área de edición controlada y multilínea de las «reglas de
// bloqueo/permiso» (bloquear block/permitir allow + tipo + contenido a comparar + nota); no
// incluye persistencia propia: el componente padre decide cuándo enviar.
export function AssetInterceptRulesEditor({
  value,
  onChange,
}: {
  value: AssetInterceptRuleInput[];
  onChange: (v: AssetInterceptRuleInput[]) => void;
}) {
  function update(i: number, patch: Partial<AssetInterceptRuleInput>) {
    onChange(value.map((r, idx) => (idx === i ? { ...r, ...patch } : r)));
  }
  function remove(i: number) {
    onChange(value.filter((_, idx) => idx !== i));
  }
  function add() {
    onChange([...value, { action: "block", kind: "fuzzy_domain", pattern: "", note: "", enabled: true }]);
  }
  return (
    <div className="grid gap-2">
      {value.map((r, i) => {
        const ph = ASSET_INTERCEPT_KIND_OPTIONS.find((o) => o.value === r.kind)?.placeholder ?? "";
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: las filas no tienen un id estable; basta con controlarlas por índice
          <div key={i} className="flex items-center gap-2">
            <NativeSelect
              size="sm"
              className="w-[84px] shrink-0"
              value={r.action}
              onChange={(e) => update(i, { action: e.target.value as "block" | "allow" })}
            >
              <NativeSelectOption value="block">Bloquear</NativeSelectOption>
              <NativeSelectOption value="allow">Permitir</NativeSelectOption>
            </NativeSelect>
            <NativeSelect
              size="sm"
              className="w-[120px] shrink-0"
              value={r.kind}
              onChange={(e) => update(i, { kind: e.target.value as AssetInterceptKind })}
            >
              {ASSET_INTERCEPT_KIND_OPTIONS.map((o) => (
                <NativeSelectOption key={o.value} value={o.value}>
                  {o.label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <Input
              className="flex-1"
              placeholder={ph}
              value={r.pattern}
              onChange={(e) => update(i, { pattern: e.target.value })}
            />
            <Input
              className="w-[120px] shrink-0"
              placeholder="Nota (opcional)"
              value={r.note}
              onChange={(e) => update(i, { note: e.target.value })}
            />
            <Button
              type="button"
              size="icon"
              variant="ghost"
              className="text-destructive hover:text-destructive size-8 shrink-0"
              onClick={() => remove(i)}
            >
              <Trash2Icon className="size-4" />
            </Button>
          </div>
        );
      })}
      <Button type="button" size="sm" variant="outline" className="w-fit" onClick={add}>
        <PlusIcon className="size-4" /> Agregar otra
      </Button>
    </div>
  );
}
