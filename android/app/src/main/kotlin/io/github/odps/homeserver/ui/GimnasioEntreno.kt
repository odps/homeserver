package io.github.odps.homeserver.ui

import android.Manifest
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.Aplicacion
import io.github.odps.homeserver.DescansoEntreno
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.notificaciones
import io.github.odps.homeserver.nucleo.Entreno
import io.github.odps.homeserver.nucleo.EntrenoDescanso
import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoPaso
import io.github.odps.homeserver.nucleo.EntrenoPlan
import io.github.odps.homeserver.nucleo.EntrenoRutina
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.idSerieEntreno
import java.time.LocalDate
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val DOBLE_TOQUE = 1_000L // con las manos sudadas, «Hecha» se toca dos veces sin querer
private const val YA = 15_000L // cuánto se dice que ha acabado el descanso

/** Lo que se hace, en el ámbito de la app: no depende de seguir en la pantalla. */
class ManosEntreno(private val entreno: Entreno, private val app: Aplicacion, private val toque: HapticFeedback) {
    private var ultima = 0L

    fun haz(que: suspend () -> Unit) {
        app.ambito.launch { que() }
    }

    /** Apunta la siguiente del ejercicio [i] y empieza el descanso. Su id, o null si era el mismo toque. */
    fun apunta(r: EntrenoRutina, v: EntrenoHoy, i: Int, s: EntrenoSerie): String? {
        val ahora = System.currentTimeMillis()
        if (ahora - ultima in 0 until DOBLE_TOQUE) return null
        ultima = ahora
        toque.performHapticFeedback(HapticFeedbackType.Confirm)
        val p = r.ejercicios[i]
        val id = idSerieEntreno()
        haz { entreno.apunta(p.clave, s, id, p.nombre.takeIf { p.libre }, p.tipo) }
        val n = v.hechas(p.clave).size + 1
        val sigue = if (p.libre || n < p.series) p to n + 1 else faltaEntreno(r, v, i + 1)?.takeIf { it != i }?.let { j -> r.ejercicios[j].let { it to v.hechas(it.clave).size + 1 } }
        // Después de la última no hay que esperar a nada.
        if (sigue == null) DescansoEntreno.quita(app) else DescansoEntreno.empieza(app, p.descanso, "${sigue.first.nombre} · serie ${sigue.second}" + if (sigue.first.libre) "" else " de ${sigue.first.series}")
        return id
    }

    fun corrige(ejercicio: String, s: EntrenoSerie) = haz { entreno.corrige(ejercicio, s) }

    fun quita(s: EntrenoSerie) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        DescansoEntreno.quita(app)
        haz { entreno.quita(s.id) }
    }

    /** Marca algo del calentamiento, solo aquí. */
    fun calienta(dia: String, que: String, si: Boolean) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        haz { entreno.prepara(dia) { it.copy(calentado = if (si) it.calentado + que else it.calentado - que) } }
    }
}

/**
 * Un ejercicio cada vez: arriba lo de la última vez y lo de hoy; abajo, al alcance del pulgar, la serie. Con el móvil
 * tumbado, el ejercicio a la izquierda y sus series a la derecha. [quita]: saca uno que se ha añadido. Antes de la
 * primera serie, el calentamiento, que se puede saltar: [calentado] es lo marcado.
 */
