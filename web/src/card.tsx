// The result as one picture, 1200x630, to paste into a chat or a ticket: the same
// words and the same rail as on the screen. Plain SVG with every line placed here,
// because browsers do not agree on HTML inside of SVG.

import type { ReactElement } from 'react'
import { flushSync } from 'react-dom'
import { createRoot } from 'react-dom/client'
import type { Lang, Report, Sample, Verdict } from './api'
import { millis, percent, when } from './format'
import { splitLabel } from './JourneyMap'
import { layoutRail, type Row } from './rail/layout'
import { CUT_HEIGHT, isCut, isQuiet, Logo, markOf, RailPiece, railWidth, ROW_HEIGHT, type RailLine } from './rail/Rail'
import { aroundNames, culprits, flagOf, plateLook, stopsOf } from './screens/Result'
import { runName, type Text } from './text'

const WIDTH = 1200
const HEIGHT = 630
const EDGE = 48
const SAY = 500 // room for the words
const MAP_X = 580
const MAP_WIDTH = WIDTH - MAP_X - EDGE + 8
const FOOT = 564
const MAX_ROWS = 6

/** The width of a text in a font given as in CSS, e.g. "700 44px sans-serif". */
export type Measure = (text: string, font: string) => number
export interface Fonts {
  sans: string
  mono: string
}

interface Props {
  report: Report & { verdict: Verdict; journey: NonNullable<Report['journey']> }
  lang: Lang
  t: Text
  fonts: Fonts
  measure: Measure
}

