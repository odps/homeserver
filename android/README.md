# La app de Android

Homeserver en el móvil: noticias, el chat con Talia, avisos y las apps de tu cuenta. Kotlin y Compose.
Hay dos módulos: `nucleo` (hablar con el servidor, la caché y la cola; sin Android, se prueba
solo) y `app` (pantallas, notificaciones, cifrado con Android Keystore y las tareas en segundo plano).

## Compilar

Hace falta un JDK 25 y el SDK de Android con `platforms;android-37.0` y `build-tools;37.0.0`.
Gradle no baja paquetes del SDK por su cuenta. Di dónde está en `ANDROID_HOME` o en
`local.properties` (`sdk.dir=…`, que no se sube).

```bash
./gradlew :app:assembleDebug
```

## Probar

```bash
./gradlew test :app:lintRelease :app:assembleRelease    # lo mismo que GitHub
```

En un emulador, con un servidor local en el puerto 8977 (en claro solo se acepta `localhost`, y
no en la que se publica):

```bash
adb -s emulator-5554 reverse tcp:8977 tcp:8977
adb -s emulator-5554 install -r app/build/outputs/apk/debug/app-debug.apk
adb -s emulator-5554 shell "am start -a android.intent.action.VIEW \
  -d 'io.github.odps.homeserver://servidor?u=http%3A%2F%2Flocalhost%3A8977'"
```

El tipo `prueba` (`:app:assemblePrueba`) es la que se publica, con R8 y todo, que además habla con
ese servidor local: es la que hay que probar antes de publicar. Sale sin firmar.

Mira cada pantalla en claro, en oscuro y con la letra al 200 %:

```bash
adb -s emulator-5554 shell cmd uimode night yes
adb -s emulator-5554 shell settings put system font_scale 2.0
```

Los colores y las medidas salen de `platform/ui/tokens.json`: si cambian allí y no en
`ui/Tokens.kt`, falla `TokensTest`. Los iconos de las apps se copian de `apps/*` al compilar.

## Las notificaciones

Llegan por FCM sin proyecto de Firebase: UnifiedPush con el distribuidor de Google dentro de la app
(`embedded-fcm-distributor`), que da una dirección de Web Push como la de un navegador. El push
solo despierta (`Push.kt`); el texto se baja del servidor y `Notificaciones.kt` lo enseña. Si no se
puede bajar a tiempo, sale «Tienes un aviso nuevo» y se cambia por el de verdad cuando haya red.

- Si Talia pregunta algo, la notificación solo dice que espera respuesta: la pregunta suele llevar importes y
  nombres, y se lee dentro (`loNuevo`).
- Se usa siempre el distribuidor de dentro, aunque haya otro instalado (ntfy).
- El único receptor abierto que añade es el de Google, y solo puede llamarlo Google. Los demás del
  conector están cerrados o quitados en `AndroidManifest.xml`: míralo si cambia su versión.
- El emulador «Google APIs» registra y recibe sin cuenta de Google. Para probarlas con la app
  cerrada, `adb shell am kill io.github.odps.homeserver`, y no «Forzar detención»: con esa, Android
  no entrega nada hasta que se abra otra vez.
- «Hecho», «Posponer» y lo demás que se escribe van por una cola. Si el servidor contesta que una
  app no responde (503) o falla (500), espera lo de esa app y sale lo de las otras; si no contesta el
  servidor, espera todo. Se reintenta hasta que sale, y también con cada push.
- Los canales no cambian de id: se perdería lo que la persona haya elegido en Ajustes.
- En «Yo» se puede ocultar lo que dicen: queda de quién son, sin botones, y al tocarlas se va a la bandeja.

## Enlaces, accesos y compartir

- Un enlace de un aviso o de Talia pasa por `sitioDe` (`ui/Enlaces.kt`): si es una app de la cuenta con pantalla
  aquí, va a ella; si es una página de dentro, a la web. Cartera y Papeles van siempre a su pantalla, detrás de la
  huella. Uno de fuera nunca abre una pantalla, y uno raro (`..`, `//`, `%2e`) no se abre.
- Una app puede verse dentro de otra: Hábitos en Agenda y Guardados (`leer`) en Noticias. Lo dice el servidor con
  `inside` en `home.get`, y solo si la cuenta tiene las dos; sin él, cada una en su pantalla y con su icono. Siguen siendo
  apps aparte, con su cola y su caché, y por fuera se llaman igual: el `id` en enlaces, avisos, widgets y accesos no
  cambia. `Raiz` abre la que la lleva y deja en `seccionTocada` qué parte enseñar. Una pareja nueva va en `JUNTAS`
  (`nucleo/Modelos.kt`) y en la pantalla que la lleve.
