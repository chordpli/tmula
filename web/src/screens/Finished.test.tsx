import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it, vi } from 'vitest'
import type { Failure, Step, Verdict } from '../api'
import { broke, journey, LABELS, load, report, sample, step, verdict } from '../fixtures'
import type { Plan } from '../plan'
import { LangContext, texts } from '../text'
import { Finished } from './Finished'

vi.stubGlobal('location', { hostname: 'localhost' })

const templates = Object.fromEntries(
  Object.entries(LABELS).map(([id, label]) => [id, { id, protocol: 'rest', method: label.split(' ')[0], path: label.split(' ')[1] }]),
)
const plan: Plan = {
  name: 'access.log', graph: journey, start: 'visit', templates, learned: templates,
  target: 'http://localhost:3000', trust: false, rps: 80, skip: [], auth: [], withheld: [], runId: 'run-1',
}

const shown = (v: Verdict, by = plan) =>
  renderToStaticMarkup(
    <LangContext.Provider value="en">
      <Finished report={report(v)} plan={by} onPlan={() => {}} />
    </LangContext.Provider>,
  )
const blockedAt = (stuck: Step, more: Partial<Verdict> = {}, by = plan) =>
  shown(verdict({ outcome: 'blocked', step: stuck.id, steps: [stuck, step('browse', { state: 'unseen' })], ...more }), by)
const refused: Partial<Step> = { state: 'blocked', cause: 'bug', before: sample(3, 3), crowd: sample(0) }
const answered = (status: number): Failure[] => [{ count: 3, status, at: '2026-12-24T01:16:08Z', latencyMs: 4 }]

describe('a run that nobody got through', () => {
  const t = texts.en

  it('offers to correct the step right there, with the advice next to it', () => {
    const html = blockedAt(step('pay', refused))
    expect(html).toContain(t.fixGo)
    expect(html).toContain('Do this.')
    expect(html).not.toContain(t.todo)
  })

  it('gives advice when it was the login, which is no step of the journey', () => {
    const html = blockedAt({ ...step('pay', refused), id: 'sign-in/login', label: 'POST /login', signIn: true })
    expect(html).toContain('Do this.')
    expect(html).not.toContain(t.fixGo)
  })

  const box = t.curlLabel
  const editor = '>' + t.address + '<'
  it.each([
    ['login', step('browse', refused), [box, t.fixGo, t.fixSkip], [editor, t.fixCurl, t.fixAddress]],
    ['request', step('browse', refused), [box, editor, t.fixCurl, t.fixGo, t.fixSkip], [t.fixAddress]],
    // On the wrong server no single step is to blame.
    ['address', step('browse', refused), [t.fixAddress], [box, editor, t.fixGo, t.fixSkip, 'GET /browse</h2>']],
    ['server', step('browse', refused), [t.fixGo, t.fixSkip], [box, editor, t.fixAddress]],
    // A login step that sends no body needs one, whatever the server calls it.
    ['login', step('pay', refused), [box, editor], []],
  ] as const)('helps with the %s, as the engine says', (fix, stuck, there, notThere) => {
    const html = blockedAt(stuck, { fix })
    for (const words of [...there, t.fixIgnore]) expect(html).toContain(words)
    for (const words of notThere) expect(html).not.toContain(words)
  })

  it('does not offer to leave out the only step there is', () => {
    const others = Object.keys(LABELS).filter((id) => id !== 'browse')
    expect(blockedAt(step('browse', refused), {}, { ...plan, skip: others })).not.toContain(t.fixSkip)
  })

  it.each([[401, false], [403, false], [400, true], [500, true]])('goes by the answer when an older result does not say it (%i)', (status, editable) => {
    const html = blockedAt(step('browse', { ...refused, failures: answered(status) }))
    expect(html).toContain(box)
    expect(html.includes(editor)).toBe(editable)
  })
})

describe('a step that the server refuses now and then', () => {
  const t = texts.en
  const cart = step('cart', { state: 'failing', symptom: 'errors', cause: 'bug', fix: 'request', crowd: sample(100, 30), failures: answered(422) })
  const v = verdict({ outcome: 'bug', step: 'cart', fix: 'request', steps: [step('browse'), cart] })

  it('is corrected right there, and is not called a bug', () => {
    const html = shown(v)
    for (const words of [t.plate('bug', 'bug', 'request'), t.fixTitle('POST /cart'), t.curlLabel, t.fixGo, t.fixSkip, t.again_]) expect(html).toContain(words)
    for (const words of [t.plate('bug', 'bug'), t.fixIgnore, t.todo]) expect(html).not.toContain(words) // the load was sent already
    expect(html.match(/btn--go/g)).toHaveLength(1)
  })

  it('is not mended by one more login when every visitor needs one of their own', () => {
    const html = shown({ ...v, fix: 'logins', steps: [step('browse'), { ...cart, cause: 'lasting', fix: 'logins' }] })
    for (const words of [t.plate('bug', 'lasting', 'logins'), t.todo, 'Do this.', t.fixSkip]) expect(html).toContain(words)
    for (const words of [t.curlLabel, t.fixGo, t.fixTitle('POST /cart')]) expect(html).not.toContain(words)
    expect(html.match(/btn--go/g)).toHaveLength(1)
  })

  it('is a bug when the server is at fault', () => {
    const html = shown({ ...v, fix: undefined, steps: [step('browse'), { ...cart, fix: undefined }] })
    for (const words of [t.plate('bug', 'bug'), t.todo]) expect(html).toContain(words)
    for (const words of [t.fixGo, t.curlLabel]) expect(html).not.toContain(words)
  })
})

describe('the run that would tell more', () => {
  const t = texts.en
  const undecided = (more: Partial<Step>): Verdict => {
    const v = broke(40)
    return { ...v, steps: v.steps.map((s) => (s.id === v.step ? { ...s, cause: 'unclear', triesLeft: 9, ...more } : s)) }
  }
  it.each([
    ['it held', verdict(), t.pushHarder(320)],
    ['tmula held the load back', verdict({ capped: true }), undefined],
    ['there was too little to tell', verdict({ outcome: 'thin' }), t.runLonger],
    ['nothing could be sent', verdict({ outcome: 'thin', peak: load(0) }), undefined],
    ['nobody knows whether it was the load', undecided({}), t.checkLonger],
    ['it was over by itself', undecided({ passed: 12 }), undefined],
    ['it broke', broke(40), undefined],
  ])('when %s', (_, v, words) => {
    const offered = [t.pushHarder(320), t.runLonger, t.checkLonger].filter((w) => shown(v).includes(w))
    expect(offered).toEqual(words ? [words] : [])
  })
})
