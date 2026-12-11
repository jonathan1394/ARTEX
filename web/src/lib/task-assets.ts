import type { NewAssetType } from "@/lib/types";

const ASSET_TYPE_LABELS: Record<NewAssetType, string> = {
  app: "Aplicación",
  endpoint: "API",
  ip: "IP",
  root_domain: "Dominio raíz",
  service: "Servicio",
  subdomain: "Subdominio",
};

const TASK_ASSET_SOURCE_LABELS: Record<string, string> = {
  agent: "Descubierto por el agente",
  anchor: "Ancla de la pizarra",
  api: "API de activos",
  company: "Asociado a la empresa",
  legacy: "Asociación histórica",
  manual: "Agregado manualmente",
  system: "Asociado por el sistema",
  task: "Inicio de la tarea",
};

export function taskAssetTypeLabel(type: NewAssetType): string {
  return ASSET_TYPE_LABELS[type];
}

export function taskAssetSourceLabel(source: string): string {
  return TASK_ASSET_SOURCE_LABELS[source] ?? source;
}
