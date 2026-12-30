package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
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
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Papeles
import io.github.odps.homeserver.nucleo.PapelesDoc
import io.github.odps.homeserver.nucleo.PapelesEstado
import io.github.odps.homeserver.nucleo.PapelesLista
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.ZonaPapeles
import io.github.odps.homeserver.nucleo.en
import io.github.odps.homeserver.nucleo.esProvisional
import io.github.odps.homeserver.nucleo.estado
import io.github.odps.homeserver.nucleo.pendientes
import io.github.odps.homeserver.nucleo.porFecha
import io.github.odps.homeserver.nucleo.tipo
import java.time.LocalDate
import kotlinx.coroutines.launch

private const val PON = "pon"
private const val FICHA = "ficha/"
private const val VER = "ver/"
private const val BUSCA_DESDE = 6 // con menos se ven todos de un vistazo

/** Lo que se puede hacer desde la lista y la ficha. */
class ManosPapeles(val abre: (String) -> Unit, val renueva: (String) -> Unit, val anade: (String) -> Unit, val ve: (doc: String, fichero: String) -> Unit)

@Composable
fun PantallaPapeles(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val p = nucleo.papeles
    val e = mira(p.lista)
    AlVolverLaRed { p.lista.refresca() }
    val web = web(nucleo)
    val voz = LocalVoz.current
    val hoy = ahora().withZoneSameInstant(ZonaPapeles).toLocalDate()
    // Solo ids: ni títulos ni nada de los papeles va a lo que Android guarda de la pantalla.
    var pila by rememberSaveable { mutableStateOf(listOf<String>()) }
    var renovando by rememberSaveable { mutableStateOf<String?>(null) }
    val lista = rememberLazyListState()
    DiceLoNoQuerido(p.rechazadas.collectAsStateWithLifecycle().value.size, lista) // aquí, y no en la lista: también vale con una ficha delante
    val busca = remember { TextFieldState() }

    fun atras() {
        pila = pila.dropLast(1)
    }
    BackHandler(pila.isNotEmpty(), ::atras)
    // Lo que se creó sin red ya tiene su id: se sigue con él, que el de antes deja de verse.
    val porMandar by p.porMandar.collectAsStateWithLifecycle()
    LaunchedEffect(porMandar) {
        for (id in pila.flatMap { it.split('/') }.filter(::esProvisional).distinct()) {
            val suyo = p.idDeAhora(id)
            if (suyo == id) continue
            MesaPapeles.muda(id, suyo)
            pila = pila.map { it.replace(id, suyo) }
        }
        renovando?.takeIf(::esProvisional)?.let { id -> p.idDeAhora(id).let { if (renovando == id) renovando = it } }
    }

    LaunchedEffect(Unit) { MesaPapeles.recupera("", app) }

    val manos = remember {
        fun anade(de: String) {
            MesaPapeles.de(de, app).guardado = false
            pila = pila + "$PON/$de"
        }
        ManosPapeles({ pila = pila + "$FICHA$it" }, { renovando = it }, ::anade, { d, f -> pila = pila + "$VER$d/$f" })
    }
    // Desde el acceso «Añadir un papel», o con lo que se ha compartido.
    val anadir by app.anadirEn.collectAsStateWithLifecycle()
    LaunchedEffect(anadir) {
        if (anadir != "papeles") return@LaunchedEffect
        app.anadirEn.value = null
        if (pila.lastOrNull() != "$PON/") manos.anade("")
    }
    val v = e.valor
    val donde = pila.lastOrNull()
    when {
        donde == null -> ListaPapeles(p, e, hoy, lista, busca, manos, vuelve, web)
        donde.startsWith(FICHA) -> key(donde) { FichaPapeles(p, donde.removePrefix(FICHA), v ?: PapelesLista(), hoy, manos, web, ::atras) }
        donde.startsWith(VER) -> donde.split('/').let { (_, doc, fichero) -> key(donde) { VisorPapeles(p, doc, fichero, ::atras) } }
        else -> key(donde) { AnadePapeles(p, donde.removePrefix("$PON/"), v ?: PapelesLista(), hoy) { if (pila.lastOrNull() == donde) atras() } }
    }

    renovando?.let { id ->
        val ficha by p.fichas[id].estado.collectAsStateWithLifecycle()
        // Desde la lista puede no haberse leído aún, y es la que sabe cuándo se expidió.
        LaunchedEffect(id) { p.fichas[id].loGuardado() }
        val d = remember(id, v == null, ficha.de == null) { v?.docs?.find { it.id == id }.let { fila -> ficha.valor?.takeIf { ficha.de != null }?.conFila(fila) ?: fila } }
        if (d != null) HojaRenovarPapeles(d, hoy, { renovando = null }) { hasta ->
            val suyo = renovando ?: id
            app.ambito.launch {
                p.renueva(suyo, hasta, d.caduca)
                // Que no se quede dicho lo que no ha sido.
                val ya = p.idDeAhora(suyo)
                if (p.rechazadas.value.any { it.op == "doc.renew" && it.cosa == ya }) voz.di("No se ha renovado. Está arriba del todo en Papeles.")
                else if (ya in p.porMandar.value) voz.di("La fecha nueva está por mandar: saldrá cuando haya conexión.")
            }
            voz.di("Renovado hasta el ${fechaCortaPapeles(hasta)}")
        } else if (v != null) LaunchedEffect(Unit) { renovando = null }
    }
}

