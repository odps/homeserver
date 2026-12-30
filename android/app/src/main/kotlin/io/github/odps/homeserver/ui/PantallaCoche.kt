package io.github.odps.homeserver.ui

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Coche
import io.github.odps.homeserver.nucleo.CocheApunte
import io.github.odps.homeserver.nucleo.CocheEstado
import io.github.odps.homeserver.nucleo.CocheGasolineras
import io.github.odps.homeserver.nucleo.CocheHecho
import io.github.odps.homeserver.nucleo.CocheMes
import io.github.odps.homeserver.nucleo.CocheQueda
import io.github.odps.homeserver.nucleo.CocheRepostaje
import io.github.odps.homeserver.nucleo.CocheTarea
import io.github.odps.homeserver.nucleo.CocheVehiculo
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.cocheCifra
import io.github.odps.homeserver.nucleo.cocheDia
import io.github.odps.homeserver.nucleo.cocheHoy
import java.time.LocalDate
import kotlinx.coroutines.launch

private const val A_LA_VISTA = 3 // repostajes, sin pedir los demás
private const val REPOSTAR = "repostar"

/** Lo que se puede abrir desde la lista: la hoja [abre] («repostar», «hecho <id>» o «mal <clave>»). */
private class ManosCoche(val abre: (String) -> Unit, val borra: (String) -> Unit, val otraVez: (String) -> Unit, val descarta: (String) -> Unit)

