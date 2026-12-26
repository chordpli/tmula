// Turns the learned journey into a line map: an ordered list of stops, each on a
// lane, with the pieces of rail that pass, leave and rejoin next to it. Pure, so the
// console, the saved report and the share card draw the same thing.
//
//   1. how much traffic every move carries
//   2. the main line: what most visitors do on their way to the deepest step
//   3. every other step joins as a side line that leaves one stop and rejoins one stop
//   4. side lines take the lowest free lane

export interface GraphNode {
  id: string
  /** A node without a template sends nothing: where visits begin or end. */
  apiTemplateId?: string
  label?: string
}
export interface GraphEdge {
  from: string
  to: string
  weight: number
  dependency?: boolean
}
export interface Journey {
  start: string
  nodes: GraphNode[]
  edges: GraphEdge[]
}

export interface Row {
  id: string
  label: string
  /** Position in the journey from 1; 0 for a node that sends nothing. */
  n: number
  lane: number
  /** Share of the visitors who get here at least once. */
  reach: number
  /** Share of the visitors here who do the same step again right away. */
  again: number
  /** Side lanes that run past this row. */
  pass: number[]
  /** Side lines that leave below this stop, as [from lane, to lane]. */
  opens: [number, number][]
  /** Side lines that rejoin at this stop, as [from lane, to lane]. */
  closes: [number, number][]
  /** The side line of this stop goes no further. */
  ends: boolean
}

export interface SideLine {
  from: string
  to: string | null
  stops: string[]
  lane: number
  /** False when more lines overlap than there are lanes; its stops keep their row. */
  drawn: boolean
}

export interface RailLayout {
  rows: Row[]
  sides: SideLine[]
}

interface Move {
  from: string
  to: string
  /** Expected number of times one visit makes this move. */
  flow: number
}

const MAX_LANES = 2
const ROUNDS = 400

export function layoutRail(journey: Journey): RailLayout {
  const { start } = journey
  const leaves = new Set(journey.edges.filter((e) => e.weight > 0).map((e) => e.from))
  // Visits end at nodes that send nothing and lead nowhere. They are no stops.
  const nodes = journey.nodes.filter((n) => n.apiTemplateId || leaves.has(n.id))
  const ids = nodes.map((n) => n.id)
  if (!ids.includes(start)) return { rows: [], sides: [] }

  const next = chances(journey.edges, ids)
  const visits = expectedVisits(ids, next, start)
  const moves: Move[] = ids.flatMap((from) =>
    (next.get(from) ?? []).filter(([to]) => to !== from).map(([to, p]) => ({ from, to, flow: visits.get(from)! * p })),
  )
  const ahead = dropReturns(moves, start)
  const main = mainLine(ahead, visits, start)

  const order = [...main]
  const placed = new Set(main)
  const sides: SideLine[] = []
  const rest = ids.filter((id) => !placed.has(id) && visits.get(id)! > 0).sort((a, b) => visits.get(b)! - visits.get(a)!)
  for (const id of rest) {
    if (!placed.has(id)) sides.push(sideLine(id, ahead, order, placed))
  }
  const lane = assignLanes(sides, order)

  let n = 0
  const rows = order.map((id): Row => {
    const node = nodes.find((x) => x.id === id)!
    return {
      id,
      label: node.label || id,
      n: node.apiTemplateId ? ++n : 0,
      lane: lane.get(id) ?? 0,
      reach: chanceToReach(id, ids, next, start),
      again: next.get(id)?.find(([to]) => to === id)?.[1] ?? 0,
      pass: [],
      opens: [],
      closes: [],
      ends: false,
    }
  })
  connect(rows, sides, (id) => order.indexOf(id))
  return { rows, sides }
}

/** For every node, where visitors go next and how likely; what is missing to 1 leaves. */
function chances(edges: GraphEdge[], ids: string[]): Map<string, [string, number][]> {
  const known = new Set(ids)
  const out = new Map<string, [string, number][]>()
  for (const id of ids) {
    const mine = edges.filter((e) => e.from === id && e.weight > 0)
    const sum = mine.reduce((a, e) => a + e.weight, 0)
    out.set(id, mine.filter((e) => known.has(e.to)).map((e) => [e.to, e.weight / sum]))
  }
  return out
}

