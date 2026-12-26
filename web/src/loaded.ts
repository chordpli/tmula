import { useEffect, useState, useSyncExternalStore } from 'react'
import { engine, EngineGone } from './api'

const AGAIN_MS = 3000

/**
 * Asks the engine for something, and once more when the engine is back after it was gone.
 * What could not be loaded comes as an error, so that nobody takes it for "there is none".
 * As long as the answer is not the last word, it is asked again every few seconds.
 */
export function useLoaded<T>(load: () => Promise<T>, what = '', changes?: (value: T) => boolean): { value?: T; error?: unknown } {
  const gone = useSyncExternalStore(engine.watch, engine.isGone, () => false)
  const [state, setState] = useState<{ value?: T; error?: unknown }>({})
  useEffect(() => {
    if (gone) return // it asks when the engine is back
    let left = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const ask = () =>
      load().then(
        (value) => {
          if (left) return
          setState({ value })
          if (changes?.(value)) timer = setTimeout(ask, AGAIN_MS)
        },
        (error: unknown) => left || setState((s) => ({ ...s, error })),
      )
    void ask()
    return () => {
      left = true
      clearTimeout(timer)
    }
  }, [what, gone])
  return gone && state.value === undefined ? { error: new EngineGone() } : state
}
