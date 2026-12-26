import { useEffect, useState } from 'react'
import { followRun, isOver, stopRun, type Level, type Live, type Load, type Report } from '../api'
import { JourneyMap, type MapStop } from '../JourneyMap'
import { Headline, PlaceLink } from '../place'
import type { Plan } from '../plan'
import { useText } from '../text'
import { trouble } from '../trouble'
import { Compare } from './Compare'
import { Finished } from './Finished'
import { levelAt } from './levels'
import { MapKey, Marked } from './Result'

interface Props {
  id: string
  vs?: string
  plan: Plan | null
  onPlan: (p: Plan) => void
}

/** One run under one address: first what is happening, then what came out. */
export function Run({ id, vs, plan, onPlan }: Props) {
  const { t, lang } = useText()
  const [report, setReport] = useState<Report | null>(null)
  const [final, setFinal] = useState(false)
  const [live, setLive] = useState<Live | undefined>()
  const [unknown, setUnknown] = useState(false)
  const [failure, setFailure] = useState<unknown>()
  useEffect(
    () =>
      followRun(id, {
        report: (r, final) => {
          setReport(r)
          setFinal(final)
          setFailure(undefined)
        },
        progress: (p) => setLive(p.live),
        unknown: () => setUnknown(true),
        trouble: setFailure,
      }),
    [id],
  )

  if (unknown) {
    return (
      <>
        <Headline title={t.notFound}>{t.notFound}</Headline>
        <p className="lead">{t.notFoundWhy}</p>
        <p>
          <PlaceLink to={{ at: 'start' }}>{t.backToStart}</PlaceLink>
        </p>
      </>
    )
  }
  // It is asked again every few seconds. Of an engine that is gone, the banner tells.
  const why = failure === undefined ? '' : trouble(failure, lang, t)
  const news = why && (
    <p className="note note--bad" role="alert">
      {t.failed(why)}
    </p>
  )
  // A run that was stopped is over at once, but it may still have accounts to delete.
  if (!report || (!final && !live && isOver(report.run.status))) return news || <p className="lead">{t.loading}</p>
  if (!final) {
    return (
      <>
        {news}
        <Going id={id} report={report} live={live} />
      </>
    )
  }
  if (vs) return <Compare report={report} otherId={vs} />
  return <Finished report={report} plan={plan} onPlan={onPlan} />
}

const NO_LEVELS: Load[] = Array.from({ length: 10 }, () => ({ rps: 0, visitors: 0, second: 0 }))
const NOT_ASKED: Level[] = NO_LEVELS.map(() => ({ calls: 0 }))

function Going({ id, report, live }: { id: string; report: Report; live?: Live }) {
  const { t, lang } = useText()
  const [stopping, setStopping] = useState(false)
  const [failure, setFailure] = useState('')
  const journey = report.journey
  const label = (step: string) => journey?.nodes.find((n) => n.id === step)?.label ?? step

  const phase = live?.phase ?? 'alone'
  const crowded = phase === 'crowd' || phase === 'hold'
  const stopped = stopping || isOver(report.run.status)
  const broke = live?.broke
  const title = crowded && broke ? t.breaking(label(broke.step), broke.at.rps) : t.phaseTitle(phase)
  const left = crowded && live?.planned ? Math.round(live.planned - live.elapsed) : undefined
  // The ten levels are those of the climb. The load then stays at the last one.
  const now = phase === 'hold' ? 9 : phase === 'crowd' && live?.planned ? Math.min(9, Math.floor((live.elapsed / live.planned) * 10)) : undefined

  // A level gets its numbers when it is over; until then it is what the line above says.
  const levels = (live?.levels ?? NO_LEVELS).map((l, i) => (live && i === now ? { ...l, rps: live.load.rps } : l))

  const stops: Record<string, MapStop> = {}
  for (const n of journey?.nodes ?? []) {
    if (!n.apiTemplateId) continue // where visits begin and end, nothing is sent
    const s = live?.steps[n.id]
    if (!s?.calls) {
      stops[n.id] = { state: 'unseen', levels: NOT_ASKED }
      continue
    }
    stops[n.id] = {
      // Filled red says "the load broke it", and that has to be proven first.
      state: s.state === 'broken' && s.cause === 'unclear' ? 'failing' : (s.state ?? 'open'),
      symptom: s.symptom,
      cause: s.cause,
      first: broke?.step === n.id,
      calls: s.calls,
      failed: s.failed / s.calls,
      p95: s.now.p95,
      levels: s.levels ?? NOT_ASKED,
    }
  }

  return (
    <>
      <Headline title={title}>
        <Marked text={title} names={broke ? [label(broke.step)] : []} />
      </Headline>
      <p className="vh" role="status">
        {title}
      </p>
      <p className="lead live">
        {phase === 'replay' && live?.asking && t.asking(label(live.asking), (live.tries ?? 0) + 1)}
        {crowded && live && (
          <>
            {t.liveNow(live.load.rps)}
            {live.load.people && live.load.people >= 1 ? t.livePeople(live.load.people) : ''}.
            {left !== undefined && ` ${left > 0 ? t.secondsLeft(left) : t.lastVisits}.`}
          </>
        )}
        {phase === 'cleanup' && live?.accounts
          ? t.deleted(live.deleted ?? 0, live.accounts)
          : phase !== 'replay' && !crowded && `${report.run.target}, ${t.sent(Object.values(live?.steps ?? {}).reduce((a, s) => a + s.calls, 0))}`}
      </p>
      <div className="acts">
        <button
          type="button"
          className="btn"
          disabled={stopped || phase === 'cleanup' || phase === 'done'}
          onClick={() => {
            setStopping(true)
            setFailure('')
            stopRun(id).catch((err: unknown) => {
              setStopping(false)
              setFailure(trouble(err, lang, t))
            })
          }}
        >
          {stopped ? t.stopping : t.stop}
        </button>
      </div>
      {failure && (
        <p className="note note--bad" role="alert">
          {t.failed(failure)}
        </p>
      )}
      {journey && (
        <>
          <JourneyMap
            journey={journey}
            stops={stops}
            flag={t.firstHere}
            levels={levels}
            broke={broke && levelAt(broke.at.second, live?.levels)}
            now={now}
            running={crowded || phase === 'alone' || phase === 'replay'}
          />
          <MapKey stops={stops} />
        </>
      )}
    </>
  )
}
