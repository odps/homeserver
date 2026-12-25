// Comodidades que ninguna página necesita: sin este fichero todo funciona igual.
// Solo se carga en las apps que lo piden (ui.App.JS).
(() => {
  'use strict';

  // Un formulario se manda una vez, aunque se pulse dos: el segundo toque se
  // ignora hasta que llega la página siguiente. El botón no se desactiva, porque
  // perdería el foco y no mandaría su valor.
  const busy = new Map();
  const release = (form) => {
    busy.get(form)?.removeAttribute('aria-busy');
    busy.delete(form);
  };
  document.addEventListener('submit', (e) => {
    const form = e.target;
    if (busy.has(form)) return e.preventDefault();
    if (e.defaultPrevented) return; // lo manda un script de la app
    busy.set(form, e.submitter);
    e.submitter?.setAttribute('aria-busy', 'true');
    setTimeout(release, 15000, form); // si no llega respuesta, se puede repetir
  });
  addEventListener('pageshow', () => [...busy.keys()].forEach(release)); // al volver atrás

  // Escape cierra el menú de cuenta. Tocar fuera ya lo cierra sin esto.
  document.addEventListener('keydown', (e) => {
    const menu = e.key === 'Escape' && document.querySelector('.cuenta[open]');
    if (!menu) return;
    menu.open = false;
    menu.querySelector('summary').focus();
  });
})();
