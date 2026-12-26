import type { Report } from '../api'
import { Frame } from '../App'
import { Caught } from '../Caught'
import { when } from '../format'
import { useText } from '../text'
import { Result } from './Result'

/** A result that somebody saved as a file. */
export function Saved({ report }: { report: Report }) {
  return (
    <Frame>
      <Caught>
        <Note report={report} />
        <Result report={report} />
      </Caught>
    </Frame>
  )
}

function Note({ report }: { report: Report }) {
  const { t } = useText()
  return <p className="small">{t.savedNote(when(report.run.startedAt))}</p>
}
