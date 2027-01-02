package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.toggleableState
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.max
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.AGENDA_DIAS
import io.github.odps.homeserver.nucleo.AGENDA_ZONA
import io.github.odps.homeserver.nucleo.Agenda
import io.github.odps.homeserver.nucleo.AgendaCumple
import io.github.odps.homeserver.nucleo.AgendaEnvio
import io.github.odps.homeserver.nucleo.AgendaEscrito
import io.github.odps.homeserver.nucleo.AgendaFila
import io.github.odps.homeserver.nucleo.AgendaHoy
import io.github.odps.homeserver.nucleo.AgendaNo
import io.github.odps.homeserver.nucleo.AgendaSuceso
import io.github.odps.homeserver.nucleo.AgendaTarea
import io.github.odps.homeserver.nucleo.AgendaUnDia
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.HabitosPantalla
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.agendaAhora
import io.github.odps.homeserver.nucleo.agendaDe
import io.github.odps.homeserver.nucleo.agendaDias
import io.github.odps.homeserver.nucleo.agendaMes
import io.github.odps.homeserver.nucleo.agendaSuceso
import io.github.odps.homeserver.nucleo.agendaTarea
import io.github.odps.homeserver.nucleo.enTexto
import io.github.odps.homeserver.nucleo.escrito
import io.github.odps.homeserver.nucleo.esProvisional
import io.github.odps.homeserver.nucleo.vencida
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.LocalTime
import java.time.YearMonth
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val LINEAS_MANDA = 3 // las del título de lo que viene: más taparían el día
private const val SE_QUEDA = 4_000L // la hecha, bajo el dedo, antes de irse

private enum class Pestana(val nombre: String) { HOY("Hoy"), TAREAS("Tareas"), MES("Mes"), HABITOS("Hábitos") }

/** Lo que se hace con la agenda. En el ámbito de la app: no depende de seguir en la pantalla. */
class ManosAgenda(
    private val agenda: Agenda, private val ambito: CoroutineScope, private val toque: HapticFeedback, private val voz: Voz, val web: Web,
    /** Abre la hoja de una tarea. */
    val abre: (AgendaTarea) -> Unit,
    /** Abre la ficha de un evento. */
    val mira: (AgendaSuceso) -> Unit,
    /** Abre la hoja con lo que no ha podido ser, para corregirlo. */
    val corrige: (AgendaNo) -> Unit,
) {
    fun haz(que: suspend () -> Unit) {
        ambito.launch { que() }
    }

    /** [seVe]: sale en lo que se está mirando. */
    fun apunta(x: AgendaEscrito, hoy: LocalDate, seVe: Boolean) {
        haz { agenda.anade(x) }
        if (!seVe) voz.di("Apuntada ${x.dia?.let { paraCuando(x, it, hoy) } ?: "sin fecha"}.")
    }

    fun creaEvento(x: AgendaEscrito, hoy: LocalDate) {
        haz { agenda.creaEvento(x) }
        voz.di("Apuntado ${paraCuando(x, x.dia ?: hoy, hoy)}.")
    }

    private fun paraCuando(x: AgendaEscrito, dia: LocalDate, hoy: LocalDate) =
        listOfNotNull("para", diaAgenda(dia, hoy), x.hora?.let { aLasAgenda("$it") }).joinToString(" ")

    fun marca(t: AgendaTarea) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        if (t.hecha) return haz { agenda.reabre(t) }
        haz { agenda.hecha(t) }
        voz.di("Hecha: ${corto(t.titulo)}", "Deshacer", { haz { agenda.reabre(t) } })
    }

    fun mueve(t: AgendaTarea, dia: LocalDate, hora: LocalTime?, hoy: LocalDate) {
        haz { agenda.mueve(t, dia, hora) }
        voz.di("${pasaAAgenda(dia, hoy)}: ${corto(t.titulo)}", "Deshacer", { haz { agenda.comoEstaba(t) } })
    }

    fun quita(t: AgendaTarea) {
        haz { agenda.quita(t) }
        voz.di("Borrada: ${corto(t.titulo)}", "Deshacer", { haz { agenda.devuelve(t) } })
    }

    fun cambiaEvento(s: AgendaSuceso, x: AgendaEscrito, hoy: LocalDate) {
        haz { agenda.cambiaEvento(s, x) }
        // Si se ha ido de donde se miraba.
        x.dia?.takeIf { "$it" != s.dia }?.let { voz.di("${pasaAAgenda(it, hoy)}: ${corto(x.titulo)}") }
    }

    fun quitaEvento(s: AgendaSuceso) {
        haz { agenda.quitaEvento(s) }
        voz.di("Borrado: ${corto(s.titulo)}", "Deshacer", { haz { agenda.devuelveEvento(s) } })
    }

    fun reintenta(no: AgendaNo) = haz { agenda.reintenta(no.clave) }
    fun laMia(no: AgendaNo) = haz { agenda.laMia(no) }
    fun descarta(no: AgendaNo) = haz { agenda.descarta(no.clave) }

    private fun corto(titulo: String) = if (titulo.length > 40) titulo.take(39).trimEnd() + "…" else titulo
}

