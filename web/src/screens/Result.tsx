// What a run found: the answer in one sentence, why, what to do, and the map. The
// console, a shared link and a saved file all show this component.

import type { ReactNode } from 'react'
import type { Failure, Finding, Lang, Report, Sample, Step, Verdict } from '../api'
import { clock, comma, millis, percent, sentence, when } from '../format'
import { JourneyMap, StepName, type MapStop } from '../JourneyMap'
import { Headline } from '../place'
import { layoutRail, type Journey } from '../rail/layout'
import { LooseMark, markOf, type Mark } from '../rail/Rail'
import { runName, useText, type Text } from '../text'
import { levelAt } from './levels'

interface Props {
  report: Report
  /** Takes the place of the advice, where it can be followed right away. */
  instead?: ReactNode
  actions?: ReactNode
}

export function Result({ report, instead, actions }: Props) {
  const { t, lang } = useText()
  const { run, verdict } = report
  const text = verdict?.text[lang]
  const step = verdict?.steps.find((s) => s.id === verdict.step)
  return (
    <>
      <p className="meta">
        {run.name && <span>{runName(run.name, t)}</span>}
        <span>{run.target}</span>
        <time dateTime={run.startedAt}>{when(run.startedAt)}</time>
      </p>
      {verdict && text ? (
        <>
          <Headline title={text.headline} className="headline headline--verdict">
            <Marked text={text.headline} names={culprits(verdict)} />
          </Headline>
          <p className="why">
            <strong className={`plate plate--${plateLook(verdict, step)}`}>{t.plate(verdict.outcome, step?.cause, verdict.fix)}</strong> {text.why}
          </p>
          {instead ??
            (text.next && (
              <div className="todo">
                <h2>{t.todo}</h2>
                <ul>
                  {text.next.map((n) => (
                    <li key={n}>{n}</li>
                  ))}
                </ul>
              </div>
            ))}
        </>
      ) : (
        <Headline title={runName(run.name, t) || run.target}>{run.status === 'failed' ? t.runFailed(run.killText?.[lang] ?? run.killReason ?? '') : t.noVerdict}</Headline>
      )}
      {run.status === 'killed' && verdict && verdict.outcome !== 'stopped' && <p className="note">{t.stoppedEarly}</p>}
      {beyondLimits(report).map((f) => (
        <p key={f.where} className="note note--bad">
          {findingWords(f, lang)}
        </p>
      ))}
      {report.notes?.map((n) => (
        <p key={n.en} className="note">
          {n[lang]}
        </p>
      ))}
      {actions}
      {verdict && report.journey && <ResultMap verdict={verdict} report={report} />}
      {verdict && <Failures steps={verdict.steps} focus={verdict.step} />}
      <Numbers report={report} />
    </>
  )
}

/** The answer is about what the server can take. What somebody allows it to do is not in it. */
export const beyondLimits = ({ verdict, findings }: Report) => (verdict ? findings.filter((f) => f.category === 'limit') : [])

/** Older versions only noted where a finding was. */
export const findingWords = (f: Finding, lang: Lang) => (f.text ? sentence(f.text[lang]) : f.where)

/** What the flag at the cut says. */
export function flagOf(v: Verdict, t: Text): string | undefined {
  switch (v.outcome) {
    case 'broke':
      return v.with?.length ? t.firstTogether(v.with.length) : t.firstHere
    case 'blocked':
      return t.firstBlocked
    case 'unreachable':
      return t.firstSilent
  }
}

/** Three outlines, so that the plates differ without colour. */
export function plateLook(v: Verdict, step?: Step): 'load' | 'bug' | 'unknown' {
  if (v.outcome === 'broke') return step?.cause === 'unclear' ? 'unknown' : step?.cause === 'load' ? 'load' : 'bug'
  return v.outcome === 'bug' || v.outcome === 'held' ? 'bug' : 'unknown'
}

