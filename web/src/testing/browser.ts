// Just enough of a browser for the tests that click through the console: a page for React
// to draw into, events that travel through it, an address bar and a clock. React looks for
// the page as soon as it is loaded, so this has to be the first import of a test.

import { act, createElement } from 'react'
import type { Root } from 'react-dom/client'
import { expect, vi } from 'vitest'

interface Happening {
  type: string
  target: Listened
  defaultPrevented: boolean
}
type Listener = (e: Happening) => void

class Listened {
  parentNode: El | null = null
  private heard: { type: string; fn: Listener; capture: boolean }[] = []
  addEventListener(type: string, fn: Listener, how?: boolean | { capture?: boolean }) {
    this.heard.push({ type, fn, capture: how === true || (typeof how === 'object' && Boolean(how.capture)) })
  }
  removeEventListener(type: string, fn: Listener) {
    this.heard = this.heard.filter((l) => l.type !== type || l.fn !== fn)
  }
  hear(e: Happening, capture: boolean) {
    this.heard.filter((l) => l.type === e.type && l.capture === capture).forEach((l) => l.fn(e))
  }
}

/** Lets an event travel down to the target and up again. False when somebody prevented it. */
function fire(target: Listened, type: string, more: object = {}): boolean {
  let stopped = false
  const e = {
    type,
    target,
    button: 0,
    defaultPrevented: false,
    preventDefault: () => (e.defaultPrevented = true),
    stopPropagation: () => (stopped = true),
    ...more,
  }
  const path: Listened[] = []
  for (let n: Listened | null = target; n; n = n.parentNode) path.push(n)
  for (const n of [...path].reverse()) if (!stopped) n.hear(e, true)
  for (const n of path) if (!stopped) n.hear(e, false)
  return !e.defaultPrevented
}

const HTML = 'http://www.w3.org/1999/xhtml'

/** An element, or a text (nodeType 3). */
export class El extends Listened {
  childNodes: El[] = []
  attributes: Record<string, string> = {}
  style = { setProperty() {} }
  value = ''
  checked = false
  files?: File[]
  constructor(
    readonly nodeType: number,
    readonly nodeName: string,
    public nodeValue = '',
    readonly namespaceURI = HTML,
  ) {
    super()
  }
  get ownerDocument() {
    return page
  }
  get tagName() {
    return this.nodeName
  }

  get firstChild() {
    return this.childNodes[0] ?? null
  }
  get lastChild() {
    return this.childNodes[this.childNodes.length - 1] ?? null
  }
  insertBefore(n: El, before: El | null) {
    n.remove()
    n.parentNode = this
    this.childNodes.splice(before ? this.childNodes.indexOf(before) : this.childNodes.length, 0, n)
    return n
  }
  appendChild(n: El) {
    return this.insertBefore(n, null)
  }
  removeChild(n: El) {
    this.childNodes.splice(this.childNodes.indexOf(n), 1)
    n.parentNode = null
    return n
  }
  remove() {
    this.parentNode?.removeChild(this)
  }
  contains(n: El | null): boolean {
    return n !== null && (n === this || this.contains(n.parentNode))
  }
  get textContent(): string {
    return this.nodeType === 3 ? this.nodeValue : this.childNodes.map((n) => n.textContent).join('')
  }
  set textContent(words: string) {
    ;[...this.childNodes].forEach((n) => n.remove())
    if (words) this.appendChild(new El(3, '#text', words))
  }

  setAttribute(name: string, value: unknown) {
    this.attributes[name] = String(value)
  }
  removeAttribute(name: string) {
    delete this.attributes[name]
  }
  get type() {
    return this.attributes.type ?? { INPUT: 'text', BUTTON: 'submit' }[this.nodeName]
  }
  get name() {
    return this.attributes.name ?? ''
  }
  set name(name: string) {
    this.attributes.name = name
  }
  get disabled() {
    return 'disabled' in this.attributes
  }
  get open() {
    return 'open' in this.attributes
  }
  /** Radio buttons ask for the others of their group. React sets those by itself. */
  querySelectorAll() {
    return []
  }

  focus() {
    const before = page.activeElement
    if (this.disabled || before === this) return
    fire(before, 'focusout', { relatedTarget: this })
    focused = this
    fire(this, 'focusin', { relatedTarget: before })
  }
}

let focused: El | null = null
let address = new URL('http://localhost:8080/')
let visited: URL[] = []
let root: Root | undefined

const frame = new Listened()
const html = new El(1, 'HTML')
const body = html.appendChild(new El(1, 'BODY'))

const page = Object.assign(new El(9, '#document'), {
  documentElement: html,
  body,
  title: '',
  oninput: null, // says that this browser knows input events
  activeElement: body,
  createElement: (name: string) => new El(1, name.toUpperCase()),
  createElementNS: (ns: string, name: string) => new El(1, name, '', ns),
  createTextNode: (words: string) => new El(3, '#text', words),
})
page.appendChild(html)
Object.defineProperty(page, 'activeElement', { get: () => (html.contains(focused) ? focused : body) })

function storage() {
  const kept = new Map<string, string>()
  return {
    getItem: (key: string) => kept.get(key) ?? null,
    setItem: (key: string, value: string) => void kept.set(key, value),
    removeItem: (key: string) => void kept.delete(key),
    clear: () => kept.clear(),
  }
}

