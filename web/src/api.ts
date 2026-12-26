// The part of the engine's API the console uses, and the shapes that go over it.
// The Go side is the source of truth: internal/verdict, internal/api, internal/domain.

import type { GraphEdge, Journey } from './rail/layout'

// --- what a run found -------------------------------------------------------

export type Lang = 'en' | 'ko'
/** What the engine says, to be shown as it comes; sentence() makes a sentence of it. */
export type Words = Record<Lang, string>

export interface Load {
  /** Requests per second. */
  rps: number
  visitors: number
  /** Real people at once behind that load, when the log tells how long they stay. */
  people?: number
  /** In multiples of the busiest minute of the log. */
  multiple?: number
  /** Everybody came at the same moment, so this many says more than a rate. */
  atOnce?: number
  second: number
}

export interface Sample {
  calls: number
  failed: number
  slow: number
  p50: number
  p95: number
  max: number
  statuses?: Record<string, number>
  /** Those that were sent on to the login page. */
  login?: number
}

/** How a step did at one of the load levels. No calls: nobody asked it then. */
export interface Level {
  calls: number
  failed?: number
  slow?: number
  p95?: number
}

export type State = 'ok' | 'failing' | 'broken' | 'blocked' | 'thin' | 'unseen'
export type Symptom = 'errors' | 'slow'
export type Cause = 'load' | 'bug' | 'both' | 'lasting' | 'unclear'
/** 'unsure': it got slow, but this computer stood still at the time, so it may have been that. */
export type Outcome = 'broke' | 'bug' | 'held' | 'blocked' | 'unreachable' | 'thin' | 'stopped' | 'unsure'

/** What has to be put right before a step tells anything about the server. */
export type Fix = 'login' | 'logins' | 'address' | 'request' | 'server'

/** One way in which a step went wrong, with one request that did. */
export interface Failure {
  count: number
  status?: number
  class?: string
  slow?: boolean
  /** What the server wrote. */
  answer?: string
  at: string
  latencyMs: number
  url?: string
  session?: string
}

export interface Step {
  id: string
  label: string
  state: State
  symptom?: Symptom
  cause?: Cause
  /** The server turns it down whatever the load, which proves no bug: the test has to send something else. */
  fix?: Fix
  brokeAt?: Load
  /** It coped with the same load again after that many seconds. */
  passed?: number
  /** It went wrong from its first requests on, under a load that never rose. */
  fromStart?: boolean
  before: Sample
  crowd: Sample
  worst: Sample
  after: Sample
  slowAfterMs?: number
  triesLeft?: number
  /** The visits that failed, walked again alone: how many, and how many failed again. */
  again?: { visits: number; bad: number }
  /** The addresses that always fail, three at the most, and how many there are. */
  onlyUrls?: string[]
  brokenUrls?: number
  levels?: Level[]
  failures?: Failure[]
  /** Every visitor signs in with it, before the journey begins. */
  signIn?: boolean
}

export interface Text {
  headline: string
  why: string
  next?: string[]
  /** Step id -> what there is to say about it in a few words. */
  steps?: Record<string, string>
}

export interface Verdict {
  outcome: Outcome
  step?: string
  /** What to put right first, when nobody gets past a step or the server turns it down. */
  fix?: Fix
  /** The steps that gave way at the same moment, as far as the run can tell. */
  with?: string[]
  peak: Load
  /** What was asked for, in requests/s. The peak comes out a little different every time. */
  asked?: number
  steps: Step[]
  levels?: Load[]
  visits: { total: number; clean: number }
  /** Nearly everything failed, so the engine called the load off. */
  stoppedEarly?: boolean
  capped?: boolean
  text: Record<Lang, Text>
}

export interface Stats {
  total: number
  errors: number
  p50: number
  p95: number
  p99: number
  max: number
}

export type RunStatus = 'pending' | 'running' | 'completed' | 'killed' | 'failed'

export interface Run {
  id: string
  experimentId: string
  name: string
  target: string
  status: RunStatus
  killReason?: string
  /** The same for the reader, when there is something to do about it. */
  killText?: Words
  startedAt: string
  endedAt?: string
}