@Composable
fun PantallaAgenda(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val agenda = nucleo.agenda
    val e = mira(agenda.hoy)
    val reloj = ahora()
    val ahora = reloj.withZoneSameInstant(AGENDA_ZONA).toLocalDateTime()
    val hoy = ahora.toLocalDate()
    LaunchedEffect(hoy) { agenda.hoy.refresca() } // ha pasado la medianoche con la pantalla abierta
    val v = e.valor
    val web = web(nucleo)
    val voz = LocalVoz.current
    val toque = LocalHapticFeedback.current

    // Los hábitos, si van dentro. Son su app de siempre, con sus datos y su cola: aquí solo se ven.
    val habitos = nucleo.habitos
    val inicio by nucleo.inicio.estado.collectAsStateWithLifecycle()
    val deHabitos = if (inicio.valor?.dentroDe("habitos") == "agenda") mira(habitos.pantalla) else null
    if (deHabitos != null) AlVolverLaRed { habitos.pantalla.refresca() }
    val noDeHabitos = if (deHabitos != null) noHabitos(habitos) else emptyList()
    var hojaHabito by rememberSaveable { mutableStateOf<String?>(null) }
    val manosHabitos = manosHabitos(habitos) { hojaHabito = it }

    val tocada by app.seccionTocada.collectAsStateWithLifecycle()
    var elegida by rememberSaveable { mutableStateOf(if (tocada == "habitos") Pestana.HABITOS else Pestana.HOY) }
    val pestana = if (elegida == Pestana.HABITOS && deHabitos == null) Pestana.HOY else elegida
    var deFuera by rememberSaveable { mutableStateOf(elegida == Pestana.HABITOS) } // se ha abierto por sus hábitos: «atrás» sale
    var mes by rememberSaveable { mutableStateOf(YearMonth.from(hoy)) }
    var elegido by rememberSaveable { mutableStateOf(hoy) } // en el mes

    AlVolverLaRed {
        agenda.hoy.refresca()
        if (elegida == Pestana.MES) agenda.meses["$mes"].refresca()
    }

    // Lo que hay abierto en una hoja, entero (ver enTexto). Lo rechazado, por su clave.
    var cambiando by rememberSaveable { mutableStateOf<String?>(null) }
    var viendo by rememberSaveable { mutableStateOf<String?>(null) }
    var cambiandoEvento by rememberSaveable { mutableStateOf<String?>(null) }
    var corrigiendo by rememberSaveable { mutableStateOf<String?>(null) }
    var nuevo by rememberSaveable { mutableStateOf<Pair<LocalDate, LocalTime?>?>(null) } // un evento, y para cuándo
    var nuevaTarea by rememberSaveable { mutableStateOf(false) }
    val manos = remember(agenda, toque, voz, web) {
        ManosAgenda(agenda, app.ambito, toque, voz, web, { cambiando = it.enTexto() }, { viendo = it.enTexto() }, { corrigiendo = it.clave })
    }

    val idas = seVan(v)
    val tareas = remember(v, idas) { v?.tareas.orEmpty().filter { !it.hecha || it.id !in idas } }
    val rechazadas by agenda.rechazadas.collectAsStateWithLifecycle()
    val noes = remember(rechazadas, v) { rechazadas.map(agenda::cuenta) }
    val meses = if (pestana == Pestana.MES) mira(agenda.meses["$mes"]) else null

    val texto = rememberTextFieldState()
    val lista = rememberLazyListState()
    fun ve(a: Pestana) {
        elegida = a
        deFuera = false
        lista.requestScrollToItem(0)
    }
    BackHandler(pestana != Pestana.HOY && !deFuera) { ve(Pestana.HOY) }
    LaunchedEffect(tocada) {
        when (tocada) {
            "habitos" -> if (elegida != Pestana.HABITOS) ve(Pestana.HABITOS)
            "agenda" -> if (elegida == Pestana.HABITOS) ve(Pestana.HOY)
            else -> return@LaunchedEffect
        }
        app.seccionTocada.value = null
    }
    DiceLoNoQuerido(noes.size, lista)

    var apuntando by remember { mutableStateOf(false) }
    val deSerie = when (pestana) { Pestana.HOY -> hoy; Pestana.TAREAS, Pestana.HABITOS -> null; Pestana.MES -> elegido }
    // Aquí, y no en la caja, que al girar cambia de sitio.
    var cuando by rememberSaveable(deSerie) { mutableStateOf<Pair<LocalDate?, LocalTime?>>(deSerie to null) }
    val apunta = @Composable { m: Modifier ->
        DondeSeApunta(texto, hoy, deSerie, cuando, { d, h -> cuando = d to h }, { apuntando = it }, m, anade = { x, seVe -> manos.apunta(x, hoy, seVe) }, evento = { d, h -> nuevo = d to h })
    }
    val conApuntar = bajo // tumbado no hay alto para tenerlo siempre delante
    val anterior = e.fallo == Fallo.ServidorAnterior && e.de == null
    val conEvento = deSerie != null && !anterior
    val conMas = conEvento && (bajo || letraGrande)
    val anadir = @Composable { m: Modifier, boton: @Composable (String, () -> Unit) -> Unit ->
        Anadir(deHabitos != null, m, if (conMas) 0.dp else Medida.s3, { nuevo = deSerie!! to null }, { nuevaTarea = true }, { hojaHabito = NUEVO_HABITO }, boton)
    }
    // Las que esperan al «Deshacer» no están pendientes de nada.
    val esperan = agenda.porMandar.collectAsStateWithLifecycle().value - agenda.enMargen.collectAsStateWithLifecycle().value
    Column(Modifier.fillMaxSize().imePadding()) {
        if (pestana == Pestana.HABITOS) AltoApp("Agenda", comoVanHabitos(habitos, deHabitos!!), vuelve, HABITOS_EN_LA_WEB) { web.abre(app = "habitos") }
        else {
            val suyos = if (deHabitos != null) habitos.cambios.collectAsStateWithLifecycle().value else 0
            AltoApp("Agenda", comoVa(esperan.size + suyos, e.copy(fallo = null)).orEmpty(), vuelve, enLaWeb = "Correo, contactos, rutinas y ajustes") { web.abre(app = "agenda") }
        }
        if (!anterior) {
            Pestanas(pestana, deHabitos != null, tareas.count { !it.hecha }, ::ve)
            if (!conApuntar && pestana != Pestana.HABITOS) apunta(Modifier.padding(horizontal = Medida.s3))
        }
        if (pestana == Pestana.HABITOS) return@Column SeccionHabitos(habitos, deHabitos!!, web, Modifier.weight(1f))
        Linea()
        Box(Modifier.weight(1f)) {
            Tirable({
                coroutineScope {
                    if (deHabitos != null) launch { habitos.pantalla.refresca() }
                    agenda.hoy.refresca()
                    if (pestana == Pestana.MES) agenda.meses["$mes"].refresca()
                }
            }) {
                // Tumbado casi todo queda a la altura del «+»: va a su lado, y no encima.
                LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(start = Medida.s3, end = Medida.s3 + if (conMas && bajo) AL_LADO_DEL_MAS else 0.dp)) {
                    item("alto") { if (conApuntar && !anterior) apunta(Modifier) else Spacer(Modifier.height(1.dp)) }
                    // Cada mes es de cuando se pidió.
                    val vista = meses?.takeIf { it.de != null } ?: e
                    if (vista.fallo != null && e.de != null) item("vieja") { NotaVieja(vista, reloj, Modifier.padding(top = Medida.s3)) }
                    items(noes, { "no ${it.clave}" }, { "no" }) { NoAgenda(it, hoy, manos, Modifier.seMueve(this)) }
                    if (e.de == null) {
                        // Aún no ha llegado nada, pero lo apuntado se ve.
                        sinTitulo(tareas, "Por mandar", hoy, manos)
                        v?.dias.orEmpty().forEach { d ->
                            val dia = LocalDate.parse(d.dia)
                            item("dia ${d.dia}", "dia") { CabeceraDia(dia, hoy, Modifier) }
                            delDia(agendaDe(dia, d, emptyList()), ahora, manos)
                        }
                        when {
                            anterior -> item("anterior") { ServidorAnterior("agenda", web) }
                            e.fallo != null && !e.cargando -> item("mal") {
                                Vacio("La agenda no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { manos.haz { agenda.hoy.refresca() } }
                            }
                            else -> item("espera") { Esperando() }
                        }
                    } else when (pestana) {
                        Pestana.HOY, Pestana.HABITOS -> hoy(v!!, tareas, ahora, manos) { if (deHabitos != null) habitosDeHoy(deHabitos, noDeHabitos.size, hoy, manosHabitos) { ve(Pestana.HABITOS) } }
                        Pestana.TAREAS -> tareas(tareas, v!!.mas, ahora, manos)
                        Pestana.MES -> {
                            val dias = agendaMes(mes, meses?.valor, v, tareas)
                            item("mes") {
                                MesDeAgenda(mes, dias, elegido, hoy, { elegido = it }) {
                                    mes = it
                                    elegido = if (it == YearMonth.from(hoy)) hoy else it.atDay(1)
                                }
                            }
                            if (meses?.fallo != null && meses.de == null && !meses.cargando) item("sin mes") {
                                Nota("${meses.fallo!!.texto.substringBefore(". ").trimEnd('.')}. De este mes solo se ve lo que ya estaba en el móvil.", Modifier.padding(top = Medida.s3))
                            }
                            val d = dias.find { it.dia == elegido }
                            if (d != null) {
                                item("dia") { CabeceraDia(d.dia, hoy, Modifier) }
                                val sinSaber = meses?.de == null && v!!.dias.none { it.dia == "$elegido" }
                                if (d.vacio && !(sinSaber && meses?.fallo != null)) item("nada") { Text(if (sinSaber) "Cargando…" else "Nada apuntado.", Modifier.padding(vertical = Medida.s3), style = Estilo.texto, color = color.muted) }
                                delDia(d, ahora, manos)
                            }
                        }
                    }
                    item("pie") { Spacer(Modifier.height(if (conMas) DEBAJO_DEL_MAS else Medida.s4)) }
                }
            }
            if (conMas && !apuntando) anadir(Modifier.align(Alignment.BottomEnd).alPie().padding(Medida.s3)) { que, toca -> Flotante(que, toca = toca) }
        }
        // Encima de la lista tapaba el «⋯» de la última fila.
        if (conEvento && !conMas && !apuntando) anadir(Modifier) { que, toca -> BotonAlPie(que, onClick = toca) }
    }

    cambiando?.let { texto ->
        key(texto) {
            val t = remember { agendaTarea(texto) }
            HojaTareaAgenda(
                "Cambiar", t.escrito(), hoy, { cambiando = null },
                guarda = { x -> if (x != t.escrito().copy(notas = t.notas.orEmpty())) manos.haz { agenda.cambia(t, x) } },
                quita = { manos.quita(t) }, t.lugar, t.notas.takeIf { t.cortadas }, sigueEnLaWeb = { web.abre(ruta = t.ruta) },
            )
        }
    }
    viendo?.let { texto ->
        key(texto) {
            val s = remember { agendaSuceso(texto) }
            FichaAgenda(s, web, { viendo = null }, { cambiandoEvento = texto }) { manos.quitaEvento(s) }
        }
    }
    cambiandoEvento?.let { texto ->
        key(texto) {
            val s = remember { agendaSuceso(texto) }
            val x = remember { s.escrito().let { if (s.cortadas) it.copy(notas = null) else it } }
            HojaEventoAgenda(
                "Cambiar", x, hoy, { cambiandoEvento = null }, { y -> if (y.copy(notas = y.notas?.ifEmpty { null }) != x) manos.cambiaEvento(s, y, hoy) },
                // Uno que no ha salido puede ir a un servidor que no sepa lo demás.
                entero = !esProvisional(s.id), s.notas.takeIf { s.cortadas }, sigueEnLaWeb = { web.abre(ruta = s.ruta) },
            )
        }
    }
    if (nuevaTarea) HojaTareaAgenda("Tarea nueva", AgendaEscrito("", deSerie), hoy, { nuevaTarea = false }, { x -> manos.apunta(x, hoy, seVe = x.dia == deSerie) })
    // Igual que abajo: sin los hábitos leídos del disco, la hoja se cerraría sola.
    hojaHabito?.takeIf { it == NUEVO_HABITO || deHabitos?.valor != null }?.let { h ->
        HojasHabitos(h, { hojaHabito = it }, deHabitos?.valor ?: HabitosPantalla(), noDeHabitos, hoy, hoy, manosHabitos) { voz.di("Hábito creado: ${it.nombre}", "Ver", { ve(Pestana.HABITOS) }) }
    }
    nuevo?.let { (dia, hora) ->
        val escrito = remember { "${texto.text}" }
        HojaEventoAgenda("Evento nuevo", AgendaEscrito(escrito, dia, hora), hoy, { nuevo = null }, { x ->
            texto.clearText()
            manos.creaEvento(x, hoy)
        })
    }
    // Si Android cerró la app, hasta leer lo guardado no se sabe cuál es: cerrarla ahora perdería lo escrito.
    corrigiendo?.takeIf { v != null || !e.cargando }?.let { clave ->
        key(clave) {
            val no = remember { noes.find { it.clave == clave } }
            val cierra = { corrigiendo = null }
            when {
                no == null -> LaunchedEffect(Unit) { cierra() }
                no.op == "event.create" -> HojaEventoAgenda("Corregir", no.escrito, hoy, cierra, { x -> manos.haz { agenda.corrige(no, x) } })
                no.esEvento -> HojaEventoAgenda("Crearlo otra vez", no.escrito, hoy, cierra, { x -> manos.haz { agenda.recrea(no, x) } }, entero = true)
                no.clase == AgendaNo.Clase.BORRADA -> HojaTareaAgenda("Crearla otra vez", no.escrito, hoy, cierra, { x -> manos.haz { agenda.recrea(no, x) } })
                else -> HojaTareaAgenda("Corregir", no.escrito, hoy, cierra, { x -> manos.haz { agenda.corrige(no, x) } })
            }
        }
    }
}