@Composable
fun PantallaCoche(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val coche = nucleo.coche
    val e = mira(coche.todo)
    AlVolverLaRed { coche.todo.refresca() }
    val web = web(nucleo)
    val voz = LocalVoz.current
    val aqui = rememberCoroutineScope()
    val toque = LocalHapticFeedback.current
    val lista = rememberLazyListState()
    val ahora = ahora()
    val hoy = cocheHoy(ahora.toInstant())
    val malas by coche.rechazadas.collectAsStateWithLifecycle()
    val porMandar by coche.porMandar.collectAsStateWithLifecycle()

    // null: aún no se ha leído cuál se miraba.
    var elegido by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(coche) { if (elegido == null) elegido = coche.elegido() }
    val coches = e.valor?.vehiculos.orEmpty()
    val c = if (elegido == null) null else coches.find { it.id == elegido } ?: coches.firstOrNull()
    var hoja by rememberSaveable { mutableStateOf<String?>(null) }
    var borrando by rememberSaveable { mutableStateOf<String?>(null) }

    // En el ámbito de la app: no depende de seguir en la pantalla.
    fun haz(que: suspend () -> Unit) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        app.ambito.launch { que() }
    }
    fun apuntado(a: CocheApunte, que: suspend () -> CocheQueda<CocheRepostaje>) {
        val unidad = coches.find { it.id == a.vehiculo }?.unidad ?: "l"
        lista.requestScrollToItem(0) // los km de hoy, que se mueven
        haz { voz.di(cocheHaSalido(que(), a, unidad)) }
    }
    fun hecho(id: String, nombre: String, h: CocheHecho, que: suspend () -> CocheQueda<CocheTarea>) = haz {
        val q = que()
        val t = (q as? CocheQueda.Bien)?.valor
        // Sin próxima deja de avisar: se pone repitiendo el «hecho» de ese día.
        val falta = t != null && t.suelta && t.dia == null && t.km == null
        voz.di(cocheHechaDicho(q, nombre, hoy), if (falta) "Ponerla" else null, { hoja = "hecho $id ${h.dia}" })
    }
    val manos = ManosCoche({ hoja = it }, { borrando = it }, { haz { coche.reintenta(it) } }, { haz { coche.descarta(it) } })

    Column(Modifier.fillMaxSize()) {
        val como = listOfNotNull(comoVa(coche, e), e.de?.takeIf { e.fallo != null }?.let { deCuando(it, ahora) })
        AltoApp("Coche", como.joinToString(" · "), vuelve, enLaWeb = "Vehículos, tareas, otros gastos, gráficas y municipio") { web.abre(app = "coche") }
        Linea()
        Tirable({ coche.todo.refresca() }, Modifier.weight(1f)) {
            DiceLoNoQuerido(malas.size, lista)
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                if (malas.isNotEmpty()) sinApuntar(coche, coches, malas, hoy, manos)
                when {
                    e.fallo == Fallo.ServidorAnterior && e.de == null -> item("anterior") { ServidorAnterior("coche", web) }
                    e.valor == null && e.fallo != null && !e.cargando -> item("mal") {
                        Vacio("El coche no ha llegado", e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { coche.todo.refresca() } }
                    }
                    e.valor == null || elegido == null -> item("espera") { Esperando() }
                    c == null -> item("vacia") {
                        Vacio("Añade tu coche en la web", "Con su nombre y los km que lleva. Después, aquí apuntas cada repostaje y ves lo que gasta y lo que le toca.", boton = "Abrir en la web") { web.abre(app = "coche") }
                    }
                    else -> {
                        item("coche") {
                            ElCoche(c, coches, hoy) {
                                elegido = it
                                app.ambito.launch { coche.elige(it) }
                            }
                        }
                        loQueToca(c, hoy, manos)
                        item("consumo") { Consumo(c) }
                        item("gasto") { Gasto(c, hoy) }
                        repostajes(c, hoy, porMandar, manos)
                        e.valor?.gasolineras?.takeIf { !c.electrico && it.baratas.isNotEmpty() }?.let { gasolineras(it, hoy) }
                    }
                }
                item("pie") { Spacer(Modifier.height(Medida.s4)) }
            }
        }
        if (c != null) {
            Linea()
            Boton(
                if (c.electrico) "Apuntar carga" else "Apuntar repostaje",
                Modifier.fillMaxWidth().alPie().padding(horizontal = Medida.s3, vertical = Medida.s2).heightIn(min = 56.dp), Clase.PRINCIPAL,
            ) { hoja = REPOSTAR }
        }
    }

    // Al volver de una muerte del proceso, se espera a tener de qué es.
    hoja?.takeIf { e.valor != null && elegido != null }?.let { h ->
        key(h) {
            val cierra = { hoja = null }
            val (que, id, otroDia) = "$h  ".split(' ')
            // Como estaba al abrirla: si mientras tanto cambia algo, no se pierde lo que se escribe.
            val mala = remember { malas.find { que == "mal" && it.clave == id } }
            val apunte = remember { mala?.let(coche::apunteDe) }
            val suyo = remember { if (apunte != null) coches.find { it.id == apunte.vehiculo } else c }
            val tarea = remember { (mala?.cosa ?: id).let { t -> coches.firstNotNullOfOrNull { x -> x.tareas.find { it.id == t }?.let { x to it } } } }
            when {
                suyo != null && (que == REPOSTAR || apunte != null) -> HojaCocheRepostaje(suyo, hoy, apunte, cierra) { a ->
                    apuntado(a) { if (mala == null) coche.apunta(a) else coche.corrige(mala, a) }
                }
                tarea != null -> {
                    val (x, t) = tarea
                    val antes = mala?.let(coche::hechoDe) ?: t.hecha ?: otroDia.takeIf { it.isNotEmpty() }?.let { CocheHecho(LocalDate.parse(it)) }
                    HojaCocheHecho(
                        t, x, hoy, antes, cierra, { n -> hecho(t.id, t.nombre, n) { if (mala == null) coche.hecho(t.id, n) else coche.corrige(mala, n) } },
                        if (t.hecha == null || mala != null) null else ({ haz { if (!coche.deshazHecho(t.id)) voz.di("Ya había salido hacia tu servidor. Se corrige en la web.") } }),
                    )
                }
                else -> LaunchedEffect(Unit) { cierra() } // ya no está
            }
        }
    }

    borrando?.let { id ->
        val r = coches.firstNotNullOfOrNull { x -> x.repostajes.find { it.id == id } }
        if (r == null) LaunchedEffect(id) { borrando = null }
        else AlertDialog(
            onDismissRequest = { borrando = null },
            title = { Text(if (c?.electrico == true) "¿Borrar esta carga?" else "¿Borrar este repostaje?") },
            text = { Text("${cocheDia(r.dia, hoy)} · ${cocheCifra(r.km)} km · ${cocheEuros(r.centimos)}. Si es para corregirlo, apúntalo después otra vez.") },
            confirmButton = {
                Boton("Borrar", clase = Clase.PELIGRO) {
                    borrando = null
                    haz { coche.borra(id) }
                }
            },
            dismissButton = { Boton("Dejarlo") { borrando = null } },
            shape = RoundedCornerShape(Medida.rL), containerColor = color.card, titleContentColor = color.ink, textContentColor = color.ink2,
        )
    }
}

