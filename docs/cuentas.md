# Las cuentas, y cómo volver a entrar

Una cuenta por persona. Con ella se abre el inicio (`/`), con sus apps, y **Mi cuenta**, donde cada uno cambia su contraseña y su código de verificación y ve dónde ha entrado.

## La tuya

Tu cuenta es, además, la única que abre **Administración**. Para eso pide las 6 cifras de tu app de códigos, y las vuelve a pedir pasados 10 minutos.

| Con | Se abre |
| --- | --- |
| Tu usuario, tu contraseña y las 6 cifras, en `/_login` | Todo |
| La contraseña de administración y las mismas 6 cifras, en `/login` | Solo Administración |

La segunda es la puerta de emergencia: funciona aunque el fichero de las cuentas esté roto.

**Guarda fuera del móvil**, donde guardes tus contraseñas o en papel:

- las dos contraseñas;
- los 8 códigos de recuperación. Cada uno vale una vez, en lugar de las 6 cifras. Con las dos puertas valen los mismos. Mi cuenta dice cuántos quedan y hace otros; los de antes dejan de valer;
- lo que ya guardas para las copias, que es lo que abre una copia si se pierde el móvil.

## Llaves de acceso

En Mi cuenta, «Llaves de acceso», cada persona añade su móvil o su PC y desde entonces entra, y confirma que es ella, con la huella, la cara o el PIN del dispositivo. Son una puerta más: la contraseña y el código siguen valiendo, y hay que tener el código activado para añadir una. En `/login` no valen.

**Cómo se añade.** Desde el dispositivo que la va a tener: Mi cuenta, Llaves de acceso, «Añadir este dispositivo», y se pone el dedo. La próxima vez se pulsa «Entrar con llave de acceso». Si la guarda un gestor (Google, iCloud, 1Password…), vale también en los otros dispositivos donde esté ese gestor.