function expectedVisits(ids: string[], next: Map<string, [string, number][]>, start: string): Map<string, number> {
  const total = new Map(ids.map((id) => [id, 0]))
  let now = new Map([[start, 1]])
  for (let round = 0; round < ROUNDS && now.size > 0; round++) {
    const then = new Map<string, number>()
    for (const [id, v] of now) {
      total.set(id, total.get(id)! + v)
      for (const [to, p] of next.get(id) ?? []) {
        if (v * p > 1e-9) then.set(to, (then.get(to) ?? 0) + v * p)
      }
    }
    now = then
  }
  return total
}

/** Not the number of visits to a step: a product page seen twice is not 117%. */
function chanceToReach(goal: string, ids: string[], next: Map<string, [string, number][]>, start: string): number {
  const p = new Map(ids.map((id) => [id, id === goal ? 1 : 0]))
  for (let round = 0; round < ROUNDS; round++) {
    let moved = 0
    for (const id of ids) {
      if (id === goal) continue
      const v = (next.get(id) ?? []).reduce((a, [to, w]) => a + w * p.get(to)!, 0)
      moved = Math.max(moved, Math.abs(v - p.get(id)!))
      p.set(id, v)
    }
    if (moved < 1e-7) break
  }
  return p.get(start)!
}

const heaviest = (a: Move, b: Move) => b.flow - a.flow

/** Keeps the moves that lead onward. One back into the walk so far is a return. */
function dropReturns(moves: Move[], start: string): Move[] {
  const ahead: Move[] = []
  const state = new Map<string, 'open' | 'done'>()
  const walk = (id: string) => {
    state.set(id, 'open')
    for (const m of moves.filter((x) => x.from === id).sort(heaviest)) {
      if (state.get(m.to) === 'open') continue
      ahead.push(m)
      if (!state.has(m.to)) walk(m.to)
    }
    state.set(id, 'done')
  }
  walk(start)
  return ahead
}

/**
 * What most visitors do: the likeliest walk from the start to the step at the end of
 * the heaviest path. Taking the heaviest path itself would bend the main line through
 * every optional stop, like a coupon or a page of reviews.
 */
function mainLine(ahead: Move[], visits: Map<string, number>, start: string): string[] {
  const best = new Map<string, { weight: number; end: string }>()
  const heaviestFrom = (id: string): { weight: number; end: string } => {
    const known = best.get(id)
    if (known) return known
    let b = { weight: 0, end: id }
    for (const m of ahead.filter((x) => x.from === id)) {
      const r = heaviestFrom(m.to)
      if (m.flow + r.weight > b.weight) b = { weight: m.flow + r.weight, end: r.end }
    }
    best.set(id, b)
    return b
  }
  const goal = heaviestFrom(start).end

  const cost = new Map([[start, 0]])
  const came = new Map<string, string>()
  const todo = new Set(visits.keys())
  while (todo.size > 0) {
    const at = [...todo].reduce((a, b) => ((cost.get(b) ?? Infinity) < (cost.get(a) ?? Infinity) ? b : a))
    todo.delete(at)
    if (at === goal || !cost.has(at)) break
    for (const m of ahead.filter((x) => x.from === at)) {
      const c = cost.get(at)! - Math.log(m.flow / visits.get(at)!)
      if (c < (cost.get(m.to) ?? Infinity)) {
        cost.set(m.to, c)
        came.set(m.to, at)
      }
    }
  }
  const line = [goal]
  while (line[0] !== start) line.unshift(came.get(line[0])!)
  return line
}

