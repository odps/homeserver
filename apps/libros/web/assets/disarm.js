// Los libros traen páginas enteras, con lo que quiera quien las hizo. La CSP ya frena
// los scripts en línea y los del propio libro; esto quita además los que apuntan a este
// servidor, que ella deja pasar, y las páginas suyas dentro de la del libro.
//
// Los elementos se vacían, no se quitan: la posición guardada (el CFI) cuenta los que
// hay delante, y con uno menos se abriría por otro sitio.
const PAGES = ['iframe', 'frame', 'embed', 'object']

export function disarm(doc) {
  let changed = false
  const drop = (el, attr) => { el.removeAttribute(attr); changed = true }
  for (const el of doc.querySelectorAll('*')) {
    const tag = el.localName.toLowerCase()
    for (const { name, value } of [...el.attributes]) {
      const attr = name.toLowerCase()
      const link = /^(.+:)?(src|href|data)$/.test(attr)
      if (attr.startsWith('on')
        || tag === 'script' && link
        || tag === 'base'
        || PAGES.includes(tag) && (attr === 'srcdoc' || link && !value.startsWith('blob:')) // blob: es del propio libro
        || tag === 'meta' && attr === 'http-equiv' && /refresh/i.test(value)) drop(el, name)
    }
    if (tag === 'script' && el.textContent) {
      el.textContent = ''
      changed = true
    }
  }
  // Una hoja XSLT rehace la página entera, scripts incluidos. Con «&» podría esconder su tipo.
  for (const node of [...doc.childNodes]) {
    if (node.target === 'xml-stylesheet' && /&|xsl|xml/i.test(node.data)) {
      node.remove()
      changed = true
    }
  }
  return changed
}

// parserOf dice cómo lee el navegador ese tipo si se abre como página; nada, si no es una. El tipo
// lo pone el libro: «text/xml» también ejecuta los scripts que lleve.
export function parserOf(type) {
  const t = String(type ?? '').split(';')[0].trim().toLowerCase()
  if (['text/html', 'application/xhtml+xml', 'image/svg+xml'].includes(t)) return t
  return /^text\/xsl$|[/+]xml$/.test(t) ? 'application/xml' : ''
}

// En HTML hay sitios que aquí se leen de una manera y en la página de otra (un <template> que se
// abre solo, un <noscript>): además, la página se lo prohíbe a sí misma. Va en la cabecera, que
// el CFI no cuenta, detrás de lo que decide cómo se maqueta.
const POLICY = `<meta http-equiv="Content-Security-Policy" content="script-src 'none'; frame-src blob:">`
export const forbid = html => html.replace(/^\uFEFF?(?:\s|<!--[^]*?-->|<\?[^>]*>)*(?:<!doctype[^>]*>)?/i, start => start + POLICY)

function clean(data, type) {
  const doc = new DOMParser().parseFromString(data, type)
  const changed = disarm(doc)
  if (type === 'text/html') return forbid(changed ? `<!DOCTYPE html>${doc.documentElement.outerHTML}` : data)
  // Sin cambios, tal cual: volver a escribirla podría cambiar algún espacio.
  return changed || doc.querySelector('parsererror') ? new XMLSerializer().serializeToString(doc) : data
}

// guardBook lo hace con cada página que foliate-js prepara, antes de pintarla.
export function guardBook(book) {
  book.transformTarget?.addEventListener('load', ({ detail }) => { if (detail.isScript) detail.allow = false })
  book.transformTarget?.addEventListener('data', ({ detail }) => {
    const { data } = detail, type = parserOf(detail.type)
    if (type) detail.data = Promise.resolve(data).then(async d => clean(d instanceof Blob ? await d.text() : d, type))
  })
  if (book.opf) return // un EPUB avisa de todo; de los capítulos de un MOBI no se avisa
  for (const section of book.sections) {
    if (section.unload) continue // un CBZ: sus páginas las escribe foliate-js, y las suelta
    const { load } = section
    let done // foliate-js guarda la dirección de cada capítulo, y aquí igual
    section.load = () => done ??= (async () => {
      const src = await load.call(section)
      if (typeof src !== 'string') return src // las páginas de un PDF, que son de foliate-js
      const page = await (await fetch(src)).blob()
      const type = parserOf(page.type)
      if (!type) return src
      const before = await page.text(), after = clean(before, type)
      return after === before ? src : URL.createObjectURL(new Blob([after], { type }))
    })().catch(e => { done = null; throw e })
  }
}
