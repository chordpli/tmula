import type { Lang, Report, Verdict } from '../api'
import { when } from '../format'
import { runName, type Text } from '../text'
import { beyondLimits, findingWords } from './Result'

/** The answer as plain text, for a chat or a ticket. */
export function resultAsText(report: Report, verdict: Verdict, lang: Lang, t: Text): string {
  const { run, notes = [] } = report
  const { headline, why, steps = {} } = verdict.text[lang]
  const others = verdict.steps
    .filter((s) => (s.state === 'broken' || s.state === 'failing') && !headline.includes(s.label) && !why.includes(s.label))
    .map((s) => `- ${s.label}: ${steps[s.id]}`)
  const besides = [...beyondLimits(report).map((f) => findingWords(f, lang)), ...notes.map((n) => n[lang])]
  const foot = `${t.cardFoot(runName(run.name, t), verdict.visits.total, verdict.peak)}, ${when(run.startedAt)} (tmula)`
  return [headline, why, ...others, ...besides, foot].join('\n')
}