// ---- El cuentakilómetros ----

@Composable
private fun ElCoche(c: CocheVehiculo, coches: List<CocheVehiculo>, hoy: LocalDate, elige: (String) -> Unit) = Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
    if (coches.size > 1) FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
        coches.forEach { x -> key(x.id) { Pildora(x.nombre, x.id == c.id, papel = Role.RadioButton) { elige(x.id) } } }
    } else Text(c.nombre, Modifier.semantics { heading() }, style = Estilo.portada, color = color.ink)
    val km = c.kmEl(hoy)
    Cuentakilometros(km, c.ultimoDia < hoy && c.kmAlDia != null)
    Text(cocheSinPartir(cocheDeDonde(c, hoy)), style = Estilo.menor, color = color.muted)
}

/** Con sus ruedas, que giran al cambiar. */
@Composable
private fun Cuentakilometros(km: Int, estimados: Boolean) {
    val fondo = if (color === Oscuro) color.card else color.ink
    val tinta = if (color === Oscuro) color.ink else color.paper
    val forma = RoundedCornerShape(6.dp)
    // Seis en 360 dp, con la letra al 200 %: ya son grandes, y crecen poco.
    val algo = crece.coerceAtMost(1.15f)
    val letra = with(LocalDensity.current) { (30.dp * algo).toSp() }
    val cifras = "$km".padStart(6, '0')
    val ceros = cifras.length - "$km".length
    Row(
        Modifier.clearAndSetSemantics { contentDescription = "${if (estimados) "Unos " else ""}${cocheCifra(km)} kilómetros" },
        Arrangement.spacedBy(3.dp), Alignment.CenterVertically,
    ) {
        if (estimados) Text("≈", Modifier.padding(end = 3.dp), style = Estilo.seccion, color = color.muted)
        cifras.forEachIndexed { i, x ->
            key(cifras.length - i) {
                Box(Modifier.width(32.dp * algo).height(46.dp * algo).clip(forma).background(fondo).border(1.dp, color.rule, forma), Alignment.Center) {
                    AnimatedContent(x, transitionSpec = { slideInVertically(corto(420)) { it } togetherWith slideOutVertically(corto(420)) { -it } }, label = "rueda") {
                        Text("$it", style = Estilo.cifra.copy(fontSize = letra, fontWeight = FontWeight.SemiBold), color = if (i < ceros) tinta.copy(alpha = .35f) else tinta)
                    }
                }
            }
        }
        Text("km", Modifier.padding(start = 5.dp), style = Estilo.fila, color = color.muted, maxLines = 1)
    }
}

// ---- Lo que toca ----

private fun LazyListScope.loQueToca(c: CocheVehiculo, hoy: LocalDate, manos: ManosCoche) {
    item("s toca") { Cabecera("Lo que toca") }
    if (c.tareas.isEmpty()) item("sin tareas") {
        Text("Sin tareas. Añade en la web la ITV, el seguro o el aceite, y te avisa cuando toquen.", Modifier.padding(vertical = Medida.s2), style = Estilo.cuerpo, color = color.ink2)
    }
    itemsIndexed(c.tareas, { _, t -> t.id }, { _, _ -> "tarea" }) { i, t ->
        Column(Modifier.seMueve(this)) {
            UnaTarea(t, c.kmEl(hoy), hoy) { manos.abre("hecho ${t.id}") }
            if (i < c.tareas.lastIndex) Linea()
        }
    }
}

