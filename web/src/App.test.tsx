// Clicks through the console as a person does, in front of answers that a real engine gave.

import { at, button, choose, click, copied, field, fill, goBack, hasFocus, newTab, open, press, see, wait, words } from './testing/browser'
import { act } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Report, StoredSpec } from './api'
import { Answer, real, startEngine, Stream } from './testing/engine'
import { texts } from './text'

const t = texts.en
const { broke, leftOut, blocked } = real
const RUN = broke.run.id
const HELD = `POST /experiments/${real.spec.experimentId}/run`
const NEW = 'POST /experiments/exp-new/run'
const REVIEW = '/?step=review'

let engine: ReturnType<typeof startEngine>
beforeEach(() => {
  newTab()
  engine = startEngine()
  engine.says[HELD] = { runId: 'run-again' }
  engine.says[NEW] = { runId: 'run-new' }
})

/** The engine has a run, and what it sent. */
function has(report: Report, spec: StoredSpec = real.spec) {
  engine.says[`GET /runs/${report.run.id}/report`] = report
  engine.says[`GET /runs/${report.run.id}/spec`] = spec
}
const started = () => engine.times(HELD) + engine.times(NEW)
const sent = () => engine.asked.filter((a) => a.what === 'POST /experiments').map((a) => a.body)
const result = (report: Report) => report.verdict!.text.en.headline
const log = () => new File(['10.0.0.1 - - …'], 'shop.log')

/** From the first screen to a plan that is ready to start. */
async function review() {
  await open('/')
  await choose(field(t.drop), log())
  await see('Your visitors take 4 steps')
  await fill(field(t.where), '127.0.0.1:18521')
  await see('It answers: GET /browse gave 200')
}

