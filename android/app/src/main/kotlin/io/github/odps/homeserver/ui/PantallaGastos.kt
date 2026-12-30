package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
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
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.GastosMes
import io.github.odps.homeserver.nucleo.GastosMovimiento
import io.github.odps.homeserver.nucleo.GastosSuscripcion
import io.github.odps.homeserver.nucleo.GastosSuscripciones
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.cuentasGastos
import io.github.odps.homeserver.nucleo.enTexto
import io.github.odps.homeserver.nucleo.fichaGastosDe
import io.github.odps.homeserver.nucleo.sugerenciasGastos
import java.time.LocalDate
import java.time.YearMonth
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch

private const val HAY_QUE_BUSCAR = 8 // con menos, se ven de un vistazo

@Composable
fun PantallaGastos(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val g = nucleo.gastos
    val web = web(nucleo)
    val voz = LocalVoz.current
    val toque = LocalHapticFeedback.current
    val aqui = rememberCoroutineScope()
    val ahora = ahora()
    val hoy = ahora.toLocalDate()
    val actual = YearMonth.from(hoy)
    var otroMes by rememberSaveable { mutableStateOf<String?>(null) } // null: el de hoy, también si cambia
    val mes = otroMes?.let(YearMonth::parse) ?: actual
    val e = key(mes) { mira(g.meses["$mes"]) }
    val categorias = mira(g.categorias).valor?.todas.orEmpty()
    val subs = mira(g.suscripciones)
    AlVolverLaRed {
        coroutineScope {
            launch { g.meses["$mes"].refresca() }
            launch { g.categorias.refresca() }
            launch { g.suscripciones.refresca() }
        }
    }
    var enSuscripciones by rememberSaveable { mutableStateOf(false) }
    var hoja by rememberSaveable { mutableStateOf<String?>(null) } // cuál, y de qué: «m …», «s …» o «r …»
    var plegadas by rememberSaveable { mutableStateOf(true) }
    val filtro = rememberTextFieldState()
    var deLinea by rememberSaveable { mutableStateOf<String?>(null) } // la categoría que se ha tocado, mientras el filtro la diga
    val porMandar by g.porMandar.collectAsStateWithLifecycle()
    val rechazadas by g.rechazadas.collectAsStateWithLifecycle()
    val rechazos = remember(rechazadas) { rechazadas.map(g::mira) }
    val listaMes = rememberLazyListState()
    val listaSubs = rememberLazyListState()

    // Lo que se repite, de este mes y del anterior.
    val previo = "${actual.minusMonths(1)}"
    LaunchedEffect(actual) {
        g.meses["$actual"].loGuardado()
        g.trae(previo)
    }
    val este by g.meses["$actual"].estado.collectAsStateWithLifecycle()
    val pasado by g.meses[previo].estado.collectAsStateWithLifecycle()
    val elecciones = remember(este.valor, pasado.valor, categorias) {
        val dos = listOfNotNull(este.valor, pasado.valor)
        EleccionesGastos(categorias, cuentasGastos(dos), sugerenciasGastos(dos))
    }

    // En el ámbito de la app: no depende de seguir en la pantalla.
    fun haz(que: suspend () -> Unit) {
        app.ambito.launch { que() }
    }
    fun apunta(m: GastosMovimiento) {
        toque.performHapticFeedback(HapticFeedbackType.Confirm)
        enSuscripciones = false
        otroMes = m.mes.takeIf { it != "$actual" } // a la vista, vaya donde vaya
        filtro.clearText()
        listaMes.requestScrollToItem(0)
        haz { g.apunta(m)?.let { voz.di(trasApuntarGastos(it.categoria, it.queda)) } }
    }
    fun borra(m: GastosMovimiento) {
        haz { g.borra(m) }
        voz.di("${m.nombre}, borrado", "Deshacer", { haz { g.noBorres(m) } })
    }
    fun borra(s: GastosSuscripcion) {
        haz { g.borra(s) }
        voz.di("${s.nombre}, borrada. Lo ya cobrado se queda.", "Deshacer", { haz { g.noBorres(s) } })
    }
    fun cobra(s: GastosSuscripcion) {
        toque.performHapticFeedback(HapticFeedbackType.Confirm)
        haz { g.cobra(s) }
        voz.di("Cobro de ${s.nombre}, apuntado", "Deshacer", {
            haz { if (!g.noCobres(s)) voz.di("Ya se ha registrado. Para quitarlo, borra su gasto y corrige la fecha del próximo cobro.") }
        })
    }
    fun abre(s: GastosSuscripcion) {
        if (s.cobrando) voz.di("Su cobro aún no ha salido. Cuando salga, la podrás cambiar.") else hoja = "s ${s.id}"
    }
    val siNo = "Su cobro aún no ha salido. Prueba cuando salga."

    val estado = if (enSuscripciones) subs else e
    val anterior = estado.fallo == Fallo.ServidorAnterior && estado.de == null
    // Un mes que empieza sin red no tiene resumen: a cero, y no con las cifras del pasado.
    val v = if (e.de == null && mes == actual && e.fallo != null && !anterior && categorias.isNotEmpty()) (e.valor ?: GastosMes("$mes")).conPresupuestos(categorias) else e.valor
    val busca = "${filtro.text}"
    val quedan = remember(v?.movimientos, busca, deLinea) { buscaGastos(v?.movimientos.orEmpty(), busca, busca == deLinea) }
    Column(Modifier.fillMaxSize().imePadding()) {
        val viejo = estado.de?.takeIf { estado.fallo != null }?.let { deCuando(it, ahora) }
        AltoApp("Gastos", listOfNotNull(comoVa(g, estado), viejo).joinToString(" · "), vuelve, "Presupuestos, categorías y comparar meses") { web.abre(app = "gastos") }
        FlowRow(Modifier.padding(horizontal = Medida.s3).selectableGroup(), Arrangement.spacedBy(7.dp)) {
            Pildora("El mes", !enSuscripciones, papel = Role.Tab) { enSuscripciones = false }
            val tocan = subs.valor?.todas.orEmpty().count { it.proximo <= "$hoy" && !it.cobrando }
            Pildora(if (tocan > 0) "Suscripciones · $tocan por registrar" else "Suscripciones", enSuscripciones, papel = Role.Tab) { enSuscripciones = true }
        }
        Box(Modifier.weight(1f)) {
            Tirable({ if (enSuscripciones) g.suscripciones.refresca() else g.meses["$mes"].refresca() }, Modifier.fillMaxSize()) {
                DiceLoNoQuerido(rechazos.size, if (enSuscripciones) listaSubs else listaMes)
                key(enSuscripciones) { // dos listas, cada una por donde iba
                    LazyColumn(
                        Modifier.fillMaxSize(), if (enSuscripciones) listaSubs else listaMes,
                        contentPadding = PaddingValues(start = Medida.s3, end = Medida.s3, bottom = 104.dp), // el botón no tapa la última
                    ) {
                        val arriba: LazyListScope.() -> Unit = {
                            itemsIndexed(rechazos, { _, x -> "r ${x.r.clave}" }, { _, _ -> "rechazo" }) { _, x ->
                                val nombre = e.valor?.movimientos?.find { it.id == x.r.cosa }?.nombre ?: subs.valor?.todas?.find { it.id == x.r.cosa }?.nombre
                                RechazoGastos(
                                    x, nombre, hoy, Modifier.seMueve(this), { haz { if (!g.otraVez(x.r)) voz.di(siNo) } }, { haz { g.descarta(x.r.clave) } },
                                    { haz { g.ponLoMio(x.r) } }, { hoja = "r ${x.r.clave}" },
                                )
                            }
                        }
                        val falta: LazyListScope.(String) -> Unit = { que ->
                            when {
                                anterior -> item("anterior") { ServidorAnterior("gastos", web) }
                                estado.fallo != null && !estado.cargando -> item("mal") {
                                    Vacio(que, estado.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { if (enSuscripciones) g.suscripciones.refresca() else g.meses["$mes"].refresca() } }
                                }
                                else -> item("espera") { Esperando() }
                            }
                        }
                        if (enSuscripciones) {
                            arriba()
                            val suyas = subs.valor
                            if (suyas == null || subs.de == null && suyas.todas.isEmpty()) falta("Las suscripciones no han llegado")
                            else suscripciones(suyas, porMandar, hoy, ::cobra, ::abre)
                        } else {
                            item("mes") { MesGastos(v.takeIf { !anterior }, mes, hoy) { otroMes = "$it".takeIf { x -> x != "$actual" } } }
                            arriba()
                            if (v != null && e.de == null && e.fallo != null) item("solo") { Nota("De este mes solo se ve lo que has apuntado aquí. Lo demás llegará con la conexión.", Modifier.padding(top = Medida.s3)) }
                            if (v == null) falta("Este mes no está en el móvil")
                            else delMes(
                                v, plegadas, { plegadas = !plegadas }, busca, quedan, hoy, porMandar, { hoja = "m ${it.id}" }, { web.abre(app = "gastos") },
                                { nombre, donde ->
                                    filtro.setTextAndPlaceCursorAtEnd(nombre)
                                    deLinea = nombre
                                    aqui.launch { listaMes.animateScrollToItem(donde + rechazos.size) }
                                },
                            ) {
                                Campo("Buscar en lo apuntado", filtro, 60, "Concepto, categoría, cuenta…")
                                if (busca.isNotBlank()) Row(Modifier.fillMaxWidth().padding(top = Medida.s1), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
                                    val gastado = eurosGastos(quedan.filter { !it.ingreso }.sumOf { it.centimos })
                                    Text(if (quedan.isEmpty()) "Nada con eso" else "$gastado en ${quedan.size} de ${v.movimientos.size}", Modifier.weight(1f), style = Estilo.cuerpo, color = color.ink2)
                                    Boton("Ver todo") { filtro.clearText() }
                                }
                            }
                        }
                    }
                }
            }
            if (!anterior) Flotante(if (enSuscripciones) "Suscripción" else "Apuntar", Modifier.align(Alignment.BottomEnd).alPie().padding(Medida.s3)) { hoja = if (enSuscripciones) "s " else "m " }
        }
    }

    hoja?.let { cual ->
        key(cual) {
            // Como estaba al abrirla: si mientras tanto llega al servidor, o Android cierra la app, no se pierde lo que se escribe.
            val id = cual.drop(2)
            var no by remember { mutableStateOf(rechazos.find { it.r.clave == id }) }
            val abierta = rememberSaveable { (if (cual[0] == 's') subs.valor?.todas?.find { it.id == id } else e.valor?.movimientos?.find { it.id == id })?.enTexto().orEmpty() }
            val rechazo = no
            val mia = remember(rechazo) { rechazo?.mia ?: abierta.ifEmpty { null }?.let(::fichaGastosDe) }
            val cierra = { hoja = null }
            when {
                mia == null && id.isNotEmpty() -> LaunchedEffect(Unit) {
                    g.suscripciones.loGuardado() // lo rechazado puede no haberse leído aún del disco
                    no = g.rechazadas.value.find { it.clave == id }?.let(g::mira)
                    if (no?.mia == null) cierra() // ya no está
                }
                mia is GastosSuscripcion || cual[0] == 's' -> {
                    val s = mia as GastosSuscripcion?
                    HojaSuscripcionGastos(
                        s, rechazo?.r, hoy, elecciones, cierra,
                        guarda = { x -> haz { if (rechazo != null) { if (!g.corrige(rechazo.r, x)) voz.di(siNo) } else if (s == null) g.anade(x) else if (!g.corrige(s, x)) voz.di(siNo) } },
                        borra = if (s == null || rechazo != null) null else ({ borra(s) }), cobra = if (s == null || rechazo != null) null else ({ cobra(s) }),
                    )
                }
                else -> {
                    val m = mia as GastosMovimiento?
                    HojaMovimientoGastos(
                        m, rechazo?.r, hoy, elecciones, cierra,
                        guarda = { x -> if (rechazo != null) haz { g.corrige(rechazo.r, x) } else if (m == null) apunta(x) else haz { g.corrige(m, x) } },
                        borra = if (m == null || rechazo != null) null else ({ borra(m) }),
                    )
                }
            }
        }
    }
}

