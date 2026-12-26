import { describe, expect, it } from 'vitest'
import { broke, load, step, verdict } from '../fixtures'
import { texts } from '../text'
import { pushedDifferently, sameTarget, whatChanged } from './Compare'

const t = texts.en
const bug = verdict({ outcome: 'bug', step: 'cart' })
const refused = verdict({ outcome: 'bug', step: 'cart', fix: 'request' })
const blocked = verdict({ outcome: 'blocked', step: 'pay', peak: load(0), steps: [step('cart'), step('pay', { state: 'blocked' })] })

/** Every step was answered, with one and the same page. */
const onePage = verdict({ outcome: 'blocked', step: 'browse', fix: 'address', peak: load(0) })

const without = (id: string) => verdict({ steps: verdict().steps.filter((s) => s.id !== id) })

/** Every load of these runs was the same from the first second to the last. */
const fromStart = broke(40)
fromStart.steps[4].fromStart = true
const atOnce = verdict({ peak: { ...load(100), atOnce: 100 } })
const forAWhile = broke(40)
forAWhile.steps[4].passed = 12
const maybeBug = broke(13)
maybeBug.steps[4].cause = 'unclear'

describe('what changed between two runs', () => {
  it.each([
    ['the limit rose', broke(40), broke(70), t.compareTitle(40, 70)],
    ['the limit fell', broke(70), broke(40), t.compareTitle(70, 40)],
    ['the limit moved by less than a load level', broke(40), broke(44), t.compareSame],
    ['nothing breaks any more', broke(40), verdict(), t.compareFixed(80)],
    ['neither could tell', verdict({ outcome: 'unsure' }), verdict({ outcome: 'unsure' }), t.compareOther],
    ['the later one could not tell', broke(40), verdict({ outcome: 'unsure' }), t.compareOther],
    ['it broke, but was not pushed as far this time', broke(40), verdict({ peak: load(30) }), t.compareOther],
    ['it breaks now', verdict(), broke(40), t.compareBroken('POST /pay')],
    ['it breaks where nobody had pushed before', verdict({ peak: load(20) }), broke(40), t.compareOther],
    ['a bug is gone', bug, verdict(), t.compareBugGone('POST /cart')],
    ['a bug showed up', verdict(), bug, t.compareBugNew('POST /cart')],
    ['the server takes the requests now', refused, verdict(), t.compareAccepted('POST /cart')],
    ['the server refuses the requests now', verdict(), refused, t.compareRefused('POST /cart')],
    ['a bug showed up behind the refusals', refused, bug, t.compareOther],
    ['visitors get through now', blocked, verdict(), t.compareUnblocked('POST /pay')],
    ['nobody gets through any more', broke(40), blocked, t.compareBlocked('POST /pay')],
    ['still nobody gets through', blocked, blocked, t.compareSame],
    ['another server answers at that address now', verdict(), onePage, t.compareOther],
    ['the right server is there again', onePage, verdict(), t.compareOther],
    ['it held twice', verdict(), verdict(), t.compareSame],
    ['it failed from the start twice, which shows no limit', fromStart, fromStart, t.compareOther],
    ['all came at once', atOnce, atOnce, t.compareOther],
    ['it coped with the same load a little later', forAWhile, broke(70), t.compareOther],
    ['what broke may have been a bug', maybeBug, broke(43), t.compareOther],
    ['what broke may have been the bug that is found now', maybeBug, verdict({ outcome: 'bug', step: 'pay' }), t.compareOther],
    ['the step that broke was left out', broke(40), without('pay'), t.compareLeftOut('POST /pay')],
    ['the step with the bug was left out', bug, without('cart'), t.compareLeftOut('POST /cart')],
    ['the step that stopped everybody was left out', blocked, without('pay'), t.compareLeftOut('POST /pay')],
    ['the step that breaks was not in the run before', without('pay'), broke(40), t.compareOther],
    ['the step with the bug was not in the run before', without('cart'), bug, t.compareOther],
  ])('%s', (_, was, is, words) => {
    expect(whatChanged(was, is, t)).toBe(words)
  })
})

it('tells whether the loads were different, by what was asked for', () => {
  const run = (asked: number | undefined, peak: number) => verdict({ asked, peak: load(peak) })
  expect(pushedDifferently(run(50, 49.3), run(50, 55.3))).toBe(false) // the same plan twice
  expect(pushedDifferently(run(50, 50), run(200, 200))).toBe(true)
  expect(pushedDifferently(run(50, 50), run(50, 30))).toBe(true) // the second one was called off
  expect(pushedDifferently(run(50, 0), run(200, 200))).toBe(false) // one sent no load
  expect(pushedDifferently(run(undefined, 50), run(50, 60))).toBe(true) // from an older version
})

it('knows the sample shop at any address, and every other server by its own', () => {
  const run = (name: string, target: string) => ({ name, target })
  expect(sameTarget(run(texts.en.demoName, 'http://127.0.0.1:1'), run(texts.ko.demoName, 'http://127.0.0.1:2'))).toBe(true)
  expect(sameTarget(run('a.log', 'http://127.0.0.1:1'), run('a.log', 'http://127.0.0.1:2'))).toBe(false)
  expect(sameTarget(run('a.log', 'http://127.0.0.1:1'), run('b.log', 'http://localhost:1'))).toBe(true)
})