- Los accesos del icono (`xml/accesos.xml`) pasan por `AccesoActivity`: abiertos sobre la principal, Android la
  cerraría con lo que se estuviera escribiendo.
- «Compartir» tiene cuatro destinos, que son alias de `CompartirActivity`: Guardados guarda el enlace; Talia y
  Papeles se abren con lo compartido puesto, sin mandarlo; Compra pregunta antes. No se leen ficheros `file:` ni los
  de la propia app.

## El inicio, sin red

- La franja «Hoy» se hace en el móvil con lo guardado de cada app (`nucleo/Hoy.kt`). Dice lo mismo que la web
  (`internal/gateway/hoy.go`): si cambia una, cambia la otra. Entreno y Hábitos solo salen si lo guardado es de
  hoy; lo de la agenda lleva su fecha, y si se bajó otro día se dice cuándo.
- La tarea `Ronda` baja cada seis horas lo de las apps que salen en el inicio o en su buscador, con los avisos
  activados o sin ellos. Lo de Cartera, Papeles, Gastos y Dossier no: solo al abrirlas.
- Si el servidor lleva 12 h sin contestar, lo dice el móvil, una vez por caída (`nucleo/Salud.kt`). Hacen falta dos
  fallos con Internet, a una hora o más uno de otro. No va a la bandeja, y se quita cuando vuelve a contestar.
- El buscador mira solo en lo guardado (`nucleo/Buscar.kt`). Deja fuera esas cuatro apps, lo que hay de ellas en la
  agenda y en los avisos, el chat y el diario.

## El chat con Talia

La conversación es la del servidor: la app pide la página entera y la cambia (`Chat.kt`, en
`nucleo`). Lo que se manda va a una cola en disco, y sale mientras se ve el chat o, al irse, desde
la tarea `Contesta`, que espera la respuesta y la notifica. Con el chat a la vista también se
apunta, para un minuto después: por si la app muere sin llegar a salir.

- Con el servidor caído, `Contesta` lo deja al tercer fallo y vuelve más tarde. Si el servidor ya no
  tiene chat para esta cuenta, no vuelve: lo escrito sigue en la cola y sale al abrir el chat.
- Cuándo caduca una pregunta se corrige con la hora que da el servidor en cada respuesta: el reloj
  del móvil puede ir mal.
- La nota de voz se graba en memoria (`memfd`). En Android 10, o si el móvil no lo admite, en un
  fichero al que se le quita el nombre antes de escribir en él: `Grabadora.kt`.
- La foto de la cámara pasa por `cache/camara`, que solo ve la cámara por `FileProvider`. Se borra
  al leerla, y al abrir la app por si se quedó a medias.
- Lo que hay en la caja sin mandar está en memoria (`AMano.texto`) y, cifrado, en `chat-borrador`: actualizar la app se lleva
  el estado de las pantallas. Se borra al enviar, al vaciarla, al desvincular y a la semana de la última letra. No es un
  mensaje: Talia no lo ve hasta que se manda.
- «Chat nuevo» (o `/borrar`, que no se manda) llama a `chat.clear`. Necesita red y la cola vacía, y no se deja
  para luego: se llevaría lo que se hable entre medias. Una página pedida antes de borrar se tira al llegar.
- Mientras se espera a Talia laten tres puntos, y `uiautomator dump` no acaba nunca: quita antes las
  animaciones con `adb shell settings put global animator_duration_scale 0`.

## La compra

`Compra.kt`, en `nucleo`: lo último que dio el servidor con lo pendiente aplicado, y la misma cola que
lo demás. Lo que se añade lo separa el servidor, así que hasta entonces va aparte, en `porMandar`.

- Un alta que ha empezado a salir ya no se cambia: se repite tal cual con su clave. Lo que se haga con
  ella va detrás, y al contestar el servidor se reescribe con los ids que ha dado, en la misma escritura
  a disco en la que el alta sale de la cola.
- El servidor junta lo que se añade con lo que ya hay del mismo nombre. Por eso lo que se hace con una cosa
  de la lista va delante de las altas que esperan, y lo que se hace con un alta, justo detrás de ella: al
  final de la cola, quitar las patatas viejas se llevaría las recién apuntadas.
