// La bandeja: marcar y borrar sin perder el sitio, y activar los avisos en este navegador.
// Sin este fichero se lee, se marca y se borra igual, con formularios.
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const push = $('push');

  // ---- La lista ----

  const quieta = (texto) => { $('dice').textContent = ''; setTimeout(() => { $('dice').textContent = texto; }, 60); };

  // avisa pone una frase arriba, como los avisos de un formulario. null la quita.
  const avisa = (texto, href, enlace) => {
    document.querySelector('.toast')?.remove();
    if (!texto) return;
    const p = document.createElement('p');
    p.className = 'toast error';
    p.setAttribute('role', 'alert');
    p.append(texto);
    if (href) {
      const a = document.createElement('a');
      a.href = href;
      a.textContent = enlace;
      p.append(' ', a);
    }
    $('contenido').prepend(p);
    p.scrollIntoView({ block: 'nearest' });
  };
  const fuera = () => avisa('Tu sesión se ha cerrado.', '/_login?next=/avisos/', 'Entrar');

  const fila = (el) => el?.closest?.('.avisos .row');
  const filas = () => [...document.querySelectorAll('.avisos .row')];

  // cambia pone la lista de una página recién pedida, sin mover lo que se está mirando ni
  // perder el foco ni lo que esté abierto. Devuelve cómo recuperar el foco.
  const cambia = (doc) => {
    const nueva = doc.getElementById('bandeja');
    if (!nueva) return null;
    const antes = filas();
    const mira = scrollY > 0 && antes.find((f) => f.getBoundingClientRect().bottom > 60);
    const alto = mira && mira.getBoundingClientRect().top;
    const conFoco = fila(document.activeElement);
    const enBandeja = $('bandeja').contains(document.activeElement);
    const enMenu = conFoco && !document.activeElement.classList.contains('row-link');
    const enEntero = document.activeElement.closest('.entero');
    const puesto = antes.indexOf(conFoco);
    const abierto = document.querySelector('.mas[open]')?.closest('.row').dataset.id;
    const enteros = [...document.querySelectorAll('.entero[open]')].map((d) => d.closest('.row').dataset.id);
    const borrar = $('borrar-leidos')?.open;
    // En los navegadores: cuál, y si era «Probar» o «Quitar».
    const enLista = $('push-lista').contains(document.activeElement) && {
      id: document.activeElement.closest('[data-push]')?.dataset.push,
      que: document.activeElement.closest('form')?.getAttribute('action'),
    };

    $('bandeja').replaceWith(document.adoptNode(nueva));
    $('push-lista').replaceWith(document.adoptNode(doc.getElementById('push-lista')));
    const otro = doc.getElementById('push');
    push.dataset.csrf = otro.dataset.csrf;
    push.toggleAttribute('data-parado', otro.hasAttribute('data-parado'));
    push.hidden = otro.hidden;

    const de = (id) => id && filas().find((f) => f.dataset.id === id);
    if (borrar && $('borrar-leidos')) $('borrar-leidos').open = true;
    const menu = de(abierto)?.querySelector('.mas');
    if (menu) menu.open = true;
    for (const id of enteros) {
      const d = de(id)?.querySelector('.entero');
      if (d) d.open = true;
    }
    if (mira) {
      // El mismo aviso, a la misma altura; si ya no está, el que le seguía.
      const sigue = antes.slice(antes.indexOf(mira)).map((f) => de(f.dataset.id)).find(Boolean);
      if (sigue) scrollBy({ top: sigue.getBoundingClientRect().top - alto, behavior: 'instant' });
    }
    return () => {
      if (enLista) {
        const f = [...document.querySelectorAll('[data-push]')].find((x) => x.dataset.push === enLista.id);
        const b = [...(f?.querySelectorAll('form') || [])].find((x) => x.getAttribute('action') === enLista.que)?.querySelector('button');
        (b || ($('activar').checkVisibility() ? $('activar') : push.querySelector('summary'))).focus({ preventScroll: true });
      }
      if (!enBandeja) return;
      const f = conFoco && (de(conFoco.dataset.id) || filas()[Math.min(puesto, filas().length - 1)]);
      const a = f && ((enEntero && f.querySelector('.entero summary')) || (!enMenu && f.querySelector('.row-link')) || f.querySelector('summary'));
      const donde = a || document.querySelector('main h1');
      if (!a) donde.tabIndex = -1;
      donde.focus({ preventScroll: true });
    };
  };

  // leePagina entiende lo que contesta el servidor: la página, que hay que entrar, o un
  // fallo. refrescando: es lo que se ha pedido para refrescar, y no se vuelve a pedir.
  const leePagina = async (r, refrescando) => {
    if (r.status === 401 || new URL(r.url).pathname.endsWith('/_login')) return fuera();
    const texto = await r.text();
    // Ya no está: que se vea. Antes de nada, que a un fetch el fallo le llega sin página.
    if (!refrescando && (r.status === 404 || r.status === 410)) await refresca();
    if (!(r.headers.get('Content-Type') || '').startsWith('text/html')) {
      if (r.ok) return refrescando ? undefined : refresca();
      avisa(texto.trim() && texto.length < 200 ? texto.trim() : 'No se ha podido hacer.');
      return;
    }
    const doc = new DOMParser().parseFromString(texto, 'text/html');
    if (!r.ok) {
      avisa((doc.querySelector('.toast.error, .fallo-texto')?.textContent || '').trim() || 'No se ha podido hacer.');
      return;
    }
    const foco = cambia(doc);
    if (foco) {
      avisa('');
      pinta();
      foco();
      return true;
    }
  };

  let pidiendo = null, hechos = 0;
  const pideBandeja = async () => {
    try {
      for (;;) {
        const van = hechos;
        const r = await fetch('/avisos/', { headers: { Accept: 'text/html' } });
        // Si mientras tanto se ha marcado o borrado algo, esta es de antes: otra.
        if (van === hechos) return await leePagina(r, true);
      }
    } catch { /* sin red: se queda lo que hay */ }
  };
  const refresca = () => (pidiendo ||= pideBandeja().finally(() => { pidiendo = null; }));

  // Los formularios de la página, sin recargarla. Antes que hs.js, que se fija en si ya
  // los ha mandado alguien. De uno en uno: el que se pulsa con otro a medias espera su
  // turno, y solo se descarta el mismo dos veces.
  let turno = Promise.resolve();
  const esperan = new Set();
  $('contenido').addEventListener('submit', (e) => {
    e.preventDefault();
    const form = e.target;
    const que = form.getAttribute('action');
    const datos = new URLSearchParams(new FormData(form));
    datos.delete('csrf');
    if (e.submitter?.name) datos.set(e.submitter.name, e.submitter.value); // «Posponer»: hasta cuándo
    const cual = que + '?' + datos;
    if (esperan.has(cual)) return;
    esperan.add(cual);
    e.submitter?.setAttribute('aria-busy', 'true');
    const propio = Boolean(form.closest('[data-este]'));
    turno = turno.then(() => envia(que, datos, propio)).finally(() => {
      e.submitter?.removeAttribute('aria-busy');
      esperan.delete(cual);
    });
  });
  const envia = async (que, datos, propio) => {
    dice('');
    try {
      datos.set('csrf', push.dataset.csrf);
      const r = await fetch(que, { method: 'POST', body: datos, headers: { Accept: 'text/html' } });
      hechos++;
      if (r.status === 410 && propio) await olvida(); // el servidor ya la ha quitado
      if (await leePagina(r)) {
        if (que.endsWith('/quitar')) {
          if (propio) await olvida();
          dice(propio ? 'Quitados. Aquí ya no saldrán.' : 'Quitado.');
        } else if (que.endsWith('/prueba')) {
          dice('Enviada. Tarda unos segundos en salir.');
        } else {
          quieta({ borrar: 'Borrado.', hecho: 'Hecho.', posponer: 'Pospuesto.' }[que.split('/').pop()] || 'Marcado como leído.');
        }
      }
    } catch {
      avisa('Sin conexión: no se ha hecho. Prueba otra vez.');
    }
  };

  // Abrir un aviso lo marca leído. La petición sigue aunque se cambie de página.
  const abre = (e) => {
    const f = e.target.closest('.avisos .row-link') && fila(e.target);
    if (!f || !f.classList.contains('nuevo') || e.button > 1) return;
    f.classList.remove('nuevo');
    fetch('/avisos/leidos', { method: 'POST', keepalive: true, redirect: 'manual', body: new URLSearchParams({ csrf: push.dataset.csrf, id: f.dataset.id }) })
      .then(() => setTimeout(refresca, 300)).catch(() => f.classList.add('nuevo'));
  };
  document.addEventListener('click', abre);
  document.addEventListener('auxclick', abre);

  // El menú de un aviso se cierra tocando fuera o con Escape.
  const cierra = (menos) => {
    for (const d of document.querySelectorAll('.mas[open]')) if (d !== menos) d.open = false;
  };
  document.addEventListener('click', (e) => {
    const suyo = e.target.closest('.mas');
    cierra(suyo);
    // Los botones salen debajo del texto: que se vean aunque quede al borde de la pantalla.
    if (e.target.closest('.mas > summary')) requestAnimationFrame(() => suyo.open && suyo.querySelector('.mas-ops').scrollIntoView({ block: 'nearest' }));
  });
  document.addEventListener('keydown', (e) => {
    const d = e.key === 'Escape' && document.querySelector('.mas[open]');
    if (!d) return;
    d.open = false;
    d.querySelector('summary').focus();
  });

  // Al volver a la página puede haber avisos nuevos, o leídos en otro sitio.
  addEventListener('pageshow', (e) => { if (e.persisted) refresca(); });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refresca(); });
  navigator.serviceWorker?.addEventListener('message', refresca);

  // ---- Los avisos en este navegador ----

  const GUARDA = 'avisos-push'; // qué suscripción es la de aquí: su id y el final de su dirección
  const dice = (texto) => { $('push-dice').textContent = texto; };
  const mia = () => {
    try { return JSON.parse(localStorage.getItem(GUARDA)) || {}; } catch { return {}; }
  };
  const apunta = (v) => {
    try { v ? localStorage.setItem(GUARDA, JSON.stringify(v)) : localStorage.removeItem(GUARDA); } catch { /* sin almacén: se vuelve a unir cada vez */ }
  };
  const final = (sub) => sub.endpoint.slice(-16);

  const puede = 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;
  const iphone = /iPhone|iPad/.test(navigator.userAgent) || /Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1;
  const registro = () => navigator.serviceWorker.getRegistration('/avisos/');

  const TEXTOS = {
    activar: 'Te llegan aunque la página esté cerrada. Google, Mozilla, Microsoft o Apple, según tu navegador, ven a qué dispositivo va y a qué hora. Nunca lo que dice.',
    bloqueado: 'Están bloqueados en este navegador. Toca el icono que hay junto a la dirección, permite las notificaciones de esta página y vuelve aquí.',
    iphone: 'En iPhone y iPad, primero añade esta página a la pantalla de inicio: Compartir, «Añadir a pantalla de inicio». Ábrela desde ahí y podrás activarlos.',
    no: 'Este navegador no admite avisos. Tampoco funcionan en una ventana privada.',
  };
  const pinta = () => {
    const activo = Boolean(document.querySelector('[data-este]'));
    const estado = !puede ? (iphone ? 'iphone' : 'no') : Notification.permission === 'denied' ? 'bloqueado' : 'activar';
    const chip = $('push-estado');
    // Activados en el servidor, pero el navegador ya no los deja salir.
    const sirve = activo && estado === 'activar';
    chip.textContent = sirve ? 'Activados' : { activar: 'Sin activar', bloqueado: 'Bloqueados', iphone: 'Sin activar', no: 'No disponibles' }[estado];
    chip.className = 'chip' + (sirve ? ' ok' : estado === 'bloqueado' ? ' warn' : '');
    $('push-activar').hidden = sirve;
    $('push-js').hidden = false;
    $('push-texto').textContent = TEXTOS[estado];
    $('activar').hidden = estado !== 'activar' || push.hasAttribute('data-parado');
  };

  const manda = async (url, cuerpo, tipo) => {
    const r = await fetch(url, {
      method: 'POST', body: cuerpo, redirect: 'manual',
      headers: { 'X-CSRF': push.dataset.csrf, Accept: 'application/json', ...(tipo && { 'Content-Type': tipo }) },
    });
    hechos++;
    return r;
  };

  // une se suscribe si hace falta y se lo dice al servidor. Con la clave cambiada, la
  // suscripción de antes no sirve: se rehace.
  const une = async (reg, clave) => {
    if (!clave) throw new Error('clave'); // el servidor no la puede leer: lo que haya aquí sigue valiendo
    let sub = await reg.pushManager.getSubscription();
    if (sub && b64(sub.options.applicationServerKey) !== clave) {
      await sub.unsubscribe();
      sub = null;
    }
    const nueva = !sub;
    sub ||= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: clave });
    const { endpoint, keys } = sub.toJSON();
    let r;
    try {
      r = await manda('/avisos/api/push', JSON.stringify({ endpoint, p256dh: keys.p256dh, auth: keys.auth }), 'application/json');
    } finally {
      if (nueva && !r?.ok) await sub.unsubscribe().catch(() => {});
    }
    if (r.type === 'opaqueredirect' || r.status === 401) throw new Error('sesion');
    if (!r.ok) throw new Error(r.status === 400 ? 'servicio' : 'servidor');
    apunta({ id: (await r.json()).id, fin: final(sub) });
  };
  const b64 = (b) => (b ? btoa(String.fromCharCode(...new Uint8Array(b))).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '') : '');

  const olvida = async () => {
    apunta(null);
    const sub = await (await registro())?.pushManager.getSubscription();
    await sub?.unsubscribe().catch(() => {});
  };

  const estado = async () => {
    const r = await fetch('/avisos/api/estado', { headers: { Accept: 'application/json' }, redirect: 'manual' });
    if (r.type === 'opaqueredirect' || r.status === 401) throw new Error('sesion');
    if (!r.ok) throw new Error('servidor');
    return r.json();
  };

  const activa = async () => {
    const boton = $('activar');
    if (boton.getAttribute('aria-busy')) return;
    boton.setAttribute('aria-busy', 'true');
    dice('');
    try {
      const permiso = await Notification.requestPermission();
      if (permiso !== 'granted') {
        if (permiso === 'default') dice('No se han activado: falta que des permiso al navegador.');
        return;
      }
      dice('Activando…');
      await navigator.serviceWorker.register('/avisos/sw.js', { scope: '/avisos/', updateViaCache: 'none' });
      const reg = await navigator.serviceWorker.ready;
      await une(reg, (await estado()).clave);
      if (await refresca()) dice('Activados. Pulsa «Probar» para ver uno.');
      document.querySelector('[data-este] button')?.focus({ preventScroll: true });
    } catch (e) {
      if (e.message === 'sesion') {
        dice('');
        fuera();
        return;
      }
      dice({
        servicio: 'El servicio de avisos de este navegador no está admitido.',
        clave: 'El servidor no puede activarlos ahora. Prueba más tarde.',
        servidor: 'El servidor no ha podido activarlos. Prueba otra vez.',
      }[e.message] || (e instanceof TypeError || !navigator.onLine ? 'Sin conexión: no se han activado. Prueba otra vez.'
        : 'El navegador no ha podido activarlos. Prueba otra vez.'));
    } finally {
      boton.removeAttribute('aria-busy');
      pinta();
    }
  };

  // Al abrir: si aquí siguen activados, se comprueba que lo estén de verdad (la sesión, la
  // dirección o la clave pueden ser otras). Si el servidor ya no los tiene, los quitó él,
  // o salió de su cuenta: se quitan también aquí, y para volver hay que pulsar el botón.
  const repasa = async () => {
    const reg = await registro();
    if (!reg) return;
    const { clave, suscripciones } = await estado();
    if (!clave) return; // no es que haya cambiado: el servidor no la puede leer
    const mio = mia();
    const las = suscripciones || [];
    const una = las.find((s) => s.id === mio.id) || las.find((s) => s.este);
    if (!una) return olvida();
    if (Notification.permission !== 'granted') return;
    const sub = await reg.pushManager.getSubscription();
    if (una.este && sub && una.id === mio.id && final(sub) === mio.fin && b64(sub.options.applicationServerKey) === clave) return;
    await une(reg, clave);
    // Con la sesión y la dirección cambiadas a la vez, el servidor no sabe que la de antes
    // era de aquí.
    if (!una.este && una.id !== mia().id) await manda('/avisos/push/quitar', new URLSearchParams({ csrf: push.dataset.csrf, id: una.id }));
    await refresca();
  };

  $('activar').addEventListener('click', activa);
  pinta();
  if (puede) {
    repasa().catch(() => { /* sin red o sin sesión: otra vez será */ });
    navigator.permissions?.query({ name: 'notifications' }).then((p) => { p.onchange = pinta; }).catch(() => {});
  }
})();