/** Las hechas que ya no se enseñan. Lo recién hecho se queda un momento, tachado: otro toque la reabre. */
@Composable
private fun seVan(v: AgendaHoy?): Set<String> {
    val hechas = remember(v) { v?.tareas.orEmpty().filter { it.hecha }.mapTo(HashSet<String>()) { it.id } }
    var idas by remember(v == null) { mutableStateOf<Set<String>>(hechas) }
    LaunchedEffect(hechas) {
        if (idas == hechas) return@LaunchedEffect
        delay(SE_QUEDA)
        idas = hechas
    }
    LifecycleEventEffect(Lifecycle.Event.ON_START) { idas = hechas }
    return idas
}

@Composable
private fun Pestanas(esta: Pestana, conHabitos: Boolean, pendientes: Int, ve: (Pestana) -> Unit) =
    FlowRow(Modifier.fillMaxWidth().padding(horizontal = Medida.s3).selectableGroup(), Arrangement.spacedBy(22.dp)) { // con la letra muy grande, en dos líneas
        Pestana.entries.filter { it != Pestana.HABITOS || conHabitos }.forEach { p ->
            val cuantas = pendientes.takeIf { p == Pestana.TAREAS && it > 0 }
            Solapa(listOfNotNull(p.nombre, cuantas).joinToString(" "), p == esta, cuantas?.let { "${p.nombre}, $it pendientes" }) { ve(p) }
        }
    }

