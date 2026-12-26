// How numbers are written. The sentences of a result come from the engine
// (internal/verdict/text.go); the numbers around them have to look the same.

import type { Lang } from './api'

const short = (v: number) => v.toFixed(1).replace(/\.0$/, '')

export const comma = (n: number) => Math.round(n).toLocaleString('en-US')
export const rate = (v: number) => (v >= 10 ? comma(v) : short(v))
/** Never 0% for something that happened, nor 100% when a few did not. */
export function percent(p: number): string {
  if (p > 0 && p < 0.0005) return '<0.1%'
  if (p >= 0.995 && p < 1) return '>99%'
  return (p > 0 && p < 0.1 ? short(p * 100) : String(Math.round(p * 100))) + '%'
}
export const times = (m: number, lang: Lang) => (m >= 10 ? comma(m) : short(m)) + (lang === 'ko' ? '배' : '×')
/** Nothing takes 0 ms. */
export const millis = (ms: number, lang: Lang) => (ms >= 1000 ? short(ms / 1000) + (lang === 'ko' ? '초' : ' s') : `${Math.max(1, Math.round(ms))} ms`)

/** The engine begins in lower case and leaves out the full stop, so that its words fit anywhere. */
export const sentence = (words: string) => words.charAt(0).toUpperCase() + words.slice(1) + (/[.?!…]["”)]?$/.test(words) ? '' : '.')

/** 2026-12-24 01:16, in the reader's own time zone. */
export function when(iso: string): string {
  const d = new Date(iso)
  const two = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`
}

/** 01:16:07.412, to find a request in the server's own log. */
export function clock(iso: string): string {
  const d = new Date(iso)
  const two = (n: number) => String(n).padStart(2, '0')
  return `${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}.${String(d.getMilliseconds()).padStart(3, '0')}`
}