/** [filtra]: una categoría, y en qué sitio de la lista empieza lo apuntado, sin contar lo rechazado. */
private fun LazyListScope.delMes(
    v: GastosMes, plegadas: Boolean, pliega: () -> Unit, filtro: String, quedan: List<GastosMovimiento>, hoy: LocalDate, porMandar: Set<String>,
    abre: (GastosMovimiento) -> Unit, aLaWeb: () -> Unit, filtra: (String, Int) -> Unit, buscador: @Composable () -> Unit,
) {
    // Las que se han pasado, primero; las demás, como vienen: por lo gastado.
    val con = v.lineas.filter { it.presupuesto > 0 }.sortedByDescending { it.pasada }
    val sin = v.lineas.filter { it.presupuesto == 0L && it.gastado > 0 }
    // Con pocas y sin presupuestos no hay nada que plegar.
    val abiertas = !plegadas || con.isEmpty()
    val hasta = 1 + (if (con.isEmpty()) 0 else 1 + con.size) + (if (sin.isEmpty()) 0 else 1 + if (abiertas) sin.size else 0)
    if (con.isNotEmpty()) {
        item("s con", "seccion") { Cabecera("Presupuestos", Modifier.seMueve(this)) }
        itemsIndexed(con, { _, l -> "l ${l.id}" }, { _, _ -> "presupuesto" }) { _, l -> LineaGastos(l, Modifier.seMueve(this)) { filtra(l.nombre, hasta) } }
    }
    if (sin.isNotEmpty()) {
        item("s sin", "pliegue") {
            if (con.isEmpty()) Cabecera("Por categoría", Modifier.seMueve(this))
            else Row(
                Modifier.seMueve(this).fillMaxWidth().padding(top = Medida.s2).clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = if (plegadas) "Ver" else "Plegar", onClick = pliega).heightIn(min = Medida.tap),
                Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
            ) {
                Text("Sin presupuesto · ${eurosGastos(sin.sumOf { it.gastado })}", Modifier.weight(1f), style = Estilo.cuerpo, color = color.ink2)
                Icon(if (plegadas) Iconos.abre else Iconos.sigue, null, Modifier.size(20.dp * crece), color.muted)
            }
        }
        if (abiertas) itemsIndexed(sin, { _, l -> "l ${l.id}" }, { _, _ -> "linea" }) { _, l ->
            LineaGastos(l, Modifier.seMueve(this)) { filtra(l.nombre.ifEmpty { "Sin categoría" }, hasta) }
        }
    }
    if (v.movimientos.isEmpty()) {
        item("vacio") {
            Vacio("Nada apuntado", if (v.mes == "${YearMonth.from(hoy)}") "Apunta el primero con el botón de abajo. También se lo puedes decir a Talia: «he gastado 23 € en gasolina»." else "Este mes no tiene ni gastos ni ingresos.")
        }
        return
    }
    if (v.movimientos.size > HAY_QUE_BUSCAR || filtro.isNotBlank()) item("busca") { Column(Modifier.padding(top = 22.dp)) { buscador() } }
    quedan.groupBy { it.dia }.forEach { (dia, suyos) ->
        item("d $dia", "dia") { DiaGastos(dia, suyos.filter { !it.ingreso }.sumOf { it.centimos }, hoy, Modifier.seMueve(this)) }
        itemsIndexed(suyos, { _, m -> m.id }, { _, _ -> "movimiento" }) { i, m -> FilaGastos(m, m.id in porMandar, i == suyos.lastIndex, Modifier.seMueve(this)) { abre(m) } }
    }
    if (v.hayMas) item("mas") {
        Column(Modifier.padding(top = Medida.s3)) {
            Text("Hay más de este mes en la web.", style = Estilo.cuerpo, color = color.ink2)
            Botones { Boton("Abrir en la web", onClick = aLaWeb) }
        }
    }
}