@Composable
fun GimnasioEntreno(
    v: EntrenoHoy, r: EntrenoRutina, hoy: LocalDate, empiezaEn: String?, calentado: Set<String>, calienta: (String, Boolean) -> Unit,
    manos: ManosEntreno, estado: String, vuelve: () -> Unit, busca: () -> Unit, quita: ((EntrenoPlan) -> Unit)?, termina: () -> Unit, noQueridas: @Composable () -> Unit,
) {
    // Por su clave y no por su sitio, que cambia al añadir otros.
    var cual by rememberSaveable(r.id) { mutableStateOf(empiezaEn ?: (r.ejercicios.getOrNull(faltaEntreno(r, v) ?: -1) ?: r.ejercicios.lastOrNull { v.hechas(it.clave).isNotEmpty() } ?: r.ejercicios[0]).clave) }
    val donde = r.ejercicios.indexOfFirst { it.clave == cual }.coerceAtLeast(0)
    val p = r.ejercicios[donde]
    val hechas = v.hechas(p.clave)
    var mia by rememberSaveable { mutableStateOf<String?>(null) } // la última que se ha apuntado aquí
    val ultima = ultimaEntreno(hechas, mia)
    var demas by rememberSaveable(p.clave, hechas.size) { mutableStateOf(false) } // una más de las que tocaban
    var deshecha by rememberSaveable(p.clave, stateSaver = GuardaAjuste) { mutableStateOf(AjusteEntreno(0.0, 0.0, null)) } // la recién quitada: se propone otra vez
    var a by rememberSaveable(r.id, p.clave, hechas.size, ultima?.kg, stateSaver = GuardaAjuste) {
        mutableStateOf(deshecha.takeIf { it.cantidad > 0 } ?: propuestaEntreno(p, ultima))
    }
    var corrigiendo by rememberSaveable { mutableStateOf<String?>(null) }
    val empezado = v.sesion?.series ?: 0 > 0
    val caliente = r.calentamiento.all { it.id in calentado }
    var calentando by rememberSaveable(r.id) { mutableStateOf(!empezado && !caliente && SALTADO !in calentado) }
    // Se pliega al empezar o al acabarlo, una vez: si se abre después, es para mirarlo.
    val listo = empezado || caliente
    var estaba by rememberSaveable(r.id) { mutableStateOf(listo) }
    LaunchedEffect(listo) {
        if (listo && !estaba) calentando = false
        estaba = listo
    }
    fun ve(i: Int) {
        cual = r.ejercicios[i].clave
        calentando = false
    }

    val vista = LocalView.current
    DisposableEffect(Unit) {
        vista.keepScreenOn = true
        onDispose { vista.keepScreenOn = false }
    }
    val contexto = LocalContext.current
    val descanso by DescansoEntreno.estado(contexto).collectAsStateWithLifecycle()

    val quedan = p.series - hechas.size
    val apuntando = p.libre || quedan > 0 || demas
    val falta = faltaEntreno(r, v, donde + 1)
    val sigue = falta?.takeIf { it != donde }
    val ajustes: @Composable () -> Unit = {
        Etiqueta(if (quedan > 0) "Serie ${hechas.size + 1} de ${p.series}" else "Serie ${hechas.size + 1}", tinta = aspecto.accent)
        AjustesEntreno(a, p.tipo) { a = it }
    }
    val nombre = @Composable { Text(p.nombre, Modifier.padding(top = Medida.s1).semantics { heading() }, style = Estilo.portada.copy(fontSize = if (bajo) Letra.value else Letra.head), color = color.ink) }
    val series: @Composable () -> Unit = {
        Hechas(p, hechas, ultima, { corrigiendo = it }) { s ->
            deshecha = s.ajuste()
            manos.quita(s)
        }
    }
    val calentamiento = @Composable {
        // Con algo ya hecho, solo en el primero: en los demás estorba.
        if (r.calentamiento.isNotEmpty() && (donde == 0 || !empezado)) Calentamiento(r.calentamiento, calentado, calienta, calentando, { calentando = it }) {
            calentando = false
            calienta(SALTADO, true)
        }
    }
    val aproximacion = @Composable {
        if (hechas.isEmpty() && p.aproximacion.isNotEmpty()) Column {
            Etiqueta("Aproximación")
            FlowRow(horizontalArrangement = Arrangement.spacedBy(Medida.s3)) {
                p.aproximacion.forEach { s ->
                    val marca = marcaDe(p, s)
                    Paso(marca in calentado, { calienta(marca, it) }) { Text(textoSerie(s), Modifier.semantics { contentDescription = "Aproximación, ${textoSerie(s)}" }, style = Estilo.cuerpo, color = color.ink2) }
                }
            }
        }
    }
    val consejo: @Composable () -> Unit = {
        if (p.porque.isNotEmpty()) Text((if (p.estancado) "Estancado. " else "") + conComas(p.porque), style = Estilo.cuerpo, color = if (p.estancado) color.warn else color.ink2)
        p.nota?.let { Text(it, style = Estilo.cuerpo, color = color.muted) }
    }
    val loDemas = @Composable {
        SinSonido()
        Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
            // En uno añadido nada dice cuándo se ha acabado con él.
            val otro = if (p.libre && r.ejercicios.size > 1) sigue ?: ((donde + 1) % r.ejercicios.size) else null
            if (otro != null) Boton("Siguiente: ${r.ejercicios[otro].nombre}", Modifier.fillMaxWidth()) { ve(otro) }
            Boton("Añadir un ejercicio", Modifier.fillMaxWidth(), onClick = busca)
            if (p.libre && hechas.isEmpty() && quita != null) Boton("Quitar este de la sesión", Modifier.fillMaxWidth()) { quita(p) }
            // Con lo de este ejercicio hecho también se puede dejar; con todo hecho, «Terminar» ya está abajo.
            if (v.sesion != null && (apuntando || sigue != null)) Boton("Terminar aquí el entreno", Modifier.fillMaxWidth(), onClick = termina)
        }
    }

    BoxWithConstraints(Modifier.fillMaxSize()) {
        // Donde no cabe todo, lo único fijo es el botón.
        val justo = maxHeight < 620.dp || letraGrande || calentando
        val muyJusto = maxHeight < 420.dp || letraGrande // de lado, o con la letra al 200 %
        val aLosLados = bajo && !letraGrande && maxWidth >= 560.dp
        val rayas = @Composable { Avance(r, v, donde, ::ve) }
        val pie = @Composable { m: Modifier ->
            Column(m.alPie().background(color.card)) {
                Linea()
                if (!muyJusto) descanso?.let { TiraDescanso(it) }
                Column(Modifier.padding(horizontal = Medida.s3, vertical = if (bajo) 8.dp else 12.dp), Arrangement.spacedBy(Medida.s2)) {
                    if (apuntando) {
                        if (!justo) ajustes()
                        // Con el calentamiento abierto, el ejercicio queda más abajo: de cuál es la serie.
                        if (calentando) Text(p.nombre, style = Estilo.menor, color = color.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        BotonEntreno(if (justo) sinPartir("Hecha · ${textoSerie(a.serie(p.tipo))}") else "Hecha", vale = a.cantidad > 0) {
                            manos.apunta(r, v, donde, a.serie(p.tipo))?.let {
                                mia = it
                                deshecha = AjusteEntreno(0.0, 0.0, null)
                            }
                        }
                    } else {
                        if (sigue != null) BotonEntreno("Siguiente: ${r.ejercicios[sigue].nombre}") { ve(sigue) } else BotonEntreno("Terminar", onClick = termina)
                        Boton("Otra serie", Modifier.fillMaxWidth()) { demas = true }
                    }
                }
            }
        }
        Column(Modifier.fillMaxSize()) {
            AltoApp(r.nombre, listOf(vanEntreno(r, v), estado).filter { it.isNotEmpty() }.joinToString(" · "), vuelve)
            val rueda = rememberScrollState()
            LaunchedEffect(p.clave, calentando) { rueda.scrollTo(0) }
            if (aLosLados) Row(Modifier.weight(1f)) {
                Column(Modifier.weight(1f).fillMaxHeight()) {
                    descanso?.let { TiraDescanso(it) }
                    Column(Modifier.weight(1f).verticalScroll(rueda), Arrangement.spacedBy(Medida.s2)) {
                        rayas()
                        Column(Modifier.padding(horizontal = Medida.s3).padding(bottom = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
                            noQueridas()
                            calentamiento()
                            nombre()
                            Antes(p, hoy)
                            aproximacion()
                            consejo()
                            loDemas()
                        }
                    }
                }
                Column(Modifier.weight(1f).fillMaxHeight()) {
                    val suya = rememberScrollState()
                    LaunchedEffect(p.clave, hechas.size) { suya.scrollTo(0) }
                    Column(Modifier.weight(1f).verticalScroll(suya).padding(horizontal = Medida.s3).padding(bottom = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
                        if (apuntando) ajustes()
                        series()
                    }
                    pie(Modifier)
                }
            } else {
                if (!muyJusto) rayas()
                Column(Modifier.weight(1f).verticalScroll(rueda)) {
                    if (muyJusto) {
                        descanso?.let { TiraDescanso(it) }
                        rayas()
                    }
                    Column(Modifier.padding(horizontal = Medida.s3).padding(bottom = Medida.s3), Arrangement.spacedBy(Medida.s3)) {
                        noQueridas()
                        calentamiento()
                        nombre()
                        Antes(p, hoy)
                        aproximacion()
                        if (justo && apuntando) Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) { ajustes() }
                        series()
                        consejo()
                        loDemas()
                    }
                }
                pie(Modifier)
            }
        }
    }
    corrigiendo?.let { id ->
        key(id) {
            val s = remember { hechas.find { it.id == id } }
            if (s == null) LaunchedEffect(Unit) { corrigiendo = null }
            else HojaSerieEntreno(p.nombre, s, p.tipo, { corrigiendo = null }, { manos.corrige(p.clave, it) }) { manos.quita(s) }
        }
    }
}

@Composable
private fun Calentamiento(pasos: List<EntrenoPaso>, hecho: Set<String>, marca: (String, Boolean) -> Unit, abierto: Boolean, abre: (Boolean) -> Unit, empieza: () -> Unit) {
    Column(Modifier.fillMaxWidth().background(color.card, RoundedCornerShape(Medida.r)).padding(horizontal = 14.dp, vertical = Medida.s1)) {
        val van = pasos.count { it.id in hecho }
        Plegable("Calentamiento · " + if (van == pasos.size) "hecho" else "$van de ${pasos.size}", abierto) { abre(!abierto) }
        AnimatedVisibility(abierto, enter = expandVertically(corto()), exit = shrinkVertically(corto(120))) {
            Column {
                pasos.forEach { x ->
                    Linea()
                    Paso(x.id in hecho, { marca(x.id, it) }, Modifier.fillMaxWidth()) {
                        FlowRow(Modifier.fillMaxWidth(), Arrangement.SpaceBetween) {
                            Text(x.nombre, Modifier.padding(end = Medida.s2), style = Estilo.fila, color = color.ink)
                            if (x.cantidad.isNotEmpty()) Text(x.cantidad, style = Estilo.cuerpo, color = aspecto.accent)
                        }
                        x.como?.let { Text(it, style = Estilo.menor, color = color.ink2) }
                    }
                }
                Boton("Empezar", Modifier.fillMaxWidth().padding(vertical = Medida.s2), onClick = empieza)
            }
        }
    }
}

/** Algo del calentamiento. Todo ello es la casilla. */
@Composable
private fun Paso(hecho: Boolean, marca: (Boolean) -> Unit, modifier: Modifier = Modifier, que: @Composable () -> Unit) = Row(
    modifier.clip(RoundedCornerShape(Medida.rS)).toggleable(hecho, role = Role.Checkbox, onValueChange = marca).heightIn(min = Medida.tap).padding(vertical = 7.dp),
    Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
) {
    val lleno by animateColorAsState(if (hecho) aspecto.accent else color.card, corto(120), label = "casilla")
    val forma = RoundedCornerShape(7.dp)
    Box(Modifier.size(24.dp * crece).background(lleno, forma).border(2.dp, if (hecho) aspecto.accent else color.field, forma), Alignment.Center) {
        if (hecho) Icon(Iconos.hecho, null, Modifier.size(18.dp * crece), aspecto.accentInk)
    }
    Column(Modifier.weight(1f, fill = false), Arrangement.spacedBy(1.dp)) { que() }
}

/** Una raya por ejercicio, que se llena con sus series. Tocarla va a él. */
@Composable
private fun Avance(r: EntrenoRutina, v: EntrenoHoy, donde: Int, ve: (Int) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(horizontal = Medida.s3 - 3.dp).selectableGroup()) {
        r.ejercicios.forEachIndexed { i, p ->
            val hechas = v.hechas(p.clave).size
            Box(
                Modifier.weight(1f).height(Medida.tap).selectable(i == donde, role = Role.Tab) { ve(i) }
                    .semantics { contentDescription = p.nombre + ", " + if (p.libre) cuantasSeries(hechas) else "$hechas de ${cuantasSeries(p.series)}" }.padding(horizontal = 3.dp),
                Alignment.Center,
            ) {
                Box(Modifier.fillMaxWidth().height(if (i == donde) 12.dp else 6.dp).clip(CircleShape).background(if (i == donde) color.field else color.rule)) {
                    Box(Modifier.fillMaxWidth((hechas.toFloat() / p.series.coerceAtLeast(1)).coerceAtMost(1f)).fillMaxHeight().background(aspecto.accent, CircleShape))
                }
            }
        }
    }
}

