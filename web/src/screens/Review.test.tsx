import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import type { Imported } from '../api'
import { journey } from '../fixtures'
import { planFrom } from '../plan'
import { LangContext } from '../text'
import { Review } from './Review'

const show = (stats: Imported['stats'], lang: 'en' | 'ko', sites?: Imported['sites']) =>
  renderToStaticMarkup(
    <LangContext.Provider value={lang}>
      <Review plan={planFrom({ graph: journey, templates: {}, start: 'visit', maxSteps: 20, stats, sites }, 'access.log')} onPlan={() => {}} />
    </LangContext.Provider>,
  ).replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ')

it('accounts for every line of the log', () => {
  const stats = { requests: 900, sessions: 300, clients: 250, skipped: 100, assets: 60, checks: 20, bots: 5, neverWorked: 4, deletes: 3, otherSites: 1, unreadable: 2, droppedEndpoints: 0 }
  expect(show(stats, 'en')).toContain('60 images and scripts, 20 health checks, 5 requests from bots, 4 requests that never worked, 3 requests to delete something, 1 request to another site, 2 unreadable lines, 5 technical requests')
  const deleting = ['DELETE /cart/{id}', 'POST /leave/apply', 'DELETE /c', 'DELETE /d']
  expect(show({ ...stats, deleting }, 'en')).toContain('3 requests to delete something (DELETE /cart/{id}, POST /leave/apply, DELETE /c and 1 more), 1 request to another')
  expect(show({ ...stats, deleting: deleting.slice(0, 2) }, 'ko')).toContain('삭제 요청 3건(DELETE /cart/{id}, POST /leave/apply), 다른')
})

it('says whose journey it is when there are several sites in the file', () => {
  const sites = [{ name: 'shop.example', requests: 990 }, { name: 'admin.example', requests: 6 }, { name: 'a.example', requests: 2 }, { name: 'b.example', requests: 1 }, { name: 'c.example', requests: 1 }]
  const stats = { requests: 990, sessions: 300, clients: 250, skipped: 10, otherSites: 10, droppedEndpoints: 0 }
  expect(show(stats, 'en', sites)).toContain('requests to 5 sites, and this is the journey on shop.example. Left out: admin.example, a.example, b.example and 1 more.')
  expect(show(stats, 'ko', sites.slice(0, 2))).not.toContain('--site') // some robots make up names
  expect(show(undefined, 'ko', sites.slice(0, 2))).toContain('사이트 2곳의 요청이 섞여 있어서 shop.example의 여정만 담았어요. 뺀 곳: admin.example.') // of a recording every request counts
})

it('says that nobody real is asked for', () => {
  const stats = { requests: 900, sessions: 300, clients: 250, skipped: 0, droppedEndpoints: 0 }
  const user = { id: 'user', protocol: 'rest', method: 'GET', path: '/users/{id}', seen: { '/users/17': 3, '/users/someone@example.com': 2 } }
  const page = (lang: 'en' | 'ko', learned?: Imported['stats']) =>
    renderToStaticMarkup(
      <LangContext.Provider value={lang}>
        <Review plan={planFrom({ graph: journey, templates: { user }, start: 'visit', maxSteps: 20, stats: learned }, 'access.log')} onPlan={() => {}} />
      </LangContext.Provider>,
    )
  expect(page('en', stats)).toContain('It asks for someone@example.com instead.')
  expect(page('ko', stats)).toContain('시험에는 지어낸 값(someone@example.com)을 써요.')
  expect(page('en')).not.toContain('instead.') // of an API description it is the example its author gave
  expect(show(stats, 'en')).not.toContain('The log names real people')
})

it('tells what was failing already, before anything is sent', () => {
  const failing = [1, 2, 3, 4].map((n) => ({ method: 'GET', path: `/items/${n}`, status: 500, failed: 61, total: 62 }))
  const stats = { requests: 900, sessions: 300, clients: 250, skipped: 0, droppedEndpoints: 0, failing }
  expect(show(stats, 'en')).toContain('Already failing while the log was written GET /items/1 500 in 61 of 62')
  expect(show(stats, 'ko')).toContain('로그에 이미 실패로 남아 있던 요청 GET /items/1 62건 중 61건이 500')
  expect(show(stats, 'en')).not.toContain('/items/4')
  expect(show({ ...stats, failing: undefined }, 'en')).not.toContain('Already failing')
})
