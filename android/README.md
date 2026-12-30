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
- Lo que una pantalla tenga fijo abajo lleva `Modifier.alPie()`: lo que se dice con `LocalVoz` sale encima.
- `familia(…, tope)` es una lectura por día, mes o ficha. `ficheros` baja lo grande, cifrado y por trozos;
  `Fichero.descriptor()` se lo da a `PdfRenderer` sin copia en claro.
- Todas comparten paquete: los tipos y las piezas que no sean `private`, con el nombre de la app delante
  (`GastosMes`, `FilaGastos`), o chocan al juntarlas.
- `AppConColaTest` tiene una app entera de ejemplo y su servidor de mentira.

## Hábitos

- La racha se cuenta aquí con las marcas de los 14 días y, si llega hasta el principio, se le suma lo que dijo
  el servidor de antes: sale igual sin red y al pasar la medianoche.
- Cada marca es su propia cosa en la cola, y no el hábito: su respuesta trae el `rev` del hábito, y un cambio
  pendiente pasaría por encima de otro hecho en la web sin preguntar.
- Del diario, cada campo va por su lado: una nota que no cabe no se lleva por delante el ánimo.
- El widget (`WidgetHabitos.kt`) acaba con cada toque en cuanto está en el disco (`apuntada`, en `escribe`); si
  espera a la red, Android no le da el siguiente. Al desvincular se vacía al momento.

## Papeles

- La foto de la cámara se recoge al volver (`MesaPapeles.recoge`, en `MainActivity.onStart`), antes de la huella
  y sin enseñar nada: pasa a memoria y al borrador cifrado, y se borra de `cache/camara/papeles`.

## El lector de libros

`ui/LibrosWebView.kt` enseña los EPUB con el mismo foliate-js que la web: Gradle lo copia de
`apps/libros/web/vendor` al compilar, y así la posición (un EPUB CFI) es la misma en los dos. La página,
`assets/libros/lector.js`, va en un WebView sin red: todo lo que pide lo contesta la app, el libro por trozos
descifrados al vuelo, y la CSP no deja ejecutar los scripts del libro. Si cambian los estilos o los ajustes de
serie de `apps/libros/web/assets/reader.js`, cámbialos también ahí. Los PDF van con `PdfRenderer`, y los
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