describe('from a log to the answer', () => {
  it('reads, asks for the address, shows what is going on and says what broke', async () => {
    await review()
    expect(words()).toContain(t.nothingSent)
    engine.says[NEW] = { runId: RUN }
    engine.says[`GET /runs/${RUN}/report`] = real.running
    await click(button(t.go))
    expect(at()).toBe(`/?run=${RUN}`)
    expect(sent()).toMatchObject([{ experiment: { name: 'shop.log' }, targetEnv: { baseUrl: real.check.url }, start: 'get_browse' }])

    const [alone, crowd, done] = real.stream
    const [connection] = Stream.all
    await act(async () => connection.send(alone))
    await see(t.phaseTitle('alone'))
    await act(async () => connection.send(crowd))
    const { rps, people } = crowd.live!.load
    await see(t.liveNow(rps) + t.livePeople(people!))
    expect(words()).not.toContain(t.key.unknown) // the way out is no step that waits for its answer
    has(broke)
    await act(async () => connection.send(done))
    await see(result(broke))
    expect(connection.readyState).toBe(Stream.CLOSED)
    expect(document.title).toBe(`${result(broke)} · tmula`)
  })

  it('counts down to the end of the load, also when trouble makes that later', async () => {
    engine.says[`GET /runs/${RUN}/report`] = real.running
    await open(`/?run=${RUN}`)
    await see(t.phaseTitle('alone'))
    const [, crowd] = real.stream
    const until = (planned: number) => act(async () => Stream.all[0].send({ ...crowd, live: { ...crowd.live!, phase: 'hold', elapsed: 1, planned } }))
    await until(3)
    await see(t.secondsLeft(2))
    await until(13)
    await see(t.secondsLeft(12))
  })

  it('takes the step that a request belongs to from what was pasted', async () => {
    await review()
    await fill(field(t.curlLabel), "curl 'http://127.0.0.1:18521/pay' -H 'Cookie: sid=9f3a' …", 'insertFromPaste')
    await see(t.filled('POST /cart, POST /pay'))
    await see(t.filledLogin('Cookie'))
    expect(field(t.curlLabel).value).toBe('')
    await click(button(t.go))
    expect(sent()[0].templates).toMatchObject({ t_get_browse: { headers: { Cookie: 'sid=9f3a' } }, t_post_pay: { payloadTemplate: '{"card":"4242","total":7}' } })
  })

  it('says when it goes on asking for the addresses of the log', async () => {
    engine.says['POST /fill'] = { ...real.fill, kept: { get_items_id: '/items/9' } }
    await review()
    await fill(field(t.curlLabel), "curl 'http://127.0.0.1:18521/items/9'", 'insertFromPaste')
    await see(t.keptAddresses('GET /items/{id}'))
  })

  it('starts one run, however often the button is pressed', async () => {
    await review()
    await act(async () => [1, 2, 3].forEach(() => press(button(t.go))))
    expect(started()).toBe(1)
  })

  it('leaves out what the engine left out, and says why', async () => {
    const read = real.read as { graph: { nodes: { id: string }[] }; templates: Record<string, object> }
    const templates = { ...read.templates, t_get_items_id: { ...read.templates.t_get_items_id, path: '/items/{itemId}' }, t_post_pay: { ...read.templates.t_post_pay, path: '/account/delete' } }
    engine.says['POST /import'] = { ...read, templates, skip: ['get_items_id', 'post_pay'] }
    await open('/')
    await choose(field(t.drop), log())
    await see('Your visitors take 2 steps')
    expect(words()).toContain(t.hasGap('{itemId}'))
    expect(words()).toContain(t.deletes)
    await click(button(`${t.putBack} GET /items/{id}`))
    expect(field(t.address).value).toBe('/items/{itemId}') // open, because it needs a value first
    await click(button(`${t.leaveOut} POST /cart`))
    expect(words().split(t.deletes)).toHaveLength(2) // of what the reader leaves out, nobody has to be warned
  })

  it('says after a reload that what was typed is gone', async () => {
    await review()
    await click(button(`${t.edit} POST /cart`))
    expect(words()).toContain(t.eachOwn)
    await fill(field(t.body), '{"sku":7}')
    expect(words()).not.toContain(t.forgotten)
    await open(REVIEW)
    await see(t.forgotten)
  })

  it('has nothing to start once every step is left out', async () => {
    await review()
    for (const step of ['GET /browse', 'GET /items/{id}', 'POST /cart', 'POST /pay']) await click(button(`${t.leaveOut} ${step}`))
    expect(words()).toContain(t.goNeedsStep)
    expect(button(t.go).disabled).toBe(true)
    await click(button(`${t.putBack} GET /browse`))
    expect(button(t.go).disabled).toBe(false)
  })

  it('stays where the reader went while a file was being read', async () => {
    let answer = (_: unknown) => {}
    engine.says['POST /import'] = () => new Promise((done) => (answer = done))
    await open('/')
    await choose(field(t.drop), log())
    await click(button(t.pastRuns))
    await act(async () => answer(real.read))
    await see(t.runsTitle)
    expect(at()).toBe('/?view=runs')
  })

  it('never writes down the login that a recording holds', async () => {
    engine.says['POST /import'] = { ...real.read, secrets: ['Cookie', 'password'] }
    await open('/')
    await choose(field(t.drop), log())
    await see(t.recordedLogin('Cookie, password'))
    expect(sessionStorage.getItem('tmula.plan')).toBeNull()
    await open(REVIEW) // a reload
    await see(t.startTitle)
  })

  it('wants a number before it starts, and leaves the typed one alone', async () => {
    await review()
    await click(field(t.pushOwn))
    const rate = field(t.pushUnit)
    await fill(rate, '')
    expect(words()).toContain(t.goNeedsRate)
    await click(button(t.go))
    expect(started()).toBe(0)
    expect(hasFocus(rate)).toBe(true)
    await fill(rate, '25')
    await click(button(t.go))
    expect(sent()[0].probe.peakRps).toBe(25)
  })
})

