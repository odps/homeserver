package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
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
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Papeles
import io.github.odps.homeserver.nucleo.PapelesDoc
import io.github.odps.homeserver.nucleo.PapelesEstado
import io.github.odps.homeserver.nucleo.PapelesLista
import io.github.odps.homeserver.nucleo.PapelesTipo
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.ZonaPapeles
import io.github.odps.homeserver.nucleo.en
import io.github.odps.homeserver.nucleo.esProvisional
import io.github.odps.homeserver.nucleo.estado
import io.github.odps.homeserver.nucleo.porTipo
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

    LaunchedEffect(Unit) { MesaPapeles.recupera(app) }
    // Con la cámara delante, Android puede cerrar la app.
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { MesaPapeles.guarda(pila.lastOrNull()?.takeIf { it.startsWith("$PON/") }?.removePrefix("$PON/").orEmpty(), app) }

    val manos = remember {
        fun anade(de: String) {
            MesaPapeles.de(de, app).guardado = false
            pila = pila + "$PON/$de"
        }
        ManosPapeles({ pila = pila + "$FICHA$it" }, { renovando = it }, ::anade, { d, f -> pila = pila + "$VER$d/$f" })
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
            app.ambito.launch { p.renueva(renovando ?: id, hasta) }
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
    Column(Modifier.fillMaxSize().imePadding()) {
        AltoApp(
            "Papeles", listOfNotNull(v?.takeIf { it.docs.isNotEmpty() }?.let { resumenPapeles(it, hoy) }, comoVa(p, e)).joinToString(" · "), vuelve,
            enLaWeb = "Cambiar o borrar uno, y los avisos en la Agenda",
        ) { web.abre(app = "papeles") }
        if (v != null && v.docs.size >= BUSCA_DESDE) {
            Caja(busca, remember { FocusRequester() }, "Buscar: DNI, seguro, Ana…", Modifier.fillMaxWidth().padding(horizontal = 10.dp).padding(bottom = Medida.s2), nombre = "Buscar un papel") { foco.clearFocus() }
        }
        Linea()
        Tirable({ p.lista.refresca() }, Modifier.weight(1f)) {
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                if (malas.isNotEmpty()) rechazadas(p, malas, v, manos)
                when {
                    anterior -> item("anterior") { ServidorAnterior("papeles", web) }
                    e.de == null && e.fallo != null && !e.cargando && v == null -> item("mal") {
                        Vacio("Tus papeles no han llegado", e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { p.lista.refresca() } }
                    }
                    v == null -> item("espera") { Esperando() }
                    v.docs.isEmpty() -> item("vacia") {
                        Vacio("Aún no hay papeles", "Hazle una foto al DNI, a la ITV o al seguro y pon hasta cuándo valen. La Agenda te avisa antes de que caduquen.")
                    }
                    busca.text.isNotBlank() -> {
                        val salen = v.porTipo("${busca.text}")
                        if (salen.isEmpty()) item("nada") { Vacio("No hay nada con «${busca.text}»", "Se busca en el título, el titular, quién lo emite y el tipo.") }
                        porTipo(v, salen, hoy, manos)
                    }
                    else -> {
                        val mal = v.en(PapelesEstado.CADUCADO, hoy) + v.en(PapelesEstado.PRONTO, hoy)
                        item("alto") { Spacer(Modifier.height(Medida.s3)) }
                        if (mal.isEmpty()) item("en regla") { EnRegla(v, hoy, manos) }
                        items(mal, { "caduca ${it.id}" }, { "caduca" }) { TarjetaCaduca(it, v, hoy, manos, Modifier.seMueve(this)) }
                        porTipo(v, v.porTipo(), hoy, manos)
                    }
                }
                item("pie") { Spacer(Modifier.height(Medida.s4)) }
            }
        }
        // Los tipos los da el servidor: hasta haberlos visto una vez no hay con qué añadir.
        if (v != null && v.tipos.isNotEmpty()) {
            Linea()
            Boton(
                if (MesaPapeles.aMedias) "Seguir con el que tienes a medias" else "Añadir un papel",
                Modifier.fillMaxWidth().alPie().padding(horizontal = Medida.s3, vertical = Medida.s2).heightIn(min = 52.dp), Clase.PRINCIPAL,
            ) { manos.anade("") }
        }
    }
}

/** El color de lo que le queda. */
@Composable
fun tintaPapeles(e: PapelesEstado): Pair<Color, Color> = when (e) {
    PapelesEstado.CADUCADO -> color.danger to color.dangerSoft
    PapelesEstado.PRONTO -> color.warn to color.warnSoft
    else -> aspecto.accent to aspecto.accentSoft
}

