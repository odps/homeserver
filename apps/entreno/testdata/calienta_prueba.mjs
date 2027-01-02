// Comprueba que lo marcado en el calentamiento (gimnasio.js) se recuerda solo ese día y en
// esa cuenta, y que no se manda nada, con una página y un localStorage de mentira. Lo lanza
// TestWarmupMarks, desde la carpeta de la app.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const script = await readFile('web/static/gimnasio.js', 'utf8')
// Como el de verdad: lo guardado son sus propiedades.
globalThis.localStorage = Object.create({
  getItem(k) { return this[k] ?? null }, setItem(k, v) { this[k] = String(v) }, removeItem(k) { delete this[k] },
})
globalThis.fetch = async () => assert.fail('no se manda nada')
globalThis.window = { fetch, JSON, addEventListener() {} }
globalThis.setInterval = () => 0

// open abre el gimnasio de una cuenta un día: dos pasos y una serie de aproximación.
function open(user, day) {
  const attrs = a => ({ getAttribute: k => a[k] ?? null })
  const steps = ['almeja', 'oruga', 'bench_press:20'].map(id => ({ ...attrs({ 'data-paso': id }), checked: false }))
  const on = {}
  const button = { addEventListener: (_, f) => { button.click = () => f({ preventDefault() {} }) } }
  const count = { textContent: '2 pasos' }
  const warm = { open: true, done: false, classList: { toggle: (_, v) => { warm.done = v } }, contains: s => steps.indexOf(s) < 2, querySelectorAll: () => steps.slice(0, 2), querySelector: () => count }
  const first = { ...attrs({}), open: false, classList: { contains: () => false }, scrollIntoView() {}, querySelector: () => ({ textContent: '0', focus() {} }) }
  globalThis.document = {
    querySelector: q => q.startsWith('.gym[') ? attrs({ 'data-api': '/api/serie', 'data-user': user, 'data-dia': day }) : q.startsWith('.gym-ex') ? first : null,
    querySelectorAll: q => q === '[data-paso]' ? steps : q === '.gym-ex' ? [first] : [],
    getElementById: id => ({ calienta: warm, empezar: button })[id] ?? null,
    addEventListener: (type, f) => { on[type] = f }, visibilityState: 'hidden',
  }
  new Function(script)()
  return {
    warm, first, count, button, marks: () => steps.map(s => s.checked).join(),
    tap(i) { steps[i].checked = !steps[i].checked; on.change({ target: steps[i] }) },
  }
}

let p = open('ana', '2026-11-03')
assert.ok(p.warm.open && !p.first.open && p.count.textContent === '2 pasos')
p.tap(0)
p.tap(2)
assert.ok(p.warm.open && p.count.textContent === '1/2', 'la aproximación no es un paso')
assert.equal(open('ana', '2026-11-03').marks(), 'true,false,true', 'se recuerda')
assert.equal(open('luis', '2026-11-03').marks(), 'false,false,false', 'lo de ana no es de luis')

p = open('ana', '2026-11-03')
p.tap(1)
assert.ok(!p.warm.open && p.warm.done && p.first.open, 'al acabarlo, el primer ejercicio')
p = open('ana', '2026-11-03')
assert.ok(!p.warm.open && p.first.open, 'acabado, no se abre otra vez')
p.tap(1)
assert.ok(p.count.textContent === '1/2' && !p.warm.done, 'se puede desmarcar')

open('luis', '2026-11-04')
assert.equal(Object.keys(localStorage).length, 0, 'lo de otros días se limpia, también el de otra cuenta')
p = open('ana', '2026-11-04')
assert.ok(p.warm.open && p.marks() === 'false,false,false')
p.button.click()
assert.ok(!p.warm.open && p.first.open)
p = open('ana', '2026-11-04')
assert.ok(!p.warm.open && p.marks() === 'false,false,false', 'saltado, no vuelve a salir')
