import { describe, expect, it } from 'vitest'
import { foldQuiet, layoutRail, type Journey } from './layout'

const step = (id: string) => ({ id, apiTemplateId: `t_${id}`, label: id.toUpperCase() })
const edge = (from: string, to: string, weight: number) => ({ from, to, weight })

// The journey of the sample shop: people come in at four places.
const shop: Journey = {
  start: 'visit',
  nodes: [{ id: 'visit' }, ...['browse', 'search', 'product', 'category', 'cart', 'checkout'].map(step), { id: 'exit' }],
  edges: [
    edge('visit', 'browse', 0.65), edge('visit', 'category', 0.06), edge('visit', 'product', 0.14), edge('visit', 'search', 0.15),
    edge('browse', 'category', 0.48), edge('browse', 'product', 0.13), edge('browse', 'search', 0.32), edge('browse', 'exit', 0.07),
    edge('category', 'product', 0.84), edge('category', 'search', 0.05), edge('category', 'exit', 0.11),
    edge('search', 'product', 0.75), edge('search', 'search', 0.11), edge('search', 'exit', 0.14),
    edge('product', 'cart', 0.44), edge('product', 'product', 0.22), edge('product', 'category', 0.11), edge('product', 'exit', 0.23),
    edge('cart', 'checkout', 0.77), edge('cart', 'category', 0.08), edge('cart', 'exit', 0.15),
    edge('checkout', 'exit', 0.98), edge('checkout', 'browse', 0.02),
  ],
}

describe('layoutRail', () => {
  const { rows, sides } = layoutRail(shop)
  const row = (id: string) => rows.find((r) => r.id === id)!

  it('puts what most visitors do on the main line, in order', () => {
    expect(rows.filter((r) => r.lane === 0).map((r) => r.id)).toEqual(['visit', 'browse', 'category', 'product', 'cart', 'checkout'])
  })

  it('numbers the steps and leaves out where visits begin and end', () => {
    expect(rows.map((r) => r.n)).toEqual([0, 1, 2, 3, 4, 5, 6])
    expect(rows.some((r) => r.id === 'exit')).toBe(false)
    expect(row('browse').label).toBe('BROWSE')
  })

  it('draws the way over the search as a side line that comes back', () => {
    expect(sides).toHaveLength(1)
    expect(sides[0]).toMatchObject({ from: 'browse', to: 'product', stops: ['search'], lane: 1, drawn: true })
    expect(row('browse').opens).toEqual([[0, 1]])
    expect(row('product').closes).toEqual([[1, 0]])
    expect(row('category').pass.length + row('search').pass.length).toBe(1) // whichever is not on it is passed by
  })

  it('counts visitors, not visits', () => {
    expect(row('browse').reach).toBeGreaterThan(0.65)
    expect(row('product').reach).toBeLessThan(1)
    expect(row('product').again).toBeCloseTo(0.22, 5)
    // cart is only reached through a product, checkout only through the cart
    expect(row('checkout').reach).toBeLessThan(row('cart').reach)
  })

  it('survives a loop with no way out and a start that is unknown', () => {
    const loop: Journey = { start: 'a', nodes: ['a', 'b'].map(step), edges: [edge('a', 'b', 1), edge('b', 'a', 1)] }
    expect(layoutRail(loop).rows.map((r) => [r.id, r.reach])).toEqual([['a', 1], ['b', 1]])
    expect(layoutRail({ ...loop, start: 'nowhere' }).rows).toEqual([])
  })

  it('keeps every step even when more side lines overlap than there are lanes', () => {
    const names = ['p', 'q', 'r', 's']
    const wide: Journey = {
      start: 'a',
      nodes: ['a', 'm', 'z', ...names].map(step),
      edges: [edge('a', 'm', 0.6), edge('m', 'z', 1), ...names.flatMap((n) => [edge('a', n, 0.1), edge(n, 'z', 1)])],
    }
    const out = layoutRail(wide)
    expect(out.rows.map((r) => r.id).sort()).toEqual(['a', 'm', 'p', 'q', 'r', 's', 'z'])
    expect(Math.max(...out.rows.map((r) => r.lane))).toBe(2)
    expect(out.sides.filter((s) => s.drawn)).toHaveLength(2)
  })
})

describe('foldQuiet', () => {
  const ids = Array.from({ length: 16 }, (_, i) => `s${i + 1}`)
  const long: Journey = { start: 's1', nodes: ids.map(step), edges: ids.slice(1).map((id, i) => edge(ids[i], id, 1)) }
  const layout = layoutRail(long)

  it('keeps the ends, the trouble and its neighbours', () => {
    const lines = foldQuiet(layout, (r) => r.id !== 's9')
    expect(lines.map((l) => (l.folded ? `${l.folded[0].n}-${l.folded[l.folded.length - 1].n}` : l.row.n))).toEqual([1, '2-7', 8, 9, 10, '11-15', 16])
  })

  it('leaves a short journey alone', () => {
    expect(foldQuiet(layoutRail(shop), () => true).every((l) => !l.folded)).toBe(true)
  })

  it('goes on drawing a side line that still has a stop to show', () => {
    const detour: Journey = {
      start: 's1',
      nodes: [...long.nodes, step('side')],
      edges: [...long.edges.map((e) => (e.from === 's8' ? { ...e, weight: 0.7 } : e)), edge('s8', 'side', 0.3), edge('side', 's10', 1)],
    }
    const lines = foldQuiet(layoutRail(detour), (r) => r.id !== 'side')
    const side = lines.find((l) => l.row.id === 'side')!
    expect(side.row.lane).toBe(1)
    expect(lines.some((l) => l.row.opens.length > 0)).toBe(true)
    expect(lines.some((l) => l.row.closes.length > 0)).toBe(true)
  })
})
