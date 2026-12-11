import { type ClassValue, clsx } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

// Ayuda para decidir si onInteractOutside debe cerrar un panel lateral o diálogo (Sheet/Dialog).
//
// Contexto: las capas flotantes de Radix dentro del panel (el desplegable de Select, DropdownMenu,
// Popover, etc.) se montan con un portal fuera del panel. Si hay una abierta y se hace clic en la
// máscara o fuera del panel para cerrarla, ese pointerdown lo procesan a la vez los dos
// DismissableLayer, el de Select y el de Sheet. Select se cierra primero y, como es un evento discrete,
// React hace flush de forma síncrona; por eso, cuando llega el turno del manejador de Sheet, el
// data-state de la capa flotante ya cambió a closed: detectar «en ese momento» si la capa está abierta
// es poco fiable por naturaleza (comprobado en la práctica).
//
// Solución correcta: el listener de pointerdown de Radix actúa en la fase de bubbling; nosotros
// registramos antes, en la fase de capture, «si en este instante hay alguna capa flotante abierta», y
// onInteractOutside lee después ese valor registrado para decidir si permite el cierre.
function isRadixOverlayOpenNow(): boolean {
  if (typeof document === "undefined") return false;
  return !!document.querySelector(
    [
      "[data-slot='select-trigger'][data-state='open']",
      "[data-slot='select-content'][data-state='open']",
      "[role='listbox'][data-state='open']",
      "[data-radix-popper-content-wrapper]",
      "[aria-expanded='true'][data-state='open']",
    ].join(","),
  );
}

let overlayOpenAtLastPointerDown = false;
if (typeof document !== "undefined") {
  document.addEventListener(
    "pointerdown",
    () => {
      overlayOpenAtLastPointerDown = isRadixOverlayOpenNow();
    },
    true, // capture: registra antes que el manejador de pointerdown de Radix en la fase de bubbling
  );
}

// radixOverlayWasOpenAtPointerDown devuelve «si había alguna capa flotante de Radix abierta cuando
// ocurrió el último pointerdown». El panel o diálogo lo usa así: si se hace clic en la máscara con una
// capa flotante abierta → solo se cierra la capa, no el propio panel.
export function radixOverlayWasOpenAtPointerDown(): boolean {
  return overlayOpenAtLastPointerDown;
}

// copyText escribe el texto en el portapapeles y devuelve si tuvo éxito.
// Contexto: navigator.clipboard solo está disponible en contextos seguros (HTTPS / localhost); al
// acceder por IP + HTTP es undefined, y en ese caso se recurre a execCommand("copy").
export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Continúa con la solución de respaldo
    }
  }
  try {
    const textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.style.position = "fixed";
    textarea.style.left = "-9999px";
    textarea.style.top = "0";
    document.body.appendChild(textarea);
    textarea.focus();
    textarea.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(textarea);
    return ok;
  } catch {
    return false;
  }
}

export const getInitials = (str: string): string => {
  if (typeof str !== "string" || !str.trim()) return "?";

  return (
    str
      .trim()
      .split(/\s+/)
      .filter(Boolean)
      .map((word) => word[0])
      .join("")
      .toUpperCase() || "?"
  );
};

export function formatCurrency(
  amount: number,
  opts?: {
    currency?: string;
    locale?: string;
    minimumFractionDigits?: number;
    maximumFractionDigits?: number;
    noDecimals?: boolean;
  },
) {
  const { currency = "USD", locale = "en-US", minimumFractionDigits, maximumFractionDigits, noDecimals } = opts ?? {};

  const formatOptions: Intl.NumberFormatOptions = {
    style: "currency",
    currency,
    minimumFractionDigits: noDecimals ? 0 : minimumFractionDigits,
    maximumFractionDigits: noDecimals ? 0 : maximumFractionDigits,
  };

  return new Intl.NumberFormat(locale, formatOptions).format(amount);
}
