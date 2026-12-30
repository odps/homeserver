// Lector: foliate-js a pantalla completa con barras que aparecen al tocar el
// centro, zonas laterales para pasar página, índice y ajustes de lectura.
// Guarda la posición en cada cambio de página (con un pequeño retardo) y, al
// abrir, continúa desde la posición más reciente de cualquier dispositivo.
import { h, icon, api, pct, toast, Offline } from './util.js'
import { cachedLibrary, loadFile, localProgress, saveProgress } from './local.js'
import { readerSettings as settings, saveReaderSettings as saveSettings, syncSettings } from './settings.js'
import { THEMES, themeOf, withTheme, colorsOf } from './read-theme.js'
import { guardBook } from './disarm.js'

const margins = { narrow: ['24px', '3%'], normal: ['48px', '6%'], wide: ['64px', '10%'] }
const fonts = { original: '', serif: 'Georgia, "Iowan Old Style", "Palatino Linotype", serif', sans: 'system-ui, -apple-system, "Segoe UI", Roboto, sans-serif' }

// Estilos que se inyectan en el libro. En sepia y en oscuro se fuerzan los
// colores, porque muchos libros fijan texto negro sobre blanco.
function css(s) {
  const { bg, fg, link, dark } = colorsOf(themeOf(s))
  const force = dark || s.theme === 'sepia'
  return `
    html { color-scheme: ${dark ? 'dark' : 'light'}; ${force ? `color: ${fg} !important; background: ${bg} !important;` : ''} }
    html { font-size: ${s.size}% !important; }
    ${force ? `body, p, div, span, li, h1, h2, h3, h4, h5, h6, td, th, blockquote { color: inherit !important; background-color: transparent !important; }` : ''}
    a:link, a:visited { color: ${link} !important; }
    ${fonts[s.font] ? `body, p, div, span, li, blockquote { font-family: ${fonts[s.font]} !important; }` : ''}
    p, li, blockquote, dd {
      line-height: ${s.spacing} !important;
      text-align: ${s.justify ? 'justify' : 'start'};
      hyphens: auto; -webkit-hyphens: auto;
      widows: 2; orphans: 2;
    }
    [align="center"] { text-align: center; } [align="right"] { text-align: right; }
    pre { white-space: pre-wrap !important; }
    img, svg { max-width: 100%; }
    ${dark ? 'img { filter: brightness(.88); }' : ''}
  `
}

let current = null // { view, book, save }

