// Comprueba qué se queda en el dispositivo al salir (forgetAccount, de local.js)
// con un IndexedDB, una caché y un localStorage de mentira. Lo lanza
// TestSignOutForgets, desde la carpeta de la app.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const module = src => 'data:text/javascript;base64,' + Buffer.from(src).toString('base64')
const util = module(await readFile('web/assets/util.js', 'utf8'))
const source = (await readFile('web/assets/local.js', 'utf8')).replace("'./util.js'", JSON.stringify(util))

const stores = { queue: new Map(), local: new Map() }
const request = result => ({ result })
globalThis.indexedDB = {
  open() {
    const req = { result: {
      transaction(name) {
        const m = stores[name], t = {}
        t.objectStore = () => ({
          get: k => request(m.get(k)), put: (v, k) => request(m.set(k, v)), delete: k => request(m.delete(k)), getAllKeys: () => request([...m.keys()]),
        })
        queueMicrotask(() => t.oncomplete())
        return t
      },
    } }
    queueMicrotask(() => req.onsuccess())
    return req
  },
}
let names
globalThis.window = globalThis
globalThis.caches = { delete: async n => names.delete(n) }
globalThis.localStorage = { removeItem(k) { delete this[k] } }

const { me } = await import(util)
const { forgetAccount } = await import(module(source))
me.user = 'ana'

function setUp() {
  names = new Set(['libros-shell-1', 'libros-data', 'libros-covers', 'libros-books'])
  stores.queue = new Map([['ana|2', {}], ['eva|9', {}]])
  stores.local = new Map([['ana|1', {}], ['ana|2', {}], ['eva|9', {}]])
  Object.assign(localStorage, { 'libros.library.ana': '[]', 'libros.me': '{}', 'libros.prefs': '{}', 'libros.lastUser': 'ana', 'libros.device.id': 'x' })
}
const keys = () => Object.keys(localStorage).filter(k => k.startsWith('libros')).sort()

setUp()
await forgetAccount()
assert.deepEqual([...names], ['libros-shell-1', 'libros-books'], 'sin pedirlo, los libros descargados se quedan y la app también')
assert.deepEqual([...stores.queue.keys()], ['ana|2', 'eva|9'], 'el progreso sin enviar no se pierde')
assert.deepEqual([...stores.local.keys()], ['ana|2', 'eva|9'], 'se olvidan las posiciones ya enviadas, solo de quien sale')
// lastUser se queda: si entra otra persona, app.js borra los libros descargados.
assert.deepEqual(keys(), ['libros.device.id', 'libros.lastUser'])

setUp()
await forgetAccount({ books: true })
assert.deepEqual([...names], ['libros-shell-1'])
