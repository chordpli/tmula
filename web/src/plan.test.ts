import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Imported, Template } from './api'
import { changed, editStep, filled, firstRead, gapIn, hasLogin, holes, hostOf, isBlank, keep, leaveOut, MAX_RPS, minutesOf, missing, newsOf, peopleAt, planFrom, planOf, pushes, putBack, rateOf, restore, sameServer, stepsOf, toSpec, type Plan } from './plan'

const template = (method: string, path: string, more: Partial<Template> = {}): Template => ({ id: path, protocol: 'rest', method, path, ...more })

const read: Imported = {
  graph: {
    nodes: [
      { id: 'visit' },
      { id: 'browse', apiTemplateId: 't1', label: 'GET /browse' },
      { id: 'item', apiTemplateId: 't2', label: 'GET /items/{id}' },
      { id: 'pay', apiTemplateId: 't3', label: 'POST /pay' },
      { id: 'exit' },
    ],
    edges: [
      { from: 'visit', to: 'browse', weight: 0.8 },
      { from: 'visit', to: 'item', weight: 0.2 },
      { from: 'browse', to: 'item', weight: 1 },
      { from: 'item', to: 'pay', weight: 0.5 },
      { from: 'item', to: 'exit', weight: 0.5 },
      { from: 'pay', to: 'exit', weight: 1 },
    ],
  },
  templates: { t1: template('GET', '/browse'), t2: template('GET', '/items/7', { seen: { '/items/7': 3, '/items/8': 1 } }), t3: template('POST', '/pay') },
  start: 'visit',
  maxSteps: 20,
  probe: { peakRps: 120, busiestRps: 12, visitSeconds: 90 },
  stats: { requests: 900, skipped: 10, sessions: 300, clients: 250, droppedEndpoints: 0 },
}
const plan = planFrom(read, 'access.log')

describe('a plan', () => {
  it('becomes the smallest spec the engine can run', () => {
    const spec = toSpec({ ...plan, target: 'http://localhost:3000' })
    expect(JSON.parse(JSON.stringify(spec))).toEqual({
      experiment: { name: 'access.log' },
      targetEnv: { baseUrl: 'http://localhost:3000' },
      graph: read.graph,
      templates: read.templates,
      start: 'visit',
      maxSteps: 20,
      probe: { peakRps: 120, busiestRps: 12, visitSeconds: 90 },
      skip: [],
    })
  })

  it('never fills in the address of the log: that host is the live one', () => {
    expect(plan.target).toBe('')
    expect(planFrom({ ...read, baseUrl: 'https://api.example.com' }, 'openapi.yaml').target).toBe('https://api.example.com')
  })

  it('comes back from a stored run, with what has to be pasted again', () => {
    const spec = toSpec({ ...plan, target: 'http://localhost:3000', skip: ['pay'], trust: true })
    const again = planOf({ spec, withheld: ['Authorization'] }, plan.name, 'run-1')
    expect(again).toMatchObject({ skip: ['pay'], trust: true, rps: 120, withheld: ['Authorization'], runId: 'run-1' })
    expect(toSpec(again)).toEqual(spec)
  })

  it('takes over from the engine what stays out, and what is a login', () => {
    expect(planFrom({ ...read, skip: ['pay'], secrets: ['Cookie'] }, 'x.har')).toMatchObject({ skip: ['pay'], deletes: ['pay'], secrets: ['Cookie'] })
    const open = { ...read, skip: ['pay', 'item'], templates: { ...read.templates, t2: template('GET', '/items/{itemId}') } }
    const p = planFrom(open, 'x.yaml')
    expect(p).toMatchObject({ skip: ['pay', 'item'], deletes: ['pay'] }) // the item only lacks its ID
    expect(filled(p, { filled: ['item', 'pay'], completed: ['item'], missing: [], templates: open.templates }).skip).toEqual(['pay'])
  })

  it('is not what a run was started with any more, once it was changed', () => {
    const started = { ...plan, runId: 'run-1' }
    expect(changed(started, (p) => ({ ...p, rps: 7 })).runId).toBeUndefined()
    expect(changed(started, (p) => ({ ...p, runId: 'run-2' })).runId).toBe('run-2')
    expect(changed({ ...plan, held: 'exp-1' }, (p) => ({ ...p, rps: 7 })).held).toBeUndefined()
  })

  it('asks its own question, whatever load a run from the terminal had', () => {
    const spec = { ...toSpec(plan), workload: { kind: 'soak' }, segments: [{}], userCount: 500, workers: ['http://a:1'], aggregateWorkers: true }
    const again = JSON.parse(JSON.stringify(toSpec({ ...planOf({ spec }, 'x', 'run-1'), rps: 40 })))
    expect(again).toEqual(JSON.parse(JSON.stringify(toSpec({ ...plan, name: 'x', rps: 40 }))))
  })
})

