// The journey as a map with one row per step: what will be sent, what is happening,
// or what happened. The same component for all three, so the eye learns it once.

import { Fragment, useMemo, useState, type CSSProperties, type ReactNode } from 'react'
import type { Level, Load } from './api'
import { comma, millis, percent } from './format'
import { foldQuiet, layoutRail, type Journey, type Row } from './rail/layout'
import { isQuiet, LoadScale, LoadStrip, markOf, RailPiece, railWidth, type RailLine, type Stop } from './rail/Rail'
import { useText, type Text } from './text'

export interface MapStop extends Stop {
  /** What there is to say about it in a few words. */
  tag?: ReactNode
  calls?: number
  /** Share of the requests that failed. */
  failed?: number
  p95?: number
  levels?: Level[]
}

interface Props {
  journey: Journey
  stops: Record<string, MapStop>
  /** Written where the rail is cut. */
  flag?: string
  /** The load levels behind the strips. */
  levels?: Load[]
  /** Index of the level at which it broke, and of the one it is at. */
  broke?: number
  now?: number
  running?: boolean
  /** What can be done with a step, for the review. Shows the plan instead of numbers. */
  controls?: (row: Row) => ReactNode
}

export function JourneyMap({ journey, stops, flag, levels, broke, now, running, controls }: Props) {
  const { t } = useText()
  const [open, setOpen] = useState(false)
  const layout = useMemo(() => layoutRail(journey), [journey])
  const plan = controls !== undefined

  const stopOf = (id: string): MapStop => stops[id] ?? { state: plan ? 'plan' : 'unseen' }
  const markFor = (row: Row) => (row.n === 0 ? 'entry' : markOf(stopOf(row.id)))
  const shown = foldQuiet(layout, (r) => isQuiet(markFor(r)), plan || open ? Infinity : undefined)
  const lines: RailLine[] = shown.map((l) => ({ row: l.row, mark: l.folded ? 'fold' : markFor(l.row) }))
  const prefix = commonPrefix(layout.rows.filter((r) => r.n > 0).map((r) => r.label))
  const most = Math.max(1e-9, ...layout.rows.map((r) => (plan ? r.reach : (stopOf(r.id).calls ?? 0))))
  const cutAt = lines.findIndex((l) => l.mark === 'first' || l.mark === 'first-slow')

  return (
    <div className={`mapbox${plan ? ' mapbox--plan' : levels ? '' : ' mapbox--plain'}`} style={{ '--railw': `${railWidth(lines)}px` } as CSSProperties}>
      <div className="map__head" aria-hidden="true">
        <span />
        <span>{t.colStep}</span>
        <span>{plan ? t.colReach : t.colRequests}</span>
        {!plan && (
          <span>
            {t.colFailed}
            {Object.values(stops).some((s) => s.symptom === 'slow') && <i>{t.colOrTime}</i>}
          </span>
        )}
        {!plan && <span>{t.colP95}</span>}
        {levels && (
          <span className="map__scale">
            <span>{t.colLoad}</span>
            <LoadScale levels={levels} broke={broke} now={now} />
          </span>
        )}
      </div>
      <ol className="map">
        {shown.map((line, i) => {
          const { row, folded } = line
          const mark = lines[i].mark
          const s = stopOf(row.id)
          const share = plan ? row.reach : (s.calls ?? 0) / most
          return (
            <li key={row.id} className={`stop stop--${mark}${isQuiet(mark) || folded ? ' stop--quiet' : ''}`}>
              <RailPiece lines={lines} i={i} running={running} />
              {i === cutAt && flag && <span className="flag">{flag}</span>}
              {folded ? (
                <span className="stop__name stop__name--words">
                  {t.folded(folded[0].n, folded[folded.length - 1].n, folded.length)}{' '}
                  <button type="button" className="linklike" onClick={() => setOpen(true)}>
                    {t.showAll}
                  </button>
                </span>
              ) : row.n === 0 ? (
                <span className="stop__name stop__name--words">{t.entry}</span>
              ) : (
                <>
                  <span className="stop__name">
                    <StepName label={row.label} prefix={prefix} />
                    {!plan && <span className="vh">{markWords(s, t)}</span>}
                    {s.tag && <span className="stop__tag">{s.tag}</span>}
                  </span>
                  <span className="users">
                    <span className="vh">{plan ? t.colReach : t.colRequests} </span>
                    <b>{plan ? percent(row.reach) : s.calls === undefined ? '' : comma(s.calls)}</b>
                    <span className="users__bar" aria-hidden="true">
                      <i style={{ width: `${Math.min(100, share * 100).toFixed(1)}%` }} />
                    </span>
                  </span>
                  {!plan && <Numbers stop={s} loud={!isQuiet(mark)} after={cutAt >= 0 && i > cutAt} />}
                  {levels && (s.levels ? <LoadStrip levels={s.levels} /> : <span className="strip" />)}
                  {controls?.(row)}
                </>
              )}
            </li>
          )
        })}
      </ol>
      {open && (
        <button type="button" className="linklike map__fold" onClick={() => setOpen(false)}>
          {t.showFewer}
        </button>
      )}
    </div>
  )
}

