import { fileURLToPath } from "node:url";

// Exportación estática: `NEXT_EXPORT=1 next build` genera un directorio puramente estático en web/out,
// que se puede copiar directamente a la raíz web de nginx. En desarrollo (next dev) no se define esa
// variable y se conservan el proxy inverso de /api y la recarga en caliente.
const isExport = process.env.NEXT_EXPORT === "1";
// Demo en Vercel: todo el sitio usa mock, sin backend ni necesidad del proxy inverso de /api.
const isMock = process.env.NEXT_PUBLIC_MOCK === "1";

/** @type {import('next').NextConfig} */
const nextConfig = {
  // Evita que un lockfile del directorio padre afecte la inferencia del directorio raíz y la generación de
  // rutas de recursos.
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  reactCompiler: true,
  // Permite acceder a los recursos de dev (HMR) desde IP de la red local; agrega o quita según se
  // necesite.
  // En dev se permite que cualquier origen IPv4 acceda a /_next/* y HMR (tampoco afecta que cambie la IP
  // de la red local).
  // Atención: por seguridad Next prohíbe un "*" solo y exige comodines por segmento; "*.*.*.*" coincide
  // con cualquier IPv4.
  allowedDevOrigins: ["*.*.*.*"],
  compiler: {
    removeConsole: process.env.NODE_ENV === "production",
  },
  ...(isExport
    ? {
        // Exportación puramente estática: sin runtime de Node; las imágenes no se optimizan; cada ruta genera
        // <route>/index.html.
        output: "export",
        images: { unoptimized: true },
        trailingSlash: true,
      }
    : isMock
      ? {
          // Demo mock en Vercel: sin backend, no necesita el proxy inverso de /api.
          images: { unoptimized: true },
        }
      : {
          // Desarrollo: /api/* se redirige por proxy inverso al backend Go (por defecto :8787, se puede cambiar
          // con AUTOPENTEST_API).
          async rewrites() {
            const backend = process.env.AUTOPENTEST_API ?? "http://localhost:8787";
            return [{ source: "/api/:path*", destination: `${backend}/api/:path*` }];
          },
        }),
};

export default nextConfig;
