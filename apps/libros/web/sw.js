// Service worker de Libros: la app y foliate-js se guardan al instalar para
// abrir sin conexión; los libros guardados se sirven desde el dispositivo; la
// biblioteca se pide a la red y, si no hay, se usa la última copia.
// El servidor pone aquí la huella de cada fichero de la app y una versión que
// sale de ellas: este fichero solo cambia, y el navegador solo instala uno
// nuevo, cuando cambia la interfaz; no en cada despliegue.
const VERSION = '__VERSION__'
const FILES = '__FILES__'
const SHELL = 'libros-shell'
const CACHE = `${SHELL}-${VERSION}`
const DATA = 'libros-data'
const COVERS = 'libros-covers'
const BOOKS = 'libros-books'

// pdf.js, con sus fuentes y tablas de caracteres, es casi todo el peso y solo
// hace falta para los PDF: no se descarga hasta que se abre o se guarda uno.
const isPdfjs = f => f.startsWith('vendor/foliate/vendor/pdfjs/')
const PDFJS = Object.keys(FILES).filter(isPdfjs)
const CORE = Object.keys(FILES).filter(f => !isPdfjs(f))

self.addEventListener('install', event => {
  event.waitUntil((async () => {
    // Con un PDF guardado para leer sin red, pdf.js es tan necesario como la app.
    const need = await savedPDF() ? [...CORE, ...PDFJS] : CORE
    // Si falta algo no se instala: sigue la versión anterior, que está entera y
    // abre sin conexión. No se empieza de cero: lo descargado se queda, y el
    // próximo intento (al abrir o en una hora) pide solo el resto.
    if (!await fill(need)) throw new Error('la versión nueva no ha llegado entera')
    await fill(PDFJS, { download: false })
    await self.skipWaiting()
  })())
})

self.addEventListener('activate', event => {
  event.waitUntil((async () => {
    // Borra las versiones anteriores de la app (los libros y portadas se quedan).
    for (const name of await caches.keys()) {
      if (name.startsWith(SHELL + '-') && name !== CACHE) await caches.delete(name)
    }
    await self.clients.claim()
  })())
})

// La página avisa cuando guarda un PDF: con lo que hace falta para leer ese, no
// se podría abrir otro sin conexión.
self.addEventListener('message', event => {
  if (event.data === 'pdf') event.waitUntil(fill(PDFJS))
})

async function savedPDF() {
  const books = await caches.open(BOOKS)
  for (const req of await books.keys()) {
    const resp = await books.match(req)
    if (resp?.headers.get('Content-Type')?.includes('pdf')) return true
  }
  return false
}

// same dice si la respuesta es ese fichero, y no otra versión o una página de
// error o de login.
async function same(resp, file) {
  if (resp.status !== 200) return false
  const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', await resp.clone().arrayBuffer()))
  return [...sum.slice(0, 16)].map(b => b.toString(16).padStart(2, '0')).join('') === FILES[file]
}

// fill deja esos ficheros en la caché de esta versión. Los que no han cambiado
// se copian de la anterior; los demás se descargan, por tandas y con un
// reintento. Devuelve si han llegado todos.
async function fill(files, { download = true } = {}) {
  const cache = await caches.open(CACHE)
  const older = []
  for (const name of await caches.keys()) {
    if (name.startsWith(SHELL + '-') && name !== CACHE) older.push(await caches.open(name))
  }
  // Sin sitio en el dispositivo no se guarda, pero la versión nueva sirve igual
  // con red.
  const put = (f, resp) => cache.put(f, resp).catch(e => console.warn('sin guardar', f, e))
  const get = async f => {
    if (await cache.match(f)) return true
    for (const c of older) {
      const resp = await c.match(f)
      if (resp && await same(resp, f)) {
        await put(f, resp)
        return true
      }
    }
    for (let i = 0; download && i < 2; i++) {
      try {
        const resp = await fetch(new Request(f, { cache: 'no-cache' }))
        if (await same(resp, f)) {
          await put(f, resp)
          return true
        }
      } catch {}
    }
    return false
  }
  let all = true
  for (let i = 0; i < files.length; i += 8) {
    all = (await Promise.all(files.slice(i, i + 8).map(get))).every(Boolean) && all
  }
  return all
}

