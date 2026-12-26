import { getReport, isUnknown, type Report, type Step, type Verdict } from '../api'
import { millis, percent, when } from '../format'
import { StepName } from '../JourneyMap'
import { useLoaded } from '../loaded'
import { Headline, PlaceLink } from '../place'
import { sameServer } from '../plan'
import { layoutRail } from '../rail/layout'
import { LooseMark, markOf } from '../rail/Rail'
import { isDemo, runName, useText, type Text } from '../text'

/** Two runs of the same journey side by side, with what changed as the headline. */
export function Compare({ report, otherId }: { report: Report; otherId: string }) {
  const { t, lang } = useText()
  const { value: other, error } = useLoaded(() => getReport(otherId), otherId)

  if (isUnknown(error) || (other && !other.verdict) || !report.verdict) {
    return (
      <>
        <Headline title={t.notFound}>{t.notFound}</Headline>
        <p>
          <PlaceLink to={{ at: 'runs' }}>{t.pastRuns}</PlaceLink>
        </p>
      </>
    )
  }
  if (!other) return <p className="lead">{error ? t.notLoaded : t.loading}</p>

  const [earlier, later] = Date.parse(other.run.startedAt) < Date.parse(report.run.startedAt) ? [other, report] : [report, other]
  const [was, is] = [earlier.verdict!, later.verdict!]
  const title = sameTarget(earlier.run, later.run) ? whatChanged(was, is, t) : t.compareOther
  // The steps keep the order and the numbers they have on the map of the later run.
  const journey = later.journey ?? earlier.journey
  const stops = journey ? layoutRail(journey).rows.filter((r) => r.n > 0) : []
  const labels = [...new Set([...stops, ...is.steps, ...was.steps].map((s) => s.label))]
  const cell = (v: Verdict, label: string) => {
    const s = v.steps.find((x) => x.label === label)
    if (!s) return <td role="cell">–</td>
    const part = s.crowd.calls > 0 ? s.crowd : s.before
    return (
      <td role="cell">
        <span className="compare__cell">
          <LooseMark mark={markOf({ state: s.state, symptom: s.symptom, cause: s.cause, first: v.outcome === 'broke' && v.step === s.id })} n={labels.indexOf(label) + 1} />
          <span>
            {v.text[lang].steps?.[s.id] ?? t.stateWord(s.state)}
            {part.calls > 0 && (
              <small>
                {t.colFailed} {percent(part.failed / part.calls)}, {t.colP95} {millis(part.p95, lang)}
              </small>
            )}
          </span>
        </span>
      </td>
    )
  }

  return (
    <>
      <Headline title={title}>{title}</Headline>
      {pushedDifferently(was, is) && <p className="note">{t.compareLoad}</p>}
      <div className="scroll" tabIndex={0} role="region" aria-label={t.compareOther}>
        {/* The roles are what the elements mean anyway. On a narrow screen the rows
            become grids, and some browsers then forget it. */}
        <table className="compare" role="table">
          <thead role="rowgroup">
            <tr role="row">
              <th scope="col" role="columnheader">
                {t.colStep}
              </th>
              {[earlier, later].map((r, i) => (
                <th scope="col" role="columnheader" key={r.run.id}>
                  {i === 0 ? t.earlier : t.later}
                  <small>
                    {[runName(r.run.name, t), r.run.target].filter(Boolean).join(', ')}
                  </small>
                  <small>
                    <PlaceLink to={{ at: 'run', id: r.run.id }}>{when(r.run.startedAt)}</PlaceLink>, {pushed(r.verdict!) ? t.peak(r.verdict!.peak) : t.plate('blocked')}
                  </small>
                </th>
              ))}
            </tr>
          </thead>
          <tbody role="rowgroup">
            {labels.map((label) => (
              <tr role="row" key={label}>
                <th scope="row" role="rowheader" className="mono">
                  <StepName label={label} />
                </th>
                {cell(was, label)}
                {cell(is, label)}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  )
}

/** The sample shop is the same one, although it may have another address every time. */
export const sameTarget = (a: { name: string; target: string }, b: { name: string; target: string }) =>
  sameServer(a.target, b.target) || (isDemo(a.name) && isDemo(b.name))

const pushed = (v: Verdict) => v.peak.rps > 0
const apart = (a: number, b: number, share: number) => Math.abs(a - b) > share * Math.max(a, b)
/**
 * Whether two runs sent different loads. The same plan gives a peak that is some percent
 * higher or lower each time, so what was asked for tells more, unless a run ended early.
 */
export function pushedDifferently(a: Verdict, b: Verdict): boolean {
  if (!pushed(a) || !pushed(b)) return false
  if (a.asked && b.asked && !apart(a.asked, b.asked, 0.1)) return apart(a.peak.rps, b.peak.rps, 0.25)
  return apart(a.peak.rps, b.peak.rps, 0.1)
}
/** How a step of one run did in another one. */
const stateIn = (v: Verdict, step?: Step) => v.steps.find((s) => s.label === step?.label)?.state

/** What changed from one run to the next, in one sentence that the numbers support. */
export function whatChanged(was: Verdict, is: Verdict, t: Text): string {
  const stepOf = (v: Verdict): Step | undefined => v.steps.find((s) => s.id === v.step)
  // Got the same page everywhere: the wrong server, and no step is to blame for that.
  const elsewhere = (v: Verdict) => v.outcome === 'blocked' && stepOf(v)?.state === 'ok'
  // Two runs that could not tell are not "about the same".
  const mute = (v: Verdict) => v.outcome === 'unsure' || v.outcome === 'thin' || v.outcome === 'stopped' || elsewhere(v)
  if (mute(was) || mute(is)) return t.compareOther
  // A step that one of them leaves out can neither be better nor worse in it.
  if (stepOf(was) && !stateIn(is, stepOf(was))) return t.compareLeftOut(stepOf(was)!.label)
  if (stepOf(is) && !stateIn(was, stepOf(is))) return t.compareOther
  // A step has shown neither a limit nor a bug when it failed from the start, when it
  // coped with the same load a little later, or when nobody knows which of the two it was.
  const unproven = (v: Verdict, s = stepOf(v)) => v.peak.atOnce || s?.fromStart || s?.passed || s?.cause === 'unclear'
  if (unproven(was) || unproven(is)) return t.compareOther
  const limit = (v: Verdict) => (v.outcome === 'broke' ? stepOf(v)?.brokeAt?.rps : undefined)
  const stood = (v: Verdict) => v.outcome === 'held' || v.outcome === 'bug' // nothing gave way to the load
  const [from, to] = [limit(was), limit(is)]
  if (from !== undefined && to !== undefined) {
    // The load climbs in ten steps, so anything closer than one of them is the same.
    return Math.abs(to - from) <= Math.max(was.peak.rps, is.peak.rps) / 10 ? t.compareSame : t.compareTitle(from, to)
  }
  if (from !== undefined && stood(is) && is.peak.rps >= from) return t.compareFixed(is.peak.rps)
  if (to !== undefined && stood(was) && was.peak.rps >= to) return t.compareBroken(stepOf(is)!.label)
  if (was.outcome === 'blocked' && stateIn(is, stepOf(was)) !== 'blocked') return t.compareUnblocked(stepOf(was)!.label)
  if (is.outcome === 'blocked' && stateIn(was, stepOf(is)) !== 'blocked') return t.compareBlocked(stepOf(is)!.label)
  // What the server turned down may have been the fault of the test.
  if (was.outcome === 'bug' && is.outcome === 'held') return (was.fix ? t.compareAccepted : t.compareBugGone)(stepOf(was)!.label)
  if (was.outcome === 'held' && is.outcome === 'bug') return (is.fix ? t.compareRefused : t.compareBugNew)(stepOf(is)!.label)
  if (was.outcome === is.outcome && was.step === is.step && was.fix === is.fix) return t.compareSame
  return t.compareOther
}
