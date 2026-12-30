package io.github.odps.homeserver

import io.github.odps.homeserver.ui.deCuando
import io.github.odps.homeserver.ui.diaCercano
import io.github.odps.homeserver.ui.diaLargo
import io.github.odps.homeserver.ui.hace
import io.github.odps.homeserver.ui.partePalabra
import io.github.odps.homeserver.ui.puntosPegados
import io.github.odps.homeserver.ui.saludo
import io.github.odps.homeserver.ui.tambien
import io.github.odps.homeserver.ui.vuelveA
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZonedDateTime
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class TextosTest {
    private val ahora = ZonedDateTime.of(2026, 12, 28, 18, 0, 0, 0, ZoneId.of("Europe/Madrid"))

    @Test
    fun `de cuando es lo que se ve sin red`() {
        fun de(z: ZonedDateTime) = deCuando(z.toInstant(), ahora)
        assertEquals("De esta mañana a las 6:02", de(ahora.withHour(6).withMinute(2)))
        assertEquals("De esta madrugada a la 1:30", de(ahora.withHour(1).withMinute(30)))
        assertEquals("De esta tarde a las 17:59", de(ahora.minusMinutes(1)))
        assertEquals("De ayer a las 18:00", de(ahora.minusDays(1)))
        assertEquals("Del viernes, 25 de diciembre a las 18:00", de(ahora.minusDays(3)))
        assertEquals("esta mañana a las 6:02", cuandoFue(ahora.withHour(6).withMinute(2).toInstant(), ahora))
        assertEquals("el viernes, 25 de diciembre a las 18:00", cuandoFue(ahora.minusDays(3).toInstant(), ahora))
    }

    @Test
    fun `hace cuanto`() {
        fun hace(z: ZonedDateTime) = hace(z.toInstant(), ahora.toInstant())
        assertEquals("ahora mismo", hace(ahora))
        assertEquals("ahora mismo", hace(ahora.plusMinutes(5))) // relojes que no casan
        assertEquals("hace 20 min", hace(ahora.minusMinutes(20)))
        assertEquals("hace 3 h", hace(ahora.minusHours(3)))
        assertEquals("ayer", hace(ahora.minusHours(30)))
        assertEquals("hace 3 días", hace(ahora.minusDays(3)))
    }

    @Test
    fun `cuando vuelve uno pospuesto`() {
        fun vuelve(z: ZonedDateTime) = vuelveA(z.toInstant(), ahora)
        assertEquals("Vuelve a las 18:30", vuelve(ahora.plusMinutes(30)))
        assertEquals("Vuelve mañana a las 9:00", vuelve(ahora.plusDays(1).withHour(9)))
        assertEquals("Vuelve mañana a la 1:15", vuelve(ahora.plusDays(1).withHour(1).withMinute(15)))
        assertEquals("Vuelve el viernes, 1 de enero a las 18:00", vuelve(ahora.plusDays(4)))
    }

    @Test
    fun `los dias`() {
        val hoy = ahora.toLocalDate()
        assertEquals("Lunes, 28 de diciembre", diaLargo("2026-12-28"))
        assertEquals("otra cosa", diaLargo("otra cosa"))
        assertEquals(listOf("Hoy", "Ayer", "Sábado, 26 de diciembre"), (0L..2).map { diaCercano(hoy.minusDays(it), hoy) })
        assertEquals("Buenas noches", saludo(ahora.withHour(2)))
        assertEquals("Lunes, 1 de enero", diaLargo(LocalDate.of(2024, 1, 1)))
    }

    @Test
    fun `la tarea de la mañana es siempre a las seis y media`() {
        val manana = LocalDate.of(2026, 12, 29).atTime(6, 30).atZone(ahora.zone)
        assertEquals(manana, proxima(ahora))
        assertEquals(manana, proxima(manana.minusMinutes(1)))
        assertEquals(manana.plusDays(1), proxima(manana))
        assertEquals(manana.plusDays(1), proxima(manana.plusHours(7))) // aunque hoy saliera tarde
        // El día del cambio de hora, también.
        assertEquals(6, proxima(ZonedDateTime.of(2027, 3, 27, 13, 0, 0, 0, ahora.zone)).hour)
    }

    @Test
    fun `cuando es de noche`() {
        fun a(h: Int, m: Int) = deNoche(java.time.LocalTime.of(h, m))
        assertEquals(listOf(false, true, true, true, false), listOf(a(22, 59), a(23, 0), a(0, 0), a(7, 59), a(8, 0)))
    }

    @Test
    fun `la que no dice nada solo calla lo que ya anunciaba`() {
        val sono = ahora.toInstant()
        fun calla(s: Long) = yaHaSonado(sono.plusSeconds(s), sono.toEpochMilli())
        assertEquals(listOf(true, true, true, false, false), listOf(calla(-3600), calla(0), calla(3), calla(55), calla(1200)))
        assertEquals(false, yaHaSonado(sono, 0))
    }

    @Test
    fun `los otros medios`() {
        assertEquals("También en A", tambien(listOf("A")))
        assertEquals("También en A y B", tambien(listOf("A", "B")))
        assertEquals("También en A y 3 más", tambien(listOf("A", "B", "C", "D")))
    }

    @Test
    fun `el enlace de lo que se comparte`() {
        assertEquals("https://prueba.example/a?b=1", enlaceEn("Un titular https://prueba.example/a?b=1"))
        assertEquals("https://prueba.example/a", enlaceEn("Mira (https://prueba.example/a)."))
        assertEquals("HTTPS://prueba.example", enlaceEn("HTTPS://prueba.example"))
        assertEquals("https://prueba.example/Mercurio_(planeta)", enlaceEn("https://prueba.example/Mercurio_(planeta)"))
        assertEquals("https://prueba.example/Mercurio_(planeta)", enlaceEn("Mira (es https://prueba.example/Mercurio_(planeta)), y dime"))
        assertNull(enlaceEn("sin enlaces, ni file:///etc/hosts"))
    }

    @Test
    fun `los guiones solo si una palabra no cabe en su linea`() {
        val t = "Buenas tardes, Ana"
        assertEquals(false, partePalabra(t, listOf(7, 15, t.length)))
        assertEquals(true, partePalabra(t, listOf(10, t.length)))
        assertEquals(false, partePalabra("", listOf(0)))
    }

    @Test
    fun `una linea no empieza por el punto`() = assertEquals("Hoy\u00a0· media 70\u00a0· sube", puntosPegados("Hoy · media 70 · sube"))
}
