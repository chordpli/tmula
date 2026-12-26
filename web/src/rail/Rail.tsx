// Draws the map: rail, stops and load strips. Three rules carry the look.
//
//   1. Healthy is ink. Colour is for trouble only.
//   2. A solid rail is a stretch this run confirmed; a hollow one is not confirmed yet.
//   3. Where the journey broke first, the rail is cut.
//
// Every shape differs in form as well as in colour, so it also works in grey.

import { Fragment, type CSSProperties, type ReactNode } from 'react'
import type { Cause, Level, Load, State, Symptom } from '../api'
import { rate } from '../format'
import type { Row } from './layout'

// Geometry in px. Nothing is measured: the rail follows from the row alone, and its
// lines end at 100% of whatever height the text next to them needs.
const X0 = 26 // centre of the main line
const LANE = 24
const MID = 24 // centre of a stop from the top of its row; as LANE, so 45° bends end on the row edge
const SHIFT = -8 // the line slips sideways where it is cut
const FLAG = 48 // room above the first broken stop for the cut and its flag
const HALF = 6 // half the width of the main line
const SLANT = 5
const LIP1 = 11 // the cut, upper edge
const LIP2 = 27 // and lower edge

export const ROW_HEIGHT = LANE * 2
export const CUT_HEIGHT = FLAG

export interface Stop {
  /** 'plan': nothing was sent yet. 'off': left out by the user. 'open': nobody can tell yet. */
  state: State | 'plan' | 'off' | 'open'
  symptom?: Symptom
  cause?: Cause
  /** The journey was cut here. */
  first?: boolean
}

export type Mark = 'entry' | 'fold' | 'plan' | 'off' | 'unknown' | 'ok' | 'slow' | 'fail' | 'broke' | 'broke-slow' | 'first' | 'first-slow'

/** Shape tells the symptom, fill tells that it broke, size that it was the first. */
export function markOf(s: Stop): Mark {
  if (s.first) return s.symptom === 'slow' ? 'first-slow' : 'first'
  switch (s.state) {
    case 'plan':
    case 'off':
    case 'ok':
      return s.state
    case 'open':
      return 'ok'
    case 'thin':
    case 'unseen':
      return 'unknown'
  }
  const broke = s.state === 'blocked' || (s.state === 'broken' && s.cause !== 'bug')
  if (s.symptom === 'slow') return broke ? 'broke-slow' : 'slow'
  return broke ? 'broke' : 'fail'
}

export const isQuiet = (m: Mark) => m === 'ok' || m === 'unknown' || m === 'plan' || m === 'off' || m === 'entry'

const FIGURES: CSSProperties = { fontFamily: 'var(--sans)', fontVariantNumeric: 'tabular-nums' }

export function StopMark({ mark, n, x, y }: { mark: Mark; n: number; x: number; y: number }) {
  const number = (fill: string, size = String(n).length > 1 ? 12 : 13, weight = 700) => (
    <text x={x} y={y} dy="0.36em" textAnchor="middle" style={{ ...FIGURES, fill, fontSize: size, fontWeight: weight }}>
      {n}
    </text>
  )
  const circle = (r: number, style: CSSProperties) => <circle cx={x} cy={y} r={r} style={style} />
  const box = (half: number, fill: string, stroke: string, width: number, turned = false) => (
    <rect
      x={x - half}
      y={y - half}
      width={half * 2}
      height={half * 2}
      transform={turned ? `rotate(45 ${x} ${y})` : undefined}
      style={{ fill, stroke, strokeWidth: width }}
    />
  )
  switch (mark) {
    case 'entry':
      return circle(7, { fill: 'var(--paper)', stroke: 'var(--ink)', strokeWidth: 3 })
    case 'fold':
      return (
        <>
          {[-8, 0, 8].map((d) => (
            <line key={d} x1={x - 12} x2={x + 12} y1={y + d} y2={y + d} style={{ stroke: 'var(--paper)', strokeWidth: 3 }} />
          ))}
        </>
      )
    case 'unknown':
      return <>{circle(12, { fill: 'var(--paper)', stroke: 'var(--edge)', strokeWidth: 2, strokeDasharray: '3.77 3.77' })}{number('var(--ink-2)')}</>
    case 'off':
      return <>{circle(12, { fill: 'var(--paper)', stroke: 'var(--rule)', strokeWidth: 2 })}{number('var(--ink-3)', 12, 400)}</>
    case 'plan':
      return <>{circle(12, { fill: 'var(--paper)', stroke: 'var(--ink)', strokeWidth: 2 })}{number('var(--ink)')}</>
    case 'ok':
      return <>{circle(12, { fill: 'var(--paper)', stroke: 'var(--ink)', strokeWidth: 3 })}{number('var(--ink)')}</>
    case 'slow':
      return <>{box(10.5, 'var(--slow)', 'var(--ink)', 2.5, true)}{number('var(--on-slow)', 12)}</>
    case 'fail':
      return <>{box(12, 'var(--paper)', 'var(--break)', 3)}{number('var(--break)')}</>
    case 'broke':
      return <>{box(13, 'var(--break)', 'var(--paper)', 2)}{number('var(--on-break)')}</>
    case 'broke-slow':
      return <>{box(11, 'var(--break)', 'var(--paper)', 2, true)}{number('var(--on-break)', 12)}</>
    case 'first':
      return <>{box(16, 'var(--break)', 'var(--paper)', 2)}{number('var(--on-break)', 16, 800)}</>
    case 'first-slow':
      return <>{box(14, 'var(--break)', 'var(--paper)', 2, true)}{number('var(--on-break)', 16, 800)}</>
  }
}

