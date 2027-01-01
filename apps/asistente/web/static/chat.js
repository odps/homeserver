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
      v.botones.forEach(function (o) {
        var b = boton(o.texto, function (b) { accion(b, o.dato); });
        b.value = o.dato; // para olvida()
        bs.appendChild(b);
      });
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
    if (vacia) { vacia.remove(); document.body.classList.remove('chat-vacio'); }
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
    // Lo que ha fallado con otra cosa sigue ahí; lo de un botón de este turno ya no importa.
    if (estado.dataset.fijo !== '1') di('');
  }

  function pintaError(e) {
    acaba(e.turno);
    var n = nodo('section', 'fallido');
    n.dataset.turno = e.turno;
    n.appendChild(nodo('p', '', (e.codigo === 'cancelado' || /no he podido/i.test(e.mensaje) ? '' : 'No he podido terminar. ') + e.mensaje));
    var hecho = e.hecho && e.hecho.length;
    if (hecho) n.appendChild(nodo('p', '', 'Esto sí quedó hecho: ' + e.hecho.join('; ') + '.'));
    if (e.reintentable) {
      var bs = nodo('div', 'botones');
      bs.appendChild(boton(hecho ? 'Seguir desde ahí' : 'Repetir todo', function (b) { reintenta(b, e.turno); }));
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
      bs.appendChild(boton('No', function (b) { contesta(b, q, false); }));
      bs.appendChild(boton(q.borra ? 'Borrar' : 'Confirmar', function (b) { contesta(b, q, true); }, q.borra ? 'danger' : 'primary'));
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

  // olvida quita de la vista lo que se ha olvidado en otra ventana, o por Telegram.
  function olvida(d) {
    document.querySelectorAll('[data-recuerdo]').forEach(function (n) { if (d.ids.indexOf(n.dataset.recuerdo) >= 0) n.remove(); });
    hilo.querySelectorAll('button[value^="m:o:"]').forEach(function (b) {
      if (d.ids.indexOf(b.value.slice(4)) >= 0) b.closest('.aviso').replaceWith(cajaAviso(enBloque('Lo que recordé ya está olvidado.')));
    });
    hilo.querySelectorAll('.pide code').forEach(function (c) {
      if (c.textContent !== '/memoria') return;
      c.closest('.orden').querySelector('.aviso').replaceWith(cajaAviso(enBloque('Lo que recuerdo ha cambiado. Con /memoria lo vuelves a ver.')));
    });
  }
  // borrada deja la página como recién estrenada. Lo que esté sin mandar se queda: no ha salido de aquí.
  function borrada() {
    hilo.textContent = '';
    document.querySelectorAll('.conversacion > .mas').forEach(function (n) { n.remove(); });
    hilo.appendChild(document.getElementById('bienvenida').content.cloneNode(true));
    document.body.classList.add('chat-vacio');
    window.scrollTo(0, 0);
    di('Conversación borrada.', true);
    pintaCola();
  }
  function enBloque(texto) { return { texto: [{ b: 'p', t: [{ v: texto }] }] }; }

  // recibe un evento, venga por donde venga.
  function llega(tipo, d) {
    switch (tipo) {
      case 'mensaje.nuevo':
        soltado(d);
        pintaMensaje(d);
        if (fich && d.id_cliente === fich.id) entregado(fich);
        if (d.turno && !acabados[d.turno]) pensando(d.turno);
        break;
      case 'mensaje.fin': acaba(d.turno); pintaMensaje(d); break;
      case 'turno.error': pintaError(d); break;
      case 'aprobacion.pedida':
      case 'aprobacion.resuelta': pintaPregunta(d); break;
      case 'orden': pintaOrden(d); break;
      case 'recuerdo.olvidado': olvida(d); break;
      case 'conversacion.borrada': borrada(); break;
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
    var abajo = !deProgreso && texto && cercaDelFinal();
    dicho = texto;
    delete estado.dataset.fijo;
    estado.textContent = texto;
    estado.className = 'estado' + (deProgreso ? ' vh' : '');
    if (abajo) alFinal(); // la barra ha crecido, y taparía lo último
  }
  function avisa(texto, deBoton) { di(texto); estado.dataset.fijo = deBoton ? 'boton' : '1'; }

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
    promesa().then(function (d) { b.removeAttribute('aria-busy'); if (estado.dataset.fijo === 'boton') di(''); if (luego) luego(d); }, function (e) {
      b.removeAttribute('aria-busy');
      if (!e.sesion) avisa(e.red ? 'Sin conexión. Vuelve a pulsarlo cuando haya red.' : e.mensaje, true);
    });
  }
  function accion(b, dato) {
    deBoton(b, function () { return pide('/chat/acciones', { dato: dato }); }, function (v) {
      var caja = b.closest('.aviso'); // no está si el evento ha llegado antes
      if (caja) caja.replaceWith(cajaAviso(v));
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
    if (n && n.textContent !== texto) n.textContent = texto;
  }
  function pieTodos(texto) { porMandar(cola()).forEach(function (m) { pie(m.cuerpo.id_cliente, texto); }); }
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
        if (d.borrado || busca('.msj[data-id][data-turno="' + d.turno + '"]')) n.remove(); // se borró después, o el evento ha llegado antes
        else { n.dataset.turno = d.turno; pie(id, 'Enviado'); }
      }
      if (!directo && !larga) abre();
      vacia();
    }, function (e) {
      vaciando = false;
      if (e.sesion) return;
      if ((llena = e.codigo === 'cola_llena')) {
        pieTodos('Se enviará cuando conteste');
        if (estado.dataset.fijo) di('');
        otraVez = setTimeout(vacia, 5000);
        return;
      }
      if (e.repetir) {
        pieTodos('Se enviará al volver la red');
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
    cara();
  }
  form.addEventListener('submit', function (e) {
    e.preventDefault();
    var b = e.submitter;
    if (b && b.name === 'texto') { // un ejemplo, o la ayuda del menú: lo escrito en la caja se queda
      ponMenu(false);
      manda({ texto: b.value }, b.value);
      return campo.focus();
    }
    var texto = campo.value.trim();
    if (texto.toLowerCase() === '/borrar') {
      campo.value = '';
      guarda('borrador', '');
      crece();
      return pregunta();
    }
    if (fich && !fich.pide) return subeFichero(texto);
    if (!texto) {
      if (b && enviar.classList.contains('voz')) graba();
      return;
    }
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

  // ---- Fotos, PDF y voz. Van de uno en uno y no se guardan: sin red se quedan en la ficha,
  // mientras esté la página ----

  var enviar = document.getElementById('enviar');
  var ficha = document.getElementById('ficha'), quitar = document.getElementById('ficha-quitar');
  var grabando = document.getElementById('grabando'), tiempo = document.getElementById('tiempo');
  var adjuntar = document.getElementById('adjuntar'), abreMenu = document.getElementById('abre-menu'), menu = document.getElementById('menu-adjuntar');
  var topes = { foto: 10 << 20, pdf: 5 << 20, voz: 15 << 20 }; // los del servidor, para no subirlo en balde
  var LETRAS_PIE = 2000, DURA_VOZ = 600;
  var fich = null; // { tipo, que, fichero, nombre, dato, id, hora, pide (la petición, si se está mandando), sinRed,
  // llego (ya está en el hilo), vuelto (cómo quedó la caja al devolver el pie), tenia (y cómo estaba) }
  var voz = null;  // la grabación

  function deja(que) { // lo que la pasarela no abre a esta página no se ofrece
    var p = document.featurePolicy;
    return window.isSecureContext && !(p && p.allowsFeature && !p.allowsFeature(que));
  }
  var formato = window.MediaRecorder && navigator.mediaDevices && navigator.mediaDevices.getUserMedia && deja('microphone') &&
    ['audio/webm;codecs=opus', 'audio/ogg;codecs=opus', 'audio/mp4'].filter(function (f) { return MediaRecorder.isTypeSupported(f); })[0];

  // cara pone en el botón la flecha o el micrófono.
  function cara() {
    var v = !!formato && !fich && !campo.value.trim();
    enviar.classList.toggle('voz', v);
    enviar.setAttribute('aria-label', v ? 'Grabar una nota de voz' : 'Enviar');
  }
  function tamano(n) {
    return n < 1 << 20 ? Math.max(1, Math.round(n / 1024)) + ' KB' : (n / (1 << 20)).toFixed(1).replace('.', ',') + ' MB';
  }
  function reloj(s) { return Math.floor(s / 60) + ':' + ('0' + Math.floor(s % 60)).slice(-2); }

  function dato(texto) { document.getElementById('ficha-dato').textContent = texto; }
  function ponFichero(tipo, fichero, nombre, d) {
    fich = { tipo: tipo, fichero: fichero, nombre: nombre, dato: d, id: uuid(), hora: Date.now(),
      que: tipo === 'foto' ? 'la foto' : tipo === 'pdf' ? 'el PDF' : 'la nota de voz' };
    document.getElementById('ficha-nombre').textContent = nombre;
    pintaFicha();
    if (estado.dataset.fijo) di('');
  }
  function pintaFicha() {
    var abajo = cercaDelFinal();
    ficha.hidden = !fich;
    if (fich) {
      dato(fich.dato);
      quitar.textContent = fich.pide ? 'Cancelar' : 'Quitar';
      quitar.setAttribute('aria-label', quitar.textContent + ' ' + fich.que);
    }
    campo.placeholder = !fich || fich.pide || fich.tipo === 'voz' ? 'Escribe a Talia' : 'Di algo de ' + fich.que + ', si quieres';
    cara();
    if (abajo) alFinal(); // la barra ha crecido, y taparía lo último
  }
  function quitaFichero() {
    fich = null;
    pintaFicha();
    if (porRecargar) recarga();
  }
  function eligeFichero(f) {
    if (!f) return;
    if (voz) return avisa('Termina antes la nota de voz.');
    if (fich && fich.pide) return avisa('Espera a que acabe de mandarse ' + fich.que + '.');
    if (fich && fich.tipo === 'voz') return avisa('Manda o quita antes la nota de voz.');
    var tipo = f.type.indexOf('image/') === 0 ? 'foto' : f.type === 'application/pdf' ? 'pdf' : '';
    if (!tipo) return avisa('Solo puedo mirar fotos y PDF.');
    if (!f.size) return avisa('Ese fichero está vacío. Elige otro.');
    if (f.size > topes[tipo]) return avisa((tipo === 'foto' ? 'La foto' : 'El PDF') + ' pesa ' + tamano(f.size) + ' y el máximo es ' + (topes[tipo] >> 20) + ' MB. ' +
      (tipo === 'foto' ? 'Hazle una captura de pantalla y manda la captura.' : 'Manda solo las páginas que hagan falta.'));
    ponFichero(tipo, f, f.name || 'Imagen pegada', tamano(f.size));
    campo.focus();
  }

  // entregado: ha llegado, aunque la respuesta se haya perdido por el camino.
  function entregado(f) {
    f.llego = true;
    if (f.pide) return; // lo acaba su respuesta, o su fallo
    if (f.vuelto && campo.value === f.vuelto) {
      campo.value = f.tenia;
      guarda('borrador', campo.value);
      crece();
    }
    quitaFichero();
    if (estado.dataset.fijo) di('');
  }

  function subeFichero(pie) { // la voz va sola: lo escrito, detrás en otro mensaje
    var f = fich, esVoz = f.tipo === 'voz';
    f.vuelto = '';
    if (!esVoz && pie.length > LETRAS_PIE) return avisa('Con un fichero caben 2.000 letras. Acorta el texto, o mándalo aparte.');
    // El orden importa: el servidor lee el fichero según llega y antes ha de saber qué es.
    var datos = new FormData();
    datos.append('id_cliente', f.id);
    datos.append('hace', Math.round((Date.now() - f.hora) / 1000));
    datos.append('texto', esVoz ? '' : pie);
    datos.append('tipo', f.tipo);
    datos.append('fichero', f.fichero, esVoz ? 'voz' : f.nombre);
    var x = f.pide = new XMLHttpRequest(); // fetch no dice cuánto lleva subido
    f.sinRed = false;
    if (pie) {
      campo.value = '';
      guarda('borrador', '');
      crece();
    }
    pintaFicha();
    dato('Subiendo…');
    di('');
    di('Subiendo ' + f.que + '…', true);
    x.upload.onprogress = function (e) { if (fich === f && e.lengthComputable) dato('Subiendo… ' + Math.floor(100 * e.loaded / e.total) + ' %'); };
    x.upload.onload = function () {
      if (fich !== f) return;
      var t = esVoz ? 'Transcribiendo…' : 'Comprobando…';
      dato(t);
      di(t, true);
    };
    function hecho() {
      f.pide = null;
      quitaFichero();
      di('');
      if (esVoz && pie && !manda({ texto: pie }, pie)) devuelve();
    }
    function devuelve() {
      var tenia = campo.value;
      if (pie) campo.value = campo.value.trim() ? pie + '\n' + campo.value : pie;
      if (pie && !esVoz) { f.tenia = tenia; f.vuelto = campo.value; }
      guarda('borrador', campo.value);
      crece();
    }
    function vuelve(mensaje, sigue) { // lo escrito vuelve a su sitio; el fichero, si aún vale
      if (f.llego) return hecho();
      f.pide = null;
      devuelve();
      if (sigue) pintaFicha(); else quitaFichero();
      if (mensaje) avisa(mensaje);
    }
    x.onload = function () {
      var d = null;
      try { d = JSON.parse(x.responseText); } catch (e) { /* no era de aquí */ }
      if (x.status === 401 || !d && x.status < 400) { vuelve('', true); return caducada(); }
      if (x.status < 300) {
        hecho();
        if (d.turno && !d.borrado && !busca('.msj[data-id][data-turno="' + d.turno + '"]')) pensando(d.turno);
        if (!directo && !larga) abre();
        return;
      }
      var e = d && d.error || {};
      if (e.codigo === 'repetido') { hecho(); return avisa('Eso ya me había llegado. Míralo antes de mandarlo otra vez.'); }
      vuelve(e.mensaje || 'El servidor no contesta. Pulsa Enviar en un momento.', ['demasiado_grande', 'no_se_lee', 'sin_voz', 'sin_permiso'].indexOf(e.codigo) < 0);
    };
    x.onerror = function () {
      f.sinRed = true;
      vuelve('Sin conexión. ' + f.que.charAt(0).toUpperCase() + f.que.slice(1) + ' sigue aquí: pulsa Enviar cuando vuelva la red. Si cierras la página, se pierde.', true);
    };
    x.onabort = function () { vuelve('', false); campo.focus(); };
    x.open('POST', base + '/chat/adjuntos');
    x.send(datos);
  }
  quitar.addEventListener('click', function () {
    if (fich && fich.pide) return fich.pide.abort();
    quitaFichero();
    if (estado.dataset.fijo) di('');
    campo.focus();
  });

  function graba() {
    if (voz) return;
    var v = voz = { trozos: [], dura: 0, suelta: function () {} };
    di('');
    navigator.mediaDevices.getUserMedia({ audio: true }).then(function (son) {
      var rec = new MediaRecorder(son, { mimeType: formato, audioBitsPerSecond: 32000 });
      var desde = Date.now(), cada = setInterval(function () {
        v.dura = Math.min((Date.now() - desde) / 1000, DURA_VOZ);
        tiempo.textContent = reloj(v.dura);
        if (v.dura >= DURA_VOZ) corta('Son diez minutos, el máximo. Envíala o cancélala.');
      }, 250);
      function corta(por) { // lo grabado se queda hasta que se diga qué hacer
        if (rec.state === 'inactive') return;
        v.suelta();
        grabando.classList.add('parada');
        document.getElementById('grabando-que').textContent = 'Grabada';
        avisa(por);
      }
      v.suelta = function () {
        clearInterval(cada);
        if (rec.state !== 'inactive') rec.stop();
        son.getTracks().forEach(function (t) { t.stop(); });
      };
      v.acaba = function (manda) {
        function fin() {
          voz = null;
          grabando.hidden = true;
          form.hidden = false;
          if (manda) {
            var b = new Blob(v.trozos, { type: formato });
            if (!b.size || v.dura < 0.5) avisa('No se ha grabado nada. Prueba otra vez.');
            else if (b.size > topes.voz) avisa('La nota es demasiado larga. Graba una más corta.');
            else { ponFichero('voz', b, 'Nota de voz', reloj(v.dura)); subeFichero(''); } // con la caja vacía
          } else di('');
          crece();
          enviar.focus(); // en la caja saldría el teclado del móvil
          if (porRecargar) recarga();
        }
        if (rec.state === 'inactive') return fin();
        v.dura = (Date.now() - desde) / 1000;
        rec.addEventListener('stop', fin); // antes llega el último trozo
        v.suelta();
      };
      rec.ondataavailable = function (e) { if (e.data.size) v.trozos.push(e.data); };
      son.getTracks()[0].onended = function () { corta('Se ha cortado el micrófono. Envía lo que hay o cancélala.'); };
      rec.start(1000);
      tiempo.textContent = '0:00';
      grabando.classList.remove('parada');
      document.getElementById('grabando-que').textContent = 'Grabando';
      var abajo = cercaDelFinal();
      form.hidden = true;
      grabando.hidden = false;
      if (abajo) alFinal();
      document.getElementById('voz-enviar').focus();
      di('Grabando', true);
    }).catch(function (e) {
      voz = null;
      avisa(e.name === 'NotAllowedError' ? 'No tengo permiso para usar el micrófono. ' + comoDar('Micrófono')
        : e.name === 'NotFoundError' ? 'No encuentro ningún micrófono en este dispositivo.'
          : 'No puedo usar el micrófono. Si lo tiene otra aplicación, ciérrala y prueba otra vez.');
    });
  }
  function comoDar(que) { return 'Pulsa el icono que hay a la izquierda de la dirección, en Permisos elige «' + que + '», Permitir, y prueba otra vez.'; }
  document.getElementById('voz-cancelar').addEventListener('click', function () { if (voz && voz.acaba) voz.acaba(false); });
  document.getElementById('voz-enviar').addEventListener('click', function () { if (voz && voz.acaba) voz.acaba(true); });

  function ponMenu(abierto) {
    menu.hidden = !abierto;
    abreMenu.setAttribute('aria-expanded', abierto);
  }
  abreMenu.addEventListener('click', function () {
    ponMenu(menu.hidden);
    if (!menu.hidden) menu.querySelector('button').focus();
  });
  adjuntar.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape' || menu.hidden) return;
    ponMenu(false);
    abreMenu.focus();
  });
  document.addEventListener('click', function (e) { if (!adjuntar.contains(e.target)) ponMenu(false); });
  adjuntar.addEventListener('focusout', function (e) { if (e.relatedTarget && !adjuntar.contains(e.relatedTarget)) ponMenu(false); });
  menu.querySelectorAll('[data-elige]').forEach(function (b) {
    var elige = document.getElementById('elige-' + b.dataset.elige);
    b.addEventListener('click', function () { ponMenu(false); abreMenu.focus(); elige.click(); });
    elige.addEventListener('change', function () {
      eligeFichero(elige.files[0]);
      elige.value = ''; // para poder elegir otra vez el mismo
    });
  });
  adjuntar.hidden = false;

  campo.addEventListener('paste', function (e) {
    var d = e.clipboardData;
    if (!d.files.length || d.getData('text/plain')) return; // de una hoja de cálculo vienen las dos cosas
    e.preventDefault();
    eligeFichero(d.files[0]);
  });
  ['dragover', 'drop'].forEach(function (t) {
    document.addEventListener(t, function (e) {
      if (Array.prototype.indexOf.call(e.dataTransfer.types, 'Files') < 0) return;
      e.preventDefault(); // si no, el navegador se va al fichero
      if (t === 'drop') eligeFichero(e.dataTransfer.files[0]);
    });
  });

  // La ubicación se pide una vez, al pulsar: no se sigue a nadie.
  var ubicacion = document.getElementById('ubicacion');
  ubicacion.hidden = !(navigator.geolocation && deja('geolocation'));
  ubicacion.addEventListener('click', function () {
    ponMenu(false);
    abreMenu.focus();
    avisa('Buscando dónde estás…');
    navigator.geolocation.getCurrentPosition(function (p) {
      pide('/chat/ubicacion', { lat: p.coords.latitude, lon: p.coords.longitude }).then(function (d) {
        di('');
        pintaOrden(Object.assign({ seq: d.seq }, enBloque(d.texto)));
      }, function (e) { if (!e.sesion) avisa(e.red ? 'Sin conexión. Pulsa Ubicación otra vez cuando haya red.' : e.mensaje); });
    }, function (e) {
      avisa(e.code === 1 ? 'No tengo permiso para ver tu ubicación. ' + comoDar('Ubicación')
        : 'El navegador no sabe dónde estás. Comprueba que la ubicación está encendida en el dispositivo y prueba otra vez.');
    }, { timeout: 20000, maximumAge: 60000 });
  });

  // ---- Chat nuevo ----

  var vaciar = document.getElementById('vaciar'), nuevo = document.getElementById('chat-nuevo'), mal = document.getElementById('vaciar-mal');
  function pregunta() {
    if (document.body.classList.contains('chat-vacio')) return avisa('No hay nada que borrar.');
    if (porMandar(cola()).length || fich && fich.pide) return avisa('Hay algo tuyo mandándose. Cuando salga, vuelve a probar.');
    mal.textContent = '';
    if (vaciar.open) vaciar.close(); // sin JavaScript viene ya abierta
    vaciar.showModal();
  }
  nuevo.addEventListener('click', function (e) { e.preventDefault(); pregunta(); });
  document.getElementById('vaciar-no').addEventListener('click', function (e) { e.preventDefault(); vaciar.close(); });
  vaciar.addEventListener('submit', function (e) {
    var b = e.submitter, guardar = b.value === 'guardar';
    e.preventDefault();
    if (vaciar.getAttribute('aria-busy') === 'true') return;
    vaciar.setAttribute('aria-busy', 'true');
    mal.textContent = '';
    pide('/chat/vaciar', { guardar: guardar }).then(function (d) {
      vaciar.removeAttribute('aria-busy');
      vaciar.close();
      // Si el evento ha llegado antes, ya está hecho, y puede que se haya escrito algo después.
      if (!guardar && d.seq > seq) { seq = d.seq; borrada(); }
      if (!directo && !larga) abre();
      campo.focus();
    }, function (e) {
      vaciar.removeAttribute('aria-busy');
      if (e.sesion) return vaciar.close();
      mal.textContent = e.red ? 'Sin conexión. Prueba cuando haya red.' : e.mensaje;
    });
  });

  // ---- En directo ----

  var directo = null, larga = null, rotos = [], reabre = 0;
  var tipos = ['mensaje.nuevo', 'mensaje.fin', 'turno.error', 'aprobacion.pedida', 'aprobacion.resuelta', 'orden', 'conversacion.nueva', 'conversacion.borrada', 'recuerdo.olvidado',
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
  var porRecargar = false;
  function recarga() {
    if ((porRecargar = !!(fich || voz))) return; // se perdería; al acabar con ello
    guarda('borrador', campo.value);
    location.reload();
  }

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
  window.addEventListener('online', function () {
    if (fich && fich.sinRed) avisa('Ya hay conexión. Pulsa Enviar para mandar ' + fich.que + '.');
    vacia(); if (!directo && !larga) abre();
  });
  window.addEventListener('pagehide', function () { guarda('borrador', campo.value); if (voz) voz.suelta(); cierra(); });
  window.addEventListener('beforeunload', function (e) { if (voz || fich) e.preventDefault(); });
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
  function pintaCola() {
    cola().forEach(function (m) {
      if (m.motivo) rechaza(m);
      else if (m.ve.charAt(0) !== '/') { provisional(m); pie(m.cuerpo.id_cliente, 'Se enviará al volver la red'); }
    });
  }
  pintaCola();
  if (vaciar.open) {
    history.replaceState(null, '', base + '/'); // que al recargar no vuelva a preguntar
    pregunta();
  }
  ponCola(cola());
  // Vacía se lee desde arriba: con la letra grande no cabe entera.
  if (!document.getElementById('vacia')) alFinal();
  window.addEventListener('load', function () { if (!document.getElementById('vacia')) alFinal(); }); // con las letras ya puestas, mide otra cosa
  // Viva a partir de ahora: el historial no se lee entero al entrar.
  setTimeout(function () { hilo.setAttribute('aria-live', 'polite'); }, 500);
  abre();
  vacia();
})();
