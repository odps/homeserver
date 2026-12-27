// El chat en directo: manda sin recargar, recibe los eventos (SSE, y si no se puede, espera
// larga) y guarda lo escrito sin red. Sin esto la página funciona con formularios. Todo lo
// que se pinta es texto: aquí no se escribe HTML.
(function () {
  'use strict';
  var hilo = document.getElementById('hilo');
  var form = document.getElementById('escribe');
  if (!hilo || !form || !window.fetch || !window.EventSource) return;

  var base = hilo.dataset.base;
  var seq = Number(hilo.dataset.seq) || 0;
  var campo = document.getElementById('texto');
  var estado = document.getElementById('estado');
  var clave = 'talia:' + hilo.dataset.cuenta + ':';
  var DOS_DIAS = 48 * 3600 * 1000;
  var acabados = {}; // turnos contestados: lo de progreso que llegue tarde no vale
  var dias = ['domingo', 'lunes', 'martes', 'miércoles', 'jueves', 'viernes', 'sábado'];
  var meses = ['enero', 'febrero', 'marzo', 'abril', 'mayo', 'junio', 'julio', 'agosto', 'septiembre', 'octubre', 'noviembre', 'diciembre'];

  // ---- Pintar ----

  function nodo(tag, clase, texto) {
    var n = document.createElement(tag);
    if (clase) n.className = clase;
    if (texto !== undefined) n.textContent = texto;
    return n;
  }
  function busca(sel) { return hilo.querySelector(sel); }

  function pintaTrozos(en, trozos) {
    (trozos || []).forEach(function (t) {
      var n = document.createTextNode(t.v);
      if (t.n) { var b = nodo('strong'); b.appendChild(n); n = b; }
      if (t.u && (/^https:\/\//.test(t.u) || /^\/[a-z]/.test(t.u))) {
        var a = nodo('a');
        a.href = t.u;
        if (t.u.charAt(0) !== '/') { a.target = '_blank'; a.rel = 'noopener noreferrer'; }
        a.appendChild(n);
        n = a;
      }
      en.appendChild(n);
    });
  }
  function pintaBloques(en, bloques) {
    var lista = null;
    (bloques || []).forEach(function (b) {
      var n;
      if (b.b === 'li') {
        if (!lista) { lista = nodo('ul'); en.appendChild(lista); }
        n = nodo('li');
        lista.appendChild(n);
      } else {
        lista = null;
        n = nodo('p');
        en.appendChild(n);
      }
      pintaTrozos(n, b.t);
    });
  }
  function boton(texto, alPulsar, clase) {
    var b = nodo('button', 'btn small' + (clase ? ' ' + clase : ''), texto);
    b.type = 'button';
    b.addEventListener('click', function () { alPulsar(b); });
    return b;
  }
  function cajaAviso(v) {
    var d = nodo('div', 'aviso');
    pintaBloques(d, v.texto);
    if (v.botones && v.botones.length) {
      var bs = nodo('div', 'botones');
      v.botones.forEach(function (o) { bs.appendChild(boton(o.texto, function (b) { accion(b, o.dato); })); });
      d.appendChild(bs);
    }
    return d;
  }

  function cercaDelFinal() {
    return window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 160;
  }
  function alFinal() { window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' }); }
  // alPrincipio enseña el comienzo de algo que no cabe entero: se lee desde ahí.
  function alPrincipio(n) {
    var barra = document.querySelector('header.bar'), arriba = barra ? Math.max(0, barra.getBoundingClientRect().bottom) : 0;
    var sobra = n.getBoundingClientRect().top - arriba - 8;
    if (sobra < 0) window.scrollBy({ top: sobra, behavior: 'instant' });
  }

  // pon añade algo al final. Lo que se está pensando y lo que espera red van siempre detrás.
  function pon(n, siempreAbajo) {
    var abajo = siempreAbajo || cercaDelFinal();
    var vacia = document.getElementById('vacia');
    if (vacia) vacia.remove();
    hilo.appendChild(n);
    if (abajo) alFinal();
  }
  function ponDia(cuando) { // «2026-11-03T21:14:05+01:00», ya en hora de España
    var p = cuando.slice(0, 10).split('-').map(Number);
    var d = dias[new Date(Date.UTC(p[0], p[1] - 1, p[2])).getUTCDay()] + ' ' + p[2] + ' de ' + meses[p[1] - 1];
    var rayas = hilo.querySelectorAll('[data-dia]');
    if (rayas.length && rayas[rayas.length - 1].dataset.dia === d) return;
    var r = nodo('p', 'raya');
    r.dataset.dia = d;
    r.appendChild(nodo('span', '', d));
    pon(r);
  }

  function pintaMensaje(m) {
    if (busca('.msj[data-id="' + m.id + '"]')) return;
    ponDia(m.cuando);
    var a = nodo('article', 'msj ' + (m.de === 'talia' ? 'talia' : 'persona'));
    a.dataset.id = m.id;
    a.dataset.turno = m.turno;
    a.appendChild(nodo('p', 'vh', m.de === 'talia' ? 'Talia:' : 'Tú:'));
    var b = nodo('div', 'burbuja');
    if (m.etiqueta) b.appendChild(nodo('span', 'etiqueta', m.etiqueta));
    pintaBloques(b, m.texto);
    a.appendChild(b);
    a.appendChild(nodo('p', 'pie', m.cuando.slice(11, 16) + (m.de === 'persona' && m.via === 'telegram' ? ' · Telegram' : '')));
    (m.avisos || []).forEach(function (v) { a.appendChild(cajaAviso(v)); });
    if (m.opciones && m.opciones.length) {
      var ops = nodo('div', 'botones opciones');
      m.opciones.forEach(function (o) {
        ops.appendChild(boton(o.texto, function () { manda({ opcion: { mensaje: m.id, n: o.n } }, o.texto); }));
      });
      a.appendChild(ops);
    }
    if (m.de === 'persona') quitaOpciones();
    var abajo = cercaDelFinal();
    pon(a);
    if (abajo && m.de === 'talia') alPrincipio(a);
  }
  function quitaOpciones() {
    hilo.querySelectorAll('.opciones').forEach(function (n) { n.remove(); });
  }

  function pensando(turno, texto) {
    if (acabados[turno]) return;
    quita('.fallido', turno);
    var n = busca('.pensando[data-turno="' + turno + '"]');
    if (!n) {
      n = nodo('section', 'pensando');
      n.dataset.turno = turno;
      n.setAttribute('aria-live', 'off'); // se oye por «estado», no dos veces
      n.appendChild(nodo('p'));
      n.appendChild(boton('Parar', function (b) { para(b, turno); }));
      pon(n);
    }
    n.querySelector('p').textContent = texto || 'Pensando…';
    di(texto || 'Pensando…', true);
  }
  function quita(sel, turno) {
    hilo.querySelectorAll(sel + '[data-turno="' + turno + '"]').forEach(function (n) { n.remove(); });
  }
  function acaba(turno) {
    acabados[turno] = true;
    quita('.pensando', turno);
    quita('.fallido', turno);
    di('');
  }

  function pintaError(e) {
    acaba(e.turno);
    var n = nodo('section', 'fallido');
    n.dataset.turno = e.turno;
    n.appendChild(nodo('p', '', e.mensaje + (e.hecho && e.hecho.length ? ' Antes ya había hecho esto: ' + e.hecho.join(', ') + '.' : '')));
    if (e.reintentable) {
      var bs = nodo('div', 'botones');
      bs.appendChild(boton('Reintentar', function (b) { reintenta(b, e.turno); }));
      n.appendChild(bs);
    }
    pon(n);
  }

  function pintaPregunta(q) {
    var n = busca('.pregunta[data-ask="' + q.id + '"]');
    var nueva = !n;
    if (nueva) {
      n = nodo('section');
      n.dataset.ask = q.id;
      n.dataset.turno = q.turno;
      n.setAttribute('aria-label', q.titulo);
    }
    n.className = 'pregunta' + (q.borra ? ' borra' : '');
    n.textContent = '';
    n.appendChild(nodo('p', 'que', q.titulo));
    if (q.estado === 'pendiente') {
      n.appendChild(nodo('p', 'texto', q.texto));
      if (q.porque) n.appendChild(nodo('p', 'porque', q.porque));
      var bs = nodo('div', 'botones');
      bs.appendChild(boton(q.borra ? 'Borrar' : 'Confirmar', function (b) { contesta(b, q, true); }, q.borra ? 'danger' : 'primary'));
      bs.appendChild(boton('No', function (b) { contesta(b, q, false); }));
      n.appendChild(bs);
      vence(q);
    } else {
      n.appendChild(nodo('p', 'fin', q.fin || 'Ya está contestado.'));
    }
    if (nueva) pon(n);
  }
  function vence(q) { // el servidor es quien decide; esto es para no enseñar un botón que ya no vale
    var falta = Date.parse(q.caduca) - Date.now();
    if (falta > 0 && falta < 24 * 3600 * 1000) {
      setTimeout(function () {
        var n = busca('.pregunta[data-ask="' + q.id + '"] .botones');
        if (n) { q.estado = 'caducada'; q.fin = (q.texto ? q.texto + ' — ' : '') + 'Ha caducado.'; pintaPregunta(q); }
      }, falta + 1000);
    }
  }

  function pintaOrden(o) {
    if (o.seq && busca('.orden[data-seq="' + o.seq + '"]')) return;
    var a = nodo('article', 'msj orden');
    a.dataset.seq = o.seq || '';
    if (o.pide) {
      var p = nodo('p', 'pide');
      p.appendChild(nodo('code', '', o.pide));
      a.appendChild(p);
    }
    a.appendChild(cajaAviso(o));
    pon(a);
  }

  // recibe un evento, venga por donde venga.
  function llega(tipo, d) {
    switch (tipo) {
      case 'mensaje.nuevo':
        soltado(d);
        pintaMensaje(d);
        if (d.turno && !acabados[d.turno]) pensando(d.turno);
        break;
      case 'mensaje.fin': acaba(d.turno); pintaMensaje(d); break;
      case 'turno.error': pintaError(d); break;
      case 'aprobacion.pedida':
      case 'aprobacion.resuelta': pintaPregunta(d); break;
      case 'orden': pintaOrden(d); break;
      case 'conversacion.nueva':
        quitaOpciones();
        var r = nodo('p', 'raya nueva');
        r.appendChild(nodo('span', '', 'Conversación nueva'));
        pon(r);
        break;
      case 'turno.inicio':
        delete acabados[d.turno];
        pensando(d.turno);
        if (llena) vacia(); // acaba de quedar un sitio
        break;
      case 'herramienta.inicio': pensando(d.turno, d.texto); break;
      case 'herramienta.fin': pensando(d.turno); break;
    }
  }

  var dicho = '';
  function di(texto, deProgreso) {
    if (texto === dicho) return;
    // Un aviso de verdad no lo pisa el progreso.
    if (deProgreso && estado.dataset.fijo) return;
    dicho = texto;
    delete estado.dataset.fijo;
    estado.textContent = texto;
    estado.className = 'estado' + (deProgreso ? ' vh' : '');
  }
  function avisa(texto) { di(texto); estado.dataset.fijo = '1'; }

  // ---- Pedir ----

  function pide(ruta, cuerpo) {
    return fetch(base + ruta, {
      method: 'POST', credentials: 'same-origin', redirect: 'manual',
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(cuerpo || {})
    }).then(function (r) {
      var json = (r.headers.get('Content-Type') || '').indexOf('application/json') === 0;
      if (r.type === 'opaqueredirect' || r.status === 401) { caducada(); throw { sesion: true }; }
      if (!json) throw { mensaje: 'El servidor no contesta. Prueba en un momento.', repetir: r.status >= 500 };
      return r.json().then(function (d) {
        if (!r.ok) throw { mensaje: d.error ? d.error.mensaje : 'Algo ha fallado.', codigo: d.error && d.error.codigo, repetir: r.status >= 500 };
        return d;
      });
    }, function () { throw { red: true, repetir: true }; });
  }
  function caducada() {
    guarda('borrador', campo.value);
    avisa('Tu sesión ha caducado. ');
    var a = nodo('a', 'link', 'Entrar otra vez');
    a.href = base + '/';
    estado.appendChild(a);
    cierra();
  }
  function deBoton(b, promesa, luego) {
    if (b.getAttribute('aria-busy') === 'true') return;
    b.setAttribute('aria-busy', 'true');
    promesa().then(function (d) { b.removeAttribute('aria-busy'); if (luego) luego(d); }, function (e) {
      b.removeAttribute('aria-busy');
      if (!e.sesion) avisa(e.red ? 'Sin conexión. Vuelve a pulsarlo cuando haya red.' : e.mensaje);
    });
  }
  function accion(b, dato) {
    deBoton(b, function () { return pide('/chat/acciones', { dato: dato }); }, function (v) {
      var caja = b.closest('.aviso');
      caja.replaceWith(cajaAviso(v));
    });
  }
  function contesta(b, q, si) {
    deBoton(b, function () { return pide('/chat/preguntas/' + q.id, { si: si }); }, function (d) {
      q.estado = d.estado; q.fin = d.texto;
      if (q.estado !== 'pendiente') pintaPregunta(q);
      campo.focus();
    });
  }
  function para(b, turno) { deBoton(b, function () { return pide('/chat/turnos/' + turno + '/parar'); }); }
  function reintenta(b, turno) {
    deBoton(b, function () { return pide('/chat/turnos/' + turno + '/reintentar'); }, function () { delete acabados[turno]; pensando(turno); });
  }

  // ---- Escribir. Lo que no se ha podido mandar espera aquí, como mucho cinco y dos días ----

  function guarda(k, v) { try { if (v) localStorage.setItem(clave + k, v); else localStorage.removeItem(clave + k); } catch (e) { /* sin sitio, o no se deja */ } }
  function lee(k) { try { return localStorage.getItem(clave + k) || ''; } catch (e) { return ''; } }
  function cola() {
    try {
      return JSON.parse(lee('cola') || '[]').filter(function (m) { return Date.now() - m.hora < DOS_DIAS; });
    } catch (e) { return []; }
  }
  function ponCola(c) { guarda('cola', c.length ? JSON.stringify(c) : ''); }
  // Lo que el servidor no ha querido se queda, con su motivo, hasta que se diga qué hacer.
  function porMandar(c) { return c.filter(function (m) { return !m.motivo; }); }
  function rechaza(m) {
    var n = busca('[data-cliente="' + m.cuerpo.id_cliente + '"]');
    if (!n) { provisional(m); n = busca('[data-cliente="' + m.cuerpo.id_cliente + '"]'); }
    n.classList.add('rechazado');
    pie(m.cuerpo.id_cliente, 'No se ha enviado: ' + m.motivo);
    var bs = nodo('div', 'botones');
    if (m.cuerpo.texto) bs.appendChild(boton('Volver a escribirlo', function () {
      campo.value = campo.value.trim() ? campo.value + '\n' + m.cuerpo.texto : m.cuerpo.texto;
      guarda('borrador', campo.value);
      crece();
      saca(m.cuerpo.id_cliente);
      n.remove();
      campo.focus();
    }));
    bs.appendChild(boton('Quitar', function () { saca(m.cuerpo.id_cliente); n.remove(); campo.focus(); }));
    n.appendChild(bs);
  }
  function saca(id) { ponCola(cola().filter(function (m) { return m.cuerpo.id_cliente !== id; })); }

  function uuid() {
    if (window.crypto && crypto.randomUUID) return crypto.randomUUID();
    var b = crypto.getRandomValues(new Uint8Array(16));
    return Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
  }
  function provisional(m) {
    var a = nodo('article', 'msj persona guardado');
    a.dataset.cliente = m.cuerpo.id_cliente;
    a.appendChild(nodo('p', 'vh', 'Tú:'));
    a.appendChild(nodo('div', 'burbuja', m.ve));
    a.appendChild(nodo('p', 'pie', 'Enviando…'));
    pon(a, true);
  }
  function pie(id, texto) {
    var n = busca('[data-cliente="' + id + '"] .pie');
    if (n) n.textContent = texto;
  }
  function soltado(d) { // ha llegado el de verdad: el provisional con ese turno sobra
    var n = busca('[data-cliente][data-turno="' + d.turno + '"]') || (d.via === 'web' && busca('[data-cliente]:not([data-turno]):not(.rechazado)'));
    if (n) n.remove();
  }

  function manda(cuerpo, ve) {
    var c = cola();
    if (porMandar(c).length >= 5) { avisa('Hay cinco mensajes esperando para salir. Espera un poco.'); return false; }
    cuerpo.id_cliente = uuid();
    var m = { cuerpo: cuerpo, ve: ve, hora: Date.now() };
    c.push(m);
    ponCola(c);
    if (ve.charAt(0) !== '/') provisional(m);
    vacia();
    return true;
  }
  var vaciando = false, otraVez = 0, llena = false; // llena: el servidor ya tiene varios esperando
  function vacia() { // de uno en uno y en su orden
    var m = porMandar(cola())[0];
    if (vaciando || !m) return;
    vaciando = true;
    clearTimeout(otraVez);
    var id = m.cuerpo.id_cliente;
    var cuerpo = Object.assign({ hace: Math.round((Date.now() - m.hora) / 1000) }, m.cuerpo);
    pide('/chat/mensajes', cuerpo).then(function (d) {
      vaciando = llena = false;
      saca(id);
      if (estado.dataset.fijo) di('');
      var n = busca('[data-cliente="' + id + '"]');
      if (n) {
        if (busca('.msj[data-id][data-turno="' + d.turno + '"]')) n.remove(); // el evento ha llegado antes
        else { n.dataset.turno = d.turno; pie(id, 'Enviado'); }
      }
      if (!directo && !larga) abre();
      vacia();
    }, function (e) {
      vaciando = false;
      if (e.sesion) return;
      if ((llena = e.codigo === 'cola_llena')) {
        pie(id, 'Se enviará cuando conteste');
        if (estado.dataset.fijo) di('');
        otraVez = setTimeout(vacia, 5000);
        return;
      }
      if (e.repetir) {
        pie(id, 'Se enviará al volver la red');
        avisa(e.red ? 'Sin conexión: lo que escribas se enviará al volver.' : e.mensaje);
        otraVez = setTimeout(vacia, 5000);
        return;
      }
      if (e.codigo !== 'repetido' && m.cuerpo.texto && campo.value) { // hay otra cosa escrita: ni se pisa, ni se pierde este
        m.motivo = e.mensaje;
        ponCola(cola().map(function (o) { return o.cuerpo.id_cliente === id ? m : o; }));
        rechaza(m);
        vacia();
        return;
      }
      saca(id);
      var n = busca('[data-cliente="' + id + '"]');
      if (n) n.remove();
      // Si ya había llegado, no vuelve a la caja: mandarlo otra vez lo haría dos veces.
      if (e.codigo === 'repetido') avisa('Ese mensaje ya me había llegado. Míralo antes de mandarlo otra vez.');
      else {
        if (m.cuerpo.texto && !campo.value) { campo.value = m.cuerpo.texto; crece(); }
        avisa(e.mensaje);
      }
      vacia();
    });
  }

  function crece() {
    campo.style.height = 'auto';
    campo.style.height = Math.min(campo.scrollHeight + 2, window.innerHeight * 0.4) + 'px';
  }
  form.addEventListener('submit', function (e) {
    e.preventDefault();
    var texto = campo.value.trim();
    if (!texto) return;
    if (manda({ texto: texto }, texto)) {
      campo.value = '';
      guarda('borrador', '');
      crece();
    }
  });
  campo.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return;
    if (window.matchMedia('(pointer: coarse)').matches) return; // en el móvil, salta de línea
    e.preventDefault();
    form.requestSubmit();
  });
  var alEscribir = 0;
  campo.addEventListener('input', function () {
    crece();
    clearTimeout(alEscribir);
    alEscribir = setTimeout(function () { guarda('borrador', campo.value); }, 400);
  });

  // ---- En directo ----

  var directo = null, larga = null, rotos = [], reabre = 0;
  var tipos = ['mensaje.nuevo', 'mensaje.fin', 'turno.error', 'aprobacion.pedida', 'aprobacion.resuelta', 'orden', 'conversacion.nueva',
    'turno.inicio', 'herramienta.inicio', 'herramienta.fin'];

  function cierra() {
    clearTimeout(reabre);
    if (directo) directo.close();
    if (larga) larga.abort();
    directo = larga = null;
  }
  function luego(ms) {
    clearTimeout(reabre);
    reabre = setTimeout(abre, ms + Math.random() * 500);
  }
  function recarga() { guarda('borrador', campo.value); location.reload(); }

  function abre() {
    if (directo || larga || document.hidden && cerradaPorOculta) return;
    var s = directo = new EventSource(base + '/chat/directo?desde=' + seq);
    s.onopen = function () { if (cola().length) vacia(); };
    tipos.forEach(function (t) {
      s.addEventListener(t, function (e) {
        if (e.lastEventId) { var n = Number(e.lastEventId); if (n <= seq && !esVivo(t)) return; if (!esVivo(t)) seq = n; }
        llega(t, JSON.parse(e.data));
      });
    });
    s.addEventListener('reconectar', function () { cierra(); luego(1000); });
    s.addEventListener('resincronizar', recarga);
    s.onerror = function () {
      // El navegador reintenta solo una vez tras otra; aquí se lleva la cuenta para pasar al
      // respaldo si un intermediario no deja pasar el stream.
      cierra();
      var ahora = Date.now();
      rotos = rotos.filter(function (t) { return ahora - t < 60000; });
      rotos.push(ahora);
      if (rotos.length >= 3) { rotos = []; espera(ahora + 5 * 60000); } else luego(2000);
    };
  }
  function esVivo(t) { return t === 'turno.inicio' || t.indexOf('herramienta.') === 0; }

  function espera(hasta) { // el respaldo
    var c = larga = new AbortController();
    fetch(base + '/chat/sync?esperar=25&desde=' + seq, { credentials: 'same-origin', redirect: 'manual', signal: c.signal }).then(function (r) {
      if (r.type === 'opaqueredirect' || r.status === 401) { caducada(); throw { sesion: true }; }
      if (!r.ok) throw {};
      return r.json();
    }).then(function (d) {
      if (larga !== c) return;
      if (d.resincronizar) return recarga();
      d.eventos.forEach(function (e) { if (e.seq > seq) { seq = e.seq; llega(e.tipo, e.datos); } });
      seq = Math.max(seq, d.hasta);
      if (d.marcha) pensando(d.marcha.turno, d.marcha.texto);
      if (cola().length) vacia();
      larga = null;
      if (Date.now() > hasta) abre(); else espera(hasta);
    }).catch(function (e) {
      if (larga !== c || e && e.sesion) return;
      larga = null;
      reabre = setTimeout(function () { if (!directo && !larga) espera(hasta); }, 5000);
    });
  }

  // Con la página escondida un rato no se tiene nada abierto.
  var cerradaPorOculta = false, alOcultar = 0;
  document.addEventListener('visibilitychange', function () {
    clearTimeout(alOcultar);
    if (document.hidden) {
      alOcultar = setTimeout(function () { cerradaPorOculta = true; cierra(); }, 60000);
    } else if (cerradaPorOculta) {
      cerradaPorOculta = false;
      abre();
    }
  });
  window.addEventListener('online', function () { vacia(); if (!directo && !larga) abre(); });
  window.addEventListener('pagehide', function () { guarda('borrador', campo.value); cierra(); });
  window.addEventListener('pageshow', function (e) { if (e.persisted) location.reload(); });

  // ---- Lo que ya está pintado ----

  hilo.addEventListener('submit', function (e) {
    var f = e.target, b = e.submitter, n;
    if (!b) return;
    e.preventDefault();
    if ((n = f.closest('.pregunta'))) {
      deBoton(b, function () { return pide('/chat/preguntas/' + n.dataset.ask, { si: b.value === '1' }); }, function (d) {
        if (d.estado !== 'pendiente') pintaPregunta({ id: n.dataset.ask, turno: n.dataset.turno, titulo: n.getAttribute('aria-label'), borra: n.classList.contains('borra'), estado: d.estado, fin: d.texto });
        campo.focus();
      });
    } else if (f.classList.contains('opciones')) {
      var p = b.value.split(':');
      manda({ opcion: { mensaje: Number(p[0]), n: Number(p[1]) } }, b.textContent);
    } else if ((n = f.closest('.fallido'))) reintenta(b, Number(n.dataset.turno));
    else if ((n = f.closest('.pensando'))) para(b, Number(n.dataset.turno));
    else if (b.name === 'dato') accion(b, b.value);
  });

  if (!campo.value) campo.value = lee('borrador');
  crece();
  cola().forEach(function (m) {
    if (m.motivo) rechaza(m);
    else if (m.ve.charAt(0) !== '/') { provisional(m); pie(m.cuerpo.id_cliente, 'Se enviará al volver la red'); }
  });
  ponCola(cola());
  alFinal();
  window.addEventListener('load', alFinal); // con las letras ya puestas, mide otra cosa
  // Viva a partir de ahora: el historial no se lee entero al entrar.
  setTimeout(function () { hilo.setAttribute('aria-live', 'polite'); }, 500);
  abre();
  vacia();
})();
