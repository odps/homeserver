// Ejecuta el service worker de verdad contra servidores de prueba, con una
// caché y una red de mentira. Lo lanza TestServiceWorkerCaches con dos
// direcciones: la interfaz actual y una con dos ficheros cambiados.
import assert from 'node:assert/strict'

const [actual, cambiada] = process.argv.slice(2)
const SCOPE = 'https://app.test/libros/'
const PDFJS = 'vendor/foliate/vendor/pdfjs/'
const abs = r => new URL(typeof r === 'string' ? r : r.url, SCOPE).href
const rel = url => url.slice(SCOPE.length) || './'

class FakeCache {
  items = new Map()
  async match(r) {
    const hit = this.items.get(abs(r))
    return hit && new Response(hit.body, hit)
  }
  async put(r, resp) {
    if (resp.status === 206) throw new TypeError('respuesta parcial')
    this.items.set(abs(r), { body: await resp.arrayBuffer(), status: resp.status, headers: resp.headers })
  }
  async keys() { return [...this.items.keys()].map(url => new Request(url)) }
  files() { return [...this.items.keys()].map(rel) }
}

// Un dispositivo: su caché, su red y el service worker que tenga activo.
class Device {
  stores = new Map()
  asked = []
  broken = () => false // qué rutas fallan
  caches = {
    open: async n => this.stores.get(n) ?? this.stores.set(n, new FakeCache()).get(n),
    keys: async () => [...this.stores.keys()],
    delete: async n => this.stores.delete(n),
  }
  get shells() { return [...this.stores.keys()].filter(n => n.startsWith('libros-shell-')) }
  get shell() { return this.stores.get(this.shells[0]) }

  // load lee sw.js de ese servidor; devuelve cómo mandarle eventos.
  async load(server) {
    this.server = server
    const src = await (await fetch(server + '/sw.js')).text()
    const on = {}
    const self = {
      addEventListener: (type, fn) => { on[type] = fn }, registration: { scope: SCOPE },
      skipWaiting: async () => {}, clients: { claim: async () => {} },
    }
    const net = async r => {
      const file = rel(abs(r))
      this.asked.push(file)
      if (this.broken(file)) throw new TypeError('sin red')
      return this.login ? new Response('<h1>Entrar</h1>') : fetch(server + '/' + file.replace('./', ''))
    }
    class Req extends Request { constructor(r, init) { super(abs(r), init) } }
    new Function('self', 'caches', 'fetch', 'Request', src)(self, this.caches, net, Req)
    return async (type, props = {}) => {
      const waits = []
      let answer
      on[type]({ waitUntil: p => waits.push(p), respondWith: p => { answer = p }, ...props })
      const resp = await answer
      for (let i = 0; i < waits.length; i++) await waits[i]
      return resp
    }
  }

  async update(server) {
    const send = await this.load(server)
    await send('install')
    await send('activate')
    return send
  }

  async get(send, file) {
    return send('fetch', { request: new Request(SCOPE + file) })
  }
}

// Lo que dejó la versión anterior: todo, con el nombre de su versión.
const all = [...(await (await fetch(actual + '/sw.js')).text()).matchAll(/"([^"]+)":"[0-9a-f]{32}"/g)].map(m => m[1])
const pdfjs = all.filter(f => f.startsWith(PDFJS))
const core = all.filter(f => !f.startsWith(PDFJS))
assert.ok(pdfjs.length > 170 && core.length > 30 && core.includes('./'), `ficheros: ${core.length} + ${pdfjs.length}`)
async function used({ pdf = false } = {}) {
  const d = new Device()
  const old = await d.caches.open('libros-shell-v20261220.000000-abcdefg')
  for (const f of all) await old.put(f, await fetch(actual + '/' + f.replace('./', '')))
  const books = await d.caches.open('libros-books')
  await books.put('api/books/1/file', new Response('EPUB', { headers: { 'Content-Type': 'application/epub+zip' } }))
  if (pdf) await books.put('api/books/2/file', new Response('PDF', { headers: { 'Content-Type': 'application/pdf' } }))
  await (await d.caches.open('libros-covers')).put('api/books/1/cover', new Response('JPEG'))
  await (await d.caches.open('libros-data')).put('api/books', new Response('[]'))
  return d
}
const sorted = l => [...l].sort()

