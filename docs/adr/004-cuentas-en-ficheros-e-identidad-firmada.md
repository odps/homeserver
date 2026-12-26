# 4. Las cuentas, en ficheros; la identidad, firmada por la pasarela

Diciembre de 2026. Vigente.

## Las cuentas están en `~/srv/state`, no en PostgreSQL

`gateway-users.json` conserva su formato: nombre, contraseña, apps y rol. Lo nuevo (un identificador por cuenta, su código de verificación, cuál abre Administración) va aparte, en `gateway-accounts.json`.

**Por qué ficheros.** Hay que poder entrar justo cuando la base de datos no arranca: es cuando más falta hace Administración. Son pocas cuentas y se escriben poco.

**Por qué dos.** La versión anterior lee el primero y no conoce el segundo. Si el código fuera un campo más del primero, al volver atrás y tocar una cuenta se perdería: esa versión reescribe el fichero solo con lo que entiende. Así se va y se vuelve sin convertir nada, y al arrancar se casan los dos.

**Lo que tiene que cumplirse siempre:**

1. Cada fichero se escribe entero o no se escribe (`platform/statefile`), y con `gateway.lock` cogido: la consola y la pasarela tocan los mismos.
2. Si no se puede leer, no se da por vacío. Una cuenta que tenía código no entra sin él porque falte un fichero; se dice, y se repara a mano.
3. Lo que da un permiso se escribe después de lo que lo limita. Un corte deja a alguien con menos, nunca con más.
4. Un código o uno de recuperación queda apuntado como gastado antes de aceptarlo.

Administración la abre una sola cuenta, por decisión: ser `admin` en las apps no basta. `/login`, con su contraseña y sin mirar las cuentas, queda como salida si se rompen.

## Las apps saben quién llama por una firma

La pasarela firma cada petición que pasa a una app (`HS-Identity`, ed25519, `platform/identidad`): quién es, para qué app y por un minuto. La clave vive en la memoria de la pasarela y cambia en cada arranque; la app pide la pública y la vuelve a pedir si una firma no le cuadra. Entre apps, `HS-Interna` va sellada con la clave compartida para una app y una ruta concretas, y solo valen las llamadas de la lista de `platform/app/internas.go`.

**Por qué.** La clave compartida (`proxy.key`) viajaba en cada petición, y con ella cualquier app podía hacerse pasar por cualquiera ante las demás. Con una firma asimétrica, una app puede comprobar una identidad pero no inventarla, ni usar en otra la que le ha llegado.

**Por qué la clave compartida sigue viajando.** Al desplegar, y al volver atrás, la pasarela y las apps son un rato de versiones distintas: tienen que entenderse las cuatro combinaciones. Se dejará de mandar cuando ninguna app la necesite en 7 días (Administración, Seguridad), y en una versión aparte, porque a partir de ahí no se puede volver a la anterior a esta.

**Lo que no arregla.** Todos los procesos son del mismo usuario de Android, así que quien ejecute código en uno puede leer los ficheros de los demás, y las apps de una unidad comparten memoria. Protege de un fallo en una app, no de una app maliciosa.