@Composable
private fun ListaPapeles(
    p: Papeles, e: Estado<PapelesLista>, hoy: LocalDate, lista: LazyListState, busca: TextFieldState, manos: ManosPapeles, vuelve: () -> Unit, web: Web,
) {
    val aqui = rememberCoroutineScope()
    val foco = LocalFocusManager.current
    val v = e.valor
    val malas by p.rechazadas.collectAsStateWithLifecycle()
    val anterior = e.fallo == Fallo.ServidorAnterior && e.de == null
    val buscar = @Composable { m: Modifier ->
        Caja(busca, remember { FocusRequester() }, "Buscar: DNI, seguro, Ana…", m.fillMaxWidth().padding(bottom = Medida.s2), nombre = "Buscar un papel") { foco.clearFocus() }
    }
    val seBusca = v != null && v.docs.size >= BUSCA_DESDE
    val tumbado = bajo
    val anade = if (MesaPapeles.aMedias) "Seguir con el que tienes a medias" else "Añadir un papel"
    // Los tipos los da el servidor: hasta haberlos visto una vez no hay con qué añadir.
    val sePuede = v != null && v.tipos.isNotEmpty()
    Column(Modifier.fillMaxSize().imePadding()) {
        AltoApp(
            "Papeles", listOfNotNull(v?.takeIf { it.docs.isNotEmpty() }?.let { resumenPapeles(it, hoy) }, comoVa(p, e)).joinToString(" · "), vuelve,
            enLaWeb = "Cambiar o borrar uno, y los avisos en la Agenda",
        ) { web.abre(app = "papeles") }
        if (seBusca && !tumbado) buscar(Modifier.padding(horizontal = Medida.s3))
        Linea()
        Box(Modifier.weight(1f)) {
            Tirable({ p.lista.refresca() }) {
                LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                    if (seBusca && tumbado) item("busca") { buscar(Modifier.padding(top = Medida.s1)) }
                    if (malas.isNotEmpty()) rechazadas(p, malas, v, manos)
                    when {
                        anterior -> item("anterior") { ServidorAnterior("papeles", web) }
                        e.de == null && e.fallo != null && !e.cargando && v == null -> item("mal") {
                            Vacio("Tus papeles no han llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { p.lista.refresca() } }
                        }
                        v == null -> item("espera") { Esperando() }
                        v.docs.isEmpty() -> item("vacia") {
                            Vacio("Guarda aquí el DNI, el carné o el seguro, y te avisa antes de que caduquen.")
                        }
                        busca.text.isNotBlank() -> {
                            val salen = v.porFecha("${busca.text}")
                            if (salen.isEmpty()) item("nada") { Vacio("No hay nada con «${busca.text}»") }
                            filas(v, salen, hoy, manos)
                        }
                        else -> {
                            val mal = v.pendientes(hoy)
                            val resto = v.porFecha().filter { it !in mal }
                            if (mal.isEmpty()) item("en regla") { EnRegla(v, hoy, manos) }
                            itemsIndexed(mal, { _, d -> "caduca ${d.id}" }, { i, _ -> if (i == 0) "primera" else "caduca" }) { i, d ->
                                Caduca(d, hoy, manos, primera = i == 0, Modifier.seMueve(this))
                            }
                            if (mal.isNotEmpty() && resto.isNotEmpty()) item("resto", "tipo") { Cabecera("Los demás", Modifier.seMueve(this)) }
                            filas(v, resto, hoy, manos)
                        }
                    }
                    item("pie") { Spacer(Modifier.height(if (tumbado) DEBAJO_DEL_MAS else Medida.s4)) }
                }
            }
            if (sePuede && tumbado) Flotante(anade, Modifier.align(Alignment.BottomEnd).alPie().padding(Medida.s3)) { manos.anade("") }
        }
        if (sePuede && !tumbado) {
            BotonAlPie(anade) { manos.anade("") }
        }
    }
}