/** El gesto de Agenda. Con los hábitos dentro se elige qué es; sin ellos, un evento. [sangra]: el botón de abajo ocupa de lado a lado, y su menú no. */
@Composable
private fun Anadir(conHabitos: Boolean, modifier: Modifier, sangra: Dp, evento: () -> Unit, tarea: () -> Unit, habito: () -> Unit, boton: @Composable (String, () -> Unit) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    Box(modifier) {
        boton(if (conHabitos) "Añadir" else "Apuntar evento") { if (conHabitos) menu = true else evento() }
        DropdownMenu(menu, { menu = false }, offset = DpOffset(sangra, 0.dp), shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
            val cierra = { menu = false }
            Opcion("Evento", "Pasa un día o a una hora", cierra, evento)
            Opcion("Tarea", "Se hace una vez", cierra, tarea)
            Opcion("Hábito", "Se repite, y lo marcas cada vez. Un horario fijo, como el trabajo, es una rutina: se pone en la web", cierra, habito)
        }
    }
}

/** Una de un menú. [pie]: qué es, si su nombre no basta. */
@Composable
private fun Opcion(nombre: String, pie: String?, cierra: () -> Unit, haz: () -> Unit) = DropdownMenuItem(
    text = {
        Column(Modifier.padding(vertical = 6.dp)) {
            Text(nombre, style = Estilo.fila, color = color.ink)
            if (pie != null) Text(pie, style = Estilo.menor, color = color.muted)
        }
    },
    onClick = {
        cierra()
        haz()
    },
)