describe('what was not stored', () => {
  const stored = (withheld: string[], card = '***') =>
    planOf({ spec: { ...toSpec(plan), templates: { ...read.templates, t3: template('POST', '/pay', { payloadTemplate: `{"card":"${card}","total":7}` }) } }, withheld }, 'x', 'run-1')
  const login = { filled: ['pay'], missing: [], auth: ['Cookie'], templates: { ...read.templates, t3: template('POST', '/pay', { payloadTemplate: '{"card":"4242"}' }) } }

  it('is missing until somebody gives it again', () => {
    const p = stored(['Cookie', 'card'])
    expect(missing(p)).toEqual(['Cookie', 'card'])
    expect(missing(filled(p, login))).toEqual([])
    expect(missing(filled(p, { ...login, templates: p.templates }))).toEqual(['card']) // only a login was pasted
    expect(missing(editStep(p, 'pay', { payloadTemplate: '{"card":"4242"}' }))).toEqual(['Cookie'])
    expect(missing(leaveOut(p, ['pay']))).toEqual(['Cookie']) // the step with the card sends nothing
  })

  it('may be in an address as well', () => {
    const p = planOf({ spec: { ...toSpec(plan), templates: { ...read.templates, t1: template('GET', '/browse?key=***') } }, withheld: ['key'] }, 'x', 'run-1')
    expect(missing(p)).toEqual(['key'])
    expect(missing(editStep(p, 'browse', { path: '/browse?key=1' }))).toEqual([])
  })

  it('does not count a body that was dropped: its step says that it has none', () => {
    expect(missing(stored(['body'], '4242'))).toEqual([])
  })

  const having = (payloadTemplate: string, withheld: string[], more: Partial<Template> = {}) =>
    planOf({ spec: { ...toSpec(plan), templates: { ...read.templates, t3: template('POST', '/pay', { payloadTemplate, ...more }) } }, withheld }, 'x', 'run-1')
  it.each([
    ['JSON with spaces in it', '{\n  "card" : "***"\n}', ['card'], ['card']],
    ['a field called body', '{"body":"***"}', ['body'], ['body']],
    ['one of a list', '{"tags":["a","***"]}', ['tags'], ['tags']],
    ['a form', 'user%5Bpin%5D=***&to=/a?b=1', ['user[pin]'], ['user[pin]']],
    ['a name that is written in another way', '{"\\uc554\\ud638":"***"}', ['암호'], ['POST /pay']],
    ['a name that is also in another field', '{"card":"4242","about card":"***"}', ['about card'], ['about card']],
  ])('finds it in %s', (_, body, withheld, names) => {
    expect(holes(having(body, withheld))).toEqual(names)
  })

  it('finds a part of an address that has no name', () => {
    const p = having('{}', ['/verify/***'], { path: '/verify/***', seen: { '/verify/***': 3 } })
    expect(missing(p)).toEqual(['/verify/***'])
    expect(missing(editStep(p, 'pay', { path: '/verify/Zx81' }))).toEqual([])
  })

  it('leaves three stars alone that somebody typed', () => {
    expect(holes(editStep(plan, 'pay', { payloadTemplate: '{"note":"***"}' }))).toEqual([])
  })

  it('is not missing as long as the engine holds it', () => {
    const p = { ...stored(['Cookie', 'card']), held: 'exp-1' }
    expect([missing(p), holes(p), hasLogin(p)]).toEqual([[], [], true])
  })
})