export async function showReader(view, id) {
  closeReader()
  // Los ajustes de la cuenta pueden haber cambiado en otro dispositivo; sin
  // red (o si tarda) se usan los de aquí.
  await Promise.race([syncSettings(), new Promise(r => setTimeout(r, 1500))])
  const s = settings()
  const root = h('div', { class: 'reader immersive', 'data-theme': themeOf(s) })
  const loading = h('div', { class: 'loading' }, 'Abriendo…')
  root.append(loading)
  view.replaceChildren(root)

  // Metadatos (red o copia local) y posición más reciente.
  let book, serverLast
  try {
    ({ book } = await api(`api/books/${id}`))
    serverLast = book.last
  } catch (e) {
    if (!(e instanceof Offline)) { loading.textContent = e.said ? e.message : 'No se ha podido abrir el libro.'; return }
    book = cachedLibrary().find(b => b.id === id)
    serverLast = book?.last
    if (!book) { loading.textContent = 'Sin conexión, y este libro no está guardado en el dispositivo.'; return }
  }
  document.title = book.title
  const local = await localProgress(id)
  const start = [serverLast, local].filter(Boolean).sort((a, b) => new Date(b.updated_at) - new Date(a.updated_at))[0]

  let file
  try {
    // Los libros que se abren quedan guardados para leer sin conexión, salvo los
    // muy grandes (se pueden guardar a mano desde la ficha).
    file = await loadFile(book, { keep: book.size < 50 * 1024 * 1024, onProgress: f => { loading.textContent = `Descargando ${pct(f)}` } })
  } catch (e) {
    loading.textContent = e.said || e instanceof Offline ? e.message : 'No se ha podido abrir el libro.'
    return
  }

  const { makeBook } = await import('../vendor/foliate/view.js')
  const fv = document.createElement('foliate-view')
  root.prepend(fv)
  try {
    const opened = await makeBook(file)
    guardBook(opened)
    await fv.open(opened)
  } catch (e) {
    console.error(e)
    loading.textContent = 'No se ha podido abrir el libro.'
    return
  }
  loading.remove()

  const ui = buildUI(root, fv, book)
  applySettings(fv, root, s)

  let saveTimer, lastSaved = ''
  const save = (loc, immediate) => {
    clearTimeout(saveTimer)
    const run = async () => {
      if (!loc?.cfi || loc.cfi === lastSaved) return
      lastSaved = loc.cfi
      const unit = ['pdf', 'cbz'].includes(book.format) ? 'pág.' : 'pos.'
      const label = loc.tocItem?.label?.trim() || (loc.location ? `${unit} ${loc.location.current + 1} de ${loc.location.total}` : '')
      await saveProgress(id, { location: loc.cfi, fraction: Math.min(1, Math.max(0, loc.fraction ?? 0)), label })
    }
    if (immediate) return run()
    saveTimer = setTimeout(run, 1500)
  }
  fv.addEventListener('relocate', e => {
    ui.update(e.detail)
    save(e.detail)
  })
  fv.addEventListener('load', e => wireDocument(e.detail.doc, fv, root))
  // Toques fuera del documento (márgenes, hueco entre páginas de un PDF).
  fv.addEventListener('click', e => { if (e.target === fv) root.classList.toggle('immersive') })

  await fv.init({ lastLocation: start?.location, showTextStart: !start })
  if (start && start.device_id && start !== local) {
    const who = start.device_name || 'otro dispositivo'
    toast(`Por donde ibas en ${who}`)
  }

  const onKey = e => keyNav(e, fv, root)
  document.addEventListener('keydown', onKey)
  // «Como la app» sigue al dispositivo aunque se haga de noche leyendo.
  const night = matchMedia('(prefers-color-scheme: dark)')
  const onNight = () => applySettings(fv, root, settings())
  night.addEventListener('change', onNight)
  const awake = keepAwake()
  fv.addEventListener('relocate', awake.touch)
  const onHide = () => {
    if (document.visibilityState === 'hidden') save(fv.lastLocation, true)
    else awake.touch()
  }
  document.addEventListener('visibilitychange', onHide)
  current = { fv, save, cleanup: () => {
    document.removeEventListener('keydown', onKey)
    night.removeEventListener('change', onNight)
    document.removeEventListener('visibilitychange', onHide)
    awake.stop()
  } }
}

// keepAwake evita que la pantalla se apague mientras se lee en el móvil o la
// tableta (API Wake Lock). El navegador lo suelta al cambiar de app o
// bloquear, y se vuelve a pedir al volver. Si no se pasa de página ni se toca
// la pantalla en AWAKE_IDLE, se suelta para no gastar batería si te duermes
// leyendo; con el siguiente toque o página vuelve.
const AWAKE_IDLE = 15 * 60 * 1000

function keepAwake() {
  const none = { touch() {}, stop() {} }
  if (!('wakeLock' in navigator) || !matchMedia('(pointer: coarse)').matches) return none
  let lock = null, timer = 0, stopped = false
  const release = () => { lock?.release().catch(() => {}); lock = null }
  const touch = async () => {
    if (stopped || document.visibilityState !== 'visible') return
    clearTimeout(timer)
    timer = setTimeout(release, AWAKE_IDLE)
    if (lock && !lock.released) return
    try {
      lock = await navigator.wakeLock.request('screen')
      if (stopped) release()
    } catch { lock = null } // sin permiso o con ahorro de batería: se apaga como siempre
  }
  const onTouch = () => touch()
  document.addEventListener('pointerdown', onTouch, { passive: true })
  touch()
  return {
    touch,
    stop() {
      stopped = true
      clearTimeout(timer)
      document.removeEventListener('pointerdown', onTouch)
      release()
    },
  }
}

// closeReader devuelve cuándo está guardada la posición.
export function closeReader() {
  if (!current) return
  const saved = current.save(current.fv.lastLocation, true)
  current.cleanup()
  current.fv.close?.()
  current.fv.remove()
  current = null
  return saved
}