/** Una línea y listo. El día sale de la pestaña en la que se está, y se cambia ahí mismo. */
@Composable
private fun DondeSeApunta(
    texto: TextFieldState, hoy: LocalDate, deSerie: LocalDate?, cuando: Pair<LocalDate?, LocalTime?>, elige: (LocalDate?, LocalTime?) -> Unit,
    apuntando: (Boolean) -> Unit, modifier: Modifier,
    anade: (AgendaEscrito, Boolean) -> Unit, evento: (LocalDate, LocalTime?) -> Unit,
) {
    val foco = remember { FocusRequester() }
    var dentro by remember { mutableStateOf(false) }
    val (dia, hora) = cuando
    fun va() {
        if (texto.text.isBlank()) return
        anade(AgendaEscrito("${texto.text}".trim().lines().joinToString(" "), dia, hora), dia == deSerie)
        texto.clearText()
        elige(deSerie, null)
    }
    val seVe = dentro || texto.text.isNotEmpty()
    LaunchedEffect(seVe) { apuntando(seVe) }
    Column(modifier.padding(vertical = Medida.s1).onFocusChanged { dentro = it.hasFocus }) {
        CajaConMas(texto, foco, "Apunta una tarea", "Añadir la tarea", nombre = "Tarea nueva") { va() }
        AnimatedVisibility(seVe, enter = expandVertically(corto()), exit = shrinkVertically(corto(120))) {
            Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(top = if (letraGrande) 6.dp else 0.dp), Arrangement.spacedBy(7.dp)) {
                EligeCuandoAgenda(dia, hora, hoy, elige = elige)
                Pildora("Es un evento…", null) {
                    evento(dia ?: hoy, hora)
                    // Ya son del evento: que no se queden para la próxima tarea.
                    elige(deSerie, null)
                }
            }
        }
    }
}

// ---- Hoy ----

/** [deHabitos]: los suyos, detrás de lo que hay hoy. */
private fun LazyListScope.hoy(v: AgendaHoy, tareas: List<AgendaTarea>, ahora: LocalDateTime, manos: ManosAgenda, deHabitos: LazyListScope.() -> Unit) {
    val hoy = ahora.toLocalDate()
    val (vencidas, resto) = tareas.partition { it.vencida(ahora) }
    val dias = agendaDias(v, hoy, resto)
    item("viene") { LoQueViene(dias, v.dias.any { it.dia == "$hoy" }, ahora, manos) }
    if (vencidas.isNotEmpty()) {
        item("vencidas") { Vencidas(vencidas, Modifier.seMueve(this)) }
        items(vencidas, { "v ${it.id}" }, { "tarea" }) { FilaTareaAgenda(it, null, hoy, manos, Modifier.seMueve(this), EnColumna(vencioAgenda(it, hoy), dicha = eraParaAgenda(it, hoy), mal = !it.hecha)) }
    }
    // Con su propio encabezado: debajo de «2 vencidas» parecían vencidas todas.
    if (!dias[0].vacio) item("hoy") { Cabecera("Hoy", Modifier.seMueve(this)) }
    delDia(dias[0], ahora, manos)
    deHabitos()
    if (v.envios.isNotEmpty()) {
        item("envios") { Cabecera("En camino", Modifier.seMueve(this)) }
        items(v.envios.size, { "envio $it" }, { "envio" }) { FilaEnvio(v.envios[it], hoy, manos.web) }
    }
    tramosAgenda(dias.drop(1)).forEach { t ->
        when (t) {
            is TramoAgenda.Dia -> {
                item("dia ${t.dia.dia}", "dia") { CabeceraDia(t.dia.dia, hoy, Modifier.seMueve(this)) }
                delDia(t.dia, ahora, manos)
            }
            is TramoAgenda.Libres -> item("dia ${t.de}", "libres") {
                Text(libresAgenda(t), Modifier.seMueve(this).padding(top = 22.dp), style = Estilo.cuerpo, color = color.muted)
            }
        }
    }
    val ultimo = dias.last().dia
    if (ultimo < hoy.plusDays(AGENDA_DIAS - 1)) item("hasta") {
        Text(
            if (ultimo == hoy) "Lo demás no está en el móvil: llegará al volver la conexión." else "Lo guardado en el móvil llega hasta ${diaAgenda(ultimo, hoy)}.",
            Modifier.padding(top = Medida.s4), style = Estilo.menor, color = color.muted,
        )
    }
}

@Composable
private fun Vencidas(cuales: List<AgendaTarea>, modifier: Modifier) =
    Cabecera(vencidasAgenda(cuales.count { !it.hecha }), modifier, tinta = color.danger)