describe('running it again', () => {
  it('sends the same again after a reload, logins and all', async () => {
    has(broke)
    await open(`/?run=${RUN}`)
    await see(result(broke))
    await act(async () => [1, 2].forEach(() => press(button(t.again_))))
    expect([engine.times(HELD), engine.times('POST /experiments')]).toEqual([1, 0])
    expect(at()).toBe('/?run=run-again')
  })

  it('asks for what was not stored before it sends anything', async () => {
    has(broke, real.specAfterRestart)
    await open(`/?run=${RUN}`)
    await see(result(broke))
    await click(button(t.again_))
    expect(at()).toBe(REVIEW)
    await see(t.withheld(['Cookie', 'card']))
    expect(started()).toBe(0)

    await fill(field(t.curlLabel), "curl 'http://127.0.0.1:18521/pay' …", 'insertFromPaste')
    await see(t.filledLogin('Cookie'))
    expect(words()).not.toContain('is never stored') // neither of the two is missing any more
    await click(button(t.go))
    expect(JSON.stringify(sent()[0])).not.toContain('***')
  })

  it('sends what the run sent, not what was changed since', async () => {
    await review()
    engine.says[NEW] = { runId: RUN }
    has(broke)
    await click(button(t.go))
    await see(result(broke))
    await click(button(t.change))
    await click(field(t.pushPlain(200)))
    await goBack()
    await see(result(broke))
    await click(button(t.again_))
    expect(engine.times(HELD)).toBe(1)
    expect(sent()).toHaveLength(1)
  })

  it('sends what is new, also when the engine has just repeated the run', async () => {
    const whole: StoredSpec = { ...JSON.parse(JSON.stringify(real.spec).replace('***', '4242')), withheld: [] }
    has(leftOut, whole)
    has({ ...leftOut, run: { ...leftOut.run, id: 'run-again' } }, whole)
    await open(`/?run=${leftOut.run.id}`)
    await see(result(leftOut))
    await click(button(t.change))
    await click(button(t.go)) // and nothing was changed
    expect([at(), engine.times(HELD), sent().length]).toEqual(['/?run=run-again', 1, 0])
    await see(result(leftOut))
    await click(button(t.pushHarder(640)))
    expect([at(), engine.times(HELD)]).toEqual(['/?run=run-new', 1])
    expect(sent()).toMatchObject([{ probe: { peakRps: 640 } }])
  })

  it('runs longer when too little was sent to tell', async () => {
    has({ ...leftOut, verdict: { ...leftOut.verdict!, outcome: 'thin' } }, { ...real.spec, withheld: [] })
    await open(`/?run=${leftOut.run.id}`)
    await see(result(leftOut))
    await click(button(t.runLonger))
    expect(sent()[0].probe).toMatchObject({ peakRps: 160, crowdSeconds: 4 * real.spec.spec.probe!.crowdSeconds! })
    expect(started()).toBe(1)
  })

  const far = 'https://shop.example.com'
  const live = (report: Report): Report => ({ ...report, run: { ...report.run, target: far } })
  const farSpec: StoredSpec = { ...real.spec, spec: { ...real.spec.spec, targetEnv: { baseUrl: far } } }
  const nothingWithheld: StoredSpec = { ...JSON.parse(JSON.stringify(farSpec).replace('***', '4242')), withheld: [] }
  it.each([
    [t.again_, live(broke), farSpec], // the engine still holds what was withheld from the console
    [t.pushHarder(640), live(leftOut), nothingWithheld],
    [t.fixIgnore, live(blocked), nothingWithheld],
  ])('asks whether customers use the server before "%s"', async (press, report, spec) => {
    engine.says['POST /target/check'] = { ...real.check, url: far, local: false }
    has(report, spec)
    await open(`/?run=${report.run.id}`)
    await see(result(report))
    await click(button(press))
    await see(t.realQuestion('shop.example.com'))
    expect(started()).toBe(0)
    expect(words()).not.toContain('is never stored')
    await click(field(t.realNo))
    await click(button(t.go))
    expect(started()).toBe(1)
    expect(JSON.stringify(sent())).not.toContain('***')
  })

  it('starts nothing with *** in the place of a value', async () => {
    has(broke)
    await open(`/?run=${RUN}`)
    await see(result(broke))
    await click(button(t.change))
    await see(t.reviewTitle(4))
    expect(words()).not.toContain('is never stored') // as long as nothing changes, the engine has it all
    await click(field(t.pushPlain(20)))
    await see(t.withheld(['Cookie', 'card']))
    await click(button(t.blanksAgain)) // the reader closes the box
    await click(button(t.go))
    expect(started()).toBe(0)
    expect(hasFocus(field(t.curlLabel))).toBe(true)
    await fill(field(t.curlLabel), "curl 'http://127.0.0.1:18521/pay' …", 'insertFromPaste')
    await click(button(t.go))
    expect(started()).toBe(1)
    expect(JSON.stringify(sent())).not.toContain('***')
  })

  it('offers to stop the run that is in the way', async () => {
    const { status } = real.busy
    const body = { ...real.busy.body, run: 'run-other' }
    const refusals = [new Answer(status, body)]
    const other = { ...real.running, going: true, run: { ...real.running.run, id: body.run, status: 'killed' as const } }
    engine.says[HELD] = () => refusals.pop() ?? { runId: 'run-again' }
    engine.says[`POST /runs/${body.run}/kill`] = {}
    engine.says[`GET /runs/${body.run}/report`] = other
    has(broke)
    await open(`/?run=${RUN}`)
    await see(result(broke))
    await click(button(t.again_))
    await see(t.stillGoing)
    expect(button(t.watchIt).attributes.href).toBe(`/?run=${body.run}`)
    await click(button(t.stopAndStart))
    await see(t.stopping)
    expect(engine.times(HELD)).toBe(1) // the other one may have accounts to delete first
    engine.says[`GET /runs/${body.run}/report`] = { ...other, going: undefined }
    await act(async () => Stream.all[0].send(real.stream[2]))
    await wait(100)
    expect(at()).toBe('/?run=run-again')
    expect(engine.asked.map((a) => a.what).filter((what) => /kill|\/run$/.test(what))).toEqual([HELD, `POST /runs/${body.run}/kill`, HELD])
  })

  it('says on the review screen that another run is going, before anything is sent', async () => {
    engine.says['GET /runs'] = { runs: [{ ...real.runs.runs[0], id: 'run-other', status: 'running', target: 'http://localhost:18521' }] }
    await review()
    await see(t.stillGoing)
    expect(words()).not.toContain(t.nothingSent)
    expect(button(t.watchIt).attributes.href).toBe('/?run=run-other')

    engine.says['POST /runs/run-other/kill'] = {}
    engine.says['GET /runs/run-other/report'] = { ...real.running, going: true, run: { ...real.running.run, status: 'killed' } }
    await click(button(t.stopAndStart))
    await see(t.stopping)
    expect(started()).toBe(0)
    engine.says['GET /runs/run-other/report'] = broke
    await act(async () => Stream.all[0].send(real.stream[2]))
    await wait(100)
    expect(started()).toBe(1)
  })

  it('lets the reader start once the other run is over by itself', async () => {
    const other = { ...real.runs.runs[0], id: 'run-other', target: 'http://localhost:18521' }
    engine.says['GET /runs'] = { runs: [{ ...other, status: 'killed', going: true }] }
    await review()
    await see(t.stillGoing)
    engine.says['GET /runs'] = { runs: [{ ...other, status: 'killed' }] }
    await wait(3100)
    expect(words()).not.toContain(t.stillGoing)
    await click(button(t.go))
    expect(started()).toBe(1)
  })

  it('opens the sample shop again, which has another address every time', async () => {
    engine.says['POST /demo'] = { baseUrl: 'http://127.0.0.1:50123', log: '…', curl: '…' }
    engine.says['POST /target/check'] = { ...real.check, url: 'http://127.0.0.1:50123' }
    has({ ...broke, run: { ...broke.run, name: texts.ko.demoName } })
    await open(`/?run=${RUN}`)
    await see(t.demoName) // in the language of the reader
    await click(button(t.again_))
    expect(sent()).toMatchObject([{ targetEnv: { baseUrl: 'http://127.0.0.1:50123' } }])
    expect(started()).toBe(1)
  })
})

