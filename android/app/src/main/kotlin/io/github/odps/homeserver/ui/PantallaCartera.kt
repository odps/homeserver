package io.github.odps.homeserver.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.CARTERA_ZONA
import io.github.odps.homeserver.nucleo.Cartera
import io.github.odps.homeserver.nucleo.CarteraActivo
import io.github.odps.homeserver.nucleo.CarteraAlerta
import io.github.odps.homeserver.nucleo.CarteraApuntada
import io.github.odps.homeserver.nucleo.CarteraApunte
import io.github.odps.homeserver.nucleo.CarteraTodo
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.carteraApunte
import io.github.odps.homeserver.nucleo.carteraCambio
import io.github.odps.homeserver.nucleo.carteraDia
import io.github.odps.homeserver.nucleo.carteraEstado
import io.github.odps.homeserver.nucleo.carteraEuros
import io.github.odps.homeserver.nucleo.carteraPct
import io.github.odps.homeserver.nucleo.carteraPrecio
import io.github.odps.homeserver.nucleo.carteraPrecioDe
import io.github.odps.homeserver.nucleo.carteraPreciosDe
import java.time.LocalDate
import java.time.ZonedDateTime
import kotlinx.coroutines.launch

/**
 * Un cuaderno: se mira y se apunta lo ya hecho en otro sitio. Aquí no se compra, no se vende y no se aconseja. La huella y que no salga en capturas
 * los pone [Puerta]. Al pie nunca se dicen símbolos ni importes: se seguiría viendo al salir.
 */
