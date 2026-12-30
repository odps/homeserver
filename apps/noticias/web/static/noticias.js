// El digest: lo que se abre queda marcado como leído, y marcar y guardar van sin recargar ni
// perder el sitio. Sin este fichero la página funciona igual: cada noticia es un formulario
// normal.
(() => {
  'use strict';

  const count = document.getElementById('leidas');

  const send = (form, action, extra) => {
    const body = new URLSearchParams({ dia: form.elements.dia.value, enlace: form.elements.enlace.value, ...extra });
    return fetch(action, { method: 'POST', body, credentials: 'same-origin', keepalive: true, headers: { Accept: 'application/json' } });
  };

  // Lo que ha fallado se dice junto a su noticia: arriba no se vería.
  const fail = (form, text) => {
    form.querySelector('.hacer-fallo')?.remove();
    if (!text) return;
    const p = document.createElement('p');
    p.className = 'hacer-fallo';
    p.setAttribute('role', 'alert');
    p.textContent = text;
    form.append(p);
  };

  // Con la sesión cerrada, o si el digest se ha rehecho con esta página abierta, no sirve
  // de nada repetir.
  const why = (status, otherwise) => ({
    401: 'Tu sesión ha caducado: recarga la página para entrar.',
    404: 'Las noticias han cambiado: recarga la página.',
  })[status] || otherwise + ' Prueba otra vez.';

  // Los botones son iconos: lo que hacen lo dice su nombre.
  const name = (el, text) => {
    el.title = text;
    el.setAttribute('aria-label', text);
  };

  const paint = (form, read) => {
    form.closest('.noticia').classList.toggle('leida', read);
    const b = form.querySelector('.hacer-leida');
    b.value = read ? '0' : '1';
    name(b, read ? 'Leída. Marcar como no leída' : 'Marcar como leída');
    const n = document.querySelectorAll('.noticia.leida').length;
    count.textContent = `${n} de ${count.dataset.total} leídas`;
    count.hidden = n === 0;
  };

  // Se pinta ya y, si el servidor no lo apunta, se deja como estaba.
  const mark = async (form, read) => {
    const b = form.querySelector('.hacer-leida');
    if (b.hasAttribute('aria-busy')) return;
    b.setAttribute('aria-busy', 'true');
    fail(form);
    paint(form, read);
    let status = 0;
    try {
      status = (await send(form, form.getAttribute('action'), { leida: read ? '1' : '0' })).status;
    } catch { /* sin conexión */ }
    b.removeAttribute('aria-busy');
    if (status === 204) return;
    paint(form, !read);
    fail(form, why(status, read ? 'No se ha podido marcar como leída.' : 'No se ha podido desmarcar.'));
  };

  const save = async (form, b) => {
    if (b.hasAttribute('aria-busy')) return;
    b.setAttribute('aria-busy', 'true');
    name(b, 'Guardando…');
    fail(form);
    let status = 0, out = {};
    try {
      const r = await send(form, b.getAttribute('formaction'));
      status = r.status;
      out = await r.json();
    } catch { /* sin conexión, o no ha contestado Noticias */ }
    b.removeAttribute('aria-busy');
    if (!out.estado) {
      name(b, 'Guardar en Leer después');
      return fail(form, out.error || why(status, 'No se ha podido guardar.'));
    }
    const a = document.createElement('a');
    a.href = '/leer/';
    a.className = 'icono guardada';
    name(a, 'Guardada en Leer después');
    a.append(...b.childNodes);
    a.setAttribute('aria-describedby', b.getAttribute('aria-describedby'));
    const focused = document.activeElement === b;
    b.replaceWith(a);
    if (focused) a.focus({ preventScroll: true });
  };

  document.addEventListener('submit', (e) => {
    const form = e.target.closest('.hacer');
    if (!form || !e.submitter) return;
    e.preventDefault();
    if (e.submitter.matches('.hacer-guardar')) save(form, e.submitter);
    else mark(form, e.submitter.value === '1');
  });

  // Abrir un titular, con cualquier botón que lo abra, es leerlo. No se retrasa: el aviso
  // sale aparte y sigue aunque se cambie de página (keepalive).
  const opened = (e) => {
    const link = e.button < 2 && e.target.closest('.noticia .hl');
    if (!link) return;
    const item = link.closest('.noticia');
    if (!item.classList.contains('leida')) mark(item.querySelector('.hacer'), true);
  };
  document.addEventListener('click', opened);
  document.addEventListener('auxclick', opened);
})();