/** Cuts a sentence at the names of steps: every second piece is one. */
export function aroundNames(text: string, names: string[]): string[] {
  if (names.length === 0) return [text]
  const longestFirst = [...names].sort((a, b) => b.length - a.length)
  return text.split(new RegExp(`(${longestFirst.map((n) => n.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})`))
}

/** Sets the names of steps apart from the sentence around them. */
export function Marked({ text, names }: { text: string; names: string[] }) {
  return <>{aroundNames(text, names).map((part, i) => (i % 2 ? <code key={i}>{part}</code> : part))}</>
}

/** The steps the headline is about. */
export const culprits = (v: Verdict): string[] =>
  v.steps.filter((s) => s.id === v.step || v.with?.includes(s.id)).map((s) => s.label)

/** The stops of the map as the verdict sees them. */
export function stopsOf(v: Verdict, journey: Journey, phrases: Record<string, string>): Record<string, MapStop> {
  const cut = v.outcome === 'unreachable' ? firstStep(journey) : v.outcome === 'broke' || v.outcome === 'blocked' ? v.step : undefined
  return Object.fromEntries(
    v.steps.map((s) => {
      const part = s.crowd.calls > 0 ? s.crowd : s.before
      const first = s.id === cut && s.state !== 'ok' // whoever sends one page for everything has no step to blame
      const stop: MapStop = {
        state: s.state,
        symptom: s.symptom,
        cause: s.cause,
        first,
        calls: part.calls,
        failed: part.calls > 0 ? part.failed / part.calls : undefined,
        p95: part.p95,
        levels: s.levels,
        tag: s.state === 'ok' || first ? undefined : phrases[s.id],
      }
      return [s.id, stop]
    }),
  )
}

function firstStep(journey: Journey): string | undefined {
  const sends = (id: string) => journey.nodes.find((n) => n.id === id)?.apiTemplateId
  if (sends(journey.start)) return journey.start
  return journey.edges.filter((e) => e.from === journey.start && sends(e.to)).sort((a, b) => b.weight - a.weight)[0]?.to
}

function ResultMap({ verdict, report }: { verdict: Verdict; report: Report }) {
  const { t, lang } = useText()
  const stops = stopsOf(verdict, report.journey!, verdict.text[lang].steps ?? {})
  const step = verdict.steps.find((s) => s.id === verdict.step)
  const at = verdict.outcome === 'broke' ? step?.brokeAt : undefined
  const broke = at && levelAt(at.second, verdict.levels)
  // The headline says at how many requests/s it broke. The scale should not say another
  // number for the same spot only because its levels are averages.
  const levels = at ? verdict.levels?.map((l, i) => (i === broke ? at : l)) : verdict.levels
  return (
    <>
      <JourneyMap
        journey={report.journey!}
        stops={stops}
        flag={flagOf(verdict, t)}
        levels={levels}
        broke={broke}
      />
      <MapKey stops={stops} />
    </>
  )
}

/** What the marks on the map mean, as soon as there is more than one kind. */
export function MapKey({ stops }: { stops: Record<string, MapStop> }) {
  const { t } = useText()
  const marked = Object.values(stops).map((s) => ({ s, mark: markOf({ ...s, first: false }) }))
  const gaveWay = marked.filter(({ mark }) => mark === 'broke' || mark === 'broke-slow')
  // As long as it may have been a bug, nothing says that the load did it.
  const byLoad = gaveWay.every(({ s }) => s.cause && s.cause !== 'unclear')
  const key: [Mark, string][] = [
    ['ok', t.key.ok],
    ['slow', t.key.slow],
    ['fail', t.key.fail],
    [gaveWay[0]?.mark ?? 'broke', gaveWay.some(({ s }) => s.state === 'blocked') ? t.key.blocked : byLoad ? t.key.brokeByLoad : t.key.broke],
    ['unknown', t.key.unknown],
  ]
  const shown = key.filter(([k]) => marked.some(({ mark }) => mark === k))
  if (shown.length < 2) return null
  return (
    <p className="key" aria-hidden="true">
      {shown.map(([m, words]) => (
        <span key={m}>
          <LooseMark mark={m} n={1} />
          {words}
        </span>
      ))}
    </p>
  )
}