/** Something there is to fix, as the gates of a pipeline count it. */
export interface Finding {
  category: 'breaks' | 'fails' | 'limit'
  where: string
  /** Missing in what older versions found. */
  text?: Words | null
  cause?: Cause
  rps?: number
  count?: number
  calls?: number
}

export interface Report {
  run: Run
  /** Set until the run has come to its end. One that was stopped says so before that. */
  going?: boolean
  stats: Stats
  findings: Finding[]
  /** Missing for runs that were not asked "what breaks first?", e.g. a soak test. */
  verdict?: Verdict
  journey?: Journey
  notes?: Words[]
}

// --- a run that is going on -------------------------------------------------

/**
 * 'hold' is the end of the crowd: the load is at its peak and stays there. 'cleanup'
 * deletes the accounts that were made for the run, also when it was stopped.
 */
export type Phase = 'alone' | 'crowd' | 'hold' | 'recover' | 'replay' | 'cleanup' | 'done'

export interface LiveStep {
  calls: number
  failed: number
  now: { rps: number; failShare: number; p50: number; p95: number }
  state?: State
  symptom?: Symptom
  cause?: Cause
  levels?: Level[]
}

export interface Live {
  phase: Phase
  /** Seconds since the phase began, and how long it takes at most. */
  elapsed: number
  planned?: number
  load: Load
  levels?: Load[]
  steps: Record<string, LiveStep>
  broke?: { step: string; at: Load }
  /** The step whose failures are being tried again alone. */
  asking?: string
  tries?: number
  /** The accounts that were made for the run, and how many of them are deleted. */
  accounts?: number
  deleted?: number
}

export interface Progress {
  status: RunStatus
  reason?: string
  stats: Stats
  live?: Live
  /** The result is ready. A run that was stopped still has to work it out. */
  final?: boolean
}

// --- what to run ------------------------------------------------------------

export interface Template {
  id: string
  protocol: string
  method: string
  path: string
  headers?: Record<string, string>
  payloadTemplate?: string
  extract?: Record<string, string>
  /** Addresses from the log and how often each was asked for. */
  seen?: Record<string, number>
}
export type Templates = Record<string, Template>

export interface Probe {
  peakRps?: number
  crowdSeconds?: number
  replaySeconds?: number
  keepGoing?: boolean
  busiestRps?: number
  visitSeconds?: number
}

export interface Spec {
  experiment?: { name?: string }
  targetEnv: { baseUrl: string; skipTlsVerify?: boolean }
  graph: { nodes: Journey['nodes']; edges: Journey['edges'] }
  templates: Templates
  start: string
  maxSteps?: number
  probe?: Probe
  skip?: string[]
  /** How a run from the terminal sent its load. The console only knows its own way. */
  workload?: unknown
  segments?: unknown
  userCount?: number
  workers?: string[]
  aggregateWorkers?: boolean
}

export interface ImportStats {
  requests: number
  skipped: number
  sessions: number
  clients: number
  droppedEndpoints: number
  skippedSamples?: { line?: number; text?: string; reason?: Words }[]
  unreadable?: number
  assets?: number
  bots?: number
  checks?: number
  neverWorked?: number
  deletes?: number
  /** The steps that did, the busiest first. */
  deleting?: string[]
  otherSites?: number
  /** What answered with server errors while the log was written, the worst first. */
  failing?: { method: string; path: string; status: number; failed: number; total: number }[]
  botsKept?: boolean
  oneClient?: boolean
  truncated?: boolean
  from?: string
  to?: string
}

export interface Imported {
  graph: Spec['graph']
  templates: Templates
  start: string
  maxSteps: number
  /** Steps that stay out until somebody puts them back: they delete something, or their address has a gap. */
  skip?: string[]
  /** What the steps hold of somebody's login, like "Cookie": a recording has it. */
  secrets?: string[]
  /** When there are requests to several sites in it. The journey is on the first one. */
  sites?: { name: string; requests: number }[]
  /** Only when the input itself names a server, like an API description does. */
  baseUrl?: string
  probe?: Probe
  stats?: ImportStats
}

