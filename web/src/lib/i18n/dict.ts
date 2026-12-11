import en from "./locale-en.json";
import zh from "./locale-zh.json";
import { useLocale } from "./store";

// La interfaz está escrita en español. Estos diccionarios (español → otro idioma)
// solo cubren textos completos; las frases con variables se muestran en español.
const DICTS: Record<string, Record<string, string>> = { en, zh };

export function translateTextNode(s: string): string {
  const dict = DICTS[useLocale.getState().locale];
  if (!dict) {
    return s;
  }
  const exact = dict[s];
  if (exact !== undefined) {
    return exact;
  }
  const trimmed = s.trim();
  if (trimmed && dict[trimmed] !== undefined) {
    const start = s.indexOf(trimmed);
    return `${s.slice(0, start)}${dict[trimmed]}${s.slice(start + trimmed.length)}`;
  }
  return s;
}