function applySettings(fv, root, s) {
  const theme = themeOf(s)
  root.dataset.theme = theme
  for (const m of document.querySelectorAll('meta[name=theme-color]')) m.setAttribute('content', colorsOf(theme).bg)
  const r = fv.renderer
  // Los libros de maquetación fija (PDF, cómics) solo admiten el tema: el
  // resto de ajustes se aplica donde el texto es adaptable.
  r.setStyles?.(css(s))
  if (fv.isFixedLayout) return
  r.setAttribute('flow', s.flow)
  r.setAttribute('margin', margins[s.margin][0])
  r.setAttribute('gap', margins[s.margin][1])
  r.setAttribute('max-inline-size', '720px')
  r.setAttribute('max-column-count', '2')
}

// Toques dentro del libro: tercio izquierdo atrás, derecho adelante, centro
// muestra u oculta las barras. Se ignoran los toques en enlaces y selecciones.
function wireDocument(doc, fv, root) {
  doc.addEventListener('keydown', e => keyNav(e, fv, root))
  doc.addEventListener('click', e => {
    if (e.target.closest?.('a[href]') || doc.getSelection()?.toString()) return
    // El iframe del libro puede ser más ancho que la pantalla (columnas en modo
    // paginado): se pasa el toque a coordenadas de la ventana del lector.
    const frame = doc.defaultView.frameElement
    const x = (frame?.getBoundingClientRect().left ?? 0) + e.clientX
    const rel = (x - root.getBoundingClientRect().left) / root.clientWidth
    if (fv.renderer.getAttribute('flow') === 'scrolled' || (rel > 0.3 && rel < 0.7)) root.classList.toggle('immersive')
    else if (rel <= 0.3) fv.goLeft()
    else fv.goRight()
  })
}

function keyNav(e, fv, root) {
  if (e.target.closest?.('input, select, textarea, dialog') || e.key === ' ' && e.target.closest?.('button, a')) return
  if (e.key === 'ArrowLeft' || e.key === 'PageUp') fv.goLeft()
  else if (e.key === 'ArrowRight' || e.key === 'PageDown' || e.key === ' ') fv.goRight()
  else if (e.key === 'Escape') root.classList.toggle('immersive')
  else if (e.key === 'Tab') root.classList.remove('immersive') // a las barras se llega con el teclado
}

function buildUI(root, fv, book) {
  const slider = h('input', { type: 'range', min: 0, max: 1, step: 'any', value: 0, 'aria-label': 'Progreso',
    oninput: e => fv.goToFraction(parseFloat(e.target.value)) })
  const where = h('span')
  const percent = h('span')
  const peek = h('div', { class: 'peek' })
  const top = h('div', { class: 'rbar top' },
    h('button', { class: 'icon-btn', 'aria-label': 'Volver a la biblioteca', onclick: () => { if (history.length > 1) history.back(); else location.hash = `#/libros/${book.id}` } }, icon('back')),
    h('h1', { class: 'title' }, book.title),
    h('button', { class: 'icon-btn', 'aria-label': 'Índice', onclick: () => openTOC(root, fv) }, icon('toc')),
    h('button', { class: 'icon-btn', 'aria-label': 'Ajustes de lectura', onclick: () => openSettings(root, fv) }, icon('type')))
  const bottom = h('div', { class: 'rbar bottom' }, slider, h('div', { class: 'loc' }, where, percent))
  root.prepend(top) // antes que el texto: es a lo primero que llega el tabulador
  root.append(bottom, peek)
  // Al entrar se ven las barras unos segundos para orientarse.
  root.classList.remove('immersive')
  setTimeout(() => { if (!root.querySelector('.rbar:focus-within, dialog')) root.classList.add('immersive') }, 2500)
  return {
    update(d) {
      slider.value = d.fraction ?? 0
      where.textContent = d.tocItem?.label?.trim() ?? ''
      percent.textContent = pct(d.fraction)
      peek.textContent = pct(d.fraction)
      currentHref = d.tocItem?.href
    },
  }
}

