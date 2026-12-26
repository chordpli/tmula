import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import type { Failure, Finding, Report, Verdict } from '../api'
import { broke, load, report, sample, step, verdict } from '../fixtures'
import { LangContext, texts } from '../text'
import { Result } from './Result'
import { resultAsText } from './resultText'

const show = (r: Report, lang: 'en' | 'ko' = 'en') =>
  renderToStaticMarkup(
    <LangContext.Provider value={lang}>
      <Result report={r} />
    </LangContext.Provider>,
  )
const plain = (html: string) => html.replace(/<[^>]+>/g, ' ').replace(/&#x27;/g, "'").replace(/\s+/g, ' ')

const failure: Failure = { count: 54, status: 503, answer: '{"error":"no free connection"}', at: '2026-12-24T01:16:40.123Z', latencyMs: 1000, url: '/pay' }

const slow: Finding = { category: 'limit', where: 'p95LatencyMs', text: { en: 'the slowest 5% took 412 ms or more', ko: '가장 느린 5%가 412ms 넘게 걸렸어요' } }

describe('a result', () => {
  it.each(['en', 'ko'] as const)('begins with the answer (%s)', (lang) => {
    const html = show(report(broke(40)), lang)
    const h1 = /<h1[^>]*>(.*?)<\/h1>/.exec(html)![1]
    expect(plain(h1).replace(/ /g, '')).toBe(broke(40).text[lang].headline.replace(/ /g, ''))
    expect(h1).toContain('<code>POST /pay</code>')
    expect(html).toContain(texts[lang].plate('broke', 'load'))
  })

  it('shows where it broke once, on the map', () => {
    const html = show(report(broke(40)))
    expect(html.split(texts.en.firstHere)).toHaveLength(2)
  })

  it('names all the steps that broke at once', () => {
    const v = broke(40)
    v.with = ['cart']
    v.text.en.headline = 'POST /pay and POST /cart break together, at 5× your busiest minute.'
    const html = show(report(v))
    const h1 = /<h1[^>]*>(.*?)<\/h1>/.exec(html)![1]
    expect(h1).toBe('<code>POST /pay</code> and <code>POST /cart</code> break together, at 5× your busiest minute.')
    expect(html).toContain(texts.en.firstTogether(1))
    expect(html).not.toContain(texts.en.firstHere)
  })

  it('accuses nobody when this computer was too busy', () => {
    const v = verdict({ outcome: 'unsure', steps: [step('browse', { state: 'failing', symptom: 'slow', cause: 'unclear' })] })
    v.text.en.steps = { browse: 'slow, but it may have been this computer' }
    const text = plain(show(report(v)))
    expect(text).toContain(texts.en.plate('unsure'))
    expect(text).toContain('Do this.')
    expect(text).toContain('it may have been this computer')
    expect(text).not.toContain(texts.en.key.broke)
  })

  it('names the load of the headline on the scale', () => {
    // The level it broke in had 48/s on average; the headline says 45.
    const html = show(report(broke(45)))
    expect(plain(html)).toMatch(/\b45\b/)
    expect(plain(html)).not.toMatch(/\b48\b/)
  })

  it('quotes the server for a request to look up', () => {
    const v = broke(40)
    v.steps[4].failures = [failure]
    const text = plain(show(report(v)))
    expect(text).toContain('54×')
    expect(text).toContain('no free connection')
    expect(text).toContain('.123')
  })

  it('does not blame the load where none was sent', () => {
    const v = verdict({ outcome: 'blocked', step: 'cart', peak: load(0), steps: [step('browse', { crowd: sample(0) }), step('cart', { state: 'blocked', before: sample(5, 5), crowd: sample(0) })] })
    const html = show(report(v))
    expect(html).toContain(texts.en.firstBlocked)
    expect(html).not.toContain(texts.en.key.broke)
  })

  it('blames no step when the server sends one page for everything', () => {
    const blockedAt = (state: 'ok' | 'blocked') => plain(show(report(verdict({ outcome: 'blocked', step: 'pay', peak: load(0), steps: [step('browse'), step('pay', { state })] }))))
    expect(blockedAt('blocked')).toContain(texts.en.firstBlocked)
    expect(blockedAt('ok')).not.toContain(texts.en.firstBlocked)
  })

  it('lists the numbers in the order of the map', () => {
    const { steps } = verdict()
    const html = show(report(verdict({ steps: [...steps].reverse() })))
    const rows = [...html.matchAll(/<th scope="row" class="mono">(.*?)<\/th>/g)].map((m) => m[1])
    expect(rows).toEqual(steps.map((s) => s.label))
  })

  it('says that a run was stopped, once', () => {
    const early = verdict({ outcome: 'stopped', text: { en: { headline: 'Stopped early.', why: 'Too early to tell.' }, ko: { headline: '', why: '' } } })
    expect(show(report(early, { status: 'killed' }))).not.toContain(texts.en.stoppedEarly)
    expect(show(report(broke(40), { status: 'killed' }))).toContain(texts.en.stoppedEarly)
  })

  it('still shows the numbers of a run without an answer', () => {
    const { verdict: _, ...rest } = report(verdict())
    const text = plain(show({ ...rest, findings: [slow] }))
    expect(text).toContain(texts.en.noVerdict)
    expect(text).toContain('5% took 412 ms or more.')
    expect(plain(show({ ...rest, findings: [] }))).toContain(texts.en.noFindings)
  })

  it('finds nothing unusual only in requests that were sent, and only when it got to the end', () => {
    const { verdict: _, ...rest } = report(verdict(), { status: 'failed', killReason: 'the login failed' })
    expect(plain(show({ ...rest, findings: [] }))).not.toContain(texts.en.noFindings)
    const none = plain(show({ ...rest, stats: { ...rest.stats, total: 0 } }))
    expect(none).toContain(texts.en.noRequests)
    expect(none).not.toMatch(/0 visits|0%/)
  })

  it('says why a run could not finish in the language of the reader, if the engine did', () => {
    const { verdict: _, ...rest } = report(verdict(), { status: 'failed', killReason: 'login: 401', killText: { en: 'the login was refused', ko: '로그인이 거절됐어요' } })
    expect(plain(show(rest, 'ko'))).toContain('로그인이 거절됐어요')
    expect(plain(show({ ...rest, run: { ...rest.run, killText: undefined } }, 'ko'))).toContain('login: 401')
  })

  it('calls the sample shop what the reader calls it', () => {
    expect(plain(show(report(verdict(), { name: texts.ko.demoName })))).toContain(texts.en.demoName)
  })

  it.each([
    ['load', texts.en.key.brokeByLoad],
    ['unclear', texts.en.key.broke + '<'],
  ] as const)('explains the red mark as far as it is known (%s)', (cause, words) => {
    const v = broke(40)
    v.steps[4].cause = cause
    expect(show(report(v))).toContain(words)
  })

  it('tells a screen reader what a mark shows', () => {
    const v = verdict({ steps: [step('browse'), step('cart', { state: 'failing', symptom: 'slow' }), step('pay', { state: 'failing', symptom: 'errors' })] })
    const html = show(report(v))
    for (const words of [texts.en.key.ok, texts.en.key.slow, texts.en.key.fail]) expect(html).toContain(`<span class="vh">${words}</span>`)
  })

  it('shows a limit next to the answer, which says nothing about it', () => {
    const bug: Finding = { category: 'fails', where: 'cart', text: { en: 'POST /cart fails about 1 in 11 times, even alone', ko: '' } }
    const text = plain(show({ ...report(verdict()), findings: [bug, slow], notes: [{ en: 'A token may have expired.', ko: '' }] }))
    expect(text).toContain('5% took 412 ms or more.')
    expect(text).toContain('A token may have expired.')
    expect(text).not.toContain(bug.text!.en)
  })
})

describe('a result as text', () => {
  it('names what the answer leaves out, and nothing twice', () => {
    const v: Verdict = broke(40)
    const lines = resultAsText(report(v), v, 'en', texts.en).split('\n')
    expect(lines[0]).toBe(v.text.en.headline)
    expect(lines).toContain('- POST /cart: fails about 1 in 11 times')
    expect(lines.filter((l) => l.includes('/pay'))).toHaveLength(1)
    v.text.en.why = 'Separately, POST /cart has a bug.'
    expect(resultAsText(report(v), v, 'en', texts.en)).not.toContain('- POST /cart')
  })

  it('says what was left out, and which limit was passed', () => {
    const r = { ...report(verdict()), findings: [slow], notes: [{ en: '1 of 5 steps was left out: POST /pay.', ko: '5단계 중 1단계를 빼고 돌렸어요: POST /pay.' }] }
    const lines = resultAsText(r, r.verdict, 'ko', texts.ko).split('\n')
    expect(lines.slice(2, 4)).toEqual(['가장 느린 5%가 412ms 넘게 걸렸어요.', '5단계 중 1단계를 빼고 돌렸어요: POST /pay.'])
  })
})