const globals = {
  window: globalThis,
  document: page,
  addEventListener: frame.addEventListener.bind(frame),
  removeEventListener: frame.removeEventListener.bind(frame),
  HTMLIFrameElement: class {},
  scrollTo() {},
  sessionStorage: storage(),
  localStorage: storage(),
  navigator: { language: 'en-US', userAgent: '', clipboard: { writeText: async (words: string) => void copied.push(words) } },
  location: new Proxy({}, { get: (_, part: keyof URL) => address[part] }),
  history: {
    pushState(_: unknown, __: string, to: string) {
      visited.push(address)
      address = new URL(to, address)
    },
  },
  IS_REACT_ACT_ENVIRONMENT: true,
}
for (const [name, value] of Object.entries(globals)) Object.defineProperty(globalThis, name, { value, configurable: true, writable: true })

/** What was copied, the latest last. */
export const copied: string[] = []

// --- what a person does ------------------------------------------------------

/** Opens the console at an address, in the same tab: what the tab keeps is still there. */
export async function open(to: string) {
  const [{ createRoot }, { default: App }] = await Promise.all([import('react-dom/client'), import('../App')])
  leave()
  address = new URL(to, address)
  root = createRoot(body.appendChild(new El(1, 'DIV')) as unknown as Element)
  await act(async () => root!.render(createElement(App)))
}

function leave() {
  act(() => root?.unmount())
  root = undefined
  body.textContent = ''
  focused = null
}

/** A new tab, which has kept nothing. The clock only moves while somebody waits. */
export function newTab() {
  vi.useFakeTimers()
  leave()
  sessionStorage.clear()
  localStorage.clear()
  address = new URL('http://localhost:8080/')
  visited = []
  copied.length = 0
}

export const goBack = () =>
  act(async () => {
    address = visited.pop()!
    frame.hear({ type: 'popstate', target: frame, defaultPrevented: false }, false)
  })

/** The address without the host. */
export const at = () => address.pathname + address.search

/** Presses something, with what a browser does along with it. */
export function press(el: El) {
  if (el.disabled) return
  el.focus()
  if (el.type === 'radio') el.checked = true
  if (el.type === 'checkbox') el.checked = !el.checked
  if (!fire(el, 'click')) return
  const around = (name: string) => {
    let n: El | null = el
    while (n && n.nodeName !== name) n = n.parentNode
    return n
  }
  const form = around('FORM')
  if (el.nodeName === 'BUTTON' && el.type === 'submit' && form) fire(form, 'submit')
  const details = el.nodeName === 'SUMMARY' && around('DETAILS')
  if (!details) return
  if (details.open) details.removeAttribute('open')
  else details.setAttribute('open', '')
  details.hear({ type: 'toggle', target: details, defaultPrevented: false }, false)
}
export const click = (el: El) => act(async () => press(el))

/** Types, or pastes, into a field and leaves it. */
export async function fill(el: El, words: string, inputType = 'insertText') {
  await act(async () => {
    el.focus()
    el.value = words
    fire(el, 'input', { inputType })
  })
  await act(async () => fire(el, 'focusout'))
}
export const choose = (el: El, file: File) =>
  act(async () => {
    el.files = [file]
    fire(el, 'change')
  })

// --- what a person sees ------------------------------------------------------

const BLOCK = /^(P|H1|H2|LI|DIV|SECTION|FORM|LABEL|LEGEND|BUTTON|SUMMARY|TR|TD|TH|TEXTAREA)$/

/** The words on the page, a line for each block, without what is folded away. */
export function words(from: El = body): string {
  const { nodeType, nodeName, open, childNodes } = from
  if (nodeType === 3) return from.nodeValue
  const shown = nodeName === 'DETAILS' && !open ? childNodes.filter((n) => n.nodeName === 'SUMMARY') : childNodes
  const inside = shown.map((n) => words(n)).join('')
  return BLOCK.test(nodeName) ? `\n${inside.trim()}\n`.replace(/\n+/g, '\n') : inside
}

const all = (from: El = body): El[] => from.childNodes.flatMap((n) => [n, ...all(n)])

function one(what: string, found: El[]): El {
  if (found.length !== 1) throw new Error(`${found.length} times ${what} on the page:\n${words()}`)
  return found[0]
}

/** The button or link that says exactly this. */
export const button = (says: string) =>
  one(`the button "${says}"`, all().filter((e) => /^(BUTTON|A|SUMMARY)$/.test(e.nodeName) && e.textContent.trim() === says))

/** The field with this label. */
export function field(label: string): El {
  const fields = all().filter((e) => /^(INPUT|TEXTAREA)$/.test(e.nodeName))
  const called = fields.filter((f) => f.attributes['aria-label'] === label)
  const labels = all().filter((e) => e.nodeName === 'LABEL' && e.textContent.includes(label))
  const labelled = fields.filter((f) => labels.some((l) => l.contains(f) || (l.attributes.for && l.attributes.for === f.attributes.id)))
  return one(`the field "${label}"`, called.length > 0 ? called : labelled)
}

/** Whether what is typed now goes into this field. (Elements themselves are too much for an expect() to print.) */
export const hasFocus = (el: El) => page.activeElement === el

/** Waits until the page says this, for five seconds at most. */
export async function see(says: string) {
  for (let i = 0; i < 50 && !words().includes(says); i++) await act(() => vi.advanceTimersByTimeAsync(100))
  expect(words()).toContain(says)
}
/** Lets time pass. */
export const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)))
