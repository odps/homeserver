package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.DescansoEntreno
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Entreno
import io.github.odps.homeserver.nucleo.EntrenoEjercicio
import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoPeso
import io.github.odps.homeserver.nucleo.EntrenoPlan
import io.github.odps.homeserver.nucleo.EntrenoProgreso
import io.github.odps.homeserver.nucleo.EntrenoRutina
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.EntrenoTipo
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.ZonaEntreno
import io.github.odps.homeserver.nucleo.serieEntreno
import java.time.Instant
import java.time.LocalDate
import kotlinx.coroutines.launch

private enum class DondeEntreno { HOY, GIMNASIO, FIN }

@Composable
fun PantallaEntreno(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val entreno = nucleo.entreno
    val e = mira(entreno.hoy)
    AlVolverLaRed { entreno.hoy.refresca() }
    val reloj = ahora().withZoneSameInstant(ZonaEntreno)
    val hoy = reloj.toLocalDate()
    val v = remember(e.valor, hoy) { e.valor?.en(hoy) }
    val toque = LocalHapticFeedback.current
    val manos = remember(entreno, toque) { ManosEntreno(entreno, app, toque) }
    val web = web(nucleo)
    var donde by rememberSaveable { mutableStateOf(DondeEntreno.HOY) }
    var elegida by rememberSaveable { mutableStateOf<String?>(null) }
    var empiezaEn by rememberSaveable { mutableStateOf<Int?>(null) }
    var pregunta by rememberSaveable { mutableStateOf(false) }
    // De un día para otro se empieza de nuevo; pero no a medianoche, con alguien entrenando.
    val jornada = "${reloj.minusHours(5).toLocalDate()}"
    var abierta by rememberSaveable { mutableStateOf(jornada) }
    LaunchedEffect(jornada) {
        if (abierta == jornada) return@LaunchedEffect
        abierta = jornada
        donde = DondeEntreno.HOY
        elegida = null
        pregunta = false
    }
    val r = v?.let { rutinaAhora(it, elegida, hoy) }
    // Los fallos, con su fecha, van en la nota de «Hoy»; aquí, lo que falta por salir.
    val estado = comoVa(entreno, e.copy(fallo = null)).orEmpty()
    val malas by entreno.rechazadas.collectAsStateWithLifecycle()
    val noQueridas = @Composable { NoQueridas(malas, v, entreno, manos) }

    fun termina() {
        pregunta = false
        val dia = v?.sesion?.dia ?: return
        DescansoEntreno.quita(app)
        manos.haz { entreno.termina(dia) }
        donde = DondeEntreno.FIN
    }

    BackHandler(donde != DondeEntreno.HOY) { donde = DondeEntreno.HOY }
    when {
        donde == DondeEntreno.GIMNASIO && v != null && r != null && r.ejercicios.isNotEmpty() ->
            GimnasioEntreno(v, r, hoy, empiezaEn, manos, estado, { donde = DondeEntreno.HOY }, { if (faltaEntreno(r, v) != null) pregunta = true else termina() }, noQueridas)
        donde == DondeEntreno.FIN && v?.sesion != null && r != null -> FinEntreno(v, r, estado, noQueridas) { donde = DondeEntreno.HOY }
        else -> Column(Modifier.fillMaxSize()) {
            AltoApp("Entreno", estado, vuelve, "Rutinas, sesión libre, historial, medidas y fotos") { web.abre(app = "entreno") }
            Tirable({ entreno.hoy.refresca(); entreno.progreso.refresca() }, Modifier.weight(1f)) {
                Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
                    NotaVieja(e, ahora())
                    noQueridas()
                    val aqui = rememberCoroutineScope()
                    when {
                        v == null && e.fallo == Fallo.ServidorAnterior -> ServidorAnterior("entreno", web)
                        v == null && e.fallo != null && !e.cargando ->
                            Vacio("Tu rutina no ha llegado", "${e.fallo!!.texto} Con abrirla una vez, luego vale sin red.", boton = "Probar otra vez") { aqui.launch { entreno.hoy.refresca() } }
                        v == null -> Esperando()
                        r == null -> {
                            Vacio(
                                "Aún no tienes rutinas", "Con una, aquí sale qué toca cada día y el modo gimnasio te lleva serie a serie. Se hacen en la web, o salen de lo que ya hayas apuntado.",
                                boton = "Crear una en la web",
                            ) { web.abre(app = "entreno") }
                            Peso(v.peso, hoy, manos, entreno)
                        }
                        else -> {
                            HoyToca(v, r, hoy, elige = { elegida = it }) {
                                empiezaEn = it
                                elegida = r.id // que no cambie a media sesión: al deshacer su única serie, o a medianoche
                                donde = DondeEntreno.GIMNASIO
                            }
                            TambienHoy(v, r, manos)
                            Peso(v.peso, hoy, manos, entreno)
                            Progreso(mira(entreno.progreso).valor, hoy)
                        }
                    }
                    Spacer(Modifier.height(Medida.s4))
                }
            }
            val descanso by DescansoEntreno.estado(app).collectAsStateWithLifecycle()
            descanso?.let { TiraDescanso(it) }
        }
    }

    if (pregunta && v != null && r != null) {
        val quedan = seriesDe(r) - hechasDe(r, v)
        AlertDialog(
            onDismissRequest = { pregunta = false },
            title = { Text("¿Lo dejas aquí?") },
            text = { Text(if (quedan == 1) "Queda 1 serie. Lo hecho está apuntado." else "Quedan $quedan series. Lo hecho está apuntado.") },
            confirmButton = { Boton("Terminar", clase = Clase.PRINCIPAL, onClick = { termina() }) },
            dismissButton = { Boton("Seguir") { pregunta = false } },
            shape = RoundedCornerShape(Medida.rL), containerColor = color.card, titleContentColor = color.ink, textContentColor = color.ink2,
        )
    }
}