describe('a step that nobody gets past', () => {
  it('asks for the values of other steps that were not stored', async () => {
    has(blocked)
    await open(`/?run=${blocked.run.id}`)
    await see(t.fixTitle('POST /cart'))
    await fill(field(t.body), '{"sku":2}')
    await click(button(t.fixGo))
    expect(started()).toBe(0)
    expect(at()).toBe(REVIEW)
    await see(t.withheld(['Cookie', 'card']))
  })

  it('goes on with the request that was typed there', async () => {
    has(blocked, JSON.parse(JSON.stringify(real.spec).replace('***', '4242')))
    await open(`/?run=${blocked.run.id}`)
    await see(t.fixTitle('POST /cart'))
    await fill(field(t.body), '{"sku":2}')
    await click(button(t.fixGo))
    expect(sent()[0].templates.t_post_cart.payloadTemplate).toBe('{"sku":2}')
  })

  it('leads to the address when that is what is wrong', async () => {
    has({ ...blocked, verdict: { ...blocked.verdict!, fix: 'address' } })
    await open(`/?run=${blocked.run.id}`)
    await see(t.fixAddress)
    await click(button(t.fixAddress))
    expect(at()).toBe('/?step=review&fix=address')
    expect(hasFocus(field(t.where))).toBe(true)
    expect(started()).toBe(0)
  })
})

