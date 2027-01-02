// El botón «Copiar» de /ia. Sin este fichero el texto se selecciona y se copia a mano.
(() => {
  'use strict';
  const button = document.getElementById('copiar');
  const text = document.getElementById('texto-ia');
  const said = document.getElementById('copiado');
  if (!button || !text) return;
  button.hidden = false;
  button.addEventListener('click', async () => {
    let ok = true;
    try {
      await navigator.clipboard.writeText(text.value);
    } catch { // sin permiso, o un navegador que no lo tiene
      text.select();
      ok = document.execCommand('copy');
    }
    said.textContent = '';
    setTimeout(() => { said.textContent = ok ? 'Copiado.' : 'No se ha podido: el texto está seleccionado, cópialo tú.'; }, 50); // para que se oiga otra vez
  });
})();