/**
 * La hoja del calendario: los días que faltan, con la cabecera del acento o, si ha caducado, en rojo. Con la
 * letra muy grande, en una línea.
 */
@Composable
fun HojaCalendarioPapeles(c: CuentaPapeles, caducado: Boolean, modifier: Modifier = Modifier) {
    val (tinta, encima) = if (caducado) color.danger to color.paper else aspecto.accent to aspecto.accentInk
    if (letraGrande) return Text(c.seguido, modifier, style = Estilo.titulo, color = tinta)
    val forma = RoundedCornerShape(Medida.rS)
    Column(
        modifier.width(78.dp).clip(forma).background(color.card).border(1.5.dp, tinta, forma).clearAndSetSemantics { contentDescription = c.seguido },
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(c.antes, Modifier.fillMaxWidth().background(tinta).padding(vertical = 3.dp), style = Estilo.etiqueta, color = encima, textAlign = TextAlign.Center, maxLines = 1)
        Text(c.cifra, Modifier.padding(top = 4.dp), style = Estilo.titulo.copy(fontSize = 32.sp), color = color.ink, maxLines = 1)
        Text(c.unidad, Modifier.padding(bottom = 6.dp), style = Estilo.menor, color = color.ink2, maxLines = 1)
    }
}

/** Uno que caduca pronto o ya ha caducado. [primera]: lo que manda en la pantalla. */
@Composable
private fun Caduca(d: PapelesDoc, hoy: LocalDate, manos: ManosPapeles, primera: Boolean, modifier: Modifier) {
    val cuenta = cuentaPapeles(d.caduca!!, hoy)
    val caducado = d.caduca!! < hoy
    @Composable fun Datos(m: Modifier) = Column(m, Arrangement.spacedBy(3.dp)) {
        if (primera) Manda(d.titulo) else Text(d.titulo, style = Estilo.titular, color = color.ink)
        d.titular?.let { Text(it, style = Estilo.menor, color = color.ink2) }
        Text(cuandoCaducaPapeles(d, hoy), style = Estilo.menor, color = color.ink2)
        Boton("Ya lo he renovado", Modifier.padding(top = Medida.s1), Clase.LISTA) { manos.renueva(d.id) }
    }
    Column(modifier) {
        val fila = Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(d.id) }.padding(vertical = Medida.s3)
        if (letraGrande) Column(fila, Arrangement.spacedBy(Medida.s2)) {
            HojaCalendarioPapeles(cuenta, caducado)
            Datos(Modifier.fillMaxWidth())
        } else Row(fila, Arrangement.spacedBy(14.dp)) {
            HojaCalendarioPapeles(cuenta, caducado)
            Datos(Modifier.weight(1f))
        }
        Linea()
    }
}

/** Nada que hacer: se dice, y qué será lo primero. */
@Composable
private fun EnRegla(v: PapelesLista, hoy: LocalDate, manos: ManosPapeles) {
    val primero = v.en(PapelesEstado.VIGENTE, hoy).firstOrNull()
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS))
            .then(if (primero == null) Modifier else Modifier.clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(primero.id) }).padding(top = aire, bottom = Medida.s3),
        Arrangement.spacedBy(Medida.s1),
    ) {
        Manda(if (primero == null) "Ninguno caduca" else "Todo en regla")
        if (primero != null) Text("Lo primero en caducar: ${primero.titulo}, el ${fechaLargaPapeles(primero.caduca!!)}.", style = Estilo.texto, color = color.ink2)
    }
}

