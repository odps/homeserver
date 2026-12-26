# Cómo se hace una app

Todas las apps van en un solo binario, `cmd/hs`, que elige cuál ser por el nombre con el que se le llama (`bin/gastos` es un enlace a `bin/hs`). Casi todas comparten además un proceso, la unidad `suite` ([Varias en un proceso](#varias-en-un-proceso)). De ahí salen las tres normas de este documento: una app es un paquete que se importa, solo sabe de fuera lo que le da su `Env`, y no hace nada al inicializarse. Las vigilan los tests de `cmd/hs`: `init_test.go`, y `kit_test.go` para la web y lo común.

`cmd/nueva/_plantilla` es el punto de partida y `apps/gastos`, la de referencia.

## Hacer una app

```
go run ./cmd/nueva recetas "Recetas"                                        # -acento "#2b5c86,#8db8f2"
go test ./apps/recetas ./cmd/hs                                             # con TEST_DATABASE_URL
HS_VER=127.0.0.1:8899 go test ./apps/recetas -run TestSee -timeout 0        # para verla
go run ./platform/ui/iconos apps/recetas                                    # al acabar su icon.svg
```

`cmd/nueva` copia su `_plantilla` (una lista con su ficha, tres tools y sus tests, todo cifrado y por persona) y la apunta en `cmd/hs/apps.go`, en `deploy/apps.json` con el puerto siguiente y en `sealedApps`. Es una herramienta aparte, y no `hs new app`, porque en el móvil no sirve de nada: sería peso, y una orden que escribe ficheros dentro del binario que atiende a la red. Su test hace una app en una copia del código, la compila y la prueba.

Desde ahí: la tabla y qué se cifra (`migrations/001_*.sql`), lo que hace (`store.go`), las páginas (`web.go`, `web/*.html`), las tools (`mcp.go`), el icono y el acento. Cada tool se clasifica a mano en `apps/asistente/politica.go` (si borra, si trae texto de fuera…): hasta entonces falla `TestEveryToolReviewed`, que es adrede. En cuanto está en `apps.json`, la siguiente release la instala.

## El paquete

- `apps/<app>`, `package <app>`: minúsculas, números y `_`. El mismo nombre en la carpeta, `App.Name`, el schema, `cmd/hs/apps.go` y `deploy/apps.json`.
- `app.go` lleva el comentario del paquete, las migraciones embebidas, `Spec` y `setup`. Lo único que se exporta es `Spec`:

```go
// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "gastos", Title: "Gastos", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := newService(env, time.Now)
	env.Go("cobros y avisos", svc.tasks.Run)
	addTools(env, svc)
	return addWeb(env, svc)
}
```

- `Spec` solo describe: ni lee la configuración ni abre nada. Eso es de `setup`, que si devuelve un error impide que la app arranque.
- `Keys` si cifra algo (`Dir` va vacío: es su `DATA_DIR`), y entonces también en `sealedApps` (`platform/app/clave_apps_test.go`).
- Se apunta en `cmd/hs/apps.go`: un import y una línea.
- Una app no importa a otra: se hablan por `/interno/…` ([Quién llama](#quién-llama)).

## Varias en un proceso

Qué apps van juntas lo dice `units`, en `deploy/apps.json` ([para qué y por qué así](adr/003-varias-apps-en-un-proceso.md)); `hs serve --apps=agenda:8105,…` las arranca con `app.RunUnit`. Cada una es como si fuera sola: su puerto, su rol, sus conexiones, su `DATA_DIR`, su `env/<app>.env`, su `/health` y su `app=` en el log. Si una no arranca (una migración, una clave, el puerto, un pánico en `setup`), se registra, se repite sola a los pocos segundos y las demás ni se enteran.

Lo que no se separa es la memoria. Agotarla, escribir a la vez en un mapa o un pánico en una goroutine sin red acaban con el proceso, y con todas. Por eso:

- Nada de `go` a secas: `env.Go`, `env.Once` o `app.Safe` dentro ([Trabajo de fondo](#trabajo-de-fondo)).
- Nada que sea de todo el proceso: `os.Getenv`, `os.Exit`, `os.Chdir`, señales, `log`, `slog` sin `env.Log`, `http.DefaultClient`. Un estado que se guarde en una variable del paquete lo comparten también los reintentos de la app.
- Una imagen se abre cuando toca: `images.Turn`, uno para todas las apps del proceso. Y lo grande, siempre con un máximo.

Lo miran `init_test.go` y `unidad_test.go`, en `cmd/hs`: este arranca a la vez todas las que pueden ir juntas, con `-race` en CI.

## Inicialización

Cada proceso inicializa los paquetes de todas las apps, también los de las que no lleva.

- Tablas grandes, datos embebidos que hay que leer y grupos de expresiones regulares: con `sync.OnceValue`, y se usan llamando a la función.

```go
var catalog = sync.OnceValue(func() []food { return parse(catalogCSV) })
```

- Las plantillas las lee `httpx.New`, en `setup`: si están mal, la app no arranca y el updater vuelve a la versión anterior, en vez de fallar al abrir la página.
- Prohibido: `func init()`, leer ficheros o variables de entorno, la red, goroutines, y registrar algo para todo el proceso (`flag`, `expvar`, `http.DefaultServeMux`, drivers de `database/sql`, tipos MIME). La hora de Madrid es `hora.Madrid` (`platform/hora`).
- Los formatos de `image` también son de todo el proceso: `image.Decode` abre los que importe cualquier app. Antes de llamarlo, mira por los primeros bytes que sea uno de los tuyos (`http.DetectContentType`).
- Vale lo pequeño: constantes, errores, mapas cortos y alguna expresión regular suelta. El límite, 48 KB y 500 reservas por paquete, está en `cmd/hs/init_test.go`; `go test ./cmd/hs -run InitIsCheap -v` dice lo que gasta cada uno.
- Dos excepciones, en `platform`: `version` lee el fichero `VERSION` y `netfix` pone el DNS de Android.

## Configuración

- `env.Config("AGENDA_URL", "http://127.0.0.1:8105")` en `setup`, y de ahí se pasa a quien lo necesite. Nunca `os.Getenv`: es del proceso, no de la app.
- `env.DataDir` es la carpeta de la app; nunca está vacía.
- Nada de lo que da `env` se guarda en variables del paquete.
- En la unidad, `env/<app>.env` se lee como datos (`app.ReadEnv`): `CLAVE=valor` o `CLAVE='valor'`, y nada que `sh` leyera de otra forma. Lo que no esté ahí sale del proceso, salvo `DATABASE_URL`, `ADDR` y `DATA_DIR`.

## La web

Una app dice cómo es y registra sus páginas; el aspecto lo pone `platform/ui`, y quién pide, los límites, las cabeceras y los errores, `platform/httpx`.

```go
site, err := httpx.New(env, ui.App{
	Title: "Gastos", Accent: ui.Accent{Light: "#1f6a66", Dark: "#72d1c8"},
	Tabs: []ui.Tab{…}, Foot: "Tus gastos, cifrados en tu servidor.", Web: webFS,
	Funcs: template.FuncMap{"euros": fmtes.Euros}, Flashes: map[string]string{"guardado": "Guardado."}, JS: true,
})
w := &web{site, svc}
w.Get("/nota/{id}", w.page)
w.Post("/nota/{id}", w.save)
w.Delete("/nota/{id}", w.remove) // POST /nota/{id}/borrar, que pregunta antes
```

- Una página es `func(rw, r, who app.Identity) error`: la persona ya está comprobada, `{id}` es un id (`httpx.ID(r)`) y el formulario, leído (`r.PostForm`). Nunca `http.Error`: se devuelve el error. `app.ErrNotFound` es un 404; `app.Bad("Falta la fecha.")`, lo que la persona puede arreglar; lo demás, un 500 que se registra y no cuenta por qué. Una ruta registrada con `HandleFunc` lee su formulario con `httpx.Form`, que responde el 413 o el 400.
- Lo que reciben las plantillas lleva dentro un `ui.Page`. Si un formulario no vale, se pinta otra vez con lo escrito y `ui.Page{Error: err}`: `Render` solo enseña los `app.Bad`; un error de verdad lo devuelve. Si vale, `return httpx.Back(rw, r, "/nota/3", "guardado")`: el aviso es una clave de `Flashes`, nunca un texto en la dirección.
- Cada plantilla empieza con `{{template "head" .}}` y acaba con `{{template "foot" .}}`. Las piezas (`monthnav`, `options`, `empty`, `confirm`, `bars`) están en `platform/ui/layout.html`, y las clases, en `base.css`; todas juntas se ven con `HS_VER=127.0.0.1:8899 go test ./platform/httpx -run TestMuestra -timeout 0`.
- Los colores y las medidas salen de `platform/ui/tokens.json`, que hace `tokens.css` (`go test ./platform/ui -run TestTokens -update`). Una app solo declara su acento, y no arranca si no se lee. Su `web/static/app.css` va detrás de la hoja común y es solo para lo suyo: ni colores a mano ni otra versión de una clase que ya existe. Si la pieza le vale a otra app, va a `base.css`.
- Los estáticos los sirve la app, en `/static/<hash>/…` y para siempre ([ADR 1](adr/001-estaticos-en-cada-app.md)). `/_…` es de la pasarela.
- Todo funciona sin JavaScript. `ui.App.JS` solo evita mandar un formulario dos veces; un script propio va en `web/static` y se pide con `ui.Page.Script`. Ni CDN, ni fuentes de fuera, ni nada en línea: la CSP no lo deja.
- El aspecto: un título en serif, una cifra o una frase que mande, etiquetas en versalitas y mucho aire; líneas finas antes que cajas, y el color solo donde dice algo. Cada página se mira a 360, 768 y 1280, en claro y en oscuro, con muchos datos, con nombres larguísimos, sin nada y con un error. Nada se desplaza de lado a 320. También con la letra del navegador al 150 % y al 200 %: el texto pasa a otra línea, ni se corta ni se sale.
- Accesible: 4,5:1 en el texto y 3:1 en el borde de los campos, 44 px donde se toca, el foco se ve y una etiqueta en cada campo.
- `ui.App.ShellOnly` pone solo la barra, las pestañas, el pie, los errores y los colores, para una app que aún lleva su hoja. No es para las nuevas.

## Quién llama

Antes de que un handler o una tool lea la petición, `platform/app` ya ha comprobado de quién viene. A la app le basta con `app.Identity` (la que recibe una página o una tool, o `app.User(r)`): vacía, es anónima.

- La pasarela firma cada petición en `HS-Identity` (`platform/identidad`): quién es, para qué app y por un minuto. La app pide a la pasarela la clave pública, por `HS_GATEWAY_URL`, y la vuelve a pedir si una firma no cuadra, así que reiniciar la pasarela no echa a nadie. Una firma mala es anónima, aunque traiga la clave compartida (`platform/proxykey`).
- Sin firma, la clave compartida aún vale. Cada app cuenta en `/health`, solo para la pasarela, cuántas peticiones la necesitan: es lo que dirá cuándo quitarla.
- Para llamar a otra app: `sign := env.SignTo("agenda")` en `setup`, y `sign(req)` con la petición ya hecha. La ruta es `POST /interno/…`, el handler empieza con `if !app.Internal(r)`, y la llamada se apunta en `internalCalls` (`platform/app/internas.go`): sin eso se rechaza, y un test compara la lista con el código.
- En los tests no se firma: `apptest` pone la identidad como la deja la puerta.

## Lo común

Antes de escribir un ayudante, mira si está. Una app no lleva su copia de nada de esto:

| Paquete | Para qué |
|---|---|
| `platform/app` | `AddTool` (una tool de una persona), `Bad`, `ErrNotFound`, `Cause` |
| `platform/httpx`, `platform/ui` | La web |
| `platform/jobs` | Lo que se hace cada cierto tiempo o una vez al día |
| `platform/fmtes` | Euros, números y fechas, para escribirlos y para leerlos |
| `platform/textx` | Comparar sin mayúsculas ni tildes; dejar un texto limpio y con un máximo |
| `platform/seal` | Cifrar lo de cada persona |
| `platform/netguard` | Pedir algo a una dirección que decide otro (un feed, un enlace) |
| `platform/images` | El turno de abrir una imagen |
| `platform/statefile` | Escribir un fichero entero o nada |
| `platform/apptest` | Montar la app en un test, llamarla como alguien y verla en un navegador |

- Una tool se registra con `app.AddTool(env, &mcp.Tool{…}, func(ctx, who app.Identity, in In) (Out, error))`. El esquema sale de `In` y `Out`; cambiar un nombre es cambiarle la herramienta al asistente.
- Un paquete entra en `platform` cuando dos apps lo necesitan, y con la versión más estricta de las que había.

## Migraciones

- Una migración que ya se ha publicado no se toca: el cambio va en otra. De cada una se guarda la suma al aplicarla, y si el fichero cambia, la app no arranca ([ADR 2](adr/002-suma-de-las-migraciones.md)). La línea de su clase no cuenta.

## Trabajo de fondo

- Lo que se hace cada cierto tiempo va con `platform/jobs`: `env.Go("cobros y avisos", svc.tasks.Run)`, donde `tasks` es un `jobs.New(env.Log, now, &jobs.Job{Name: …, Do: …, From: 9 * time.Hour})`. Lo que falla se repite, así que lo que no pueda salir dos veces (un aviso) lo apunta `Do` en la base de datos.
- `env.Go("nombre", run)` a secas, para otro bucle que dura lo que la app. Su contexto se cancela al parar, y `run` tiene que volver entonces. Si entra en pánico, se registra y arranca otra vez a los 10 s, y cada vez más tarde si se repite; mientras, `/health` da 503.
- Al arrancar otra vez, lo que hay en memoria sigue como estaba. El estado de la pasada (qué se ha hecho hoy) es local de `run` o se pone a cero al empezar, y los candados se sueltan con `defer`.
- `env.Once("nombre", fn)` para un trabajo suelto que sigue después de responder. Si entra en pánico, se registra y no se repite. A quien no tenga el `env` se le pasa la función.
- `go`, solo dentro de una función que espera a que acabe, y con `app.Safe`: un pánico ahí se lleva a todas las apps del proceso. El fallo se pone antes, y lo quita quien acaba bien:

```go
go func() {
	defer wg.Done()
	errs[i] = errUpstream
	app.Safe(log, "consultar una fuente", func() { pages[i], errs[i] = search(ctx, names[i]) })
}()
```

- Nada de `context.Background()`: el contexto de la petición, el de la tarea, o `context.WithoutCancel(ctx)` con un plazo para lo que hay que acabar aunque se cancele.
- Al parar, primero acaban las peticiones a medias (6 s) mientras las tareas siguen; luego se cierra la base, dejando medio segundo a lo que se esté guardando, y al final se cancelan las tareas. Una tarea se puede cortar entre dos consultas: lo que no se pueda repetir va en una transacción.

## Tests

- `apptest.NewEnv(t, Spec())` da un `Env` con la base de datos migrada; con él se monta la app como en `setup`, pero con el reloj del test. `apptest.Do` y `apptest.Call` la llaman como una persona, y `BrokenDatabase`, `NoticesOnce` y `NoPlain` comprueban lo que toda app tiene que cumplir. Lo que se repite se prueba con `Loop.Pass`, sin esperar.
- Para arrancar la app entera, `dbtest.Database(t, "<app>")` y `app.Serve(ctx, Spec(), conf, log)`, donde `conf` es una función y no hace falta tocar el entorno.
- Un cambio de comportamiento lleva un test que falla sin él.

## Nombres

Los identificadores, en inglés salvo las palabras del dominio que no se traducen bien; los comentarios, los textos y los mensajes del log, en español. Los comentarios dicen por qué. Las tools se llaman `<app>_<verbo>`.