- Con la respuesta de un alta perdida no vale ninguna lista nueva hasta saber de ella; a los 25 días, pregunta.
- Un alta que se vuelve a mandar puede encontrarse con que ya se juntó, y con la cosa cambiada a mano entre medias: lo
  tocado se apunta en `ListaServidor.tocadas`, y la respuesta no lo pisa.
- Si se rechaza, se queda a la vista con su motivo y no cuenta en `pendientes`.
- Lo que ya estaba con otra cantidad u otra nota y no se ha podido juntar sale en `sinJuntar`, hasta que se
  cambia la cosa o se dice que está bien.
- Con un servidor que no conoce la operación, lo apuntado espera a que se actualice.
- En la pantalla, lo recién tachado se queda en su sitio dos segundos: `seQueda`, en `PantallaCompra.kt`.
- El widget (`WidgetCompra.kt`) es de Android 12 en adelante, y en los anteriores está apagado con
  `@bool/hay_widget`. Se rehace con cada cambio, poco más de un segundo después, para que no se muevan
  las filas mientras se tachan. Cada media hora se baja la lista, en la tarea de la cola: el receptor acaba en
  cuanto el toque está en el disco (`apuntada`), o Android no le da el siguiente.
- Cada fila del widget es una casilla que manda su id al receptor de esta app, que está cerrado a las
  demás. Lleva 100 como mucho: viajan todas juntas, y Android pone un tope.

## Las piezas

En `ui/Piezas.kt`, `ui/PiezasApp.kt` y `ui/PiezasDia.kt`. Si falta algo, se añade ahí y no se copia en una pantalla.

| Para | Pieza |
|---|---|
| Arriba de una app | `AltoApp`; de una ficha o un documento, `AltoFicha`; en las pestañas de siempre, `Titulo` con `aire` por encima |
| La frase o la cifra que manda | `Manda`; `numero = true` si es solo un número, `compara = true` en Entreno y Cartera |
| Título de un grupo | `Cabecera`; `Etiqueta` (versales de 12 sp), solo para un rótulo pequeño |
| El gesto de la app | `BotonAlPie`, fijo abajo; `Flotante` sobre una lista, o `Boton(clase = Clase.ACENTO)` en su sitio. Si está, no hay otro relleno |
| Guardar o confirmar | `Clase.PRINCIPAL`, uno por pantalla |
| Lo que se repite en cada fila | `Clase.LISTA` |
| Borrar | `Borrar`, en la ficha: pregunta en el sitio. `Hoja(quita = …)` ya lo lleva. Sin ficha, `Confirma` |
| Escribir | `Campo`; `mal` sale debajo y lo lee TalkBack. Al guardar con algo mal, `foco.requestFocus()` en el primero |
| Elegir una de unas pocas | `Elige` |
| Elegir un día | `QueDia` (hoy, ayer u otro), o `Calendario` si ya hay dónde tocar |
| Lo que se guarda hasta que se pide | `Plegable` |
| Lo que no ha querido el servidor | `NoQuerida`, bajo una `Cabecera("No se ha guardado")` |
| Vacío | `Vacio("Una frase", boton = …)`; `texto`, solo para decir por qué ha fallado |

- `Raiz` deja el contenido en 640 dp, centrado: una pantalla no lo hace por su cuenta. Lo que se mira entero (un
  PDF, una foto) llama a `TodoElAncho()`.
- Siempre las mismas palabras: «por mandar» es lo que espera a la red; «Otra vez» y «Descartar», lo que se hace con lo
  rechazado («Vale» si no hay nada que repetir); y lo que se borra del todo se «borra», como en la web.
- `bajo` es el móvil tumbado (menos de 480 dp de alto): menos relleno y nada fijo que se pueda quitar. `letraGrande`,
  más del 140 %: lo que iba al lado pasa debajo.
- El título de una página usa `estiloTitulo`, y no `Estilo.titulo`, que no sabe de ninguna de las dos.

## Las demás apps

Cada una son dos ficheros: `nucleo/<App>.kt`, que hereda de `AppConCola`, y `ui/Pantalla<App>.kt`. Ya
están colgadas de `Homeserver` y registradas en `ui/AppsNativas.kt`, con su acento; con `candado`, detrás
de la huella y sin capturas (`Puerta.kt`). Compra es de antes y va por su cuenta.

