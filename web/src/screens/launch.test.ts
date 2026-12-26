import { afterEach, expect, it, vi } from 'vitest'
import type { Filled, Spec } from '../api'
import { journey } from '../fixtures'
import { missing, planFrom } from '../plan'
import { launch, settled } from './launch'

afterEach(() => vi.unstubAllGlobals())

const post = { id: 'pay', protocol: 'rest', method: 'POST', path: '/pay' }
const plan = {
  ...planFrom({ graph: journey, templates: { pay: post }, start: 'visit', maxSteps: 9 }, 'access.log'),
  target: 'http://localhost:3000',
}

/** An engine that knows one login. */
function engine() {
  const asked: { path: string; body?: Spec }[] = []
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    asked.push({ path, body: init?.body ? (JSON.parse(String(init.body)) as Spec) : undefined })
    const filled: Filled = { filled: ['pay'], auth: ['Cookie'], missing: [], templates: { pay: { ...post, headers: { Cookie: 'sid=1' }, payloadTemplate: '{}' } } }
    const answers: Record<string, unknown> = { '/api/fill': filled, '/api/experiments': { id: 'exp-1' }, '/api/experiments/exp-1/run': { runId: 'run-1' } }
    return new Response(JSON.stringify(answers[path]))
  })
  return asked
}

it('reads what was typed before it starts', async () => {
  const asked = engine()
  const started = await launch(await settled({ ...plan, pasted: "curl http://localhost:3000/pay -d '{}'", withheld: ['Cookie'] }))
  expect(asked.map((a) => a.path)).toEqual(['/api/fill', '/api/experiments', '/api/experiments/exp-1/run'])
  expect(asked[1].body?.templates.pay.headers).toEqual({ Cookie: 'sid=1' })
  expect(started).toMatchObject({ runId: 'run-1', auth: ['Cookie'] })
  expect(missing(started)).toEqual([])
  expect(started.pasted).toBeUndefined()
})

it('forgets which step it was that had to be corrected', async () => {
  engine()
  expect((await settled({ ...plan, correcting: 'pay' })).correcting).toBeUndefined()
  expect((await settled({ ...plan, correcting: 'pay', pasted: 'curl …' })).correcting).toBeUndefined()
})

it('starts right away when nothing is left to read', async () => {
  const asked = engine()
  await launch(await settled({ ...plan, pasted: '  \n' }))
  expect(asked.map((a) => a.path)).toEqual(['/api/experiments', '/api/experiments/exp-1/run'])
})

it('has the engine repeat what it holds, for that has the logins', async () => {
  const asked = engine()
  expect((await launch({ ...plan, held: 'exp-1' })).runId).toBe('run-1')
  expect(asked.map((a) => a.path)).toEqual(['/api/experiments/exp-1/run'])
})
