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
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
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
import io.github.odps.homeserver.nucleo.EntrenoCiclo
import io.github.odps.homeserver.nucleo.EntrenoEjercicio
import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoMesa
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
import io.github.odps.homeserver.nucleo.ejercicioEntreno
import io.github.odps.homeserver.nucleo.serieEntreno
import java.time.Instant
import java.time.LocalDate
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private enum class DondeEntreno { HOY, GIMNASIO, BUSCA, FIN }

@Composable
fun PantallaEntreno(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val entreno = nucleo.entreno
    val e = mira(entreno.hoy)
    val catalogo by entreno.catalogo.estado.collectAsStateWithLifecycle()
    LaunchedEffect(entreno) { entreno.traeCatalogo() } // aquí, y no al buscar: en el gimnasio puede no haber red
    AlVolverLaRed {
        entreno.hoy.refresca()
        entreno.traeCatalogo()
    }
    val reloj = ahora().withZoneSameInstant(ZonaEntreno)
    val hoy = reloj.toLocalDate()
    val v = remember(e.valor, hoy) { e.valor?.en(hoy) }
    val toque = LocalHapticFeedback.current
    val manos = remember(entreno, toque) { ManosEntreno(entreno, app, toque) }
    val web = web(nucleo)
    var donde by rememberSaveable { mutableStateOf(DondeEntreno.HOY) }
    var elegida by rememberSaveable { mutableStateOf<String?>(null) }
    var empiezaEn by rememberSaveable { mutableStateOf<String?>(null) }
    var buscaDesde by rememberSaveable { mutableStateOf(DondeEntreno.HOY) }
    // Al volver del buscador sin elegir, el gimnasio sigue como estaba; al entrar en él, empieza de nuevo.
    val gimnasios = rememberSaveableStateHolder()
    var entrada by rememberSaveable { mutableIntStateOf(0) }
    var pregunta by rememberSaveable { mutableStateOf(false) }
    // De un día para otro se empieza de nuevo; pero no a medianoche, con alguien entrenando.
    val jornada = "${reloj.minusHours(5).toLocalDate()}"
    var abierta by rememberSaveable { mutableStateOf(jornada) }
    val mesa = entreno.mesa.collectAsStateWithLifecycle().value?.takeIf { it.dia == jornada }
    LaunchedEffect(jornada) {
        entreno.prepara(jornada)
        if (abierta == jornada) return@LaunchedEffect
        abierta = jornada
        donde = DondeEntreno.HOY
        elegida = null
        pregunta = false
    }
    val r = v?.takeIf { mesa != null }?.let { rutinaAhora(it, elegida, hoy, mesa) }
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

    fun busca() {
        buscaDesde = donde
        donde = DondeEntreno.BUSCA
    }

    /** [en]: el ejercicio por el que se empieza. */
    fun entrena(rutina: String, en: String?, anade: EntrenoPlan? = null) = manos.haz {
        entreno.prepara(jornada) { m -> m.empieza(rutina).let { if (anade == null || it.anadidos.any { x -> x.clave == anade.clave }) it else it.copy(anadidos = it.anadidos + anade) } }
        empiezaEn = en
        elegida = rutina // que no cambie a media sesión: al deshacer su única serie, o a medianoche
        entrada++
        donde = DondeEntreno.GIMNASIO
    }

    fun atras() {
        donde = if (donde == DondeEntreno.BUSCA) buscaDesde else DondeEntreno.HOY
    }

    BackHandler(donde != DondeEntreno.HOY) { atras() }
    // Se ha quitado el último de una sesión libre. Con un margen: recién añadido, tarda un instante en llegar aquí.
    if (donde == DondeEntreno.GIMNASIO && r?.ejercicios?.isEmpty() == true) LaunchedEffect(Unit) {
        delay(500)
        donde = DondeEntreno.HOY
    }
    when {
        donde == DondeEntreno.GIMNASIO && v != null && r != null && r.ejercicios.isNotEmpty() ->
            gimnasios.SaveableStateProvider(entrada) {
                GimnasioEntreno(
                    v, r, hoy, empiezaEn, mesa!!.calentado, { que, si -> manos.calienta(jornada, que, si) }, manos, estado, ::atras, ::busca,
                    mesa.anadidos.takeIf { mesa.rutina == r.id }?.let { suyos -> { p -> if (suyos.any { it.clave == p.clave }) manos.haz { entreno.prepara(jornada) { m -> m.copy(anadidos = m.anadidos.filter { it.clave != p.clave }) } } } },
                    { if (faltaEntreno(r, v) != null) pregunta = true else termina() }, noQueridas,
                )
            }
        donde == DondeEntreno.BUSCA && v != null && r != null -> {
            val aqui = rememberCoroutineScope()
            LaunchedEffect(Unit) { entreno.traeCatalogo() }
            BuscaEntreno(catalogo, v, r, hoy, estado, { aqui.launch { entreno.traeCatalogo(yaMismo = true) } }, { web.abre(app = "entreno") }, ::atras) { x ->
                entrena(r.id, x.clave, planLibre(v, x).takeIf { r.ejercicios.none { it.clave == x.clave } })
            }
        }
        donde == DondeEntreno.FIN && v?.sesion != null && r != null -> FinEntreno(v, r, estado, noQueridas, { Movilidad(r, mesa!!, manos, abierta = true) }) { donde = DondeEntreno.HOY }
        else -> Column(Modifier.fillMaxSize()) {
            AltoApp("Entreno", estado, vuelve, "Rutinas, historial, medidas, comida y fotos") { web.abre(app = "entreno") }
            Tirable({ entreno.hoy.refresca(); entreno.progreso.refresca() }, Modifier.weight(1f)) {
                Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
                    NotaVieja(e, ahora())
                    noQueridas()
                    val aqui = rememberCoroutineScope()
                    when {
                        v == null && e.fallo == Fallo.ServidorAnterior -> ServidorAnterior("entreno", web)
                        v == null && e.fallo != null && !e.cargando ->
                            Vacio("Tu rutina no ha llegado", texto = "${e.fallo!!.texto} Con abrirla una vez, luego vale sin red.", boton = "Probar otra vez") { aqui.launch { entreno.hoy.refresca() } }
                        v == null || r == null -> Esperando()
                        else -> {
                            v.ciclo?.let { Ciclo(it, hoy, viejo = e.fallo != null) }
                            HoyToca(v, r, hoy, { elegida = it }, ::busca) { entrena(r.id, it) }
                            if (v.sesion?.acaba != null && r.ejercicios.any { v.hechas(it.clave).isNotEmpty() }) Movilidad(r, mesa!!, manos, abierta = false)
                            v.avisos.take(3).forEach { AvisoEnEntreno(it, Modifier.padding(vertical = Medida.s1)) }
                            if (v.rutinas.isEmpty()) Boton("Crear una rutina en la web", Modifier.fillMaxWidth()) { web.abre(app = "entreno") }
                            Peso(v.peso, hoy, manos, entreno)
                            Ejercicios(v, r, hoy, ::busca) { entrena(r.id, it) }
                            TambienHoy(v, r, manos)
                            Progreso(mira(entreno.progreso).valor, hoy)
                            Cabecera("En la web")
                            Boton("Importar un plan", Modifier.fillMaxWidth()) { web.abre(ruta = "/entreno/plan/importar") }
                            Boton("Llevarte tu historial", Modifier.fillMaxWidth()) { web.abre(ruta = "/entreno/llevar") }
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
        Confirma(
            "¿Lo dejas aquí?", if (quedan == 1) "Queda 1 serie. Lo hecho está apuntado." else "Quedan $quedan series. Lo hecho está apuntado.",
            "Terminar", { pregunta = false }, no = "Seguir", clase = Clase.PRINCIPAL, haz = ::termina,
        )
    }
}

/** Por dónde va el plan. [viejo]: no ha llegado nada nuevo. */
@Composable
private fun Ciclo(c: EntrenoCiclo, hoy: LocalDate, viejo: Boolean) {
    Column(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {}) {
        Text(puntosPegados(semanaEntreno(c, hoy)), style = Estilo.fila, color = color.ink)
        Text(c.nombre, style = Estilo.menor, color = color.muted)
    }
    c.atrasada?.takeIf { viejo }?.let { Nota("Los ejercicios son aún los de la semana $it.") }
}

/** Al acabar: se marca y ya está, como el calentamiento. */
@Composable
private fun Movilidad(r: EntrenoRutina, mesa: EntrenoMesa, manos: ManosEntreno, abierta: Boolean) {
    if (r.movilidad.isEmpty()) return
    var abierto by rememberSaveable(r.id) { mutableStateOf(abierta) }
    PasosEntreno("Movilidad", r.movilidad, mesa.calentado, { que, si -> manos.calienta(mesa.dia, que, si) }, abierto, { abierto = it }, ::marcaDe)
}

/** El marcador: qué toca, cuánto es y empezar. */
@Composable
private fun HoyToca(v: EntrenoHoy, r: EntrenoRutina, hoy: LocalDate, elige: (String) -> Unit, busca: () -> Unit, entrena: (String?) -> Unit) {
    val s = v.sesion
    val libre = r.id == LIBRE
    val acabada = s?.acaba != null
    val empezada = r.ejercicios.any { v.hechas(it.clave).isNotEmpty() }
    Column(Modifier.padding(top = if (bajo) 0.dp else Medida.s2), Arrangement.spacedBy(Medida.s1)) {
        Etiqueta(if (acabada) "Hecho por hoy" else if (empezada) "Entrenando" else if (libre) "Sin rutina" else cuandoToca(v, r, hoy), tinta = aspecto.accent)
        Manda(r.nombre, Modifier.semantics { heading() }, compara = true)
        Text(
            when {
                acabada -> "${duraEntreno(s.empieza, s.acaba!!)} · ${cuantasSeries(s.series)}"
                r.ejercicios.isEmpty() -> if (libre) "Eliges los ejercicios sobre la marcha" else if (r.enPlan) "Esta semana no lleva ejercicios" else "Aún sin ejercicios"
                empezada || libre -> "${cuantosEjercicios(r.ejercicios.size)} · ${vanEntreno(r, v)}"
                else -> "${cuantosEjercicios(r.ejercicios.size)} · ${cuantasSeries(seriesDe(r))} · unos ${minutosEntreno(r)} min"
            },
            style = Estilo.texto, color = color.ink2,
        )
    }
    BotonEntreno(if (acabada) "Apuntar algo más" else if (empezada) "Seguir" else "Empezar", Modifier.padding(vertical = Medida.s1)) { if (r.ejercicios.isEmpty()) busca() else entrena(null) }
    val grupos = listOf(v.delPlan, v.rutinas - v.delPlan.toSet()).filter { it.isNotEmpty() }
    Column(Modifier.selectableGroup()) {
        grupos.forEachIndexed { i, suyas ->
            if (i > 0) Etiqueta("Otras rutinas", Modifier.padding(top = Medida.s1))
            FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                suyas.forEach { x -> key(x.id) { Pildora(x.nombre, x.id == r.id, papel = Role.RadioButton) { elige(x.id) } } }
                if (i == grupos.lastIndex) Pildora("Sesión libre", libre, papel = Role.RadioButton) { elige(LIBRE) }
            }
        }
    }
}

@Composable
private fun Ejercicios(v: EntrenoHoy, r: EntrenoRutina, hoy: LocalDate, busca: () -> Unit, entrena: (String) -> Unit) {
    if (r.ejercicios.isEmpty()) return // su botón ya busca
    Column {
        r.ejercicios.forEachIndexed { i, p ->
            if (i > 0) Linea()
            FilaPlan(p, textoPareja(r, i), v.van(p.clave), hoy) { entrena(p.clave) }
        }
    }
    Boton("Añadir un ejercicio", Modifier.fillMaxWidth(), onClick = busca)
}

@Composable
private fun FilaPlan(p: EntrenoPlan, pareja: String?, hechas: Int, hoy: LocalDate, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = onClick).heightIn(min = 64.dp).padding(vertical = 10.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
            Text(p.nombre, style = Estilo.fila, color = color.ink)
            if (p.objetivo.isNotEmpty()) Text(sinPartir(objetivoEntreno(p)), style = Estilo.cuerpo, color = aspecto.accent)
            if (pareja != null) Text(pareja, style = Estilo.menor, color = color.ink2)
            Text(p.ultima?.let { sinPartir("Antes, ${conComas(it.texto)} · ${diaEntreno(it.dia, hoy)}") } ?: "Es la primera vez", style = Estilo.menor, color = color.muted)
            if (p.estancado) Text("Estancado: hoy, descarga", style = Estilo.menor, color = color.warn)
        }
        if (hechas >= p.series && p.series > 0) Icon(Iconos.hecho, "Hecho", Modifier.size(22.dp * crece), aspecto.accent)
        else if (hechas > 0 && p.libre) Text(cuantasSeries(hechas), style = Estilo.menor, color = color.ink2)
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
        val numeros = numerosEntreno(x.series)
        x.series.forEachIndexed { n, s ->
            if (n > 0) Linea()
            key(s.id) { FilaSerieEntreno(numeros[n], s, { corrigiendo = s.id }, porLado = x.porLado) }
        }
    }
    corrigiendo?.let { id ->
        key(id) {
            val que: Pair<EntrenoEjercicio, EntrenoSerie>? = remember { otros.firstNotNullOfOrNull { x -> x.series.find { it.id == id }?.let { x to it } } }
            if (que == null) LaunchedEffect(Unit) { corrigiendo = null }
            else HojaSerieEntreno(que.first.nombre, que.second, que.first.tipo, { corrigiendo = null }, { manos.corrige(que.first.clave, it) }, { manos.quita(que.second) })
        }
    }
}

/** Se lee, y va sobre el papel: entre dos rayas, como en la web. */
@Composable
private fun Peso(p: EntrenoPeso?, hoy: LocalDate, manos: ManosEntreno, entreno: Entreno) {
    var poniendo by rememberSaveable { mutableStateOf(false) }
    Column(Modifier.padding(vertical = Medida.s1)) {
        Linea(tinta = color.rule)
        Row(Modifier.fillMaxWidth().padding(vertical = Medida.s2), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
            Column(Modifier.weight(1f).semantics(mergeDescendants = true) {}) {
                Text(p?.let { "${numEntreno(it.kg)} kg" } ?: "Tu peso", style = CifraEntreno.copy(fontSize = Letra.value), color = color.ink)
                Text(
                    // Con la letra grande un trozo entero no cabe en su línea, y se partiría el número.
                    if (p == null) "Sin apuntar" else listOfNotNull(
                        "Tu peso, ${diaEntreno(p.dia, hoy)}", p.media?.let { "media ${numEntreno(it)}" }, p.enLaSemana?.let { "${cambioEntreno(it)} en la semana" },
                    ).joinToString(" · ").let { if (letraGrande) puntosPegados(it) else sinPartir(it) },
                    style = Estilo.menor, color = color.muted,
                )
            }
            Boton(if (p?.dia == "$hoy") "Corregir" else "Apuntar") { poniendo = true }
        }
        Linea(tinta = color.rule)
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
                "set.save" -> "${plan(s?.first.orEmpty())?.nombre ?: x.ejercicioEntreno() ?: "Una serie"}: ${s?.let { textoSerie(it.second) }.orEmpty()}"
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
private fun FinEntreno(v: EntrenoHoy, r: EntrenoRutina, estado: String, noQueridas: @Composable () -> Unit, movilidad: @Composable () -> Unit, vuelve: () -> Unit) {
    val s = v.sesion!!
    Column(Modifier.fillMaxSize()) {
        AltoApp(r.nombre, estado, vuelve)
        Column(
            Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3, vertical = if (bajo) Medida.s3 else Medida.s5),
            Arrangement.spacedBy(Medida.s2), Alignment.CenterHorizontally,
        ) {
            Box(Modifier.size(84.dp).background(aspecto.accentSoft, CircleShape), Alignment.Center) { Icon(Iconos.hecho, null, Modifier.size(44.dp), aspecto.accent) }
            Column(Modifier.semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite }, Arrangement.spacedBy(Medida.s2), Alignment.CenterHorizontally) {
                Manda(duraEntreno(s.empieza, s.acaba ?: Instant.now()), Modifier.semantics { heading() }, numero = true, compara = true)
                Text("${cuantasSeries(s.series)} de ${cuantosEjercicios(s.ejercicios.filter { x -> x.series.any { !it.deAproximacion } }.distinctBy { it.clave }.size)}", style = Estilo.portada, color = color.ink, textAlign = TextAlign.Center)
                Text(finDelEntreno(hechasDe(r, v), seriesDe(r)), style = Estilo.texto, color = color.ink2, textAlign = TextAlign.Center)
            }
            noQueridas() // la hora de fin espera por ellas
            Box(Modifier.padding(top = Medida.s2)) { movilidad() }
        }
        BotonEntreno("Listo", Modifier.padding(horizontal = Medida.s3, vertical = 12.dp), onClick = vuelve)
    }
}
