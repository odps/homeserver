# 3. Varias apps en un proceso, en el servicio de la primera

Diciembre de 2026. Vigente.

Las apps de una unidad (`units`, en `deploy/apps.json`) comparten un proceso, `hs serve --apps=…`. Cada una conserva su puerto, su rol, sus conexiones, su carpeta y su configuración, y las demás le hablan como si fuera sola. El proceso vive en la carpeta de runit de la primera, la anfitriona. Las otras mantienen la suya, con su script de siempre y un `down` con una marca del updater (`platform/servicios`).

**Por qué juntas.** Cada proceso de Go cuesta varios megas aunque no haga nada, y eran quince. Libros, que recibe ficheros grandes de cualquiera, y el asistente, que lanza otros programas, siguen solos: si se quedan sin memoria, que no se lleven a nadie. Dossier es de Node.

**Por qué no un servicio `suite`.** Quien instala una versión, o vuelve a otra, es el updater que hay en el móvil, que puede ser anterior a las unidades. Uno de esos quita las marcas y reescribe los scripts de cada app, y con eso lo deja todo suelto sin saber nada de esto. Un servicio `suite` no lo conocería: seguiría en marcha con todos los puertos, y no habría vuelta atrás. Se probó, y es lo que pasaba.

**Lo que tiene que cumplirse siempre**, aunque maten al updater o se vaya la luz:

1. Si la versión activa no tiene unidades, en el disco ya está cada app suelta. Se suelta antes de cambiar de versión, no después.
2. Toda app que tiene que ir está en algún servicio que runit arranca solo. Primero se escribe lo que pone en marcha y después lo que quita.

Lo hace `internal/updater/monta.go`, y `TestCortes` corta en cada escritura y en cada orden. No se cambia ese orden sin mirar ese test.

**La línea de `hs serve` es un formato entre versiones.** Tras un corte, el script de una lo puede ejecutar el `hs` de otra. Una app que no conoce se la salta; con una opción que no conoce, no arranca. Lo que haya que añadir va en una variable de entorno, o en dos versiones: en la primera se entiende y en la segunda se usa.

**Lo que cuesta.** Una app que agota la memoria, o un error fatal de Go, tira las trece; runit las levanta en un segundo. Cambiar una las reinicia todas. Si juntas no responden, el updater las separa y se queda con esa versión; si alguna vez fueron bien, no, porque entonces la causa es otra. `updater separar` lo hace a mano.
