package io.github.odps.homeserver.ui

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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.AlertDialog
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
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Cartera
import io.github.odps.homeserver.nucleo.CarteraActivo
import io.github.odps.homeserver.nucleo.CarteraAlerta
import io.github.odps.homeserver.nucleo.CarteraTodo
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.carteraDia
import io.github.odps.homeserver.nucleo.carteraEstado
import io.github.odps.homeserver.nucleo.carteraEuros
import io.github.odps.homeserver.nucleo.carteraPct
import io.github.odps.homeserver.nucleo.carteraPrecio
import io.github.odps.homeserver.nucleo.carteraPrecioDe
import io.github.odps.homeserver.nucleo.carteraPreciosDe
import java.time.ZonedDateTime
import kotlinx.coroutines.launch

private val loQueVale = TextStyle(fontFamily = FontFamily.SansSerif, fontWeight = FontWeight.SemiBold, letterSpacing = (-.035).em)

/**
 * De mirar: aquí no se compra, no se vende y no se aconseja. La huella y que no salga en capturas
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
                else -> "Alerta sin enviar: vigilará cuando llegue a tu servidor."
            },
        )
    }

    Column(Modifier.fillMaxSize()) {
        AltoApp("Cartera", comoVa(cartera, e).orEmpty(), vuelve, enLaWeb = "Apuntar operaciones, reparto e histórico") { web.abre(app = "cartera") }
        Linea()
        Tirable({ cartera.todo.refresca() }, Modifier.weight(1f)) {
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                rechazadas(rechazadas, cartera, ::haz)
                when {
                    v != null && e.de != null -> {
                        if (v.posiciones.isEmpty() && v.grafica.isEmpty()) item("nada") {
                            Vacio("Aún no hay nada", "Apunta tus compras en la web y aquí verás lo que valen.", boton = "Abrir en la web") { web.abre(app = "cartera") }
                        } else item("total") { Total(v, cuando, ahora) }
                        activos("Posiciones", "p", v.posiciones, v, cuando, ahora) { abierto = it }
                        activos("Seguidos", "s", v.seguidos, v, cuando, ahora) { abierto = it }
                        alertas(v, ahora) { quitando = it }
                    }
                    e.fallo == Fallo.ServidorAnterior -> item("anterior") { ServidorAnterior("cartera", web) }
                    e.fallo != null && !e.cargando -> item("mal") {
                        Vacio("La cartera no ha llegado", e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { cartera.todo.refresca() } }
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
            else HojaCartera(a, cuando, ahora, { abierto = null }) { porEncima, precio, cadaVez -> avisame(a, porEncima, precio, cadaVez) }
        }
    }
    quitando?.let { id ->
        key(id) {
            // También: si mientras se pregunta llega al servidor, cambia de id, y quitarla vale con el de antes.
            val a = remember { v.alertas.find { it.id == id } }
            if (a == null) LaunchedEffect(Unit) { quitando = null }
            else AlertDialog(
                onDismissRequest = { quitando = null },
                title = { Text("¿Quitar la alerta?") },
                text = { Text(a.texto) },
                confirmButton = {
                    Boton("Quitar", clase = Clase.PELIGRO) {
                        quitando = null
                        haz { cartera.quita(id) }
                    }
                },
                dismissButton = { Boton("Dejarla") { quitando = null } },
                shape = RoundedCornerShape(Medida.rL), containerColor = color.card, titleContentColor = color.ink, textContentColor = color.ink2,
            )
        }
    }
}

/** Lo que vale, de cuándo es y lo que ha cambiado. */
@Composable
private fun Total(v: CarteraTodo, cuando: String, ahora: ZonedDateTime) = Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s3)) {
    Column {
        // En una línea siempre: una cifra partida se lee mal.
        val vale = carteraEuros(v.vale)
        BasicText(
            vale, Modifier.semantics { heading(); contentDescription = "Tu cartera vale $vale" }, style = loQueVale.copy(color = color.ink),
            maxLines = 1, autoSize = TextAutoSize.StepBased(minFontSize = 12.sp, maxFontSize = 50.sp, stepSize = 1.sp),
        )
        carteraPreciosDe(v, ahora)?.let { Text(it, style = Estilo.cuerpo, color = color.ink2) }
    }
    Column {
        if (v.delDia != null || v.delDiaPct != null) CambioCartera(cuando.mayuscula(), v.delDia, v.delDiaPct)
        if (v.posiciones.isNotEmpty()) CambioCartera("Ganancia de lo que tienes", v.gana, v.ganaPct)
    }
    // Aquí, y no abajo: dicen que la cifra de arriba no está completa.
    v.avisos.forEach { Nota(it) }
    GraficaCartera(v.grafica, ahora)
}

@Composable
private fun CambioCartera(nombre: String, centimos: Long?, pct: Double?) = CifraCartera(
    nombre, listOfNotNull(centimos?.let { carteraEuros(it, signo = true) }, pct?.let(::carteraPct)).joinToString(" · "), tintaCartera(centimos?.toDouble() ?: pct ?: 0.0),
)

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
    val zona = Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = "Ver y poner una alerta", role = Role.Button, onClick = abre)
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
        BotonIcono(Iconos.cierra, "Quitar: ${a.texto}", tinta = color.muted, onClick = quita)
    }
}

private fun LazyListScope.rechazadas(suyas: List<Rechazada>, cartera: Cartera, haz: (suspend () -> Unit) -> Unit) {
    if (suyas.isEmpty()) return
    item("titulo r", "titulo") { Cabecera("No ha podido ser") }
    itemsIndexed(suyas, { _, r -> "r ${r.clave}" }, { _, _ -> "rechazada" }) { i, r ->
        Column(Modifier.seMueve(this)) {
            // El activo ya no está: repetirla no serviría de nada.
            if (r.codigo == Cartera.NO_ESTA) Column(Modifier.padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
                Text(cartera.texto(r), style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = color.ink)
                Text(r.motivo, style = Estilo.menor, color = color.danger)
                Boton("Entendido") { haz { cartera.descarta(r.clave) } }
            } else NoQuerida(cartera.texto(r), r.motivo, { haz { cartera.reintenta(r.clave) } }, { haz { cartera.descarta(r.clave) } })
            if (i != suyas.lastIndex) Linea()
        }
    }
}