@Composable
fun PantallaCartera(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val cartera = nucleo.cartera
    val e = mira(cartera.todo)
    AlVolverLaRed { cartera.todo.refresca() }
    val v = e.valor
    val ahora = ahora()
    val web = web(nucleo)
    val voz = LocalVoz.current
    val aqui = rememberCoroutineScope()
    val rechazadas by cartera.rechazadas.collectAsStateWithLifecycle()
    val lista = rememberLazyListState()
    DiceLoNoQuerido(rechazadas.size, lista)
    var abierto by rememberSaveable { mutableStateOf<String?>(null) }
    var quitando by rememberSaveable { mutableStateOf<String?>(null) }
    var apuntando by rememberSaveable { mutableStateOf<String?>(null) } // el activo
    var corrigiendo by rememberSaveable { mutableStateOf<String?>(null) } // la clave de la rechazada
    var retirando by rememberSaveable { mutableStateOf<String?>(null) } // lo apuntado y por mandar
    val cuando = v?.dia?.let { carteraDia(it, ahora) } ?: "último día"

    fun haz(que: suspend () -> Unit) {
        app.ambito.launch { que() } // no depende de seguir en la pantalla
    }
    fun avisame(a: CarteraActivo, porEncima: Boolean, precio: Double, cadaVez: Boolean) = haz {
        val antes = cartera.rechazadas.value.size
        val puesta = cartera.avisame(a.id, porEncima, precio, cadaVez)
        voz.di(
            when {
                puesta?.salto != null -> "Ya se cumple: la alerta ha saltado al ponerla."
                puesta != null -> "Alerta puesta."
                cartera.rechazadas.value.size > antes -> "La alerta no se ha podido poner. En Cartera tienes el motivo."
                else -> "Alerta por mandar: vigilará cuando llegue a tu servidor."
            },
        )
    }

    fun apunta(que: suspend () -> CarteraApuntada) = haz {
        voz.di(
            when (que()) {
                CarteraApuntada.HECHA -> "Apuntado."
                CarteraApuntada.POR_MANDAR -> "Apuntado y por mandar: contará cuando llegue a tu servidor."
                CarteraApuntada.SERVIDOR_ANTERIOR -> "Tu servidor es de una versión anterior y aún no sabe apuntarlo. Se queda por mandar."
                CarteraApuntada.RECHAZADA -> "No se ha podido apuntar. En Cartera tienes el motivo."
            },
        )
    }

    Column(Modifier.fillMaxSize()) {
        AltoApp("Cartera", comoVa(cartera, e).orEmpty(), vuelve, enLaWeb = "Corregir operaciones, reparto e histórico") { web.abre(app = "cartera") }
        Linea()
        Tirable({ cartera.todo.refresca() }, Modifier.weight(1f)) {
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                rechazadas(rechazadas, cartera, { corrigiendo = it }, ::haz)
                when {
                    v != null && e.de != null -> {
                        if (v.posiciones.isEmpty() && v.grafica.isEmpty()) item("nada") {
                            Vacio("Aún no hay nada apuntado", boton = "Apuntar lo que tienes, en la web") { web.abre(app = "cartera") }
                        } else item("total") { Total(v, cuando, ahora) }
                        apuntes(v.apuntes, ahora) { retirando = it }
                        activos("Posiciones", "p", v.posiciones, v, cuando, ahora) { abierto = it }
                        activos("Seguidos", "s", v.seguidos, v, cuando, ahora) { abierto = it }
                        alertas(v, ahora) { quitando = it }
                    }
                    e.fallo == Fallo.ServidorAnterior -> item("anterior") { ServidorAnterior("cartera", web) }
                    e.fallo != null && !e.cargando -> item("mal") {
                        Vacio("La cartera no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { cartera.todo.refresca() } }
                    }
                    else -> item("espera") { Esperando() }
                }
                item("pie") { Spacer(Modifier.height(Medida.s4)) }
            }
        }
    }

    // Aún sin leer lo guardado, como tras morir la app: que lo que estaba abierto espere, con lo escrito.
    if (v == null) return
    abierto?.let { id ->
        key(id) {
            // Como estaba al abrirla: que no cambie mientras se escribe.
            val a = remember { v.activo(id) }
            if (a == null) LaunchedEffect(Unit) { abierto = null }
            else {
                val alCuaderno = {
                    abierto = null
                    apuntando = id
                }
                HojaCartera(a, cuando, ahora, { abierto = null }, alCuaderno.takeIf { a.cantidad != null }) { porEncima, precio, cadaVez -> avisame(a, porEncima, precio, cadaVez) }
            }
        }
    }
    val hoy = ahora.withZoneSameInstant(CARTERA_ZONA).toLocalDate()
    apuntando?.let { id ->
        key(id) {
            val a = remember { v.activo(id) }
            if (a == null) LaunchedEffect(Unit) { apuntando = null }
            else HojaApuntarCartera(a, null, null, hoy, ahora, { apuntando = null }) { o -> apunta { cartera.apunta(o) } }
        }
    }
    corrigiendo?.let { clave ->
        key(clave) {
            val r = remember { cartera.rechazadas.value.find { it.clave == clave } }
            val o = remember { r?.let(cartera::operacion) }
            val a = remember { v.activo(o?.activo) }
            if (r == null || o == null || a == null) LaunchedEffect(Unit) { corrigiendo = null }
            else HojaApuntarCartera(a, o, r, hoy, ahora, { corrigiendo = null }) { x -> apunta { cartera.corrige(r, x) } }
        }
    }
    retirando?.let { id ->
        key(id) {
            val x = remember { v.apuntes.find { it.id == id } }
            if (x == null) LaunchedEffect(Unit) { retirando = null }
            else Confirma("¿Quitar lo apuntado?", carteraApunte(x.operacion, x.simbolo), "Quitar", { retirando = null }, "Dejarlo") {
                haz { if (!cartera.quitaApunte(id)) voz.di("Ya ha salido hacia tu servidor. Si sobra, bórralo en la web.") }
            }
        }
    }
    quitando?.let { id ->
        key(id) {
            // También: si mientras se pregunta llega al servidor, cambia de id, y quitarla vale con el de antes.
            val a = remember { v.alertas.find { it.id == id } }
            if (a == null) LaunchedEffect(Unit) { quitando = null }
            else Confirma("¿Borrar la alerta?", a.texto, "Borrar", { quitando = null }, "Dejarla") { haz { cartera.quita(id) } }
        }
    }
}