{ // Dispositivo nuevo: solo la app, sin pdf.js.
  const d = new Device()
  const send = await d.update(actual)
  assert.deepEqual(sorted(d.asked), sorted(core))
  // Al abrir un PDF se pide lo que usa y se queda guardado.
  const file = PDFJS + 'pdf.mjs'
  d.asked = []
  assert.equal((await d.get(send, file)).status, 200)
  await d.get(send, file)
  assert.deepEqual(d.asked, [file])
  // Al guardar uno, el lector de PDF entero.
  d.asked = []
  await send('message', { data: 'pdf' })
  assert.deepEqual(sorted(d.asked), sorted(pdfjs.filter(f => f !== file)))
  d.asked = []
  await send('message', { data: 'pdf' })
  assert.deepEqual(d.asked, [], 'ya lo tiene todo')
}

{ // El primer cambio desde la versión anterior no descarga nada: es lo mismo.
  const d = await used({ pdf: true })
  const send = await d.update(actual)
  assert.deepEqual(d.asked, [])
  assert.equal(d.shells.length, 1, 'la caché vieja se borra')
  assert.ok(!d.shells[0].includes('v2026'))
  assert.deepEqual(sorted(d.shell.files()), sorted(all))
  assert.equal(await (await d.stores.get('libros-books').match('api/books/2/file')).text(), 'PDF')
  assert.ok(await d.stores.get('libros-covers').match('api/books/1/cover') && await d.stores.get('libros-data').match('api/books'))
  // Y sin red se abren la app y los libros, también los PDF.
  d.broken = () => true
  for (const f of ['./', 'assets/app.js', PDFJS + 'pdf.worker.mjs', PDFJS + 'cmaps/UniJIS-UTF16-H.bcmap', 'api/books/2/file']) {
    assert.equal((await d.get(send, f)).status, 200, f)
  }
  assert.equal((await send('fetch', { request: { method: 'GET', mode: 'navigate', url: SCOPE } })).status, 200)
}

const changedCSS = 'assets/app.css', changedPDF = PDFJS + 'cmaps/UniJIS-UTF16-H.bcmap'
{ // Una versión con cambios descarga solo lo que cambia.
  const d = await used({ pdf: true })
  const send = await d.update(cambiada)
  assert.deepEqual(sorted(d.asked), sorted([changedCSS, changedPDF]))
  assert.match(await (await d.get(send, changedCSS)).text(), /cambio de prueba/)
  assert.deepEqual(sorted(d.shell.files()), sorted(all))
}
{ // Y de una versión con huellas a la siguiente, igual.
  const d = new Device()
  await d.update(actual)
  d.asked = []
  const send = await d.update(cambiada)
  assert.deepEqual(d.asked, [changedCSS])
  assert.equal(d.shells.length, 1)
  assert.match(await (await d.get(send, changedCSS)).text(), /cambio de prueba/)
}
{ // Sin ningún PDF guardado, lo que cambia de pdf.js se deja para cuando haga falta.
  const d = await used()
  await d.update(cambiada)
  assert.deepEqual(d.asked, [changedCSS])
  assert.deepEqual(sorted(d.shell.files()), sorted(all.filter(f => f !== changedPDF)))
}

{ // Si la red se corta, sigue la versión anterior; el siguiente intento pide solo el resto.
  const d = new Device()
  d.broken = f => f === 'assets/reader.js'
  d.stores = (await used()).stores
  d.stores.get('libros-shell-v20261220.000000-abcdefg').items.delete(SCOPE + 'assets/reader.js')
  const send = await d.load(cambiada)
  await assert.rejects(send('install'))
  assert.ok(d.shells.includes('libros-shell-v20261220.000000-abcdefg'))
  d.broken = () => false
  d.asked = []
  await d.update(cambiada)
  assert.deepEqual(d.asked, ['assets/reader.js'])
}

{ // La página de login (200) no se guarda como si fuera un fichero de la app.
  const d = new Device()
  d.login = true
  const send = await d.load(actual)
  await assert.rejects(send('install'))
  await d.get(send, PDFJS + 'pdf.mjs')
  assert.deepEqual(d.shell.files(), [])
}

{ // Lo de la pasarela no pasa por aquí: con la app guardada en lugar de _codigo, cuando
  // tarda o falla, no se podría entrar con mala cobertura.
  const d = await used()
  const send = await d.update(actual)
  d.asked = []
  for (const f of ['_login?next=%2Flibros%2F', '_codigo', '_confirmar', '_cuenta', '_cuenta/clave']) {
    assert.equal(await send('fetch', { request: { method: 'GET', mode: 'navigate', url: SCOPE + f } }), undefined, f)
  }
  assert.deepEqual(d.asked, [])
}