private fun LazyListScope.suscripciones(v: GastosSuscripciones, porMandar: Set<String>, hoy: LocalDate, cobra: (GastosSuscripcion) -> Unit, abre: (GastosSuscripcion) -> Unit) {
    if (v.todas.isEmpty()) {
        item("vacio") { Vacio("Sin suscripciones", "Apunta lo que se cobra solo: plataformas, el gimnasio, el móvil, seguros… Verás lo que suman al mes y al año.") }
        return
    }
    item("cuestan") {
        Column(Modifier.fillMaxWidth().padding(top = Medida.s3)) {
            Etiqueta("Al mes, unos")
            CifraGastos(eurosGastos(v.alMes))
            Text("${eurosGastos(v.alAno)} al año", style = Estilo.cuerpo, color = color.ink2)
        }
    }
    item("s cobros", "seccion") { Cabecera("Próximos cobros") }
    itemsIndexed(v.todas, { _, s -> s.id }, { _, _ -> "suscripcion" }) { i, s ->
        SuscripcionGastos(s, s.id in porMandar, hoy, i == v.todas.lastIndex, Modifier.seMueve(this), { cobra(s) }) { abre(s) }
    }
}

/** Lo de cada día, bajo el pulgar. */
@Composable
private fun Flotante(texto: String, modifier: Modifier, toca: () -> Unit) {
    val forma = RoundedCornerShape(Medida.rL)
    Row(
        modifier.shadow(6.dp, forma).clip(forma).background(aspecto.accent).clickable(role = Role.Button, onClick = toca).heightIn(min = 56.dp).padding(horizontal = 20.dp),
        Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
    ) {
        Icon(Iconos.mas, null, Modifier.size(22.dp * crece), aspecto.accentInk)
        Text(texto, style = Estilo.boton, color = aspecto.accentInk)
    }
}
