package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.CreateDocument
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalAccessibilityManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Dossier
import io.github.odps.homeserver.nucleo.DossierCandidatura
import io.github.odps.homeserver.nucleo.DossierEstado
import io.github.odps.homeserver.nucleo.DossierInicio
import io.github.odps.homeserver.nucleo.DossierOferta
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import java.time.Duration
import java.time.LocalDate
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val DESHACER = 5_000L
private const val DESHACER_COMO_MUCHO = 50_000L // con un minuto, el núcleo creería que el reloj va mal

/** Lo que se dice en todas partes: aquí solo se apunta. */
const val NADA_SE_ENVIA_DOSSIER = "Desde aquí no se envía nada a ninguna empresa. Las envías tú, y aquí lo apuntas."

/** Lo que se hace con las candidaturas. En el ámbito de la app: no depende de seguir en la pantalla. */
class ManosDossier(
    private val dossier: Dossier, private val ambito: CoroutineScope, private val voz: Voz, private val plazo: Long,
    /** Abre la web de una empresa y, al volver, pregunta si ya la ha enviado: la candidatura, su estado y la dirección. */
    val aSuWeb: (String, String, String) -> Unit,
) {
    fun haz(que: suspend () -> Unit) {
        ambito.launch { que() }
    }

    fun marca(id: String, de: String, a: String) {
        if (de == a) return
        val dicho = voz.di(
            if (a == DossierEstado.ENVIADA) "Apuntada como enviada. A la empresa no le llega nada." else "Apuntada: ${estadoDossier(a).lowercase()}.",
            "Deshacer", { haz { if (!dossier.noMarques(id, de)) voz.di("Ya estaba apuntada. Puedes cambiarla otra vez.") } }, SnackbarDuration.Indefinite,
        )
        haz { dossier.marca(id, de, a, Duration.ofMillis(plazo)) }
        haz {
            delay(plazo)
            dicho.cancel()
        }
    }

    fun abrePdf(id: String, doc: String) = haz { dossier.abrePdf(id, doc) }
}

@Composable
fun PantallaDossier(nucleo: Homeserver, vuelve: () -> Unit) {
    val dossier = nucleo.dossier
    val app = LocalContext.current.aplicacion
    val voz = LocalVoz.current
    val web = web(nucleo)
    var abierta by rememberSaveable { mutableStateOf<String?>(null) }
    var enSuWeb by rememberSaveable { mutableStateOf<List<String>?>(null) } // la candidatura y su estado
    var pregunta by rememberSaveable { mutableStateOf<List<String>?>(null) }
    val plazo = LocalAccessibilityManager.current?.calculateRecommendedTimeoutMillis(DESHACER, containsText = true, containsControls = true) ?: DESHACER
    val manos = remember(dossier, voz, web, plazo) {
        ManosDossier(dossier, app.ambito, voz, plazo.coerceIn(DESHACER, DESHACER_COMO_MUCHO)) { id, estado, url ->
            if (estado == DossierEstado.BORRADOR) enSuWeb = listOf(id, estado)
            web.fuera(url)
        }
    }
    // Aquí, y no en el visor: si Android cierra la app mientras se elige el sitio, el PDF ya no está, pero hay
    // que quitar el fichero vacío que se ha creado, y decirlo.
    var guardando by rememberSaveable { mutableStateOf(false) }
    val guarda = rememberLauncherForActivityResult(CreateDocument("application/pdf")) { uri ->
        guardando = false
        if (uri != null) manos.haz { voz.di(if (guardaEn(app, uri, dossier.pdf.value?.datos)) "Guardado donde has dicho." else "No se ha podido guardar.") }
    }
    // Al irse al navegador: la pregunta espera a la vuelta.
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) {
        enSuWeb?.let { pregunta = it }
        enSuWeb = null
    }

    val pdf by dossier.pdf.collectAsStateWithLifecycle()
    val actividad = LocalActivity.current
    DisposableEffect(Unit) { onDispose { if (actividad?.isChangingConfigurations != true && !guardando) dossier.cierraPdf() } }

    // Al volver de una ficha o de un PDF, la lista sigue por donde iba.
    val sitios = rememberSaveableStateHolder()
    val ficha = abierta
    val visto = pdf
    when {
        visto != null -> {
            BackHandler(onBack = dossier::cierraPdf)
            VisorDossier(visto, dossier, manos) {
                guarda.launch(it)
                guardando = true
            }
        }
        ficha != null -> {
            BackHandler { abierta = null }
            sitios.SaveableStateProvider("ficha $ficha") { FichaDossier(ficha, dossier, manos, web) { abierta = null } }
        }
        else -> sitios.SaveableStateProvider("portada") { PortadaDossier(dossier, manos, web, vuelve) { abierta = it } }
    }

    pregunta?.let { (id, estado) ->
        Confirma(
            "¿La has enviado?", "Si ya la has mandado en la web de la empresa, se apunta como enviada, con la fecha de hoy.",
            "Sí, apúntala", { pregunta = null }, no = "Todavía no", clase = Clase.PRINCIPAL,
        ) { manos.marca(id, estado, DossierEstado.ENVIADA) }
    }
}