/** Lo que falta, con la cifra en grande; con la letra muy grande, en una línea. */
@Composable
fun CuentaAtrasPapeles(c: CuentaPapeles, tinta: Color, modifier: Modifier = Modifier) {
    if (letraGrande) return Text(c.seguido, modifier, style = Estilo.titulo, color = tinta)
    Column(modifier.clearAndSetSemantics { contentDescription = c.seguido }, horizontalAlignment = Alignment.CenterHorizontally) {
        Text(c.antes, style = Estilo.menor, color = color.ink2)
        Text(c.cifra, style = Estilo.titulo, color = tinta, maxLines = 1)
        if (c.unidad.isNotEmpty()) Text(c.unidad, style = Estilo.menor, color = color.ink2)
    }
}

@Composable
private fun TarjetaCaduca(d: PapelesDoc, v: PapelesLista, hoy: LocalDate, manos: ManosPapeles, modifier: Modifier) {
    val (tinta, fondo) = tintaPapeles(d.estado(hoy, v.pronto))
    val forma = RoundedCornerShape(Medida.r)
    val cuenta = cuentaPapeles(d.caduca!!, hoy)
    @Composable fun Datos(modifier: Modifier) = Column(modifier, Arrangement.spacedBy(2.dp)) {
        Text(d.titulo, style = Estilo.titular, color = color.ink)
        d.titular?.let { Text(it, style = Estilo.menor, color = color.ink2) }
        Text(cuandoCaducaPapeles(d, hoy), style = Estilo.menor, color = color.ink2)
        Boton("Ya lo he renovado", Modifier.padding(top = Medida.s1)) { manos.renueva(d.id) }
    }
    val fila = modifier.padding(bottom = 10.dp).fillMaxWidth().clip(forma).background(fondo).clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(d.id) }.padding(14.dp)
    if (letraGrande) Column(fila, Arrangement.spacedBy(Medida.s2)) {
        CuentaAtrasPapeles(cuenta, tinta)
        Datos(Modifier.fillMaxWidth())
    } else Row(fila, Arrangement.spacedBy(14.dp), Alignment.CenterVertically) {
        CuentaAtrasPapeles(cuenta, tinta, Modifier.widthIn(min = 72.dp))
        Datos(Modifier.weight(1f))
    }
}

/** Nada que hacer: se dice, y qué será lo primero. */
@Composable
private fun EnRegla(v: PapelesLista, hoy: LocalDate, manos: ManosPapeles) {
    val primero = v.en(PapelesEstado.VIGENTE, hoy).firstOrNull()
    val forma = RoundedCornerShape(Medida.rL)
    Column(
        Modifier.fillMaxWidth().clip(forma).background(aspecto.accentSoft)
            .then(if (primero == null) Modifier else Modifier.clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(primero.id) }).padding(Medida.s3),
        Arrangement.spacedBy(Medida.s1),
    ) {
        Text("Todo en regla", style = Estilo.portada, color = color.ink)
        Text(
            if (primero == null) "Ninguno de tus papeles caduca."
            else "Lo primero en caducar: ${primero.titulo}, el ${fechaLargaPapeles(primero.caduca!!)}.",
            style = Estilo.cuerpo, color = color.ink2,
        )
    }
}

private fun LazyListScope.porTipo(v: PapelesLista, grupos: List<Pair<PapelesTipo, List<PapelesDoc>>>, hoy: LocalDate, manos: ManosPapeles) =
    grupos.forEach { (t, docs) ->
        item("t ${t.clave}", "tipo") { Cabecera(t.nombre, Modifier.seMueve(this)) }
        itemsIndexed(docs, { _, d -> d.id }, { _, _ -> "doc" }) { i, d ->
            Column(Modifier.seMueve(this)) {
                FilaPapel(d, d.estado(hoy, v.pronto)) { manos.abre(d.id) }
                if (i != docs.lastIndex) Linea()
            }
        }
    }

@Composable
private fun FilaPapel(d: PapelesDoc, e: PapelesEstado, abre: () -> Unit) {
    val meta = listOfNotNull("Por mandar".takeIf { esProvisional(d.id) }, d.titular, d.emisor, d.cuantos.takeIf { it > 0 }?.let(::ficherosPapeles)).joinToString(" · ")
    val hasta = @Composable { modifier: Modifier ->
        val tinta = if (e == PapelesEstado.CADUCADO || e == PapelesEstado.PRONTO) tintaPapeles(e).first else color.muted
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
    val descarta: () -> Unit = { app.ambito.launch { p.descarta(r.clave) } }
    // Del que se ha borrado en otro sitio no hay nada que repetir.
    if (r.codigo == "not_found") return Column(modifier.fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
        Text(texto, style = Estilo.fila, color = color.ink)
        Text(r.motivo, style = Estilo.menor, color = color.danger)
        Boton("Vale", Modifier.padding(top = Medida.s1), onClick = descarta)
    }
    val cambia: (() -> Unit)? = when {
        r.enDuda -> null // pudo llegar: solo se puede repetir igual
        nuevo != null -> ({ manos.anade(r.clave) })
        r.op == "doc.renew" -> ({ manos.renueva(r.cosa) })
        else -> null
    }
    NoQuerida(texto, r.motivo, { app.ambito.launch { p.reintenta(r.clave) } }, descarta, modifier, cambia)
}