export interface TargetCheck {
  /** Any answer at all. A 404 at "/" is normal for an API. */
  ok: boolean
  status?: number
  latencyMs?: number
  /** The address that was asked, completed: "localhost:3000" got its http://. */
  url: string
  /** This machine or a private network. */
  local: boolean
  problem?: 'invalid' | 'refused' | 'not-found' | 'timeout' | 'tls' | 'other'
  detail?: string
  suggest?: string
}

export interface Filled {
  /** Steps that got a request of their own. */
  filled: string[]
  /** Steps that can be sent now that their address is complete. */
  completed?: string[]
  /** Steps that go on asking for the many addresses of the log, each with the one that was pasted. */
  kept?: Record<string, string>
  /** Headers that carry the login; they go with every step. */
  auth?: string[]
  /** Pasted requests that no step sends now. Without a reason there is no step like it. */
  unused?: { request: string; why?: Words }[]
  templates: Templates
  /** Steps that still send nothing although their method usually does. */
  missing: string[]
}

export interface RunSummary {
  id: string
  name: string
  target: string
  status: RunStatus
  /** See Report. */
  going?: boolean
  startedAt: string
  outcome?: Outcome
  step?: string
  stepLabel?: string
  headline?: Words
  peak?: Load
  brokeAt?: Load
}

export interface StoredSpec {
  spec: Spec
  /** Names of what was taken out before it was stored, such as Authorization. */
  withheld?: string[]
  /** Set while the engine still holds the whole spec, so the run can be repeated. */
  experimentId?: string
}

// --- calls ------------------------------------------------------------------

/** A refusal. The message is empty when something else than the engine wrote it, a proxy for example. */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    /** The reason, when the reader can do something about it. */
    readonly text?: Words,
    /** The run that is in the way. */
    readonly run?: string,
  ) {
    super(message)
  }
}

/** The engine knows nothing about it, or not any more. */
export const isUnknown = (err: unknown) => err instanceof ApiError && (err.status === 404 || err.status === 410)

/** The engine did not answer at all: it was stopped, most likely. */
export class EngineGone extends Error {}

let gone = false
const watchers = new Set<() => void>()

/** Tells the console whether the engine can be reached, for useSyncExternalStore. */
export const engine = {
  isGone: () => gone,
  watch(fn: () => void) {
    watchers.add(fn)
    return () => watchers.delete(fn)
  },
  set(value: boolean) {
    if (gone === value) return
    gone = value
    watchers.forEach((fn) => fn())
  },
  async retry() {
    try {
      engine.set(!(await fetch('/healthz')).ok)
    } catch {
      engine.set(true)
    }
  },
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const raw = body instanceof Blob
  let status = 0
  let answer: { error?: string; text?: Words; run?: string } | undefined
  let failure: unknown
  try {
    const res = await fetch('/api' + path, {
      method,
      headers: body === undefined || raw ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : raw ? body : JSON.stringify(body),
    })
    status = res.status
    answer = JSON.parse(await res.text()) as typeof answer
  } catch (err) {
    failure = err
  }
  if (!answer) {
    // Not from the engine. It may be gone, with or without a proxy that answers for it.
    // Or it is fine, and the browser could not read the file it was to send.
    await engine.retry()
    if (engine.isGone()) throw new EngineGone(String(failure))
    throw status > 0 ? new ApiError('', status) : failure
  }
  engine.set(false)
  if (status >= 400) throw new ApiError(answer.error ?? '', status, answer.text, answer.run)
  return answer as T
}

/** A journey of one step has no edges, and older results say null then. */
const withEdges = <G extends { edges: GraphEdge[] }>(graph: G): G => ({ ...graph, edges: graph.edges ?? [] })
export const readReport = (r: Report): Report => ({ ...r, journey: r.journey && withEdges(r.journey) })

export const importFile = (file: Blob) => call<Imported>('POST', '/import', file).then((r) => ({ ...r, graph: withEdges(r.graph) }))
export const checkTarget = (baseUrl: string, path: string, skipTlsVerify: boolean) =>
  call<TargetCheck>('POST', '/target/check', { baseUrl, path, skipTlsVerify })
export const fillBlanks = (graph: Spec['graph'], templates: Templates, curl: string) =>
  call<Filled>('POST', '/fill', { graph, templates, curl })
export const startDemo = () => call<{ baseUrl: string; log: string; curl: string }>('POST', '/demo')