/** Lo que vale, lo que ha cambiado y, pegada, la gráfica. */
@Composable
private fun Total(v: CarteraTodo, cuando: String, ahora: ZonedDateTime) = Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
    Column {
        val vale = carteraEuros(v.vale)
        Manda(vale, Modifier.semantics { heading(); contentDescription = "Tu cartera vale $vale" }, numero = true, compara = true)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            if (v.delDia != null || v.delDiaPct != null) CambioCartera(cuando, v.delDia, v.delDiaPct)
            if (v.posiciones.isNotEmpty() && v.ganaEnTotal != null) CambioCartera("en total", v.ganaEnTotal, v.ganaEnTotalPct)
        }
        carteraPreciosDe(v, ahora)?.let { Text(it, style = Estilo.menor, color = color.muted) }
    }
    // Aquí, y no abajo: dicen que la cifra de arriba no está completa.
    v.avisos.forEach { Nota(it) }
    GraficaCartera(v.grafica, ahora)
}

/** «hoy −294 € (−0,7 %)». TalkBack lee la cifra entera. */
@Composable
private fun CambioCartera(nombre: String, centimos: Long?, pct: Double?) {
    val porciento = pct?.let(::carteraPct)
    val dicho = listOfNotNull(nombre, centimos?.let { carteraEuros(it, signo = true) }, porciento).joinToString(", ")
    Text(
        buildAnnotatedString {
            append("$nombre ")
            withStyle(SpanStyle(tintaCartera(centimos?.toDouble() ?: pct ?: 0.0), fontWeight = FontWeight.SemiBold)) {
                append(if (centimos == null) porciento.orEmpty() else carteraCambio(centimos) + porciento?.let { " ($it)" }.orEmpty())
            }
        },
        Modifier.semantics { contentDescription = dicho }, style = Estilo.cuerpo.copy(fontFeatureSettings = "tnum"), color = color.ink2,
    )
}

private fun LazyListScope.activos(
    titulo: String, clave: String, suyos: List<CarteraActivo>, v: CarteraTodo, cuando: String, ahora: ZonedDateTime, abre: (String) -> Unit,
) {
    if (suyos.isEmpty()) return
    item("titulo $clave", "titulo") { Cabecera(titulo) }
    itemsIndexed(suyos, { _, a -> "$clave ${a.id}" }, { _, _ -> "activo" }) { i, a ->
        Column(Modifier.seMueve(this)) {
            // De una posición, lo que vale lo que se tiene; de un seguido, su precio.
            val cifra = if (a.cantidad != null) a.vale?.let { carteraEuros(it) } else a.precio?.let { carteraPrecio(it, a.moneda) }
            FilaActivo(a, cifra ?: "Sin precio", cuando, carteraPrecioDe(a, ahora)?.takeIf { a.dia != v.dia }) { abre(a.id) }
            if (i != suyos.lastIndex) Linea()
        }
    }
}

/** [deOtroDia]: de cuándo es su precio, si no es del mismo día que los demás. */
@Composable
private fun FilaActivo(a: CarteraActivo, cifra: String, cuando: String, deOtroDia: String?, abre: () -> Unit) {
    val zona = Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = "Ver su ficha", role = Role.Button, onClick = abre)
        .heightIn(min = 60.dp).padding(vertical = 9.dp)
    val quien = @Composable { m: Modifier ->
        Column(m, Arrangement.spacedBy(1.dp)) {
            Text(a.simbolo, style = Estilo.fila, color = color.ink)
            if (a.nombre.isNotEmpty() && a.nombre != a.simbolo) Text(a.nombre, style = Estilo.menor, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (deOtroDia != null) Text("Precio $deOtroDia", style = Estilo.menor, color = color.muted)
        }
    }
    val cuanto = @Composable { lado: Alignment.Horizontal ->
        Column(horizontalAlignment = lado) {
            Text(cifra, style = cifraCartera, color = if (cifra.first().isLetter()) color.muted else color.ink)
            a.delDiaPct?.let { p ->
                val dicho = carteraPct(p)
                Text(dicho, Modifier.semantics { contentDescription = "$dicho $cuando" }, style = Estilo.menor.copy(fontFeatureSettings = "tnum"), color = tintaCartera(p))
            }
        }
    }
    if (letraGrande) Column(zona, Arrangement.spacedBy(3.dp)) {
        quien(Modifier)
        cuanto(Alignment.Start)
    } else Row(zona, Arrangement.spacedBy(Medida.s3), Alignment.CenterVertically) {
        quien(Modifier.weight(1f))
        cuanto(Alignment.End)
    }
}