export function Card({ report, lang, t, fonts, measure }: Props) {
  const { run, verdict, journey } = report
  const note = report.notes?.[0]?.[lang] // steps that were left out come first
  const text = verdict.text[lang]
  const step = verdict.steps.find((s) => s.id === verdict.step)
  const stops = stopsOf(verdict, journey, {})
  const rows = cardRows(
    layoutRail(journey).rows.map((row) => ({ row, mark: row.n === 0 ? 'entry' : markOf(stops[row.id] ?? { state: 'unseen' }) })),
    t,
    verdict.step,
  )

  const head = fitHeadline(text.headline, culprits(verdict), fonts, measure)
  let y = 116 + head.size
  const headLines = head.lines.map((words, i) => ({ words, y: y + i * head.leading }))
  y += (head.lines.length - 1) * head.leading + 34

  const plate = t.plate(verdict.outcome, step?.cause, verdict.fix)
  const look = plateLook(verdict, step)
  const plateWidth = measure(plate, `700 26px ${fonts.sans}`) + 32

  // Alone, in the crowd, alone again: the whole argument in three lines.
  const share = (s: Sample) => (s.calls === 0 ? '–' : t.okOf(s.calls - s.failed - s.slow, s.calls))
  const proof = step && (verdict.outcome === 'broke' || verdict.outcome === 'bug')
  const facts = proof
    ? [[t.aloneBefore, share(step.before)], [t.inCrowd, share(step.crowd)], [t.aloneAfter, share(step.after)]]
    : []
  const why = proof ? [] : wrap(text.why, SAY, `400 22px ${fonts.sans}`, measure).slice(0, 4)

  const railw = railWidth(rows)
  const heights = rows.map((r) => ROW_HEIGHT + (isCut(r.mark) ? CUT_HEIGHT : 0))
  const total = heights.reduce((a, b) => a + b, 0)
  const zoom = Math.min(1.42, (FOOT - 48) / total)
  const inner = MAP_WIDTH / zoom
  const flag = flagOf(verdict, t)
  let top = 0

  return (
    <svg xmlns="http://www.w3.org/2000/svg" width={WIDTH} height={HEIGHT} viewBox={`0 0 ${WIDTH} ${HEIGHT}`} style={{ fontFamily: 'var(--sans)' }}>
      <rect x={1.5} y={1.5} width={WIDTH - 3} height={HEIGHT - 3} style={{ fill: 'var(--paper)', stroke: 'var(--ink)', strokeWidth: 3 }} />
      <Logo x={EDGE} y={46} size={34} hot={rows.some((r) => isCut(r.mark))} />
      <text x={EDGE + 46} y={74} style={{ fill: 'var(--ink)', fontSize: 28, fontWeight: 700 }}>
        tmula
      </text>

      {headLines.map(({ words, y }, i) => (
        <text key={i} x={EDGE} y={y} style={{ fill: 'var(--ink)', fontSize: head.size, fontWeight: 700 }} xmlSpace="preserve">
          {words.map((w, k) => (
            <tspan key={k} style={w.mono ? { fontFamily: 'var(--mono)', fontSize: head.size * MONO_SCALE } : undefined}>
              {w.text}
            </tspan>
          ))}
        </text>
      ))}

      <rect
        x={EDGE + 1.5}
        y={y}
        width={plateWidth}
        height={44}
        style={{ fill: look === 'load' ? 'var(--ink)' : 'var(--paper)', stroke: 'var(--ink)', strokeWidth: 3, strokeDasharray: look === 'unknown' ? '9 7' : undefined }}
      />
      <text x={EDGE + 17} y={y + 31} style={{ fill: look === 'load' ? 'var(--paper)' : 'var(--ink)', fontSize: 26, fontWeight: 700 }}>
        {plate}
      </text>
      {facts.map(([name, value], i) => (
        <text key={name} x={EDGE} y={y + 82 + i * 31} style={{ fill: 'var(--ink-2)', fontSize: 21 }}>
          {name}
          <tspan x={EDGE + 190} style={{ fill: 'var(--ink)', fontWeight: 600 }}>
            {value}
          </tspan>
        </text>
      ))}
      {why.map((line, i) => (
        <text key={i} x={EDGE} y={y + 82 + i * 31} style={{ fill: 'var(--ink-2)', fontSize: 22 }}>
          {line}
        </text>
      ))}

      <g transform={`translate(${MAP_X} ${(FOOT - total * zoom) / 2}) scale(${zoom})`}>
        {rows.map((r, i) => {
          const at = top
          top += heights[i]
          const cut = isCut(r.mark)
          const line = at + (cut ? CUT_HEIGHT : 0)
          const stop = stops[r.row.id]
          const { verb, path } = splitLabel(r.row.label)
          const said = r.mark === 'entry' ? t.entry : r.said
          const value = said || isQuiet(r.mark) || !stop ? '' : stop.symptom === 'slow' ? millis(stop.p95 ?? 0, lang) : percent(stop.failed ?? 0)
          const nameX = railw + (said || !verb ? 0 : 42)
          const room = inner - nameX - (value ? 72 : 8)
          return (
            <g key={r.row.id}>
              {cut && <rect x={-6} y={line} width={inner + 6} height={ROW_HEIGHT} style={{ fill: 'var(--break-wash)' }} />}
              {i > 0 && !cut && <line x1={railw} x2={inner} y1={at} y2={at} style={{ stroke: 'var(--rule)' }} />}
              {cut && flag && (
                <text x={railw} y={at + 30} style={{ fill: 'var(--break)', fontSize: 15, fontWeight: 700 }}>
                  {flag}
                </text>
              )}
              <RailPiece lines={rows} i={i} box={{ y: at, height: heights[i] }} />
              {!said && verb && (
                <text x={railw} y={line + 28.5} style={{ fill: 'var(--ink-3)', fontFamily: 'var(--mono)', fontSize: 12, fontWeight: 700 }}>
                  {verb}
                </text>
              )}
              <text x={nameX} y={line + 29} style={said ? { fill: 'var(--ink-2)', fontSize: 15 } : { fill: 'var(--ink)', fontFamily: 'var(--mono)', fontSize: 15, fontWeight: 600 }}>
                {said ?? shorten(path, room, `600 15px ${fonts.mono}`, measure)}
              </text>
              {value && (
                <text x={inner - 8} y={line + 29} textAnchor="end" style={{ fill: stop.symptom === 'slow' ? 'var(--slow-ink)' : 'var(--break)', fontSize: 16, fontWeight: 700 }}>
                  {value}
                </text>
              )}
            </g>
          )
        })}
      </g>

      <line x1={EDGE} x2={WIDTH - EDGE} y1={FOOT} y2={FOOT} style={{ stroke: 'var(--ink)', strokeWidth: 2 }} />
      <text x={EDGE} y={FOOT + (note ? 27 : 40)} style={{ fill: 'var(--ink-2)', fontSize: 20 }}>
        {shorten(t.cardFoot(runName(run.name, t), verdict.visits.total, verdict.peak), 880, `400 20px ${fonts.sans}`, measure)}
      </text>
      <text x={WIDTH - EDGE} y={FOOT + (note ? 27 : 40)} textAnchor="end" style={{ fill: 'var(--ink-2)', fontSize: 20 }}>
        {when(run.startedAt)}
      </text>
      {note && (
        <text x={EDGE} y={FOOT + 52} style={{ fill: 'var(--ink)', fontSize: 18 }}>
          {shorten(note, WIDTH - EDGE * 2, `400 18px ${fonts.sans}`, measure)}
        </text>
      )}
    </svg>
  )
}

interface CardRow extends RailLine {
  /** Set for a line that stands for several steps. */
  said?: string
}

/**
 * At most six lines: where it starts, the step before the break, the break, and the
 * step after it. What lies between becomes one line each.
 */
export function cardRows(rows: RailLine[], t: Text, about?: string): CardRow[] {
  // Where visitors come in is no step, so it is the first to go.
  if (rows.length > MAX_ROWS && rows[0].mark === 'entry' && rows[0].row.opens.length === 0) rows = rows.slice(1)
  if (rows.length <= MAX_ROWS) return rows
  // Without a break it is the step the headline speaks of.
  const at = [(r: RailLine) => isCut(r.mark), (r: RailLine) => r.row.id === about, (r: RailLine) => !isQuiet(r.mark)].map((is) => rows.findIndex(is)).find((i) => i >= 0) ?? 0
  const keep = new Set([0, at - 1, at, at + 1])
  const flat = (row: Row): Row => ({ ...row, lane: 0, pass: [], opens: [], closes: [], ends: false })
  const out: CardRow[] = []
  for (let i = 0; i < rows.length; ) {
    let end = i
    while (end < rows.length && !keep.has(end)) end++
    const run = rows.slice(i, end)
    if (run.length < 2) {
      out.push({ ...rows[i], row: flat(rows[i].row) })
      i++
      continue
    }
    const from = run[0].row.n
    const to = run[run.length - 1].row.n
    const bad = run.filter((r) => !isQuiet(r.mark)).length
    out.push({ row: flat(run[0].row), mark: 'fold', said: bad > 0 ? t.foldedSome(from, to, bad) : t.folded(from, to, run.length) })
    i = end
  }
  return out
}

