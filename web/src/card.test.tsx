import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import type { Report, Verdict } from './api'
import { Card, cardRows, type Measure } from './card'
import { broke, report, verdict } from './fixtures'
import type { Row } from './rail/layout'
import type { RailLine } from './rail/Rail'
import { texts } from './text'

/** About as wide as letters are; Korean ones take a full square. */
const measure: Measure = (text, font) => {
  const size = Number(/([\d.]+)px/.exec(font)![1])
  return [...text].reduce((sum, c) => sum + (c > '\u1100' ? size : size * 0.56), 0)
}
const draw = (v: Verdict, lang: 'en' | 'ko', more: Partial<Report> = {}) =>
  renderToStaticMarkup(<Card report={{ ...report(v), ...more }} lang={lang} t={texts[lang]} fonts={{ sans: 'sans-serif', mono: 'monospace' }} measure={measure} />)

describe('the picture of a result', () => {
  it.each(['en', 'ko'] as const)('says the whole answer (%s)', (lang) => {
    const svg = draw(broke(40), lang)
    const t = texts[lang]
    for (const words of ['POST /pay'.split(' ')[1], t.plate('broke', 'load'), t.firstHere, t.okOf(5, 5), t.okOf(40, 80), '50%', '9%', 'access.log']) {
      expect(svg).toContain(words)
    }
    // HTML inside of SVG comes out empty or not at all, depending on the browser.
    expect(svg).not.toContain('foreignObject')
  })

  it('leaves out the proof when there is nothing to prove', () => {
    const svg = draw(verdict(), 'en')
    expect(svg).toContain('Because of this and that.')
    expect(svg).not.toContain(texts.en.aloneBefore)
  })

  it('says which steps were left out, above all else that was noted', () => {
    const notes = [{ en: '1 of 5 steps was left out: POST /pay.', ko: '' }, { en: 'All visitors shared one login.', ko: '' }]
    const svg = draw(verdict(), 'en', { notes })
    expect(svg).toContain(notes[0].en)
    expect(svg).not.toContain(notes[1].en)
  })

  it('makes room for long names', () => {
    const v = broke(40)
    v.steps[4] = { ...v.steps[4], label: 'POST /organizations/{id}/subscriptions/{id}/payment-methods/default' }
    v.text.en.headline = `${v.steps[4].label} breaks first, at 5× your busiest minute.`
    const sizes = [...draw(v, 'en').matchAll(/font-size:([\d.]+)px;font-weight:700/g)].map((m) => Number(m[1]))
    expect(Math.max(...sizes)).toBeLessThan(50)
  })
})

describe('the lines of the picture', () => {
  const lines = (n: number, cut: number, bad: number[] = []): RailLine[] =>
    Array.from({ length: n }, (_, i) => ({
      row: { id: `s${i}`, label: `GET /${i}`, n: i + 1, lane: 0, reach: 1, again: 0, pass: [], opens: [], closes: [], ends: false } satisfies Row,
      mark: i === cut ? 'first' : bad.includes(i) ? 'fail' : 'ok',
    }))
  const words = (rows: ReturnType<typeof cardRows>) => rows.map((r) => r.said ?? r.row.label)

  it('stay as they are when they fit', () => {
    expect(cardRows(lines(6, 3), texts.en)).toHaveLength(6)
  })

  it('keep the break and its neighbours of a long journey', () => {
    expect(words(cardRows(lines(20, 12, [4]), texts.en))).toEqual([
      'GET /0', texts.en.foldedSome(2, 11, 1), 'GET /11', 'GET /12', 'GET /13', texts.en.folded(15, 20, 6),
    ])
  })

  it('show the step that the headline is about when nothing broke', () => {
    const some = lines(20, -1, [2, 12])
    expect(words(cardRows(some, texts.en, 's12'))).toEqual([
      'GET /0', texts.en.foldedSome(2, 11, 1), 'GET /11', 'GET /12', 'GET /13', texts.en.folded(15, 20, 6),
    ])
    expect(words(cardRows(some, texts.en, 'gone'))).toContain('GET /2') // the first with trouble
    expect(words(cardRows(lines(20, -1), texts.en))).toEqual(['GET /0', 'GET /1', texts.en.folded(3, 20, 18)])
  })

  it.each([...Array(12).keys()])('never take more than six, wherever it breaks (%i)', (cut) => {
    expect(cardRows(lines(12, cut), texts.en).length).toBeLessThanOrEqual(6)
  })
})
