// Interruptor del mock. Variable pública inyectada al compilar (solo las que llevan el prefijo
// NEXT_PUBLIC_ se pueden leer en el navegador).
// En Vercel, con NEXT_PUBLIC_MOCK=1 todo el sitio usa el mock y no necesita backend.
export const MOCK = process.env.NEXT_PUBLIC_MOCK === "1";