/** La rutina manda: su nombre en grande, un botón, y debajo lo que lleva. */
@Composable
private fun HoyToca(v: EntrenoHoy, r: EntrenoRutina, hoy: LocalDate, elige: (String) -> Unit, entrena: (Int?) -> Unit) {
    val hechas = hechasDe(r, v)
    val total = seriesDe(r)
    val s = v.sesion
    val acabada = s?.acaba != null
    Column(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(Medida.s1)) {
        Titulo(r.nombre, sobre = if (acabada) "Hecho por hoy" else if (hechas > 0) "Entrenando" else if (r.id == v.rutinaDe(hoy)?.id) "Hoy toca" else "Otra rutina")
        Text(
            when {
                acabada -> "${duraEntreno(s.empieza, s.acaba!!)} · ${cuantasSeries(s.series)}"
                hechas > 0 -> "$hechas de ${cuantasSeries(total)}"
                else -> "${cuantosEjercicios(r.ejercicios.size)} · ${cuantasSeries(total)} · unos ${minutosEntreno(r)} min"
            },
            style = Estilo.texto, color = color.ink2,
        )
    }
    if (r.ejercicios.isEmpty()) Text("Esta rutina no tiene ejercicios: se ponen en la web.", style = Estilo.cuerpo, color = color.muted)
    else BotonEntreno(if (acabada) "Apuntar algo más" else if (s != null && hechas > 0) "Seguir" else "Empezar", Modifier.padding(vertical = Medida.s1)) { entrena(null) }
    if (v.rutinas.size > 1) FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
        v.rutinas.forEach { x -> key(x.id) { Pildora(x.nombre, x.id == r.id, papel = Role.RadioButton) { elige(x.id) } } }
    }
    Column {
        r.ejercicios.forEachIndexed { i, p ->
            if (i > 0) Linea()
            FilaPlan(p, v.hechas(p.clave).size, hoy) { entrena(i) }
        }
    }
}

