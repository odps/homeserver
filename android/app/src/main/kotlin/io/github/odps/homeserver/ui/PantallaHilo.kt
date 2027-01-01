package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.Crossfade
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.Hyphens
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.Aplicacion
import io.github.odps.homeserver.Paso
import io.github.odps.homeserver.abre
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo
import io.github.odps.homeserver.nucleo.Boton
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.HILO_YA_EMPEZADO
import io.github.odps.homeserver.nucleo.Hilo
import io.github.odps.homeserver.nucleo.HiloDinero
import io.github.odps.homeserver.nucleo.HiloFicha
import io.github.odps.homeserver.nucleo.HiloAjustes
import io.github.odps.homeserver.nucleo.HiloHoy
import io.github.odps.homeserver.nucleo.HiloMadriguera
import io.github.odps.homeserver.nucleo.HiloManda
import io.github.odps.homeserver.nucleo.HiloMapa
import io.github.odps.homeserver.nucleo.HiloOpinion
import io.github.odps.homeserver.nucleo.HiloPaso
import io.github.odps.homeserver.nucleo.HiloPuerta
import io.github.odps.homeserver.nucleo.HiloRepaso
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Leer
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.en
import io.github.odps.homeserver.nucleo.estado
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.nucleo.faltan
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.firstOrNull
import kotlinx.coroutines.launch

private enum class VistaHilo(val nombre: String) { HOY("Hoy"), MAPA("Mapa"), PUERTAS("Puertas"), AJUSTES("Ajustes") }

private const val ES_PASO = "paso "
private const val ES_MADRIGUERA = "madriguera "

/** Lo que se hace. En el ámbito de la app: no depende de seguir en la pantalla. */
class ManosHilo(
    val hilo: Hilo, val web: Web, private val app: Aplicacion, private val voz: Voz, private val toque: HapticFeedback,
    /** El paso que se ha tocado para leerlo, y no para ver cómo va. */
    private val quiereLeer: (String?) -> Unit, private val va: (String) -> Unit, private val cambia: (String) -> Unit, val vuelve: () -> Unit, val aHoy: () -> Unit, val aPuertas: () -> Unit,
    val aAjustes: () -> Unit,
) {
    fun haz(que: suspend Hilo.() -> Unit) {
        app.ambito.launch { hilo.que() }
    }

    fun abrePaso(id: String) {
        quiereLeer(null)
        va(ES_PASO + id)
    }

    fun abreMadriguera(id: String) = va(ES_MADRIGUERA + id)

    /** Ponerse a leer. Que se ha empezado lo apunta [PasoHilo], con el texto ya delante. */
    fun lee(paso: String) {
        quiereLeer(paso)
        va(ES_PASO + paso)
    }

    fun opina(paso: String, opinion: HiloOpinion) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        haz { acaba(paso, opinion) }
    }

    fun porHoy(paso: String) {
        haz { acaba(paso) }
        aHoy()
        voz.di("Leída.")
    }

    /** Esta queda leída, y se va a la que toca. */
    fun sigue(f: HiloFicha) {
        val s = f.siguiente ?: return
        haz { sigue(f.paso.id, s) }
        quiereLeer(s.id.takeIf { f.seSigue })
        cambia(ES_PASO + s.id)
    }

    fun yaLoSabia(p: HiloPaso, siguiente: HiloPaso?) {
        haz { acaba(p.id, HiloOpinion.SABIDA) }
        if (siguiente == null) vuelve() else cambia(ES_PASO + siguiente.id)
        voz.di("Dada por leída.")
    }

    fun contesta(r: HiloRepaso, meAcordaba: Boolean) {
        haz { contesta(r.id, meAcordaba) }
        voz.di(if (meAcordaba) "Apuntado." else "Apuntado. Te lo vuelvo a preguntar en tres días.")
    }

    /** A dónde se va después lo mira la pantalla, en [Hilo.abierta]. */
    fun elige(puerta: String) = haz { abrePuerta(puerta) }

    fun otrasPuertas() = haz { otrasPuertas() }

    fun deja(m: HiloMadriguera) {
        if (m.provisional) aHoy() // no está en el mapa: su ficha se queda sin nada que enseñar
        siNoHaSalido(m, "Ahí se queda. Vuelve cuando quieras.") { deja(m.id) }
    }

    /** Una recién elegida sin red no se ha abierto: basta con no mandarla. Si no, [que]. */
    private fun siNoHaSalido(m: HiloMadriguera, dicho: String, que: suspend Hilo.() -> Unit) = haz {
        val quitada = noAbre(m.id)
        voz.di(if (quitada) "No se abre. Su puerta sigue donde estaba." else dicho)
        if (!quitada) que()
    }

    fun vuelveA(m: String) {
        haz { vuelve(m) }
        voz.di("Abierta otra vez.")
    }

    fun borra(m: HiloMadriguera) {
        aHoy()
        siNoHaSalido(m, "Borrada.") { borra(m.id) }
    }

    fun ponTope(suyos: HiloAjustes.Suyos, centimos: Long) {
        haz { ponTope(suyos, centimos) }
        voz.di(if (centimos == 0L) "Hecho. No se empieza nada más; si se está escribiendo algo, se acaba." else "Tope cambiado.")
    }

    fun aTalia() {
        app.chatTocado.value = true
    }
}