@Composable
private fun Antes(p: EntrenoPlan, hoy: LocalDate) {
    val ultima = p.ultima
    if (p.objetivo.isEmpty() && ultima == null) return // recién añadido: nada que decir
    val uno = @Composable { m: Modifier -> Ficha("La última vez" + (ultima?.let { " · ${sinPartir(diaEntreno(it.dia, hoy))}" } ?: ""), ultima?.let { sinPartir(conComas(it.texto)) } ?: "Es la primera", m) }
    val otro = @Composable { m: Modifier -> Ficha("Hoy", sinPartir(conComas(p.objetivo)), m, destaca = true) }
    if (p.objetivo.isEmpty()) uno(Modifier.fillMaxWidth())
    else if (letraGrande) Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
        uno(Modifier.fillMaxWidth())
        otro(Modifier.fillMaxWidth())
    } else Row(Modifier.height(IntrinsicSize.Min), Arrangement.spacedBy(Medida.s2)) {
        uno(Modifier.weight(1f).fillMaxHeight())
        otro(Modifier.weight(1f).fillMaxHeight())
    }
}

@Composable
private fun Ficha(titulo: String, texto: String, modifier: Modifier, destaca: Boolean = false) {
    Column(
        modifier.background(if (destaca) aspecto.accentSoft else color.card, RoundedCornerShape(Medida.r)).padding(horizontal = 14.dp, vertical = 11.dp)
            .semantics(mergeDescendants = true) {},
        Arrangement.spacedBy(3.dp),
    ) {
        Text(titulo, style = Estilo.menor, color = color.ink2)
        Text(texto, style = Estilo.fila.copy(fontSize = Letra.value), color = color.ink)
    }
}

