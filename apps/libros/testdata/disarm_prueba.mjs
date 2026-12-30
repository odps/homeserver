// Lo que disarm quita de las páginas de un libro, y que no quita ningún elemento: la
// posición guardada los cuenta. Lo lanza TestBookScripts, desde la carpeta de la app.
import assert from 'node:assert/strict'
import { copyApp } from './navegador.mjs'

const { disarm, forbid, guardBook, parserOf } = await (await copyApp())('disarm.js')

const el = (localName, attrs = {}, textContent = '') => ({ localName, textContent,
  get attributes() { return Object.entries(attrs).map(([name, value]) => ({ name, value })) },
  removeAttribute: name => { delete attrs[name] }, attrs })
const page = (...els) => ({ els, childNodes: [], querySelectorAll: () => els })

const bad = page(
  el('script', { src: '/libros/assets/app.js', type: 'module' }), el('script', { 'xlink:href': 'https://otra.example/x.js' }), el('SCRIPT', {}, 'alert(1)'),
  el('base', { href: 'https://otra.example/' }), el('iframe', { src: '/', srcdoc: '<p>' }), el('object', { data: '/x' }), el('embed', { src: 'x' }),
  el('meta', { 'http-equiv': 'Refresh', content: '0;/' }), el('img', { src: 'blob:a', onerror: 'x()' }), el('svg', { onload: 'x()' }))
assert.equal(disarm(bad), true)
assert.equal(bad.els.length, 10, 'siguen todos los elementos')
assert.deepEqual(bad.els.map(e => e.attrs), [{ type: 'module' }, {}, {}, {}, {}, {}, {}, { content: '0;/' }, { src: 'blob:a' }, {}])
assert.equal(bad.els[2].textContent, '')

const good = page(el('p', { id: 'a', class: 'on' }), el('a', { href: 'c2.xhtml#n1' }), el('img', { src: 'blob:b', alt: 'x' }), el('iframe', { src: 'blob:c' }),
  el('object', { data: 'blob:d' }), el('meta', { 'http-equiv': 'Content-Type', content: 'text/html' }), el('link', { href: 'blob:e' }))
assert.equal(disarm(good), false, 'a un libro normal no se le toca nada')

// Una hoja XSLT haría otra página, con sus scripts; las de estilos se quedan.
const sheets = ['type="text/css" href="blob:a"', 'type="text/xsl" href="#a"', 'type="text/&#120;sl" href="#a"'].map(data => ({ target: 'xml-stylesheet', data, remove() { this.gone = true } }))
assert.equal(disarm({ ...page(), childNodes: sheets }), true)
assert.deepEqual(sheets.map(n => !!n.gone), [false, true, true])

// Todo lo que el navegador abre como página se mira, lo llame como lo llame el libro.
for (const [type, how] of [['text/html', 'text/html'], ['Text/HTML; charset=utf-8', 'text/html'], ['application/xhtml+xml', 'application/xhtml+xml'], ['image/svg+xml', 'image/svg+xml'],
  ['text/xml', 'application/xml'], ['application/xml', 'application/xml'], ['Text/XML; a=b', 'application/xml'], ['application/algo+xml', 'application/xml'], ['text/xsl', 'application/xml'],
  ['text/css', ''], ['image/png', ''], ['', ''], [undefined, '']]) assert.equal(parserOf(type), how, type)

// La prohibición va la primera en la cabecera, detrás del DOCTYPE: sin él, la página se maquetaría de otra manera.
for (const [start, rest] of [['<!DOCTYPE html>', '<html><head>'], ['<?xml version="1.0"?>\n<!-- a > b -->\n<!doctype html PUBLIC "x">', '\n<html>'], ['', '<p>Hola</p><!DOCTYPE html>']]) {
  const out = forbid(start + rest)
  assert.ok(out.startsWith(start + '<meta http-equiv="Content-Security-Policy" content="script-src \'none\'') && out.endsWith('>' + rest), out)
}

// El corte de foliate-js: un fichero que es un script no se llega a cargar.
const book = { opf: {}, transformTarget: new EventTarget() }
guardBook(book)
for (const isScript of [true, false]) {
  const event = Object.assign(new Event('load'), { detail: { isScript, allow: true } })
  book.transformTarget.dispatchEvent(event)
  assert.equal(event.detail.allow, !isScript)
}
