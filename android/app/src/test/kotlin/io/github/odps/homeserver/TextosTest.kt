package io.github.odps.homeserver

import io.github.odps.homeserver.ui.deCuando
import io.github.odps.homeserver.ui.diaCercano
import io.github.odps.homeserver.ui.diaLargo
import io.github.odps.homeserver.ui.hace
import io.github.odps.homeserver.ui.saludo
import io.github.odps.homeserver.ui.tambien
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
}