private fun LazyListScope.filas(v: PapelesLista, docs: List<PapelesDoc>, hoy: LocalDate, manos: ManosPapeles) =
    itemsIndexed(docs, { _, d -> d.id }, { _, _ -> "doc" }) { i, d ->
        Column(Modifier.seMueve(this)) {
            FilaPapel(d, v.tipo(d.tipo).nombre, d.estado(hoy, v.pronto)) { manos.abre(d.id) }
            if (i != docs.lastIndex) Linea()
        }
    }

@Composable
private fun FilaPapel(d: PapelesDoc, tipo: String, e: PapelesEstado, abre: () -> Unit) {
    val meta = listOfNotNull("Por mandar".takeIf { esProvisional(d.id) }, tipo.takeIf { !d.titulo.contains(it, ignoreCase = true) }, d.titular).joinToString(" · ")
    val hasta = @Composable { modifier: Modifier ->
        val tinta = if (e == PapelesEstado.CADUCADO) color.danger else if (e == PapelesEstado.PRONTO) color.warn else color.muted
        Text(
            d.caduca?.let(::fechaCortaPapeles) ?: "No caduca",
            modifier.semantics { d.caduca?.let { contentDescription = "${if (e == PapelesEstado.CADUCADO) "Caducó" else "Caduca"} el ${fechaLargaPapeles(it)}" } },
            style = Estilo.menor.copy(fontFeatureSettings = "tnum"), color = tinta, textAlign = TextAlign.End,
        )
    }
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = abre).heightIn(min = 56.dp).padding(vertical = 8.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
            Text(d.titulo, style = Estilo.fila, color = color.ink)
            if (meta.isNotEmpty()) Text(meta, style = Estilo.menor, color = color.muted)
            if (letraGrande) hasta(Modifier)
        }
        if (!letraGrande) hasta(Modifier)
    }
}

private fun LazyListScope.rechazadas(p: Papeles, malas: List<Rechazada>, v: PapelesLista?, manos: ManosPapeles) {
    item("malas", "tipo") { Cabecera("No se ha guardado", Modifier.seMueve(this)) }
    items(malas, { "mala ${it.clave}" }, { "mala" }) { r -> UnaRechazada(p, r, v, manos, Modifier.seMueve(this)) }
}

@Composable
private fun UnaRechazada(p: Papeles, r: Rechazada, v: PapelesLista?, manos: ManosPapeles, modifier: Modifier) {
    val app = LocalContext.current.aplicacion
    val nuevo = remember(r) { p.nuevoDe(r) }
    val de = v?.docs?.find { it.id == r.cosa }?.titulo ?: "un papel"
    val texto = when {
        nuevo != null -> nuevo.titulo
        r.op == "file.add" -> "Un archivo de $de"
        else -> "La fecha nueva de $de"
    }
    // Se renovó aquí y en otro sitio: gana una de las dos.
    p.choqueDe(r)?.let { (hay, mia) ->
        return NoQuerida(texto, choquePapeles(hay, mia), modifier) {
            Botones {
                Boton("Poner la mía") { app.ambito.launch { p.laMia(r) } }
                Boton("Dejar la que hay") { app.ambito.launch { p.descarta(r.clave) } }
            }
        }
    }
    val descarta: () -> Unit = { app.ambito.launch { p.descarta(r.clave) } }
    // Del que se ha borrado en otro sitio no hay nada que repetir.
    if (r.codigo == "not_found") return NoQuerida(texto, r.motivo, modifier) { Botones { Boton("Vale", onClick = descarta) } }
    val cambia: (() -> Unit)? = when {
        r.enDuda -> null // pudo llegar: solo se puede repetir igual
        nuevo != null -> ({ manos.anade(r.clave) })
        r.op == "doc.renew" -> ({ manos.renueva(r.cosa) })
        else -> null
    }
    NoQuerida(texto, r.motivo, { app.ambito.launch { p.reintenta(r.clave) } }, descarta, modifier, cambia)
}
