# Los avisos

Lo que cuentan las apps y el servidor: una cita, un capítulo nuevo, la copia que ha fallado. Los recoge la pasarela en una ronda por minuto (`internal/gateway/alerts.go`), sin IA, para la cuenta elegida en Administración, Avisos.

**No son mensajes del chat.** Un aviso no se guarda en la conversación con el asistente ni lo lee el modelo, y la página del chat no los enseña. Tienen su sitio, `/avisos/`, y su entrada en el inicio.

## Por dónde salen

| Sitio | Qué lleva | Se apaga en |
|---|---|---|
| La bandeja, `/avisos/` | Todo. Se guarda antes de mandar nada | «Enviar avisos», que los apaga todos |
| Los navegadores donde se ha pulsado «Activar» | La notificación, con el texto bajado de aquí | `/avisos/`, «En este navegador» |
| Los móviles con la app donde se han activado | Lo mismo, con sus botones | La app, en Yo, o `/avisos/`, «Quitar» |
| Telegram, con el bot del asistente | El texto entero | «Mandar también por Telegram»: los de las apps y los del servidor, por separado. Vienen encendidos |

En Telegram se ven en la misma conversación que el asistente, aunque él no los lea. Para que no se mezclen, se apagan ahí.

En la bandeja caben 16.000 caracteres de cada aviso y en Telegram, 4.000. Lo que no cabe se quita por el final, con las líneas enteras, y Telegram dice que el resto está en Avisos.

Una app da un aviso por entregado solo si ha podido leerlos y marcarlos todos (`platform/avisos`): si algo falla, o la pasarela deja de esperar, salen en la ronda siguiente. Y la pasarela no los recoge mientras no pueda abrir la clave con la que los guarda. Queda un hueco: si se para justo entre que la app contesta y que ella los guarda, los de esa ronda se pierden.

Con el servidor parado, los recordatorios de Agenda salen tarde si aún sirven: una cita, hasta que empieza; lo de todo el día o un papel, hasta que acaba el día; una tarea, hasta un día después de vencer. Uno de Hábitos vale 2 horas desde la suya.

Lo que no sale se reintenta 2 horas. Ninguno espera a los otros, y sin bot van todos menos Telegram.

## El «Buenos días»

Es el único aviso de la mañana. Lo compone Agenda (`buildSummary`, en `apps/agenda/agenda.go`) y la pasarela lo recoge como los demás. Sale a las 7:45, o a la hora elegida en Agenda, Ajustes; si a esa hora el servidor no estaba, en cuanto vuelve, hasta las 12:00.

| Orden | Secciones | Se quita en |
|---|---|---|
| 1 | Tiempo y lo de hoy | El tiempo, sin ciudad ni dirección en Ajustes |
| 2 | Entreno | No se quita: sale si hay algo |
| 3 | Cartera, Hábitos, Gastos, Casa, Coche, Series y Leer después | Agenda, Ajustes, cada una con su interruptor |
| 4 | Tareas, envíos, cumpleaños y correo | No se quitan: salen si hay algo |
| 5 | Mañana | No se quita: sale si hay algo |
| 6 | Noticias: los titulares del día | Agenda, Ajustes, «Con los titulares del día» |

- Las secciones de las apps vienen encendidas. Se piden a la vez por `POST /interno/hoy`, con 20 segundos como mucho: la que no contesta no sale, y las demás sí.
- Noticias va la última: si el aviso no cabe, se recorta por ahí. No sale en «lo que te queda hoy», lo que contesta el asistente a media tarde.
- Al tocar la notificación se abre la bandeja, que es donde se lee entero.
- Entero se apaga en Agenda, Ajustes. En Administración, «Agenda» apaga también los recordatorios.
- Noticias ya no tiene aviso propio. Los que mandó siguen en la bandeja hasta que cumplan sus 30 días, y lo que quede de él en `avisos.json` y `avisos-estado.json` no se usa.

## Los del navegador

- El push pasa por el servicio del navegador (Google, Mozilla, Microsoft o Apple). Solo lleva el id del aviso, cifrado y siempre del mismo tamaño: ven a qué aparato va y a qué hora. El texto lo baja el service worker (`avisos-sw.js`) con la sesión de la cuenta, y eso no cuenta como usarla.
- Con la sesión caducada dice «Tienes un aviso. Entra para verlo.» Al volver a entrar en ese navegador, siguen activados.
- Se quitan solos al salir, al cerrar esa sesión, al desactivar o borrar la cuenta, si entra otra persona en ese navegador y, de todos a la vez, al cambiar la contraseña. También tras 90 días sin recibir nada. Entre navegadores y móviles son 10 como mucho.
- En iPhone hay que añadir antes la página a la pantalla de inicio.

## Los de la app de Android