- Quien pueda desbloquear el dispositivo puede entrar en tu cuenta. Por eso, si lo pierdes, hay que [quitar su llave](#no-se-puede-entrar).
- Caben 10 por cuenta, y solo valen en la dirección donde se crearon.
- Con llave se puede entrar o confirmar 20 veces cada 15 minutos. Pasadas, siguen valiendo la contraseña y el código.
- Quitar una cierra las sesiones donde se había usado: las que se abrieron con ella y las que solo se confirmaron. Cerrar una sesión, en cambio, no quita la llave.
- Desactivar una cuenta no las quita: al activarla otra vez, valen.
- **Cambiar tú la contraseña o el código no las quita.** Si alguien ha estado en tu cuenta, mira la lista y quita las que no conozcas. Sí se van todas al quitar el código, con «Nueva contraseña» y «Quitar su código» en Administración, y con `gateway totp` (las de la cuenta que abre Administración) y `gateway cuenta clave`, `sin-codigo`, `vincular`, `desvincular` y `reparar`: es lo que se hace cuando alguien ha perdido el control de su cuenta.

Van cifradas en `~/srv/state/llaves.json`, que entra en la copia de cada noche. El dispositivo se queda la clave secreta: con ese fichero no puede entrar nadie. Qué pasa si se daña está en [Si se pierde un fichero](#si-se-pierde-un-fichero).

## Confirmar para abrir Cartera y Papeles

Un ajuste de cada cuenta en Mi cuenta, **apagado de serie** y solo para quien tiene alguna de las dos: «Pedir confirmación para abrir Cartera y Papeles en la web». Encendido, si hace más de 10 minutos que no se da la llave de acceso o el código, se piden antes de enseñar nada: ni páginas, ni ficheros, ni lo que piden por la API las páginas abiertas. También al llegar con «Abrir en la web» desde la app, que antes se saltaba la huella.

- Hace falta el código de verificación. Si se quita, el ajuste se queda en pausa hasta que se active otra vez. Para encenderlo o apagarlo también hay que confirmar.
- Usar la app no alarga los 10 minutos. Un formulario que se envía pasado ese rato no se pierde: se pide el código y sigue, también el de añadir un papel si no lleva ningún fichero. Con un fichero no se puede: lo dice, y al confirmar se vuelve al formulario, vacío.
- **No protege** lo que ya esté en pantalla, ni una página que se acabe de dejar: Chrome la guarda hasta 3 minutos y «atrás» la enseña sin pedírsela al servidor. Tampoco lo que se le pregunte a Talia, ni lo que nombren los avisos y la Agenda. Los tokens (la app del móvil, un agente) entran como siempre: la app lleva su propio bloqueo.

Va en `~/srv/state/gateway-confirmar.json`: qué cuentas lo tienen, sin nada secreto. Se olvida solo al borrar la cuenta. Si no se entiende, se pide a todas las que tengan código; borrar el fichero lo apaga para todas. Una versión anterior no lo mira ni lo toca, y al volver aquí sigue como estaba.

## Móviles con la app

La app para Android abre tu cuenta sin contraseña. Se descarga en `/descargas/`, y hay un enlace en el inicio y en Mi cuenta.

**Cómo se une un móvil.** Desde él, abre `/descargas/`, instala la app y toca «Abrir la app». La app pregunta si une el móvil: se entra en la cuenta, se da el código y se dice que sí. Hace falta tener el código activado. Desde entonces no pide nada, y lo que abre en el navegador va con la sesión puesta, menos lo delicado, que sigue pidiendo el código. Si en ese navegador está abierta la cuenta de otra persona, antes pregunta si se cambia.

- Lo que abre tu cuenta es una clave que el móvil guarda y no deja salir. Quien pueda desbloquearlo puede abrir tus apps.
- Mi cuenta, «Móviles con la app», dice cuáles hay y cuándo se usaron. «Quitar» vale al momento, y cierra las sesiones que hubiera abierto en el navegador.
- Caben 10 por cuenta. Uno que pasa 90 días sin usarse se quita solo. Si reinstalas la app, o la desvinculas sin conexión, al unirlo sale otra vez, con un «(2)»: quita el que no se haya usado hoy.
- **«Cerrar las demás» no los quita**, y cambiar tú la contraseña o el código, tampoco. Se van en los mismos casos que las [llaves de acceso](#llaves-de-acceso): al quitar el código, con «Nueva contraseña»… En una cuenta desactivada no valen: la app borra lo suyo en cuanto se conecta, y hay que unirlo otra vez.
- Los [avisos en la app](avisos.md#los-de-la-app-de-android) van con el móvil: al quitarlo dejan de salir en él.
- La app solo puede usar la API. Su permiso no abre páginas, ni el MCP, ni el calendario.
- El [chat con el asistente](asistente.md#en-la-app-de-android) solo sale en los móviles de la cuenta que lo tiene unido. Al unir un móvil a otra cuenta se borra antes lo que quedara de la anterior, también lo que no se había mandado.

**Si pierdes el móvil**, quítalo ahí desde otro dispositivo. La app borra lo que tenga guardado la próxima vez que se conecte; si no se conecta, lo que ya había bajado (el digest, los avisos) sigue en él, detrás de su bloqueo de pantalla. Si tenía también una llave de acceso o una sesión del navegador, [quítalas](#no-se-puede-entrar).

Van cifrados en `~/srv/state/dispositivos.json`, que entra en la copia de cada noche. Ahí solo están las claves públicas: con ese fichero no puede entrar nadie. Los permisos que usa la app duran media hora y no se guardan: al reiniciar la pasarela, pide otro sola.

## Llevarte tus datos

En Mi cuenta, Exportar mis datos: un ZIP con un fichero de texto (JSON) por app, solo con lo tuyo. Pide el código o la llave si hace más de diez minutos que los diste, y sin código activado no se puede; es la misma página que confirma para abrir Cartera y Papeles, así que con ese ajuste encendido tampoco salen sin confirmar. Queda apuntado en la auditoría y llega un aviso.

- El ZIP va sin contraseña. Guárdalo donde solo lo veas tú, y bórralo cuando no te haga falta.
- `LEEME.txt` dice cuántas filas hay de cada app. Si una no ha contestado, sale `FALTA-<app>.txt`: pídela sola dentro de un rato.
- Si algo se corta a medias, la descarga falla. Si el ZIP se abre, está entero.
- No van los ficheros (fotos de Entreno, archivos de Papeles, libros), que se descargan en su app, ni ninguna contraseña. Dossier exporta lo suyo en sus ajustes. Las notas de Talia y la conversación son de la cuenta que tiene puesta el asistente.

No es una copia de seguridad: no se puede volver a meter.

## Las de los demás

Se crean en Administración, Cuentas, con las apps que tendrá cada una. La contraseña temporal sale una sola vez. El código de verificación lo activa cada persona en Mi cuenta. Si alguien pierde su contraseña o su código, ahí están «Nueva contraseña» y «Quitar su código».

Borrar una cuenta cierra sus sesiones y anula sus tokens, pero no borra lo que tenía en las apps. Por eso su nombre no se puede dar a otra persona: solo se vuelve a usar marcando «Es la misma persona».

Con «Entradas desde un dispositivo nuevo…», en Avisos, llega un [aviso](avisos.md) cuando alguien entra desde un navegador que no conoce, o cambia una contraseña o un código. Si no has sido tú: Mi cuenta, «Cerrar las demás», cambia la contraseña y quita las llaves de acceso y los móviles con la app que no conozcas. También llega uno cuando se une un móvil a una cuenta.

## No se puede entrar

Primero, lo que se arregla desde el navegador:

| Qué pasa | Qué hacer |
| --- | --- |
| Has perdido la app de códigos | «No tengo el código» y uno de recuperación. Después, Mi cuenta, Código de verificación, «Cambiar» |
| Has perdido un dispositivo con una llave de acceso | Desde otro: Mi cuenta, Llaves de acceso, y «Quitar» en la suya, que también cierra sus sesiones. Si no sabes cuál es, quítalas todas y añade otra vez las de los que tienes. En «Dónde has entrado», cierra lo que quede suyo |
| Has perdido un móvil con la app | Desde otro dispositivo: Mi cuenta, Móviles con la app, y «Quitar» en el suyo |
| La app dice que el móvil no puede demostrar que es el suyo | En la app, «Desvincular este móvil», y únelo otra vez |
| «Esa llave de acceso no vale aquí» | Entra con tu contraseña y el código. Borra la llave del dispositivo y añádela otra vez |
| Has olvidado la contraseña de tu cuenta | Entra por `/login` y, en Administración, Cuentas, pide otra. Cópiala antes de salir de esa página: al pedirla se cierran tus sesiones, también esa |
| «Demasiados intentos» | Espera los minutos que dice. Lo que ya estaba abierto sigue abierto |
| Ningún código vale | Compara la hora que dice la página con la de verdad: el reloj del móvil está mal. Entra con uno de recuperación y corrígelo |
| «Las cuentas necesitan una reparación» | Entra por `/login`: Administración, Seguridad, «Reparar las cuentas» |

Lo demás se escribe en el móvil, en Termux o por SSH. Vale al momento, sin reiniciar nada, salvo donde se dice:

| Qué pasa | Qué escribir, detrás de `~/srv/current/bin/` |
| --- | --- |
| Ni la app de códigos ni los de recuperación | `gateway totp`: enseña otra clave y otros 8 códigos |
| Lo mismo, en la cuenta de otra persona | `gateway cuenta sin-codigo <usuario>` |
| Has olvidado la contraseña de una cuenta | `gateway cuenta clave <usuario>`: enseña una temporal |
| Has olvidado la de `/login` | `gateway passwd`, y `sv restart $PREFIX/var/service/gateway` |
| Tu cuenta no abre Administración | `gateway cuenta vincular <usuario>`. Quién la abre ahora: `gateway cuenta lista` |
| Las cuentas están rotas y `/login` tampoco va | `gateway cuenta reparar` |

### Lo has perdido todo

Sin contraseñas, sin códigos y sin nada abierto, pero con el móvil delante. En Termux:

```bash
~/srv/current/bin/gateway cuenta lista            # cuál es tu usuario
~/srv/current/bin/gateway cuenta clave <usuario>  # contraseña temporal
~/srv/current/bin/gateway totp                    # otra clave para la app de códigos, y 8 de recuperación
```

Entra con las tres cosas y cambia la contraseña en Mi cuenta. Quien tenga ese móvil desbloqueado puede hacer lo mismo: es la llave de todo, y por eso va con bloqueo de pantalla.

**Si lo que falta es el móvil**, lo que hay que recuperar es una copia: `go run ./cmd/copias` en el PC. Las cuentas, sus códigos y sus claves van dentro, así que al restaurarla se entra como antes. Pero vuelve también lo que habías quitado después de esa copia:

- Los códigos de recuperación que gastaste: haz otros.
- **Las llaves de acceso y los móviles con la app que quitaste, también los del móvil perdido**, y las sesiones que cerraste. Mira Mi cuenta, Llaves de acceso y Móviles con la app, y quita los que no toquen; después, «Cerrar las demás». Ante la duda, `gateway cuenta clave <usuario>` y `gateway totp`, que se las llevan todas.

### Si se pierde un fichero

**`~/srv/env/clave-cuentas`** cifra los códigos de verificación de las cuentas, salvo el de la que abre Administración, que va en `gateway.env`. Sin ella, esas personas solo entran con uno de recuperación. Restáurala de una copia o, si no se puede, `gateway cuenta sin-codigo` con cada una, y que lo activen otra vez. No se crea otra clave mientras haya códigos cifrados con la perdida.

**`~/srv/state/gateway-accounts.json`** dice qué cuentas tienen código y cuál abre Administración. La pasarela no lo rehace sola, porque dejaría cuentas sin código sin que nadie lo supiera: lo dice y espera. Lo mejor es restaurarlo de una copia. «Reparar» lo hace de nuevo: vuelve a unir la única cuenta de administrador activa, las demás se quedan sin código, y dice cuáles. El fichero estropeado se aparta, no se borra. Si falta también `gateway-users.json`, primero hay que restaurar ese: sin él no repara nada.

**`~/srv/state/llaves.json`** son las llaves de acceso. Si no se entiende, la pasarela lo aparta (`llaves.json.roto-…`), llega un aviso y se entra con contraseña y código. Nadie se queda fuera ni se cierra ninguna sesión: basta con añadirlas otra vez, y borrar del dispositivo las de antes. Lo mismo si se pierde `~/srv/env/clave-datos`, que es la clave que lo cifra. Si esa clave está dañada, el fichero no se toca: restáurala de una copia y las llaves vuelven a valer.

**`~/srv/state/dispositivos.json`** son los móviles con la app. Si no se entiende, llega un aviso y las apps esperan, sin borrar nada: restáuralo de una copia y siguen como estaban. Si no se puede, desvincula y une otra vez cada móvil. Al unir el primero, el fichero dañado se aparta (`dispositivos.json.roto-…`) y los demás móviles quedan fuera. Si el fichero falta, también: hay que unirlos otra vez.

**`~/srv/state/gateway-users.json`** son los usuarios, sus contraseñas y sus apps. Sin él nadie abre sus apps, y no se puede rehacer: restáuralo de una copia y todo sigue como estaba, sin reiniciar nada. Mientras tanto se entra en Administración por `/login`.

## Al volver a una versión anterior

### A la de antes de la app para Android

`dispositivos.json` se queda como está, y al volver aquí los móviles valen otra vez sin tocar nada, con las mismas excepciones que las llaves: los de una cuenta cuya contraseña o cuyo código hayan cambiado allí se quitan.

Mientras tanto la app no puede entrar: enseña lo último que bajó y dice que el servidor no responde, sin borrar nada. Lo que se marque o se guarde espera en la app, y sale al volver aquí. Las sesiones que hubiera abierto en el navegador siguen allí, pero piden el código para lo delicado; al volver aquí se cierran, porque aquella versión no guarda de qué móvil son. Allí los móviles no se pueden ver ni quitar: si has perdido uno, quítalo al volver.

### A la de antes de las llaves de acceso

No se rompe nada: `llaves.json` se queda como está. Allí se entra con contraseña y código, y una sesión abierta con llave sigue abierta, pero pide el código para lo delicado. Allí tampoco se pueden ver ni quitar.

Al volver aquí las llaves valen otra vez, salvo las de una cuenta cuya contraseña o cuyo código hayan cambiado allí, aunque fuera su dueño: esas se quitan y hay que añadirlas de nuevo. Si allí has cerrado las sesiones de un móvil perdido, quita aquí su llave.

### A la de antes de las cuentas únicas

Es la que tiene el panel en `/`. No se pierde nada: la contraseña del panel, el código y las cuentas son los mismos. Allí los códigos de recuperación nuevos, de 16 letras, no caben en la casilla: se entra con la app de códigos o con `gateway totp`. El código que tengan las demás cuentas no se pide allí, y sigue puesto al volver aquí.

Los ficheros y las decisiones, en el [ADR 4](adr/004-cuentas-en-ficheros-e-identidad-firmada.md).
