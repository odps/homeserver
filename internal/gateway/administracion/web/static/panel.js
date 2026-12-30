// Administración: refresca cada sección sin recargar la página, pide
// confirmación en las acciones marcadas, copia los secretos recién creados y
// marca en el menú la sección que se está viendo.
// Sin dependencias ni scripts en línea (la CSP los prohíbe).

// El código de verificación vale 10 minutos. Después se deja de pedir nada y se dice, sin
// llevarse a nadie de la página: puede tener un formulario a medias, que además no se
// pierde, porque al mandarlo se pide el código y se repite.
let parado = false;
const para = (texto, boton, href) => {
  if (parado) return;
  parado = true;
  const p = document.createElement("p");
  p.className = "caducado";
  p.setAttribute("role", "status");
  const a = document.createElement("a");
  a.href = href + "?next=" + encodeURIComponent("/administracion/");
  a.className = "button small";
  a.textContent = boton;
  p.append(texto, a);
  document.querySelector(".content").prepend(p);
};
const caduca = () =>
  para("Han pasado 10 minutos: confirma con tu código para seguir viendo datos al día. ", "Escribir el código", "/_confirmar");

// Sin sesión, a entrar. Menos si la página es lo que ha contestado un formulario: puede
// llevar una contraseña o un token que solo están en ella, y recargarla los perdería.
const cerrada = () => {
  if (location.pathname === "/administracion/") return location.reload();
  para("Tu sesión se ha cerrado. Antes de irte, copia lo que solo se enseña una vez. ", "Entrar", "/_login");
};

// Una sección con [data-soon] espera un cambio inminente: se mira cada 3 s. Una plegada no
// pide nada hasta que se abre.
for (const el of document.querySelectorAll("[data-refresh]")) {
  const every = (Number(el.dataset.interval) || 30) * 1000;
  const plegada = el.closest("details");
  const next = () => setTimeout(tick, el.querySelector("[data-soon]") ? 3000 : every);
  const enUso = () => el.contains(document.activeElement) || el.querySelector("details[open]");
  const trae = async () => {
    // No pisar lo que el usuario está escribiendo ni gastar en segundo plano.
    if (parado) return;
    if (!(document.hidden || (plegada && !plegada.open) || enUso())) {
      try {
        const r = await fetch(el.dataset.refresh, { headers: { Accept: "text/html" } });
        if (r.status === 401) return cerrada();
        if (r.status === 403) return caduca();
        const html = await r.text();
        if (r.ok && !enUso()) el.innerHTML = html; // puede haber empezado a escribir mientras llegaba
      } catch {
        // Sin red: se reintenta en el siguiente ciclo.
      }
    }
  };
  const tick = () => trae().then(next);
  plegada?.addEventListener("toggle", trae);
  next();
}

// El ancla está dentro del plegable. Los navegadores de ahora lo abren solos; los demás, así.
const abre = (hash) => {
  const d = hash.length > 1 && document.getElementById(hash.slice(1))?.closest("details.plegada");
  if (d && !d.open) {
    d.open = true;
    d.scrollIntoView();
  }
};
window.addEventListener?.("hashchange", () => abre(location.hash));
document.addEventListener("click", (e) => {
  const a = e.target.closest?.('a[href^="#"]');
  if (a) abre(a.hash);
});
abre(location.hash);

document.addEventListener("submit", (e) => {
  const msg = e.target.dataset.confirm;
  if (msg && !confirm(msg)) e.preventDefault();
});

document.addEventListener("click", async (e) => {
  const copy = e.target.closest("[data-copy]");
  if (copy) {
    const text = document.getElementById(copy.dataset.copy).textContent;
    try {
      await navigator.clipboard.writeText(text);
      copy.textContent = "Copiado";
    } catch {
      // Sin portapapeles (contexto no seguro): se selecciona para copiar a mano.
      getSelection().selectAllChildren(document.getElementById(copy.dataset.copy));
      copy.textContent = "Selecciónalo y cópialo";
    }
  }
});

// El aviso de «hecho» ya se ha visto: que no vuelva a salir al recargar.
if (new URLSearchParams(location.search).has("ok")) {
  history.replaceState(null, "", location.pathname + location.hash);
}

// Menú: resalta la sección visible y, en el móvil, la mantiene a la vista en
// la fila de secciones.
const nav = document.querySelector(".nav");
if (nav && "IntersectionObserver" in window) {
  const links = new Map([...nav.querySelectorAll('a[href^="#"]')].map((a) => [a.hash.slice(1), a]));
  const visible = new Set();
  const cual = new Map(); // el plegable de cada una: cerrado, lo de dentro no se ve nunca
  const mark = (id) => {
    for (const [key, a] of links) {
      if (key === id) a.setAttribute("aria-current", "true");
      else a.removeAttribute("aria-current");
    }
    const a = links.get(id);
    // Solo con el menú en fila (móvil) y sin animación: un scrollTo «smooth»
    // aquí cortaría el desplazamiento suave de la página hacia el ancla.
    if (a && getComputedStyle(nav).flexDirection === "row" && nav.scrollWidth > nav.clientWidth) {
      const left = a.offsetLeft - nav.offsetLeft;
      if (left < nav.scrollLeft || left + a.offsetWidth > nav.scrollLeft + nav.clientWidth) {
        nav.scrollLeft = left - 16;
      }
    }
  };
  const io = new IntersectionObserver((entries) => {
    for (const en of entries) {
      const id = cual.get(en.target);
      if (en.isIntersecting) visible.add(id);
      else visible.delete(id);
    }
    // La primera sección (en orden de la página) que cruza la franja superior.
    const first = [...links.keys()].find((id) => visible.has(id));
    if (first) mark(first);
  }, { rootMargin: "-28% 0px -71% 0px" });
  for (const id of links.keys()) {
    const dentro = document.getElementById(id);
    const sec = dentro?.closest("details") ?? dentro;
    if (!sec) continue;
    cual.set(sec, id);
    io.observe(sec);
  }
  mark(location.hash.slice(1) && links.has(location.hash.slice(1)) ? location.hash.slice(1) : "resumen");
}

// El aviso flotante se va solo al rato, salvo si dice que algo ha fallado. El que ha salido
// en su sitio se queda en él: al tocar el menú hay un ancla, y se pondría a flotar encima de
// lo que se abre.
const flash = document.querySelector(".toast");
if (flash && getComputedStyle(flash).position !== "fixed") {
  flash.classList.add("quieto");
} else if (flash && !flash.classList.contains("error")) {
  setTimeout(() => {
    flash.classList.add("is-leaving");
    setTimeout(() => flash.remove(), 350);
  }, 7000);
}
