// El lector de la web (apps/libros/web/assets/reader.js) sin su interfaz: aquí las barras son de Android.
// Con la app solo habla por un puerto de mensajes. Los scripts del libro no se ejecutan: lo impide la
// CSP que pone LibrosWebView.kt, la misma con la que se sirve la web, y más cerrada.
import { makeBook } from './foliate/view.js'
import { guardBook } from './foliate/disarm.js' // el de la web: quita además las redirecciones, que dejaban una página de error

// Los estilos de la web, con sus ajustes de serie. La posición no depende de ellos, pero así se ve igual.
// Los colores los pone la app. `impone`: aunque el libro traiga los suyos.
function css({ fondo: bg, tinta: fg, enlace: link, oscuro, impone: force, letra }) {
  return `
    html { color-scheme: ${oscuro ? 'dark' : 'light'}; ${force ? `color: ${fg} !important; background: ${bg} !important;` : ''} }
    html { font-size: ${letra}% !important; }
    ${force ? `body, p, div, span, li, h1, h2, h3, h4, h5, h6, td, th, blockquote { color: inherit !important; background-color: transparent !important; }` : ''}
    a:link, a:visited { color: ${link} !important; }
    p, li, blockquote, dd {
      line-height: 1.5 !important; text-align: justify;
      hyphens: auto; -webkit-hyphens: auto; widows: 2; orphans: 2;
    }
    [align="center"] { text-align: center; } [align="right"] { text-align: right; }
    pre { white-space: pre-wrap !important; }
    img, svg { max-width: 100%; }
    ${oscuro ? 'img { filter: brightness(.88); }' : ''}
  `
}

// El libro se pide por trozos, según hacen falta: entero en un Blob, uno grande acabaría en claro en el
// disco del navegador. foliate-js solo usa esto de un File.
class Libro {
  constructor(name, de, size) { Object.assign(this, { name, de, size, type: '' }) }
  slice(a = 0, b = this.size) {
    const desde = Math.min(Math.max(a, 0), this.size)
    return new Libro(this.name, this.de + desde, Math.max(Math.min(b, this.size) - desde, 0))
  }
  async arrayBuffer() {
    if (!this.size) return new ArrayBuffer(0)
    const r = await fetch(`libro/${this.de}-${this.de + this.size}`)
    if (!r.ok) throw new Error('no se puede leer')
    const b = await r.arrayBuffer()
    if (b.byteLength !== this.size) throw new Error('cortado')
    return b
  }
}

let app, fv
const di = m => app.postMessage(JSON.stringify(m))

// Solo cuenta lo que mueve la persona. Abrir, girar o cambiar la letra también recolocan, y guardarlo
// taparía lo que se haya leído mientras en otro aparato.
let mueve = false, cuando = -Infinity
const gesto = () => { mueve = true; cuando = performance.now() }

function indice(items, nivel = 0) {
  return (items ?? []).flatMap(i => [{ texto: i.label?.trim() || 'Sin título', a: i.href, nivel }, ...indice(i.subitems, nivel + 1)])
}

function ajusta(a) {
  document.body.style.background = a.fondo
  fv.renderer.setStyles?.(css(a))
}

// Un toque a los lados pasa página; en el centro, saca las barras. En enlaces y con algo seleccionado, no.
function toques(doc) {
  doc.addEventListener('touchmove', gesto, { passive: true })
  doc.addEventListener('click', e => {
    if (e.target.closest?.('a[href]')) return gesto()
    if (doc.getSelection()?.toString()) return
    // El iframe puede ser más ancho que la pantalla, y en un libro de páginas fijas va a escala: en la
    // pantalla, el toque está en otro sitio.
    const marco = doc.defaultView.frameElement?.getBoundingClientRect()
    toque(marco ? marco.left + e.clientX * marco.width / doc.defaultView.innerWidth : e.clientX)
  })
}

function toque(x) {
  const lado = x / innerWidth
  if (lado > .3 && lado < .7) return di({ que: 'centro' })
  gesto()
  if (lado <= .3) fv.goLeft()
  else fv.goRight()
}

async function empieza({ lugar, parte }) {
  const sitio = lugar && fv.resolveNavigation(lugar)
  if (sitio && fv.book.sections[sitio.index]) {
    try { return await fv.init({ lastLocation: lugar }) } catch { /* por cuánto llevaba, entonces */ }
  }
  if (lugar && parte > 0) return fv.goToFraction(parte)
  return fv.init({ showTextStart: true })
}

const ordenes = {
  async abre(m) {
    fv = document.createElement('foliate-view')
    document.body.append(fv)
    const libro = await makeBook(new Libro(m.nombre, 0, m.tamano))
    guardBook(libro)
    await fv.open(libro)
    ajusta(m)
    if (!fv.isFixedLayout) for (const [k, v] of Object.entries({ flow: 'paginated', margin: '48px', gap: '6%', 'max-inline-size': '720px', 'max-column-count': '2' })) fv.renderer.setAttribute(k, v)
    let antes = null, suya = false
    fv.addEventListener('relocate', ({ detail: d }) => {
      // La primera tras el gesto, aunque tarde en cargar el capítulo, y las que vengan enseguida.
      const hace = performance.now() - cuando
      // Sin haber cambiado de página no cuenta, salvo que afine lo que lleva de la que acaba de contar.
      suya = hace < (mueve ? 10_000 : 1_500) && (suya || d.cfi !== antes)
      mueve = false
      antes = d.cfi
      const texto = d.tocItem?.label?.trim() || (d.location ? `pos. ${d.location.current + 1} de ${d.location.total}` : '')
      di({ que: 'va', lugar: d.cfi, parte: Math.min(1, Math.max(0, d.fraction || 0)), texto, a: d.tocItem?.href, suya })
    })
    fv.addEventListener('load', e => toques(e.detail.doc))
    fv.addEventListener('click', e => { if (e.target === fv) toque(e.clientX) }) // los márgenes
    fv.addEventListener('touchmove', gesto, { passive: true }) // que también se deslizan
    fv.addEventListener('external-link', e => {
      e.preventDefault()
      di({ que: 'enlace', a: e.detail.a.href })
    })
    await empieza(m)
    di({ que: 'abierto', indice: indice(fv.book.toc).slice(0, 2000) })
  },
  ajusta,
  // En un libro que se lee de derecha a izquierda, el volumen y los botones también avanzan.
  sigue() { gesto(); fv.next() },
  vuelve() { gesto(); fv.prev() },
  a(m) { gesto(); return fv.goTo(m.a) },
  parte(m) { gesto(); return fv.goToFraction(m.parte) },
  // A donde se iba en otro aparato: ya está guardado allí.
  lugar(m) { return empieza(m) },
}

addEventListener('message', e => {
  if (app || !e.ports[0]) return
  app = e.ports[0]
  app.onmessage = async ({ data }) => {
    const m = JSON.parse(data)
    try {
      await ordenes[m.que](m)
    } catch {
      if (m.que === 'abre') di({ que: 'mal' })
    }
  }
})
