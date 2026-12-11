"use client";

import * as React from "react";

import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";

// Teclas para enviar o saltar de línea en el cuadro de entrada de la sesión. Es una preferencia
// solo del frontend: se guarda únicamente en localStorage, no va a la base de datos ni se
// sincroniza con la cuenta, así que al cambiar de navegador hay que volver a configurarla. Ver el
// issue #39: la 0.3.2 cambió el envío con Ctrl+Enter por el envío con Enter; aquí se devuelve la
// combinación anterior como opción.
export type ChatSendMode = "enter" | "ctrl-enter";

export const CHAT_SEND_MODE_KEY = "artex_chat_send_mode";
export const DEFAULT_CHAT_SEND_MODE: ChatSendMode = "enter";

export const CHAT_SEND_MODE_OPTIONS: { value: ChatSendMode; label: string }[] = [
  { value: "enter", label: "Enter para enviar; Shift+Enter para salto de línea" },
  { value: "ctrl-enter", label: "Ctrl+Enter para enviar; Enter para salto de línea" },
];

function parseMode(raw: string | null): ChatSendMode {
  return raw === "ctrl-enter" || raw === "enter" ? raw : DEFAULT_CHAT_SEND_MODE;
}

// Conjunto de suscriptores dentro de la misma pestaña. El evento storage de localStorage solo se
// dispara en las «otras» pestañas; al cambiar la preferencia en los ajustes de esta página hay que
// avisar con emit al cuadro de entrada de la misma página, o no surtiría efecto hasta recargar.
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  window.addEventListener("storage", listener);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", listener);
  };
}

// Devuelve un literal de cadena; Object.is compara por valor, así que no hace entrar en bucle a
// useSyncExternalStore.
function getSnapshot(): ChatSendMode {
  return parseMode(getLocalStorageValue(CHAT_SEND_MODE_KEY));
}

// En el servidor no hay localStorage: primero se dibuja el valor predeterminado y, tras hydrate,
// getSnapshot lo corrige.
function getServerSnapshot(): ChatSendMode {
  return DEFAULT_CHAT_SEND_MODE;
}

export function useChatSendMode(): ChatSendMode {
  return React.useSyncExternalStore(subscribe, getSnapshot, getServerSnapshot);
}

export function setChatSendMode(mode: ChatSendMode) {
  setLocalStorageValue(CHAT_SEND_MODE_KEY, mode);
  for (const listener of listeners) listener();
}

// shouldSubmitOnKey decide si una pulsación de tecla debe enviar.
// isComposing / keyCode 229 indica que un método de entrada (chino, etc.) está eligiendo
// caracteres: hay que dejarlo pasar, o el Enter que confirma la palabra enviaría por error.
// El modo enter solo excluye Shift, idéntico al comportamiento de la 0.3.2: quien no cambie el
// ajuste no nota diferencia.
// El modo ctrl-enter acepta tanto Ctrl como Cmd (macOS).
export function shouldSubmitOnKey(e: React.KeyboardEvent, mode: ChatSendMode): boolean {
  if (e.key !== "Enter") return false;
  if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return false;
  if (mode === "ctrl-enter") return e.ctrlKey || e.metaKey;
  return !e.shiftKey;
}
