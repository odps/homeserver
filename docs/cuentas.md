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

## Las de los demás

Se crean en Administración, Cuentas, con las apps que tendrá cada una. La contraseña temporal sale una sola vez. El código de verificación lo activa cada persona en Mi cuenta. Si alguien pierde su contraseña o su código, ahí están «Nueva contraseña» y «Quitar su código».

Borrar una cuenta cierra sus sesiones y anula sus tokens, pero no borra lo que tenía en las apps. Por eso su nombre no se puede dar a otra persona: solo se vuelve a usar marcando «Es la misma persona».

Con «Entradas desde un dispositivo nuevo…», en Avisos, llega un [aviso](avisos.md) cuando alguien entra desde un navegador que no conoce, o cambia una contraseña o un código. Si no has sido tú: Mi cuenta, «Cerrar las demás», y cambia la contraseña.

## No se puede entrar

Primero, lo que se arregla desde el navegador:

| Qué pasa | Qué hacer |
| --- | --- |
| Has perdido la app de códigos | «No tengo el código» y uno de recuperación. Después, Mi cuenta, Código de verificación, «Cambiar» |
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

**Si lo que falta es el móvil**, lo que hay que recuperar es una copia: `go run ./cmd/copias` en el PC. Las cuentas, sus códigos y sus claves van dentro, así que al restaurarla se entra como antes. Los códigos de recuperación que gastaste después de esa copia vuelven a valer: haz otros.

### Si se pierde un fichero

**`~/srv/env/clave-cuentas`** cifra los códigos de verificación de las cuentas, salvo el de la que abre Administración, que va en `gateway.env`. Sin ella, esas personas solo entran con uno de recuperación. Restáurala de una copia o, si no se puede, `gateway cuenta sin-codigo` con cada una, y que lo activen otra vez. No se crea otra clave mientras haya códigos cifrados con la perdida.

**`~/srv/state/gateway-accounts.json`** dice qué cuentas tienen código y cuál abre Administración. La pasarela no lo rehace sola, porque dejaría cuentas sin código sin que nadie lo supiera: lo dice y espera. Lo mejor es restaurarlo de una copia. «Reparar» lo hace de nuevo: vuelve a unir la única cuenta de administrador activa, las demás se quedan sin código, y dice cuáles. El fichero estropeado se aparta, no se borra. Si falta también `gateway-users.json`, primero hay que restaurar ese: sin él no repara nada.

**`~/srv/state/gateway-users.json`** son los usuarios, sus contraseñas y sus apps. Sin él nadie abre sus apps, y no se puede rehacer: restáuralo de una copia y todo sigue como estaba, sin reiniciar nada. Mientras tanto se entra en Administración por `/login`.

## Al volver a la versión anterior a las cuentas únicas

Es la que tiene el panel en `/`. No se pierde nada: la contraseña del panel, el código y las cuentas son los mismos. Allí los códigos de recuperación nuevos, de 16 letras, no caben en la casilla: se entra con la app de códigos o con `gateway totp`. El código que tengan las demás cuentas no se pide allí, y sigue puesto al volver aquí.

Los ficheros y las decisiones, en el [ADR 4](adr/004-cuentas-en-ficheros-e-identidad-firmada.md).
