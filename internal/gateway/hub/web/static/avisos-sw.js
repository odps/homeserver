// El service worker de los avisos: enseña la notificación y poco más. No intercepta
// peticiones ni guarda nada. Por el servicio de push solo llega un id; lo que dice el
// aviso se baja de aquí, con la sesión de siempre.
'use strict';

const BANDEJA = '/avisos/';
const pide = (url, mas) => fetch(url, { credentials: 'same-origin', cache: 'no-store', redirect: 'manual', signal: AbortSignal.timeout(10000), ...mas });

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));

const idDe = (datos) => {
  try {
    const id = datos.json().id;
    return typeof id === 'string' && /^[\w-]{1,64}$/.test(id) ? id : '';
  } catch {
    return '';
  }
};

// contenido es lo que se enseña. Si no se puede saber, una frase: el navegador exige una
// notificación por cada push, y si no la hay pone una suya.
const contenido = async (id) => {
  const nada = { titulo: 'Tienes un aviso nuevo.' };
  if (!id) return nada;
  try {
    const r = await pide(BANDEJA + 'api/aviso/' + id, { headers: { Accept: 'application/json' } });
    if (r.type === 'opaqueredirect' || r.status === 401 || r.status === 403) return { titulo: 'Tienes un aviso. Entra para verlo.' };
    if (!r.ok) return nada;
    const a = await r.json();
    return a.titulo ? a : nada;
  } catch {
    return nada;
  }
};

const corta = (s) => {
  const letras = [...(s || '')];
  if (letras.length <= 200) return letras.join('');
  const trozo = letras.slice(0, 199).join('');
  const linea = trozo.lastIndexOf('\n');
  return (linea > 100 ? trozo.slice(0, linea) : trozo).trimEnd() + '…'; // con la última línea entera
};

self.addEventListener('push', (e) => e.waitUntil((async () => {
  const id = e.data ? idDe(e.data) : '';
  const a = await contenido(id);
  await self.registration.showNotification(a.titulo, {
    body: corta(a.cuerpo),
    tag: id || 'aviso',
    // Que suene también si el de antes sigue puesto: uno que vuelve de estar pospuesto, o los
    // que no traen id, que comparten etiqueta.
    renotify: !a.silencioso,
    silent: Boolean(a.silencioso),
    icon: '/static/icon-192.png',
    lang: 'es',
    data: { id, enlace: a.enlace || '' },
  });
  for (const c of await ventanas()) if (new URL(c.url).pathname === BANDEJA) c.postMessage('aviso');
})()));

const ventanas = () => self.clients.matchAll({ type: 'window', includeUncontrolled: true });

// destino solo admite este mismo servidor, también en el puerto propio de una app.
const destino = (enlace) => {
  const casa = new URL(BANDEJA, self.location.origin);
  try {
    const u = new URL(enlace || BANDEJA, casa);
    return u.hostname === casa.hostname && u.protocol === casa.protocol && !u.username ? u : casa;
  } catch {
    return casa;
  }
};

// testigo saca el de los formularios de la propia página: el service worker no tiene otro.
const testigo = async () => {
  const r = await pide(BANDEJA, { headers: { Accept: 'text/html' } });
  return r.ok ? (/data-csrf="([^"]+)"/.exec(await r.text()) || [])[1] : '';
};

const marca = async (id) => {
  try {
    const csrf = id && await testigo();
    if (csrf) await pide(BANDEJA + 'leidos', { method: 'POST', body: new URLSearchParams({ csrf, id }) });
  } catch { /* se marcará al abrirlo desde la bandeja */ }
};

self.addEventListener('notificationclick', (e) => {
  e.notification.close();
  const { id, enlace } = e.notification.data || {};
  const u = destino(enlace);
  const abre = async () => {
    const igual = (await ventanas()).find((c) => c.url.split('#')[0] === u.href.split('#')[0]);
    if (igual) {
      try {
        const c = await igual.focus();
        if (u.pathname === BANDEJA) c.postMessage('aviso');
        else if (u.hash && c.url !== u.href) await c.navigate(u.href);
        return;
      } catch { /* no se deja: otra */ }
    }
    await self.clients.openWindow(u.href);
  };
  e.waitUntil(Promise.all([abre(), marca(id)]));
});

// El navegador ha cambiado la suscripción por su cuenta. Se rehace solo si el servidor aún
// la tiene por activa: si la han quitado, quitada se queda.
self.addEventListener('pushsubscriptionchange', (e) => e.waitUntil((async () => {
  try {
    const r = await pide(BANDEJA + 'api/estado', { headers: { Accept: 'application/json' } });
    if (!r.ok) return;
    const { clave, suscripciones } = await r.json();
    if (!clave || !(suscripciones || []).some((s) => s.este)) return;
    const s = (await self.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: clave })).toJSON();
    await pide(BANDEJA + 'api/push', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-CSRF': await testigo() },
      body: JSON.stringify({ endpoint: s.endpoint, p256dh: s.keys.p256dh, auth: s.keys.auth }),
    });
  } catch { /* lo arregla la página al abrirse */ }
})()));
