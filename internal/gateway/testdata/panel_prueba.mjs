// Comprueba lo que hace Administración (panel.js) cuando se queda sin sesión, con una
// página de mentira. Lo lanza TestAdministracionSinSesion, desde la carpeta del paquete.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const script = await readFile('administracion/web/static/panel.js', 'utf8')

// abre pone la página en esa dirección, contesta status al primer refresco y dice si se ha
// recargado y qué aviso ha salido.
async function abre(pathname, status) {
  const res = { recargas: 0, aviso: '', href: '', pedidos: 0 }
  const nodo = () => ({
    texto: '', setAttribute() {},
    set textContent(t) { this.texto = t }, get textContent() { return this.texto },
    append(...x) { this.texto += x.map(y => y.texto ?? y).join(''); res.href = x.find(y => y.href)?.href ?? '' },
  })
  const seccion = () => ({ dataset: { refresh: '/panel/frag/users', interval: '1' }, querySelector: () => null, contains: () => false })
  const entorno = {
    document: {
      hidden: false, activeElement: null, addEventListener() {}, createElement: nodo,
      querySelectorAll: q => (q === '[data-refresh]' ? [seccion(), seccion()] : []),
      querySelector: q => (q === '.content' ? { prepend(p) { assert.equal(res.aviso, '', 'un aviso y no más'); res.aviso = p.texto } } : null),
    },
    location: { pathname, search: '', hash: '', reload() { res.recargas++ } },
    fetch: async () => { res.pedidos++; return { status, ok: status === 200, text: async () => '' } },
    // Cada sección se refresca una vez, sin esperar.
    setTimeout: (() => { let n = 0; return f => { if (n++ < 2) queueMicrotask(f) } })(),
    window: {},
  }
  new Function(...Object.keys(entorno), script)(...Object.values(entorno))
  await new Promise(done => setTimeout(done, 20))
  assert.ok(res.pedidos > 0, 'no se refresca nada')
  return res
}

// Lo que contesta «Nueva contraseña» o «Crear token» solo está en esa página: no se recarga.
let r = await abre('/panel/users', 401)
assert.equal(r.recargas, 0, 'se pierde la contraseña recién creada')
assert.match(r.aviso, /sesión se ha cerrado.*copia/)
assert.equal(r.href, '/_login?next=%2Fadministracion%2F')

r = await abre('/administracion/', 401)
assert.equal(r.aviso, '')
assert.ok(r.recargas > 0, 'sin sesión se queda enseñando lo de antes')

r = await abre('/administracion/', 403)
assert.equal(r.recargas, 0)
assert.match(r.aviso, /10 minutos/)
assert.equal(r.href, '/_confirmar?next=%2Fadministracion%2F')

r = await abre('/panel/users', 200)
assert.deepEqual([r.recargas, r.aviso], [0, ''])
