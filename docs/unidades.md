# Las apps que van juntas

Agenda, Cartera, Casa, Coche, Compra, Entreno, Gastos, Hábitos, Guardados (`leer`), Noticias, Papeles y Series comparten un proceso, la unidad `suite`, para gastar menos memoria. Lo dice `units`, en `deploy/apps.json`. Libros, el asistente y Dossier van cada una en el suyo. Por qué se hace así, en el [ADR 3](adr/003-varias-apps-en-un-proceso.md).

Ese proceso está en el servicio de la primera de la lista, **`agenda`**. Los de las demás existen, pero están apagados con un fichero `down` que dice `homeserver-updater`: no lo borres.

Las órdenes son para el móvil, por SSH. Lo que cambia `deploy/apps.json` se despliega como todo ([Desplegar](despliegue.md)).

## Lo de cada día

- **Reiniciar una:** desde Administración, o con `sv restart $PREFIX/var/service/agenda`. Se reinician todas. `sv restart` con otra, como `gastos`, no sirve: arranca una copia que no puede atender, y el updater la para en un par de minutos.
- **Ver el log de una:** `grep -h app=gastos $PREFIX/var/log/sv/*/current`.
- **Apagar una:** `: > $PREFIX/var/service/gastos/down`. Ese fichero, vacío, es la marca de una persona. En un par de minutos sale del proceso, y las demás se cortan un momento. Mientras, ni se comprueba ni avisa. Para encenderla, `sv-enable gastos`. `sv-disable gastos` no basta: el fichero ya está, y lo deja como estaba; una que va sola sí se apaga con `sv-disable`. Si apagas `agenda`, el proceso pasa al servicio de la siguiente de la lista.
- **Parar una un rato**, para restaurar sus datos: `sv down` solo sirve con las que van solas y con `agenda`, que las para a todas. Dura hasta que la vuelvas a arrancar, se despliegue algo o se reinicie el updater.

Al volver a una versión de antes de las unidades, una app apagada se enciende: esas versiones no hacen caso del `down` en las apps.

## Sacar una a su propio proceso

Quítala de la lista de `units` y despliega. Sigue siendo la misma app, con su puerto y sus datos; las demás siguen juntas. Si es de las que gastan, ponle un límite de memoria:

```json
{ "name": "papeles", "port": 8107, "title": "Papeles", "memory_mb": 128 }
```

Para separarlas todas, quita `units` entero. Para volver a meter una, ponla al final de la lista, sin `memory_mb`: dentro, el límite es el de la unidad.

## Retirar una

Pon `"retired": true` en su línea de `deploy/apps.json`, sin quitarla de la lista ni de `units`, y despliega. Deja de arrancar y de comprobarse, y desaparece de Administración, del inicio y del asistente. **No se borra nada:** su base de datos, sus ficheros su servicio (parado) y los permisos de cada cuenta siguen en el móvil y en las copias. Para que vuelva, quítalo. Así está `hola`, la de prueba, desde diciembre de 2026:

```json
{ "name": "hola", "port": 8101, "title": "Hola", "hidden": true, "retired": true }
```

## Que una se vea dentro de otra

Es otra cosa: `"inside"` no junta procesos, solo lo que se ve ([cómo](CONVENTIONS.md#una-dentro-de-otra)). Da igual en qué unidad esté cada una. Si se retira la de fuera, la de dentro vuelve a salir suelta.

## Si juntas no van

**Una versión nueva que no responde con las apps juntas y separadas sí** se queda, con una app por proceso, y avisa: sale como «separada» en Despliegues, con el motivo. Gasta más memoria, pero todo funciona. No hay que hacer nada con prisa. La versión siguiente las vuelve a juntar; si el motivo es siempre la misma app, sácala de la lista.

Si no responde de ninguna de las dos formas, el móvil vuelve solo a la versión anterior, como siempre.

**Si iban bien y empiezan a ir mal** (una se lleva la memoria de todas, por ejemplo), el móvil no las separa solo. Sepáralas tú:

- **Por SSH**, sin cambiar de versión. Dura hasta la versión siguiente:

  ```
  ~/srv/current/bin/updater separar el motivo
  ~/srv/current/bin/updater agrupar              # para volver a juntarlas
  ```
- **Sin SSH**, y para siempre: saca la app que da problemas, como arriba.

## Antes de aprobar la primera versión que las junta

Mira en el móvil si hay alguna app apagada a mano:

```
ls $PREFIX/var/service/*/down
```

Hasta esa versión, el updater arranca las apps aunque tengan ese fichero. Desde ella, la que lo tenga se queda apagada de verdad.
