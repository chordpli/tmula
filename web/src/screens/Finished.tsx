import { useEffect, useRef, useState } from 'react'
import { ApiError, checkTarget, endRun, getSpec, listRuns, repeatRun, reportFileUrl, shareRun, type Report, type RunSummary, type Verdict } from '../api'
import { Card, cardPicture } from '../card'
import { useLoaded } from '../loaded'
import { PlaceLink, useGo } from '../place'
import { climbOf, editStep, firstRead, holes, isBlank, leaveOut, MAX_RPS, missing, planOf, stepsOf, type Plan } from '../plan'
import { isDemo, useText } from '../text'
import { trouble } from '../trouble'
import { sameTarget } from './Compare'
import { CurlBox } from './CurlBox'
import { inShop, launch, settled } from './launch'
import { Result } from './Result'
import { resultAsText } from './resultText'
import { isLocal } from './Start'
import { StepEditor } from './StepEditor'
import { StillGoing } from './StillGoing'

/**
 * How much harder "push harder" pushes. The load climbs in ten steps, so four times
 * begins about where the last run ended.
 */
const HARDER = 4
/** How much longer "check longer" checks and "run longer" runs, and how long that may get. */
const LONGER = 4
const REPLAY_SECONDS = 30
const MAX_REPLAY_SECONDS = 300 // the engine takes no more
const MAX_CLIMB_SECONDS = 600

