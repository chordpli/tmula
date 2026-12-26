import { Component, type ReactNode } from 'react'
import { Headline } from './place'
import { useText } from './text'

interface Props {
  /** The address of the screen inside. Another one gets a chance of its own. */
  at?: string
  children: ReactNode
}

/** Around every screen: when one cannot be drawn it says so, instead of leaving the page blank. */
export class Caught extends Component<Props, { fault: string }> {
  state = { fault: '' }
  static getDerivedStateFromError = (err: unknown) => ({ fault: String(err) })
  componentDidUpdate({ at }: Props) {
    if (at !== this.props.at && this.state.fault) this.setState({ fault: '' })
  }
  render() {
    return this.state.fault ? <Fault what={this.state.fault} /> : this.props.children
  }
}

function Fault({ what }: { what: string }) {
  const { t } = useText()
  return (
    <>
      <Headline title={t.crashed}>{t.crashed}</Headline>
      <p className="lead">{t.crashedWhy}</p>
      <p className="mono small">{what}</p>
      {/^http/.test(location.protocol) && (
        <p>
          {/* Loads the page anew: whatever led here is gone then. */}
          <a href="/">{t.backToStart}</a>
        </p>
      )}
    </>
  )
}