interface Word {
  text: string
  mono: boolean
}

const MONO_SCALE = 0.92

/** The largest size at which the headline takes no more than four lines. */
function fitHeadline(headline: string, names: string[], fonts: Fonts, measure: Measure): { size: number; leading: number; lines: Word[][] } {
  const words = aroundNames(headline, names).flatMap((part, i): Word[] =>
    i % 2 ? [{ text: part, mono: true }] : part.split(/(?<= )/).filter(Boolean).map((text) => ({ text, mono: false })),
  )
  for (let size = 50; ; size -= 4) {
    const width = (w: Word) => (w.mono ? measure(w.text, `700 ${size * MONO_SCALE}px ${fonts.mono}`) : measure(w.text.trimEnd(), `700 ${size}px ${fonts.sans}`))
    const lines = breakLines(words, SAY, width, (w) => (w.mono ? 0 : measure(' ', `700 ${size}px ${fonts.sans}`)))
    if (size <= 26 || (lines.length <= 4 && words.every((w) => width(w) <= SAY))) {
      return { size, leading: Math.round(size * 1.24), lines }
    }
  }
}

/** Puts words into lines. A word that ends in a space only needs room for it when another follows. */
function breakLines(words: Word[], room: number, width: (w: Word) => number, space: (w: Word) => number): Word[][] {
  const lines: Word[][] = [[]]
  let used = 0
  for (const w of words) {
    const need = width(w)
    if (used + need > room && lines[lines.length - 1].length > 0) {
      lines.push([])
      used = 0
    }
    lines[lines.length - 1].push(w)
    used += need + (w.text.endsWith(' ') ? space(w) : 0)
  }
  return lines
}

function wrap(text: string, room: number, font: string, measure: Measure): string[] {
  const words = text.split(/(?<= )/).map((text) => ({ text, mono: false }))
  return breakLines(words, room, (w) => measure(w.text.trimEnd(), font), () => measure(' ', font)).map((l) => l.map((w) => w.text).join('').trimEnd())
}

/** Of a long path the end says the most: "/orders/{id}/payments" becomes "…/payments". */
function shorten(text: string, room: number, font: string, measure: Measure): string {
  if (measure(text, font) <= room) return text
  if (text.startsWith('/')) {
    const parts = text.split('/').slice(1)
    for (let i = 1; i < parts.length; i++) {
      const short = '…/' + parts.slice(i).join('/')
      if (measure(short, font) <= room) return short
    }
  }
  let n = text.length
  while (n > 1 && measure(text.slice(0, n) + '…', font) > room) n--
  return text.slice(0, n) + '…'
}

// --- to a picture -----------------------------------------------------------

/** What the drawing takes from the stylesheet. A picture cannot look it up there. */
const TOKENS = ['--paper', '--ink', '--ink-2', '--ink-3', '--rule', '--edge', '--break', '--break-wash', '--on-break', '--slow', '--slow-ink', '--on-slow', '--sans', '--mono']
const SCALE = 2

/** Draws the card in the colours of the light theme, whichever one is on. */
export async function cardPicture(card: (fonts: Fonts, measure: Measure) => ReactElement): Promise<Blob> {
  const host = document.createElement('div')
  host.className = 'light vh'
  document.body.append(host)
  const look = getComputedStyle(host)
  const value = (name: string) => look.getPropertyValue(name).trim()

  const canvas = document.createElement('canvas')
  canvas.width = WIDTH * SCALE
  canvas.height = HEIGHT * SCALE
  const pen = canvas.getContext('2d')!
  const measure: Measure = (text, font) => {
    pen.font = font
    return pen.measureText(text).width
  }

  const root = createRoot(host)
  flushSync(() => root.render(card({ sans: value('--sans'), mono: value('--mono') }, measure)))
  const svg = host.querySelector('svg')!
  svg.setAttribute('style', TOKENS.map((n) => `${n}:${value(n)}`).join(';') + ';font-family:var(--sans)')
  const drawing = new XMLSerializer().serializeToString(svg)
  root.unmount()
  host.remove()

  const url = URL.createObjectURL(new Blob([drawing], { type: 'image/svg+xml' }))
  try {
    const picture = new Image()
    picture.src = url
    await picture.decode()
    pen.drawImage(picture, 0, 0, canvas.width, canvas.height)
  } finally {
    URL.revokeObjectURL(url)
  }
  return new Promise((done, fail) => canvas.toBlob((b) => (b ? done(b) : fail(new Error('no picture'))), 'image/png'))
}
