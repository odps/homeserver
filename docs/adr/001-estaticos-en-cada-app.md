# 1. Cada app sirve sus estáticos

Diciembre de 2026. Vigente.

La hoja de estilos, el icono y los scripts comunes (`platform/ui`) van dentro de cada app, que los sirve ella misma en `/static/<hash del contenido>/<nombre>`, para siempre y comprimidos. La pasarela no los conoce.

**Por qué.** El updater solo reinicia lo que cambia: durante un despliegue, y después de una vuelta atrás a medias, la pasarela y una app pueden ser de versiones distintas. Si la hoja la sirviera la pasarela, una app nueva podría pedir unos estilos que aún no existen, o una vieja, unos que ya no.

**Lo que cuesta.** La misma hoja se baja una vez por app (unos 7 KB comprimida) en vez de una para todas. Con el hash en la dirección solo se baja otra vez cuando cambia. En el binario está una sola vez.

**Una página abierta desde antes** pide el hash viejo: se le da el fichero de ahora, sin que el navegador lo guarde con esa dirección. Lo mismo a quien lo pide sin hash (`/static/icon.svg`, que es fija porque la usa la pasarela en la entrada).