describe('when something is not there', () => {
  it('waits for the engine, and finds the run again', async () => {
    engine.says[`GET /runs/${RUN}/report`] = real.running
    engine.gone = true
    await open(`/?run=${RUN}`)
    await see(t.engineGone)
    engine.gone = false
    await see(t.phaseTitle('alone'))
    expect(words()).not.toContain(t.engineGone)

    // A short break: the browser goes on by itself.
    await act(async () => Stream.all[0].break(false))
    await act(async () => Stream.all[0].send(real.stream[1]))
    await see(t.phaseTitle('crowd'))

    // The engine was started again, and knows how the run ended.
    has(broke)
    await act(async () => Stream.all[0].break(true))
    await see(result(broke))
    expect(Stream.all).toHaveLength(1)
  })

  it('waits for the answer of a run that was stopped', async () => {
    const stopped = { ...real.running, going: true, run: { ...real.running.run, status: 'killed' as const } }
    engine.says[`GET /runs/${RUN}/report`] = stopped
    await open(`/?run=${RUN}`)
    await see(t.loading)
    const [, crowd, done] = real.stream
    await act(async () => Stream.all[0].send({ ...crowd, status: 'killed', live: { ...crowd.live!, phase: 'cleanup', accounts: 12, deleted: 5 } }))
    await see(t.phaseTitle('cleanup'))
    expect(words()).toContain(t.deleted(5, 12))
    expect(button(t.stopping).disabled).toBe(true)
    has(broke)
    await act(async () => Stream.all[0].send(done))
    await see(result(broke))
  })

  it('says why a run cannot be shown, and goes on trying', async () => {
    engine.says[`GET /runs/${RUN}/report`] = new Answer(500, { error: 'the disk is full' })
    await open(`/?run=${RUN}`)
    await see(t.failed('the disk is full'))
    has(broke)
    await see(result(broke))
    expect(words()).not.toContain('the disk is full')
  })

  it('says why a run could not be stopped', async () => {
    engine.says[`GET /runs/${RUN}/report`] = real.running
    engine.says[`POST /runs/${RUN}/kill`] = new Answer(500, { error: 'the disk is full' })
    await open(`/?run=${RUN}`)
    await see(t.phaseTitle('alone'))
    await click(button(t.stop))
    await see(t.failed('the disk is full'))
    expect(button(t.stop).disabled).toBe(false)
  })

  it.each(['/', '/?view=runs'])('notices on %s that a run is over', async (screen) => {
    engine.says['GET /runs'] = { runs: [{ ...real.runs.runs[0], status: 'running', headline: undefined, outcome: undefined }] }
    await open(screen)
    await see(t.runsRunning)
    engine.says['GET /runs'] = { runs: real.runs.runs.slice(0, 1) }
    await see(real.runs.runs[0].headline!.en)
    expect(words()).not.toContain(t.runsRunning)
    const asked = engine.times('GET /runs')
    await wait(10_000)
    expect(engine.times('GET /runs')).toBe(asked) // nothing in it changes any more
  })

  it('does not take a list that did not load for an empty one', async () => {
    engine.says['GET /runs'] = new Answer(502, '<html>Bad gateway</html>')
    await open('/?view=runs')
    await see(t.runsNotLoaded)
    expect(words()).not.toContain(t.runsNone)
  })

  it.each([
    ['/?run=run-x', t.notFound],
    ['/?share=x', t.linkExpired],
    [`/?run=${RUN}&vs=run-x`, t.notFound],
  ])('says so: %s', async (address, says) => {
    has(broke)
    await open(address)
    await see(says)
  })

  it('says what went wrong when a file cannot be read', async () => {
    engine.says['POST /import'] = () => Promise.reject(new TypeError('Failed to fetch'))
    await open('/')
    await choose(field(t.drop), log())
    await see(t.unreadableFile)
  })
})