@Composable
fun PantallaHilo(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val hilo = nucleo.hilo
    val e = mira(hilo.hoy)
    val mapa = mira(hilo.mapa)
    AlVolverLaRed {
        hilo.hoy.refresca()
        hilo.mapa.refresca()
    }
    LaunchedEffect(e.de) { if (e.de != null) app.ambito.launch { hilo.prepara() } } // sigue aunque se cierre la pantalla: es para el metro
    val v = e.valor
    MiraSiYaEsta(v?.seEspera == true) {
        hilo.hoy.refresca()
        hilo.mapa.refresca()
    }

    var vista by rememberSaveable { mutableStateOf(VistaHilo.HOY) }
    /** Lo que se ha ido abriendo: «paso …» y «madriguera …». */
    var pila by rememberSaveable { mutableStateOf(emptyList<String>()) }
    var porLeer by rememberSaveable { mutableStateOf<String?>(null) }
    BackHandler(pila.isNotEmpty()) { pila = pila.dropLast(1) }

    val web = web(nucleo)
    val voz = LocalVoz.current
    val toque = LocalHapticFeedback.current
    val manos = remember(hilo, web, voz) {
        fun a(cual: VistaHilo): () -> Unit = {
            pila = emptyList()
            vista = cual
        }
        ManosHilo(
            hilo, web, app, voz, toque, { porLeer = it }, { if (pila.lastOrNull() != it) pila = pila + it }, { pila = pila.dropLast(1) + it }, { pila = pila.dropLast(1) },
            a(VistaHilo.HOY), a(VistaHilo.PUERTAS), a(VistaHilo.AJUSTES),
        )
    }

    rememberSaveable { hilo.recoge().let { true } } // al entrar, no al girar: la de otra vez ya no va a ningún sitio
    val abriendo by hilo.abriendo.collectAsStateWithLifecycle()
    val abierta by hilo.abierta.collectAsStateWithLifecycle()
    LaunchedEffect(abierta) {
        val a = abierta ?: return@LaunchedEffect
        hilo.recoge()
        // Sin escribir, a Hoy, que cuenta cómo va.
        a.paso?.let(manos::lee) ?: manos.aHoy()
    }

    // Con algo abierto no se ve lo que no ha querido el servidor.
    val rechazadas by hilo.rechazadas.collectAsStateWithLifecycle()
    var habia by remember { mutableIntStateOf(rechazadas.size) }
    LaunchedEffect(rechazadas.size) {
        if (rechazadas.size > habia && pila.isNotEmpty()) voz.di("Hay un cambio que no se ha podido guardar.", "Ver", manos.aHoy)
        habia = rechazadas.size
    }

    val sitios = rememberSaveableStateHolder()
    Crossfade(pila.lastOrNull(), animationSpec = corto(), label = "abierto") { abierto ->
        sitios.SaveableStateProvider(abierto ?: "raiz") {
            when {
                abierto == null -> Column(Modifier.fillMaxSize().imePadding()) {
                    val anterior = e.fallo == Fallo.ServidorAnterior && e.de == null
                    AltoApp("Hilo", comoVa(hilo, e.copy(fallo = null)).orEmpty(), vuelve, "Lo mismo, en grande") { web.abre(app = "hilo") }
                    val dentro = v != null && v.empezado
                    if (dentro) Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = Medida.s3).selectableGroup(), Arrangement.spacedBy(22.dp)) {
                        VistaHilo.entries.forEach {
                            val aLaVista = remember { BringIntoViewRequester() } // con la letra grande no caben las cuatro
                            LaunchedEffect(vista == it, LocalDensity.current) { if (vista == it) aLaVista.bringIntoView() }
                            Box(Modifier.bringIntoViewRequester(aLaVista)) { Solapa(it.nombre, vista == it) { vista = it } }
                        }
                    }
                    Linea()
                    val esta = if (dentro) vista else VistaHilo.HOY
                    // Cada solapa guarda por dónde iba.
                    rememberSaveableStateHolder().SaveableStateProvider(esta) {
                        Tirable({ hilo.hoy.refresca(); hilo.mapa.refresca() }, Modifier.weight(1f)) {
                            val lista = rememberLazyListState()
                            DiceLoNoQuerido(rechazadas.size, lista)
                            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                                item("alto") {
                                    Spacer(Modifier.height(1.dp))
                                    NotaVieja(e, ahora(), Modifier.padding(top = Medida.s3))
                                }
                                noQuisoHilo(rechazadas, hilo, manos)
                                when {
                                    anterior -> item("anterior") { ServidorAnterior("hilo", web) }
                                    v == null -> item("nada") {
                                        if (e.fallo == null || e.cargando) Esperando()
                                        else Vacio("Tu hilo no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { manos.haz { hoy.refresca() } }
                                    }
                                    !v.empezado -> bienvenidaHilo(manos)
                                    esta == VistaHilo.HOY -> hoyHilo(v, mapa.valor, abriendo, manos)
                                    esta == VistaHilo.MAPA -> mapaHilo(mapa, v, manos)
                                    esta == VistaHilo.PUERTAS -> puertasHilo(v, abriendo, manos)
                                    else -> ajustesHilo(v, manos)
                                }
                                item("pie") { Spacer(Modifier.height(Medida.s4)) }
                            }
                        }
                    }
                }
                abierto.startsWith(ES_PASO) -> abierto.removePrefix(ES_PASO).let { PasoHilo(it, porLeer == it, v, mapa.valor, abriendo, manos) }
                else -> UnaMadrigueraHilo(abierto.removePrefix(ES_MADRIGUERA), v, mapa, manos)
            }
        }
    }
}

/** El servidor no avisa a la pantalla de que ya está: se le pregunta, cada vez con menos prisa. */
@Composable
private fun MiraSiYaEsta(hay: Boolean, mira: suspend () -> Unit) {
    val quien = LocalLifecycleOwner.current
    LaunchedEffect(hay, quien) {
        if (hay) quien.repeatOnLifecycle(Lifecycle.State.STARTED) {
            var espera = 15_000L
            while (true) {
                delay(espera)
                espera = (espera * 2).coerceAtMost(120_000)
                mira()
            }
        }
    }
}

