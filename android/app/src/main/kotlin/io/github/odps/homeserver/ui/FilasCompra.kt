package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.Cosa
import io.github.odps.homeserver.nucleo.Lista
import io.github.odps.homeserver.nucleo.SeAcaba
import io.github.odps.homeserver.nucleo.SinJuntar

// Cómo se cuenta la lista de la compra, en la pantalla y en el widget.

/** Las que hay en [abajo], al final. Lo recién tachado aún no está, para que no se mueva bajo el dedo. */
fun colocadas(cosas: List<Cosa>, abajo: Set<String>): List<Cosa> = cosas.sortedBy { it.id in abajo }

fun porComprar(faltan: Int, enElCarro: Int) = when {
    faltan > 0 -> "$faltan por comprar"
    enElCarro > 0 -> "Todo en el carro"
    else -> "Nada por comprar"
}

fun quedan(n: Int) = if (n == 1) "Queda 1 cosa: se queda en la lista." else "Quedan $n cosas: se quedan en la lista."

/** Al acabar con todo comprado. */
fun finDeLaCompra(n: Int) = when {
    n <= 1 -> "Una sola cosa, y hecha. Así da gusto."
    n < 15 -> "$n cosas en el carro y ninguna en el tintero."
    else -> "$n cosas, y no falta ninguna. Lo difícil será colocarlas en casa."
}

fun cadaCuanto(s: SeAcaba): String {
    fun dias(n: Int) = if (n == 1) "1 día" else "$n días"
    return "Cada ${dias(s.cada)} · la última, hace ${dias(s.hace)}"
}

/** «Leche, 1 l (de pueblo)»: lo que ya estaba, como está. */
fun yaEstaba(c: Cosa) = listOfNotNull(c.nombre.mayuscula(), c.cantidad).joinToString(", ") + c.nota?.let { " ($it)" }.orEmpty()

/** Lo que se apuntó y no se ha podido juntar. */
fun noJuntado(que: List<SinJuntar>) = "No se ha añadido: " + que.flatMap { listOfNotNull(it.cantidad, it.nota) }.distinct().joinToString(", ") + "."

/** Una fila del widget. */
sealed interface FilaWidget {
    data class Titulo(val texto: String) : FilaWidget
    data class Falta(val id: String, val nombre: String, val cantidad: String?, val nota: String?) : FilaWidget

    /** Las que no caben: todas viajan juntas a la pantalla de inicio, y Android pone un tope. */
    data class Mas(val cuantas: Int) : FilaWidget
}

/** Lo que falta, por secciones. */
fun filasWidget(v: Lista, tope: Int = 100): List<FilaWidget> {
    val grupos = listOf("Por mandar" to v.porMandar.filter { !it.hecha && it.motivo == null }.map { FilaWidget.Falta(it.id, it.texto, null, null) }) +
        v.secciones.map { s -> s.nombre to s.cosas.filter { !it.hecha }.map { FilaWidget.Falta(it.id, it.nombre.mayuscula(), it.cantidad, it.nota) } }
    var caben = tope
    val filas = grupos.flatMap { (titulo, cosas) ->
        val estas = cosas.take(caben)
        caben -= estas.size
        if (estas.isEmpty()) emptyList() else listOf(FilaWidget.Titulo(titulo)) + estas
    }
    val sobran = grupos.sumOf { it.second.size } - tope
    return if (sobran > 0) filas + FilaWidget.Mas(sobran) else filas
}
