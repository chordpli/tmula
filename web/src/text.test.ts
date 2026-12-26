import { describe, expect, it } from 'vitest'
import { texts } from './text'

const sources = import.meta.glob(['./**/*.{ts,tsx}', '!./text.ts', '!./fixtures.ts', '!./**/*.test.*'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const code = Object.values(sources).join('\n')

/** What the sentences that are made by a function get to put in. */
const FILL = [
  1, 2, 'x', ['x', 'y'],
  'alone', 'crowd', 'hold', 'recover', 'replay', 'cleanup', 'done',
  'broke', 'bug', 'held', 'blocked', 'unreachable', 'thin', 'stopped', 'unsure',
  'load', 'both', 'lasting', 'unclear',
  'ok', 'failing', 'broken', 'unseen',
  'invalid', 'refused', 'not-found', 'tls', 'other',
  'timeout', 'transport', 'login', 'incomplete', 'unprepared',
]

function said(v: unknown): string[] {
  if (typeof v === 'string') return [v]
  if (typeof v === 'function') {
    return FILL.flatMap((x) => {
      try {
        return said((v as (...a: unknown[]) => unknown)(x, x, x))
      } catch {
        return [] // a word where the sentence wants a number
      }
    })
  }
  return v && typeof v === 'object' ? Object.values(v).flatMap(said) : []
}

describe('the words of the console', () => {
  it('are all in use', () => {
    const unused = Object.keys(texts.en).filter((key) => !new RegExp(`\\bt\\.${key}\\b`).test(code))
    expect(unused).toEqual([])
  })

  it('are polite and calm in Korean, all the way through', () => {
    const all = said(texts.ko)
    expect(all.length).toBeGreaterThan(200)
    expect(all.filter((words) => /니다|십시오|!/.test(words))).toEqual([])
  })
})