private fun LazyListScope.noQuisoHilo(suyas: List<Rechazada>, hilo: Hilo, manos: ManosHilo) {
    if (suyas.isEmpty()) return
    item("s no") { Cabecera("No se ha guardado", Modifier.seMueve(this)) }
    items(suyas, { it.clave }) { r ->
        val tope = hilo.choqueDe(r)
        val descarta = { manos.haz { descarta(r.clave) } }
        val insiste = { manos.haz { insiste(r) } }
        when {
            r.codigo == HILO_YA_EMPEZADO -> NoQuerida(nombreHilo(r), r.motivo, Modifier.seMueve(this)) { Botones { Boton("Vale", onClick = descarta) } }
            tope != null -> NoQuerida(nombreHilo(r), choqueTopeHilo(tope.first, tope.second), Modifier.seMueve(this)) {
                Botones {
                    Boton("Poner ${eurosGastos(tope.second, corto = true)}", onClick = insiste)
                    Boton("Dejar ${eurosGastos(tope.first, corto = true)}", onClick = descarta)
                }
            }
            else -> NoQuerida(nombreHilo(r), r.motivo, insiste, descarta, Modifier.seMueve(this))
        }
    }
}

// ---- Piezas ----

/** Una pregunta que se abre, con lo suyo debajo. */
@Composable
fun FilaHilo(texto: String, pie: String, abre: () -> Unit) = Column {
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = abre).heightIn(min = 56.dp).padding(vertical = 11.dp),
        Arrangement.spacedBy(3.dp, Alignment.CenterVertically),
    ) {
        Text(texto, style = Estilo.titular, color = color.ink)
        if (pie.isNotEmpty()) Text(pie, style = Estilo.menor, color = color.muted)
    }
    Linea()
}

/** Lo que se dice donde iría el botón, cuando no lo hay. */
@Composable
fun EsperaHilo(texto: String) = Column(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(Medida.s3)) {
    Linea(tinta = color.rule)
    Text(texto, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.texto, color = color.ink2)
}

/** Lo que ha dejado de escribirse por el dinero, y su salida. */
@Composable
fun ParadoHilo(texto: String, d: HiloDinero, manos: ManosHilo) {
    EsperaHilo(texto)
    if (sePuedeSubirHilo(d)) Boton("Cambiar el tope", Modifier.fillMaxWidth(), Clase.PRINCIPAL, onClick = manos.aAjustes)
}

@Composable
fun NotaTopeHilo(d: HiloDinero, manos: ManosHilo) = Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s1)) {
    Nota(topeHilo(d, manos.hilo.dia))
    if (sePuedeSubirHilo(d)) Boton("Cambiar el tope", onClick = manos.aAjustes)
}

/** El gesto y, debajo, lo que hay que saber antes de tocarlo. */
@Composable
fun GestoHilo(texto: String, dato: String, ocupado: Boolean = false, toca: () -> Unit) = Column(Modifier.padding(top = Medida.s1), Arrangement.spacedBy(Medida.s2)) {
    Boton(texto, Modifier.fillMaxWidth(), Clase.ACENTO, ocupado, toca)
    if (dato.isNotEmpty()) Text(dato, style = Estilo.menor, color = color.muted)
}

/** De dónde cuelga un paso. Se toca, para ver la madriguera. */
@Composable
fun TramoHilo(p: HiloPaso, m: HiloMadriguera, de: Int, manos: ManosHilo) = Column(
    Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Ver la madriguera") { manos.abreMadriguera(m.id) }.heightIn(min = Medida.tap),
    Arrangement.Center,
) {
    Text(if (de > 0) "Paso ${p.n} de $de" else "Paso ${p.n}", style = Estilo.menor, color = color.muted)
    Text(m.grande, style = Estilo.menor.copy(fontWeight = FontWeight.SemiBold), color = aspecto.accent)
}

@Composable
fun LeadHilo(texto: String) {
    if (texto.isNotEmpty()) Text(pegaHilo(texto), style = Estilo.lectura.copy(hyphens = Hyphens.Auto, localeList = ESPANOL), color = color.ink2)
}

/** La última que se leyó: para releer mientras se escribe la que toca. */
private fun ultimaLeida(v: HiloHoy, mapa: HiloMapa?): HiloPaso? {
    val m = v.lectura?.madriguera?.id
    return mapa?.filas.orEmpty().sortedBy { it.id != m }.firstNotNullOfOrNull { b -> b.pasos.lastOrNull { it.leido && it.titulo.isNotEmpty() } }
}

// ---- Hoy ----

private fun LazyListScope.hoyHilo(v: HiloHoy, mapa: HiloMapa?, abriendo: String?, manos: ManosHilo) {
    item("manda") {
        Column(Modifier.padding(top = if (bajo) Medida.s2 else Medida.s3), Arrangement.spacedBy(Medida.s2)) {
            LoDeHoy(v, mapa, abriendo, manos)
            val espera = v.manda in setOf(HiloManda.ESPERAR, HiloManda.FALLO, HiloManda.CAMINO, HiloManda.SIN_CAMINO)
            if (espera) ultimaLeida(v, mapa)?.let { u -> Boton("Mientras, relee «${pegaHilo(u.titulo)}»", Modifier.fillMaxWidth()) { manos.abrePaso(u.id) } }
        }
    }
    // Lo que ya está escrito o en marcha sigue, pero que se sepa que después no viene otra.
    if (v.dinero.alcanzado && !v.parado) item("tope") { NotaTopeHilo(v.dinero, manos) }
    if (v.manda == HiloManda.ELEGIR) items(v.puertas.filas, { it.id }) { UnaPuertaHilo(it, v, abriendo, manos, Modifier.seMueve(this)) }
    v.repaso?.let { r -> item("repaso ${r.id}") { RepasoHilo(r, manos, Modifier.seMueve(this)) } }
    val nuevas = if (v.lectura == null) v.preparando.drop(1) else v.preparando
    if (v.otras.isNotEmpty() || nuevas.isNotEmpty()) {
        item("s otras") { Cabecera("También tienes abierto") }
        items(nuevas, { it.id }) { m -> FilaHilo(m.pregunta, if (m.sinCamino) "El camino no ha salido" else if (!m.avanza(v.dinero)) "Parado por el tope" else "Se está trazando el camino") { manos.abreMadriguera(m.id) } }
        items(v.otras, { it.paso.id }) { s -> FilaHilo(s.paso.pregunta, otraHilo(s.paso, s.madriguera.grande)) { manos.abrePaso(s.paso.id) } }
    }
    if (v.manda != HiloManda.ELEGIR && v.manda != HiloManda.PUERTA && v.puertas.filas.isNotEmpty()) {
        item("s puertas") { Cabecera("O algo que no tenga nada que ver") }
        items(v.puertas.filas, { it.id }) { p -> FilaHilo(p.pregunta, if (p.lista) "Ya está escrita" else p.campo.mayuscula(), manos.aPuertas) }
    }
}

