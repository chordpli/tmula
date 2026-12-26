// An engine for the tests, with answers that a real one gave (answers/*.json: a small shop
// whose POST /pay takes two payments at a time, started from its access log).

import { vi } from 'vitest'
import type { Progress, Report, RunSummary, StoredSpec } from '../api'
import blocked from './answers/blocked.json'
import broke from './answers/broke.json'
import busy from './answers/busy.json'
import check from './answers/check.json'
import fill from './answers/fill.json'
import read from './answers/import.json'
import leftOut from './answers/leftout.json'
import oneStep from './answers/onestep.json'
import running from './answers/running.json'
import runs from './answers/runs.json'
import spec from './answers/spec.json'
import specAfterRestart from './answers/specAfterRestart.json'
import stream from './answers/stream.json'

/** TypeScript takes the words in a file for any words. */
export const real = { blocked, broke, busy, check, fill, read, leftOut, oneStep, running, runs, spec, specAfterRestart, stream } as unknown as {
  /** Nobody gets past POST /cart, which wants a body. */
  blocked: Report
  /** POST /pay breaks under the load. */
  broke: Report
  /** What a second start gets while the first run is going. */
  busy: { status: number; body: { run: string } }
  check: { url: string }
  fill: object
  read: object
  /** The same shop without POST /pay. It holds. */
  leftOut: Report
  /** A journey of one step. */
  oneStep: Report
  /** The run that ends as "broke", when it had just begun, and what came of it on the way. */
  running: Report
  stream: Progress[]
  runs: { runs: RunSummary[] }
  /** What "broke" sent, and what is left of that when the engine was started again. */
  spec: StoredSpec
  specAfterRestart: StoredSpec
}

/** An answer other than 200, or none from the engine at all. */
export class Answer {
  constructor(
    readonly status: number,
    readonly body: unknown,
  ) {}
}

export class Stream {
  static CLOSED = 2
  static all: Stream[] = []
  readyState = 1
  onmessage?: (e: { data: string }) => void
  onerror?: () => void
  constructor(readonly url: string) {
    Stream.all.push(this)
  }
  close() {
    this.readyState = Stream.CLOSED
  }
  send(p: Progress) {
    this.onmessage?.({ data: JSON.stringify(p) })
  }
  /** The connection breaks. The browser goes on trying, unless the server is another one. */
  break(forGood: boolean) {
    this.readyState = forGood ? Stream.CLOSED : 0
    this.onerror?.()
  }
}

/** Takes the place of the engine. Say what it answers; look up what it was asked. */
export function startEngine() {
  const engine = {
    gone: false,
    /** "POST /import" -> the answer, or what gives it. */
    says: {
      'GET /runs': { runs: [] },
      'POST /import': real.read,
      'POST /fill': real.fill,
      'POST /target/check': real.check,
      'POST /experiments': { id: 'exp-new' },
    } as Record<string, unknown>,
    asked: [] as { what: string; body?: any }[],
    /** How often something was asked for. */
    times: (what: string) => engine.asked.filter((a) => a.what === what).length,
  }
  Stream.all = []
  vi.stubGlobal('EventSource', Stream)
  vi.stubGlobal('fetch', async (path: string, { method = 'GET', body }: RequestInit = {}) => {
    if (engine.gone) throw new TypeError('Failed to fetch')
    if (path === '/healthz') return { ok: true }
    const what = `${method} ${path.replace('/api', '').split('?')[0]}`
    engine.asked.push({ what, body: typeof body === 'string' ? JSON.parse(body) : body })
    const said = engine.says[what]
    const answer = await (typeof said === 'function' ? (said as () => unknown)() : said)
    const { status, body: words } = answer instanceof Answer ? answer : answer === undefined ? new Answer(404, { error: 'not found' }) : new Answer(200, answer)
    return { ok: status < 400, status, text: async () => (typeof words === 'string' ? words : JSON.stringify(words)) }
  })
  return engine
}