describe('a reload', () => {
  afterEach(() => vi.unstubAllGlobals())
  function tab() {
    const kept = new Map<string, string>()
    vi.stubGlobal('sessionStorage', { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => kept.set(k, v), removeItem: (k: string) => kept.delete(k) })
  }

  it('brings back the plan without what was pasted, and knows what is gone', () => {
    tab()
    const p = filled({ ...plan, target: 'http://localhost:3000', runId: 'run-1' }, { filled: ['pay'], missing: [], auth: ['Cookie'], templates: { t3: template('POST', '/pay', { headers: { Cookie: 'sid=1' } }) } })
    keep(p)
    const back = restore()!
    expect(JSON.stringify(back)).not.toContain('sid=1')
    expect(back).toMatchObject({ target: 'http://localhost:3000', templates: read.templates, auth: [], withheld: ['Cookie'] })
    expect(back.runId).toBeUndefined() // the run did send the login
    expect(missing(back)).toEqual(['Cookie'])
  })

  it('tells that something typed is gone, until it is there again', () => {
    tab()
    const kept = (p: Plan) => {
      keep(p)
      return restore()!
    }
    expect(kept(plan).forgot).toBeUndefined()
    const back = kept(editStep(plan, 'pay', { payloadTemplate: '{"total":7}' }))
    expect(back).toMatchObject({ forgot: true, templates: read.templates })
    expect(kept(back).forgot).toBe(true) // it is still gone after the next reload
    expect(editStep(back, 'pay', { payloadTemplate: '{"total":7}' }).forgot).toBeUndefined()
  })

  it('brings nothing back of a recording with a login in it', () => {
    tab()
    keep(plan)
    keep({ ...plan, secrets: ['Cookie'] })
    expect(restore()).toBeNull()
  })
})

describe('steps', () => {
  it('knows which of them have nothing to send yet', () => {
    expect(stepsOf(plan).filter((s) => isBlank(s.template)).map((s) => s.id)).toEqual(['pay'])
    const filled = editStep(plan, 'pay', { payloadTemplate: '{"sku":1}' })
    expect(stepsOf(filled).some((s) => isBlank(s.template))).toBe(false)
    expect(plan.templates.t3.payloadTemplate).toBeUndefined() // the old plan stays as it was
  })

  it('uses a typed address instead of those from the log', () => {
    expect(editStep(plan, 'item', { path: '/items/1' }).templates.t2).toEqual(template('GET', '/items/1', { id: '/items/7' }))
    expect(editStep(plan, 'item', { payloadTemplate: '' }).templates.t2.seen).toBeDefined()
  })

  it('takes the pasted address only where that is what has to be corrected', () => {
    const answer = { filled: ['item'], templates: plan.templates, missing: [], kept: { item: '/items/9' } }
    expect(filled(plan, answer).templates.t2).toEqual(plan.templates.t2)
    expect(filled({ ...plan, correcting: 'pay' }, answer).templates.t2).toEqual(plan.templates.t2)
    expect(filled({ ...plan, correcting: 'item' }, answer).templates.t2).toEqual(template('GET', '/items/9', { id: '/items/7' }))
  })

  it('can be left out and put back', () => {
    const without = leaveOut(leaveOut(plan, ['pay']), ['pay', 'item'])
    expect(without.skip).toEqual(['pay', 'item'])
    expect(stepsOf(without).map((s) => s.id)).toEqual(['browse'])
    expect(putBack(without, 'item').skip).toEqual(['pay'])
  })
})

