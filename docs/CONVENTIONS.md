# Cómo se hace una app

Todas las apps van en un solo binario, `cmd/hs`, que elige cuál ser por el nombre con el que se le llama (`bin/gastos` es un enlace a `bin/hs`). Hoy cada una corre en su proceso, pero más adelante varias compartirán uno. De ahí salen las tres normas de este documento: una app es un paquete que se importa, solo sabe de fuera lo que le da su `Env`, y no hace nada al inicializarse. Las vigilan los tests de `cmd/hs` (`init_test.go`).

`apps/hola` es la más pequeña y `apps/gastos` la de referencia.

## El paquete

- `apps/<app>`, `package <app>`: minúsculas, números y `_`. El mismo nombre en la carpeta, `App.Name`, el schema, `cmd/hs/apps.go` y `deploy/apps.json`.
- `app.go` lleva el comentario del paquete, las migraciones embebidas, `Spec` y `setup`. Lo único que se exporta es `Spec`:

```go
// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "gastos", Title: "Gastos", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, log: env.Log, now: time.Now}
	env.Go("cobros y avisos", svc.run)
	(&web{svc: svc}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
```

- `Spec` solo describe: ni lee la configuración ni abre nada. Eso es de `setup`, que si devuelve un error impide que la app arranque.
- `Keys` si cifra algo (`Dir` va vacío: es su `DATA_DIR`), y entonces también en `sealedApps` (`platform/app/clave_apps_test.go`).
- Se apunta en `cmd/hs/apps.go`: un import y una línea.
- Una app no importa a otra: se hablan por `/interno/…`, con `env.SignInternal(req)`.

## Inicialización

Cada proceso inicializa los paquetes de todas las apps, así que lo que cueste uno se paga unas quince veces en el móvil.

- Plantillas, tablas grandes, datos embebidos que hay que leer y grupos de expresiones regulares: con `sync.OnceValue`, y se usan llamando a la función.

```go
var pages = sync.OnceValue(func() *template.Template {
	return template.Must(template.New("").ParseFS(webFS, "web/*.html"))
})
```

- Las plantillas se piden una vez en `routes` (`pages()`): si están mal, la app no arranca y el updater vuelve a la versión anterior, en vez de fallar al abrir la página.
- Prohibido: `func init()`, leer ficheros o variables de entorno, la red, goroutines, y registrar algo para todo el proceso (`flag`, `expvar`, `http.DefaultServeMux`, drivers de `database/sql`, tipos MIME). La hora de Madrid es `hora.Madrid` (`platform/hora`).
- Los formatos de `image` también son de todo el proceso: `image.Decode` abre los que importe cualquier app. Antes de llamarlo, mira por los primeros bytes que sea uno de los tuyos (`http.DetectContentType`).
- Vale lo pequeño: constantes, errores, mapas cortos y alguna expresión regular suelta. El límite, 48 KB y 500 reservas por paquete, está en `cmd/hs/init_test.go`; `go test ./cmd/hs -run InitIsCheap -v` dice lo que gasta cada uno.
- Dos excepciones, en `platform`: `version` lee el fichero `VERSION` y `netfix` pone el DNS de Android.

## Configuración

- `env.Config("AGENDA_URL", "http://127.0.0.1:8105")` en `setup`, y de ahí se pasa a quien lo necesite. Nunca `os.Getenv`: es del proceso, no de la app.
- `env.DataDir` es la carpeta de la app; nunca está vacía.
- Nada de lo que da `env` se guarda en variables del paquete.

## Trabajo de fondo

- `env.Go("nombre", svc.run)` para un bucle que dura lo que la app. Su contexto se cancela al parar, y `run` tiene que volver entonces. Si entra en pánico, se registra y arranca otra vez a los 10 s, y cada vez más tarde si se repite; mientras, `/health` da 503.
- Al arrancar otra vez, lo que hay en memoria sigue como estaba. El estado de la pasada (qué se ha hecho hoy) es local de `run` o se pone a cero al empezar, y los candados se sueltan con `defer`.
- `env.Once("nombre", fn)` para un trabajo suelto que sigue después de responder. Si entra en pánico, se registra y no se repite. A quien no tenga el `env` se le pasa la función.
- `go` a secas, solo dentro de una función que espera a que acabe: un pánico ahí se lleva el proceso entero.
- Nada de `context.Background()`: el contexto de la petición, el de la tarea, o `context.WithoutCancel(ctx)` con un plazo para lo que hay que acabar aunque se cancele.
- Al parar, primero acaban las peticiones a medias (6 s) mientras las tareas siguen; luego se cierra la base, dejando medio segundo a lo que se esté guardando, y al final se cancelan las tareas. Una tarea se puede cortar entre dos consultas: lo que no se pueda repetir va en una transacción.

## Tests

- Con `dbtest.Migrated(t, migrations)`, un schema por test; para arrancar la app entera, `dbtest.Database(t, "<app>")` y `app.Serve(ctx, Spec(), conf, log)`, donde `conf` es una función y no hace falta tocar el entorno.
- Un cambio de comportamiento lleva un test que falla sin él.

## Nombres

Los identificadores, en inglés salvo las palabras del dominio que no se traducen bien; los comentarios, los textos y los mensajes del log, en español. Los comentarios dicen por qué. Las tools se llaman `<app>_<verbo>`.