```kotlin
class Notas internal constructor(casa: Homeserver) : AppConCola(casa, "notas", sonda = "list") {
    val lista = lectura("lista", NotasLista.serializer(), ::con, vacio = NotasLista()) { pide("list", NotasLista.serializer()) }

    // Con llaves: lo que devuelven es la respuesta en JSON, y :app no conoce ese tipo.
    suspend fun anade(texto: String) { crea("create") { put("text", texto) } }
    suspend fun marca(id: String, hecha: Boolean) { escribe("mark", id, junta = "") { put("id", id); put("done", hecha) } }
    suspend fun corrige(n: Nota, texto: String) { escribe("update", n.id, Papel.CAMBIA) { put("id", n.id); put("if_rev", n.rev); put("text", texto) } }
    suspend fun quita(id: String) { escribe("delete", id, Papel.QUITA) { put("id", id) } }

    // Cómo queda con algo por mandar o, si trae respuesta, ya hecho. Dos veces tiene que dar lo mismo.
    private fun con(l: NotasLista, e: Escritura): NotasLista {
        e.respuesta?.get("item")?.let { return l.con(json.decodeFromJsonElement(Nota.serializer(), it)) } // por su id
        return when (e.op) {
            "notas/create" -> l.con(Nota(id = e.cosa!!, texto = e.texto("text")!!))
            "notas/mark" -> l.cambia(e.cosa) { it.copy(hecha = e.si("done")) }
            "notas/update" -> l.cambia(e.cosa) { it.copy(texto = e.texto("text")!!) }
            "notas/delete" -> l.sin(e.cosa)
            else -> l
        }
    }
}
```

- Lo guardado es lo que dijo el servidor; lo pendiente se pone encima al enseñarlo. Lo que se deshace o
  se rechaza deja de verse solo, y lo rechazado queda en `rechazadas` con su motivo.
- Con `crea`, el id es provisional (`esProvisional`) hasta que contesta el servidor. Todo lo demás vale
  con él, también después. Si la app pone el id y el servidor lo respeta, se pasa en `cosa`.
- Sobre un alta que no ha salido, `CAMBIA` va dentro de ella y `QUITA` la retira. Si ha podido llegar, van
  justo detrás: su clave no cambia nunca. `HACE` va siempre aparte.
- Cada escritura espera solo a lo que va sobre su misma `cosa` (y a `tras`), no a toda la app.
- Con la respuesta de un alta perdida no se lee hasta saber de ella, para que no salga dos veces. A los 25
  días ya no se repite sola, porque el servidor olvida las claves a los 30: pregunta.
- Un `null` en el cuerpo no se manda, pero vacía el campo del alta. Con `if_rev`, el segundo cambio lleva
  la revisión que conteste el primero.
- Una lectura que es una sola petición manda el `ETag` de la última vez; con un 304 solo cambia la hora. No se
  guarda en el disco: una versión nueva de la app puede leer campos que la anterior tiró.
- `cambios` cuenta lo que espera de verdad, sin lo que aún se puede deshacer: es lo que dice `comoVa`.
- Lo que una pantalla tenga fijo abajo, si no es un `BotonAlPie`, lleva `Modifier.alPie()`: lo que se dice con `LocalVoz` sale encima.
- `familia(…, tope)` es una lectura por día, mes o ficha. `ficheros` baja lo grande, cifrado y por trozos;
  `Fichero.descriptor()` se lo da a `PdfRenderer` sin copia en claro.
- Todas comparten paquete: los tipos y las piezas que no sean `private`, con el nombre de la app delante
  (`GastosMes`, `FilaGastos`), o chocan al juntarlas.
- `AppConColaTest` tiene una app entera de ejemplo y su servidor de mentira.

## Hábitos

- Se ve en tres sitios con las mismas piezas: suelta (`PantallaHabitos`), en su sección de Agenda (`SeccionHabitos`) y
  en el día de hoy de Agenda (`habitosDeHoy`).
- La racha se cuenta aquí con las marcas de los 14 días y, si llega hasta el principio, se le suma lo que dijo
  el servidor de antes: sale igual sin red y al pasar la medianoche.
- Cada marca es su propia cosa en la cola, y no el hábito: su respuesta trae el `rev` del hábito, y un cambio
  pendiente pasaría por encima de otro hecho en la web sin preguntar.
- Del diario, cada campo va por su lado: una nota que no cabe no se lleva por delante el ánimo.
- El widget (`WidgetHabitos.kt`) acaba con cada toque en cuanto está en el disco (`apuntada`, en `escribe`); si
  espera a la red, Android no le da el siguiente. Al desvincular se vacía al momento. A medianoche lo repinta una
  alarma que no despierta el móvil.

## Hilo