@Composable
private fun LoDeHoy(v: HiloHoy, mapa: HiloMapa?, abriendo: String?, manos: ManosHilo) {
    val hoy = manos.hilo.dia
    val d = v.dinero
    v.lectura?.let { (p, m) ->
        val pasos = mapa?.filas?.find { it.id == m.id }?.pasos.orEmpty()
        if (!bajo) HiloTumbado(pasos, semillaHilo(m.id), toca = p.id)
        TramoHilo(p, m, pasos.size, manos)
        Titular(p.pregunta, Modifier.semantics { heading() })
        LeadHilo(p.deQueVa)
    }
    when (v.manda) {
        HiloManda.LEER -> v.lectura!!.paso.let { p ->
            val espera = v.leida && v.dia == "$hoy" && !p.abierta
            GestoHilo(if (p.abierta) "Seguir leyendo" else "Leer", "${p.minutos} minutos" + if (espera) ". Hoy ya has leído: esta puede esperar" else "") { manos.lee(p.id) }
        }
        HiloManda.FALLO -> NoHaSalido(v.lectura!!.paso, d, manos)
        HiloManda.ESPERAR -> if (v.parado) ParadoHilo(topeHilo(d, hoy, enCola = true), d, manos) else EsperaHilo(vaHilo(v.lectura!!.paso))
        HiloManda.PEDIR -> if (v.parado) ParadoHilo(topeHilo(d, hoy), d, manos) else Pidela(v.lectura!!.paso, manos)
        HiloManda.CAMINO, HiloManda.SIN_CAMINO -> v.preparando.first().let { m ->
            Text("Una madriguera nueva", style = Estilo.menor, color = color.muted)
            Titular(m.pregunta, Modifier.semantics { heading() })
            LeadHilo(m.porque)
            CaminoHilo(m, d, manos)
        }
        HiloManda.PUERTA -> v.puertas.filas.first { it.lista }.let { p ->
            if (!bajo) CaboHilo(semillaHilo(p.id))
            Text("Una puerta: no hace falta saber nada", style = Estilo.menor, color = color.muted)
            Titular(p.pregunta, Modifier.semantics { heading() })
            LeadHilo(p.porque)
            GestoHilo("Leer", "De 5 a 7 minutos", abriendo != null) { manos.elige(p.id) }
        }
        HiloManda.ELEGIR -> {
            val una = v.puertas.filas.size == 1
            Titular(if (una) "Queda una puerta" else "Elige por dónde entrar", Modifier.semantics { heading() })
            Text(if (una) "Una pregunta que no exige saber nada." else "Preguntas que no exigen saber nada.", style = Estilo.texto, color = color.ink2)
        }
        HiloManda.BUSCANDO -> if (v.parado) {
            Titular("Este mes no se escribe más", Modifier.semantics { heading() })
            ParadoHilo(topeHilo(d, hoy), d, manos)
        } else BuscandoHilo()
        HiloManda.SIN_PUERTAS -> {
            Titular("No ha salido ninguna puerta", Modifier.semantics { heading() })
            Text("Se ha intentado tres veces. Puede ser cosa de un rato.", style = Estilo.texto, color = color.ink2)
            if (v.puertas.sePuedenPedir) GestoHilo("Probar otra vez", "") { manos.otrasPuertas() }
        }
        HiloManda.NADA -> {
            val dejadas = mapa?.filas.orEmpty().filter { it.dejada }
            Titular(if (dejadas.isEmpty()) "No queda nada a medias" else "Ahora no tienes nada abierto", Modifier.semantics { heading() })
            val leido = if (v.leida && v.dia == "$hoy") "Lo de hoy ya está leído. " else ""
            Text(
                leido + when (dejadas.size) {
                    0 -> "Lo que has leído sigue en el mapa."
                    1 -> "Dejaste una madriguera, y sigue donde estaba."
                    else -> "Dejaste ${dejadas.size} madrigueras, y siguen donde estaban."
                },
                style = Estilo.texto, color = color.ink2,
            )
            dejadas.forEach { m -> FilaHilo(m.grande, "La dejaste aquí") { manos.abreMadriguera(m.id) } }
            if (v.puertas.sePuedenPedir) GestoHilo("Buscar tres puertas", "Es cosa de medio minuto") { manos.otrasPuertas() }
        }
    }
}

private fun vaHilo(p: HiloPaso) = "${if (p.seEscribe) "Se está escribiendo" else "Está en la cola para escribirse"}. Suele tardar unos 20 minutos. No hace falta que esperes aquí."

@Composable
private fun NoHaSalido(p: HiloPaso, d: HiloDinero, manos: ManosHilo) {
    val que = "No ha salido. Se ha intentado tres veces, y una lectura que no pasa las comprobaciones no se enseña."
    if (d.alcanzado) return ParadoHilo("$que ${sinProbarHilo(d, manos.hilo.dia)}", d, manos)
    EsperaHilo(que)
    GestoHilo("Probar otra vez", "") { manos.haz { pideEscribir(p.id) } }
}

@Composable
private fun Pidela(p: HiloPaso, manos: ManosHilo) = GestoHilo("Escribirla ahora", "Suele tardar unos 20 minutos") { manos.haz { pideEscribir(p.id) } }

