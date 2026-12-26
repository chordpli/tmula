// Results to test with: a small shop whose checkout breaks under load, and variations.

import type { Load, Report, Sample, Step, Text, Verdict } from './api'
import type { Journey } from './rail/layout'

export const LABELS = { browse: 'GET /browse', search: 'GET /search', item: 'GET /items/{id}', cart: 'POST /cart', pay: 'POST /pay' }

export const journey: Journey = {
  start: 'visit',
  nodes: [{ id: 'visit' }, ...Object.entries(LABELS).map(([id, label]) => ({ id, label, apiTemplateId: id })), { id: 'exit' }],
  edges: [
    { from: 'visit', to: 'browse', weight: 1 },
    { from: 'browse', to: 'search', weight: 0.3 },
    { from: 'browse', to: 'item', weight: 0.7 },
    { from: 'search', to: 'item', weight: 1 },
    { from: 'item', to: 'cart', weight: 0.6 },
    { from: 'item', to: 'exit', weight: 0.4 },
    { from: 'cart', to: 'pay', weight: 0.8 },
    { from: 'cart', to: 'exit', weight: 0.2 },
    { from: 'pay', to: 'exit', weight: 1 },
  ],
}

export const load = (rps: number): Load => ({ rps, visitors: rps / 2, people: rps * 8, second: rps / 2 })

export const sample = (calls: number, failed = 0, p95 = 20): Sample => ({ calls, failed, slow: 0, p50: p95 / 2, p95, max: p95 * 2 })

export function step(id: keyof typeof LABELS, more: Partial<Step> = {}): Step {
  return { id, label: LABELS[id], state: 'ok', before: sample(5), crowd: sample(100), worst: sample(100), after: sample(5), ...more }
}

const words = (headline: string): Text => ({ headline, why: 'Because of this and that.', next: ['Do this.'], steps: { pay: 'broke at 40/s', cart: 'fails about 1 in 11 times' } })

export function verdict(more: Partial<Verdict> = {}): Verdict {
  return {
    outcome: 'held',
    peak: load(80),
    steps: [step('browse'), step('search'), step('item'), step('cart'), step('pay')],
    levels: Array.from({ length: 10 }, (_, i) => ({ ...load((i + 1) * 8), second: i * 4 + 2 })),
    visits: { total: 400, clean: 390 },
    text: { en: words('It held.'), ko: words('버텼어요.') },
    ...more,
  }
}

/** A result in which the last step breaks from that many requests/s on. */
export function broke(rps: number): Verdict {
  return verdict({
    outcome: 'broke',
    step: 'pay',
    steps: [
      step('browse'),
      step('search'),
      step('item'),
      step('cart', { state: 'failing', symptom: 'errors', cause: 'bug', crowd: sample(100, 9) }),
      step('pay', { state: 'broken', symptom: 'errors', cause: 'load', brokeAt: { ...load(rps), second: 21 }, crowd: sample(80, 40) }),
    ],
    text: { en: words('POST /pay breaks first, at 5× your busiest minute.'), ko: words('POST /pay 단계가 가장 먼저 무너졌어요. 로그에서 가장 붐빈 1분의 5배부터예요.') },
  })
}

export function report(v: Verdict, more: Partial<Report['run']> = {}): Report & { verdict: Verdict; journey: Journey } {
  return {
    run: { id: 'run-1', experimentId: 'exp-1', name: 'access.log', target: 'http://localhost:3000', status: 'completed', startedAt: '2026-12-24T01:16:07Z', ...more },
    stats: { total: 900, errors: 50, p50: 10, p95: 80, p99: 120, max: 300 },
    findings: [],
    verdict: v,
    journey,
  }
}
