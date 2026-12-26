// What the user is about to run: the journey that was read, and what they decided
// about it. Pure functions around one object, so the screens hold no logic.

import type { Filled, Imported, ImportStats, Spec, StoredSpec, TargetCheck, Template, Templates } from './api'
import type { Journey } from './rail/layout'

export interface Plan {
  /** What the run is called in the list: the name of the file, most of the time. */
  name: string
  graph: Spec['graph']
  start: string
  maxSteps?: number
  templates: Templates
  /** The templates as they were read, before anything was pasted or typed. */
  learned: Templates
  stats?: ImportStats
  /** The sites in the file, if there are several. The journey is on the first one. */
  sites?: Imported['sites']
  /** Set when only the end of a large file was sent. */
  tailMb?: number
  busiestRps?: number
  visitSeconds?: number

  target: string
  trust: boolean
  rps: number
  skip: string[]
  /** Those of the steps that the engine left out because they delete something. */
  deletes?: string[]
  /** Send the load although a step fails for everybody. */
  keepGoing?: boolean
  crowdSeconds?: number
  replaySeconds?: number

  /** Requests in the box that were not read yet. */
  pasted?: string
  /** The step that the box is there to correct: it takes the pasted address, whatever it asked for before. */
  correcting?: string
  /** Headers that carry a login somebody pasted. */
  auth: string[]
  /** What a recording holds of somebody's login. Such a plan is never written down. */
  secrets?: string[]
  /** What was taken out before a run was stored: headers and fields that may be secrets. */
  withheld: string[]
  /** Something was typed or pasted into the steps, and a reload lost it. */
  forgot?: boolean
  /** The run this plan was last started as. */
  runId?: string
  /** Where the engine still holds this very plan, with everything that was withheld from it here. */
  held?: string
  /** The spec of the run this plan was made from, for what the console does not show. */
  base?: Spec
}

/** Changes the plan as it is by then: checks and pasted requests take a moment. */
export type Change = (change: (p: Plan) => Plan) => void

/** The plan after a change. It is not what the run was started with any more. */
export function changed(p: Plan, change: (p: Plan) => Plan): Plan {
  const next = change(p)
  return next.runId === p.runId ? { ...next, runId: undefined, held: undefined } : next
}

/** Below that, "10 times your busiest minute" says nothing; the engine agrees. */
const MIN_BUSIEST = 1
const DEFAULT_RPS = 50
export const MAX_RPS = 100_000

export function planFrom(read: Imported, name: string, tailMb?: number): Plan {
  const { busiestRps, visitSeconds, peakRps = DEFAULT_RPS } = read.probe ?? {}
  const near = (p: Push) => Math.abs(p.rps - peakRps)
  const gap = (id: string) => gapIn(read.templates[read.graph.nodes.find((n) => n.id === id)?.apiTemplateId ?? ''])
  return {
    name,
    graph: read.graph,
    start: read.start,
    maxSteps: read.maxSteps,
    templates: read.templates,
    learned: read.templates,
    stats: read.stats,
    sites: read.sites,
    tailMb,
    busiestRps,
    visitSeconds,
    target: read.baseUrl ?? '',
    trust: false,
    rps: pushes({ busiestRps }).reduce((a, b) => (near(b) < near(a) ? b : a)).rps,
    skip: read.skip ?? [],
    deletes: read.skip?.filter((id) => !gap(id)), // the others lack a part of their address
    auth: [],
    secrets: read.secrets,
    withheld: [],
  }
}

/** The plan behind an earlier run, to change something and run it again. */
export function planOf({ spec, withheld }: StoredSpec, name: string, runId: string): Plan {
  const p = spec.probe ?? {}
  return {
    name,
    graph: spec.graph,
    start: spec.start,
    maxSteps: spec.maxSteps,
    templates: spec.templates,
    learned: spec.templates,
    busiestRps: p.busiestRps,
    visitSeconds: p.visitSeconds,
    target: spec.targetEnv.baseUrl,
    trust: spec.targetEnv.skipTlsVerify ?? false,
    rps: p.peakRps ?? DEFAULT_RPS,
    skip: spec.skip ?? [],
    keepGoing: p.keepGoing,
    auth: [],
    withheld: withheld ?? [],
    runId,
    base: spec,
  }
}

export function toSpec(p: Plan): Spec {
  return {
    ...p.base,
    // The load follows from the probe. What a run from the terminal said about it would win.
    workload: undefined,
    segments: undefined,
    userCount: undefined,
    workers: undefined,
    aggregateWorkers: undefined,
    experiment: { name: p.name },
    targetEnv: { baseUrl: p.target, skipTlsVerify: p.trust || undefined },
    graph: p.graph,
    templates: p.templates,
    start: p.start,
    maxSteps: p.maxSteps,
    probe: {
      ...p.base?.probe,
      peakRps: p.rps,
      busiestRps: p.busiestRps || undefined,
      visitSeconds: p.visitSeconds || undefined,
      keepGoing: p.keepGoing || undefined,
      crowdSeconds: p.crowdSeconds ?? p.base?.probe?.crowdSeconds,
      replaySeconds: p.replaySeconds ?? p.base?.probe?.replaySeconds,
    },
    skip: p.skip,
  }
}