/** Lo que manda en la pantalla: qué es lo siguiente, y cuánto falta. [llegaAHoy]: lo guardado no es tan viejo que no se sepa. */
@Composable
private fun LoQueViene(dias: List<AgendaUnDia>, llegaAHoy: Boolean, ahora: LocalDateTime, manos: ManosAgenda) {
    val x = agendaAhora(dias, ahora)
    val hoy = ahora.toLocalDate()
    val pasa = x.pasa
    val viene = x.viene
    val esHoy = x.dia == hoy
    val suceso = pasa ?: (viene as? AgendaFila.Suceso)?.suceso?.takeIf { esHoy }
    Column(
        Modifier.fillMaxWidth().then(if (suceso != null) Modifier.clip(RoundedCornerShape(Medida.r)).clickable(onClickLabel = "Ver") { manos.mira(suceso) } else Modifier)
            .padding(top = Medida.s3, bottom = Medida.s1).semantics(mergeDescendants = true) { heading() },
        Arrangement.spacedBy(Medida.s1),
    ) {
        Text(diaLargo(hoy), style = Estilo.cuerpo, color = color.ink2)
        val luego = if (viene != null) "${viene.titulo}, ${vieneAgenda(viene, x.dia!!, ahora).replaceFirstChar { it.lowercase() }}" else null
        when {
            pasa != null -> {
                Manda(pasa.titulo, lineas = LINEAS_MANDA)
                Text(puntosPegados(listOfNotNull(pasaAgenda(pasa, hoy), pasa.lugar).joinToString(" · ")), style = Estilo.texto, color = color.ink2)
                if (luego != null) Text("Después: $luego", style = Estilo.cuerpo, color = color.muted)
            }
            viene != null && esHoy -> {
                Manda(viene.titulo, lineas = LINEAS_MANDA)
                Text(puntosPegados(listOfNotNull(vieneAgenda(viene, hoy, ahora), suceso?.lugar).joinToString(" · ")), style = Estilo.texto, color = color.ink2)
            }
            !llegaAHoy -> {
                Manda("Lo de hoy aún no ha llegado")
                Text("Lo guardado en el móvil es de antes. Las tareas sí están.", style = Estilo.texto, color = color.ink2)
            }
            else -> {
                Manda(if (dias[0].filas.any { it.hora != null }) "Hoy no queda nada con hora" else "Hoy, sin horarios")
                Text(luego?.let { "Lo próximo: $it" } ?: "Y nada con hora en los próximos días.", style = Estilo.texto, color = color.ink2)
            }
        }
    }
}

/** Como en un dietario: el número, grande, y el día de la semana al lado. */
@Composable
private fun CabeceraDia(dia: LocalDate, hoy: LocalDate, modifier: Modifier) {
    Column(modifier.padding(top = 22.dp).clearAndSetSemantics { contentDescription = diaLargo(dia); heading() }) {
        Row(Modifier.fillMaxWidth().padding(bottom = 2.dp), Arrangement.spacedBy(10.dp)) {
            Text("${dia.dayOfMonth}", Modifier.alignByBaseline(), style = Estilo.portada, color = if (dia == hoy) aspecto.accent else color.ink)
            Text(semanaAgenda(dia), Modifier.alignByBaseline(), style = Estilo.fila, color = color.ink2)
            val cerca = when (dia) {
                hoy -> "hoy"
                hoy.plusDays(1) -> "mañana"
                else -> mesAgenda(YearMonth.from(dia), hoy).lowercase().takeIf { dia.month != hoy.month && !letraGrande }
            }
            if (cerca != null) Text(cerca, Modifier.alignByBaseline(), style = Estilo.menor, color = color.muted)
        }
        Linea(tinta = color.rule)
    }
}

private fun LazyListScope.delDia(d: AgendaUnDia, ahora: LocalDateTime, manos: ManosAgenda) {
    items(d.cumples.size, { "${d.dia} c $it" }, { "cumple" }) { FilaCumple(d.cumples[it]) }
    // La raya de «ahora», entre lo que ya ha empezado y lo que no.
    val corte = if (d.dia == ahora.toLocalDate()) d.filas.indexOfFirst { f -> f.hora.let { it != null && it > ahora.toLocalTime().toString() } }.let { if (it < 0) d.filas.size else it } else -1
    val raya = corte >= 0 && d.filas.any { it.hora != null }
    fun filas(cuales: List<AgendaFila>) = items(cuales, { it.clave }, { if (it is AgendaFila.Tarea) "tarea" else "suceso" }) { f ->
        when (f) {
            is AgendaFila.Suceso -> FilaSuceso(f, ahora, manos, Modifier.seMueve(this))
            is AgendaFila.Tarea -> FilaTareaAgenda(f.tarea, null, ahora.toLocalDate(), manos, Modifier.seMueve(this), EnColumna(f.hora?.let(::horaAgenda).orEmpty()))
        }
    }
    if (!raya) return filas(d.filas)
    filas(d.filas.take(corte))
    item("ahora") { Raya(ahora) }
    filas(d.filas.drop(corte))
}

@Composable
private fun Raya(ahora: LocalDateTime) {
    val h = horaAgenda(ahora.toLocalTime().toString().take(5))
    Row(Modifier.fillMaxWidth().padding(vertical = 2.dp).clearAndSetSemantics { contentDescription = "Ahora, $h" }, Arrangement.spacedBy(10.dp), Alignment.CenterVertically) {
        Text(h, Modifier.widthIn(min = anchoHora), softWrap = false, style = Estilo.cifra.copy(fontWeight = FontWeight.Bold), color = aspecto.accent)
        Linea(Modifier.weight(1f), aspecto.accent, 2.dp)
    }
}

/** La columna de las horas: caben cinco cifras, con la letra que sea. */
private val anchoHora @Composable get() = with(LocalDensity.current) { max(56.dp, 42.sp.toDp()) }

/** Lo que va en la columna: cuándo empieza y, debajo, cuándo acaba. [dicha]: para TalkBack, si así no se entiende. */
private class EnColumna(val hora: String, val hasta: String? = null, val dicha: String? = null, val mal: Boolean = false)