/** Cómo va el camino de una recién elegida. */
@Composable
private fun CaminoHilo(m: HiloMadriguera, d: HiloDinero, manos: ManosHilo) {
    val que = "El camino no ha salido. Se ha intentado tres veces."
    val hoy = manos.hilo.dia
    when {
        m.sinCamino && !d.paraCamino -> ParadoHilo("$que ${sinProbarHilo(d, hoy)}", d, manos)
        m.sinCamino -> {
            EsperaHilo(que)
            GestoHilo("Probar otra vez", "") { manos.haz { vuelve(m.id) } }
        }
        !m.avanza(d) -> ParadoHilo(topeHilo(d, hoy), d, manos)
        else -> EsperaHilo(trazandoHilo(m, d))
    }
}

@Composable
private fun BuscandoHilo() {
    Titular("Se están buscando tres puertas", Modifier.semantics { heading() })
    Text("Tres preguntas de campos que no tienen nada que ver entre sí. Es cosa de medio minuto.", style = Estilo.texto, color = color.ink2)
    Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s4)) { for (i in 1L..3L) CaboHilo(i, hay = false) }
}

@Composable
private fun RepasoHilo(r: HiloRepaso, manos: ManosHilo, modifier: Modifier) {
    var abierto by rememberSaveable(r.id) { mutableStateOf(false) }
    Column(modifier) {
        Cabecera("¿Te acuerdas?", tinta = aspecto.accent)
        Text(r.pregunta, Modifier.padding(top = Medida.s2), style = Estilo.titular, color = color.ink)
        Plegable("Ver la respuesta", abierto) { abierto = !abierto }
        if (!abierto) return@Column
        LeadHilo(r.respuesta)
        Botones(Modifier.padding(top = Medida.s1)) {
            Boton("Me acordaba") { manos.contesta(r, true) }
            Boton("No me acordaba") { manos.contesta(r, false) }
            if (r.paso.isNotEmpty()) Boton("Volver a leerla") { manos.abrePaso(r.paso) }
        }
    }
}

// ---- El mapa ----

private fun LazyListScope.mapaHilo(e: Estado<HiloMapa>, v: HiloHoy, manos: ManosHilo) {
    val mapa = e.valor
    if (mapa == null) {
        item("espera") {
            if (e.fallo == null || e.cargando) Esperando()
            else Vacio("El mapa no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { manos.haz { this.mapa.refresca() } }
        }
        return
    }
    // Las recién elegidas aún no tienen camino que dibujar.
    val abiertas = mapa.filas.filter { it.abierta }
    val dejadas = mapa.filas.filter { it.dejada }
    val enteras = mapa.filas.filter { it.entera }
    if (abiertas.isEmpty() && dejadas.isEmpty() && enteras.isEmpty()) {
        item("vacio") {
            Column(Modifier.padding(top = aire), Arrangement.spacedBy(Medida.s2)) {
                CaboHilo(1, hay = false)
                Vacio("Aquí se irá dibujando lo que leas", boton = "Ver las puertas", onClick = manos.aPuertas)
            }
        }
        return
    }
    item("manda") {
        Manda(
            if (mapa.ideas > 1) "${mapa.ideas} ideas que no traías" else if (mapa.filas.size == 1) "Tu primer hilo" else "Tus hilos",
            Modifier.padding(top = aire).semantics { heading() },
        )
    }
    items(abiertas, { it.id }) { m ->
        Column(Modifier.seMueve(this).padding(top = Medida.s4)) {
            PreguntaGrande(m, manos)
            if (m.pasos.isNotEmpty()) HiloDePie(m, v.dinero.alcanzado, { manos.abrePaso(it.id) }, Modifier.padding(top = Medida.s2))
            else Text(if (m.sinCamino) "El camino no ha salido." else if (!m.avanza(v.dinero)) "El camino está parado por el tope." else "Se está trazando el camino.", style = Estilo.texto, color = color.ink2)
        }
    }
    tumbadas("Las dejaste aquí", dejadas, manos)
    tumbadas("Enteras", enteras, manos)
    if (mapa.hayMas) item("mas") { Boton("Ver las anteriores", Modifier.fillMaxWidth().padding(top = Medida.s3), ocupado = e.cargando) { manos.haz { mas() } } }
}

@Composable
private fun PreguntaGrande(m: HiloMadriguera, manos: ManosHilo) = Row(
    Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Ver la madriguera") { manos.abreMadriguera(m.id) }.heightIn(min = Medida.tap).padding(vertical = 6.dp),
    Arrangement.spacedBy(Medida.s2), Alignment.CenterVertically,
) {
    Titular(m.grande.ifEmpty { m.pregunta }, Modifier.weight(1f).semantics { heading() }, Estilo.titular.copy(fontSize = 20.sp))
    Icon(Iconos.sigue, null, Modifier.size(20.dp * crece), color.muted)
}

private fun LazyListScope.tumbadas(titulo: String, filas: List<HiloMadriguera>, manos: ManosHilo) {
    if (filas.isEmpty()) return
    item("s $titulo") { Cabecera(titulo, Modifier.padding(bottom = Medida.s1)) }
    items(filas, { it.id }) { m ->
        Column(
            Modifier.seMueve(this).fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button) { manos.abreMadriguera(m.id) }.padding(vertical = Medida.s2),
            Arrangement.spacedBy(Medida.s1),
        ) {
            Text(m.grande.ifEmpty { m.pregunta }, style = Estilo.titular, color = color.ink)
            if (m.pasos.isEmpty()) Text("Aún no tenía camino.", style = Estilo.menor, color = color.muted)
            else HiloTumbado(m.pasos, semillaHilo(m.id), dejada = m.dejada)
        }
    }
}

// ---- Una madriguera ----