/** A result in the console: what it says, and everything one can do next. */
export function Finished({ report, plan, onPlan }: { report: Report; plan: Plan | null; onPlan: (p: Plan) => void }) {
  const { t, lang } = useText()
  const go = useGo()
  const { run, verdict, journey } = report
  const { value: stored } = useLoaded(() => getSpec(run.id), run.id) // none for a very old run: it cannot be repeated
  const { value: runs = [] } = useLoaded(() => listRuns(50), run.id)
  const [doing, setDoing] = useState('') // for example "Starting…"
  const busy = doing !== ''
  const [said, setSaid] = useState('')
  const [failure, setFailure] = useState('')
  const [blocked, setBlocked] = useState<{ by: string; retry: () => void } | null>(null)

  // Whoever started the run from this page still has everything it sent. Otherwise
  // the engine knows, all but the logins.
  const mine = plan?.runId === run.id ? plan : null
  // What the engine holds is that very run. Whatever changes here has to be sent.
  const held = mine ? mine.held : stored?.experimentId
  const base = mine ? { ...mine, held: undefined } : stored ? planOf(stored, run.name, run.id) : null
  const before = runs.find((r) => comparable(r, report))
  useEffect(() => {
    if (!said) return
    const timer = setTimeout(() => setSaid(''), 3000)
    return () => clearTimeout(timer)
  }, [said])

  const working = useRef(false) // a second click comes before the button is disabled
  async function attempt(what: () => Promise<void>, retry?: (stopFirst: string) => void) {
    if (working.current) return
    working.current = true
    setDoing(t.starting)
    setFailure('')
    setBlocked(null)
    try {
      await what()
    } catch (err) {
      if (err instanceof ApiError && err.run && retry) {
        const by = err.run
        setBlocked({ by, retry: () => retry(by) })
      } else setFailure(trouble(err, lang, t))
    } finally {
      working.current = false
      setDoing('')
    }
  }

  function review(next: Plan, held?: string, fix?: 'address') {
    onPlan({ ...next, runId: undefined, held }) // what is changed there is not this run any more
    go({ at: 'review', fix })
  }

  interface How {
    /** The experiment that the engine still holds, with the logins of the run. */
    held?: string
    /** There was a box for a login that is missing. */
    asked?: boolean
    /** The run that is in the way. */
    stopFirst?: string
  }
  const start = (next: Plan, how: How = {}) =>
    attempt(
      async () => {
        if (how.stopFirst) {
          setDoing(t.stopping)
          await endRun(how.stopFirst)
          setDoing(t.starting)
        }
        const ready = await settled(isDemo(next.name) ? await inShop(next) : next)
        // Two things are asked on the review screen: for what is missing, and whether
        // customers use that server.
        const { local } = await checkTarget(ready.target, firstRead(ready), ready.trust)
        const held = ready.target === next.target ? how.held : undefined // the sample shop moves
        const lacks = held ? [] : how.asked ? holes(ready) : missing(ready)
        if (!local || lacks.length > 0) return review(ready, held)
        if (held) return go({ at: 'run', id: await repeatRun(held) })
        const started = await launch(ready)
        onPlan(started)
        go({ at: 'run', id: started.runId })
      },
      (stopFirst) => void start(next, { ...how, stopFirst }),
    )
  const change = (next: Plan, held?: string, fix?: 'address') =>
    attempt(async () => (isDemo(next.name) ? review(await inShop(next), undefined, fix) : review(next, held, fix)))

  function copyImage() {
    if (!verdict || !journey) return
    const picture = cardPicture((fonts, measure) => <Card report={{ ...report, verdict, journey }} lang={lang} t={t} fonts={fonts} measure={measure} />)
    // Safari wants to be handed the promise while the click is still going on.
    // Without HTTPS there is no clipboard at all.
    const copying = 'clipboard' in navigator && 'ClipboardItem' in window ? navigator.clipboard.write([new ClipboardItem({ 'image/png': picture })]) : Promise.reject(new Error('no clipboard'))
    copying.then(
      () => setSaid(t.copied),
      async () => {
        download(await picture, 'tmula.png')
        setSaid(t.savedImage)
      },
    ).catch(() => setSaid(t.copyRefused))
  }
  const copy = async (text: string) => setSaid((await copyText(text)) ? t.copied : t.copyRefused)

  const step = verdict?.steps.find((s) => s.id === verdict.step)
  /** The one run that would tell more than the same once again. */
  function nextRun(p: Plan, v: Verdict): { words: string; plan: Plan } | undefined {
    const rps = Math.min(MAX_RPS, p.rps * HARDER)
    const crowdSeconds = Math.min(MAX_CLIMB_SECONDS, climbOf(p) * LONGER)
    // A load that was held back, or never left this computer, does not grow by asking for more.
    if (v.outcome === 'held' && !v.capped && rps > p.rps) return { words: t.pushHarder(rps), plan: { ...p, rps } }
    if (v.outcome === 'thin' && v.peak.rps > 0 && crowdSeconds > climbOf(p)) return { words: t.runLonger, plan: { ...p, crowdSeconds } }
    if (step?.cause !== 'unclear' || !step.triesLeft || step.passed) return
    return { words: t.checkLonger, plan: { ...p, replaySeconds: Math.min(MAX_REPLAY_SECONDS, (p.replaySeconds ?? p.base?.probe?.replaySeconds ?? REPLAY_SECONDS) * LONGER) } }
  }
  const special = base && verdict && nextRun(base, verdict)
  // Nobody gets past the step, or the server turns it down whatever the load. A login is
  // not part of the plan, so there is nothing to correct here.
  const refused = verdict?.outcome === 'bug' && verdict.fix !== undefined
  const fixable = (verdict?.outcome === 'blocked' || refused) && !step?.signIn && base

  const actions = (
    <>
      <div className="acts">
        {special && (
          <button type="button" className="btn btn--go" disabled={busy} onClick={() => void start(special.plan)}>
            {special.words}
          </button>
        )}
        {base && verdict?.outcome !== 'blocked' && (
          <button type="button" className={`btn${special || fixable ? '' : ' btn--go'}`} disabled={busy} onClick={() => void start(base, { held })}>
            {t.again_}
          </button>
        )}
        {base && (
          <button type="button" className="btn" disabled={busy} onClick={() => void change(base, held, verdict?.outcome === 'unreachable' ? 'address' : undefined)}>
            {t.change}
          </button>
        )}
        {verdict && journey && (
          <button type="button" className="btn" onClick={copyImage}>
            {t.copyImage}
          </button>
        )}
        {verdict && (
          <button type="button" className="btn" onClick={() => void copy(resultAsText(report, verdict, lang, t))}>
            {t.copyText}
          </button>
        )}
        {!isLocal(location.hostname) && (
          <button type="button" className="btn" onClick={() => void attempt(async () => copy(`${location.origin}/?share=${await shareRun(run.id)}`))}>
            {t.copyLink}
          </button>
        )}
        <a className="btn" href={reportFileUrl(run.id)} download={`tmula-${run.id}.html`}>
          {t.saveHtml}
        </a>
        <span className="acts__said" role="status">
          {said || doing}
        </span>
      </div>
      {failure && (
        <p className="note note--bad" role="alert">
          {t.failed(failure)}
        </p>
      )}
      {blocked && <StillGoing run={blocked.by} busy={doing} onStop={blocked.retry} />}
      {before && (
        <p>
          <PlaceLink to={{ at: 'run', id: run.id, vs: before.id }}>{t.compareLast}</PlaceLink>
        </p>
      )}
    </>
  )
  const fix = verdict && fixable && (
    <Fix verdict={verdict} plan={fixable} busy={busy} onStart={(p, asked) => void start(p, { asked })} onAddress={(p) => void change(p, undefined, 'address')} />
  )
  // "Push further" is all the advice there is, and the button says it already.
  const obvious = special && verdict?.outcome === 'held' && verdict.text[lang].next?.length === 1

  return <Result report={report} instead={fix || (obvious ? <></> : undefined)} actions={actions} />
}