interface LineStyle {
  side?: boolean
  hollow?: boolean
  running?: boolean
}

/** One stretch of line: ink, hollowed out where nothing is confirmed, with beads while visitors walk it. */
function stretch({ side, hollow, running }: LineStyle, draw: (style: CSSProperties, className?: string) => ReactNode) {
  const ink = (stroke: string, strokeWidth: number): CSSProperties => ({ fill: 'none', stroke, strokeWidth })
  return (
    <>
      {draw(ink('var(--ink)', side ? 6 : 12))}
      {hollow && draw(ink('var(--paper)', side ? 2.5 : 7))}
      {running && !hollow && draw(ink('var(--paper)', side ? 2.5 : 4), 'beads')}
    </>
  )
}

const Line = ({ x, y1, y2 = '100%', ...look }: { x: number; y1: number; y2?: number | string } & LineStyle) =>
  stretch(look, (style, className) => <line className={className} style={style} x1={x} y1={y1} x2={x} y2={y2} />)

const Bend = ({ d, ...look }: { d: string } & LineStyle) =>
  stretch({ ...look, side: true }, (style, className) => <path className={className} style={style} d={d} strokeLinejoin="round" />)

export interface RailLine {
  row: Row
  mark: Mark
}

/** The width every row of a map keeps free for its rail. */
export const railWidth = (lines: RailLine[]) =>
  X0 * 2 + LANE * Math.max(0, ...lines.map(({ row }) => Math.max(row.lane, ...row.pass, ...row.opens.map(([, to]) => to))))

export const isCut = (m: Mark) => m === 'first' || m === 'first-slow'
const isOpen = (m: Mark) => m === 'plan' || m === 'off' || m === 'unknown'

/** The piece of rail next to row i, with its stop. Give it a box to draw it inside another drawing. */
export function RailPiece({ lines, i, running, box }: { lines: RailLine[]; i: number; running?: boolean; box?: { y: number; height: number } }) {
  const { row, mark } = lines[i]
  const cutAt = lines.findIndex((l) => isCut(l.mark))
  const cut = i === cutAt
  const x0 = X0 + (cutAt >= 0 && i >= cutAt ? SHIFT : 0)
  const y = MID + (cut ? FLAG : 0)
  const lastMain = lines.map((l) => l.row.lane).lastIndexOf(0)

  // Not confirmed: too few requests got there, or the journey was cut before it. Where
  // visitors come in is as sure as the first step behind it.
  const open = (k: number): boolean => {
    if (cutAt >= 0 && k > cutAt) return true
    if (lines[k].mark === 'entry') return k + 1 < lines.length && !isCut(lines[k + 1].mark) && open(k + 1)
    return isOpen(lines[k].mark)
  }
  const hollow = open(i)
  const below = i + 1 < lines.length ? cut || open(i + 1) : hollow
  const onLane = (lane: number) => (lane === 0 ? x0 : X0 + lane * LANE)

  return (
    <svg className="rail" aria-hidden="true" overflow="visible" {...box}>
      {row.pass.map((lane) => (
        <Line key={`p${lane}`} x={onLane(lane)} y1={-1} side hollow={hollow} running={running} />
      ))}
      {row.closes.map(([from, to]) => (
        <Bend
          key={`c${from}`}
          d={`M${X0 + from * LANE} -1 V${y - LANE} L${X0 + from * LANE - LANE} ${y} H${onLane(to)}`}
          hollow={hollow}
          running={running}
        />
      ))}
      {row.opens.map(([from, to]) => {
        const x = X0 + to * LANE
        return (
          <Fragment key={`o${to}`}>
            <Bend d={`M${onLane(from)} ${y} H${x - LANE} L${x} ${y + LANE} v1`} hollow={below} running={running} />
            <Line x={x} y1={y + LANE} side hollow={below} running={running} />
          </Fragment>
        )
      })}
      {row.lane > 0 && <Line x={onLane(row.lane)} y1={-1} y2={row.ends ? y : '100%'} side hollow={hollow} running={running} />}
      {cut ? (
        <>
          <UpperLip from={i === 0 ? 0 : -1} hollow={i > 0 && open(i - 1)} />
          <path d={`M${x0 - HALF} ${LIP2 + SLANT} L${x0 + HALF} ${LIP2 - SLANT} V${y} H${x0 - HALF} Z`} style={{ fill: 'var(--break)' }} />
          {i < lastMain && <Line x={x0} y1={y} hollow />}
        </>
      ) : (
        <>
          {i > 0 && i <= lastMain && <Line x={x0} y1={-1} y2={y + 1} hollow={hollow} running={running} />}
          {i < lastMain && <Line x={x0} y1={y} hollow={i + 1 === cutAt ? hollow : below} running={running} />}
        </>
      )}
      <StopMark mark={mark} n={row.n} x={onLane(row.lane)} y={y} />
    </svg>
  )
}