@Composable
private fun UnaMadrigueraHilo(id: String, v: HiloHoy?, e: Estado<HiloMapa>, manos: ManosHilo) {
    // Elegida sin red, al contestar el servidor cambia de id.
    val suyo by produceState(id, v, e.valor) { value = manos.hilo.idDeAhora(id) }
    val m = e.valor?.filas?.find { it.id == suyo } ?: v?.preparando?.find { it.id == suyo }
    val mas = m == null && e.valor?.hayMas == true
    LaunchedEffect(mas) { if (mas) manos.haz { mas() } }
    Column(Modifier.fillMaxSize()) {
        AltoFicha("Madriguera", if (m?.entera == true) "Entera" else if (m?.dejada == true) "La dejaste aquí" else "", manos.vuelve)
        Linea()
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3).padding(bottom = Medida.s4), Arrangement.spacedBy(Medida.s2)) {
            if (m == null) {
                if (mas || e.cargando) Esperando()
                else if (e.fallo != null) Vacio("No se ha podido mirar", texto = e.fallo!!.texto, boton = "Probar otra vez") { manos.haz { mapa.refresca() } }
                else Vacio("Ya no está", boton = "Volver", onClick = manos.vuelve)
                return@Column
            }
            val d = v?.dinero ?: HiloDinero()
            Titular(m.grande.ifEmpty { m.pregunta }, Modifier.padding(top = if (bajo) Medida.s2 else Medida.s3).semantics { heading() })
            if (m.pasos.isEmpty()) {
                Text(m.pregunta, style = Estilo.titular, color = color.ink)
                if (!m.dejada) CaminoHilo(m, d, manos)
            } else {
                if (m.abierta && d.alcanzado && m.pasos.any { it.esperando || it.sinPedir }) NotaTopeHilo(d, manos)
                val sigue = m.siguiente?.takeIf { m.abierta && it.lista }
                if (sigue != null) GestoHilo(if (sigue.abierta) "Seguir leyendo" else "Leer el paso ${sigue.n}", "") { manos.lee(sigue.id) }
                HiloDePie(m, d.alcanzado, { manos.abrePaso(it.id) }, Modifier.padding(top = Medida.s2))
            }
            if (m.dejada) GestoHilo("Volver a ella", "") { manos.vuelveA(m.id) }
            if (m.abierta) Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s1)) {
                Boton("Dejarla aquí", Modifier.fillMaxWidth()) { manos.deja(m) }
                Text("No se escribe más de ella. Lo leído se queda, y puedes volver.", style = Estilo.menor, color = color.muted)
            }
            var quiere by rememberSaveable { mutableStateOf(false) }
            Plegable("¿No la quieres ni en el mapa?", quiere, Modifier.padding(top = Medida.s2)) { quiere = !quiere }
            if (quiere) {
                Text(
                    "Se van sus lecturas, sus repasos y lo que aprendiste en ella. Solo queda apuntado, cifrado, el tema del que salió, para no ofrecértelo otra vez. No se puede deshacer.",
                    style = Estilo.cuerpo, color = color.ink2,
                )
                Borrar("Borrar esta madriguera", si = "Sí, borrarla") { manos.borra(m) }
            }
        }
    }
}

// ---- Un paso ----

/** [leer]: se ha tocado para leerlo. En cuanto esté su texto, se entra en él. */
@Composable
private fun PasoHilo(id: String, leer: Boolean, v: HiloHoy?, mapa: HiloMapa?, abriendo: String?, manos: ManosHilo) {
    val hilo = manos.hilo
    val e = mira(remember(hilo, id) { hilo.fichas[id] })
    AlVolverLaRed { hilo.fichas[id].refresca() }
    val f = e.valor
    // Mientras se escribe: lo que dice Hoy es de ahora, y la ficha puede ser de antes.
    val deHoy = v?.abiertas?.find { it.paso.id == id }?.paso?.rev
    LaunchedEffect(deHoy) { if (f != null && deHoy != null && deHoy > f.paso.rev) hilo.fichas[id].refresca() }
    val pasos = f?.let { x -> mapa?.filas?.find { it.id == x.madriguera.id }?.pasos }.orEmpty()
    val l = f?.lectura
    if (f != null && l != null && (f.paso.abierta || f.paso.leido || leer && f.paso.lista)) {
        // Aquí y no al tocarla: así no se paga la siguiente de una que no se ha llegado a ver. Una vez: si el servidor no quiere, no se insiste.
        LaunchedEffect(id) { manos.haz { abre(id) } }
        return LecturaHilo(f, l, pasos, v, abriendo, manos)
    }
    // Lo que ya se escribía de una que se dejó: Hoy no la mira.
    MiraSiYaEsta(f != null && f.madriguera.dejada && f.paso.estado == "writing") { hilo.fichas[id].refresca() }
    Column(Modifier.fillMaxSize()) {
        AltoFicha("Hilo", comoVa(hilo, e).orEmpty(), manos.vuelve)
        Linea()
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3).padding(top = Medida.s3, bottom = Medida.s4), Arrangement.spacedBy(Medida.s2)) {
            if (f != null) return@Column PortadaHilo(f, pasos, v, mapa, manos)
            val fallo = e.fallo
            if (fallo == null || e.cargando) Esperando()
            else if (fallo == Fallo.NoEsta) Vacio("Ya no está", boton = "Volver", onClick = manos.vuelve)
            else Vacio(
                if (fallo == Fallo.SinRed) "Esta lectura aún no está en el móvil" else "No se ha podido abrir", texto = if (fallo == Fallo.SinRed) "No hay conexión." else fallo.texto,
                boton = "Probar otra vez",
            ) { manos.haz { fichas[id].refresca() } }
        }
    }
}

