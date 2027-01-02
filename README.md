# homeserver

Apps personales pequeñas con tools MCP para un agente de IA, pensadas para correr 24/7 en un móvil con Termux y migrables a una Raspberry Pi o un VPS (el código compila y se prueba en Linux; ver [Compilación](#compilación)).

- **Go**: un solo binario estático (`CGO_ENABLED=0`), `hs`, con todas las apps y los servicios. Casi todas las apps comparten un proceso, para gastar menos memoria (ver [Unidades](#unidades)); lo demás corre en el suyo.
- **PostgreSQL**: una sola base de datos, con un schema y un rol por app.
- **Despliegue pull**: cada push a `main` que cambie algo más que documentación pasa los tests y deja una Release en borrador, que no se despliega hasta que una persona la aprueba en su PC (`go run ./cmd/release aprobar`; ver [Releases](#releases)). El updater del servidor descarga la última publicada, la verifica, hace un `pg_dump`, cambia de versión, reinicia y comprueba que todo ha vuelto; si algo falla, vuelve a la versión anterior y la comprueba igual (ver [Reinicio y vuelta atrás](#reinicio-y-vuelta-atrás)).

## Estructura

| Ruta | Contenido |
| --- | --- |
| `platform/app` | Arranque común: configuración, clave de la pasarela, base de datos, migraciones, `/health`, `/mcp`, límites del servidor HTTP, recuperación de pánicos y parada ordenada |
| `platform/db` | Migraciones SQL por schema |
| `platform/dbtest` | Schema temporal por test |
| `platform/version` | Versión de la release desde la que se ejecuta (su fichero `VERSION`) y el `User-Agent` con el que las apps se presentan fuera |
| `platform/hora` | La hora de Madrid |
| `platform/ui`, `platform/httpx` | La web de las apps: colores, hoja de estilos, barra, piezas y páginas de error; quién pide, formularios y redirecciones |
| `platform/ops` | Lo que se puede hacer en una app, definido una vez: de ahí salen los formularios, la API y las tools (ver [La API](#la-api)). De momento, Gastos |
| `platform/jobs`, `fmtes`, `textx`, `netguard`, `statefile`, `apptest` | Lo que comparten las apps (la tabla, en [docs/CONVENTIONS.md](docs/CONVENTIONS.md)) |
| `platform/servicios` | Las unidades y la marca de los servicios que el updater tiene apagados: lo que comparten él y la pasarela |
| `platform/builds` | `builds.json`: la huella del código de cada programa, con la que el updater sabe cuáles cambian |
| `api/openapi` | El OpenAPI de cada app con API. Lo escribe `go run ./cmd/hs openapi -w api/openapi`, y CI no deja romper lo publicado |
| `cmd/hs` | El binario del móvil: elige qué app o servicio ser por el nombre con el que se le llama (`bin/gastos` es un enlace a `bin/hs`). Las listas, en `apps.go` y `servicios.go` |
| `apps/<app>` | Cada app es un paquete que exporta `Spec`: `app.go`, `migrations/NNN_*.sql` (ver [docs/CONVENTIONS.md](docs/CONVENTIONS.md)) |
| `apps/libros` | Biblioteca y lector (EPUB, PDF, MOBI, AZW3, FB2, FBZ, CBZ) con progreso sincronizado entre dispositivos, PWA sin conexión y búsqueda en bibliotecas públicas legales (Project Gutenberg, Wikisource e Internet Archive con licencia libre); lector basado en [foliate-js](https://github.com/johnfactotum/foliate-js) (MIT), incluido en `web/vendor/foliate` |
| `apps/asistente` | Asistente privado, por Telegram y en su página (la misma conversación): recuerda lo que se le pide, consulta las apps por MCP (libros, cómics), busca en internet (Brave Search), lee páginas y guarda notas. Modelo por API compatible con OpenAI (Groq, Gemini, OpenRouter); las claves se ponen en el panel (sección Talia) |
| Las demás de `apps/` | Noticias (con lo guardado para leer), agenda y correo (con los hábitos), entreno, papeles, compra, cartera, gastos, casa, coche, series e Hilo (una lectura al día, escrita y contrastada con IA) |
| `cmd/release` | Herramienta del PC: comprueba, firma y publica los borradores. En CI hace el paquete y escribe `release.json`. No va al móvil |
| `platform/firma` | Formato de `release.json`, su firma y las claves públicas que se admiten |
| `platform/netfix` | DNS en Android (ver [DNS](#dns)) |
| `cmd/nueva` | En el PC: hace una app a partir de `cmd/nueva/_plantilla`. Tampoco va al móvil |
| `cmd/copias` | En el PC: comprueba, ensaya y descifra las copias de seguridad (`go run ./cmd/copias`). Tampoco va al móvil |
| `internal/gateway` | Pasarela pública con login: `/<app>/…` → puerto de la app; sesión web o token `Bearer` |
| `internal/updater` | Updater pull con vuelta atrás |
| `internal/netwatch` | Vigilante de red: reinicia la wifi del móvil si no llega al router |
| `deploy/apps.json` | Apps que se despliegan y su puerto, cuáles comparten proceso, y servicios que se comprueban en cada despliegue |
| `deploy/build.sh` | Compilación del paquete del móvil (android/arm64): `hs` y Tailscale |
| `tools/tailscale` | La versión de Tailscale que se compila para el móvil, en un módulo de Go aparte |
| `deploy/termux/bootstrap.sh` | Preparación inicial del móvil |
| `deploy/termux/ajustar-postgres.sh` | Sube `max_connections` a 40 en una instalación anterior (reinicia PostgreSQL). Lo prueba en el CI `ajustar-postgres_test.sh`, que necesita Docker |

## Añadir una app

1. `go run ./cmd/nueva <nombre> "Título"` (minúsculas, números y `_`) la hace a partir de `cmd/nueva/_plantilla` y la apunta en `cmd/hs/apps.go` y en `deploy/apps.json`, con el puerto siguiente y al final de la unidad `suite`.
2. Escribirla, con las normas de [docs/CONVENTIONS.md](docs/CONVENTIONS.md).
3. Push a `main` y publicar el borrador de Release. El updater crea su rol, su schema y su servicio runit.

Cada app recibe `DATA_DIR` (`~/srv/data/<app>`) para sus ficheros. En `apps.json`, `max_upload_mb` es lo que admite en una subida (con más de 32 MB, la pasarela le da además plazos largos; el resto de peticiones se queda en 1 MB, y las rutas que suben ficheros se apuntan en `uploads`, en `internal/gateway/server.go`), y `"hidden": true` marca una app que se despliega pero no se enseña en los lanzadores. `"retired": true` retira una app: deja de correr, de comprobarse y de existir para la pasarela, pero se queda en la lista y no se borra nada suyo. Así está `hola`, la de prueba. `"inside": "agenda"` hace que una app se vea dentro de otra ([cómo](docs/CONVENTIONS.md#una-dentro-de-otra)). `memory_mb` es el límite blando de memoria de Go (`GOMEMLIMIT`) de una app que va sola.

Cada app escucha solo en `127.0.0.1` y expone sus tools en `/mcp` (MCP streamable HTTP, sin sesión); desde fuera del móvil se llega por la pasarela, en `/<app>/mcp`, y prefija sus nombres con el de la app (`gastos_…`).

Las que piden algo a un servicio de fuera se presentan todas igual, con `version.UserAgent`: un cliente automático personal, sin decir de quién ni hacerse pasar por un navegador (de momento, salvo las series de cómic de Libros).

Las migraciones deben ser compatibles con la versión anterior (añadir columnas o tablas, no borrarlas en el mismo cambio): la vuelta atrás cambia los programas, no la base de datos. Antes de cada cambio de versión queda un `pg_dump` en `~/srv/backups`, cifrado si las copias tienen clave.

La primera línea de una migración nueva dice su clase: `-- clase: expand` (añade), `data` (reescribe datos) o `contract` (borra o restringe). Sale en el resumen antes de aprobar una release. Una migración ya desplegada no se toca: cada schema guarda en `platform_meta` la suma de las aplicadas, y si el fichero ha cambiado, la app no arranca ([ADR 2](docs/adr/002-suma-de-las-migraciones.md)).

Una app que cifra datos lo dice con `Keys` en `app.App` y recibe la clave en `env.Box`. En `platform_meta` queda también un valor que dice si `DATA_DIR/clave-datos` es la clave de esos datos, sin revelarla. Si falta el fichero o no es el suyo, la app no arranca: hay que restaurarlo de una copia.

### Unidades

`units`, en `apps.json`, dice qué apps van en un mismo proceso. Hay una, `suite`, con todas menos Libros y el asistente, que gastan más, y Dossier, que es de Node. Una app que no esté en ninguna tiene el suyo: sacarla es quitarla de la lista. Dentro, cada una sigue con su puerto, su rol, sus conexiones y su carpeta, y si una falla al arrancar las demás no se enteran; un `fatal error` de Go sí las tira a todas.

No hay un servicio `suite`: el proceso vive en la carpeta de runit de la primera app de la lista que esté activa (`agenda`), y las demás conservan su script y un `down` con una marca del updater. Por qué, y lo que tiene que cumplirse aunque se corte a medias, en el [ADR 3](docs/adr/003-varias-apps-en-un-proceso.md); lo hace `internal/updater/monta.go`. Una versión que agrupada no responde se prueba con una app por proceso: si así va, se queda, apuntada como «separada» (`internal/updater/grupos.go`).

Cómo se reinicia, se apaga, se saca o se retira una app: [docs/unidades.md](docs/unidades.md).

### Conexiones a la base de datos

Cada app tiene 2 conexiones como mucho y cierra en cosa de un minuto las que no usa (`platform/app`). Si una necesita más de verdad, se pide con `MaxConns` en `app.App`; la suma de todas, más Dossier y el updater, tiene que caber en `max_connections` (40). Mientras una transacción o las filas de una consulta están abiertas no se puede usar el pool: se usa el `tx`, o se leen antes todas las filas. Con 2 conexiones, dos peticiones que lo hagan a la vez dejan la app bloqueada.

Cada consulta se corta a los 30 s, y a los 5 s si espera a otra transacción. Las migraciones no tienen límite de duración, pero si una tabla está ocupada esperan 5 s y lo intentan hasta 5 veces; un trabajo que necesite más lo dice en su transacción (`SET LOCAL statement_timeout`).

`/health` pregunta a la base la primera vez, luego cada 5 minutos mientras responda, y en cada petición si ha dejado de responder. La segunda vez, entre 1 y 5 minutos después según la app, para que no abran todas su conexión a la vez.

### Releases

CI (`.github/workflows/ci.yml`), en cada push a `main`:
1. pasa los tests, `gofmt`, `go vet`, `staticcheck` y `govulncheck`, también el de Tailscale;
2. si desde la última ejecución buena ha cambiado algo más que documentación (`docs/` y los `.md`), compila el paquete en un job sin permiso para escribir;
3. y otro job crea el borrador con tres ficheros: `homeserver_android_arm64.tar.gz`, `checksums.txt` y `release.json`, que dice el commit y los hashes de los ficheros, de cada binario y de cada migración.

El paquete lleva `bin/hs`, `bin/tailscale` y `bin/tailscaled`, un enlace a `hs` por app y por servicio, `apps.json`, `VERSION` y `builds.json`. Si `hs` pasa de 48 MB o el paquete de 45, CI falla: el límite está en `cmd/release/empaquetar.go` y se sube a propósito.

En el PC, `go run ./cmd/release aprobar` comprueba el borrador, mira que el paquete lleve justo lo que tiene que llevar, vuelve a compilar los binarios y a calcular `builds.json` y mira que sean los mismos, enseña lo que cambia y qué se reinicia, lo firma y lo publica. Mientras no haya claves en `platform/firma/claves.go`, lo publica sin firma y el updater solo comprueba `checksums.txt`; cuando las haya, no instala nada que no lleve la firma, y la frase de paso solo se escribe en la copia de la herramienta que se guarda con las claves (`release instalar`), no con `go run`. Para tener otro borrador sin cambiar nada, `gh workflow run ci.yml`.

### Compilación

`deploy/build.sh <tag>` deja el paquete en `dist/`, y `deploy/build.sh --binarios <dir>`, solo los binarios. Son reproducibles: con el mismo commit salen iguales, byte a byte, en Linux y en Windows. Por eso:
- se usa el Go exacto de `go.mod`, que se descarga si falta, y se ignora la configuración de Go de la máquina;
- no llevan datos de git ni la versión: `hs` lee el tag del fichero `VERSION` de su release;
- todo el texto va con LF (`.gitattributes`). Si queda algún fichero con finales de línea de Windows, el script para y lo dice: git no lo enseña como cambiado, pero el binario saldría distinto.

El paquete lo hace `cmd/release` y no `tar`: en Windows, `ln -s` copia el fichero en vez de enlazarlo.

`builds.json` dice, por cada programa, el hash de todo lo que entra en él: sus ficheros y los de los paquetes que importa, los módulos de fuera con su versión, Go, las opciones de compilar y lo que `cmd/hs` ejecuta siempre. Un cambio en `apps/gastos` solo cambia la huella de `gastos`; uno en `platform/app`, las de todos los que van en `hs`. Se calcula sin compilar ni ejecutar nada (`cmd/release/builds.go`). `go run ./cmd/release builds` lo enseña y, con `-detalle gastos`, lo que entra en la de uno.

Solo se compila para el móvil. Para una Raspberry Pi o un VPS habría que volver a añadir su plataforma a `deploy/build.sh`: el updater busca `homeserver_<os>_<arch>.tar.gz`. CI comprueba que el código sigue compilando para Linux.

Tailscale se compila desde `tools/tailscale`, donde `go.mod` y `go.sum` fijan la versión y todas sus dependencias. Dependabot propone las nuevas y `tools/tailscale/vulncheck.sh` falla si aparece una vulnerabilidad que le afecte y que no esté revisada en `vulnerabilidades-admitidas.txt`. Para cambiar de versión, `go get tailscale.com@vX.Y.Z && go mod tidy` en esa carpeta; al desplegarla se reinicia `tailscaled` y el acceso público se corta unos segundos.

### DNS

Android no tiene `/etc/resolv.conf`, así que en el móvil las apps, la pasarela y el updater preguntan a los servidores de `$PREFIX/etc/resolv.conf` (el de Termux). Si ese fichero no existe o no tiene ninguno, a los de la variable `HS_DNS` (direcciones IP separadas por comas, con puerto si no es el 53: `HS_DNS=192.168.1.1,127.0.0.1:5353`), y sin ella, a los de Google. Se pone en el fichero de `~/srv/env` de cada servicio. Las apps que van juntas no la leen de ahí, porque es de todo el proceso: para ellas solo vale el de Termux. Son consultas sin cifrar, y el fichero de Termux también puede apuntar a Google: para no usarlo, hay que mirar los dos sitios.

### Reinicio y vuelta atrás

Antes de tocar nada, el updater ejecuta el de la versión nueva con `comprobar` (`internal/updater/comprobar.go`): si en el móvil no funciona, esa versión no se instala, porque después no quedaría quien volviera atrás. Y en cada vuelta deja una señal en `~/srv/state/updater-vivo.json`; si se queda vieja, avisan el panel y Telegram.

Solo reinicia lo que en la versión nueva es distinto (`internal/updater/seleccion.go`): si ha cambiado su huella en `builds.json`, su script o sus variables, si no está en marcha o no responde, o si no puede saberlo. Lo demás sigue con el `hs` de una versión anterior, así que las apps pueden decir versiones distintas; las releases que alguien ejecuta no se borran, y lo que se queda demasiado atrás se reinicia con la siguiente. Dossier se reinicia siempre.

El orden (`internal/updater/monta.go`): escribe los servicios; si cambia la pasarela, la para, que deja de aceptar y espera hasta 30 s a lo que esté a medias; para lo que ya no tiene que ir; reinicia las apps, todas a la vez (cada una tiene 6 s para acabar lo suyo, y a los 7 runit la mata), y después los demás servicios; y arranca la pasarela. Sin peticiones a medias el corte es de unos segundos. La pasarela se vuelve a arrancar aunque falle algo por el camino y, si el updater muriera justo ahí, la arranca el siguiente. Para dejar un servicio desactivado se usa `sv-disable <servicio>`: ni se arranca ni se exige.

`tailscale_web` solo se reinicia si el `tailscaled` que ejecuta no es, byte a byte, el de la versión nueva: reiniciarlo corta las conexiones de todo el mundo. Sigue en marcha aunque se borre la versión con la que arrancó. Su script y el de `netwatch` los escribe `bootstrap.sh`: si se cambian a mano, hay que hacer `sv restart <servicio>`.

Una versión se da por buena cuando:
- la pasarela responde en `/healthz` y, en el puerto propio de cada app que lo tiene (`site.listen`), en `/_hs/healthz`;
- cada app responde en `/health` con la versión nueva o, si no se ha reiniciado, con otra en la que era igual (Dossier, en `/api/health` y sin versión);
- `sv status` da por estables los servicios de `services` que existan en ese servidor (`netwatch`, `tailscale_web`…).

Si no, se vuelve a la anterior, con sus scripts de arranque, y se comprueba igual. El resultado queda en el log del updater y en `~/srv/state/deploys.jsonl`, que es lo que enseña el panel y de donde sale el aviso por Telegram; si la anterior tampoco responde, el texto empieza por «ATENCIÓN». Una versión que no responde se descarta (`~/srv/state/bad`) y se prueba otra vez pasada una hora; si vuelve a fallar, no se reintenta más: hay que publicar otra. Para volver a mano a una versión que ya está en el móvil, `~/srv/current/bin/updater volver`, que sin más enseña cuáles hay. Con claves de firma, publicar otra vez una versión antigua no sirve: el móvil no instala nada anterior a lo que tiene. Los pasos, en [docs/despliegue.md](docs/despliegue.md).

## Acceso público

Tailscale Funnel publica el servidor en una dirección HTTPS propia y envía todo a la pasarela (`127.0.0.1:8100`), que pide entrar antes de llegar al inicio (`/`) o a las apps (`/agenda/`, …). Con una cuenta se llega a todo lo que esa cuenta tiene. El tráfico no pasa por Cloudflare, que en España se bloquea durante los partidos. En el móvil, Tailscale corre en modo userspace como un nodo aparte (servicio `tailscale_web`) compilado con `GOOS=android`, porque la app de Android no hace Funnel.

- **Cuentas:** usuario, contraseña (argon2id) y, si se quiere, un código de verificación con 8 de recuperación. Se gestionan en Administración, y cada persona, la suya en `_cuenta`: contraseña, código y sesiones abiertas.
  - Cada cuenta tiene sus apps permitidas y un rol: `usuario`, o `admin`, que gestiona el contenido compartido de todos.
  - Se entra por `/_login` o, dentro de una app, por `/<app>/_login`, para que una app instalada no salga de su ventana. En el puerto de Dossier, por `/_hs/_login`.
  - Lo delicado (Administración, la contraseña, el código) pide uno dado hace 10 minutos como mucho (`_confirmar`). Un código vale una sola vez.
  - La sesión dura 90 días como máximo y 30 sin uso. Cambiar la contraseña o el código cierra las demás.
  - Límites: 5 contraseñas seguidas por cuenta y red, y luego esperas de 1 a 15 minutos; 20 por red y 100 en total cada 15 minutos; 10 códigos por cuenta cada 15 minutos; y como mucho 2 cálculos argon2 a la vez.
- **Administración** (`/administracion/`): la abre **una** cuenta, la unida (`gateway cuenta vincular`), que además es `admin` y necesita código. Ser `admin` no basta. La primera vez se une sola si solo hay una cuenta `admin` activa.
  - `/login` es la otra puerta: la contraseña del panel (`gateway passwd`) y el mismo código (`gateway totp`). No depende de las cuentas y solo abre Administración. Sesiones de 30 días como máximo y 7 sin uso, y sus propios límites, con 30 en total.
  - Qué hacer si no se puede entrar: [docs/cuentas.md](docs/cuentas.md#no-se-puede-entrar).
- **Público:** el manifiesto y los iconos de cada app, porque el navegador los pide sin cookies al instalarla. En el puerto propio de una app (Dossier) no hay nada suyo público.
- **Agente y clientes MCP:** `Authorization: Bearer <token>`. Cada token vale para unas apps concretas, caduca y puede actuar en nombre de un usuario (`gateway token new <nombre> [apps] [días] [usuario]` o desde el panel). Los tokens no abren el inicio, Mi cuenta ni Administración, y se van con su cuenta.
- **Identidad hacia las apps:** reciben `X-Auth-User`, `X-Auth-Name` (codificado como URL) y `X-Auth-Role`, nunca el token ni las cookies. La pasarela borra esas cabeceras si las manda el cliente, y en Go se leen con `app.User(r)`.
  - Van firmadas en `HS-Identity`, para esa app y por un minuto: una app no puede hacerse pasar por nadie ante otra ([ADR 4](docs/adr/004-cuentas-en-ficheros-e-identidad-firmada.md)).
  - Las rutas y tools con datos exigen una persona (`IsUser()`). `/health` no pide identidad y solo da la versión y si la base responde.
  - La pasarela demuestra además que es ella con una clave (`~/srv/env/proxy.key`, que crea el updater) que cada app lee de `HS_PROXY_KEY_FILE`. Sin esa variable la app no arranca: `/health` no responde y el updater vuelve a la versión anterior.
- **Protecciones de las peticiones:**
  - Las que no son GET deben venir del mismo origen (`Origin`/`Sec-Fetch-Site`), y los formularios del panel llevan token CSRF.
  - CSP estricta en la pasarela, y otra básica (sin iframes) para las apps que no pongan la suya.
  - HSTS.
  - Límites de tamaño y de tiempo por petición, y como mucho 64 peticiones simultáneas.
- **Auditoría** en `~/srv/state/audit.jsonl` (180 días): entradas, tokens, cuentas y acciones de Administración. Lo que puede provocar cualquiera desde fuera va aparte y agrupado, en `audit-fallos.jsonl` (90 días), para que una avalancha no borre lo demás. Lo importante avisa por Telegram, sin decir de quién.
- **Uso** en `~/srv/state/aperturas.json` (180 días): cuántas veces se abre cada app al día, sin de quién ni a qué hora. Sale en Administración, Apps, junto a lo que ocupa cada servicio.
- **Ficheros** de las cuentas, en `~/srv/state`: `gateway-users.json` (nombre, contraseña, apps y rol), `gateway-accounts.json` (su identificador, su código y cuál abre Administración), `gateway-tokens.json`, `gateway-recovery.json`, `llaves.json` (las llaves de acceso, cifradas), `gateway-confirmar.json` (quién pide confirmar Cartera y Papeles), `dispositivos.json` (los móviles con la app, cifrado) y las sesiones. Los códigos de verificación van cifrados con `~/srv/env/clave-cuentas`; el de Administración está en `~/srv/env/gateway.env`. Todo va en la copia de cada noche.
- Las apps deben usar enlaces relativos o respetar `X-Forwarded-Prefix`. Las redirecciones absolutas se corrigen solas.

### La API

`POST /api/v1/<app>/<operación>`, con JSON en los dos sentidos y también para leer. Hoy la tiene Gastos: [api/openapi/gastos.json](api/openapi/gastos.json). Es para programas (un teléfono, un script), y hace lo mismo que la web y el asistente, con los mismos permisos.

```
curl https://<servidor>/api/v1/gastos/movement.create -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" -H "Idempotency-Key: $(uuidgen)" \
  -d '{"concept": "Café", "amount_cents": 120}'
```

- **Quién:** un token de una persona (no de servicio), o la cookie de sesión desde una página de este mismo origen. No hay CORS.
- **Repetir sin miedo:** toda escritura lleva `Idempotency-Key`, una por acción. Si no llega la respuesta, se manda lo mismo con la misma clave: contesta lo que contestó y no lo hace otra vez. Valen 30 días.
- **No pisar:** cada fila tiene un `rev`. Con `if_rev`, si ha cambiado entre medias contesta 409 con cómo está ahora.
- **Ponerse al día:** `POST /api/v1/gastos/changes` da lo creado, cambiado y borrado desde el `since` que se le mande; sin él, todo. Con `reset: true`, lo guardado no sirve (se ha restaurado una copia, o ese aparato lleva más de 90 días sin preguntar): se tira y se empieza sin `since`. Cómo lo hace un cliente está en `cmd/hs/telefono_test.go`.
- **Límites:** 64 KB por petición, 15 s y 120 peticiones por minuto de cada token o cuenta.
- **Errores:** `{"error": {"code", "message", "request_id"}}`. Se decide por `code`; `message` se le puede enseñar a la persona, y `request_id` sale en el log de la app.

Por qué es así, en el [ADR 5](docs/adr/005-una-definicion-por-operacion.md); cómo se escribe una operación, en [docs/CONVENTIONS.md](docs/CONVENTIONS.md#operaciones).

## Inicio y Administración

`/` es el inicio: lo de hoy, una caja para preguntarle a Talia si el chat es de esa cuenta, y las apps. Lo de hoy son tres líneas como mucho de Agenda, Entreno, Hábitos y Libros (`internal/gateway/hoy.go`): se pregunta a todas a la vez y se espera 300 ms; la que no contesta no sale, y sin ninguna el inicio abre igual. Hábitos y Guardados no tienen icono: se abren en Agenda y en Noticias, salvo para quien no tenga la otra. Nunca salen importes, papeles ni nada de Dossier. `/administracion/` es el panel del servidor. Es una PWA instalable, con tema claro u oscuro según el sistema, sin CDN externos ni scripts en línea. Sus secciones, además de un resumen:
- **Apps:** estado por `/health`, versión, abrir y reiniciar, y los servicios runit.
  - Las que comparten proceso (una unidad, `units` en `deploy/apps.json`) salen en Servicios como uno solo, y reiniciar una las reinicia todas: el botón lo dice. Si se caen a la vez, llega un aviso y no uno por app.
  - Si una unidad va con una app por proceso, sale en ámbar con el motivo, y se avisa por Telegram.
  - Una app con un `down` que ha puesto una persona ([cómo se apaga](docs/unidades.md#lo-de-cada-día)) sale como apagada: ni cuenta como caída, ni avisa, ni se reinicia desde aquí.
  - Una retirada (`"retired": true`) es como si no existiera: ni en su dirección, ni en las cuentas, ni en los avisos, ni para el asistente. Quien la tenía permitida la recupera si vuelve.
- **Móvil:** batería, temperatura, memoria, disco, wifi y eventos de `netwatch`.
- **Despliegues:** versión activa, historial del updater, versiones descartadas y copias de la base de datos.
- **Copias:** la copia cifrada de cada noche y las claves públicas que pueden abrirla. Avisa mientras no haya una a salvo en el PC.
- **Cuentas:** las de cada persona, con sus apps y sus sesiones.
- **Talia:** sus claves, su modelo y sus permisos.
- **Avisos:** qué se avisa, cuándo, y si sale también por Telegram. Se leen en `/avisos/`, aparte del chat: [docs/avisos.md](docs/avisos.md).
- **Seguridad:** sesiones, tokens y auditoría.

Cada sección se refresca sola.

Cuando la pasarela no puede dar lo que se le pide (la app no responde, no hay nada en esa dirección, el formulario ha caducado…), un navegador ve una página que lo explica, y la de una app caída se recarga sola cada 5 segundos. Un programa, un `fetch`, `/mcp` y `/dav` reciben el mismo código y una línea de texto: `esPagina`, en `internal/gateway/fallo.go`, decide quién es quién. Solo cambian los errores de la pasarela; los de cada app llegan como los manda.

## Desarrollo

```bash
go vet ./...
TEST_DATABASE_URL=postgres://... go test ./...   # sin la variable, los tests de base de datos se saltan
bash deploy/build.sh --comprobar                 # el paquete del móvil, con Tailscale, sin dejar nada
```

Para arrancar una app en local, sin pasarela ni updater:

```bash
HS_DEV=1 DATABASE_URL=postgres://... ADDR=127.0.0.1:8101 go run ./cmd/hs serve --apps=hola
```

`HS_DEV=1` permite arrancar sin `HS_PROXY_KEY_FILE` y hace que la app crea las cabeceras `X-Auth-*` vengan de quien vengan (por ejemplo, `curl -H 'X-Auth-User: ana'`). Es solo para desarrollo: no debe estar nunca en el servidor. Si `HS_PROXY_KEY_FILE` está puesta, no cambia nada. Los tests no la necesitan.

## En el servidor (Termux)

```bash
sv status $PREFIX/var/service/*                  # estado de los servicios
tail -f $PREFIX/var/log/sv/homeserver-updater/current
sv restart libros                                # las que van juntas, con agenda (docs/unidades.md)
```
