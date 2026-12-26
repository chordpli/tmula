import { useEffect, useRef, useState } from 'react'
import { anyGoing, EngineGone, fillBlanks, importFile, listRuns, startDemo } from '../api'
import { sentence } from '../format'
import { useLoaded } from '../loaded'
import { Headline, PlaceLink, useGo } from '../place'
import { planFrom, type Plan } from '../plan'
import { useText } from '../text'
import { trouble } from '../trouble'
import { RunList } from './Runs'

/** What the engine takes at most. Of a longer log its end is sent: the latest visits. */
const MAX_MB = 512

export function Start({ onPlan }: { onPlan: (p: Plan) => void }) {
  const { t, lang } = useText()
  const go = useGo()
  const [busy, setBusy] = useState('')
  const [problem, setProblem] = useState<{ what: string; detail: string } | null>(null)
  const [over, setOver] = useState(false)
  const [pasting, setPasting] = useState(false)
  const [pasted, setPasted] = useState('')
  const { value: recent = [] } = useLoaded(() => listRuns(3), '', anyGoing)

  // Reading takes a moment. By then the reader may have chosen another file, or gone to
  // another screen, and what comes back late must not take them away from there.
  const turn = useRef(0)
  useEffect(() => () => void turn.current++, [])

  async function prepare(doing: string, make: () => Promise<Plan>, whatFailed: string, otherwise?: string) {
    const mine = ++turn.current
    setProblem(null)
    setBusy(doing)
    try {
      const plan = await make()
      if (mine !== turn.current) return
      onPlan(plan)
      go({ at: 'review' })
    } catch (err) {
      if (mine !== turn.current) return
      setBusy('')
      if (!(err instanceof EngineGone)) setProblem({ what: whatFailed, detail: sentence(trouble(err, lang, t, otherwise)) })
    }
  }

  const read = (file: Blob, name: string) =>
    prepare(
      t.reading(name),
      async () => {
        const tail = file.size > MAX_MB << 20 && (await isPlainLog(file))
        return planFrom(await importFile(tail ? file.slice(file.size - (MAX_MB << 20)) : file), name, tail ? MAX_MB : undefined)
      },
      t.noJourney(name),
      t.unreadableFile,
    )

  const demo = () =>
    prepare(
      t.demoStarting,
      async () => {
        const { baseUrl, log, curl } = await startDemo()
        const read = await importFile(new Blob([log]))
        const { templates } = await fillBlanks(read.graph, read.templates, curl)
        return planFrom({ ...read, templates, baseUrl }, t.demoName)
      },
      t.demoFailed,
    )

  // A file that misses the box by a few pixels would otherwise replace the page.
  useEffect(() => {
    const drag = (e: DragEvent) => {
      if (!e.dataTransfer?.types.includes('Files')) return
      e.preventDefault()
      setOver(e.type !== 'dragleave' || e.relatedTarget !== null)
      if (e.type !== 'drop') return
      setOver(false)
      const file = e.dataTransfer.files[0]
      if (file) void read(file, file.name)
    }
    const kinds = ['dragover', 'dragleave', 'drop'] as const
    kinds.forEach((k) => window.addEventListener(k, drag))
    return () => kinds.forEach((k) => window.removeEventListener(k, drag))
  })

  const local = isLocal(location.hostname)
  return (
    <div className="start">
      <Headline title={t.tagline}>{t.startTitle}</Headline>
      <p className="lead">{t.startLead}</p>

      <label className={`drop${over ? ' drop--over' : ''}`}>
        <input
          type="file"
          className="vh"
          disabled={busy !== ''}
          onChange={(e) => {
            const file = e.target.files?.[0]
            e.target.value = '' // the same file can be chosen again after a mistake
            if (file) void read(file, file.name)
          }}
        />
        <strong>{busy || t.drop}</strong>
        <span>{t.dropFormats}</span>
        <span>{local ? t.staysHere : t.goesTo(location.host)}</span>
      </label>
      <p className="vh" role="status">
        {busy}
      </p>

      {problem && (
        <div className="note note--bad" role="alert">
          <p>
            <strong>{problem.what}</strong>
          </p>
          <p>{problem.detail}</p>
        </div>
      )}

      {pasting ? (
        <form
          className="pastebox"
          onSubmit={(e) => {
            e.preventDefault()
            void read(new Blob([pasted]), t.pastedName)
          }}
        >
          <label htmlFor="pasted">{t.pasteLabel}</label>
          <textarea id="pasted" className="mono" rows={8} autoFocus value={pasted} onChange={(e) => setPasted(e.target.value)} spellCheck={false} />
          <button className="btn btn--go" disabled={!pasted.trim() || busy !== ''}>
            {t.pasteGo}
          </button>
        </form>
      ) : (
        <p>
          <button type="button" className="linklike" onClick={() => setPasting(true)}>
            {t.paste}
          </button>
        </p>
      )}

      <div className="aside">
        <p>{t.demoWhy}</p>
        <button type="button" className="btn" onClick={() => void demo()} disabled={busy !== ''}>
          {t.demo}
        </button>
      </div>

      {recent.length > 0 && (
        <section>
          <h2>{t.recent}</h2>
          <RunList runs={recent} />
          <p>
            <PlaceLink to={{ at: 'runs' }}>{t.seeAll}</PlaceLink>
          </p>
        </section>
      )}
    </div>
  )
}

/** Whether the end of a file makes sense without its beginning: not for gzip, nor for one large JSON or YAML document. */
async function isPlainLog(file: Blob): Promise<boolean> {
  const head = new Uint8Array(await file.slice(0, 64 << 10).arrayBuffer())
  if (head[0] === 0x1f && head[1] === 0x8b) return false
  const first = new TextDecoder().decode(head).split('\n')[0].trim()
  if (/^(openapi|swagger)\b/.test(first)) return false
  if (!first.startsWith('{')) return true
  try {
    JSON.parse(first) // one record per line
    return true
  } catch {
    return false
  }
}

export const isLocal = (host: string) => host === 'localhost' || host.endsWith('.localhost') || /^127\./.test(host) || host === '[::1]'
