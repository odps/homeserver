// Modo gimnasio: apunta cada serie sin recargar, cuenta el descanso y, sin
// conexión, guarda las series en el móvil hasta poder mandarlas (el servidor
// no repite una serie con el mismo id). Sin este fichero la página funciona
// igual: cada serie es un formulario normal.
(function () {
  "use strict";

  var raiz = document.querySelector(".gym[data-api]");
  if (!raiz || !window.fetch || !window.JSON) return;
  var API = raiz.getAttribute("data-api");
  // La cola es de cada cuenta: en un móvil compartido, lo que dejó pendiente una
  // persona no se apunta en el entreno de la que entra después.
  var USUARIO = raiz.getAttribute("data-user") || "";
  var COLA = "entreno-cola:" + USUARIO;
  var MAX_COLA = 200;

  function $(id) { return document.getElementById(id); }

  // ---- Cola sin conexión (localStorage; en memoria si no se puede) ----

  var enMemoria = [];

  // La cola de antes no decía de quién era: se queda con ella quien abre primero.
  try {
    var vieja = JSON.parse(localStorage.getItem("entreno-cola") || "[]");
    if (Array.isArray(vieja) && vieja.length) localStorage.setItem(COLA, JSON.stringify(vieja.concat(leerCola())));
    localStorage.removeItem("entreno-cola");
  } catch (e) { /* sin almacenamiento */ }

  function leerCola() {
    try {
      var v = JSON.parse(localStorage.getItem(COLA) || "[]");
      return Array.isArray(v) ? v : [];
    } catch (e) {
      return enMemoria.slice();
    }
  }

  function guardarCola(c) {
    enMemoria = c.slice();
    try {
      if (c.length) localStorage.setItem(COLA, JSON.stringify(c));
      else localStorage.removeItem(COLA);
    } catch (e) { /* sin almacenamiento: queda en memoria */ }
  }

  function encolar(p) {
    var c = leerCola();
    if (!c.some(function (x) { return x.id === p.id; })) c.push(p);
    guardarCola(c.slice(-MAX_COLA));
    pintarCola();
  }

  function quitarDeCola(id) {
    guardarCola(leerCola().filter(function (x) { return x.id !== id; }));
    pintarCola();
  }

  function pintarCola() {
    var el = $("cola");
    if (!el) return;
    var n = leerCola().length;
    el.hidden = n === 0;
    el.textContent = n === 1 ? "Sin conexión: 1 serie pendiente" : "Sin conexión: " + n + " series pendientes";
  }

  function avisarError(msg) {
    var el = $("gym-error");
    if (!el) return;
    el.textContent = msg;
    el.hidden = false;
    clearTimeout(avisarError.t);
    avisarError.t = setTimeout(function () { el.hidden = true; }, 6000);
  }

  // enviar manda una serie. Resuelve con {estado: "ok" | "rechazada" | "fallo"}:
  // «rechazada» si el servidor dice que no es válida (no se reintenta), «fallo»
  // si no hay conexión, el servidor falla o la sesión de la pasarela caducó.
  function enviar(p) {
    return fetch(API, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(p)
    }).then(function (r) {
      var ct = r.headers.get("Content-Type") || "";
      if (ct.indexOf("application/json") < 0) return { estado: "fallo" };
      return r.json().then(function (j) {
        if (r.ok && j && j.ok) return { estado: "ok" };
        if (r.status === 400 || r.status === 413 || r.status === 415) {
          return { estado: "rechazada", error: (j && j.error) || "No se ha podido apuntar la serie." };
        }
        return { estado: "fallo" };
      });
    }).catch(function () { return { estado: "fallo" }; });
  }

  var vaciando = false;

  // vaciar manda las pendientes, de una en una y en orden.
  function vaciar() {
    if (vaciando) return;
    var c = leerCola();
    if (!c.length) { pintarCola(); return; }
    vaciando = true;
    var p = c[0];
    enviar(p).then(function (res) {
      vaciando = false;
      if (res.estado === "fallo") { pintarCola(); return; }
      quitarDeCola(p.id);
      var li = filaDe(p.id);
      if (res.estado === "rechazada") {
        if (li) desmarcar(li);
        avisarError(res.error);
      } else if (li) {
        marcar(li, p, "");
      }
      vaciar();
    });
  }

  // ---- Filas ----

  function filaDe(id) {
    var lis = document.querySelectorAll("li.serie[data-id]");
    for (var i = 0; i < lis.length; i++) {
      if (lis[i].getAttribute("data-id") === id) return lis[i];
    }
    return null;
  }

  function numero(v) {
    v = String(v == null ? "" : v).trim().replace(",", ".");
    if (v === "") return null;
    var n = Number(v);
    return isFinite(n) ? n : null;
  }

  function leerForm(f) {
    function valor(n) {
      var el = f.elements.namedItem(n);
      return el ? el.value : "";
    }
    var p = { key: valor("key"), id: valor("id"), t: Date.now() };
    ["reps", "seg", "m"].forEach(function (n) {
      var v = numero(valor(n));
      if (v !== null) p[n] = v;
    });
    var kg = numero(valor("kg"));
    if (kg !== null && kg > 0) p.kg = kg;
    var rir = numero(valor("rir"));
    if (rir !== null) p.rir = rir;
    return p;
  }

  function textoSerie(p) {
    var partes = [];
    var kg = p.kg ? String(p.kg).replace(".", ",") + " kg" : "";
    if (p.seg) partes.push(p.seg + " s");
    else if (p.m) partes.push(String(p.m).replace(".", ",") + " m");
    else if (p.reps) partes.push(kg ? p.reps + " × " + kg : p.reps + " reps");
    if (kg && !p.reps) partes.push(kg);
    if (p.rir != null) partes.push("RIR " + p.rir);
    return partes.join(" · ") || "Hecha";
  }

  function span(clase, texto) {
    var s = document.createElement("span");
    s.className = clase;
    s.textContent = texto;
    return s;
  }

  function contar(art, delta) {
    var c = art && art.querySelector(".gym-count");
    if (!c) return;
    var n = (parseInt(c.textContent, 10) || 0) + delta;
    c.textContent = String(n);
    art.classList.toggle("hecho", n >= total(art));
    var van = $("gym-hechas");
    if (van) van.textContent = String((parseInt(van.textContent, 10) || 0) + delta);
  }

  function hechas(art) { return parseInt(art.querySelector(".gym-count").textContent, 10) || 0; }

  function total(art) { return parseInt(art.querySelector(".gym-n").textContent.split("/")[1], 10) || 0; }

  // pendiente es el ejercicio que toca después de una serie de art: él mismo o el siguiente sin
  // acabar y, en una pareja, el de ella que menos series lleve (como gymView.pending).
  function pendiente(art) {
    var arts = [].slice.call(document.querySelectorAll(".gym-ex")), i = arts.indexOf(art);
    function falta(a) { return !a.classList.contains("hecho"); }
    var otro = arts.slice(i).concat(arts.slice(0, i)).filter(falta)[0];
    var pareja = otro && otro.getAttribute("data-pareja");
    if (!pareja) return otro;
    return arts.filter(function (a) { return falta(a) && a.getAttribute("data-pareja") === pareja; })
      .reduce(function (a, b) { return hechas(b) < hechas(a) ? b : a; });
  }

  // seguir pasa a la serie siguiente: la de este ejercicio (la enseña el CSS), la de otro o, si
  // no queda ninguna, la movilidad y el final.
  function seguir(art) {
    if (!art) return;
    var otro = pendiente(art);
    if (otro !== art) {
      var mov = $("movilidad");
      art.open = false;
      $("gym-fin").hidden = !!otro;
      art = otro || (mov && !mov.classList.contains("hecho") ? mov : $("gym-fin"));
      if (art !== $("gym-fin")) art.open = true;
      art.scrollIntoView({ block: art === $("gym-fin") ? "center" : "start" });
    }
    var b = art.querySelector(".pend .serie-btn");
    if (b) b.focus({ preventScroll: true });
  }

  // marcar pone la fila como hecha; estado: "" (enviada), "enviando" o "cola".
  function marcar(li, p, estado) {
    var f = li.querySelector("form");
    if (f) f.hidden = true;
    var hecha = li.querySelector(".serie-done");
    li.classList.remove("pend");
    if (!hecha) {
      hecha = document.createElement("p");
      hecha.className = "serie-linea serie-done";
      hecha.appendChild(span("serie-n", li.getAttribute("data-n") || ""));
      hecha.appendChild(span("serie-val", textoSerie(p)));
      li.appendChild(hecha);
      contar(li.closest(".gym-ex"), 1);
    }
    li.classList.add("hecha");
    li.classList.toggle("en-cola", estado === "cola");
    li.setAttribute("data-id", p.id);
    // Corregirla es cosa del servidor: la página vuelve con esa serie abierta.
    var ok = hecha.querySelector(".serie-ok"), nueva = span("serie-ok", estado === "cola" ? "Pendiente" : "Enviando…");
    if (!estado) {
      nueva = document.createElement("a");
      nueva.className = "serie-ok link";
      nueva.textContent = "Corregir";
      nueva.href = raiz.getAttribute("data-corregir") + "&ver=" + p.key + "&serie=" + p.id + "#ex-" + p.key;
    }
    if (ok) hecha.replaceChild(nueva, ok); else hecha.appendChild(nueva);
  }

  function desmarcar(li) {
    var hecha = li.querySelector(".serie-done");
    if (hecha) {
      hecha.remove();
      contar(li.closest(".gym-ex"), -1);
    }
    li.classList.remove("hecha", "en-cola");
    li.classList.add("pend");
    $("gym-fin").hidden = true;
    li.closest(".gym-ex").open = true;
    var f = li.querySelector("form");
    if (f) f.hidden = false;
  }

  document.addEventListener("submit", function (ev) {
    var f = ev.target;
    if (!f.classList || !f.classList.contains("serie-form")) return;
    ev.preventDefault();
    var li = f.closest("li");
    var art = f.closest(".gym-ex");
    var p = leerForm(f);
    prepararAudio();
    marcar(li, p, "enviando");
    seguir(art);
    var seg = parseInt(art && art.getAttribute("data-rest"), 10) || 90;
    descanso(seg, art ? art.getAttribute("data-name") : "");
    enviar(p).then(function (res) {
      if (res.estado === "ok") { marcar(li, p, ""); return; }
      if (res.estado === "rechazada") {
        desmarcar(li);
        parar();
        avisarError(res.error);
        return;
      }
      encolar(p);
      marcar(li, p, "cola");
    });
  });

  // Al cargar, las series que esperan en la cola ocupan su fila (el servidor
  // aún no las tiene).
  function marcarCola() {
    var arts = document.querySelectorAll(".gym-ex");
    leerCola().forEach(function (p) {
      for (var i = 0; i < arts.length; i++) {
        if (arts[i].getAttribute("data-key") !== p.key) continue;
        var li = arts[i].querySelector("li.pend");
        if (li) marcar(li, p, "cola");
        if (li && arts[i].open) seguir(arts[i]);
        return;
      }
    });
  }

  // ---- Calentamiento y movilidad ----
  // No cuenta ni se manda: lo marcado se recuerda ese día, en este navegador y con esta cuenta.

  var CALIENTA = "entreno-calienta:", DIA = raiz.getAttribute("data-dia");
  var calienta = $("calienta"), movilidad = $("movilidad"), marcados = [];

  function leerMarcados() {
    try {
      Object.keys(localStorage).forEach(function (k) {
        if (k.indexOf(CALIENTA) === 0 && JSON.parse(localStorage.getItem(k)).dia !== DIA) localStorage.removeItem(k);
      });
      marcados = JSON.parse(localStorage.getItem(CALIENTA + USUARIO) || "{}").pasos || [];
    } catch (e) { /* sin almacenamiento: mientras dure la página */ }
  }

  function recordarPaso(id, si) {
    marcados = marcados.filter(function (x) { return x !== id; });
    if (si) marcados.push(id);
    try {
      localStorage.setItem(CALIENTA + USUARIO, JSON.stringify({ dia: DIA, pasos: marcados }));
    } catch (e) { /* sin almacenamiento */ }
  }

  // pintarPasos dice cuántos van de una lista, y si están todos.
  function pintarPasos(lista) {
    var pasos = [].slice.call(lista.querySelectorAll("[data-paso]")), cuenta = lista.querySelector(".gym-n");
    var n = pasos.filter(function (p) { return p.checked; }).length, todos = n === pasos.length;
    if (!lista.texto) lista.texto = cuenta.textContent;
    cuenta.textContent = n ? n + "/" + pasos.length : lista.texto;
    lista.classList.toggle("hecho", todos);
    return todos;
  }

  // empezar pliega el calentamiento y abre el primer ejercicio sin acabar.
  function empezar() {
    var art = document.querySelector(".gym-ex:not(.hecho)");
    calienta.open = false;
    if (art) art.open = true;
    return art;
  }

  function irAlPrimero() {
    var art = empezar();
    if (!art) return;
    art.scrollIntoView({ block: "start" });
    art.querySelector("summary").focus({ preventScroll: true });
  }

  function prepararCalienta() {
    leerMarcados();
    [].forEach.call(document.querySelectorAll("[data-paso]"), function (p) {
      p.checked = marcados.indexOf(p.getAttribute("data-paso")) >= 0;
    });
    document.addEventListener("change", function (ev) {
      var id = ev.target.getAttribute("data-paso");
      if (!id) return;
      recordarPaso(id, ev.target.checked);
      if (calienta && calienta.contains(ev.target) && pintarPasos(calienta)) irAlPrimero();
      if (movilidad && movilidad.contains(ev.target) && pintarPasos(movilidad)) movilidad.open = false;
    });
    if (movilidad && pintarPasos(movilidad)) movilidad.open = false;
    if (!calienta) return;
    // Ya acabado, saltado o con series que aún esperan en la cola: no se vuelve a abrir.
    if ((pintarPasos(calienta) || marcados.indexOf("empezar") >= 0 || document.querySelector(".serie.hecha")) && calienta.open) empezar();
    if ($("empezar")) $("empezar").addEventListener("click", function (ev) {
      ev.preventDefault();
      recordarPaso("empezar", true);
      irAlPrimero();
    });
  }

  // ---- Descanso ----

  var fin = 0, tic = null, cierre = null, nombre = "";
  var barra = $("descanso"), reloj = $("descanso-t"), aviso = $("descanso-aviso");

  function mmss(s) {
    var m = Math.floor(s / 60), r = s % 60;
    return m + ":" + (r < 10 ? "0" : "") + r;
  }

  function descanso(seg, quien) {
    if (!barra) return;
    nombre = quien || "";
    fin = Date.now() + seg * 1000;
    recordar();
    clearTimeout(cierre);
    barra.classList.remove("acabado");
    barra.hidden = false;
    if (aviso) aviso.textContent = "Descanso de " + mmss(seg);
    clearInterval(tic);
    tic = setInterval(paso, 250);
    paso();
  }

  // El descanso sigue aunque se recargue la página, al corregir una serie.
  function recordar() {
    try {
      if (fin > Date.now()) sessionStorage.setItem("entreno-descanso", JSON.stringify([fin, nombre]));
      else sessionStorage.removeItem("entreno-descanso");
    } catch (e) { /* sin almacenamiento */ }
  }

  function retomar() {
    try {
      var v = JSON.parse(sessionStorage.getItem("entreno-descanso") || "[]");
      var seg = Math.ceil((v[0] - Date.now()) / 1000);
      if (seg > 0) descanso(seg, v[1]);
    } catch (e) { /* nada que retomar */ }
  }

  function paso() {
    var quedan = Math.max(0, Math.ceil((fin - Date.now()) / 1000));
    reloj.textContent = mmss(quedan);
    if (quedan <= 0) terminar();
  }

  function terminar() {
    clearInterval(tic);
    tic = null;
    barra.classList.add("acabado");
    reloj.textContent = "¡Ya!";
    if (aviso) aviso.textContent = "Descanso terminado";
    try { if (navigator.vibrate) navigator.vibrate([250, 120, 250, 120, 500]); } catch (e) {}
    pitar();
    if ("Notification" in window && Notification.permission === "granted" && document.hidden) {
      try {
        new Notification("Descanso terminado", { body: nombre ? "Siguiente serie: " + nombre : "", tag: "entreno-descanso" });
      } catch (e) { /* Android pide service worker: basta con la vibración */ }
    }
    cierre = setTimeout(cerrar, 5000);
  }

  function parar() {
    clearInterval(tic);
    tic = null;
    fin = 0;
    recordar();
    cerrar();
  }

  function cerrar() {
    clearTimeout(cierre);
    if (barra) barra.hidden = true;
  }

  if (barra) {
    $("descanso-mas").addEventListener("click", function () {
      if (!tic) { descanso(15, nombre); return; }
      fin += 15000;
      recordar();
      paso();
    });
    $("descanso-saltar").addEventListener("click", parar);
  }

  // Pitido corto con WebAudio. El contexto se crea al tocar «Hecha» (los
  // navegadores no dejan sonar sin un gesto antes).
  var audio = null;

  function prepararAudio() {
    try {
      var AC = window.AudioContext || window.webkitAudioContext;
      if (!AC) return;
      if (!audio) audio = new AC();
      if (audio.state === "suspended") audio.resume();
    } catch (e) { audio = null; }
  }

  function pitar() {
    if (!audio) return;
    try {
      var t0 = audio.currentTime;
      [0, 0.3].forEach(function (d) {
        var o = audio.createOscillator(), g = audio.createGain();
        o.type = "sine";
        o.frequency.value = 880;
        g.gain.setValueAtTime(0.0001, t0 + d);
        g.gain.exponentialRampToValueAtTime(0.35, t0 + d + 0.02);
        g.gain.exponentialRampToValueAtTime(0.0001, t0 + d + 0.22);
        o.connect(g);
        g.connect(audio.destination);
        o.start(t0 + d);
        o.stop(t0 + d + 0.25);
      });
    } catch (e) {}
  }

  // ---- Pantalla encendida mientras se ve la página ----

  function pedirPantalla() {
    if (!("wakeLock" in navigator) || document.visibilityState !== "visible") return;
    navigator.wakeLock.request("screen").catch(function () {});
  }

  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState !== "visible") return;
    pedirPantalla();
    if (tic) paso();
    vaciar();
  });

  window.addEventListener("online", vaciar);
  setInterval(vaciar, 30000);

  marcarCola();
  prepararCalienta();
  pintarCola();
  retomar();
  pedirPantalla();
  vaciar();
})();