@Composable
private fun Hechas(p: EntrenoPlan, hechas: List<EntrenoSerie>, ultima: EntrenoSerie?, corrige: (String) -> Unit, deshaz: (EntrenoSerie) -> Unit) {
    if (hechas.isEmpty()) return
    Column {
        hechas.forEachIndexed { n, s ->
            key(s.id) { FilaSerieEntreno(n + 1, s, { corrige(s.id) }, if (s.id == ultima?.id) ({ deshaz(s) }) else null) }
            if (n < hechas.lastIndex) Linea()
        }
        if (hechas.size < p.series) Text(faltanSeries(p.series - hechas.size), Modifier.padding(top = Medida.s1), style = Estilo.menor, color = color.muted)
    }
}

/** Una serie hecha: tocarla la corrige. [deshaz]: solo en la última; con la letra grande, debajo. */
@Composable
fun FilaSerieEntreno(n: Int, s: EntrenoSerie, corrige: () -> Unit, deshaz: (() -> Unit)? = null, porLado: Boolean = false) {
    val fila = @Composable { m: Modifier ->
        Row(
            m.clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = "Corregir", role = Role.Button, onClick = corrige).heightIn(min = 56.dp),
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            Text("$n", Modifier.widthIn(min = 18.dp).semantics { contentDescription = "Serie $n" }, style = Estilo.fila, color = color.muted)
            Text(sinPartir(textoSerie(s, porLado)), Modifier.weight(1f), style = Estilo.fila, color = color.ink)
            Icon(Iconos.hecho, null, Modifier.size(20.dp * crece), aspecto.accent)
        }
    }
    if (letraGrande) Column {
        fila(Modifier.fillMaxWidth())
        if (deshaz != null) Boton("Deshacer", onClick = deshaz)
    } else Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(Medida.s2), Alignment.CenterVertically) {
        fila(Modifier.weight(1f))
        if (deshaz != null) Boton("Deshacer", onClick = deshaz)
    }
}