- Cada vez que cambia lo de hoy se bajan enteras la lectura del día y las demás que ya se pueden leer (`Hilo.prepara`),
  aunque no se abran. Se quedan las últimas 40: se leen y se acaban sin red, y lo apuntado sale después por la cola. Las
  de una madriguera borrada se quitan del móvil al borrarla o, si fue en otro sitio, al bajar el mapa.
- Empezar una lectura (`step.open`) hace que se escriba la siguiente, que cuesta dinero. Por eso se apunta al enseñar su
  texto y no al tocarla: lo que sale más tarde por la cola no puede dar por empezada una que nadie ha visto.
- Elegir una puerta es un alta de la cola. Hasta que contesta el servidor, la madriguera lleva el id de la puerta; dejarla
  o borrarla antes de que salga es no abrirla, y después va con el id bueno.
- Los textos y el reparto de una lectura están en `HiloTextos.kt`, con las palabras de la web. El dibujo del hilo
  (`TrazoHilo.kt`) sale del id de la madriguera: siempre el mismo.
- Mientras algo se escribe, la pantalla vuelve a preguntar; con la app cerrada no se pregunta nada.
- Los enlaces de las fuentes los escribe un modelo o vienen de un buscador: solo se abren los `https`.
- Un enlace a algo de dentro (`/hilo/paso/…`) y «Lo mismo, en grande» se abren por la web.

## Los widgets que solo enseñan

Agenda, Noticias, «Hoy toca» y «Seguir leyendo». Compra y Hábitos, que se tocan, van por su cuenta.

- Qué se enseña, desde cuándo es viejo y con qué palabras está en `nucleo/Widgets.kt`, con sus tests. En `:app`, cada uno
  es un `Pintor` (`Widgets.kt`), que lo pasa a `RemoteViews`. Uno nuevo se añade a `PINTORES` y al manifiesto.
- No piden nada a la red: leen lo guardado (`cargaGuardado`) y se rehacen cuando la app trae algo, al empezar o acabar
  una cita y a medianoche, con una alarma que no despierta el móvil.
- No salen importes, papeles ni nada de Cartera, Gastos o Dossier. Agenda y «Hoy toca» pueden enseñar solo las horas: se
  elige al ponerlos (`PonAgendaActivity`), y cada uno puesto recuerda lo suyo.
- Las filas no son una lista de Android: esa pide un destino que se pueda cambiar. Cada una lleva el suyo, cerrado, y
  de las que hay se ponen las que caben (`FilasDeWidget`), contando con el tamaño de la letra.
- Lo que se toca y hay que abrir dentro (un libro, un artículo, una noticia) entra por `AccesoActivity`, que está
  cerrada: a `MainActivity` la llama cualquiera, y abrir una noticia la da por leída. Solo abre lo que ya esté guardado.
- Un vencimiento de Papeles se reconoce por `source`; con un servidor anterior, por cómo empiezan sus notas.
- Dónde se pueden poner lo dice `donde_widget`: desde Android 16, en la pantalla bloqueada no.

## Entreno

- Lo elegido para hoy (rutina o sesión libre, y lo añadido) está solo en el móvil (`EntrenoMesa`), hasta las 5 del
  día siguiente; al servidor van las series. Las de un ejercicio que no está en ninguna rutina llevan su nombre en
  `_name`, que no se manda.
- El descanso está en su notificación y, cifrado, en `entreno-descanso`: al actualizar la app Android quita las notificaciones,
  y `DescansoEntreno` la vuelve a poner con `MY_PACKAGE_REPLACED` o al abrir Entreno. La alarma del final sigue puesta.
- En un Xiaomi con HyperOS el descanso no avisaba hasta encender la pantalla. Pasa lo mismo en el emulador si se congela la app
  (`adb shell am freeze --sticky io.github.odps.homeserver`): la alarma espera. Por eso la cuenta la lleva un servicio en primer plano
  (`ServicioDescanso`), que Android no congela, y que la acaba él mismo si la alarma no llega. Si la persona ha restringido la app en
  Ajustes, el servicio no puede estar en primer plano: queda la alarma.
- El calentamiento llega hecho del servidor (`warmup` en la rutina, `ramp` en el ejercicio; sin ellos no sale nada) y no se apunta: lo
  marcado está en `EntrenoMesa.calentado`, así que no cuenta en las series ni empieza un descanso. Se cambia en la web.
- Con un plan en marcha (`plan` en `today.get`) lo que toca sale de sus sesiones (`in_plan`), y las demás van aparte. Lo de cada
  semana lo decide el servidor; la app solo cuenta en cuál se está, desde `starts`: sin red, si lo guardado es de otra, lo dice.