const scope = new URL(self.registration.scope)

self.addEventListener('fetch', event => {
  const req = event.request
  const url = new URL(req.url)
  if (req.method !== 'GET' || url.origin !== scope.origin || !url.pathname.startsWith(scope.pathname)) return
  const path = url.pathname.slice(scope.pathname.length)
  // Entrar, el código y Mi cuenta son de la pasarela: tal cual. Con la app guardada en
  // su lugar cuando tardan, con mala cobertura no se podría entrar.
  if (path.startsWith('_')) return

  // Navegación: a la red (la pasarela puede pedir login), pero sin esperarla
  // más de unos segundos si hay app guardada: con cobertura a medias la red no
  // falla, se queda colgada, y la app no abriría nunca.
  if (req.mode === 'navigate') {
    event.respondWith((async () => {
      const saved = await (await caches.open(CACHE)).match('./')
      if (!saved) return fetch(req)
      try {
        const resp = await within(fetch(req), 4000)
        return resp.status >= 500 ? saved : resp // pasarela o túnel caídos: la guardada
      } catch {
        return saved
      }
    })())
    return
  }
  // El catálogo público solo funciona con red: no se guarda en el dispositivo.
  if (path.startsWith('api/catalog/')) return
  // Ni lo que se busca de un libro en internet: sin red no sirve de nada.
  if (path.startsWith('api/meta/') || path.startsWith('api/isbn/')) return
  if (/^api\/books\/\d+\/file$/.test(path)) {
    event.respondWith(caches.open(BOOKS).then(c => c.match(req)).then(hit => hit ?? fetch(req)))
    return
  }
  // Portadas de las series que sigues; las de los resultados de búsqueda, no.
  if (/^api\/series\/\d+\/portada$/.test(path)) {
    event.respondWith(cacheFirst(COVERS, req))
    return
  }
  if (path === 'api/series/portada' || path === 'api/series/buscar') return
  if (/^api\/books\/\d+\/cover$/.test(path)) {
    event.respondWith(cacheFirst(COVERS, req))
    return
  }
  if (path.startsWith('api/')) {
    event.respondWith(networkFirst(DATA, req))
    return
  }
  // Ficheros de la app y de foliate-js, de la versión activa.
  const file = path || './'
  if (Object.hasOwn(FILES, file)) event.respondWith(shell(event, file))
})

// shell: de la versión guardada y, si falta (pdf.js, la primera vez), de la red,
// guardándolo para la próxima.
async function shell(event, file) {
  const cache = await caches.open(CACHE)
  const hit = await cache.match(file)
  if (hit) return hit
  const resp = await fetch(event.request)
  const saved = resp.clone()
  event.waitUntil(same(saved, file).then(ok => ok && cache.put(file, saved)).catch(() => {}))
  return resp
}

async function cacheFirst(name, req) {
  const cache = await caches.open(name)
  const hit = await cache.match(req)
  if (hit) return hit
  const resp = await fetch(req)
  if (resp.ok) cache.put(req, resp.clone())
  return resp
}

// within rechaza si la promesa tarda más de ms.
function within(p, ms) {
  return Promise.race([p, new Promise((_, reject) => setTimeout(() => reject(new Error('sin respuesta')), ms))])
}

// networkFirst: lo último de la red y, si no hay o tarda, la última copia.
// Si la red contesta tarde, la copia se actualiza igualmente para la próxima.
async function networkFirst(name, req) {
  const cache = await caches.open(name)
  const net = fetch(req).then(resp => {
    if (resp.ok) cache.put(req, resp.clone())
    return resp
  })
  const hit = await cache.match(req)
  if (!hit) return net
  try {
    return await within(net, 5000)
  } catch {
    net.catch(() => {})
    return copy(hit)
  }
}

// copy marca una respuesta guardada para que la app sepa que el servidor no
// ha contestado (y lo diga).
function copy(resp) {
  const headers = new Headers(resp.headers)
  headers.set('X-Libros-Copia', '1')
  return new Response(resp.body, { status: resp.status, statusText: resp.statusText, headers })
}
