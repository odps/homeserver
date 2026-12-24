// Abre la app en un navegador donde antes estuvo otra persona (app.js), y comprueba
// que un cambio lento no tapa la página a la que se ha ido ni cambia lo que se
// eligió al subir (books.js). Lo lanza TestSharedBrowser, desde la carpeta de la app.
import assert from 'node:assert/strict'
import { browser, copyApp, wait } from './navegador.mjs'

const book = { id: 1, title: 'Uno', authors: ['x'], genres: [], format: 'epub', size: 1, visibility: 'privado', owner: 'ana', can_edit: true,
  status: 'pendiente', added_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z' }
const ana = JSON.stringify({ user: 'ana', name: 'Ana', admin: false })
const position = { location: 'x', fraction: 0.4, updated_at: '2026-01-01T00:00:00Z' }

// open abre la app con lo que dejó ana y user con la sesión; me dice si contesta.
async function open({ user, cookie, me = true }) {
  const b = browser({
    hash: '#/libros', cookie, queue: { 'ana|7': position },
    saved: { 'libros.me': ana, 'libros.lastUser': 'ana', 'libros.library.ana': JSON.stringify([book]) },
    net: async (path, opts) => {
      await wait(path === 'api/me' ? 20 : 40) // la biblioteca llega después de saber quién es
      if (path === 'api/me') {
        if (!me) throw new Error('sin red')
        return { user: b.session, name: b.session, admin: false }
      }
      if (opts.headers['X-Libros-User'] !== b.session) return { status: 412 }
      return path.startsWith('api/books?') || path === 'api/series' ? [] : { last: null }
    },
  })
  b.session = user
  b.load = await copyApp()
  await b.load('app.js')
  await wait(250)
  return b
}

let b = await open({ user: 'luis' })
assert.deepEqual(b.sent, [], 'lo que dejó ana sin enviar no sale con la sesión de luis')
assert.equal(b.reloads, 1, 'se empieza de nuevo, una vez')
assert.equal(JSON.parse(localStorage['libros.me']).user, 'luis', 'y la página vieja no lo deshace: recargaría sin fin')
assert.ok(b.stores.queue.has('ana|7'), 'ana no pierde su posición')

b = await open({ user: 'ana', me: false })
assert.deepEqual(b.sent, [], 'sin saber de quién es la sesión no se envía nada')

b = await open({ user: 'ana' })
assert.deepEqual(b.sent, [{ path: 'api/books/7/progress', as: 'ana' }], 'cuando es ella, sale')
assert.equal(b.reloads, 0)

// Con la app abierta, en otra pestaña sale ana y entra luis: el servidor contesta 412.
b.session = 'luis'
const { saveProgress } = await b.load('local.js')
const warn = console.warn
console.warn = () => {} // lo dice también en la consola
await saveProgress(8, position)
console.warn = warn
await wait(100)
assert.equal(b.reloads, 1, 'se entera y empieza de nuevo')
assert.ok(b.stores.queue.has('ana|8'), 'lo de ana espera a que vuelva')

b = await open({ user: 'luis', cookie: 'a=1; hs_salida=1' })
assert.equal(localStorage['libros.library.ana'], undefined, 'al salir desde otra app se borra la biblioteca de ana')
assert.ok(!b.names.has('libros-data'))
assert.equal(b.reloads, 0, 'y luis entra directamente')
assert.deepEqual(b.sent, [])
assert.ok(b.stores.queue.has('ana|7'))
assert.match(b.cookies[0], /^hs_salida=; path=\/; max-age=0/)

// La ficha de un libro privado: se piden sus datos y, antes de que lleguen, se abre
// el lector.
let answer
b = browser({ hash: '#/libros/1', saved: { 'libros.library.ana': JSON.stringify([book]) }, net: async path =>
  path.endsWith('/datos') ? new Promise(done => { answer = done }) : path.startsWith('api/books?') ? [book] : { book, devices: [] } })
let load = await copyApp()
Object.assign((await load('util.js')).me, { user: 'ana' })
const { show } = await load('books.js')
const search = async () => {
  location.hash = '#/libros/1'
  await show(b.view, { section: 'libros', id: '1' })
  b.view.querySelector('.lookup').querySelector('button').fire('click')
  await wait(10)
}
const reader = document.createElement('section')
for (const found of [false, true]) {
  await search()
  location.hash = '#/leer/1'
  b.view.replaceChildren(reader)
  answer({ found, book: { ...book, description: found ? 'Nueva' : '' } })
  await wait(20)
  assert.equal(b.view.children[0], reader, 'el lector sigue en pantalla')
  assert.equal(b.dialog.open, false, 'y sin el diálogo de editar encima')
}
// Sin irse, la ficha se vuelve a pintar.
await search()
const before = b.view.children[0]
answer({ found: true, book: { ...book, description: 'Nueva' } })
await wait(20)
assert.notEqual(b.view.children[0], before)

// Cada libro se sube con lo que estaba marcado al añadirlo.
const metas = []
globalThis.XMLHttpRequest = class {
  upload = {}
  status = 201
  responseText = '{}'
  open() {}
  setRequestHeader() {}
  send(form) { metas.push(JSON.parse(form.get('meta'))); setTimeout(() => this.onload(), 5) }
}
console.warn = () => {} // aquí no está foliate-js: suben sin metadatos
location.hash = '#/libros'
await show(b.view, { section: 'libros' })
b.view.querySelector('.page-head').querySelector('button').fire('click')
const input = type => b.dialog.querySelectorAll('input').find(i => i.type === type)
b.dialog.querySelector('select').value = 'privado'
input('file').fire('change', { target: { files: [new File(['a'], 'a.epub'), new File(['b'], 'b.epub')] } })
b.dialog.querySelector('select').value = 'compartido'
input('checkbox').checked = true
await wait(200)
assert.deepEqual(metas, [{ visibility: 'privado', lookup: false }, { visibility: 'privado', lookup: false }])
