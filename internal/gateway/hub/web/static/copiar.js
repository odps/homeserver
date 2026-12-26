// Los botones «Copiar» de la clave y de los códigos de recuperación. Sin JavaScript no
// se ven: se copia a mano, que es lo mismo.
(() => {
  'use strict';
  if (!navigator.clipboard) return;
  for (const b of document.querySelectorAll('[data-copiar]')) {
    b.hidden = false;
    const said = b.textContent;
    b.addEventListener('click', async () => {
      const el = document.getElementById(b.dataset.copiar);
      const items = [...el.querySelectorAll('li')].map((li) => li.textContent);
      try {
        await navigator.clipboard.writeText(items.length ? items.join('\n') : el.textContent.replaceAll(' ', ''));
        b.textContent = 'Copiado';
      } catch {
        getSelection().selectAllChildren(el);
        b.textContent = 'Selecciónalo y cópialo';
      }
      setTimeout(() => { b.textContent = said; }, 4000);
    });
  }
})();
