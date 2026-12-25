// Prueba de conexión larga (internal/gateway/flujo_prueba.go). Cuenta lo que llega,
// los cortes, los números perdidos y la espera más larga entre dos eventos: si
// algo guarda los eventos en un búfer, llegan a ráfagas y esa espera crece.
const caja = document.getElementById("prueba");
const salida = document.getElementById("resultado");
const empezar = document.getElementById("empezar");
const copiar = document.querySelector("[data-copiar]");
const latido = Number(caja.dataset.latido);

empezar.addEventListener("click", async () => {
  empezar.disabled = true;
  copiar.hidden = true;
  const inicio = Date.now();
  let recibidos = 0, ultimo = 0, total = "?", perdidos = 0, repetidos = 0, cortes = 0, ocultaciones = 0;
  let previo = 0, espera = 0, estado = "conectando";

  const pinta = () => {
    const s = Math.round((Date.now() - inicio) / 1000);
    salida.textContent = `${estado} · ${Math.floor(s / 60)} min ${s % 60} s · recibidos ${recibidos} (último ${ultimo}/${total})` +
      ` · perdidos ${perdidos} · repetidos ${repetidos} · cortes ${cortes} · espera máxima ${(espera / 1000).toFixed(1)} s (normal: ${latido} s)` +
      ` · página oculta ${ocultaciones} veces`;
  };
  const reloj = setInterval(pinta, 1000);

  // Sin pantalla encendida, el navegador para la página y la prueba no vale.
  let bloqueo;
  const despierta = async () => {
    try {
      bloqueo = await navigator.wakeLock.request("screen");
    } catch {
      // No lo permite: hay que dejar la pantalla encendida a mano.
    }
  };
  const visible = () => {
    if (document.hidden) ocultaciones++;
    else despierta();
  };
  document.addEventListener("visibilitychange", visible);
  despierta();

  // La marca identifica esta prueba: al reconectar sustituye a la conexión vieja.
  const marca = Math.random().toString(36).slice(2);
  const es = new EventSource(`${caja.dataset.ruta}?prueba=${marca}`);
  const acaba = (texto) => {
    es.close();
    clearInterval(reloj);
    document.removeEventListener("visibilitychange", visible);
    bloqueo?.release();
    estado = texto;
    pinta();
    empezar.disabled = false;
    copiar.hidden = false;
  };
  es.onopen = () => { estado = "conectado"; pinta(); };
  es.onmessage = (e) => {
    const ahora = Date.now();
    if (previo) espera = Math.max(espera, ahora - previo);
    previo = ahora;
    const n = Number(e.lastEventId);
    total = e.data.split("/")[1];
    recibidos++;
    if (n > ultimo + 1) perdidos += n - ultimo - 1;
    if (n <= ultimo) repetidos++;
    ultimo = Math.max(ultimo, n);
    pinta();
  };
  es.addEventListener("fin", () => acaba("TERMINADA"));
  es.onerror = () => {
    if (es.readyState === EventSource.CLOSED) {
      // Si el corte cae justo tras el último número, el servidor responde 204.
      acaba(String(ultimo) === total ? "TERMINADA" : "PARADA: el servidor no acepta la conexión (¿sesión caducada o dos pruebas abiertas?)");
      return;
    }
    cortes++;
    estado = "reconectando";
    pinta();
  };
});

copiar.addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(salida.textContent);
    copiar.textContent = "Copiado";
  } catch {
    getSelection().selectAllChildren(salida);
  }
});
