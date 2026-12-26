import { useCallback, useEffect, useState, useSyncExternalStore, type ReactNode } from 'react'
import { engine, type Lang } from './api'
import { Caught } from './Caught'
import { addressOf, GoContext, markMoved, PlaceLink, placeOf, type Place } from './place'
import { changed, keep, restore, type Change, type Plan } from './plan'
import { Logo } from './rail/Rail'
import { Review } from './screens/Review'
import { Run } from './screens/Run'
import { Runs } from './screens/Runs'
import { Shared } from './screens/Shared'
import { Start } from './screens/Start'
import { firstLang, LangContext, rememberLang, useText } from './text'

export default function App() {
  const [place, setPlace] = useState<Place>(() => placeOf(location.search))
  const [plan, setPlan] = useState<Plan | null>(restore)

  useEffect(() => {
    const back = () => {
      markMoved()
      setPlace(placeOf(location.search))
    }
    window.addEventListener('popstate', back)
    return () => window.removeEventListener('popstate', back)
  }, [])

  const go = useCallback((to: Place) => {
    markMoved()
    history.pushState(null, '', addressOf(to))
    setPlace(to)
    window.scrollTo(0, 0)
  }, [])

  const change = useCallback<Change>((f) => setPlan((p) => p && changed(p, f)), [])
  useEffect(() => {
    if (plan) keep(plan)
  }, [plan])

  let screen: ReactNode
  if (place.at === 'run') screen = <Run key={place.id} id={place.id} vs={place.vs} plan={plan} onPlan={setPlan} />
  else if (place.at === 'runs') screen = <Runs />
  else if (place.at === 'shared') screen = <Shared token={place.token} />
  else if (place.at === 'review' && plan) screen = <Review plan={plan} onPlan={change} fix={place.fix} />
  else screen = <Start onPlan={setPlan} />

  return (
    <GoContext.Provider value={go}>
      <Frame nav>
        <Caught at={addressOf(place)}>{screen}</Caught>
      </Frame>
    </GoContext.Provider>
  )
}

/** The top line and the language, around every screen and around a saved result. */
export function Frame({ children, nav }: { children: ReactNode; nav?: boolean }) {
  const [lang, setLang] = useState<Lang>(firstLang)
  useEffect(() => {
    document.documentElement.lang = lang
  }, [lang])
  const pick = (l: Lang) => {
    rememberLang(l)
    setLang(l)
  }
  return (
    <LangContext.Provider value={lang}>
      <Top nav={nav} onLang={pick} />
      {nav && <EngineBanner />}
      <main className="page">{children}</main>
    </LangContext.Provider>
  )
}

function Top({ nav, onLang }: { nav?: boolean; onLang: (l: Lang) => void }) {
  const { t, lang } = useText()
  const other: Lang = lang === 'ko' ? 'en' : 'ko'
  const name = (
    <>
      <Logo />
      <span className="top__name">tmula</span>
    </>
  )
  return (
    <header className="top">
      {nav ? (
        <PlaceLink to={{ at: 'start' }} className="top__home">
          {name}
        </PlaceLink>
      ) : (
        <span className="top__home">{name}</span>
      )}
      <nav className="top__nav">
        {nav && <PlaceLink to={{ at: 'runs' }}>{t.pastRuns}</PlaceLink>}
        <button type="button" className="linklike" lang={other} onClick={() => onLang(other)}>
          {t.otherLanguage}
        </button>
      </nav>
    </header>
  )
}

function EngineBanner() {
  const { t } = useText()
  const gone = useSyncExternalStore(engine.watch, engine.isGone, () => false)
  useEffect(() => {
    if (!gone) return
    const timer = setInterval(() => void engine.retry(), 2000)
    return () => clearInterval(timer)
  }, [gone])
  if (!gone) return null
  return (
    <p className="banner" role="alert">
      {t.engineGone}{' '}
      <button type="button" className="linklike" onClick={() => void engine.retry()}>
        {t.reconnect}
      </button>
    </p>
  )
}