export async function startRun(spec: Spec): Promise<string> {
  const { id } = await call<{ id: string }>('POST', '/experiments', spec)
  return repeatRun(id)
}
export async function repeatRun(experimentId: string): Promise<string> {
  return (await call<{ runId: string }>('POST', `/experiments/${encodeURIComponent(experimentId)}/run`)).runId
}
/** Stops a run. One that is over by now is as good as stopped. */
export const stopRun = (id: string) =>
  call<unknown>('POST', `/runs/${encodeURIComponent(id)}/kill`).catch((err: unknown) => {
    if (!isUnknown(err) && !(err instanceof ApiError && err.status === 409)) throw err
  })
/**
 * Stops a run and waits until it has come to its end. It may have accounts to delete, and
 * until then the engine starts no other one against the same server.
 */
export async function endRun(id: string): Promise<void> {
  await stopRun(id)
  await new Promise<void>((done, failed) => {
    const leave = followRun(id, {
      report: (_, final) => final && done(),
      progress: () => {},
      unknown: done,
      trouble(err) {
        leave()
        failed(err)
      },
    })
  })
}
export const getReport = (id: string) => call<Report>('GET', `/runs/${encodeURIComponent(id)}/report`).then(readReport)
export const getSharedReport = (token: string) => call<Report>('GET', `/reports/shared/${encodeURIComponent(token)}`).then(readReport)
export const getSpec = (id: string) =>
  call<StoredSpec>('GET', `/runs/${encodeURIComponent(id)}/spec`).then((s) => ({ ...s, spec: { ...s.spec, graph: withEdges(s.spec.graph) } }))
export const listRuns = (limit: number) => call<{ runs: RunSummary[] }>('GET', `/runs?limit=${limit}`).then((r) => r.runs)
export const shareRun = (id: string) => call<{ token: string }>('POST', `/runs/${encodeURIComponent(id)}/share`).then((r) => r.token)
export const reportFileUrl = (id: string) => `/api/runs/${encodeURIComponent(id)}/report.html`

const LOOK_AGAIN_MS = 2000

interface Watcher {
  /** final: nothing more will come. */
  report: (r: Report, final: boolean) => void
  progress: (p: Progress) => void
  unknown: () => void
  /** The engine did not say, and is asked again soon. */
  trouble: (err: unknown) => void
}

/**
 * Follows a run until its result is there: the report first, then what is going on, then
 * the report again. When the connection breaks it keeps asking, because a run goes on
 * without anybody watching, and an engine that was started again knows how it ended.
 * Returns the function that stops following.
 */
export function followRun(id: string, on: Watcher): () => void {
  let left = false
  let stop = () => {}

  async function look() {
    try {
      const report = await getReport(id)
      if (left) return
      const final = !isGoing({ ...report.run, going: report.going })
      on.report(report, final)
      if (!final) listen()
    } catch (err) {
      if (left) return
      if (isUnknown(err)) return on.unknown()
      on.trouble(err)
      later()
    }
  }
  function later() {
    const timer = setTimeout(() => void look(), LOOK_AGAIN_MS)
    stop = () => clearTimeout(timer)
  }
  function listen() {
    const source = new EventSource(`/api/runs/${encodeURIComponent(id)}/stream`)
    stop = () => source.close()
    source.onmessage = (e) => {
      engine.set(false)
      const p = JSON.parse(e.data as string) as Progress
      on.progress(p)
      if (!p.final) return
      source.close()
      void look()
    }
    source.onerror = () => {
      // The browser tries again by itself unless it was told no: then the engine is
      // another one, which knows about finished runs only.
      if (source.readyState !== EventSource.CLOSED) void engine.retry()
      else later()
    }
  }

  void look()
  return () => {
    left = true
    stop()
  }
}

/** Whether a run has ended or was stopped. */
export const isOver = (s: RunStatus) => s === 'completed' || s === 'killed' || s === 'failed'
/** Whether there is still something to come: a run that was stopped may have accounts to delete. */
export const isGoing = (r: Pick<RunSummary, 'status' | 'going'>) => r.going || !isOver(r.status)
export const anyGoing = (runs: RunSummary[]) => runs.some(isGoing)