/** Como [comoVa], pero sin decir «mandar», que aquí parecería a la empresa, y sin contar el rato de deshacer. */
@Composable
fun comoVaDossier(dossier: Dossier): String {
    val n = dossier.porMandar.collectAsStateWithLifecycle().value.size
    val esperan by produceState(false, n > 0) {
        value = false
        if (n > 0) {
            delay(DESHACER + 1_500)
            value = true
        }
    }
    return if (!esperan || n == 0) "" else if (n == 1) "1 cambio por guardar en tu servidor" else "$n cambios por guardar en tu servidor"
}

@Composable
private fun PortadaDossier(dossier: Dossier, manos: ManosDossier, web: Web, vuelve: () -> Unit, abre: (String) -> Unit) {
    val e = mira(dossier.inicio)
    AlVolverLaRed { dossier.inicio.refresca() }
    val rechazadas by dossier.rechazadas.collectAsStateWithLifecycle()
    val aqui = rememberCoroutineScope()
    val ahora = ahora()
    val hoy = ahora.toLocalDate()
    var cerradas by rememberSaveable { mutableStateOf(false) }
    val v = e.valor
    Column(Modifier.fillMaxSize()) {
        AltoApp("Dossier", comoVaDossier(dossier), vuelve, enLaWeb = "Escribir, buscar ofertas, notas y ajustes") { web.abre(app = "dossier") }
        Linea()
        Tirable({ dossier.inicio.refresca() }, Modifier.weight(1f)) {
            val lista = rememberLazyListState()
            DiceLoNoQuerido(rechazadas.size, lista)
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                when {
                    v != null -> {
                        item("frase") { Frase(v, Modifier.padding(top = Medida.s3)) }
                        item("vieja") { NotaVieja(e, ahora, Modifier.padding(top = Medida.s3)) }
                        noApuntadas(v, rechazadas, dossier, manos)
                        porValidar(v, hoy, abre)
                        candidaturas(v, cerradas, hoy, { cerradas = it }, abre)
                        if (v.hayMas) item("mas") {
                            Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
                                Text("Aquí están las cien últimas.", style = Estilo.menor, color = color.muted)
                                Boton("Ver el resto en la web") { web.abre(app = "dossier") }
                            }
                        }
                        // Al final: hasta que Dossier las dé, no hay nada que mirar aquí.
                        if (v.ofertas == null && !v.sinOfertas) item("sin validar") {
                            Column(Modifier.padding(bottom = Medida.s2)) {
                                Cabecera("Para validar")
                                Text("Aquí no salen todavía: tu Dossier aún no se las da a la app.", Modifier.padding(vertical = Medida.s2), style = Estilo.cuerpo, color = color.ink2)
                                Boton("Verlas en la web") { web.abre(app = "dossier") }
                            }
                        }
                    }
                    e.fallo == Fallo.ServidorAnterior -> item("anterior") { ServidorAnterior("dossier", web) }
                    e.fallo == Fallo.NoEsta -> item("sin") { Vacio("Esta cuenta ya no tiene Dossier", texto = "Lo que había guardado en este móvil se ha borrado.") }
                    e.fallo != null && !e.cargando -> item("mal") {
                        Vacio("Dossier no ha contestado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { dossier.inicio.refresca() } }
                    }
                    else -> item("espera") { Esperando() }
                }
                item("pie") { Spacer(Modifier.height(Medida.s4)) }
            }
        }
    }
}

