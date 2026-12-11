import type { Activity } from "./types";

// El historial y las respuestas en vivo pueden solaparse o llegar desordenados. El seq de una
// actividad persistida es su identidad; la reproducción no debe duplicar filas ni totales de tokens.
export function mergeActivities(current: Activity[], incoming: Activity[]): Activity[] {
  const bySeq = new Map<number, Activity>();
  for (const activity of current) bySeq.set(activity.seq, activity);
  for (const activity of incoming) bySeq.set(activity.seq, activity);
  return [...bySeq.values()].sort((left, right) => left.seq - right.seq);
}