private fun LazyListScope.alertas(v: CarteraTodo, ahora: ZonedDateTime, quita: (String) -> Unit) {
    val hay = v.alertas.isNotEmpty()
    if (!hay && v.posiciones.isEmpty() && v.seguidos.isEmpty()) return
    item("titulo a", "titulo") { Cabecera("Alertas") }
    if (!hay) item("sin alertas") {
        Text("Toca una posición o un seguido para que te avise al llegar a un precio.", Modifier.padding(vertical = Medida.s3), style = Estilo.cuerpo, color = color.ink2)
    }
    itemsIndexed(v.alertas, { _, a -> "a ${a.id}" }, { _, _ -> "alerta" }) { i, a ->
        Column(Modifier.seMueve(this)) {
            FilaAlerta(a, ahora) { quita(a.id) }
            if (i != v.alertas.lastIndex) Linea()
        }
    }
}

@Composable
private fun FilaAlerta(a: CarteraAlerta, ahora: ZonedDateTime, quita: () -> Unit) {
    Row(Modifier.fillMaxWidth().heightIn(min = 60.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f).semantics(mergeDescendants = true) {}.padding(vertical = 9.dp), Arrangement.spacedBy(2.dp)) {
            Text(a.texto, style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = if (a.encendida) color.ink else color.muted)
            Text(carteraEstado(a, ahora), style = Estilo.menor, color = color.ink2)
            a.dijo?.let { Text(it, style = Estilo.menor, color = color.muted) }
        }
        BotonIcono(Iconos.cierra, "Borrar: ${a.texto}", tinta = color.muted, onClick = quita)
    }
}

/** Lo que está escrito aquí y el servidor aún no sabe. */
private fun LazyListScope.apuntes(suyos: List<CarteraApunte>, ahora: ZonedDateTime, quita: (String) -> Unit) {
    if (suyos.isEmpty()) return
    item("titulo m", "titulo") { Cabecera("Por mandar") }
    itemsIndexed(suyos, { _, x -> "m ${x.id}" }, { _, _ -> "apunte" }) { i, x ->
        Column(Modifier.seMueve(this)) {
            val que = carteraApunte(x.operacion, x.simbolo)
            Row(Modifier.fillMaxWidth().heightIn(min = 60.dp), verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f).semantics(mergeDescendants = true) {}.padding(vertical = 9.dp), Arrangement.spacedBy(2.dp)) {
                    Text(que, style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = color.ink)
                    val dia = runCatching { carteraDia(LocalDate.parse(x.operacion.dia), ahora) }.getOrNull()
                    Text(listOfNotNull(dia?.mayuscula(), "Aún no cuenta en el total").joinToString(" · "), style = Estilo.menor, color = color.ink2)
                    if (x.servidorAnterior) Text("Tu servidor es de una versión anterior. Saldrá solo cuando lo actualices.", style = Estilo.menor, color = color.muted)
                }
                BotonIcono(Iconos.cierra, "Quitar: $que", tinta = color.muted) { quita(x.id) }
            }
            if (i != suyos.lastIndex) Linea()
        }
    }
}

private fun LazyListScope.rechazadas(suyas: List<Rechazada>, cartera: Cartera, corrige: (String) -> Unit, haz: (suspend () -> Unit) -> Unit) {
    if (suyas.isEmpty()) return
    item("titulo r", "titulo") { Cabecera("No se ha guardado") }
    itemsIndexed(suyas, { _, r -> "r ${r.clave}" }, { _, _ -> "rechazada" }) { i, r ->
        Column(Modifier.seMueve(this)) {
            // El activo ya no está: repetirla no serviría de nada.
            if (r.codigo == Cartera.NO_ESTA || r.campo == Cartera.SU_ACTIVO) NoQuerida(cartera.texto(r), r.motivo) { Botones { Boton("Vale") { haz { cartera.descarta(r.clave) } } } }
            // Lo que no se sabe si llegó solo puede salir como estaba.
            else NoQuerida(
                cartera.texto(r), r.motivo, { haz { cartera.reintenta(r.clave) } }, { haz { cartera.descarta(r.clave) } },
                cambia = { corrige(r.clave) }.takeIf { !r.enDuda && cartera.operacion(r) != null },
            )
            if (i != suyas.lastIndex) Linea()
        }
    }
}
