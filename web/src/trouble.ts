import { ApiError, EngineGone, type Lang } from './api'
import type { Text } from './text'

/** Why a call failed, in the words of the engine if it said so. Empty when the engine is gone: the banner tells. */
export function trouble(err: unknown, lang: Lang, t: Text, otherwise = t.brokeOff): string {
  if (err instanceof EngineGone) return ''
  if (err instanceof ApiError) return err.text?.[lang] ?? (err.message || t.notFromTmula(err.status))
  return otherwise
}
