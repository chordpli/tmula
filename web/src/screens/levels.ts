import type { Load } from '../api'

/** The level a moment of the climb belongs to. Levels carry the middle of their stretch. */
export function levelAt(second: number, levels: Load[] | undefined): number {
  const half = levels?.[0]?.second ?? 0
  return levels && half > 0 ? Math.min(levels.length - 1, Math.floor(second / (half * 2))) : -1
}