/** La cuenta atrás, encima de la serie que viene. */
@Composable
fun TiraDescanso(d: EntrenoDescanso) {
    val app = LocalContext.current.aplicacion
    val quedan by produceState(d.fin - System.currentTimeMillis(), d) {
        while (true) {
            value = d.fin - System.currentTimeMillis()
            if (value < -YA) break
            delay(200)
        }
    }
    if (quedan < -YA) return
    LifecycleResumeEffect(Unit) {
        DescansoEntreno.aLaVista++
        onPauseOrDispose { DescansoEntreno.aLaVista-- }
    }
    val acabado = quedan <= 0
    val fondo = aspecto.accent.copy(alpha = if (acabado) .22f else .16f)
    val parte = (quedan / (d.segundos * 1000f)).coerceIn(0f, 1f)
    val cifra = @Composable { m: Modifier ->
        Text(
            if (acabado) "¡Ya!" else cuentaAtras(quedan),
            // De veinte en veinte segundos: TalkBack no tiene que leer cada número.
            m.clearAndSetSemantics { contentDescription = if (acabado) "Descanso terminado" else "Descanso, quedan unos ${(quedan / 20_000 + 1) * 20} segundos" },
            style = CifraEntreno, color = color.ink, maxLines = 1,
        )
    }
    val botones = @Composable { m: Modifier ->
        Row(m, Arrangement.spacedBy(8.dp)) {
            Boton("+30 s", Modifier.heightIn(min = 56.dp)) { DescansoEntreno.alarga(app) }
            Boton(if (acabado) "Vale" else "Saltar", Modifier.heightIn(min = 56.dp)) { DescansoEntreno.quita(app) }
        }
    }
    // Lo que queda, de derecha a izquierda.
    val m = Modifier.fillMaxWidth().drawBehind { drawRect(fondo, size = Size(size.width * (if (acabado) 1f else parte), size.height)) }.padding(horizontal = Medida.s3, vertical = 8.dp)
    if (letraGrande) Column(m) {
        cifra(Modifier)
        botones(Modifier)
    } else Row(m, verticalAlignment = Alignment.CenterVertically) {
        cifra(Modifier.weight(1f))
        botones(Modifier)
    }
}

/** Sin permiso para notificar, el descanso solo avisa mientras se mira. */
@Composable
private fun SinSonido() {
    val contexto = LocalContext.current
    val voz = LocalVoz.current
    var puede by remember { mutableStateOf(contexto.notificaciones.permitidas) }
    LifecycleResumeEffect(Unit) {
        puede = contexto.notificaciones.permitidas // se puede cambiar en Ajustes
        onPauseOrDispose {}
    }
    if (puede || Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return
    val permiso = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { si ->
        puede = si
        if (!si) voz.di("Se encienden en los ajustes de Android, en las notificaciones de Homeserver.")
    }
    Column(Modifier.fillMaxWidth().background(color.card, RoundedCornerShape(Medida.r)).padding(14.dp)) {
        Text("Sin notificaciones, el fin del descanso solo se nota con esto abierto.", style = Estilo.cuerpo, color = color.ink2)
        Botones { Boton("Permitir") { permiso.launch(Manifest.permission.POST_NOTIFICATIONS) } }
    }
}
