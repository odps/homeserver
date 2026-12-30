// Comprueba lo que hace Administración (panel.js) cuando se queda sin sesión, con una
// página de mentira. Lo lanza TestAdministracionSinSesion, desde la carpeta del paquete.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const script = await readFile('administracion/web/static/panel.js', 'utf8')

const cerrada = () => ({ dataset: { refresh: '/panel/frag/users', interval: '1' }, querySelector: () => null, contains: () => false, closest: () => null })

// abre pone la página en esa dirección, contesta status al primer refresco y dice si se ha
// recargado y qué aviso ha salido.
async function abre(pathname, status, seccion = cerrada, toast = null) {
  const res = { recargas: 0, aviso: '', href: '', pedidos: 0 }
  const nodo = () => ({
    texto: '', setAttribute() {},
    set textContent(t) { this.texto = t }, get textContent() { return this.texto },
    append(...x) { this.texto += x.map(y => y.texto ?? y).join(''); res.href = x.find(y => y.href)?.href ?? '' },
  })
  const entorno = {
    document: {
      hidden: false, activeElement: null, addEventListener() {}, createElement: nodo,
      querySelectorAll: q => (q === '[data-refresh]' ? [seccion(), seccion()] : []),
      querySelector: q => (q === '.content' ? { prepend(p) { assert.equal(res.aviso, '', 'un aviso y no más'); res.aviso = p.texto } } : q.startsWith('.toast') ? toast : null),
    },
    location: { pathname, search: '', hash: '', reload() { res.recargas++ } },
    fetch: async () => { res.pedidos++; return { status, ok: status === 200, text: async () => '' } },
    // Cada sección se refresca una vez, sin esperar; el aviso (7 s) se va también al momento.
    setTimeout: (() => { let n = 0; return (f, ms) => { if (ms === 7000 || n++ < 2) queueMicrotask(f) } })(),
    getComputedStyle: e => ({ position: e.position }),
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

// Lo que llega cuando ya se está con un formulario de esa sección no lo pisa.
let abierto = null, pisado = false
r = await abre('/administracion/', 200, () => ({
  ...cerrada(), querySelector: q => (q === 'details[open]' ? abierto : null),
  get dataset() { return { get refresh() { queueMicrotask(() => { abierto = {} }); return '/panel/frag/users' }, interval: '1' } },
  set innerHTML(_) { pisado = true },
}))
assert.ok(abierto && !pisado, 'pisa lo que se está escribiendo')

// El aviso que sale en su sitio se queda en él, aunque luego se vaya a una sección. De los
// que flotan se va solo el que no dice que algo ha fallado.
for (const [position, error, quieto, seVa] of [['static', false, true, false], ['static', true, true, false], ['fixed', false, false, true], ['fixed', true, false, false]]) {
  const clases = new Set(error ? ['toast', 'error'] : ['toast'])
  const lista = { add: c => clases.add(c), contains: c => clases.has(c) }
  await abre('/panel/users', 200, () => ({ ...cerrada(), set innerHTML(_) {} }), { position, classList: lista, remove() {} })
  assert.deepEqual([clases.has('quieto'), clases.has('is-leaving')], [quieto, seVa], `${position}, error: ${error}`)
}
