// Un navegador de mentira, lo justo para ejecutar la interfaz con node: DOM,
// localStorage, IndexedDB, cachés y una red que contesta lo que diga cada prueba.
import { rmSync } from 'node:fs'
import { cp, mkdtemp, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

export const wait = ms => new Promise(done => setTimeout(done, ms))

globalThis.Node = class {}
class Text extends Node {
  constructor(text) { super(); this.textContent = text }
  remove() { this.parent?.children.splice(this.parent.children.indexOf(this), 1); this.parent = null }
}
export class El extends Node {
  children = []; attrs = {}; dataset = {}; handlers = {}; open = false
  className = ''; id = ''; type = ''; value = ''; checked = false; hidden = false; disabled = false; href = ''
  style = { setProperty() {} }
  classList = {
    contains: c => this.className.split(' ').includes(c), add: c => { this.classList.remove(c); this.className += ` ${c}` },
    remove: c => { this.className = this.className.split(' ').filter(x => x !== c).join(' ') },
    toggle: (c, on = !this.classList.contains(c)) => this.classList[on ? 'add' : 'remove'](c),
  }
  constructor(tag) { super(); this.tag = tag }
  append(...nodes) { for (const n of nodes) { const c = n instanceof Node ? n : new Text(String(n)); c.remove(); c.parent = this; this.children.push(c) } }
  replaceChildren(...nodes) { for (const c of [...this.children]) c.remove(); this.append(...nodes.filter(n => n !== '')) }
  remove() { Text.prototype.remove.call(this) }
  get lastChild() { return this.children.at(-1) }
  get textContent() { return this.children.map(c => c.textContent).join('') }
  set textContent(t) { this.replaceChildren(String(t)) }
  setAttribute(k, v) { this.attrs[k] = v }
  getAttribute(k) { return this.attrs[k] ?? null }
  removeAttribute(k) { delete this.attrs[k] }
  addEventListener(k, f) { (this.handlers[k] ??= []).push(f) }
  removeEventListener() {}
  fire(k, e = {}) { for (const f of this.handlers[k] ?? []) f({ preventDefault() {}, stopPropagation() {}, currentTarget: this, target: this, ...e }) }
  showModal() { this.open = true }
  close() { this.open = false; this.onclose?.(); this.fire('close') }
  focus() {}
  scrollIntoView() {}
  getContext() { return null }
  all() { return this.children.flatMap(c => c instanceof El ? [c, ...c.all()] : []) }
  // Solo el último trozo del selector: «.nav [data-nav=x]» busca [data-nav=x].
  querySelectorAll(sel) {
    const last = sel.split(' ').at(-1)
    const [, tag, id, cls, attr, val] = last.match(/^([a-z]+)?(?:#([\w-]+))?(?:\.([\w-]+))?(?:\[([\w-]+)(?:=(\w+))?\])?/)
    return this.all().filter(e => (!tag || e.tag === tag) && (!id || e.id === id) && (!cls || e.classList.contains(cls)) &&
      (!attr || (e.attrs[attr] !== undefined && (!val || e.attrs[attr] === val))))
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] ?? null }
}

const store = () => Object.defineProperties({}, Object.fromEntries(Object.entries({
  getItem(k) { return this[k] ?? null }, setItem(k, v) { this[k] = String(v) }, removeItem(k) { delete this[k] },
}).map(([k, value]) => [k, { value }])))

// browser prepara un navegador recién abierto. net recibe (ruta, opciones) y
// devuelve lo que contesta el servidor; si falla, no hay red.
export function browser({ hash = '', cookie = '', saved = {}, queue = {}, net }) {
  const body = new El('body'), html = new El('html'), win = new El('window')
  html.append(body)
  for (const [tag, id] of [['main', 'view'], ['dialog', 'dialog'], ['div', 'banner'], ['div', 'toast']]) body.append(Object.assign(new El(tag), { id }))
  for (const nav of ['inicio', 'libros', 'comics', 'descubrir', 'perfil']) {
    const a = new El('a')
    a.attrs['data-nav'] = a.dataset.nav = nav
    body.append(a)
  }
  const stores = { queue: new Map(Object.entries(queue)), local: new Map() }
  const names = new Set(['libros-books', 'libros-data'])
  const b = { view: body.querySelector('#view'), dialog: body.querySelector('#dialog'), stores, names, sent: [], reloads: 0, cookies: [] }
  const doc = Object.assign(new El('document'), {
    body, documentElement: html, visibilityState: 'visible',
    createElement: t => new El(t), createElementNS: (_, t) => new El(t), createTextNode: t => new Text(t),
    querySelector: s => html.querySelector(s), querySelectorAll: s => html.querySelectorAll(s),
  })
  Object.defineProperty(doc, 'cookie', { get: () => cookie, set: v => { b.cookies.push(v); cookie = '' } })
  const request = result => ({ result })
  const globals = {
    document: doc, localStorage: Object.assign(store(), saved), history: { length: 1, replaceState() {}, back() {} },
    location: { hash, pathname: '/libros/', href: 'http://localhost/libros/', reload: () => { b.reloads++ } },
    navigator: { onLine: true, userAgent: 'node', maxTouchPoints: 0 },
    addEventListener: win.addEventListener.bind(win), removeEventListener() {}, dispatchEvent: e => win.fire(e.type, e),
    matchMedia: () => ({ matches: false, addEventListener() {} }), getComputedStyle: () => ({ getPropertyValue: () => '' }),
    scrollTo() {}, scrollY: 0, innerHeight: 800, innerWidth: 400, setInterval: () => 0,
    caches: { delete: async n => names.delete(n), open: async () => ({ keys: async () => [], match: async () => undefined, delete: async () => false }) },
    indexedDB: { open() {
      const req = { result: { transaction(name) {
        const m = stores[name], t = { objectStore: () => ({
          get: k => request(m.get(k)), put: (v, k) => request(m.set(k, v)), delete: k => request(m.delete(k)), getAllKeys: () => request([...m.keys()]),
        }) }
        queueMicrotask(() => t.oncomplete())
        return t
      } } }
      queueMicrotask(() => req.onsuccess())
      return req
    } },
    fetch: async (path, opts = {}) => {
      if (opts.method && opts.method !== 'GET') b.sent.push({ path, as: opts.headers['X-Libros-User'] })
      const out = await net(path, opts)
      return new Response(JSON.stringify(out), { status: out?.status ?? 200 })
    },
  }
  for (const [k, value] of Object.entries(globals)) Object.defineProperty(globalThis, k, { value, configurable: true, writable: true })
  globalThis.window = globalThis
  return b
}

// copyApp deja la interfaz en una carpeta nueva y devuelve cómo cargar sus
// módulos: cada copia arranca de cero, como al abrir la página.
export async function copyApp() {
  const dir = await mkdtemp(join(tmpdir(), 'libros-'))
  process.on('exit', () => rmSync(dir, { recursive: true, force: true }))
  await cp('web/assets', join(dir, 'assets'), { recursive: true })
  await writeFile(join(dir, 'package.json'), '{"type":"module"}')
  return name => import(pathToFileURL(join(dir, 'assets', name)))
}