- Por el push va lo mismo que al navegador: un id, cifrado y siempre del mismo tamaño. Google ve que ha llegado algo y a qué hora. El texto lo baja la app con su permiso, por `notice.list` o `notice.get`.
- Valen mientras valga el [móvil](cuentas.md#móviles-con-la-app): se quitan al desvincularlo, al quitarlo en Mi cuenta y siempre que deja de valer. Cambiar tú la contraseña no quita ninguno de los dos.
- «Quitar» en `/avisos/` vale hasta que se pulse «Activar» en la app. Ella repite `push.set` cada vez que se abre, con `"renew": true`, y a eso el servidor contesta 409 `push_off`. Si la suscripción se ha perdido por otra causa, `renew` la vuelve a poner. Se apunta en `dispositivos.json`: si no se puede escribir, «Quitar» lo dice y no quita nada.
- **Leído en otro sitio.** Si un aviso mandado a un móvil hace menos de 24 horas se lee, se hace, se pospone o se borra en la web o en otro móvil, en la ronda siguiente le sale un push del mismo tamaño que los demás, con el id vacío, para que quite la notificación; si no puede bajar los avisos, no enseña nada. Uno como mucho, y ninguno si en esa ronda ya le va otro. Lleva urgencia `normal`, y Google la ve: con la de los avisos, `high`, uno que no enseña nada haría que retrasase los siguientes. No se reintenta y no se guarda en disco: si se pierde, la app la quita en su repaso de cada 6 horas. A los navegadores no va, porque enseñarían algo.
- Con `dispositivos.json` ilegible no se quita ninguno ni sale nada: espera hasta 2 horas a que se arregle.
- Si llegan varios muy seguidos, los últimos pueden no sonar: desde Android 15 los calla el móvil, no la app. Se cambia en sus ajustes de notificaciones.
- Si llegan tarde, mira en el log de la pasarela `aviso en el móvil`: dice los segundos entre que se mandó y que la app vino a por él. Sale una línea por cada tanda, y ninguna si tardó más de un día o no vino.

## «Hecho» y «Posponer»

Una app dice qué se puede hacer con cada aviso, con dos campos de `POST /api/avisos`: `"hecho"`, una referencia suya de hasta 100 caracteres, sin datos personales, y `"posponer": true`.

| Aviso | Hecho | Posponer |
|---|---|---|
| Agenda, una tarea | Sí, si no se repite: darla por hecha cerraría la serie entera | Sí |
| Agenda, una cita | No | Sí |
| Hábitos, un hábito | Sí, en el día del aviso aunque ya sea otro. Si es una cantidad, la deja en su meta | Sí |
| Hábitos, el diario | No | Sí |
| Los demás | No | No |

- **Hecho**: la pasarela se lo dice a la app con `POST /api/avisos/hecho` y la referencia, y espera 10 segundos. Repetirlo no cambia nada. Si la app contesta que ya no existe, el aviso queda leído igual. Si no contesta, no cambia nada (503) y el móvil lo repite hasta que salga; si contesta que no (500), a la quinta el móvil lo deja y la notificación vuelve. Mientras tanto, lo que sea de otras apps sale igual.
- **Posponer**: hasta 7 días. Queda leído, y a su hora vuelve a la bandeja como nuevo, con sonido aunque sea de noche, y sale otra vez en todos los navegadores y móviles. Por Telegram no vuelve. Vuelve también con «Enviar avisos» apagado: ya lo tenías.
- Repetir la misma petición, con la misma hora, no cambia nada, tampoco cuando ya ha vuelto: la app pudo quedarse sin la respuesta.
- Con el reloj del servidor atrasado esperan: vuelven cuando se corrige, si ya es su hora.
- Darlo por hecho o borrarlo lo cancela. «Marcar todos» y «Borrar los leídos», no. Mientras espera no se borra por la fecha ni por el tope.
- En la web, los mismos en `/avisos/`: «Hecho» y «Posponer» (15 minutos, 1 hora o mañana a las 9:00). Las notificaciones del navegador no los llevan.

## Lo que se guarda

| Fichero | Qué | Cuánto |
|---|---|---|
| `state/bandeja.json` | Los avisos y hasta cuándo están pospuestos, cifrados | 200 por cuenta y 30 días |
| `state/push.json` | Las suscripciones y lo que les falta por recibir, cifradas | Hasta que se quitan |
| `env/vapid.key` | La clave con la que se firma el push | Siempre: sin ella no llega ninguno |
| `state/avisos-estado.json` | De qué se ha avisado ya; lo pendiente, cifrado | |
| `state/avisos.json` | Lo elegido en Administración | |

Los cinco van en la copia de cada noche. Una versión que no conozca los tres primeros no los toca.

- Por la fecha solo se borra cuando el reloj lleva 3 horas sin saltos: con la hora mal al arrancar se irían todos.
- Con el disco lleno siguen saliendo, una vez cada uno. Lo que no se ha podido escribir está en memoria hasta que haya sitio.
- `bandeja.json` o `push.json` ilegibles se apartan (`.roto-…`) y se empieza de cero. **`vapid.key` no**: con otra clave dejarían de valer todas las suscripciones. Si está dañada, la bandeja sigue y el log dice «clave de los avisos en el navegador»: se recupera de la copia. Si no se puede, se borra, se reinicia la pasarela y cada navegador se vuelve a unir al abrir `/avisos/`; en la app hay que desactivarlos y activarlos.

## Al volver a una versión anterior

A la de antes de los avisos en la app. No se rompe nada, ni en `bandeja.json`, ni en `push.json`, ni en las tablas `notices` de Agenda y Hábitos, donde la columna nueva se queda vacía.

- **Los pospuestos no vuelven.** Se quedan en la bandeja como leídos, y tampoco al volver aquí: aquella versión no guarda la hora. Los avisos que ya estaban se quedan también sin botones; los nuevos los traen.
- **A los móviles les sigue saliendo la notificación**, sin botones. Si allí se quita un móvil, le siguen llegando los push hasta volver aquí, pero sin permiso para bajar lo que dicen. Quítalos también en `/avisos/`, donde salen como «App en…».
- Al volver aquí siguen activados, salvo los de una cuenta cuya contraseña haya cambiado allí: esos se activan otra vez en la app.
- Los que se quitaron en la web pueden activarse solos al volver aquí: aquella versión borra ese apunte.
- «Hecho» y «Posponer» no valen allí: aquel servidor no los conoce, y la app lo dice.