/** What the mark of a step shows, for those who cannot see it. Nothing as long as nobody can tell. */
export function markWords(s: Stop, t: Text): string {
  if (s.state === 'plan' || s.state === 'off' || s.state === 'open') return ''
  const mark = markOf(s)
  return mark === 'slow' ? t.key.slow : mark === 'fail' ? t.key.fail : t.stateWord(s.state)
}

function Numbers({ stop, loud, after }: { stop: MapStop; loud: boolean; after: boolean }) {
  const { t, lang } = useText()
  const slow = stop.symptom === 'slow'
  const dim = after && !loud ? ' num--dim' : ''
  return (
    <>
      <span className={`num${slow ? '' : ' num--key'}${loud && !slow ? ' num--bad' : dim}`}>
        {stop.failed !== undefined && (
          <>
            <span className="vh">{t.colFailed} </span>
            {percent(stop.failed)}
          </>
        )}
      </span>
      <span className={`num${slow ? ' num--key num--slow' : dim}`}>
        {stop.p95 !== undefined && stop.p95 > 0 && (
          <>
            <span className="vh">{t.colP95} </span>
            {millis(stop.p95, lang)}
          </>
        )}
      </span>
    </>
  )
}

const METHOD = /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) (\/.*)$/

/** "POST /cart" -> its method and its path; other labels have no method. */
export function splitLabel(label: string): { verb: string; path: string } {
  const m = METHOD.exec(label)
  return m ? { verb: m[1], path: m[2] } : { verb: '', path: label }
}

/** "POST /api/v1/cart/items": the method small, what all steps share grey. */
export function StepName({ label, prefix = '' }: { label: string; prefix?: string }) {
  const { verb, path } = splitLabel(label)
  if (!verb) return <span className="stop__path">{label}</span>
  const shared = prefix && path.startsWith(prefix + '/') ? prefix : ''
  return (
    <>
      <span className="stop__verb">{verb} </span>
      <span className="stop__path">
        {shared && <i>{breakable(shared)}</i>}
        {breakable(path.slice(shared.length))}
      </span>
    </>
  )
}

/** Long paths may break before a slash. */
const breakable = (path: string): ReactNode =>
  path.split(/(?<=.)(?=\/)/).map((part, i) => (
    <Fragment key={i}>
      {i > 0 && <wbr />}
      {part}
    </Fragment>
  ))

/** The leading path segments that say nothing because every step has them. */
export function commonPrefix(labels: string[]): string {
  const paths = labels.map(splitLabel).filter((l) => l.verb).map((l) => l.path.split('/').slice(1))
  if (paths.length < 3) return ''
  let n = 0
  while (paths.every((p) => p.length > n + 1 && p[n] === paths[0][n])) n++
  return n > 0 ? '/' + paths[0].slice(0, n).join('/') : ''
}
