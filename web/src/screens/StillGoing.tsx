import { PlaceLink } from '../place'
import { useText } from '../text'

/** Takes the place of the start button while another run tests the same server. busy: what is being done about it. */
export function StillGoing({ run, busy, onStop }: { run: string; busy: string; onStop: () => void }) {
  const { t } = useText()
  return (
    <div className="note note--bad" role="alert">
      <p>{t.stillGoing}</p>
      <div className="acts">
        <PlaceLink className="btn" to={{ at: 'run', id: run }}>
          {t.watchIt}
        </PlaceLink>
        <button type="button" className="btn" disabled={busy !== ''} onClick={onStop}>
          {busy || t.stopAndStart}
        </button>
      </div>
    </div>
  )
}