/** Una línea del día: su hora a la izquierda o, con la letra muy grande, encima. */
@Composable
private fun EnSuHora(x: EnColumna, apagada: Boolean, dentro: @Composable () -> Unit) {
    val tinta = if (x.mal) color.danger else if (apagada) color.muted else color.ink2
    val dicha = Modifier.semantics { (x.dicha ?: x.hasta?.let { "De ${x.hora} a $it" })?.let { contentDescription = it } }
    if (letraGrande) Column {
        if (x.hora.isNotEmpty()) Text(listOfNotNull(x.hora, x.hasta).joinToString("–"), dicha.padding(top = 8.dp), style = Estilo.cifra, color = tinta)
        dentro()
    } else Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(10.dp), Alignment.CenterVertically) {
        Column(if (x.hora.isEmpty()) Modifier.width(anchoHora) else Modifier.width(anchoHora).clearAndSetSemantics { contentDescription = x.dicha ?: x.hasta?.let { "De ${x.hora} a $it" } ?: x.hora }) {
            Text(x.hora, style = Estilo.cifra, color = tinta)
            if (x.hasta != null) Text(x.hasta, style = Estilo.cifra, color = color.muted)
        }
        Box(Modifier.weight(1f)) { dentro() }
    }
}

@Composable
private fun FilaSuceso(f: AgendaFila.Suceso, ahora: LocalDateTime, manos: ManosAgenda, modifier: Modifier) {
    val s = f.suceso
    val apagado = s.rutina || f.paso(ahora)
    Box(modifier.clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = "Ver") { manos.mira(s) }) {
        EnSuHora(EnColumna(f.hora?.let(::horaAgenda).orEmpty(), f.hasta?.takeIf { f.hora != null && !s.rutina }?.let(::horaAgenda)), apagado) {
            Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min).heightIn(min = Medida.tap).padding(vertical = 6.dp), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
                Box(Modifier.width(4.dp).fillMaxHeight().background(if (apagado) color.rule else aspecto.accent, CircleShape))
                val pie = pieAgenda(f)
                if (s.rutina) Text(listOf(s.titulo, pie.replaceFirstChar { it.lowercase() }).joinToString(" ").trim(), Modifier.weight(1f), style = Estilo.cuerpo, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis)
                else Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
                    Text(s.titulo, style = tituloAgenda, color = if (apagado) color.muted else color.ink, maxLines = 3, overflow = TextOverflow.Ellipsis)
                    if (pie.isNotEmpty()) Text(pie, style = Estilo.menor, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}

private val tituloAgenda = Estilo.fila.copy(fontWeight = FontWeight.Medium)

@Composable
private fun FilaCumple(c: AgendaCumple) = EnSuHora(EnColumna(""), true) {
    Row(Modifier.fillMaxWidth().heightIn(min = 40.dp).padding(vertical = 6.dp), Arrangement.spacedBy(11.dp)) {
        Punto(aspecto.accent, 7.dp, tituloAgenda)
        Text(cumpleAgenda(c), Modifier.weight(1f), style = tituloAgenda, color = color.ink)
    }
}

@Composable
private fun FilaEnvio(e: AgendaEnvio, hoy: LocalDate, web: Web) {
    val enlace = e.enlace
    Row(
        Modifier.fillMaxWidth().then(if (enlace != null) Modifier.clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = "Ver el seguimiento") { web.fuera(enlace) } else Modifier)
            .heightIn(min = Medida.tap).padding(vertical = 6.dp),
        Arrangement.spacedBy(10.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
            Text(e.tienda ?: e.transportista ?: "Un paquete", style = tituloAgenda, color = color.ink)
            Text(envioAgenda(e, hoy), style = Estilo.menor, color = if (e.estado == "problem") color.danger else color.muted)
        }
        if (enlace != null) Icon(Iconos.sigue, null, Modifier.size(18.dp * crece), color.muted)
    }
}

// ---- Tareas ----

private fun LazyListScope.tareas(tareas: List<AgendaTarea>, mas: Int, ahora: LocalDateTime, manos: ManosAgenda) {
    val hoy = ahora.toLocalDate()
    if (tareas.isEmpty()) item("ninguna") {
        Vacio("Nada pendiente")
    }
    val (vencidas, resto) = tareas.partition { it.vencida(ahora) }
    if (vencidas.isNotEmpty()) {
        item("vencidas") { Vencidas(vencidas, Modifier.seMueve(this)) }
        items(vencidas, { it.id }, { "tarea" }) { FilaTareaAgenda(it, eraParaAgenda(it, hoy), hoy, manos, Modifier.seMueve(this)) }
    }
    val (conFecha, sinFecha) = resto.partition { it.dia != null }
    sinTitulo(conFecha, "Con fecha", hoy, manos)
    sinTitulo(sinFecha, "Sin fecha", hoy, manos)
    if (mas > 0) item("mas") {
        Boton(if (mas == 1) "Hay 1 más en la web" else "Hay $mas más en la web", Modifier.padding(top = Medida.s4)) { manos.web.abre(ruta = "/agenda/tareas") }
    }
}

private fun LazyListScope.sinTitulo(tareas: List<AgendaTarea>, titulo: String, hoy: LocalDate, manos: ManosAgenda) {
    if (tareas.isEmpty()) return
    item("s $titulo") { Cabecera(titulo, Modifier.seMueve(this), tareas.count { !it.hecha }, "pendientes") }
    items(tareas, { it.id }, { "tarea" }) { FilaTareaAgenda(it, paraAgenda(it, hoy), hoy, manos, Modifier.seMueve(this)) }
}

