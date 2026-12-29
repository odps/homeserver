# La app de Android

Homeserver en el móvil: noticias, avisos y las apps de tu cuenta. Kotlin y Compose.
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