@Composable
private fun UnaTarea(t: CocheTarea, kmHoy: Int, hoy: LocalDate, abre: () -> Unit) {
    val estado = t.estado(hoy)
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = if (t.hecha == null) "Dar por hecho" else "Cambiar", onClick = abre)
            .heightIn(min = 60.dp).padding(vertical = 10.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
            Text(t.nombre, style = Estilo.fila, color = color.ink)
            cocheCuando(t, kmHoy, hoy).forEachIndexed { i, texto ->
                val dice = if (i > 0 || t.hecha != null) null else when (estado) {
                    CocheEstado.VENCIDA -> color.danger
                    CocheEstado.PRONTO -> color.warn
                    CocheEstado.BIEN -> null
                }
                Row(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                    if (dice != null) Punto(dice, 8.dp, Estilo.menor)
                    Text(cocheSinPartir(texto), style = Estilo.menor.copy(fontWeight = if (dice != null) FontWeight.SemiBold else null), color = dice ?: color.muted)
                }
            }
        }
        // El sitio de la marca: vacío, invita a ponerla.
        val puesta = t.hecha != null
        Box(
            Modifier.size(34.dp * crece).background(if (puesta) aspecto.accent else color.card, CircleShape).border(2.dp, if (puesta) aspecto.accent else color.field, CircleShape),
            Alignment.Center,
        ) { Icon(Iconos.hecho, null, Modifier.size(20.dp * crece), if (puesta) aspecto.accentInk else color.muted) }
    }
}

// ---- Consumo y gasto ----

@Composable
private fun Consumo(c: CocheVehiculo) = Column {
    Cabecera("Consumo")
    val medio = c.consumoMedio
    if (medio == null) {
        Text(
            if (c.electrico) "Sale con dos cargas completas apuntadas." else "Sale con dos depósitos llenos apuntados.",
            Modifier.padding(vertical = Medida.s2), style = Estilo.cuerpo, color = color.ink2,
        )
        return@Column
    }
    FlowRow(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(28.dp), Arrangement.spacedBy(Medida.s2)) {
        CifraCoche(cocheCifra(medio, 1), "${c.unidad}/100 km", "De media")
        c.consumoUltimo?.let { CifraCoche(cocheCifra(it, 1), "${c.unidad}/100 km", if (c.electrico) "La última carga" else "El último depósito") }
    }
}

@Composable
private fun CifraCoche(valor: String, unidad: String, que: String) = Column(Modifier.semantics(mergeDescendants = true) {}) {
    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(valor, Modifier.alignByBaseline(), style = Estilo.titulo, color = color.ink)
        Text(unidad, Modifier.alignByBaseline(), style = Estilo.menor, color = color.muted)
    }
    Text(que, style = Estilo.menor, color = color.ink2)
}

/** Un mes con sus dos partes, y los doce para elegirlo. */
@Composable
private fun Gasto(c: CocheVehiculo, hoy: LocalDate) = Column {
    Cabecera("Gasto")
    val alto = c.meses.maxOfOrNull { it.combustible + it.otros } ?: 0
    if (alto <= 0) {
        Text("Nada en los últimos 12 meses.", Modifier.padding(vertical = Medida.s2), style = Estilo.cuerpo, color = color.ink2)
        return@Column
    }
    var elegido by rememberSaveable(c.id) { mutableStateOf<String?>(null) }
    val m = c.meses.find { it.mes == elegido } ?: c.meses.last()
    val otros = color.warn
    Column(Modifier.padding(top = Medida.s2)) {
        CifraCoche(cocheEuros(m.combustible + m.otros), "", cocheMes(m, hoy))
        FlowRow(Modifier.padding(top = Medida.s1), Arrangement.spacedBy(16.dp)) {
            ParteDelGasto(aspecto.accent, if (c.electrico) "Cargas" else "Combustible", m.combustible)
            ParteDelGasto(otros, "Lo demás", m.otros)
        }
    }
    Row(Modifier.fillMaxWidth().padding(top = Medida.s2).selectableGroup()) {
        c.meses.forEach { x ->
            key(x.mes) { Barra(x, alto, x == m, "${cocheMes(x, hoy)}: ${cocheEuros(x.combustible + x.otros)}", aspecto.accent, otros, Modifier.weight(1f)) { elegido = x.mes } }
        }
    }
    Linea(tinta = color.rule)
    Text("${cocheEuros(c.meses.sumOf { it.combustible + it.otros })} en 12 meses", Modifier.padding(top = Medida.s1), style = Estilo.menor, color = color.muted)
}

