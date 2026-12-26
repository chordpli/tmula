import type { Template } from '../api'
import { isWrite } from '../plan'
import { useText } from '../text'

/** What one step sends: its address, and its body if it is a kind of request that has one. */
export function StepEditor({ template, onChange }: { template: Template; onChange: (c: { path?: string; payloadTemplate?: string }) => void }) {
  const { t } = useText()
  return (
    <span className="stop__edit">
      <label>
        {t.address}
        <input className="mono" value={template.path} onChange={(e) => onChange({ path: e.target.value })} spellCheck={false} />
      </label>
      {isWrite(template) && (
        <label>
          {t.body}
          <textarea
            className="mono"
            rows={4}
            value={template.payloadTemplate ?? ''}
            onChange={(e) => onChange({ payloadTemplate: e.target.value })}
            spellCheck={false}
            placeholder='{"sku": 1, "qty": 1}'
          />
          <small>{t.eachOwn}</small>
        </label>
      )}
    </span>
  )
}