/** La portada de una que aún no se está leyendo, o por qué no la hay. */
@Composable
private fun PortadaHilo(f: HiloFicha, pasos: List<HiloPaso>, v: HiloHoy?, mapa: HiloMapa?, manos: ManosHilo) {
    val p = f.paso
    val m = f.madriguera
    val d = v?.dinero ?: HiloDinero()
    if (!bajo) HiloTumbado(pasos, semillaHilo(m.id), toca = p.id, dejada = m.dejada)
    TramoHilo(p, m, pasos.size, manos)
    Titular(p.pregunta, Modifier.semantics { heading() })
    LeadHilo(f.lectura?.entradilla ?: p.deQueVa)
    when {
        p.lista -> if (f.lectura != null) GestoHilo("Leer", "${p.minutos} minutos") { manos.lee(p.id) } else EsperaHilo("Ya está escrita, y aún no está en el móvil. En cuanto haya conexión, se baja.")
        p.leido -> {
            EsperaHilo("La diste por sabida antes de que se escribiera.")
            val s = f.siguiente
            if (s != null) Boton("Ir al paso ${s.n}", Modifier.fillMaxWidth()) { manos.abrePaso(s.id) } else Boton("Ver la madriguera", Modifier.fillMaxWidth()) { manos.abreMadriguera(m.id) }
        }
        p.cerrado -> {
            Cabecera("Antes, esto")
            f.faltan.forEach { idea ->
                val quien = pasos.firstOrNull { !it.leido && idea in it.ideas }
                if (quien != null) FilaHilo(idea, "Lo cuenta el paso ${quien.n}") { manos.abrePaso(quien.id) }
                else Text(idea, Modifier.padding(vertical = 11.dp), style = Estilo.titular, color = color.ink)
            }
        }
        f.dejado(p) -> {
            EsperaHilo("Dejaste esta madriguera aquí. Si vuelves a ella, se escribe.")
            GestoHilo("Volver a ella", "") { manos.vuelveA(m.id) }
        }
        p.fallido -> NoHaSalido(p, d, manos)
        d.alcanzado && !p.seEscribe -> ParadoHilo(topeHilo(d, manos.hilo.dia, enCola = p.esperando), d, manos)
        p.esperando -> EsperaHilo(vaHilo(p))
        else -> Pidela(p, manos)
    }
    if (p.esperando || p.fallido) v?.let { ultimaLeida(it, mapa) }?.let { u -> Boton("Mientras, relee «${pegaHilo(u.titulo)}»", Modifier.fillMaxWidth()) { manos.abrePaso(u.id) } }
    if (!p.leido && !p.cerrado && !p.lista) Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s1)) {
        Boton("Esto ya lo sabía", Modifier.fillMaxWidth()) { manos.yaLoSabia(p, f.siguiente) }
        Text("Se da por leído y se pasa al siguiente.", style = Estilo.menor, color = color.muted)
    }
}

// ---- Las puertas ----

private fun LazyListScope.puertasHilo(v: HiloHoy, abriendo: String?, manos: ManosHilo) {
    val p = v.puertas
    val d = v.dinero
    val hay = p.filas.isNotEmpty()
    item("manda") {
        Column(Modifier.padding(top = aire), Arrangement.spacedBy(Medida.s2)) {
            when {
                hay -> {
                    Titular(if (v.llenas) "Para cuando quepa otra" else if (p.filas.size == 1) "Queda una puerta" else "Elige una y tira", Modifier.semantics { heading() })
                    Text("Cada puerta es una pregunta de la que tirar. Para entrar no hace falta saber nada.", style = Estilo.texto, color = color.ink2)
                    if (v.llenas) Nota("Tienes tres madrigueras abiertas, que son las que caben. Deja una en el mapa y podrás abrir otra.")
                }
                p.avanza(d) -> BuscandoHilo()
                d.alcanzado -> {
                    Titular(if (p.buscando) "Este mes no se escribe más" else "Ahora no hay puertas", Modifier.semantics { heading() })
                    ParadoHilo(topeHilo(d, manos.hilo.dia), d, manos)
                }
                p.fallida && !v.llenas -> {
                    Titular("No ha salido ninguna puerta", Modifier.semantics { heading() })
                    Text("Se ha intentado tres veces. Puede ser cosa de un rato.", style = Estilo.texto, color = color.ink2)
                }
                else -> {
                    Titular("Ahora no hay puertas", Modifier.semantics { heading() })
                    if (v.llenas) Text("Tienes tres madrigueras abiertas, que son las que caben. Deja una en el mapa y se buscan otras.", style = Estilo.texto, color = color.ink2)
                }
            }
            if (!hay && p.sePuedenPedir) GestoHilo(if (p.fallida) "Probar otra vez" else "Buscar tres puertas", "") { manos.otrasPuertas() }
        }
    }
    if (hay && d.alcanzado) item("tope") { NotaTopeHilo(d, manos) }
    items(p.filas, { it.id }) { UnaPuertaHilo(it, v, abriendo, manos, Modifier.seMueve(this)) }
    if (hay && !p.buscando) item("otras") {
        Column(Modifier.padding(top = Medida.s4), Arrangement.spacedBy(Medida.s2)) {
            Linea(tinta = color.rule)
            if (p.sePuedenPedir) Boton("Otras puertas", Modifier.fillMaxWidth()) { manos.otrasPuertas() }
            Text(
                if (p.sePuedenPedir) "Se cambia${if (p.filas.size > 1) "n" else ""} por otras tres, una vez al día como mucho.${if (p.filas.any { it.lista }) " La que ya está escrita se pierde." else ""}"
                else if (d.alcanzado || !yaPidio(manos.hilo)) "Mientras no quede para buscar otras y escribir una, no se pueden cambiar."
                else "Hoy ya has pedido otras puertas. Mañana se pueden volver a cambiar.",
                style = Estilo.menor, color = color.muted,
            )
        }
    }
}

@Composable
private fun yaPidio(hilo: Hilo) = mira(hilo.ajustes).valor?.suyos?.pidioPuertas == "${hilo.dia}"

@Composable
private fun UnaPuertaHilo(p: HiloPuerta, v: HiloHoy, abriendo: String?, manos: ManosHilo, modifier: Modifier) = Column(modifier.padding(top = Medida.s4), Arrangement.spacedBy(Medida.s1)) {
    CaboHilo(semillaHilo(p.id))
    Titular(p.pregunta, Modifier.semantics { heading() }, Estilo.titular.copy(fontSize = 20.sp))
    Text(p.porque, style = Estilo.texto, color = color.ink2)
    if (p.grande.isNotEmpty()) Text("Lleva a: ${p.grande}", style = Estilo.menor, color = color.muted)
    if (v.llenas) return@Column
    val que = if (p.lista) "Leer" else "Elegir"
    Row(Modifier.fillMaxWidth().padding(top = Medida.s1), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
        Boton(que, Modifier.semantics { contentDescription = "$que: ${p.pregunta}" }, Clase.LISTA, ocupado = abriendo != null) { manos.elige(p.id) }
        Text(cuandoPuertaHilo(p, v.dinero, manos.hilo.dia), Modifier.weight(1f), style = Estilo.menor, color = color.muted)
    }
}

