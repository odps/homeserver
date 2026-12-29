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