/** Toda ella es la casilla, menos el botón del final; mantenerla abre lo mismo que él. [pie]: de cuándo es. */
@Composable
private fun FilaTareaAgenda(t: AgendaTarea, pie: String?, hoy: LocalDate, manos: ManosAgenda, modifier: Modifier, columna: EnColumna? = null) {
    var menu by remember { mutableStateOf(false) }
    var elige by rememberSaveable { mutableStateOf(false) }
    val hora = t.hora?.let(LocalTime::parse)
    val contexto = LocalContext.current
    val dePapeles = t.esDePapeles // ni se hace ni se cambia aquí: el toque lleva allí
    val fila = @Composable {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Row(
                Modifier.weight(1f).clip(RoundedCornerShape(Medida.rS))
                    .then(
                        if (dePapeles) Modifier.clickable(onClickLabel = "Ver en Papeles") { contexto.aPapeles() }
                        else Modifier.combinedClickable(role = Role.Checkbox, onLongClickLabel = "Más opciones", onLongClick = { menu = true }) { manos.marca(t) }
                            .semantics { toggleableState = ToggleableState(t.hecha) },
                    ).heightIn(min = 52.dp).padding(vertical = 6.dp),
                Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
            ) {
                val lleno by animateColorAsState(if (t.hecha) aspecto.accent else color.card, corto(120), label = "casilla")
                Box(Modifier.size(24.dp * crece).background(lleno, CircleShape).border(2.dp, if (t.hecha) aspecto.accent else color.field, CircleShape), Alignment.Center) {
                    if (t.hecha) Icon(Iconos.hecho, null, Modifier.size(17.dp * crece), aspecto.accentInk)
                }
                Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
                    Text(
                        t.titulo, style = tituloAgenda.copy(textDecoration = if (t.hecha) TextDecoration.LineThrough else null),
                        color = if (t.hecha) color.muted else color.ink, maxLines = 5, overflow = TextOverflow.Ellipsis,
                    )
                    val debajo = listOfNotNull(pie, t.lugar, t.notas?.lineSequence()?.firstOrNull { it.isNotBlank() })
                    if (debajo.isNotEmpty()) Text(debajo.joinToString(" · "), style = Estilo.menor, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
            }
            if (!dePapeles) Box {
                BotonIcono(Iconos.puntos, "Posponer o cambiar ${t.titulo}", tinta = color.muted) { menu = true }
                DropdownMenu(menu, { menu = false }, shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
                    @Composable
                    fun opcion(nombre: String, pie: String? = null, haz: () -> Unit) = Opcion(nombre, pie, { menu = false }, haz)
                    // A hoy, con una hora que ya ha pasado, seguiría vencida.
                    if (t.dia != "$hoy") opcion("Hoy") { manos.mueve(t, hoy, hora?.takeIf { it > LocalTime.now(AGENDA_ZONA) }, hoy) }
                    if (t.dia != "${hoy.plusDays(1)}") opcion("Mañana") { manos.mueve(t, hoy.plusDays(1), hora, hoy) }
                    opcion("La semana que viene", diaAgenda(semanaQueViene(hoy), hoy).mayuscula()) { manos.mueve(t, semanaQueViene(hoy), hora, hoy) }
                    opcion("Elegir día…") { elige = true }
                    opcion("Cambiar…") { manos.abre(t) }
                }
            }
        }
    }
    Box(modifier) { if (columna != null) EnSuHora(columna, t.hecha, fila) else fila() }
    if (elige) Calendario(t.dia?.let(LocalDate::parse)?.takeIf { it > hoy } ?: hoy, { elige = false }) { manos.mueve(t, it, hora, hoy) }
}

// ---- Lo que no ha podido ser ----

@Composable
private fun NoAgenda(no: AgendaNo, hoy: LocalDate, manos: ManosAgenda, modifier: Modifier) = Column(modifier.fillMaxWidth().padding(top = Medida.s3), Arrangement.spacedBy(3.dp)) {
    val que = when (no.op) {
        "task.done" -> "Marcar"
        "task.move" -> "Posponer"
        "task.update", "event.update" -> "Cambiar"
        "task.delete", "event.delete" -> "Borrar"
        else -> "Crear"
    }
    Text("$que «${no.titulo}»", style = tituloAgenda, color = color.ink)
    Text(motivoAgenda(no, hoy), style = Estilo.menor, color = color.danger)
    Botones {
        when (no.clase) {
            AgendaNo.Clase.FALLO -> Boton("Otra vez") { manos.reintenta(no) }
            AgendaNo.Clase.ALTA -> Boton("Corregir") { manos.corrige(no) }
            AgendaNo.Clase.CHOCA -> Boton(if (no.op == "task.delete") "Borrarla igual" else if (no.op == "event.delete") "Borrarlo igual" else "Poner lo mío") { manos.laMia(no) }
            AgendaNo.Clase.BORRADA -> Boton(if (no.esEvento) "Crearlo otra vez" else "Crearla otra vez") { manos.corrige(no) }
            AgendaNo.Clase.A_LA_WEB -> Boton(if (no.esEvento) "Abrirlo en la web" else "Abrirla en la web") {
                val ruta = no.ruta
                if (ruta != null) manos.web.abre(ruta = ruta) else manos.web.abre(app = "agenda")
                manos.descarta(no)
            }
        }
        // Junto a «Borrarla igual», se entiende mejor lo que no se borra.
        Boton(if (no.clase != AgendaNo.Clase.CHOCA) "Descartar" else if (no.op == "task.delete") "Dejarla como está" else if (no.op == "event.delete") "Dejarlo como está" else "Dejar lo que hay") { manos.descarta(no) }
    }
    Linea(Modifier.padding(top = Medida.s2))
}