let currentHref
// panel es un <dialog>: el foco entra y vuelve, y Escape cierra, sin más código.
function panel(root, side, title, body) {
  const d = h('dialog', { class: `panel ${side}`, 'aria-label': title, onclose: () => d.remove(), onclick: e => { if (e.target === d) d.close() } })
  d.append(h('div', { class: 'panel-in' },
    h('header', {}, h('h2', {}, title), h('button', { class: 'icon-btn', 'aria-label': 'Cerrar', onclick: () => d.close() }, icon('close'))),
    body(() => d.close())))
  root.append(d)
  d.showModal()
}

function openTOC(root, fv) {
  const toc = fv.book.toc ?? []
  const build = (items, close) => h('ul', {}, ...items.map(item => h('li', {},
    h('a', { href: '#', 'aria-current': String(item.href === currentHref), onclick: e => {
      e.preventDefault()
      fv.goTo(item.href).catch(console.error)
      close()
    } }, item.label?.trim() || 'Sin título'),
    item.subitems?.length ? build(item.subitems, close) : null)))
  panel(root, 'left', 'Índice', close => toc.length ? h('nav', { class: 'toc' }, build(toc, close)) : h('p', {}, 'Este libro no tiene índice.'))
}

function openSettings(root, fv) {
  const s = settings()
  // Al elegir se marcan los botones que hay: con otros nuevos se perdería el foco.
  const marks = []
  const set = patch => { Object.assign(s, patch); saveSettings(s); applySettings(fv, root, s); for (const mark of marks) mark() }
  const seg = (label, opts, value, pick, cls = '') => h('div', { class: `seg ${cls}`, role: 'group', 'aria-label': label }, ...opts.map(([v, text]) => {
    const btn = h('button', { onclick: () => pick(v) }, text)
    const mark = () => btn.setAttribute('aria-pressed', String(value() === v))
    marks.push(mark)
    mark()
    return btn
  }))
  const row = (label, control) => h('div', { class: 'row' }, h('span', {}, label), control)
  const choice = (label, k, opts) => row(label, seg(label, opts, () => s[k], v => set({ [k]: v })))
  const size = h('span', { 'aria-live': 'polite' })
  const showSize = () => { size.textContent = `Tamaño · ${s.size} %` }
  marks.push(showSize)
  showSize()
  const text = !fv.isFixedLayout
  panel(root, 'right', 'Lectura', () => h('div', {},
    text ? h('div', { class: 'row' }, size, h('div', { class: 'seg' },
      h('button', { onclick: () => set({ size: Math.max(70, s.size - 10) }), 'aria-label': 'Más pequeño' }, 'A−'),
      h('button', { onclick: () => set({ size: Math.min(200, s.size + 10) }), 'aria-label': 'Más grande' }, 'A+'))) : null,
    row('Tema', seg('Tema', THEMES, () => themeOf(s), v => set(withTheme(v)), 'two')),
    h('details', { class: 'fold' }, h('summary', {}, 'Más ajustes'),
      ...text ? [
        choice('Letra', 'font', [['original', 'Del libro'], ['serif', 'Serif'], ['sans', 'Sans']]),
        choice('Interlineado', 'spacing', [[1.3, 'Compacto'], [1.5, 'Normal'], [1.8, 'Amplio']]),
        choice('Márgenes', 'margin', [['narrow', 'Estrechos'], ['normal', 'Normales'], ['wide', 'Amplios']]),
        choice('Alineación', 'justify', [[true, 'Justificado'], [false, 'Izquierda']]),
        choice('Modo', 'flow', [['paginated', 'Páginas'], ['scrolled', 'Seguido']]),
      ] : [],
      h('label', { class: 'row' }, h('span', {}, 'Nombre de este dispositivo'),
        h('input', { type: 'text', value: localStorage.getItem('libros.device.name') ?? '', placeholder: 'Por ejemplo: Tablet del salón',
          onchange: e => localStorage.setItem('libros.device.name', e.target.value.trim()) }))),
    h('p', { class: 'meta' }, text
      ? 'Se guarda en tu cuenta y vale para todos tus libros, en cualquier dispositivo.'
      : 'En este libro (PDF o cómic) solo se puede cambiar el tema. Se guarda en tu cuenta.')))
}