@Composable
private fun ParteDelGasto(tinta: Color, que: String, centimos: Long) = Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
    Punto(tinta, 9.dp, Estilo.menor)
    Text("$que ${cocheEuros(centimos)}", style = Estilo.menor, color = color.ink2)
}

@Composable
private fun Barra(m: CocheMes, alto: Long, este: Boolean, dice: String, combustible: Color, otros: Color, modifier: Modifier, elige: () -> Unit) {
    Column(
        modifier.clip(RoundedCornerShape(topStart = 6.dp, topEnd = 6.dp)).background(if (este) color.ruleSoft else Color.Transparent)
            .selectable(este, role = Role.RadioButton, onClick = elige).clearAndSetSemantics { contentDescription = dice }.padding(top = 6.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Canvas(Modifier.fillMaxWidth().height(96.dp)) {
            val ancho = minOf(size.width * .62f, 18.dp.toPx())
            val x = (size.width - ancho) / 2
            var y = size.height
            val partes = listOf(m.combustible to combustible, m.otros to otros).filter { it.first > 0 }
            partes.forEachIndexed { i, (valor, tinta) ->
                val h = (size.height * valor / alto).coerceAtLeast(2.dp.toPx())
                val hueco = if (i > 0) 2.dp.toPx() else 0f // entre las dos partes, el fondo
                val r = CornerRadius(minOf(4.dp.toPx(), h)).takeIf { i == partes.lastIndex } ?: CornerRadius.Zero
                val caja = Rect(Offset(x, (y - h).coerceAtLeast(0f)), Size(ancho, (h - hueco).coerceAtLeast(1f)))
                drawPath(Path().apply { addRoundRect(RoundRect(caja, topLeft = r, topRight = r)) }, tinta)
                y -= h
            }
        }
        Text(
            cocheInicial(m), Modifier.padding(vertical = 3.dp), style = Estilo.menor.copy(fontSize = Letra.label, fontWeight = if (este) FontWeight.Bold else FontWeight.Normal),
            color = if (este) color.ink else color.muted, maxLines = 1, softWrap = false,
        )
    }
}

// ---- Los repostajes ----

private fun LazyListScope.repostajes(c: CocheVehiculo, hoy: LocalDate, porMandar: Set<String>, manos: ManosCoche) {
    if (c.repostajes.isEmpty()) return
    item("s repostajes") { Cabecera(if (c.electrico) "Últimas cargas" else "Últimos repostajes") }
    item("repostajes") {
        var todos by rememberSaveable(c.id) { mutableStateOf(false) }
        Column {
            val salen = if (todos) c.repostajes else c.repostajes.take(A_LA_VISTA)
            salen.forEachIndexed { i, r ->
                key(r.id) {
                    if (i > 0) Linea()
                    UnRepostaje(r, c.unidad, hoy, r.id in porMandar) { manos.borra(r.id) }
                }
            }
            if (!todos && c.repostajes.size > A_LA_VISTA) Boton("Ver los ${c.repostajes.size}", Modifier.padding(top = Medida.s1)) { todos = true }
        }
    }
}

@Composable
private fun UnRepostaje(r: CocheRepostaje, unidad: String, hoy: LocalDate, sinEnviar: Boolean, borra: () -> Unit) = Row(Modifier.padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
    Column(Modifier.weight(1f).semantics(mergeDescendants = true) {}, Arrangement.spacedBy(2.dp)) {
        FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Text(cocheEuros(r.centimos), style = Estilo.fila, color = color.ink)
            r.consumo?.let { Text("${cocheCifra(it, 1)} $unidad/100 km", style = Estilo.fila, color = aspecto.accent) }
        }
        Text("${cocheDia(r.dia, hoy).mayuscula()} · ${cocheCifra(r.km)} km", style = Estilo.menor, color = color.ink2)
        val pie = listOfNotNull(cocheLinea(r, unidad), if (r.aMedias) "sin llenar" else null, r.gasolinera, if (sinEnviar) "sin enviar" else null)
        Text(pie.joinToString(" · "), style = Estilo.menor, color = color.muted)
    }
    BotonIcono(Iconos.cierra, "Borrar el del ${cocheDia(r.dia, hoy)}", tinta = color.muted, onClick = borra)
}