describe('checking the target', () => {
  it('asks for the page most visitors see first', () => {
    expect(firstRead(plan)).toBe('/browse')
    expect(firstRead(leaveOut(plan, ['browse']))).toBe('/items/7')
  })

  it('never sends a write or an address that needs a value from before', () => {
    expect(firstRead(leaveOut(plan, ['browse', 'item']))).toBe('/')
    expect(firstRead(editStep(leaveOut(plan, ['browse']), 'item', { path: '/items/{{.id}}' }))).toBe('/')
    expect(firstRead(editStep(leaveOut(plan, ['browse']), 'item', { path: '/items/{itemId}' }))).toBe('/')
  })

  it('knows a gap in an address from a value that an earlier step gives', () => {
    expect(['/items/{itemId}', '/items/{{.id}}', '/items/{{.id}}/{part}', '/items/7'].map((path) => gapIn(template('GET', path)))).toEqual(['{itemId}', undefined, '{part}', undefined])
  })

  it('tells a wrong service from a login and from a dead server', () => {
    const c = { url: 'http://localhost:1', local: true }
    expect([200, 302, 404, 401, 403, 500].map((status) => newsOf({ ...c, ok: true, status }))).toEqual(['fine', 'fine', 'missing', 'login', 'login', 'error'])
    expect(newsOf({ ...c, ok: false, problem: 'refused' })).toBe('silent')
  })

  it('names the host of what was typed', () => {
    expect(hostOf('localhost:3000/shop')).toBe('localhost:3000')
    expect(hostOf('https://shop.example.com/x')).toBe('shop.example.com')
    expect(hostOf('not an address')).toBe('not an address')
  })

  it.each([
    ['http://localhost:8080', 'http://127.0.0.1:8080/', true],
    ['http://[::1]:8080', 'http://0.0.0.0:8080', true],
    ['http://shop.test', 'http://shop.test:80/api', true],
    ['https://shop.test', 'https://shop.test:443', true],
    ['http://shop.test', 'https://shop.test', false],
    ['http://localhost:8080', 'http://localhost:8081', false],
    ['http://a.test', 'http://b.test', false],
  ])('%s and %s: the same server is %s', (a, b, same) => {
    expect(sameServer(a, b)).toBe(same)
  })
})

describe('how hard to push', () => {
  it('speaks in multiples of the busiest minute when the log has one', () => {
    expect(pushes(plan)).toEqual([{ times: 1, rps: 12 }, { times: 3, rps: 36 }, { times: 10, rps: 120 }])
    expect(pushes({ busiestRps: 0.2 }).every((p) => p.times === undefined)).toBe(true)
  })

  it.each([
    [0.2, 50, [20, 50, 200], 50],
    [2, 50, [2, 6, 50], 50], // ten times that would tell nothing
    [19.2, 192, [19, 58, 192], 192],
    [150, 1000, [150, 450, 1000], 1000],
    [300, 1000, [300, 900, 3000], 900], // nobody sends 3,000 without having chosen it
    [2000, 1000, [2000, 6000, 20000], 2000],
  ])('has the suggestion of the engine among the choices (busiest minute %f)', (busiestRps, peakRps, choices, chosen) => {
    expect(pushes({ busiestRps }).map((p) => p.rps)).toEqual(choices)
    expect(planFrom({ ...read, probe: { busiestRps, peakRps } }, 'x').rps).toBe(chosen)
  })

  it('takes a number that somebody typed, as far as it is one', () => {
    expect(['25', ' 25 ', '0', '-3', '2.6', '1e9'].map(rateOf)).toEqual([25, 25, 1, 1, 3, MAX_RPS])
    expect(['', ' ', 'abc', '-'].map(rateOf)).toEqual([undefined, undefined, undefined, undefined])
  })

  it('says how long that takes', () => {
    expect([minutesOf(plan), minutesOf({ ...plan, crowdSeconds: 160 })]).toEqual([1, 4])
  })

  it('says how many people that is', () => {
    // 3 requests in 90 s per visit: 12 requests/s need 360 people at once.
    expect(peopleAt(plan, 12)).toBeCloseTo(360)
    expect(peopleAt({ ...plan, visitSeconds: 0 }, 12)).toBeUndefined()
    expect(peopleAt({ ...plan, stats: { ...read.stats!, oneClient: true } }, 12)).toBeUndefined()
  })
})