// ---- Ajustes ----

private fun LazyListScope.ajustesHilo(v: HiloHoy, manos: ManosHilo) {
    item("gasto") {
        val e = mira(manos.hilo.ajustes)
        val d = e.valor?.dinero ?: v.dinero
        val (manda, debajo) = gastadoHilo(d, manos.hilo.dia)
        Column(Modifier.padding(top = aire), Arrangement.spacedBy(Medida.s2)) {
            Manda(manda, Modifier.semantics { heading() })
            val parte = if (d.tope == 0L) 1f else (d.gastado.toFloat() / d.tope).coerceIn(0f, 1f)
            Box(Modifier.fillMaxWidth().height(8.dp).clip(CircleShape).background(color.rule)) { Box(Modifier.fillMaxWidth(parte).height(8.dp).background(aspecto.accent)) }
            Text(debajo, style = Estilo.texto, color = color.ink2)
            val suyos = e.valor?.suyos
            if (suyos != null) TopeHilo(d, suyos.anterior, d.tope) { manos.ponTope(suyos, it) }
            else if (e.fallo != null && !e.cargando) Nota(e.fallo!!.texto) else Esperando()
        }
    }
    item("sale") {
        Cabecera("Qué sale de aquí")
        QueSaleHilo()
    }
}

@Composable
private fun TopeHilo(d: HiloDinero, anterior: Long, tope: Long, pon: (Long) -> Unit) = key(tope) {
    // Para volver a escribir se propone el que tenía.
    val texto = rememberTextFieldState(importeGastos(if (tope == 0L) anterior else tope))
    var mirado by rememberSaveable { mutableStateOf(false) }
    val mal = malTopeHilo(texto.text)
    val teclado = LocalSoftwareKeyboardController.current
    Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
        Campo("Tope al mes", texto, 8, teclado = KeyboardType.Decimal, mal = mal.takeIf { mirado }, unidad = "€", dicho = "Tope al mes, en euros. De 3 a 100, o 0 para no escribir")
        Text("De 3 a 100\u00a0€, o 0 para no escribir", Modifier.clearAndSetSemantics {}, style = Estilo.menor, color = color.muted)
        Boton(if (tope == 0L) "Volver a escribir" else "Cambiar el tope", Modifier.fillMaxWidth(), Clase.PRINCIPAL) {
            mirado = true
            val nuevo = centimosGastos(texto.text)
            if (mal != null) return@Boton
            teclado?.hide()
            if (nuevo != tope) pon(nuevo)
        }
        if (tope > 0) {
            Cabecera("Dejar de escribir")
            Text(
                "Pone el tope a 0\u00a0€. No se empieza nada más. Lo que se esté escribiendo en ese momento se acaba, porque ya está casi pagado. No pierdes nada de lo que tienes, y para volver se te propone el tope de ahora, " +
                    "${eurosGastos(d.tope, corto = true)}.",
                style = Estilo.cuerpo, color = color.ink2,
            )
            Boton("Dejar de escribir", Modifier.fillMaxWidth()) { pon(0) }
        }
    }
}

@Composable
private fun QueSaleHilo() = Column(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
    QUE_SALE_HILO.forEach { Text(it, style = Estilo.cuerpo, color = color.ink2) }
}

// ---- La primera vez ----

private fun LazyListScope.bienvenidaHilo(manos: ManosHilo) {
    item("que es") {
        Column(Modifier.padding(top = aire), Arrangement.spacedBy(Medida.s2)) {
            if (!bajo) CaboHilo(7)
            Titular("Una lectura al día sobre algo que no habrías buscado", Modifier.semantics { heading() })
            Text(
                "Son de 5 a 7 minutos, y cada una abre la siguiente: así se tira del hilo. Empieza en una pregunta que no exige saber nada y acaba más lejos de lo que parece.",
                style = Estilo.texto, color = color.ink2,
            )
        }
    }
    item("muestra") {
        Cabecera("Así empieza una")
        Text("Por qué una hora tiene 60\u00a0minutos", Modifier.padding(top = Medida.s2, bottom = Medida.s1), style = Estilo.titular, color = color.ink)
        LeadHilo(
            "Contamos casi todo de diez en diez. Pero el reloj hace otra cosa: tras 59 segundos llega un minuto, y tras 59 minutos, la hora siguiente. A esa cuenta de sesenta en sesenta se la llama base 60. " +
                "Cuando escribes 3:23:17, cada bloque vale sesenta veces el anterior. El reloj, sin decirlo, está haciendo una cuenta antigua.",
        )
    }
    item("cuesta") {
        val texto = rememberTextFieldState(importeGastos(TOPE_HILO))
        var mirado by rememberSaveable { mutableStateOf(false) }
        val mal = malTopeHilo(texto.text)
        Cabecera("Lo que cuesta")
        Column(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
            Text(
                "Cada lectura, de 1,50 a 2,20\u00a0€. Solo se escribe si lees: si lo dejas una semana, no se gasta nada. Al llegar al tope no se empieza otra: puede pasarse en lo que cueste la última.",
                style = Estilo.cuerpo, color = color.ink2,
            )
            Campo("Tope al mes", texto, 8, teclado = KeyboardType.Decimal, mal = mal.takeIf { mirado }, unidad = "€", dicho = "Tope al mes, en euros. De 3 a 100, o 0 para no escribir")
            GestoHilo("Empezar", "Al empezar se buscan tres preguntas y se escribe la primera. Son unos 25 minutos.") {
                mirado = true
                val tope = centimosGastos(texto.text)
                if (mal == null) manos.haz { empieza(tope) }
            }
        }
    }
    item("sale") {
        Cabecera("Qué sale de aquí")
        QueSaleHilo()
    }
}
