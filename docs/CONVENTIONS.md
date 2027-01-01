# Cómo se hace una app

Todas las apps van en un solo binario, `cmd/hs`, que elige cuál ser por el nombre con el que se le llama (`bin/gastos` es un enlace a `bin/hs`). Casi todas comparten además un proceso, la unidad `suite` ([Varias en un proceso](#varias-en-un-proceso)). De ahí salen las tres normas de este documento: una app es un paquete que se importa, solo sabe de fuera lo que le da su `Env`, y no hace nada al inicializarse. Las vigilan los tests de `cmd/hs`: `init_test.go`, y `kit_test.go` para la web y lo común.

`cmd/nueva/_plantilla` es el punto de partida y `apps/gastos`, la de referencia.

## Hacer una app

```
go run ./cmd/nueva recetas "Recetas"                                        # -acento "#2b5c86,#8db8f2"
go run ./cmd/hs openapi -w api/openapi                                      # y cada vez que cambies una operación
ANOTAR_HERRAMIENTAS=1 go test ./cmd/hs -run TestEvaluationTools             # igual, para el examen del asistente (con TEST_DATABASE_URL)
go test ./apps/recetas ./cmd/hs                                             # con TEST_DATABASE_URL
HS_VER=127.0.0.1:8899 go test ./apps/recetas -run TestSee -timeout 0        # para verla
go run ./platform/ui/iconos apps/recetas                                    # al acabar su icon.svg
```

`cmd/nueva` copia su `_plantilla` (una lista con su ficha, tres [operaciones](#operaciones) y sus tests, todo cifrado y por persona) y la apunta en `cmd/hs/apps.go`, en `deploy/apps.json` con el puerto siguiente, en `sealedApps` y en `conAPI`, la lista de la pasarela. Es una herramienta aparte, y no `hs new app`, porque en el móvil no sirve de nada: sería peso, y una orden que escribe ficheros dentro del binario que atiende a la red. Su test hace una app en una copia del código, la compila y la prueba.

Desde ahí: la tabla y qué se cifra (`migrations/001_*.sql`), lo que hace (`store.go`), las operaciones (`ops.go`), las páginas (`web.go`, `web/*.html`), el icono y el acento. Cada tool se clasifica a mano en `apps/asistente/politica.go` (si borra, si trae texto de fuera…): hasta entonces falla `TestEveryToolReviewed`, que es adrede. En cuanto está en `apps.json`, la siguiente release la instala.

## El paquete

- `apps/<app>`, `package <app>`: minúsculas, números y `_`. El mismo nombre en la carpeta, `App.Name`, el schema, `cmd/hs/apps.go` y `deploy/apps.json`.
- `app.go` lleva el comentario del paquete, las migraciones embebidas, `Spec` y `setup`. Lo único que se exporta es `Spec`:

```go
// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "gastos", Title: "Gastos", Migrations: migrations, Keys: &app.Keys{}, Setup: setup, API: describe}
}

func setup(env *app.Env) error {
	svc := newService(env, time.Now)
	o := newOps(env, svc)
	o.reg.Mount()
	env.Go("cobros y avisos", svc.tasks.Run)
	return addWeb(env, o)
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
- **Dónde va cada cosa.** `main` mide 76rem, como la barra, y cada uno de sus hijos directos, 48 como mucho: todo cuelga de la línea de la marca. Lo que tenga que ocupar el ancho entero lleva `.entero`. Con `.reparto`, desde 64rem hay dos columnas: el primer hijo, lo que se lee; el segundo, `.lado`, de 22rem y pegado arriba, lo que se hace. Va debajo de la cabecera y se escribe en el orden del móvil, donde van uno detrás de otro. Sin `:root { --w: … }` en la app.

  ```html
  <header class="hero"><p class="manda">Quedan 282 €</p><div class="hero-meta">para 9 días</div></header>
  <div class="reparto">
    <div>…la lista…</div>
    <div class="lado">…el formulario…</div>
  </div>
  ```

  `.manda` es la cifra o la frase que manda (`.manda.num`, en sans, para números que se comparan); `.titulo`, el de un grupo; `.hero-top`, el `h1` con sus botones al lado.
- **Un botón relleno por pantalla.** `.btn.acento` (54 px) es el gesto propio de la app, uno y solo ese: Apuntar gasto, Empezar, Visto. Donde no lo hay, `.btn.primary`, en tinta, para guardar o confirmar. En una lista no se rellena ninguno: `.row-actions` les pone borde y letra del acento, y `.btn.linea`, lo mismo fuera de ella. Un filtro es un `.chip` que se toca (`<a class="chip" aria-current="true">`), de 44 px.
- **El error, en su campo.** Además de `Error`, la página dice cuál es (`ui.Page{Error: err, Field: "titulo"}`, con el `name` del campo, no el de la operación) y la plantilla, dónde. Debajo del título sale el resumen (lo baja `ui.Kit.Execute`: la plantilla no hace nada); el campo va en rojo, con el texto debajo y el foco en él. El mensaje nombra el campo: «Falta el título.». Si está en un `<details>`, que salga abierto.

  ```html
  <label class="field">Título<input name="titulo" value="{{.Text}}" {{.Invalid "titulo"}}>{{.FieldError "titulo"}}</label>
  ```

  Son de la página: dentro de una pieza que recibe otra cosa, pásale también la página.
- Los números de una gráfica (`.chart .tick`) miden 11 px a cualquier ancho si el `<svg>` es de 480 de `viewBox`; si no, `.chart svg { --vb: 640; }`. Los importes, con `.tnum`, no se parten. Lo vacío es una frase y un botón: `<section class="empty"><p class="big">…</p><a class="btn">…</a></section>`.
- Los estáticos los sirve la app, en `/static/<hash>/…` y para siempre ([ADR 1](adr/001-estaticos-en-cada-app.md)). `/_…` es de la pasarela.
- Todo funciona sin JavaScript. `ui.App.JS` solo evita mandar un formulario dos veces; un script propio va en `web/static` y se pide con `ui.Page.Script`. Ni CDN, ni fuentes de fuera, ni nada en línea: la CSP no lo deja.
- El aspecto: un título en serif, una cifra o una frase que mande, etiquetas en versalitas y mucho aire; líneas finas antes que cajas, y el color solo donde dice algo. Cada página se mira a 360, 768 y 1280, en claro y en oscuro, con muchos datos, con nombres larguísimos, sin nada y con un error. Nada se desplaza de lado a 320. También con la letra del navegador al 150 % y al 200 %: el texto pasa a otra línea, ni se corta ni se sale.
- Accesible: 4,5:1 en el texto y 3:1 en el borde de los campos, 44 px donde se toca, el foco se ve y una etiqueta en cada campo.
- Tras marcar algo se vuelve al mismo sitio, con ancla (`httpx.Back(rw, r, "/hoy#h-3", "guardado")`): la frase sale entonces abajo, a la vista, y se va sola a los 5 s. La pieza `confirm` dice «Borrar…»; si no es eso, el texto del botón va detrás del último: `… "Sí, quitar" "Quitar…"`.
- `ui.App.ShellOnly` pone solo la barra, las pestañas, el pie, los errores y los colores, para una app que aún lleva su hoja. No es para las nuevas.

## Una dentro de otra

Hábitos se ve dentro de Agenda y Guardados (`leer`), dentro de Noticias. Lo dicen `"inside": "agenda"`, en `deploy/apps.json`, y `platform/juntas`, con la barra que pintan las dos. Solo cambia lo que se ve: cada una conserva su puerto, sus datos, su permiso, sus avisos, su API, sus tools y sus direcciones.

- La que lleva a otra tiene en `juntas` una pestaña con `App: "habitos"`. La que va dentro pone `ui.App.Host` y el acento de la otra, y sus `Tabs` salen como chips debajo de la barra: que no se llamen como las de arriba.
- La pasarela dice a cada app, en `Hs-Juntas`, cuáles de las que van con ella tiene la cuenta (`httpx.Juntas(r)`). A quien le falta la otra, cada una se le ve suelta, con su icono en el inicio.
- Para volver a la otra después de guardar, `httpx.BackTo(rw, r, "agenda", "/#h3", "")`. La pasarela solo lo acepta entre las que van juntas.
- `home.get` da las de dentro con `"inside"`, para la app de Android. En Administración y en Exportar salen todas, diciendo dónde van: se administran aparte.
- Para separarlas, quita `inside`.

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
| `platform/ops` | Lo que se puede hacer en la app: la web, la API y las tools, de una vez ([Operaciones](#operaciones)) |
| `platform/app` | `Bad`, `ErrNotFound`, `Cause`; `AddTool`, para una tool que no es una operación |
| `platform/httpx`, `platform/ui` | La web |
| `platform/jobs` | Lo que se hace cada cierto tiempo o una vez al día |
| `platform/avisos` | Entregar a la pasarela los avisos pendientes de una app: todos o ninguno |
| `platform/fmtes` | Euros, números y fechas, para escribirlos y para leerlos |
| `platform/textx` | Comparar sin mayúsculas ni tildes; dejar un texto limpio y con un máximo |
| `platform/seal` | Cifrar lo de cada persona |
| `platform/netguard` | Pedir algo a una dirección que decide otro (un feed, un enlace) |
| `platform/webpush` | Mandar algo a un navegador por su servicio de push |
| `platform/images` | El turno de abrir una imagen |
| `platform/llave` | Comprobar las llaves de acceso (WebAuthn): altas, firmas y retos |
| `platform/statefile` | Escribir un fichero entero o nada |
| `platform/apptest` | Montar la app en un test, llamarla como alguien y verla en un navegador |

- Una app nueva hace sus tools con [operaciones](#operaciones). Las que aún no las tienen las registran con `app.AddTool(env, &mcp.Tool{…}, func(ctx, who app.Identity, in In) (Out, error))`: el esquema sale de `In` y `Out`. En las dos, cambiar un nombre es cambiarle la herramienta al asistente.
- Un paquete entra en `platform` cuando dos apps lo necesitan, y con la versión más estricta de las que había.

## Operaciones

Una operación es algo que se puede hacer en una app, definido una vez en Go. De ahí salen el formulario de la web, `POST /api/v1/<app>/<operación>` y la tool del asistente, con los mismos permisos, límites y errores. El motor es `platform/ops`; la referencia, `apps/gastos/ops.go`, y lo más corto, `cmd/nueva/_plantilla/ops.go`.

```go
o.delete = ops.Add(r, ops.Op[deleteIn, ops.Empty]{
	ID: "item.delete", Title: "Borrar un apunte", Kind: ops.Destructive, Tool: "recetas_borrar",
	Doc:     "Borra un apunte por su id. No se puede deshacer",
	Example: deleteIn{ID: "019b5a60-…"}, Ask: o.askDelete, Handle: o.remove,
})
…
_, err := w.ops.delete.Do(r.Context(), who, deleteIn{ID: uid}) // desde un formulario
```

- `Kind`: `Query` lee, `Command` escribe y `Destructive` borra. De él salen el permiso que hace falta, si se puede repetir y si se pregunta antes. Lo que borra algo es `Destructive`, aunque se llame de otra forma.
- `Tool` vacío: no se ofrece al asistente. Cada una le cuesta en todos los mensajes, y no caben más de 128 entre todas las apps: solo lo que alguien pediría hablando.
- `Doc` es para el modelo; `Example`, para OpenAPI y para los tests, con todos los campos que se escriben. El de una consulta que filtra tiene que encontrar lo que crea el del `*.create`: si uno apunta «Llamar al taller», el otro busca «taller», y si va por meses, los dos en el mismo.
- Lo que crea o cambia una cosa la devuelve en un campo con el nombre de su entidad (`{"item": {…}}`). Para lo que no devuelve nada, `ops.Empty`.

### Dentro de `Handle`

- Es una transacción, `c.Tx`, y **toda** consulta va por ella. Nunca `env.DB`: la app tiene dos conexiones, y se quedaría esperando a sí misma. La hora es `c.Now`.
- Se puede ejecutar dos veces (un interbloqueo): lo que no esté en la base, fuera de `Handle`. Nada de red, ni de IA, ni esperas: mientras dura, esa persona no puede escribir otra cosa, y a los 5 s la siguiente recibe un 503.
- Si devuelve un error no queda nada hecho. Lo que pueda fallar sin importar va en un punto de guardado (`c.Tx.Begin`), porque un error de SQL estropea la transacción entera.
- Los errores: `ops.Invalid("day", "La fecha va como AAAA-MM-DD.")`, `app.ErrNotFound` (también lo que es de otra persona), `ops.Conflict(…)`, y lo demás es un 500 que no cuenta por qué. El texto se le enseña a la persona.
- Lo que hay que hacer cuando ya esté guardado, como despertar una tarea que lo va a leer, con `c.After(func() {…})`: antes de tiempo, no lo encontraría.
- Una tarea de fondo que escribe lo hace con `reg.Write(ctx, owner, …)`, que toma el mismo cerrojo.

### Lo que entra y lo que sale

- Structs con su nombre en JSON, en inglés y en minúsculas. Sin `omitempty` ni `omitzero`, un campo de entrada es obligatorio, y uno de salida viene siempre. Ni `[]byte`, ni tipos que se contengan a sí mismos, ni un campo con el nombre del tipo incrustado que lo lleva.
- El dinero, en céntimos y en un `int64` que acaba en `_cents`. El modelo lo ve en euros (`amount_eur: 12.5`): lo traduce el motor en los dos sentidos.
- `id` es el `uid` de la fila, y `rev`, el número que cambia con ella. El modelo no ve `rev` ni lo marcado con `agent:"-"`.
- En un `*.update` va todo: lo que no se manda, se vacía. Por eso un campo **nuevo** en uno que ya existe es un puntero, y nil quiere decir «no lo toques»: si no, un cliente que aún no lo conoce lo borraría sin saberlo.
- El que cambia o borra lleva `ops.IfRev`, y `Handle` lo comprueba con `in.Check(rev, dto)`: así nadie pisa lo que otro acaba de cambiar.
- Las listas llevan `ops.PageIn` y devuelven `ops.Page[T]`. El cursor es la posición de la última fila, no un número de página, y va cifrado: `c.OpenCursor(in.Cursor, filtro, &pos)` y `c.NextCursor(filtro, pos)`. Los totales son de toda la lista.
- Se puede añadir; no se puede quitar, renombrar ni cambiar de tipo. `api/openapi/<app>.json` está en el repositorio, lo hace `go run ./cmd/hs openapi -w api/openapi`, y CI lo compara con el de la última versión publicada (`cmd/hs/openapi.go` dice qué rompe).

### Lo que se pregunta antes

- Lo que borra y pide el asistente no se hace: la persona ve un botón con lo que dice `Ask` y lo hace ella. Lo mismo con un `Command` si la conversación ha leído algo de fuera (un correo, una página) o si se ha contestado con un botón de los que escribe el modelo.
- `Ask` saca el texto de lo guardado, nunca de lo que dice el modelo, y lleva **todo** lo que se va a escribir, con cada campo por su nombre: una nota que no sale en la pregunta es algo que nadie ha aceptado. Una línea de 600 letras; si no cabe, no se pregunta y se hace en la web.
- `Ask.Rev` es el `rev` de la fila: si cambia entre la pregunta y el botón, no se hace.
- En una app nueva, el botón de borrar no sale hasta que alguien lo permite a mano: la línea de `/interno/ops/confirmar` en `internalCalls` (`platform/app/internas.go`), la app en la lista del asistente y su `<APP>_URL`. Hasta entonces, lo que borra no se le ofrece.

### Sincronizar y repetir

- Lo que sale en `changes` se apunta con `ops.AddEntity(r, "item", load)`: `load` da lo que hay ahora de unos ids. No lleva nada que cambie sin que cambie su fila, como el nombre de una categoría o lo que depende del día.
- Su tabla necesita `uid`, `rev` y **los dos disparadores**, `change_rev` y `change_log`: si faltan, sus cambios no se ven, y eso lo caza `TestContract`. Los números los pone la base y no el código, así que también cuentan lo que escribe una tarea y lo que escribe la versión anterior.
- El SQL está en `cmd/nueva/_plantilla/migrations/001_plantilla.sql` y se copia en cada app: las migraciones no se tocan, y un arreglo de `note_change` será una por app. Si la app tiene una tabla de personas, como `owners` en Gastos, las cuatro tablas la referencian con `ON DELETE CASCADE` y el disparador solo apunta a quien sigue en ella (`apps/gastos/migrations/002_sync.sql`).
- `reg.Purge`, una vez al día: las respuestas guardadas duran 30 días; las confirmaciones, uno; las lápidas, 90. **Borrar una fila no se adelanta a esos plazos**: lo que se contestó al crearla o cambiarla por la API sigue cifrado, y quien repita aquella petición con su clave lo vuelve a leer. Es lo que cuesta poder repetir. En Gastos, si se borra a la persona se va todo con ella.
- Las escrituras de la API llevan `Idempotency-Key`: la misma con lo mismo contesta lo mismo, sin hacerlo otra vez. Las lecturas llevan `ETag`. De nada de esto se ocupa la app, salvo de decir `Live: true` en una consulta que depende de algo que no sale en `changes`: titulares que se recogen para todos, o una tabla sin disparadores. Sin eso contestaría «no ha cambiado» cuando sí. Con ello, el `ETag` es la huella de la respuesta.
- Una app sin entidades (`apps/noticias`, `apps/leer`) no tiene `changes` ni pasa `TestContract`: lo que promete el contrato lo miran sus propios tests. Las cuatro tablas del motor las necesita igual. Tampoco lo pasa `apps/compra`: tiene su entidad y sus disparadores, pero de un texto crea varias cosas (`item.add`), y `Contract` necesita un `*.create`.

### Lo que cumple cualquiera

```go
func TestContract(t *testing.T) {
	apptest.Contract(t, func(t *testing.T) (*app.Env, *ops.Registry) { e := newTestApp(t); return e.env, e.reg })
}
```

Llama a todas las operaciones con su `Example` y mira:

- lo de otra persona: ni por su id, ni en ninguna consulta, que tienen que contestar lo mismo antes y después de que ella escriba; y los permisos;
- los cuerpos mal hechos, repetir, no pisar, las páginas y `changes`;
- que lo que borra sea `Destructive`, lo que se pregunta y que no se haga si cambia el `rev` de la fila;
- lo que ve el modelo, y que un fallo de la base no cuente por qué, dentro de `Handle` y fuera;
- que los textos de los ejemplos no queden en claro en ninguna tabla.

Solo sabe lo que enseñan los ejemplos: una rama a la que no llegan (un filtro, un borrado que depende de un campo), un número en claro o lo que la app escriba por su cuenta (una tarea, un aviso) llevan su test. Y si las cuentas están bien, también.

### Ejemplos para la app de Android

`api/fixtures/<app>/<op>.json` es lo que contesta cada operación que usa la app. Los escribe y los compara un test de Go, y los de Kotlin leen los mismos ficheros, así que ninguno de los dos lados puede cambiar solo.

```go
code, _, body := apptest.API(t, url, "ana", "digest.get", map[string]any{})
apptest.Fixture(t, "noticias", "digest.get", []byte(body)) // -update lo escribe
```

Con el reloj parado y datos de mentira: es público, y tiene que salir siempre igual.

### Lo que no es una operación

- **Ficheros, streams, DAV y OPDS**: rutas normales de la app. Una operación crea la ficha y devuelve su id; el fichero va por su ruta.
- **Lo que tarda**: un `Command` que apunta el trabajo y un `Query` que dice cómo va. Nunca dentro de `Handle`.
- **Lo que comparten varias personas** (los calendarios de Agenda, los libros): aún no se puede. `changes` se ordena con el cerrojo de una sola, y mezclar dos se saltaría cambios. Hará falta una posición por cada una dentro de `since`, que por eso es opaco.

## Migraciones

- Una migración que ya se ha publicado no se toca: el cambio va en otra. De cada una se guarda la suma al aplicarla, y si el fichero cambia, la app no arranca ([ADR 2](adr/002-suma-de-las-migraciones.md)). La línea de su clase no cuenta.

## Exportar

Mi cuenta da a cada persona un ZIP con un JSON por app. La app solo dice qué es suyo, en su `Spec`; lo demás lo hacen `platform/app` y la pasarela:

```go
Exports: []app.Export{{Name: "recetas", Table: "items", Columns: "id, created_at", Sealed: "sealed"}},
```

- Sale lo de `t.owner = $1`; si en esa tabla se dice de otra forma, `Where`. `Sealed` se descifra con el contexto de `Keys`, y `Text: true` es para un texto suelto en vez de un JSON.
- Las columnas se escriben una a una, para que ninguna salga sin querer. `TestExports` (`cmd/hs`) falla con una tabla o una columna que ni salga ni tenga en `noExport` el motivo. Un secreto no sale nunca.
- Un fichero (una foto, un libro) no va en el JSON: se descarga en su app.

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

Los identificadores, en inglés salvo las palabras del dominio que no se traducen bien; los comentarios, los textos y los mensajes del log, en español. Los comentarios dicen por qué. Las operaciones se llaman `<entidad>.<verbo>`, y ellas, sus campos y sus valores van en inglés (`movement.create`, `amount_cents`); las tools, `<app>_<verbo>`, en español, que es como habla con la persona.
