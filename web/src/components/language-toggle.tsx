"use client";

import * as React from "react";

import { CheckIcon, Languages } from "lucide-react";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { type Locale, useLocale } from "@/lib/i18n/store";
import { cn } from "@/lib/utils";

const LABELS: Record<Locale, string> = { es: "ES", en: "EN", zh: "中" };

type LanguageToggleProps = {
  className?: string;
};

export function LanguageToggle({ className }: LanguageToggleProps) {
  const { locale, setLocale } = useLocale();

  const [applying, setApplying] = React.useState(false);

  const handleSelect = (target: Locale) => {
    // Escribe directo en localStorage con la forma que espera persist de zustand
    const storageValue = JSON.stringify({ state: { locale: target }, version: 0 });
    try {
      window.localStorage.setItem("artex-locale", storageValue);
    } catch (_e) {
      // ignora los errores de almacenamiento (p. ej., en un entorno sin navegador)
    }
    setLocale(target);
    setApplying(true);
    // Recarga una vez
    window.location.reload();
  };

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-label="Cambiar idioma"
          className={cn(
            "relative dark:aria-expanded:bg-transparent dark:hover:aria-expanded:bg-transparent",
            className,
          )}
          disabled={applying}
        >
          <Languages className="size-4" />
          <span
            className={cn(
              "pointer-events-none absolute -right-0.5 -bottom-0.5 rounded border border-foreground/20 bg-foreground px-0.5 font-semibold text-[9px] text-background leading-none",
            )}
          >
            {LABELS[locale] ?? "ES"}
          </span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={() => handleSelect("es")} inset>
          Español
          {locale === "es" && <CheckIcon className="ml-auto size-4" />}
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => handleSelect("en")} inset>
          English
          {locale === "en" && <CheckIcon className="ml-auto size-4" />}
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => handleSelect("zh")} inset>
          中文
          {locale === "zh" && <CheckIcon className="ml-auto size-4" />}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
