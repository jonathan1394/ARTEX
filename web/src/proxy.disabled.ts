// Proxy desactivado.
// Cambia el nombre de este archivo a `proxy.ts` para activarlo.
import { type NextRequest, NextResponse } from "next/server";

/**
 * Se ejecuta antes de que se completen las solicitudes.
 * Úsalo para reescrituras, redirecciones o cambios de encabezados.
 * Consulta la documentación de Proxy de Next.js para ver más ejemplos.
 */
export function proxy(_req: NextRequest) {
  // Ejemplo: redirigir al panel si el usuario ya inició sesión
  // const token = req.cookies.get("session_token")?.value;
  // if (token && req.nextUrl.pathname === "/auth/login")
  //   return NextResponse.redirect(new URL("/dashboard", req.url));

  return NextResponse.next();
}

/**
 * El matcher se ejecuta para todas las rutas.
 * Para omitir recursos estáticos o APIs, usa un matcher negativo de la documentación.
 */
export const config = {
  matcher: "/:path*",
};
