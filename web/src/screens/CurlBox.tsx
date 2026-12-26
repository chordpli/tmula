import { useId, useState, type Ref } from 'react'
import { fillBlanks } from '../api'
import { sentence } from '../format'
import { filled, type Change, type Plan } from '../plan'
import { useText } from '../text'
import { trouble } from '../trouble'

/**
 * Takes requests that were copied from a browser and puts them into the steps they
 * belong to. It empties itself afterwards: what was pasted is often a login.
 */
export function CurlBox({ plan, onPlan, box }: { plan: Plan; onPlan: Change; box?: Ref<HTMLTextAreaElement> }) {
  const { t, lang } = useText()
  const id = useId()
  const text = plan.pasted ?? ''
  const [news, setNews] = useState<string[]>([])
  const [failure, setFailure] = useState('')

  async function apply(curl: string) {
    setFailure('')
    if (!curl.trim()) return
    try {
      const r = await fillBlanks(plan.graph, plan.templates, curl)
      const label = (step: string) => plan.graph.nodes.find((n) => n.id === step)?.label ?? step
      const unused = r.unused ?? []
      const strangers = unused.filter((u) => !u.why).map((u) => u.request)
      const kept = Object.keys(r.kept ?? {}).filter((id) => id !== plan.correcting)
      onPlan((p) => filled(p, r))
      setNews([
        ...(r.filled.length > 0 ? [t.filled(r.filled.map(label).join(', '))] : []),
        ...(kept.length > 0 ? [t.keptAddresses(kept.map(label).join(', '))] : []),
        ...unused.flatMap((u) => (u.why ? [`${u.request}: ${sentence(u.why[lang])}`] : [])),
        ...(strangers.length > 0 ? [t.unmatched(strangers.join(', '))] : []),
      ])
    } catch (err) {
      setFailure(trouble(err, lang, t))
    }
  }

  return (
    <div className="curl">
      <label htmlFor={id} className="vh">
        {t.curlLabel}
      </label>
      <textarea
        ref={box}
        id={id}
        className="mono"
        rows={3}
        value={text}
        placeholder="curl 'http://localhost:3000/cart' -H 'Content-Type: application/json' --data-raw '{…}'"
        spellCheck={false}
        onChange={(e) => {
          const pasted = e.target.value
          onPlan((p) => ({ ...p, pasted }))
          // What was typed waits until the box is left; what was pasted is complete.
          if ((e.nativeEvent as InputEvent).inputType?.startsWith('insertFrom')) void apply(pasted)
        }}
        onBlur={() => void apply(text)}
      />
      <div role="status">
        {plan.auth.length > 0 && <p className="small">{t.filledLogin(plan.auth.join(', '))}</p>}
        {news.map((n) => (
          <p key={n} className="small">
            {n}
          </p>
        ))}
      </div>
      {failure && (
        <p className="note note--bad" role="alert">
          {t.failed(failure)}
        </p>
      )}
    </div>
  )
}