- En una pareja (`group`), al apuntar una serie se pasa al otro ejercicio (`sigueEntreno`). Cada uno lleva su descanso.
- Una serie de aproximación (`type: "ramp"`) se ve y no cuenta: para contar, `van`, y para enseñarlas, `hechas`. Una sin `type` cuenta.
- La movilidad sale al terminar y se marca en `EntrenoMesa.calentado`, con otra clave: un paso puede estar también en el calentamiento.
- El catálogo se trae una vez al día y no se `mira`: si no, bajaría entero detrás de cada serie.

## Agenda

- `esNueva`: un servidor de antes contesta un 404 a `event.update` y `event.delete`, y se quedan por mandar. Al borrar no
  hay otra lectura. Al cambiar puede ser que el evento ya no esté: se pregunta con un `event.update` vacío, que uno que la
  conoce contesta con un 400.
- «Crearlo otra vez» sale solo si eso se ha comprobado y el evento no está en lo guardado. Lo que rechazó una versión de la
  app que no preguntaba lleva «Otra vez», que es lo que lo aclara.

## Cartera

- Un cuaderno: se apunta lo ya hecho en otro sitio, y solo sobre lo que ya se tiene. Se dice siempre «apuntar».
- Lo que está por mandar va aparte (`apuntes`) y no toca ni el total ni las posiciones: las cuentas son del servidor.
- Que no salga más de lo que había lo decide el servidor. Sin red, una venta va detrás de lo que aún no ha llegado de
  ese activo (`tras`).
- `esNueva`: un 404 a `operation.create` es un servidor que aún no la tiene, porque un activo que ya no está lo
  contesta con un 400. Espera ella, y las alertas siguen saliendo.

## Papeles

- La foto de la cámara se recoge al volver (`MesaPapeles.recoge`, en `MainActivity.onStart`), antes de la huella
  y sin enseñar nada: pasa a memoria y al borrador cifrado, y se borra de `cache/camara/papeles`.
- Hay un borrador por documento, cinco como mucho y una semana. Si hacen falta más, se va el que lleva más sin tocarse.
- `doc.renew` no lleva `if_rev`: justo antes de mandarla se mira qué caducidad hay. Si ya no es la que se veía al
  renovar (`_visto`, que no se manda) ni la que se quiere poner, no sale: se pregunta cuál vale.

## El lector de libros

`ui/LibrosWebView.kt` enseña los EPUB con el mismo foliate-js que la web: Gradle lo copia de
`apps/libros/web/vendor` al compilar, y así la posición (un EPUB CFI) es la misma en los dos. La página,
`assets/libros/lector.js`, va en un WebView sin red: todo lo que pide lo contesta la app, el libro por trozos
descifrados al vuelo, y la CSP no deja ejecutar los scripts del libro. Lo que haría saltar la página a otro sitio
lo quita `apps/libros/web/assets/disarm.js`, el de la web. Los colores los manda la app (`LibrosComo`): si no se
ha elegido otro, los suyos. Si cambian los estilos o los ajustes de serie de `apps/libros/web/assets/reader.js`,
cámbialos también ahí. Los PDF van con `PdfRenderer`, y los
CBZ con `LibroComic`; sus páginas se numeran como las numera foliate-js.

## Cambiar una dependencia

La versión va en `gradle/libs.versions.toml`. Después hay que rehacer las sumas, con una caché
vacía: lo que ya está en la de siempre no se apunta, y GitHub, que empieza sin nada, no compilaría.

```bash
GRADLE_USER_HOME=/tmp/gradle-limpio ./gradlew --no-daemon --no-build-cache --no-configuration-cache \
  --write-verification-metadata sha256 test :app:assembleDebug :app:lintDebug :app:lintRelease :app:assembleRelease
```

Eso apunta solo lo de tu sistema. `aapt2` es distinto en cada uno: si cambia la versión del
plugin de Android, añade a mano en `gradle/verification-metadata.xml` el `-linux.jar` (o GitHub no
compilará), con la suma que publica Google junto al fichero, en `….jar.sha256`. Mira el diff antes
de subirlo, y quita las versiones que ya no se usan.

## Publicar

Se compila y se firma en el PC del dueño, nunca en GitHub:

```bash
go run ./cmd/release app publicar
```

Desde la raíz del repositorio. La clave, volver atrás y qué pasa si se pierde:
`docs/despliegue.md`.