describe('results of every kind', () => {
  it.each([
    ['now', []],
    ['in older results', null],
  ])('shows a journey of one step, which has no edges, as they are %s', async (_, edges) => {
    const oneStep = { ...real.oneStep, journey: { ...real.oneStep.journey!, edges } } as Report
    const { nodes, start } = oneStep.journey!
    const template = { id: nodes[0].apiTemplateId!, protocol: 'rest', method: 'GET', path: '/browse' }
    has(oneStep, { experimentId: 'exp-1', spec: { targetEnv: { baseUrl: oneStep.run.target }, graph: oneStep.journey!, start, templates: { [template.id]: template } } } as StoredSpec)
    await open(`/?run=${oneStep.run.id}`)
    await see(result(oneStep))
    await click(button(t.change))
    await see('Your visitors take 1 step\n')
  })

  it('shows what older versions found, which has no words', async () => {
    const { verdict: _, journey: __, ...old } = { ...broke, findings: [{ category: 'breaks' as const, where: 'post_pay', text: null }] }
    has(old)
    await open(`/?run=${RUN}`)
    await see(t.noVerdict)
    expect(words()).toContain('\npost_pay\n')
  })

  it('does not take a step that was left out for one that was fixed', async () => {
    has(broke)
    has(leftOut)
    await open(`/?run=${leftOut.run.id}&vs=${RUN}`)
    await see(t.compareLeftOut('POST /pay'))
  })

  it('does not compare different servers', async () => {
    has(broke)
    has({ ...leftOut, run: { ...leftOut.run, target: 'http://127.0.0.1:18522' } })
    await open(`/?run=${leftOut.run.id}&vs=${RUN}`)
    await see(t.compareOther)
    expect(words()).toContain('http://127.0.0.1:18522')
  })

  it('copies the answer with what was left out of the run', async () => {
    has(leftOut)
    await open(`/?run=${leftOut.run.id}`)
    await see(result(leftOut))
    await click(button(t.copyText))
    expect(copied[0].split('\n')).toEqual([result(leftOut), leftOut.verdict!.text.en.why, leftOut.notes![0].en, expect.stringContaining('shop.log, ')])
    await wait(100)
    expect(words()).toContain(t.copied)
  })

  it('says so when a result cannot be drawn, instead of showing nothing', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    has({ ...broke, verdict: { ...broke.verdict!, steps: null } } as unknown as Report)
    await open(`/?run=${RUN}`)
    await see(t.crashed)
    vi.restoreAllMocks()
    await click(button(t.pastRuns))
    await see(t.runsTitle)
  })
})
