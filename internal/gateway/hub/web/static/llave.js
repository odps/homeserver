// Las llaves de acceso: entrar, confirmar que es él y añadir una. Pide el reto al pulsar, se
// lo da al navegador y manda el formulario de siempre con la respuesta en un campo oculto.
// Sin este fichero, o en un navegador que no las admite, los botones no se ven y se entra con
// la contraseña y el código.
//
// Cada [data-llave] dice para qué es (entrar, confirmar, alta) y dónde se pide el reto, que
// llega como en la norma, con los bytes en base64url: {challenge, rpId, allowCredentials,
// excludeCredentials, user: {id, name, displayName}}.
(() => {
  'use strict';
  const cajas = [...document.querySelectorAll('[data-llave]')];
  if (!window.PublicKeyCredential || !navigator.credentials) {
    for (const p of document.querySelectorAll('[data-llave-no]')) p.hidden = false;
    for (const c of cajas) c.remove(); // y el hueco que le guarda la hoja
    return;
  }

  const PLAZO = 4 * 60 * 1000; // el reto vale 5 minutos

  const bytes = (s) => Uint8Array.from(atob(s.replaceAll('-', '+').replaceAll('_', '/')), (c) => c.charCodeAt(0));
  const texto = (b) => btoa(Array.from(new Uint8Array(b), (n) => String.fromCharCode(n)).join('')).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '');
  const cuales = (list) => (list || []).map((c) => ({ type: 'public-key', id: bytes(c.id), ...(c.transports?.length && { transports: c.transports }) }));

  // Mal es un fallo que ya se sabe explicar; con enlace, el sitio por el que se sigue.
  class Mal extends Error {
    constructor(dice, href, enlace) {
      super(dice);
      Object.assign(this, { href, enlace });
    }
  }

  const pideReto = async (caja, signal) => {
    const { llave: para, reto, entrar } = caja.dataset;
    let r;
    try {
      r = await fetch(`${reto}?para=${para}`, { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store', signal });
    } catch (e) {
      if (signal.aborted) throw e;
      throw new Mal('Sin conexión. Prueba otra vez.');
    }
    if (r.type === 'opaqueredirect' || r.status === 401) throw new Mal('Tu sesión se ha cerrado.', entrar, 'Entrar');
    // Ha pasado el rato de la confirmación: esta misma página la vuelve a pedir.
    if (r.status === 403 && para === 'alta') throw new Mal('Ha pasado un rato: confirma otra vez que eres tú.', location.pathname, 'Confirmar');
    if (r.status === 409) { // la cuenta ha cambiado desde que se abrió la página
      if (para === 'alta') {
        const { error } = await r.json().catch(() => ({}));
        throw new Mal(error ? `${error[0].toUpperCase()}${error.slice(1)}.` : 'Tu cuenta ha cambiado.', location.pathname, 'Seguir');
      }
      throw new Mal('Ya no tienes ninguna llave que valga aquí. Escribe el código.');
    }
    if (r.status === 429) throw new Mal('Demasiados intentos. Prueba dentro de un rato.');
    if (!r.ok) throw new Mal('El servidor no puede ahora. Prueba dentro de un rato.');
    try {
      return await r.json();
    } catch (e) {
      if (signal.aborted) throw e;
      throw new Mal('Sin conexión. Prueba otra vez.');
    }
  };

  const nueva = async (o, signal) => {
    // Antes de crearla: si no, quedaría en el dispositivo una que el servidor no conoce.
    if (!window.AuthenticatorAttestationResponse?.prototype.getAuthenticatorData) throw new Mal('Este navegador es antiguo para añadirla. Actualízalo y prueba otra vez.');
    const c = await navigator.credentials.create({ signal, publicKey: {
      challenge: bytes(o.challenge),
      rp: { id: o.rpId, name: 'homeserver' },
      user: { id: bytes(o.user.id), name: o.user.name, displayName: o.user.displayName || o.user.name },
      pubKeyCredParams: [{ type: 'public-key', alg: -7 }, { type: 'public-key', alg: -257 }],
      excludeCredentials: cuales(o.excludeCredentials),
      // Que se guarde en el dispositivo con su cuenta: se entra sin escribir el usuario.
      authenticatorSelection: { residentKey: 'required', requireResidentKey: true, userVerification: 'required' },
      hints: ['client-device'],
      attestation: 'none',
      timeout: PLAZO,
    } });
    return {
      id: texto(c.rawId),
      clientDataJSON: texto(c.response.clientDataJSON),
      authenticatorData: texto(c.response.getAuthenticatorData()),
      transports: c.response.getTransports?.() || [],
    };
  };

  const firma = async (o, signal) => {
    const c = await navigator.credentials.get({ signal, publicKey: {
      challenge: bytes(o.challenge), rpId: o.rpId, allowCredentials: cuales(o.allowCredentials), userVerification: 'required', timeout: PLAZO,
    } });
    const { clientDataJSON, authenticatorData, signature, userHandle } = c.response;
    return {
      id: texto(c.rawId),
      clientDataJSON: texto(clientDataJSON),
      authenticatorData: texto(authenticatorData),
      signature: texto(signature),
      // Con la lista de llaves dada, el dispositivo puede no decir de quién es.
      ...(userHandle?.byteLength && { userHandle: texto(userHandle) }),
    };
  };

  // sinBloqueo: el dispositivo no tiene con qué comprobar a la persona.
  const sinBloqueo = async () => {
    try {
      return !(await PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable());
    } catch {
      return false;
    }
  };

  const porque = async (e, para, tarde) => {
    if (e instanceof Mal) return e;
    const alta = para === 'alta';
    // El navegador da el mismo error al cancelar, al agotarse el tiempo y si no hay ninguna.
    if (tarde) return new Mal('Se ha agotado el tiempo. Prueba otra vez.');
    switch (e.name) {
      case 'InvalidStateError':
        if (alta) return new Mal('Este dispositivo ya tiene una llave de tu cuenta.');
        break;
      case 'ConstraintError':
      case 'NotAllowedError':
        if (alta && (e.name === 'ConstraintError' || await sinBloqueo())) {
          return new Mal('No se ha añadido. Este dispositivo necesita un bloqueo de pantalla o un PIN: ponlo en sus ajustes y vuelve.');
        }
        return new Mal({
          alta: 'No se ha añadido ninguna llave. Puedes probar otra vez.',
          entrar: 'No se ha usado ninguna llave. Prueba otra vez o entra con tu contraseña.',
          confirmar: 'No se ha usado ninguna llave. Prueba otra vez o escribe el código.',
        }[para]);
      case 'SecurityError':
        return new Mal('Las llaves de acceso no funcionan en esta dirección.');
      case 'NotSupportedError':
        return new Mal('Este dispositivo no admite llaves de acceso.');
    }
    return new Mal('El navegador no ha podido usar la llave. Prueba otra vez.');
  };

  for (const caja of cajas) {
    const form = caja.closest('form');
    const boton = caja.querySelector('button');
    const campo = caja.querySelector('input[type=hidden][data-llave-campo]');
    const estado = caja.querySelector('[role=status]');
    const codigo = form.querySelector('.codigo');
    const para = caja.dataset.llave;
    let marcha = null; // lo que está a medias, para poder pararlo
    let espera = 0; // enviado, y sin respuesta todavía

    const dice = (frase, href, enlace) => {
      estado.textContent = frase;
      if (!href) return;
      const a = document.createElement('a');
      a.href = href;
      a.textContent = enlace;
      estado.append(' ', a);
    };
    // El botón se desactiva sin «disabled», que le quitaría el foco.
    const ocupa = (si) => {
      for (const a of ['aria-busy', 'aria-disabled']) si ? boton.setAttribute(a, 'true') : boton.removeAttribute(a);
    };
    const suelta = () => {
      marcha?.abort();
      marcha = null;
      clearTimeout(espera);
      campo.value = '';
      form.noValidate = false;
      if (codigo) codigo.disabled = false;
      ocupa(false);
    };

    boton.addEventListener('click', async () => {
      if (boton.hasAttribute('aria-busy')) return;
      const mia = marcha = new AbortController();
      let tarde = false;
      const reloj = setTimeout(() => { tarde = true; mia.abort(); }, PLAZO);
      ocupa(true);
      dice('');
      try {
        const reto = await pideReto(caja, mia.signal);
        const v = await (para === 'alta' ? nueva : firma)(reto, mia.signal);
        if (marcha !== mia) return;
        marcha = null;
        campo.value = JSON.stringify(v);
        // El código sobra: ni se exige ni se manda. requestSubmit pasa por hs.js, que así no
        // deja mandarlo dos veces.
        form.noValidate = true;
        if (codigo) codigo.disabled = true;
        form.requestSubmit();
        espera = setTimeout(suelta, 15000); // lo mismo que hs.js: si no llega respuesta, se puede repetir
      } catch (e) {
        if (marcha !== mia) return; // se ha ido a otra página, o ha enviado el código
        const m = await porque(e, para, tarde);
        if (marcha !== mia) return;
        suelta();
        dice(m.message, m.href, m.enlace);
      } finally {
        clearTimeout(reloj);
      }
    });
    // Si mientras tanto manda el código, la llave ya no hace falta.
    form.addEventListener('submit', () => { if (marcha) suelta(); });
    // Al irse, por si se vuelve atrás: la página está como nueva y no guarda la respuesta.
    addEventListener('pagehide', suelta);

    campo.value = ''; // Firefox repone los campos al recargar
    caja.hidden = false;
    if (para !== 'confirmar') continue;
    // La llave va primero; con un código mal, o si ya se ha tocado la página, el foco se queda
    // en el código.
    if (!codigo.value && !codigo.hasAttribute('aria-invalid') && !navigator.userActivation?.hasBeenActive) boton.focus({ preventScroll: true });
    // Quien escribe las cifras, o las pega, sin mirar dónde está el foco: van a su casilla.
    boton.addEventListener('keydown', (e) => {
      const pega = (e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'v';
      if (!codigo.disabled && (pega || /^\d$/.test(e.key) && !e.ctrlKey && !e.metaKey && !e.altKey)) codigo.focus();
    });
  }
})();
