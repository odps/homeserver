# Los avisos

Lo que cuentan las apps y el servidor: una cita, un capítulo nuevo, la copia que ha fallado. Los recoge la pasarela en una ronda por minuto (`internal/gateway/alerts.go`), sin IA, para la cuenta elegida en Administración, Avisos.

**No son mensajes del chat.** Un aviso no se guarda en la conversación con el asistente ni lo lee el modelo, y la página del chat no los enseña. Tienen su sitio, `/avisos/`, y su entrada en el inicio.

## Por dónde salen

| Sitio | Qué lleva | Se apaga en |
|---|---|---|
| La bandeja, `/avisos/` | Todo. Se guarda antes de mandar nada | «Enviar avisos», que apaga los tres |
| Los navegadores donde se ha pulsado «Activar» | La notificación, con el texto bajado de aquí | `/avisos/`, «En este navegador» |
| Telegram, con el bot del asistente | El texto entero | «Mandar también por Telegram»: los de las apps y los del servidor, por separado. Vienen encendidos |

En Telegram se ven en la misma conversación que el asistente, aunque él no los lea. Para que no se mezclen, se apagan ahí.

En la bandeja caben 16.000 caracteres de cada aviso y en Telegram, 4.000. Lo que no cabe se quita por el final, con las líneas enteras, y Telegram dice que el resto está en Avisos.

Lo que no sale se reintenta 2 horas. Ninguno de los tres espera a los otros, y sin bot van los dos primeros.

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
- Se quitan solos al salir, al cerrar esa sesión, al desactivar o borrar la cuenta, si entra otra persona en ese navegador y, de todos a la vez, al cambiar la contraseña. También tras 90 días sin recibir nada. Son 10 navegadores como mucho.
- En iPhone hay que añadir antes la página a la pantalla de inicio.

## Lo que se guarda

| Fichero | Qué | Cuánto |
|---|---|---|
| `state/bandeja.json` | Los avisos, cifrados | 200 por cuenta y 30 días |
| `state/push.json` | Las suscripciones y lo que les falta por recibir, cifradas | Hasta que se quitan |
| `env/vapid.key` | La clave con la que se firma el push | Siempre: sin ella no llega ninguno |
| `state/avisos-estado.json` | De qué se ha avisado ya; lo pendiente, cifrado | |
| `state/avisos.json` | Lo elegido en Administración | |

Los cinco van en la copia de cada noche. Una versión que no conozca los tres primeros no los toca.

- Por la fecha solo se borra cuando el reloj lleva 3 horas sin saltos: con la hora mal al arrancar se irían todos.
- Con el disco lleno siguen saliendo, una vez cada uno. Lo que no se ha podido escribir está en memoria hasta que haya sitio.
- `bandeja.json` o `push.json` ilegibles se apartan (`.roto-…`) y se empieza de cero. **`vapid.key` no**: con otra clave dejarían de valer todas las suscripciones. Si está dañada, la bandeja sigue y el log dice «clave de los avisos en el navegador»: se recupera de la copia. Si no se puede, se borra, se reinicia la pasarela y cada navegador se vuelve a unir al abrir `/avisos/`.
