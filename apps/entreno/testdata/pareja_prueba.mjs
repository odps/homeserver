// Comprueba qué ejercicio abre gimnasio.js tras cada serie cuando hay una pareja, con una página
// de mentira. Lo lanza TestPlanPairs, desde la carpeta de la app.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const script = await readFile('web/static/gimnasio.js', 'utf8')
globalThis.fetch = () => new Promise(() => {})
globalThis.window = { fetch, JSON, addEventListener() {} }
globalThis.setInterval = () => 0

// node es un elemento con lo justo; by, lo que contesta a querySelector.
function node(attrs = {}, by = {}) {
  const classes = new Set()
  return {
    by, hidden: false, open: false, textContent: '',
    getAttribute: k => attrs[k] ?? null, setAttribute(k, v) { attrs[k] = v },
    classList: {
      add: (...c) => c.forEach(x => classes.add(x)), remove: (...c) => c.forEach(x => classes.delete(x)),
      contains: c => classes.has(c), toggle: (c, on) => on ? classes.add(c) : classes.delete(c),
    },
    querySelector: q => by[q] ?? null, appendChild() {}, scrollIntoView() {}, focus() {},
  }
}

// exercises: [clave, pareja, series hechas, series].
function open(exercises, warm) {
  const on = {}, ids = { 'gym-fin': node(), calienta: warm ? node({}, { '.gym-n': node() }) : null }
  if (warm) Object.assign(ids.calienta, { open: true, querySelectorAll: () => [], contains: () => false })
  const arts = exercises.map(([key, pair, done, total]) => {
    const art = node({ 'data-key': key, 'data-pareja': pair }, { '.gym-count': node(), '.gym-n': node(), summary: node() })
    art.by['.gym-count'].textContent = String(done)
    art.by['.gym-n'].textContent = `${done}/${total}`
    art.classList.toggle('hecho', done >= total)
    return art
  })
  globalThis.document = {
    querySelector: q => q.startsWith('.gym[') ? node({ 'data-api': '/api/serie' }) : q === '.gym-ex' ? arts[0] : null,
    querySelectorAll: q => q === '.gym-ex' ? arts : [],
    getElementById: id => ids[id] ?? null, createElement: () => node(),
    addEventListener: (type, f) => { on[type] = f }, visibilityState: 'hidden',
  }
  new Function(script)()
  const now = () => arts.find(a => a.open)
  return {
    now: () => now()?.getAttribute('data-key'),
    // did apunta una serie en el que está abierto.
    did() {
      const art = now(), li = node()
      li.closest = () => art
      const form = Object.assign(node(), { closest: q => q === 'li' ? li : art, elements: { namedItem: () => null } })
      form.classList.add('serie-form')
      on.submit({ target: form, preventDefault() {} })
    },
    start(i) { arts[i].open = true },
  }
}

for (const [exercises, want] of [
  [[['a', '1', 0, 4], ['b', '1', 0, 3], ['c', null, 0, 2]], 'a b a b a b a c c'],
  [[['a', '1', 0, 2], ['c', null, 0, 2], ['b', '1', 0, 2]], 'a b a b c c'],
  [[['c', null, 0, 2], ['d', null, 0, 1]], 'c c d'],
]) {
  const p = open(exercises), got = []
  p.start(0)
  while (p.now() && got.length < 20) {
    got.push(p.now())
    p.did()
  }
  assert.equal(got.join(' '), want)
}

// Con el calentamiento ya hecho, se abre el que toca de la pareja.
assert.equal(open([['a', '1', 1, 3], ['b', '1', 0, 3]], true).now(), 'b')