const MOST_FAILURES = 8

/** The ways in which requests failed, with one of each to find in the server log. */
function Failures({ steps, focus }: { steps: Step[]; focus?: string }) {
  const { t, lang } = useText()
  const rows = steps
    .flatMap((step) => (step.failures ?? []).map((f) => ({ step, f })))
    .sort((a, b) => Number(b.step.id === focus) - Number(a.step.id === focus) || b.f.count - a.f.count)
    .slice(0, MOST_FAILURES)
  if (rows.length === 0) return null
  return (
    <section>
      <h2>{t.failuresTitle}</h2>
      <p className="small">{t.failuresHow}</p>
      <ul className="fails">
        {rows.map(({ step, f }, i) => (
          <li key={i}>
            <span className="fails__count">{t.failureCount(f.count)}</span>
            <span className="fails__what">
              <span className="mono">
                <StepName label={exactly(step.label, f.url)} />
              </span>{' '}
              <strong>{f.slow ? t.failureSlow(f.latencyMs) : f.status ? f.status : t.failureClass(f.class ?? '')}</strong>
              {f.status && f.class ? ` ${t.failureClass(f.class)}` : ''}
              {f.answer && <q className="mono">{f.answer}</q>}
            </span>
            <span className="fails__when">
              {clock(f.at)}
              {!f.slow && `, ${millis(f.latencyMs, lang)}`}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

/** "GET /items/{id}" with the address that was really asked for. */
const exactly = (label: string, url?: Failure['url']) => (url && /^[A-Z]+ \//.test(label) ? `${label.split(' ')[0]} ${url}` : label)

function Numbers({ report }: { report: Report }) {
  const { t, lang } = useText()
  const { run, stats, verdict } = report
  const visits = verdict?.visits.total ?? 0
  const ms = (v: number) => millis(v, lang)
  const cell = (s: Sample) => (s.calls === 0 ? '–' : `${t.okOf(s.calls - s.failed - s.slow, s.calls)}, ${ms(s.p95)}`)
  // In the order of the map, and what is not on it, a login, before that.
  const order = report.journey ? layoutRail(report.journey).rows.map((r) => r.id) : []
  const steps = [...(verdict?.steps ?? [])].sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id))
  return (
    <details className="numbers" open={!verdict}>
      <summary>{t.numbers}</summary>
      <p>
        {stats.total === 0
          ? t.noRequests
          : `${visits > 0 ? t.total(stats.total, visits) : `${t.sent(stats.total)}.`} ${t.spread(ms(stats.p50), ms(stats.p95), ms(stats.p99))}`}
      </p>
      {!verdict && stats.total > 0 && (
        <ul>
          {report.findings.map((f) => (
            <li key={f.category + f.where}>{findingWords(f, lang)}</li>
          ))}
          {run.status === 'completed' && report.findings.length === 0 && <li>{t.noFindings}</li>}
          <li>
            {t.colFailed}: {percent(stats.total ? stats.errors / stats.total : 0)} ({comma(stats.errors)})
          </li>
        </ul>
      )}
      {verdict && (
        <div className="scroll" tabIndex={0} role="region" aria-label={t.numbers}>
          <table>
            <thead>
              <tr>
                <th scope="col">{t.colStep}</th>
                <th scope="col">{t.aloneBefore}</th>
                <th scope="col">{t.inCrowd}</th>
                <th scope="col">{t.aloneAfter}</th>
              </tr>
            </thead>
            <tbody>
              {steps.map((s) => (
                <tr key={s.id}>
                  <th scope="row" className="mono">
                    {s.label}
                  </th>
                  <td>{cell(s.before)}</td>
                  <td>{cell(s.crowd)}</td>
                  <td>{cell(s.after)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </details>
  )
}
