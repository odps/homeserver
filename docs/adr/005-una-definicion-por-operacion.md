# 5. Una definición por operación; la base apunta los cambios

Diciembre de 2026. Vigente. La primera app es Gastos.

Cada cosa que hacía una app estaba escrita dos veces, para la web y para el asistente, y la app del teléfono sería la tercera, con sus propios permisos, sus errores y sus despistes. Desde aquí se define una vez en Go (`platform/ops`) y de ahí salen el formulario, `POST /api/v1/<app>/<operación>` y la tool. Cómo se usa está en [CONVENTIONS](../CONVENTIONS.md#operaciones).

## El contrato sale del código

Los tipos de Go son la definición; el OpenAPI se genera, está en el repositorio y CI lo compara con el de la última versión publicada: añadir vale, quitar o cambiar no.

**Por qué no al revés**, con un fichero de esquema y código generado: serían dos lenguajes, un generador y una dependencia para una sola persona. Y todo es `POST` con el nombre de la operación, no REST: la mitad no son filas (registrar un cobro, repartir presupuestos), y una operación se llama igual en el log, en la tool y en el teléfono.

## Los cambios los apunta un disparador de PostgreSQL

`changes` tiene una línea por fila viva y otra por borrada, sin nada de lo que dice. Un cliente pide lo posterior a lo último que vio.

**Por qué no lo hace el código.** Se le olvidaría a la tarea que escribe de noche, a la cascada de borrar una categoría y, sobre todo, a la versión anterior: al volver atrás, lo que apunte esa versión tiene que llegar al teléfono cuando se vuelva a ir adelante.

**Por qué un cerrojo por persona.** Los números se piden al escribir y se ven al confirmar. Sin él, una escritura larga podría aparecer con un número menor que otro ya leído, y nadie la vería nunca. El precio: una persona no hace dos escrituras a la vez.

**El SQL se copia en cada app**, porque las migraciones publicadas no se tocan. Un arreglo del disparador será una migración por app.

`since` lleva dentro qué base es. Tras restaurar una copia los números se repetirían con otros datos; así se nota, y se dice al cliente que empiece otra vez.

## Lo que borra el asistente lo confirma una persona, con código

La tool no borra: guarda la petición y devuelve una pregunta hecha con lo guardado, no con lo que cuenta el modelo. El código del botón va en `_meta`, que el modelo no recibe, y solo lo puede usar el programa del asistente, con su firma. Lo mismo para escribir cuando la conversación ha leído algo de fuera: es cuando otro puede estar hablando por la persona.

**Por qué no basta con decirle al modelo que pregunte.** Porque un correo le puede decir que no lo haga.

## El dinero, en céntimos; al modelo, en euros

En la API son enteros (`amount_cents`). El modelo recibe y escribe `amount_eur`: con céntimos se equivoca de vez en cuando por cien, y es un error que no se ve. Lo traduce el motor, así que la app solo conoce céntimos. Lo ya cifrado sigue como estaba, en euros.

## Lo que cuesta

- Gastos tiene un 36 % más de código que antes. A cambio tiene API, sincronización, repetición segura y confirmaciones, y el asistente puede borrar, preguntando. Una app nueva sale de `cmd/nueva` con todo eso.
- Borrar una fila no borra lo que se contestó al crearla: sigue cifrado hasta 30 días, para poder repetir la petición.
- El asistente no admite más de 128 tools entre todas las apps y hay 125: al pasar otra app, cada tool nueva hay que ganársela.
- Lo que comparten varias personas (calendarios, libros) aún no cabe: `changes` se ordena por persona.

## Volver atrás

La migración 002 de Gastos solo añade. La versión anterior no usa esas tablas ni columnas, y los disparadores siguen apuntando lo que escriba ella. Un botón pendiente no hace nada en la versión anterior y caduca a los diez minutos.
