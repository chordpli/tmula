import { getSharedReport, isUnknown } from '../api'
import { useLoaded } from '../loaded'
import { Headline } from '../place'
import { useText } from '../text'
import { Result } from './Result'

/** A result somebody passed on: to read, without anything to start or stop. */
export function Shared({ token }: { token: string }) {
  const { t } = useText()
  const { value: report, error } = useLoaded(() => getSharedReport(token), token)
  if (isUnknown(error)) return <Headline title={t.linkExpired}>{t.linkExpired}</Headline>
  if (!report) return <p className="lead">{error ? t.notLoaded : t.loading}</p>
  return (
    <>
      <p className="small">{t.sharedNote}</p>
      <Result report={report} />
    </>
  )
}
