"use client";

import { useEffect, useRef, useState } from "react";

import { useRouter } from "next/navigation";

import { AlertTriangle, ShieldCheck } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogClose, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";

export default function LoginPage() {
  const router = useRouter();
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(true);
  const [agreed, setAgreed] = useState(false);
  const [termsOpen, setTermsOpen] = useState(false);
  const [readToEnd, setReadToEnd] = useState(false);
  const termsBodyRef = useRef<HTMLDivElement>(null);

  // Hay que desplazarse hasta el final de los términos (o que se vean completos sin necesidad de
  // desplazarse) para poder pulsar «Aceptar».
  function handleTermsScroll() {
    const el = termsBodyRef.current;
    if (!el) return;
    if (el.scrollTop + el.clientHeight >= el.scrollHeight - 8) setReadToEnd(true);
  }

  useEffect(() => {
    if (!termsOpen) return;
    // Reinicia al abrir y contempla el caso en que el contenido no llena una pantalla y no puede disparar el
    // desplazamiento.
    setReadToEnd(false);
    const el = termsBodyRef.current;
    if (el && el.scrollHeight <= el.clientHeight + 8) setReadToEnd(true);
  }, [termsOpen]);

  useEffect(() => {
    // Si ya inició sesión, entra directo a la interfaz principal (con la exportación estática no hay
    // middleware que haga esta redirección).
    const token = auth.getToken();
    if (token) {
      // localStorage puede conservar las credenciales aunque la cookie ya se haya perdido. Primero se
      // sincroniza y luego se hace una solicitud totalmente nueva, para evitar que el guard del servidor o la
      // caché de rutas devuelvan la navegación a una página de inicio de sesión que sigue en estado checking.
      auth.setToken(token);
      window.location.replace("/function/tasks");
      return;
    }
    api
      .authStatus()
      .then(({ initialized }) => {
        if (!initialized) router.replace("/setup");
      })
      .catch(() => setError("No se puede conectar con el servidor"))
      .finally(() => setChecking(false));
  }, [router]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!agreed) {
      setError("Lee y acepta el Aviso de uso");
      return;
    }
    setLoading(true);
    setError("");
    try {
      const { token } = await api.login("ARTEX", password);
      auth.setToken(token);
      window.location.replace("/function/tasks");
    } catch {
      setError("Usuario o contraseña incorrectos");
    } finally {
      setLoading(false);
    }
  }

  if (checking) {
    return (
      <div role="status" className="flex min-h-dvh items-center justify-center text-muted-foreground">
        Comprobando el estado de la sesión…
      </div>
    );
  }

  return (
    <div className="flex h-dvh">
      {/* Panel izquierdo */}
      <div className="hidden flex-col items-center justify-center bg-primary p-12 text-center lg:flex lg:w-1/3">
        <div className="relative flex items-center justify-center">
          <div className="absolute size-80 rounded-full border border-primary-foreground/10" />
          <div className="absolute size-60 rounded-full border border-primary-foreground/15" />
          <div className="absolute size-40 rounded-full border border-primary-foreground/20" />
          {/* eslint-disable-next-line @next/next/no-img-element */}
          <img src="/logo.png" alt="ARTEX" width={160} height={160} className="relative brightness-0 invert" />
        </div>
      </div>

      {/* Panel derecho */}
      <div className="flex w-full items-center justify-center bg-background p-8 lg:w-2/3">
        <div className="w-full max-w-md space-y-10 py-24 lg:py-32">
          <div className="space-y-4 text-center">
            <h2 className="text-2xl font-medium tracking-tight">Iniciar sesión</h2>
            <p className="mx-auto max-w-xl text-muted-foreground">
              Te damos la bienvenida. Ingresa tu contraseña para continuar en ARTEX
            </p>
          </div>
          <form onSubmit={handleSubmit} className="flex flex-col gap-4">
            <div className="space-y-1.5">
              <Label htmlFor="username">Usuario</Label>
              <Input id="username" value="ARTEX" readOnly className="bg-muted text-muted-foreground" />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="password">Contraseña</Label>
              <Input
                id="password"
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="Ingresa la contraseña"
                autoFocus
                autoComplete="current-password"
              />
            </div>
            <div className="flex items-start gap-2">
              <Checkbox
                id="agree-terms"
                checked={agreed}
                onCheckedChange={(v) => setAgreed(v === true)}
                className="mt-0.5"
              />
              <Label htmlFor="agree-terms" className="text-sm font-normal leading-relaxed text-muted-foreground">
                He leído y acepto el{" "}
                <button
                  type="button"
                  onClick={() => setTermsOpen(true)}
                  className="mx-0.5 font-medium text-primary underline-offset-4 hover:underline"
                >
                  Aviso de uso
                </button>
              </Label>
            </div>
            {error && <p className="text-sm text-destructive">{error}</p>}
            <Button type="submit" className="w-full" disabled={loading || !password || !agreed}>
              {loading ? "Iniciando sesión..." : "Iniciar sesión"}
            </Button>
          </form>
        </div>
      </div>

      <Dialog open={termsOpen} onOpenChange={setTermsOpen}>
        <DialogContent className="gap-0 p-0 sm:max-w-2xl">
          <DialogHeader className="flex-row items-center gap-3 border-b px-6 py-4">
            <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <ShieldCheck className="size-5" />
            </div>
            <div className="space-y-0.5">
              <DialogTitle className="text-base">Aviso de uso y exención de responsabilidad de ARTEX</DialogTitle>
              <p className="text-xs text-muted-foreground">
                Versión v1.0 · Vigente desde el 2026-09-18 · Lee todos los términos antes de iniciar sesión
              </p>
            </div>
          </DialogHeader>

          <div
            ref={termsBodyRef}
            onScroll={handleTermsScroll}
            className="max-h-[60vh] space-y-5 overflow-y-auto px-6 py-5 text-sm leading-relaxed text-muted-foreground"
          >
            <p className="rounded-lg border bg-muted/40 p-3 text-foreground/80">
              Este “Aviso de uso y exención de responsabilidad” (“esta Declaración”) es el acuerdo entre tú y los
              autores y colaboradores del proyecto ARTEX sobre el uso de este software. Lee con atención y comprende
              todos los términos antes de usarlo, en especial la exención de responsabilidad, los límites de
              responsabilidad y las prohibiciones resaltadas en negrita o en bloques de color.
              <span className="font-medium text-foreground">
                {" "}
                Al descargar, instalar, acceder o usar este software de cualquier forma, reconoces que has leído,
                comprendido y aceptado todos los términos de esta Declaración.
              </span>
            </p>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  1
                </span>
                Artículo 1 · Definiciones y licencia de código abierto
              </h4>
              <p className="pl-7">
                Este software (ARTEX) se distribuye bajo la GNU Affero General Public License v3.0 (AGPL-3.0), una
                licencia de código abierto. Puedes usarlo, copiarlo, modificarlo y distribuirlo libremente según sus
                términos; sin embargo, toda obra derivada (incluidos los servicios en línea ofrecidos a terceros)
                también debe publicarse bajo la misma licencia AGPL-3.0 y entregar el código fuente completo a los
                usuarios. El texto íntegro de la AGPL-3.0 está en el archivo LICENSE adjunto.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  2
                </span>
                Artículo 2 · Alcance del uso autorizado
              </h4>
              <p className="pl-7">
                El software está destinado únicamente al aprendizaje personal, el estudio de código, la exploración de
                principios de seguridad y la validación técnica en un entorno aislado y autoalojado, para usos no
                ofensivos ni destructivos como la educación, la investigación académica y la revisión de código. Salvo
                que aquí se permita expresamente, no puedes usarlo para ningún otro fin.
              </p>
            </section>

            <section className="space-y-2">
              <h4 className="flex items-center gap-2 font-medium text-destructive">
                <span className="flex size-5 items-center justify-center rounded-md bg-destructive/10 text-xs font-semibold text-destructive">
                  3
                </span>
                <AlertTriangle className="size-4" />
                Artículo 3 · Conductas prohibidas
              </h4>
              <ul className="ml-7 list-decimal space-y-1.5 rounded-lg border border-destructive/20 bg-destructive/5 p-3 pl-8 text-foreground/80 marker:text-destructive/70">
                <li>
                  Queda estrictamente prohibido escanear, sondear, explotar o atacar cualquier sitio web, servicio en
                  línea o sistema en red propiedad de otros o de terceros (sin importar la autorización o la propiedad);
                </li>
                <li>
                  Queda estrictamente prohibido usar este software para pruebas de penetración reales, ejercicios de red
                  team/blue team o entornos de producción;
                </li>
                <li>
                  Queda estrictamente prohibido usar este software para intrusiones ilegales, robo de datos, ransomware,
                  denegación de servicio (DoS/DDoS) o cualquier actividad destructiva o delictiva;
                </li>
                <li>
                  Queda estrictamente prohibido eliminar, alterar o eludir cualquier aviso de derechos de autor,
                  licencia o seguridad del software o de sus resultados;
                </li>
                <li>
                  Queda estrictamente prohibida toda conducta que infrinja las leyes, reglamentos o requisitos
                  normativos de tu país o región.
                </li>
              </ul>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  4
                </span>
                Artículo 4 · Propiedad intelectual
              </h4>
              <p className="pl-7">
                Los derechos de autor y la propiedad intelectual relacionada con este software pertenecen a los autores
                y colaboradores del proyecto, y se te otorgan bajo la licencia AGPL-3.0. Salvo los derechos concedidos
                expresamente por el acuerdo, no se otorga ningún otro derecho, ni expreso ni implícito.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  5
                </span>
                Artículo 5 · Datos y privacidad
              </h4>
              <p className="pl-7">
                Este software es un programa de código abierto que tú mismo despliegas; los autores no operan ningún
                servicio centralizado ni recopilan o suben tus datos de uso. Todos los datos generados, procesados o
                consultados durante el uso están bajo tu control y eres responsable de su legalidad y seguridad; toda
                consecuencia de un mal manejo de los datos es de tu exclusiva responsabilidad.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  6
                </span>
                Artículo 6 · Cumplimiento y responsabilidad legal
              </h4>
              <p className="pl-7">
                Debes cumplir todas las leyes y reglamentos aplicables en tu país o región sobre ciberseguridad,
                seguridad de datos, protección de información personal y delitos informáticos (en China continental,
                entre otras, la Ley de Ciberseguridad, la Ley de Seguridad de Datos, la Ley de Protección de Información
                Personal y las interpretaciones judiciales relacionadas).
                <span className="font-medium text-foreground">
                  {" "}
                  Todas las responsabilidades y consecuencias legales derivadas de tu incumplimiento de las leyes
                  mencionadas o de esta Declaración son exclusivamente tuyas y no se atribuyen a los autores ni
                  colaboradores del software.
                </span>
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  7
                </span>
                Artículo 7 · Exención y limitación de responsabilidad
              </h4>
              <p className="pl-7">
                Este software se ofrece “tal cual” (AS IS) y “según disponibilidad” (AS AVAILABLE), sin garantías
                expresas ni implícitas, incluidas, entre otras, las de comerciabilidad, idoneidad para un fin
                determinado, exactitud o no infracción. En la máxima medida permitida por la ley, los autores y
                colaboradores no responden por daños directos, indirectos, incidentales, especiales o consecuentes
                derivados del uso o de la imposibilidad de usar el software, sea o no apropiado ese uso, incluidos,
                entre otros, la pérdida de datos, daños en sistemas, interrupción del negocio, lucro cesante o disputas
                legales.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  8
                </span>
                Artículo 8 · Modificaciones e interpretación final
              </h4>
              <p className="pl-7">
                Los autores pueden actualizar esta Declaración según las leyes o las necesidades del proyecto; la
                versión actualizada se publicará con el proyecto y entrará en vigor al publicarse. Seguir usando el
                software implica aceptar los términos modificados. En la medida permitida por la ley, los autores
                conservan el derecho de interpretación final. Si alguna cláusula se considera inválida, las demás siguen
                vigentes.
              </p>
            </section>
          </div>

          <DialogFooter className="mx-0 mb-0 flex-col items-stretch gap-2 rounded-b-xl px-6 sm:flex-row sm:items-center sm:justify-between">
            <p className="text-xs text-muted-foreground">
              {readToEnd
                ? "Ya viste todos los términos"
                : "Desplázate hasta el final de los términos antes de confirmar"}
            </p>
            <DialogClose asChild>
              <Button
                type="button"
                disabled={!readToEnd}
                onClick={() => {
                  setAgreed(true);
                  setError("");
                }}
              >
                He leído y acepto todos los términos
              </Button>
            </DialogClose>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