export const journeyOf = (p: Plan): Journey => ({ start: p.start, nodes: p.graph.nodes, edges: p.graph.edges })

// --- steps ------------------------------------------------------------------

export interface PlanStep {
  id: string
  label: string
  template: Template
}

/** The steps that send something and were not left out. */
export function stepsOf(p: Plan): PlanStep[] {
  return p.graph.nodes.flatMap((n) => {
    const template = n.apiTemplateId ? p.templates[n.apiTemplateId] : undefined
    return template && !p.skip.includes(n.id) ? [{ id: n.id, label: n.label || n.id, template }] : []
  })
}

const SENDS_BODY = new Set(['POST', 'PUT', 'PATCH'])
const READS = new Set(['GET', 'HEAD', 'OPTIONS'])

/** A log does not record bodies, and most servers refuse an empty one. */
export const isBlank = (t: Template) => SENDS_BODY.has(t.method.toUpperCase()) && !t.payloadTemplate
export const isWrite = (t: Template) => !READS.has(t.method.toUpperCase())
/** What a description leaves open in an address: "{itemId}" in "/items/{itemId}". */
export const gapIn = (t?: Template) => /(?<!\{)\{[^{}]+\}/.exec(t?.path ?? '')?.[0]

export function editStep(p: Plan, id: string, change: Partial<Pick<Template, 'path' | 'payloadTemplate'>>): Plan {
  const key = p.graph.nodes.find((n) => n.id === id)?.apiTemplateId
  if (!key) return p
  const t = { ...p.templates[key], ...change }
  // The addresses from the log would win over the one that was just typed.
  if (change.path !== undefined && change.path !== p.templates[key].path) delete t.seen
  return { ...p, forgot: undefined, templates: { ...p.templates, [key]: t } }
}

/** The plan with what the engine made of the pasted requests. */
export function filled(p: Plan, { templates, auth = [], completed = [], kept = {} }: Filled): Plan {
  const next = { ...p, pasted: undefined, forgot: undefined, templates, auth: [...new Set([...p.auth, ...auth])], skip: p.skip.filter((id) => !completed.includes(id)) }
  const path = p.correcting && kept[p.correcting]
  return path ? editStep(next, p.correcting!, { path }) : next
}

/** What the engine writes in the place of a secret before it stores a run. */
const HIDDEN = '***'

/** The address and the body of a step, as far as something is hidden in them. */
const hiding = ({ path, seen = {}, payloadTemplate = '' }: Template) =>
  [path, payloadTemplate, ...Object.keys(seen)].filter((text) => text.includes(HIDDEN))

/** Whether that is the value of the field with this name. An address stands for a part of it that has no name. */
function hides(text: string, name: string): boolean {
  const field = new RegExp(`"${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}"\\s*:[^:]*"\\*{3}"`)
  const form = text.startsWith('/') ? text.slice(text.indexOf('?') + 1) : text
  return text === name || field.test(text) || new URLSearchParams(form.replace(/;/g, '&')).getAll(name).includes(HIDDEN)
}

/**
 * What the steps would send as ***, by its name, or by the step if it has none. Nobody wants
 * that: the server would refuse it, or take it for a value.
 */
export function holes(p: Plan): string[] {
  if (p.withheld.length === 0 || p.held) return [] // then somebody means it, or the engine knows better
  const names = stepsOf(p).flatMap(({ label, template }) =>
    hiding(template).flatMap((text) => {
      const known = p.withheld.filter((name) => hides(text, name))
      return known.length > 0 ? known : [label]
    }),
  )
  return [...new Set(names)]
}

/**
 * What was withheld and nobody has given again: the holes, and the headers, which are taken
 * out as a whole, until somebody pastes a login.
 */
export function missing(p: Plan): string[] {
  if (p.held) return []
  const texts = Object.values(p.learned).flatMap(hiding)
  // A body that nobody could read was dropped, and its step says that it has none.
  const headers = p.withheld.filter((name) => name !== 'body' && !texts.some((text) => hides(text, name)))
  return [...new Set([...(p.auth.length > 0 ? [] : headers), ...holes(p)])]
}

/** Whether the visitors bring a login. */
export const hasLogin = (p: Plan) => p.auth.length > 0 || Boolean(p.secrets?.length) || (p.held !== undefined && p.withheld.length > 0)

/** What the server writes in the place of an e-mail address or a phone number in a log. */
const NOBODY = ['someone@example.com', '010-0000-0000']

/** The made-up people this journey asks for. A test must not ask for real ones. */
export function madeUp(p: Plan): string[] {
  const addresses = Object.values(p.learned).flatMap((t) => [t.path, ...Object.keys(t.seen ?? {})])
  return p.stats ? NOBODY.filter((one) => addresses.some((a) => a.includes(one))) : []
}

export function leaveOut(p: Plan, ids: string[]): Plan {
  return { ...p, skip: [...new Set([...p.skip, ...ids])] }
}
export const putBack = (p: Plan, id: string): Plan => ({ ...p, skip: p.skip.filter((x) => x !== id) })

/** A request that shows whether the target is the right one and changes nothing. */
export function firstRead(p: Plan): string {
  const left = (id: string) =>
    p.graph.edges.filter((e) => e.from === id && e.to !== id).sort((a, b) => b.weight - a.weight).map((e) => e.to)
  const seen = new Set<string>()
  for (let at: string | undefined = p.start; at !== undefined && !seen.has(at); at = left(at).find((id) => !seen.has(id))) {
    seen.add(at)
    const step = stepsOf(p).find((s) => s.id === at)
    if (!step) continue
    // Addresses with a value from another step, or without one, cannot be asked for.
    return step.template.method.toUpperCase() === 'GET' && !step.template.path.includes('{') ? step.template.path : '/'
  }
  return '/'
}

// --- how hard to push -------------------------------------------------------

export interface Push {
  rps: number
  /** In multiples of the busiest minute of the log; missing when that is unknown. */
  times?: number
}

export function pushes({ busiestRps: busiest = 0 }: Pick<Plan, 'busiestRps'>): Push[] {
  if (busiest < MIN_BUSIEST) return [20, 50, 200].map((rps) => ({ rps }))
  // The engine suggests ten times the busiest minute too, but not so little that it tells
  // nothing, nor more than anybody should send without having chosen it.
  const most = Math.min(Math.max(10 * busiest, 50), 1000)
  return [busiest, 3 * busiest, most > 4 * busiest ? most : 10 * busiest].map((rps) => ({ rps: Math.max(1, Math.round(rps)), times: Math.round(rps / busiest) }))
}

/** How long the load climbs, and how long the engine lets it when nobody says. */
export const climbOf = (p: Plan) => p.crowdSeconds ?? p.base?.probe?.crowdSeconds ?? 40
/** One visitor at a time comes first, and at the top the load stays for half the time of the climb. */
export const minutesOf = (p: Plan) => Math.max(1, Math.round((15 + climbOf(p) * 1.5) / 60))

/** What somebody typed as requests/s; undefined as long as it is no number. */
export function rateOf(typed: string): number | undefined {
  const n = Math.round(Number(typed))
  return typed.trim() && Number.isFinite(n) ? Math.min(MAX_RPS, Math.max(1, n)) : undefined
}

/** Little's law: how many people are on the site at once when that many requests come in. */
export function peopleAt(p: Plan, rps: number): number | undefined {
  const { stats, visitSeconds } = p
  if (!stats || !visitSeconds || stats.oneClient || !stats.requests) return undefined
  const n = (rps * visitSeconds * stats.sessions) / stats.requests
  return n >= 1 ? n : undefined
}

// --- the target -------------------------------------------------------------

export type TargetNews = 'fine' | 'missing' | 'login' | 'error' | 'silent'

export function newsOf(c: TargetCheck): TargetNews {
  if (!c.ok) return 'silent'
  const status = c.status ?? 0
  if (status === 404) return 'missing'
  if (status === 401 || status === 403) return 'login'
  return status >= 500 ? 'error' : 'fine'
}

export function hostOf(url: string): string {
  try {
    return new URL(url.includes('://') ? url : `http://${url}`).host || url
  } catch {
    return url
  }
}

/** Whether two addresses lead to the same server. This computer has several names. */
export const sameServer = (a: string, b: string) => serverOf(a) === serverOf(b)

function serverOf(url: string): string {
  try {
    const { protocol, hostname, port } = new URL(url)
    const name = /^(localhost|127\.[\d.]+|0\.0\.0\.0|\[::1?\])$/.test(hostname) ? 'localhost' : hostname
    return `${name}:${port || (protocol === 'https:' ? 443 : 80)}`
  } catch {
    return url
  }
}

// --- a reload keeps the plan -------------------------------------------------

const KEY = 'tmula.plan'

/**
 * Keeps the plan for this tab, without anything that was pasted: that may be a login. It
 * is then no longer what its run was started with. A recording with a login in it is not
 * kept at all.
 */
export function keep(p: Plan) {
  try {
    if (p.secrets?.length) return sessionStorage.removeItem(KEY)
    const forgot = p.forgot || p.templates !== p.learned || undefined
    sessionStorage.setItem(KEY, JSON.stringify({ ...p, templates: undefined, pasted: undefined, auth: [], withheld: [...p.withheld, ...p.auth], forgot, runId: undefined, held: undefined }))
  } catch {
    // storage is off or full; a reload then starts over
  }
}

export function restore(): Plan | null {
  try {
    const p = JSON.parse(sessionStorage.getItem(KEY) ?? 'null') as Plan | null
    return p && { ...p, templates: p.learned }
  } catch {
    return null
  }
}