@Composable
private fun FilaPlan(p: EntrenoPlan, hechas: Int, hoy: LocalDate, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = onClick).heightIn(min = 64.dp).padding(vertical = 10.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
            Text(p.nombre, style = Estilo.fila, color = color.ink)
            Text(sinPartir(conComas(p.objetivo)), style = Estilo.cuerpo, color = aspecto.accent)
            Text(p.ultima?.let { sinPartir("Antes, ${conComas(it.texto)} · ${diaEntreno(it.dia, hoy)}") } ?: "Es la primera vez", style = Estilo.menor, color = color.muted)
            if (p.estancado) Text("Estancado: hoy, descarga", style = Estilo.menor, color = color.warn)
        }
        if (hechas >= p.series && p.series > 0) Icon(Iconos.hecho, "Hecho", Modifier.size(22.dp * crece), aspecto.accent)
        else if (hechas > 0) Text("$hechas/${p.series}", Modifier.semantics { contentDescription = "$hechas de ${p.series} hechas" }, style = Estilo.cifra, color = color.ink2)
        else Icon(Iconos.sigue, null, Modifier.size(18.dp), color.muted)
    }
}

/** Lo que no es de la rutina: apuntado en la web o dicho a Talia. */
@Composable
private fun TambienHoy(v: EntrenoHoy, r: EntrenoRutina, manos: ManosEntreno) {
    val otros = v.sesion?.ejercicios.orEmpty().filter { x -> r.ejercicios.none { it.clave == x.clave } }
    if (otros.isEmpty()) return
    var corrigiendo by rememberSaveable { mutableStateOf<String?>(null) }
    Cabecera("También hoy")
    otros.forEach { x ->
        Text(x.nombre, Modifier.padding(top = Medida.s1), style = Estilo.fila, color = color.ink)
        x.series.forEachIndexed { n, s ->
            if (n > 0) Linea()
            key(s.id) { FilaSerieEntreno(n + 1, s, { corrigiendo = s.id }, porLado = x.porLado) }
        }
    }
    corrigiendo?.let { id ->
        key(id) {
            val que: Pair<EntrenoEjercicio, EntrenoSerie>? = remember { otros.firstNotNullOfOrNull { x -> x.series.find { it.id == id }?.let { x to it } } }
            if (que == null) LaunchedEffect(Unit) { corrigiendo = null }
            else HojaSerieEntreno(que.first.nombre, que.second, que.first.tipo, { corrigiendo = null }, { manos.corrige(que.first.clave, it) }) { manos.quita(que.second) }
        }
    }
}

@Composable
private fun Peso(p: EntrenoPeso?, hoy: LocalDate, manos: ManosEntreno, entreno: Entreno) {
    var poniendo by rememberSaveable { mutableStateOf(false) }
    val deHoy = p?.dia == "$hoy"
    Cabecera("Tu peso")
    Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(p?.let { "${numEntreno(it.kg)} kg" } ?: "Sin apuntar", style = CifraEntreno.copy(fontSize = Letra.head), color = color.ink)
            if (p != null) Text(
                listOfNotNull(diaEntreno(p.dia, hoy).mayuscula(), p.media?.let { "media ${numEntreno(it)}" }, p.enLaSemana?.let { "${cambioEntreno(it)} en la semana" }).joinToString(" · "),
                style = Estilo.menor, color = color.muted,
            )
        }
        Boton(if (deHoy) "Corregir" else "Apuntar", Modifier.heightIn(min = 52.dp)) { poniendo = true }
    }
    if (poniendo) HojaPesoEntreno(p, { poniendo = false }) { manos.haz { entreno.pesa(it) } }
}

