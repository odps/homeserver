# La app de Android

Homeserver en el móvil: noticias, avisos y las apps de tu cuenta. Kotlin y Compose.
Hay dos módulos: `nucleo` (hablar con el servidor, la caché y la cola; sin Android, se prueba
solo) y `app` (pantallas, cifrado con Android Keystore y la tarea diaria).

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
