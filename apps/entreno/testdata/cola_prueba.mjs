// Comprueba que las series pendientes de enviar (gimnasio.js) son de cada
// cuenta, con una página y un localStorage de mentira. Lo lanza
// TestQueuePerAccount, desde la carpeta de la app.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const script = await readFile('web/static/gimnasio.js', 'utf8')
const saved = new Map()
globalThis.localStorage = {
  getItem: k => saved.get(k) ?? null, setItem: (k, v) => saved.set(k, v), removeItem: k => saved.delete(k),
}
let sent
globalThis.fetch = async (_, { body }) => {
  sent.push(JSON.parse(body).id)
  return { ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => ({ ok: true }) }
}
globalThis.window = { fetch, JSON, addEventListener() {} }
globalThis.setInterval = () => 0

// open abre el modo gimnasio con esa cuenta y devuelve lo que envía.
async function open(user) {
  sent = []
  const root = { getAttribute: k => ({ 'data-api': '/api/serie', 'data-user': user })[k] ?? null }
  globalThis.document = {
    querySelector: () => root, querySelectorAll: () => [], getElementById: () => null, addEventListener() {}, visibilityState: 'hidden',
  }
  new Function(script)()
  await new Promise(done => setTimeout(done, 20))
  return sent
}

saved.set('entreno-cola:ana', JSON.stringify([{ id: 'a1' }, { id: 'a2' }]))
assert.deepEqual(await open('luis'), [], 'lo de ana no se envía con la cuenta de luis')
assert.deepEqual(await open('ana'), ['a1', 'a2'], 'y sale cuando ella vuelve')
assert.deepEqual(await open('ana'), [], 'una sola vez')

saved.set('entreno-cola', JSON.stringify([{ id: 'v1' }]))
saved.set('entreno-cola:ana', JSON.stringify([{ id: 'a3' }]))
assert.deepEqual(await open('ana'), ['v1', 'a3'], 'la cola de la versión anterior no se pierde')
assert.equal(saved.size, 0)