@Composable
private fun Progreso(p: EntrenoProgreso?, hoy: LocalDate) {
    if (p == null || p.semanas.isEmpty()) return
    val esta = p.semanas.last().sesiones
    Cabecera("Tus semanas")
    Text(
        when (esta) {
            0 -> "Esta semana, aún ninguna"
            1 -> "1 sesión esta semana"
            else -> "$esta sesiones esta semana"
        },
        style = Estilo.fila, color = color.ink,
    )
    val tope = p.semanas.maxOf { it.sesiones }.coerceAtLeast(1)
    val dicho = "Sesiones por semana, de hace ${p.semanas.size - 1} semanas a esta: " + p.semanas.joinToString { "${it.sesiones}" }
    Column(Modifier.clearAndSetSemantics { contentDescription = dicho }) {
        Row(Modifier.fillMaxWidth().height(64.dp), Arrangement.spacedBy(4.dp), Alignment.Bottom) {
            p.semanas.forEachIndexed { i, s ->
                val alto = if (s.sesiones == 0) 2.dp else 64.dp * (s.sesiones.toFloat() / tope)
                Box(Modifier.weight(1f).height(alto).background(if (i == p.semanas.lastIndex) aspecto.accent else color.field, RoundedCornerShape(topStart = 4.dp, topEnd = 4.dp)))
            }
        }
        Linea(tinta = color.rule)
        Row(Modifier.fillMaxWidth().padding(top = 3.dp), Arrangement.SpaceBetween) {
            Text(diaEntreno(p.semanas.first().lunes, hoy), style = Estilo.menor, color = color.muted)
            Text("esta", style = Estilo.menor, color = color.muted)
        }
    }
    if (p.records.isEmpty()) return
    Cabecera("Récords recientes")
    p.records.forEach { x ->
        Column(Modifier.fillMaxWidth().padding(vertical = 6.dp).semantics(mergeDescendants = true) {}) {
            Text(x.nombre, style = Estilo.fila, color = color.ink)
            Text("${numEntreno(x.kg)} kg a una repetición, antes ${numEntreno(x.antes)} · ${diaEntreno(x.dia, hoy)}", style = Estilo.menor, color = color.muted)
        }
    }
}

/** Lo que el servidor no ha aceptado. Una serie se puede abrir y corregir. */
@Composable
private fun NoQueridas(malas: List<Rechazada>, v: EntrenoHoy?, entreno: Entreno, manos: ManosEntreno) {
    var abierta by rememberSaveable { mutableStateOf<String?>(null) }
    fun plan(clave: String) = v?.rutinas?.firstNotNullOfOrNull { r -> r.ejercicios.find { it.clave == clave } }
    malas.forEach { x ->
        key(x.clave) {
            val s = x.serieEntreno()
            val que = when (x.op) {
                "set.save" -> "${plan(s?.first.orEmpty())?.nombre ?: "Una serie"}: ${s?.let { textoSerie(it.second) }.orEmpty()}"
                "set.delete" -> "Quitar una serie"
                "weight.save" -> "Tu peso"
                else -> "Terminar el entreno"
            }
            NoQuerida(que, x.motivo, { manos.haz { entreno.reintenta(x.clave) } }, { manos.haz { entreno.descarta(x.clave) } }, cambia = s?.let { { abierta = x.clave } })
            if (s != null && abierta == x.clave) {
                HojaSerieEntreno(que.substringBefore(":"), s.second, plan(s.first)?.tipo ?: EntrenoTipo.REPES, { abierta = null }, { manos.corrige(s.first, it) }, null)
            }
        }
    }
}

@Composable
private fun FinEntreno(v: EntrenoHoy, r: EntrenoRutina, estado: String, noQueridas: @Composable () -> Unit, vuelve: () -> Unit) {
    val s = v.sesion!!
    Column(Modifier.fillMaxSize()) {
        AltoApp(r.nombre, estado, vuelve)
        Column(
            Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3, vertical = Medida.s5),
            Arrangement.spacedBy(Medida.s2), Alignment.CenterHorizontally,
        ) {
            Box(Modifier.size(84.dp).background(aspecto.accentSoft, CircleShape), Alignment.Center) { Icon(Iconos.hecho, null, Modifier.size(44.dp), aspecto.accent) }
            Column(Modifier.semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite }, Arrangement.spacedBy(Medida.s2), Alignment.CenterHorizontally) {
                Text(duraEntreno(s.empieza, s.acaba ?: Instant.now()), Modifier.semantics { heading() }, style = CifraEntreno.copy(fontSize = Letra.title * 1.4f), color = color.ink, textAlign = TextAlign.Center)
                Text("${cuantasSeries(s.series)} de ${cuantosEjercicios(s.ejercicios.distinctBy { it.clave }.size)}", style = Estilo.portada, color = color.ink, textAlign = TextAlign.Center)
                Text(finDelEntreno(hechasDe(r, v), seriesDe(r)), style = Estilo.texto, color = color.ink2, textAlign = TextAlign.Center)
            }
            noQueridas() // la hora de fin espera por ellas
        }
        BotonEntreno("Listo", Modifier.padding(horizontal = Medida.s3, vertical = 12.dp), onClick = vuelve)
    }
}