// ---- Lo que no ha querido el servidor ----

private fun LazyListScope.sinApuntar(coche: Coche, coches: List<CocheVehiculo>, malas: List<Rechazada>, hoy: LocalDate, manos: ManosCoche) {
    item("s mal") { Cabecera("Sin apuntar") }
    itemsIndexed(malas, { _, r -> "mal ${r.clave}" }, { _, _ -> "mal" }) { i, r ->
        val a = coche.apunteDe(r)
        val vehiculo = a?.let { x -> coches.find { it.id == x.vehiculo } }
        val tarea = coches.firstNotNullOfOrNull { x -> x.tareas.find { it.id == r.cosa } }
        val texto = when {
            a != null -> listOfNotNull(vehiculo?.nombre?.takeIf { coches.size > 1 }, cocheDia(a.dia, hoy), "${cocheCifra(a.km)} km", cocheEuros(a.centimos)).joinToString(" · ")
            r.op == "refuel.delete" -> "Borrar " + (coches.firstNotNullOfOrNull { x -> x.repostajes.find { it.id == r.cosa } }
                ?.let { "el del ${cocheDia(it.dia, hoy)}, ${cocheEuros(it.centimos)}" } ?: "un repostaje")
            else -> listOfNotNull(tarea?.nombre ?: "Una tarea", coche.hechoDe(r)?.let { "hecho el ${cocheDia(it.dia, hoy)}" }).joinToString(", ")
        }
        Column(Modifier.seMueve(this).fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
            Text(texto, style = Estilo.fila, color = color.ink)
            Text(r.motivo, style = Estilo.menor, color = color.danger)
            Botones {
                // Si pudo llegar no se cambia: se repite tal cual.
                if (r.enDuda) Boton("Otra vez") { manos.otraVez(r.clave) }
                else if (vehiculo != null || tarea != null && a == null) Boton("Corregir") { manos.abre("mal ${r.clave}") }
                Boton("Descartar") { manos.descarta(r.clave) }
            }
        }
        if (i < malas.lastIndex) Linea()
    }
}

// ---- Las más baratas ----

private fun LazyListScope.gasolineras(g: CocheGasolineras, hoy: LocalDate) {
    item("s baratas") {
        Column {
            Cabecera("Las más baratas en ${g.municipio}")
            val (cuando, ojo) = cocheDeCuando(g, hoy)
            Text("${g.carburante}. $cuando", Modifier.padding(top = Medida.s2), style = Estilo.menor, color = if (ojo) color.warn else color.ink2)
        }
    }
    itemsIndexed(g.baratas, { i, _ -> "barata $i" }, { _, _ -> "barata" }) { i, x ->
        if (i > 0) Linea()
        Row(Modifier.fillMaxWidth().padding(vertical = 10.dp).semantics(mergeDescendants = true) {}, Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
            Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
                Text(x.nombre, style = Estilo.fila, color = color.ink)
                if (x.direccion.isNotEmpty()) Text(x.direccion, style = Estilo.menor, color = color.muted)
            }
            Text("${cocheCifra(x.precio, 3)} €", style = Estilo.fila.copy(fontWeight = if (i == 0) FontWeight.Bold else FontWeight.Medium), color = if (i == 0) aspecto.accent else color.ink, textAlign = TextAlign.End, maxLines = 1)
        }
    }
}