@Composable
private fun Frase(v: DossierInicio, modifier: Modifier) = Column(modifier, Arrangement.spacedBy(Medida.s2)) {
    Manda(fraseDossier(v), Modifier.semantics { heading() })
    Text(NADA_SE_ENVIA_DOSSIER, style = Estilo.menor, color = color.muted)
}

/** Lo que Dossier no ha querido, hasta que se ve. Si se cambió en otro sitio, gana aquello: está en [estado]. */
@Composable
fun NoApuntada(r: Rechazada, puesto: String, estado: String?, dossier: Dossier, manos: ManosDossier, modifier: Modifier = Modifier) = Column(modifier.padding(top = Medida.s3)) {
    if (r.codigo != "conflict") NoQuerida(puesto, r.motivo, { manos.haz { dossier.reintenta(r.clave) } }, { manos.haz { dossier.entendido(r.cosa) } })
    else {
        Nota("$puesto: la cambiaste en otro sitio" + (estado?.let { " y está en «${estadoDossier(it)}»" } ?: "") + ". Se queda como allí.")
        Botones { Boton("Vale") { manos.haz { dossier.entendido(r.cosa) } } }
    }
}

private fun LazyListScope.noApuntadas(v: DossierInicio, rechazadas: List<Rechazada>, dossier: Dossier, manos: ManosDossier) =
    itemsIndexed(rechazadas.distinctBy { it.cosa }, { _, r -> "no ${r.cosa}" }, { _, _ -> "no" }) { _, r ->
        val c = v.candidaturas.find { it.id == r.cosa }
        NoApuntada(r, if (c != null) puestoDossier(c.puesto, c.titulo) else "Una candidatura", c?.estado, dossier, manos, Modifier.seMueve(this))
    }

private fun LazyListScope.porValidar(v: DossierInicio, hoy: LocalDate, abre: (String) -> Unit) {
    val ofertas = v.ofertas.orEmpty()
    if (v.sinOfertas) item("validar mal") {
        Nota(if (ofertas.isEmpty()) "Las que esperan para validar no han llegado. Tira hacia abajo para probar otra vez." else "Para validar: son las de la última vez, porque ahora no han llegado.", Modifier.padding(top = Medida.s3))
    }
    if (ofertas.isEmpty()) return
    item("s validar", "seccion") {
        Column(Modifier.seMueve(this)) {
            Cabecera("Para validar", cuantas = ofertas.size, de = "candidaturas para validar")
            Text("La nota, de 1 a 10, dice cuánto encajan contigo.", Modifier.padding(top = Medida.s1), style = Estilo.menor, color = color.muted)
        }
    }
    itemsIndexed(ofertas, { _, o -> "o ${o.id}" }, { _, _ -> "oferta" }) { i, o ->
        Column(Modifier.seMueve(this)) {
            ConNotaDossier(o.nota, Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir") { abre(o.id) }.padding(vertical = 14.dp)) {
                Text(puestoDossier(o.titulo), style = Estilo.titular, color = color.ink)
                if (o.empresa.isNotBlank()) Text(o.empresa, style = Estilo.menor, color = color.muted)
                if (o.porque.isNotBlank()) Text(o.porque, style = Estilo.cuerpo, color = color.ink2, maxLines = 4, overflow = TextOverflow.Ellipsis)
                AvisosDossier(o, hoy)
            }
            if (i < ofertas.lastIndex) Linea()
        }
    }
}

/** La nota y lo que se dice de ella: al lado o, con la letra muy grande, debajo, que si no no caben las palabras. */
@Composable
fun ConNotaDossier(nota: Int?, modifier: Modifier = Modifier, dentro: @Composable () -> Unit) {
    if (letraGrande) Column(modifier, Arrangement.spacedBy(4.dp)) {
        NotaDossier(nota)
        dentro()
    } else Row(modifier, Arrangement.spacedBy(14.dp)) {
        NotaDossier(nota)
        Column(Modifier.weight(1f), Arrangement.spacedBy(4.dp)) { dentro() }
    }
}

