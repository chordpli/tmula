// Where in the console one is. The address says it all, so a reload, the back button
// and a link in a chat lead to the same screen.

import { createContext, useContext, useEffect, useRef, type AnchorHTMLAttributes, type ReactNode } from 'react'

export type Place =
  | { at: 'start' }
  /** fix: what to put right there, and where the focus goes. */
  | { at: 'review'; fix?: 'address' }
  | { at: 'run'; id: string; vs?: string }
  | { at: 'runs' }
  | { at: 'shared'; token: string }

export function placeOf(search: string): Place {
  const q = new URLSearchParams(search)
  const run = q.get('run')
  const token = q.get('share')
  if (run) return { at: 'run', id: run, vs: q.get('vs') ?? undefined }
  if (token) return { at: 'shared', token }
  if (q.get('view') === 'runs') return { at: 'runs' }
  if (q.get('step') === 'review') return { at: 'review', fix: q.get('fix') === 'address' ? 'address' : undefined }
  return { at: 'start' }
}

export function addressOf(p: Place): string {
  switch (p.at) {
    case 'start':
      return '/'
    case 'review':
      return p.fix ? `/?step=review&fix=${p.fix}` : '/?step=review'
    case 'runs':
      return '/?view=runs'
    case 'run':
      return '/?' + new URLSearchParams(p.vs ? { run: p.id, vs: p.vs } : { run: p.id }).toString()
    case 'shared':
      return '/?' + new URLSearchParams({ share: p.token }).toString()
  }
}

export const GoContext = createContext<(p: Place) => void>(() => {})
export const useGo = () => useContext(GoContext)

export function PlaceLink({ to, children, ...rest }: { to: Place; children: ReactNode } & AnchorHTMLAttributes<HTMLAnchorElement>) {
  const go = useGo()
  return (
    <a
      {...rest}
      href={addressOf(to)}
      onClick={(e) => {
        // Leave "open in a new tab" to the browser.
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return
        e.preventDefault()
        go(to)
      }}
    >
      {children}
    </a>
  )
}

/**
 * The headline of a screen. It is also the title of the tab, and it takes the focus
 * when the screen changes, so that a screen reader starts to read there.
 */
export function Headline({ children, title, className = 'headline' }: { children: ReactNode; title: string; className?: string }) {
  const ref = useRef<HTMLHeadingElement>(null)
  useEffect(() => {
    document.title = `${title} · tmula`
  }, [title])
  useEffect(() => {
    // Not on the first screen: there the browser already starts at the top.
    if (moved) ref.current?.focus({ preventScroll: true })
  }, [])
  return (
    <h1 ref={ref} tabIndex={-1} className={className}>
      {children}
    </h1>
  )
}

let moved = false
export const markMoved = () => {
  moved = true
}
