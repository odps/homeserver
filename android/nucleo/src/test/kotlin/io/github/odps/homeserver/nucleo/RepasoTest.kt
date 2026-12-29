package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Test

class RepasoTest {
    private val ahora = Instant.parse("2026-11-09T07:00:00Z")

    private fun aviso(id: String, haceMin: Long = 5, leido: Boolean = false, vuelve: Instant? = null) =
        Aviso(id, ahora - Duration.ofMinutes(haceMin), "Aviso", leido = leido, vuelve = vuelve)

    private fun Repaso.ids() = nuevos.map { it.id }

    @Test fun `lo nuevo sale una vez, lo mas viejo primero`() {
        val lista = listOf(aviso("b", 1), aviso("a", 9))
        val uno = repasa(lista, emptyMap(), ahora)
        assertEquals(listOf("a", "b"), uno.ids())
        assertEquals(emptyList<String>(), uno.quitar)
        val dos = repasa(lista, uno.vistos, ahora)
        assertEquals(emptyList<String>(), dos.ids() + dos.quitar)
        assertEquals(uno.vistos, dos.vistos)
    }

    @Test fun `ni los leidos, ni los pospuestos, ni los de hace mas de un dia`() {
        val lista = listOf(aviso("a", leido = true), aviso("b", leido = true, vuelve = ahora), aviso("c", 24 * 60), aviso("d", 24 * 60 - 1))
        assertEquals(listOf("d"), repasa(lista, emptyMap(), ahora).ids())
    }

    @Test fun `se quitan los leidos, los borrados y los pospuestos`() {
        val r = repasa(listOf(aviso("a"), aviso("b"), aviso("c"), aviso("d")), emptyMap(), ahora)
        val dos = repasa(listOf(aviso("a"), aviso("b", leido = true), aviso("c", leido = true, vuelve = ahora.plusSeconds(60))), r.vistos, ahora)
        assertEquals(emptyList<String>(), dos.ids())
        assertEquals(setOf("b", "c", "d"), dos.quitar.toSet())
    }

    @Test fun `uno pospuesto vuelve con otra hora y sale otra vez`() {
        val r = repasa(listOf(aviso("a", 60)), emptyMap(), ahora)
        val fuera = repasa(listOf(aviso("a", 60, leido = true, vuelve = ahora)), r.vistos, ahora)
        val vuelto = repasa(listOf(aviso("a", 0)), fuera.vistos, ahora)
        assertEquals(listOf("a"), vuelto.ids())
        assertEquals(emptyList<String>(), vuelto.quitar)
        assertEquals(emptyList<String>(), repasa(listOf(aviso("a", 0)), vuelto.vistos, ahora).ids())
    }

    @Test fun `la notificacion de hace dias se quita al leerlo, y luego se olvida`() {
        val lista = listOf(aviso("a"))
        val r = repasa(lista, emptyMap(), ahora)
        val luego = ahora + Duration.ofDays(3)
        val sigue = repasa(lista, r.vistos, luego)
        assertEquals(emptyList<String>(), sigue.ids() + sigue.quitar)
        val leido = repasa(listOf(aviso("a", leido = true)), sigue.vistos, luego)
        assertEquals(listOf("a"), leido.quitar)
        assertEquals(emptyMap<String, Instant>(), leido.vistos)
    }

    @Test fun `con el id vacio no hay aviso que contar`() {
        fun trae(s: String) = traeAviso(s.toByteArray())
        assertEquals(false, trae("""{"v":1,"id":""}"""))
        assertEquals(listOf(true, true, true, true), listOf("""{"v":1,"id":"a"}""", """{"v":2}""", "otra cosa", "").map(::trae))
    }
}