/** The run before this one that asked the same question. */
function comparable(r: RunSummary, { run, verdict }: Report): boolean {
  const answered = (outcome?: string) => outcome === 'broke' || outcome === 'bug' || outcome === 'held'
  const same = isDemo(run.name) ? isDemo(r.name) : r.name === run.name && sameTarget(r, run)
  return r.id !== run.id && same && Date.parse(r.startedAt) < Date.parse(run.startedAt) && answered(r.outcome) && answered(verdict?.outcome)
}

interface FixProps {
  verdict: Verdict
  plan: Plan
  busy: boolean
  /** asked: what is missing could be pasted here. */
  onStart: (p: Plan, asked: boolean) => void
  onAddress: (p: Plan) => void
}

/** A step the server turns down: what it said about that, and a way to go on right here. */
function Fix({ verdict, plan, busy, onStart, onAddress }: FixProps) {
  const { t, lang } = useText()
  const step = verdict.steps.find((s) => s.id === verdict.step)
  const refused = step?.failures?.some((f) => f.status === 401 || f.status === 403)
  const fix = verdict.fix ?? (refused ? 'login' : 'request') // older results do not say
  const [draft, setDraft] = useState<Plan>({ ...plan, correcting: fix === 'request' ? step?.id : undefined })
  const template = draft.templates[draft.graph.nodes.find((n) => n.id === step?.id)?.apiTemplateId ?? '']
  if (!step || !template) return null
  const answer = step.failures?.find((f) => f.answer)?.answer
  const asked = fix === 'login' || fix === 'request'
  // Only a file holds a list of logins. One more request pasted here would be one more login
  // that everybody shares.
  const logins = fix === 'logins'
  const lacks = missing(draft)
  return (
    <form
      className="fix"
      onSubmit={(e) => {
        e.preventDefault()
        if (fix === 'address') onAddress(draft)
        else onStart(draft, asked)
      }}
    >
      <h2>{fix === 'address' || logins ? t.todo : t.fixTitle(step.label)}</h2>
      {answer && (
        <p>
          {t.serverSaid}: <q className="mono">{answer}</q>
        </p>
      )}
      {verdict.text[lang].next?.map((n) => <p key={n}>{n}</p>)}
      {asked && lacks.length > 0 && <p className="note">{t.withheld(lacks)}</p>}
      {fix === 'request' && <p>{t.fixCurl}</p>}
      {asked && <CurlBox plan={draft} onPlan={setDraft} />}
      {(fix === 'request' || (asked && isBlank(template))) && (
        <StepEditor template={template} onChange={(change) => setDraft((p) => editStep(p, step.id, change))} />
      )}
      <div className="acts">
        {!logins && (
          <button className="btn btn--go" disabled={busy}>
            {fix === 'address' ? t.fixAddress : t.fixGo}
          </button>
        )}
        {fix !== 'address' && stepsOf(draft).length > 1 && (
          <button type="button" className={`btn${logins ? ' btn--go' : ''}`} disabled={busy} onClick={() => onStart(leaveOut(draft, [step.id]), false)}>
            {t.fixSkip}
          </button>
        )}
        {verdict.outcome === 'blocked' && (
          <button type="button" className="btn" disabled={busy} onClick={() => onStart({ ...draft, keepGoing: true }, false)}>
            {t.fixIgnore}
          </button>
        )}
      </div>
    </form>
  )
}

/** Also works on a page without HTTPS, where the browser offers no clipboard. */
async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const box = document.createElement('textarea')
    box.value = text
    box.className = 'vh'
    document.body.append(box)
    box.select()
    const ok = document.execCommand('copy')
    box.remove()
    return ok
  }
}

function download(data: Blob, name: string) {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(data)
  link.download = name
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