/** What is left of the line above the cut. */
function UpperLip({ from, hollow }: { from: number; hollow: boolean }) {
  return (
    <>
      <path d={`M${X0 - HALF} ${from} H${X0 + HALF} V${LIP1 - SLANT} L${X0 - HALF} ${LIP1 + SLANT} Z`} style={{ fill: 'var(--ink)' }} />
      {hollow && <path d={`M${X0 - 3.5} -2 H${X0 + 3.5} V${LIP1 - SLANT} L${X0 - 3.5} ${LIP1} Z`} style={{ fill: 'var(--paper)' }} />}
    </>
  )
}

// --- load strip: one cell per load level, in the shapes of the stops

const PITCH = 20
const CELL = 14
/** From here on a level counts as trouble; below it is noise the eye should skip. */
const NOTABLE = 0.05

export function LoadStrip({ levels }: { levels: Level[] }) {
  return (
    <svg className="strip" width={levels.length * PITCH} height="24" aria-hidden="true">
      {levels.map((l, i) => {
        const x = i * PITCH + PITCH / 2
        const failed = l.calls ? (l.failed ?? 0) / l.calls : 0
        const slow = l.calls ? (l.slow ?? 0) / l.calls : 0
        if (!l.calls) return <circle key={i} cx={x} cy={12} r={2.5} style={{ fill: 'none', stroke: 'var(--edge)', strokeWidth: 1.25 }} />
        if (failed >= NOTABLE) {
          const inner = CELL - 3
          const full = Math.max(3, Math.min(inner, (inner * failed) / 0.5))
          return (
            <Fragment key={i}>
              <rect x={x - CELL / 2 + 0.75} y={12 - CELL / 2 + 0.75} width={CELL - 1.5} height={CELL - 1.5} style={{ fill: 'var(--paper)', stroke: 'var(--break)', strokeWidth: 1.5 }} />
              <rect x={x - inner / 2} y={12 + inner / 2 - full} width={inner} height={full} style={{ fill: 'var(--break)' }} />
            </Fragment>
          )
        }
        if (slow >= NOTABLE) {
          return <rect key={i} x={x - 4.5} y={7.5} width={9} height={9} transform={`rotate(45 ${x} 12)`} style={{ fill: 'var(--slow)', stroke: 'var(--ink)', strokeWidth: 1.5 }} />
        }
        return <circle key={i} cx={x} cy={12} r={2.5} style={{ fill: 'var(--ink)' }} />
      })}
    </svg>
  )
}

/**
 * The scale above the strips. Only three numbers: the first level, the one that
 * matters, the last one reached. More would run into each other.
 */
export function LoadScale({ levels, broke = -1, now = -1 }: { levels: Load[]; broke?: number; now?: number }) {
  const last = levels.reduce((a, l, i) => (l.rps > 0 ? i : a), 0)
  const on = broke >= 0 ? broke : now
  const shown = new Set([0, last, on].filter((i) => i >= 0))
  if (on === 1) shown.delete(0)
  if (on >= 0 && on === last - 1) shown.delete(last)
  return (
    <svg className="strip" width={levels.length * PITCH} height="20" aria-hidden="true">
      {levels.map((l, i) => {
        if (!shown.has(i)) return null
        const x = i * PITCH + PITCH / 2
        const text = rate(l.rps)
        const width = text.length * 8 + 8
        return (
          <Fragment key={i}>
            {i === on && <rect x={x - width / 2} y={1} width={width} height={18} style={{ fill: broke >= 0 ? 'var(--break)' : 'var(--ink)' }} />}
            <text
              x={x}
              y={14.5}
              textAnchor="middle"
              style={{ ...FIGURES, fontSize: 13, fontWeight: i === on ? 700 : 400, fill: i !== on ? 'var(--ink-2)' : broke >= 0 ? 'var(--on-break)' : 'var(--paper)' }}
            >
              {text}
            </text>
          </Fragment>
        )
      })}
    </svg>
  )
}

/** One rail, cut on a slant and slipped: two solid shapes, still two at 16 px. */
export function Logo({ size = 24, hot = false, x, y }: { size?: number; hot?: boolean; x?: number; y?: number }) {
  return (
    <svg x={x} y={y} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      <path d="M10 0H18V7.5L10 11.5Z" style={{ fill: 'var(--ink)' }} />
      <path d="M6 17L14 13V24H6Z" style={{ fill: hot ? 'var(--break)' : 'var(--ink)' }} />
    </svg>
  )
}

/** A stop outside the map: in the key and in lists. */
export function LooseMark({ mark, n }: { mark: Mark; n: number }) {
  return (
    <svg width="32" height="32" className="loose" aria-hidden="true">
      <StopMark mark={mark} n={n} x={16} y={16} />
    </svg>
  )
}