/** Grows a side line around id until it meets stops that already have a row. */
function sideLine(id: string, ahead: Move[], order: string[], placed: Set<string>): SideLine {
  const stops = [id]
  let from = order[0]
  for (let at = id; ; ) {
    const m = ahead.filter((x) => x.to === at && !stops.includes(x.from)).sort(heaviest)[0]
    if (!m) break
    if (placed.has(m.from)) {
      from = m.from
      break
    }
    stops.unshift((at = m.from))
  }
  let to: string | null = null
  for (let at = id; ; ) {
    const m = ahead
      .filter((x) => x.from === at && !stops.includes(x.to))
      .sort(heaviest)
      .find((x) => !placed.has(x.to) || order.indexOf(x.to) > order.indexOf(from))
    if (!m) break
    if (placed.has(m.to)) {
      to = m.to
      break
    }
    stops.push((at = m.to))
  }
  order.splice(to ? order.indexOf(to) : order.indexOf(from) + 1, 0, ...stops)
  for (const s of stops) placed.add(s)
  return { from, to, stops, lane: 0, drawn: false }
}

/** A side line owns its lane from the stop it leaves to the stop it rejoins. */
function assignLanes(sides: SideLine[], order: string[]): Map<string, number> {
  const span = (s: SideLine): [number, number] => [order.indexOf(s.from), order.indexOf(s.to ?? s.stops[s.stops.length - 1])]
  const length = (s: SideLine) => span(s)[1] - span(s)[0]
  const taken: SideLine[] = []
  const lane = new Map<string, number>()
  for (const s of [...sides].sort((a, b) => length(b) - length(a))) {
    const [a, b] = span(s)
    s.lane = 1
    while (taken.some((t) => t.lane === s.lane && a < span(t)[1] && span(t)[0] < b)) s.lane++
    s.drawn = s.lane <= MAX_LANES
    taken.push(s)
    for (const stop of s.stops) lane.set(stop, Math.min(s.lane, MAX_LANES))
  }
  return lane
}

/** Writes the rail pieces of the side lines into the rows they touch. */
function connect(rows: Row[], sides: SideLine[], at: (id: string) => number) {
  for (const s of sides) {
    const from = at(s.from)
    const to = at(s.to ?? s.stops[s.stops.length - 1])
    if (!s.drawn || to <= from) continue
    rows[from].opens.push([rows[from].lane, s.lane])
    if (s.to) rows[to].closes.push([s.lane, rows[to].lane])
    else rows[to].ends = true
    const own = new Set(s.stops.map(at))
    for (let r = from + 1; r < to; r++) if (!own.has(r)) rows[r].pass.push(s.lane)
  }
}

/** One line of the map: a stop, or a run of stops that have nothing to tell. */
export interface Shown {
  row: Row
  folded?: Row[]
}

/**
 * Folds runs of three or more quiet stops into one line once the map gets long. The
 * start, the end, trouble and its neighbours always stay.
 */
export function foldQuiet({ rows, sides }: RailLayout, quiet: (r: Row) => boolean, keep = 12): Shown[] {
  if (rows.length <= keep) return rows.map((row) => ({ row }))
  const loud = rows.map((r) => !quiet(r))
  const stays = (i: number) => i === 0 || i === rows.length - 1 || loud[i] || loud[i - 1] || loud[i + 1]
  const out: Shown[] = []
  const at = new Map<string, number>() // stop -> the line that shows it
  const show = (row: Row, stops: Row[], folded?: Row[]) => {
    for (const s of stops) at.set(s.id, out.length)
    out.push({ row: { ...row, pass: [], opens: [], closes: [], ends: false }, folded })
  }
  for (let i = 0; i < rows.length; ) {
    let end = i
    while (end < rows.length && !stays(end)) end++
    if (end - i >= 3) {
      const run = rows.slice(i, end)
      show({ ...run[0], lane: 0 }, run, run)
      i = end
    } else {
      show(rows[i], [rows[i]])
      i++
    }
  }
  // A side line goes on being drawn as long as one of its stops is.
  const visible = sides.map((s) => ({ ...s, stops: s.stops.filter((id) => !out[at.get(id)!].folded) })).filter((s) => s.stops.length > 0)
  connect(out.map((o) => o.row), visible, (id) => at.get(id)!)
  return out
}
