// «Unir este móvil» vuelve solo a la app. Si el navegador no la abre, esta página se queda
// como estaba: al rato se ofrece un enlace, que siempre puede. Sin JavaScript, se pulsa otra vez.
(() => {
  'use strict';
  const form = document.querySelector('[data-vincular]');
  const otra = form && form.querySelector('[data-vuelve]');
  if (!otra) return;
  form.addEventListener('submit', () => setTimeout(() => { otra.hidden = false; }, 1500));
})();
