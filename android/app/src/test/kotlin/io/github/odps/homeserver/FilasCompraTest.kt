package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.Cosa
import io.github.odps.homeserver.nucleo.Lista
import io.github.odps.homeserver.nucleo.PorMandar
import io.github.odps.homeserver.nucleo.SeAcaba
import io.github.odps.homeserver.nucleo.SeccionCompra
import io.github.odps.homeserver.nucleo.SinJuntar
import io.github.odps.homeserver.ui.FilaWidget
import io.github.odps.homeserver.ui.cadaCuanto
import io.github.odps.homeserver.ui.colocadas
import io.github.odps.homeserver.ui.filasWidget
import io.github.odps.homeserver.ui.finDeLaCompra
import io.github.odps.homeserver.ui.noJuntado
import io.github.odps.homeserver.ui.porComprar
import io.github.odps.homeserver.ui.quedan
import io.github.odps.homeserver.ui.yaEstaba
import org.junit.Assert.assertEquals
import org.junit.Test

class FilasCompraTest {
    @Test fun `lo que no se ha podido juntar`() {
        assertEquals("Leche, 1 l (de pueblo)", yaEstaba(Cosa("a", "leche", "1 l", "de pueblo")))
        assertEquals("Pan", yaEstaba(Cosa("b", "pan")))
        assertEquals("No se ha añadido: 3 cajas, integral.", noJuntado(listOf(SinJuntar("a", "3 cajas"), SinJuntar("a", "3 cajas", "integral"))))
    }

    private fun cosas(vararg n: String, hecha: Boolean = false) = n.map { Cosa(it, it, hecha = hecha) }
    private fun lista(vararg s: Pair<String, List<Cosa>>, sueltas: List<PorMandar> = emptyList()) =
        Lista(s.map { (n, c) -> SeccionCompra(n, n, c) }, porMandar = sueltas)

    private fun dicho(filas: List<FilaWidget>) = filas.map {
        when (it) {
            is FilaWidget.Titulo -> "# ${it.texto}"
            is FilaWidget.Falta -> it.nombre
            is FilaWidget.Mas -> "+${it.cuantas}"
        }
    }

    @Test
    fun `lo recien tachado no se mueve hasta que le toca`() {
        val c = cosas("leche", hecha = true) + cosas("huevos", "yogures")
        assertEquals(listOf("leche", "huevos", "yogures"), colocadas(c, emptySet()).map { it.id })
        assertEquals(listOf("huevos", "yogures", "leche"), colocadas(c, setOf("leche")).map { it.id })
    }

    @Test
    fun `el widget lleva solo lo que falta, y las secciones que tienen algo`() {
        val v = lista(
            "Fruta" to cosas("tomates") + cosas("peras", hecha = true), "Carne" to emptyList(), "Pan" to cosas("bollos", hecha = true),
            sueltas = listOf(PorMandar("1", "leche y pan"), PorMandar("2", "sal", hecha = true), PorMandar("3", "de más", motivo = "No.")),
        )
        assertEquals(listOf("# Por mandar", "leche y pan", "# Fruta", "Tomates"), dicho(filasWidget(v)))
        assertEquals(emptyList<FilaWidget>(), filasWidget(Lista()))
    }

    @Test
    fun `el widget corta una lista muy larga y lo dice`() {
        val v = lista("A" to cosas("a", "b"), "B" to cosas("c", "d"), "C" to cosas("e"))
        assertEquals(listOf("# A", "A", "B", "# B", "C", "+2"), dicho(filasWidget(v, tope = 3)))
        assertEquals(listOf("# A", "A", "B", "+3"), dicho(filasWidget(v, tope = 2)))
        assertEquals(5 + 3, filasWidget(v, tope = 5).size)
    }

    @Test
    fun `como se cuenta`() {
        assertEquals(listOf("3 por comprar", "Todo en el carro", "Nada por comprar"), listOf(porComprar(3, 1), porComprar(0, 2), porComprar(0, 0)))
        assertEquals("Queda 1 cosa: se queda en la lista.", quedan(1))
        assertEquals("Quedan 3 cosas: se quedan en la lista.", quedan(3))
        assertEquals("Cada 7 días · la última, hace 1 día", cadaCuanto(SeAcaba("café", 7, 1)))
        assertEquals("Una sola cosa, y hecha. Así da gusto.", finDeLaCompra(1))
    }
}
