import { useState } from 'react'
import { anyGoing, isGoing, listRuns, type RunSummary } from '../api'
import { when } from '../format'
import { useLoaded } from '../loaded'
import { Headline, PlaceLink, useGo } from '../place'
import { runName, useText } from '../text'

export function Runs() {
  const { t } = useText()
  const go = useGo()
  const { value: runs, error } = useLoaded(() => listRuns(200), '', anyGoing)
  const [picked, setPicked] = useState<string[]>([])

  const pick = (id: string) => setPicked((now) => (now.includes(id) ? now.filter((x) => x !== id) : [...now, id].slice(-2)))
  const comparable = (runs ?? []).filter((r) => r.outcome).length >= 2
  return (
    <>
      <Headline title={t.runsTitle}>{t.runsTitle}</Headline>
      {!runs && <p className="lead">{error ? t.runsNotLoaded : t.loading}</p>}
      {runs?.length === 0 && (
        <>
          <p className="lead">
            {t.runsNone}. {t.runsNoneWhy}
          </p>
          <p>
            <PlaceLink to={{ at: 'start' }} className="btn btn--go">
              {t.runsAdd}
            </PlaceLink>
          </p>
        </>
      )}
      {comparable && (
        <div className="acts acts--stay">
          <button
            type="button"
            className="btn"
            disabled={picked.length !== 2}
            onClick={() => {
              const [later, earlier] = [...runs!].filter((r) => picked.includes(r.id)) // newest first
              go({ at: 'run', id: later.id, vs: earlier.id })
            }}
          >
            {t.runsCompare}
          </button>
          <span className="small">{t.runsPick}</span>
        </div>
      )}
      {runs && <RunList runs={runs} picked={comparable ? picked : undefined} onPick={pick} />}
    </>
  )
}

/** Runs with what they found, newest first. */
export function RunList({ runs, picked, onPick }: { runs: RunSummary[]; picked?: string[]; onPick?: (id: string) => void }) {
  const { t, lang } = useText()
  return (
    <ul className="runs">
      {runs.map((r) => {
        const words = r.headline?.[lang] ?? (isGoing(r) ? t.runsRunning : t.runsEnded)
        return (
          <li key={r.id}>
            {picked && (
              <input
                type="checkbox"
                aria-label={t.pick(`${words} ${when(r.startedAt)}`)}
                checked={picked.includes(r.id)}
                disabled={!r.outcome}
                onChange={() => onPick?.(r.id)}
              />
            )}
            <span className="runs__what">
              <PlaceLink to={{ at: 'run', id: r.id }}>{words}</PlaceLink>
              <span className="meta">
                {r.name && <span>{runName(r.name, t)}</span>}
                <span>{r.target}</span>
                <time dateTime={r.startedAt}>{when(r.startedAt)}</time>
              </span>
            </span>
          </li>
        )
      })}
    </ul>
  )
}
