import { useEffect, useMemo, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { anyGoing, ApiError, checkTarget, endRun, isGoing, listRuns, type TargetCheck } from '../api'
import { percent, times } from '../format'
import { JourneyMap, type MapStop } from '../JourneyMap'
import { useLoaded } from '../loaded'
import { Headline, useGo } from '../place'
import { editStep, firstRead, gapIn, hasLogin, holes, hostOf, isBlank, isWrite, journeyOf, leaveOut, madeUp, MAX_RPS, minutesOf, missing, newsOf, peopleAt, pushes, putBack, rateOf, sameServer, stepsOf, type Change, type Plan } from '../plan'
import type { Row } from '../rail/layout'
import { useText, type Text } from '../text'
import { trouble } from '../trouble'
import { CurlBox } from './CurlBox'
import { launch, settled } from './launch'
import { StepEditor } from './StepEditor'
import { StillGoing } from './StillGoing'

interface Props {
  plan: Plan
  onPlan: Change
  /** What was wrong with the plan when it was run. */
  fix?: 'address'
}

/** What the target answered, and to which address. */
type Check = TargetCheck & { path: string }

/** Fewer visits than this leave the paths to chance. */
const ENOUGH_VISITS = 30
const MOST_FAILING = 3
/** A run that is still going is among the latest. */
const LATEST_RUNS = 20
/** Long enough to finish typing an address. */
const PAUSE_MS = 600

export function Review({ plan, onPlan, fix }: Props) {
  const { t } = useText()
  const { graph, start } = plan
  const journey = useMemo(() => journeyOf({ graph, start } as Plan), [graph, start])
  const [editing, setEditing] = useState('')
  const [check, setCheck] = useState<Check | null>(null)
  const steps = stepsOf(plan)
  const blanks = steps.filter((s) => isBlank(s.template)).length
  const lacks = missing(plan)

  // The run that tests the same server right now, as the list says or as the engine
  // answered to the start of another one.
  const [inTheWay, setInTheWay] = useState('')
  const { value: runs } = useLoaded(() => listRuns(LATEST_RUNS), `${check?.url} ${inTheWay}`, anyGoing)
  const over = runs?.some((r) => r.id === inTheWay && !isGoing(r))
  const going = runs?.find((r) => isGoing(r) && sameServer(r.target, plan.target))?.id ?? (over ? '' : inTheWay)

  const stops: Record<string, MapStop> = {}
  for (const n of graph.nodes) {
    const template = n.apiTemplateId ? plan.templates[n.apiTemplateId] : undefined
    if (template) stops[n.id] = plan.skip.includes(n.id) ? { state: 'off' } : { state: 'plan' }
  }

  const controls = (row: Row) => {
    const off = plan.skip.includes(row.id)
    const step = steps.find((s) => s.id === row.id)
    const template = plan.templates[graph.nodes.find((n) => n.id === row.id)?.apiTemplateId ?? '']
    const gap = template && gapIn(template)
    // What stays out unless somebody puts it back, so it says why.
    const caution = gap ? t.hasGap(gap) : off && (plan.deletes?.includes(row.id) || template?.method === 'DELETE') ? t.deletes : ''
    return (
      <>
        <span className="stop__acts">
          {!off && (
            <button type="button" className="linklike" aria-expanded={editing === row.id} onClick={() => setEditing(editing === row.id ? '' : row.id)}>
              {editing === row.id ? t.done : t.edit}
              <span className="vh"> {row.label}</span>
            </button>
          )}
          <button
            type="button"
            className="linklike"
            onClick={() => {
              onPlan((p) => (off ? putBack(p, row.id) : leaveOut(p, [row.id])))
              if (off && gap) setEditing(row.id)
            }}
          >
            {off ? t.putBack : t.leaveOut}
            <span className="vh"> {row.label}</span>
          </button>
        </span>
        {off && caution && <span className="stop__more">{caution}</span>}
        {step && editing !== row.id && (
          <span className="stop__more">
            {caution && <em>{caution}</em>}
            {isBlank(step.template) && <em>{t.noBody}</em>}
            {step.template.seen && Object.keys(step.template.seen).length > 1 && <span>{t.inputs(Object.keys(step.template.seen).length)}</span>}
            {row.again >= 0.05 && <span>{t.again(percent(row.again))}</span>}
          </span>
        )}
        {step && editing === row.id && (
          <StepEditor template={step.template} onChange={(change) => onPlan((p) => editStep(p, row.id, change))} />
        )}
      </>
    )
  }

  const loggedIn = hasLogin(plan)
  const wants = blanks > 0 || lacks.length > 0 || (!loggedIn && check !== null && newsOf(check) === 'login')
  // It opens by itself, but only the reader closes it: what it says about the pasted
  // requests has to stay where it is.
  const [open, setOpen] = useState(wants)
  useEffect(() => {
    if (wants) setOpen(true)
  }, [wants])
  const box = useRef<HTMLTextAreaElement>(null)
  function askAgain() {
    flushSync(() => setOpen(true)) // nothing in a closed box can have the focus
    box.current?.focus()
  }

  return (
    <div className="review">
      <div className="review__what">
        <Headline title={t.reviewTitle(steps.length)}>{t.reviewTitle(steps.length)}</Headline>
        <Learned plan={plan} lacks={lacks} going={Boolean(going)} />
        <details className="blanks" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
          <summary>{blanks > 0 ? t.blanksTitle(blanks) : lacks.length > 0 ? t.blanksAgain : loggedIn ? t.blanksMore : t.blanksNone}</summary>
          {blanks > 0 && <p>{t.blanksWhy}</p>}
          <p>{t.blanksHow}</p>
          <p>{t.blanksLogin}</p>
          <CurlBox plan={plan} onPlan={onPlan} box={box} />
          {blanks > 0 && <p className="small">{t.blanksOptional}</p>}
        </details>
        <JourneyMap journey={journey} stops={stops} controls={controls} />
      </div>
      <Launch plan={plan} onPlan={onPlan} fix={fix} check={check} onCheck={setCheck} loggedIn={loggedIn} going={going} onInTheWay={setInTheWay} onHole={askAgain} />
    </div>
  )
}

/** Where the journey comes from, and what was left out of it. */
function Learned({ plan, lacks, going }: { plan: Plan; lacks: string[]; going: boolean }) {
  const { t, lang } = useText()
  const { stats, sites = [], tailMb, secrets, forgot } = plan
  const people = madeUp(plan)
  // Of a log, less than a hundredth is not worth a word: some robots make up names.
  const all = sites.reduce((n, s) => n + s.requests, 0)
  const mixed = sites.length > 1 && (!stats || 100 * (all - sites[0].requests) >= all)
  const about = (
    <>
      {mixed && <p className="note">{t.severalSites(sites.map((s) => s.name))}</p>}
      {people.length > 0 && <p className="note">{t.madeUp(people)}</p>}
      {secrets && secrets.length > 0 && <p className="note">{t.recordedLogin(secrets.join(', '))}</p>}
      {lacks.length > 0 ? <p className="note">{t.withheld(lacks)}</p> : forgot && <p className="note">{t.forgotten}</p>}
    </>
  )
  if (!stats) {
    return (
      <>
        {!going && <p className="lead">{t.nothingSent}</p>}
        {about}
      </>
    )
  }
  const { assets = 0, checks = 0, bots = 0, neverWorked = 0, deletes = 0, otherSites = 0, unreadable = 0 } = stats
  const left = [
    [assets, t.leftAssets],
    [checks, t.leftChecks],
    [bots, t.leftBots],
    [neverWorked, t.leftNeverWorked],
    [deletes, (n: number) => t.leftDeletes(n, stats.deleting ?? [])],
    [otherSites, t.leftSites],
    [unreadable, t.leftUnreadable],
    [stats.skipped - assets - checks - bots - neverWorked - deletes - otherSites - unreadable, t.leftOther],
    [stats.droppedEndpoints, t.leftRare],
  ] as const
  const out = left.flatMap(([n, say]) => (n > 0 ? [say(n)] : []))
  const caution = [
    stats.oneClient && t.oneClient,
    stats.botsKept && t.botsKept,
    !stats.oneClient && stats.sessions < ENOUGH_VISITS && t.fewVisits(stats.sessions),
    stats.truncated && t.truncated,
    tailMb && t.tailOnly(tailMb),
  ].filter((x): x is string => Boolean(x))
  return (
    <>
      <p className="lead">
        {t.learnedFrom(stats.sessions, stats.requests)} {!going && t.nothingSent}
      </p>
      {out.length > 0 && (
        <p className="small">
          {t.leftOut}: {out.join(', ')}
        </p>
      )}
      {stats.failing?.length ? (
        <div className="note">
          {t.failedBefore}
          <ul className="lines">
            {stats.failing.slice(0, MOST_FAILING).map((f) => (
              <li key={`${f.method} ${f.path}`}>
                <code>
                  {f.method} {f.path}
                </code>{' '}
                {t.failedOf(f.failed, f.total, f.status)}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {caution.map((c) => (
        <p key={c} className="note">
          {c}
        </p>
      ))}
      {about}
      {stats.unreadable && stats.skippedSamples?.length ? (
        <details className="small">
          <summary>{t.unreadableLines}</summary>
          <ul className="lines">
            {stats.skippedSamples.map((l, i) => (
              <li key={i}>
                <code>
                  {l.line}: {l.text}
                </code>{' '}
                {l.reason?.[lang]}
              </li>
            ))}
          </ul>
        </details>
      ) : null}
    </>
  )
}

interface LaunchProps extends Props {
  check: Check | null
  onCheck: (c: Check | null) => void
  loggedIn: boolean
  /** The run that tests the same server right now. */
  going?: string
  onInTheWay: (run: string) => void
  /** A value that was not stored has to be given again first. */
  onHole: () => void
}

/** Target, push and the one button. */
function Launch({ plan, onPlan, fix, check, onCheck, loggedIn, going, onInTheWay, onHole }: LaunchProps) {
  const { t, lang } = useText()
  const go = useGo()
  const [busy, setBusy] = useState<'' | 'checking' | 'stopping' | 'starting'>('')
  const [failure, setFailure] = useState('')
  const [live, setLive] = useState<boolean | null>(null) // whether real customers use the target
  const field = useRef<HTMLInputElement>(null)
  const question = useRef<HTMLInputElement>(null)
  const number = useRef<HTMLInputElement>(null)
  // The check that is under way or done, and what it was about. Clicking the button
  // takes the focus off the field, which starts a check; the click then waits for it.
  const last = useRef<{ about: string; answer: Promise<TargetCheck | null> } | null>(null)
  const path = firstRead(plan)
  const about = (target: string, trust: boolean) => `${trust} ${target} ${path}`

  function look(target: string, trust: boolean): Promise<TargetCheck | null> {
    if (!target.trim()) return Promise.resolve(null)
    if (last.current?.about === about(target, trust)) return last.current.answer
    setBusy('checking')
    setFailure('')
    const answer = checkTarget(target, path, trust)
      .then((c) => {
        if (last.current !== mine) return null // the address changed meanwhile
        onCheck({ ...c, path })
        if (c.ok && c.url !== target) {
          mine.about = about(c.url, trust)
          onPlan((p) => ({ ...p, target: c.url })) // "localhost:3000" got its http://
        }
        return c
      })
      .catch((err: unknown) => {
        last.current = null
        setFailure(trouble(err, lang, t))
        return null
      })
      .finally(() => setBusy(''))
    const mine = { about: about(target, trust), answer }
    last.current = mine
    return answer
  }

  // An address that came with the plan has to be looked at as well. And once more when
  // visitors begin somewhere else, because the answer was about where they began before.
  useEffect(() => {
    const timer = setTimeout(() => void look(field.current!.value, plan.trust), last.current ? PAUSE_MS : 0)
    return () => clearTimeout(timer)
  }, [path])
  useEffect(() => {
    if (fix === 'address') field.current?.focus()
  }, [fix])

  function change(target: string, trust = plan.trust) {
    last.current = null
    onCheck(null)
    onInTheWay('')
    if (target !== plan.target) setLive(null)
    onPlan((p) => ({ ...p, target, trust }))
  }

  const choices = pushes(plan)
  const [own, setOwn] = useState(() => !choices.some((c) => c.rps === plan.rps))
  const [typed, setTyped] = useState(String(plan.rps))
  const noRate = own && rateOf(typed) === undefined
  const setRps = (rps: number) => onPlan((p) => ({ ...p, rps }))

  const empty = stepsOf(plan).length === 0
  const starting = useRef(false) // a second click comes before the button is disabled
  async function begin(stopFirst?: string) {
    if (starting.current || empty) return
    starting.current = true
    try {
      if (check?.ok === false) last.current = null // it may be running by now
      const c = await look(plan.target, plan.trust)
      if (!c?.ok) return field.current?.focus()
      if (!c.local && live === null) return question.current?.focus()
      if (noRate) return number.current?.focus()
      setFailure('')
      const ready = await settled({ ...plan, target: c.url })
      if (holes(ready).length > 0) {
        onPlan(() => ready)
        return onHole()
      }
      if (stopFirst) {
        setBusy('stopping')
        await endRun(stopFirst)
      }
      setBusy('starting')
      const started = await launch(ready)
      onPlan(() => started)
      go({ at: 'run', id: started.runId })
    } catch (err) {
      if (err instanceof ApiError && err.run) onInTheWay(err.run)
      else setFailure(trouble(err, lang, t))
      setBusy('')
    } finally {
      starting.current = false
    }
  }

  const writes = stepsOf(plan).filter((s) => isWrite(s.template))
  const host = hostOf(plan.target)
  const people = (rps: number) => {
    const n = peopleAt(plan, rps)
    return n === undefined ? [] : [t.people(n)]
  }
  const asks = check?.ok && !check.local
  const doing = busy === 'stopping' ? t.stopping : busy === 'starting' ? t.starting : ''

  return (
    <form
      className="launch"
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        void begin()
      }}
    >
      <div className="field">
        <label htmlFor="target">{t.where}</label>
        <input
          ref={field}
          id="target"
          className="mono"
          type="url"
          autoComplete="url"
          autoCapitalize="off"
          spellCheck={false}
          placeholder="http://localhost:3000"
          aria-describedby="target-news"
          aria-invalid={check?.ok === false}
          value={plan.target}
          onChange={(e) => change(e.target.value)}
          onBlur={() => void look(plan.target, plan.trust)}
        />
        <div id="target-news" role="status">
          {check?.path === path ? <News check={check} loggedIn={loggedIn} t={t} /> : <p className="small">{check || busy === 'checking' ? t.checking : t.whereHint}</p>}
        </div>
        {check?.suggest && (
          <button type="button" className="btn" onClick={() => { change(check.suggest!); void look(check.suggest!, plan.trust) }}>
            {t.useInstead(check.suggest)}
          </button>
        )}
        {(plan.trust || check?.problem === 'tls') && (
          <label className="check">
            <input type="checkbox" checked={plan.trust} onChange={(e) => { change(plan.target, e.target.checked); void look(plan.target, e.target.checked) }} />
            <span>{t.trustCertificate}</span>
          </label>
        )}
      </div>

      {asks && (
        <fieldset className="field field--ask">
          <legend>{t.realQuestion(host)}</legend>
          {[false, true].map((yes) => (
            <label key={String(yes)} className="check">
              <input ref={yes ? undefined : question} type="radio" name="live" checked={live === yes} onChange={() => setLive(yes)} />
              <span>{yes ? t.realYes : t.realNo}</span>
            </label>
          ))}
          {live && (
            <>
              <p className="small">{t.realWarn}</p>
              {writes.length > 0 && (
                <button type="button" className="btn" onClick={() => onPlan((p) => leaveOut(p, writes.map((s) => s.id)))}>
                  {t.skipWrites(writes.length)}
                </button>
              )}
            </>
          )}
        </fieldset>
      )}

      <fieldset className="field">
        <legend>{t.push}</legend>
        {choices.map((c) => (
          <label key={c.rps} className="check">
            <input type="radio" name="push" checked={!own && plan.rps === c.rps} onChange={() => { setOwn(false); setRps(c.rps) }} />
            <span>
              {c.times === undefined ? t.pushPlain(c.rps) : c.times === 1 ? t.pushUsual : t.pushTimes(c.times)}
              <small>{[...(c.times === undefined ? [] : [t.pushPlain(c.rps)]), ...people(c.rps)].join(', ')}</small>
            </span>
          </label>
        ))}
        <label className="check">
          <input type="radio" name="push" checked={own} onChange={() => { setOwn(true); setTyped(String(plan.rps)) }} />
          <span>{t.pushOwn}</span>
        </label>
        {own && (
          <p className="own">
            <input
              ref={number}
              type="number"
              min={1}
              max={MAX_RPS}
              aria-label={t.pushUnit}
              aria-invalid={noRate}
              value={typed}
              onChange={(e) => {
                setTyped(e.target.value)
                const rps = rateOf(e.target.value)
                if (rps !== undefined) setRps(rps)
              }}
              onBlur={() => !noRate && setTyped(String(plan.rps))}
            />
            <small>
              {[t.pushUnit, ...(noRate ? [] : [...(plan.busiestRps && plan.busiestRps >= 1 ? [times(plan.rps / plan.busiestRps, lang)] : []), ...people(plan.rps)])].join(', ')}
            </small>
          </p>
        )}
      </fieldset>

      <p className="small">{empty ? t.goNeedsStep : !plan.target ? t.goNeedsTarget : noRate ? t.goNeedsRate : t.promise(host, plan.rps, minutesOf(plan))}</p>
      {going ? (
        <StillGoing run={going} busy={doing} onStop={() => void begin(going)} />
      ) : (
        <button className="btn btn--go btn--wide" disabled={doing !== '' || empty || (asks && live === null)}>
          {doing || (live ? t.goAnyway : t.go)}
        </button>
      )}
      {asks && live === null && <p className="small">{t.goNeedsAnswer}</p>}
      {failure && (
        <p className="note note--bad" role="alert">
          {t.failed(failure)}
        </p>
      )}
    </form>
  )
}

/** What the check of the target found, in a sentence. */
function News({ check, loggedIn, t }: { check: Check; loggedIn: boolean; t: Text }) {
  const status = check.status ?? 0
  const request = `GET ${check.path}`
  switch (newsOf(check)) {
    case 'silent':
      return <p className="note note--bad">{t.problem(check.problem ?? 'other')}</p>
    case 'missing':
      return <p className="note">{t.answered404(request)}</p>
    case 'login':
      return loggedIn ? <p className="small">{t.answeredLoggedIn(request, status)}</p> : <p className="note">{t.answeredLogin(request, status)}</p>
    case 'error':
      return <p className="note">{t.answered5xx(request, status)}</p>
    case 'fine':
      return <p className="small">{t.answered(request, status, check.latencyMs ?? 0)}</p>
  }
}
