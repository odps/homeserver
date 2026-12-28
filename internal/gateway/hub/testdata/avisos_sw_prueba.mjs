// Prueba el service worker de los avisos con un navegador de mentira. Lo lanza
// TestServiceWorker, desde la carpeta del paquete.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const script = await readFile('web/static/avisos-sw.js', 'utf8')
const CASA = 'https://casa.example'

// pon carga el service worker. contesta es lo que da el servidor; abiertas, las páginas.
function pon(contesta, abiertas = []) {
  const res = { oye: {}, notas: [], pedidos: [], abre: [], mensajes: [] }
  const ventanas = abiertas.map(url => ({ url: CASA + url, postMessage: m => res.mensajes.push(url + ':' + m), async focus() { res.abre.push('foco ' + url); return this } }))
  const self = {
    location: { origin: CASA }, skipWaiting() {}, addEventListener: (que, f) => { res.oye[que] = f },
    clients: { claim() {}, matchAll: async () => ventanas, openWindow: async u => { res.abre.push(u) } },
    registration: { showNotification: async (titulo, o) => { res.notas.push({ titulo, ...o }) }, pushManager: { subscribe: async () => { res.suscrito = true; return { toJSON: () => ({ endpoint: 'e', keys: {} }) } } } },
  }
  const fetch = async (url, o = {}) => { res.pedidos.push([o.method ?? 'GET', url, String(o.body ?? '')]); assert.equal(o.redirect, 'manual'); return contesta(url) }
  new Function('self', 'fetch', script)(self, fetch)
  res.lanza = async (que, e) => { let espera; res.oye[que]({ ...e, waitUntil: p => { espera = p } }); await espera }
  res.push = datos => res.lanza('push', { data: datos === undefined ? null : { json: () => JSON.parse(datos) } })
  return res
}
const da = (status, cuerpo, mas) => ({ status, ok: status === 200, type: 'basic', json: async () => cuerpo, text: async () => cuerpo, ...mas })
const uno = '{"v":1,"id":"abc"}'

// Lo que dice el servidor, recortado, y sin sonido si lo pide.
let r = pon(() => da(200, { titulo: 'Dentista', cuerpo: 'ñ'.repeat(500), enlace: '/agenda/', silencioso: true }), ['/avisos/', '/agenda/'])
await r.push(uno)
assert.equal(r.notas.length, 1)
assert.deepEqual([r.notas[0].titulo, [...r.notas[0].body].length, r.notas[0].tag, r.notas[0].silent], ['Dentista', 200, 'abc', true])
assert.deepEqual(r.pedidos, [['GET', '/avisos/api/aviso/abc', '']])
assert.deepEqual(r.mensajes, ['/avisos/:aviso'], 'solo se avisa a la bandeja')

// Con varias líneas, hasta la última que cabe entera.
r = pon(() => da(200, { titulo: 'Buenos días', cuerpo: ('a'.repeat(59) + '\n').repeat(5) }))
await r.push(uno)
assert.equal(r.notas[0].body, ('a'.repeat(59) + '\n').repeat(3).trimEnd() + '…')

// Pase lo que pase sale una, y sin nada de más.
const NUEVO = 'Tienes un aviso nuevo.', ENTRA = 'Tienes un aviso. Entra para verlo.'
for (const [contesta, datos, dice] of [
  [() => da(401), uno, ENTRA], [() => da(0, '', { type: 'opaqueredirect' }), uno, ENTRA],
  [() => da(404), uno, NUEVO], [() => da(503), uno, NUEVO], [() => { throw new TypeError('sin red') }, uno, NUEVO],
  [() => da(200, {}), uno, NUEVO], [() => da(200, { titulo: 'no' }), undefined, NUEVO],
  [() => da(200, { titulo: 'no' }), 'basura', NUEVO], [() => da(200, { titulo: 'no' }), '{"id":"../../libros/x"}', NUEVO],
]) {
  r = pon(contesta)
  await r.push(datos)
  assert.deepEqual(r.notas.map(n => [n.titulo, n.body]), [[dice, '']])
}

// Al tocarla: se marca leída con el testigo de la página, y se abre solo lo de este servidor.
const toca = async (enlace, abiertas) => {
  const r = pon(url => da(200, url === '/avisos/' ? '<details data-csrf="testigo_1">' : ''), abiertas)
  await r.lanza('notificationclick', { notification: { close() {}, data: { id: 'abc', enlace } } })
  assert.deepEqual(r.pedidos.at(-1), ['POST', '/avisos/leidos', 'csrf=testigo_1&id=abc'])
  return r.abre
}
assert.deepEqual(await toca('/libros/serie/3'), [CASA + '/libros/serie/3'])
assert.deepEqual(await toca('https://casa.example:8443/jobs'), ['https://casa.example:8443/jobs'])
assert.deepEqual(await toca('/libros/', ['/', '/libros/']), ['foco /libros/'])
for (const malo of ['https://malo.example/', '//malo.example/', 'javascript:alert(1)', 'http://casa.example/', 'https://x@casa.example/', '']) {
  assert.deepEqual(await toca(malo), [CASA + '/avisos/'], malo)
}

// Si el navegador cambia la suscripción, solo se rehace la que sigue activada.
// Sin la clave del servidor no se intenta.
for (const [este, clave, rehace] of [[true, 'k', true], [false, 'k', false], [true, '', false]]) {
  r = pon(url => da(200, url.endsWith('estado') ? { clave, suscripciones: [{ id: 'p', este }] } : '<details data-csrf="t">'))
  await r.lanza('pushsubscriptionchange', {})
  assert.equal(Boolean(r.suscrito), rehace)
}