/** La nota, en grande y a mano, como las de la web de Dossier: es lo que decide si se abre. El ancho vale para «de 10» y «sin nota», y así los títulos caen en línea. */
@Composable
private fun NotaDossier(nota: Int?) = Column(
    Modifier.defaultMinSize(minWidth = 68.dp).background(if (nota == null) color.ruleSoft else aspecto.accentSoft, RoundedCornerShape(Medida.r))
        .padding(horizontal = 10.dp, vertical = 8.dp).clearAndSetSemantics { contentDescription = if (nota == null) "Sin nota" else "Nota: $nota de 10" },
    horizontalAlignment = Alignment.CenterHorizontally,
) {
    Text(if (nota == null) "–" else "$nota", style = Estilo.manda.copy(fontFamily = FontFamily.Cursive), color = if (nota == null) color.muted else aspecto.accent)
    Text(if (nota == null) "sin nota" else "de 10", style = Estilo.menor, color = if (nota == null) color.muted else color.ink2)
}

/** Lo que hay que saber antes de decidir. Los avisos citan la oferta: solo texto. */
@Composable
fun AvisosDossier(o: DossierOferta, hoy: LocalDate) {
    val avisos = listOfNotNull("La empresa ya no la publica".takeIf { o.cerrada }) + o.avisos
    avisos.forEach { a ->
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Punto(color.warn, 7.dp, Estilo.menor)
            Text(a, style = Estilo.menor, color = color.ink)
        }
    }
    listOfNotNull(faseDossier(o), plazoDossier(o.hasta, hoy)?.replace(' ', '\u00a0')).takeIf { it.isNotEmpty() }?.let { Text(it.joinToString(" · "), style = Estilo.menor, color = color.muted) }
}

private fun LazyListScope.candidaturas(v: DossierInicio, cerradas: Boolean, hoy: LocalDate, elige: (Boolean) -> Unit, abre: (String) -> Unit) {
    if (v.candidaturas.isEmpty()) {
        if (v.ofertas.isNullOrEmpty()) item("vacia") {
            Text("Cuando prepares una candidatura en la web de Dossier, la sigues desde aquí.", Modifier.padding(top = Medida.s3), style = Estilo.texto, color = color.ink2)
        }
        return
    }
    val enMarcha = v.candidaturas.count { it.enMarcha() }
    item("elige") {
        Botones(Modifier.padding(top = Medida.s3)) {
            Pildora("En marcha · $enMarcha", !cerradas, papel = Role.RadioButton) { elige(false) }
            Pildora("Cerradas · ${v.candidaturas.size - enMarcha}", cerradas, papel = Role.RadioButton) { elige(true) }
        }
    }
    val grupos = gruposDossier(v.candidaturas, enMarcha = !cerradas)
    if (grupos.isEmpty()) item("ninguna") {
        Text(if (cerradas) "Ninguna cerrada." else "Ahora mismo no hay ninguna en marcha.", Modifier.padding(vertical = Medida.s3), style = Estilo.texto, color = color.ink2)
    }
    grupos.forEach { (nombre, suyas) ->
        item("s $nombre", "seccion") { Cabecera(nombre, Modifier.seMueve(this), suyas.size) }
        itemsIndexed(suyas, { _, c -> "c ${c.id}" }, { _, _ -> "candidatura" }) { i, c ->
            Column(Modifier.seMueve(this)) {
                FilaCandidatura(c, hoy) { abre(c.id) }
                if (i < suyas.lastIndex) Linea()
            }
        }
    }
}

@Composable
private fun FilaCandidatura(c: DossierCandidatura, hoy: LocalDate, abre: () -> Unit) {
    val grande = letraGrande
    val movida = movidaDossier(c.movida, hoy)
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir", onClick = abre).heightIn(min = 60.dp).padding(vertical = 10.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
            Text(puestoDossier(c.puesto, c.titulo), style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = color.ink, maxLines = 3, overflow = TextOverflow.Ellipsis)
            val pie = listOf(c.empresa, c.sitio, if (grande) movida else "").filter { it.isNotBlank() }
            if (pie.isNotEmpty()) Text(pie.joinToString(" · "), style = Estilo.menor, color = color.muted)
        }
        if (!grande && movida.isNotEmpty()) Text(movida, style = Estilo.menor, color = color.muted)
    }
}
