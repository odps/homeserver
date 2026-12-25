# 2. Una migración aplicada no se cambia, y se comprueba

Diciembre de 2026. Vigente.

Al aplicar una migración se guarda la suma de su fichero en `platform_meta` (`migracion/NNN`). Si al arrancar la de una ya aplicada no es la misma, la app no arranca y dice cuál es; antes solo lo avisaba en el registro. Se miran todas antes de aplicar ninguna.

**Por qué.** Cambiar un fichero ya aplicado no hace nada en las bases de datos que existen, pero sí en las de los tests, que empiezan de cero: todo pasa en CI, y la app falla en el móvil, quizá días después y a mitad de algo. Si no arranca, el updater vuelve solo a la versión anterior.

**Lo que no cuenta.** La línea de la clase de la migración, que es para quien aprueba la release, y los finales de línea, que no son iguales en Windows.

**Las que ya estaban aplicadas** por una versión que no guardaba la suma se dan por buenas como están, y se guarda la de ahora. No hay ninguna columna nueva: la versión anterior sigue funcionando con la misma base de datos.

**Si pasa:** dejar el fichero como estaba y poner el cambio en una migración nueva. La suma guardada no se toca.
