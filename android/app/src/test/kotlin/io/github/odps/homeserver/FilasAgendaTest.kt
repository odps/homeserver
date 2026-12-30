package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.AgendaCumple
import io.github.odps.homeserver.nucleo.AgendaEnvio
import io.github.odps.homeserver.nucleo.AgendaEscrito
import io.github.odps.homeserver.nucleo.AgendaFila
import io.github.odps.homeserver.nucleo.AgendaNo
import io.github.odps.homeserver.nucleo.AgendaSuceso
import io.github.odps.homeserver.nucleo.AgendaTarea
import io.github.odps.homeserver.nucleo.AgendaUnDia
import io.github.odps.homeserver.ui.celdaAgenda
import io.github.odps.homeserver.ui.cuandoAgenda
import io.github.odps.homeserver.ui.diaAgenda
import io.github.odps.homeserver.ui.envioAgenda
import io.github.odps.homeserver.ui.eraParaAgenda
import io.github.odps.homeserver.ui.libresAgenda
import io.github.odps.homeserver.ui.motivoAgenda
import io.github.odps.homeserver.ui.paraAgenda
import io.github.odps.homeserver.ui.pasaAAgenda
import io.github.odps.homeserver.ui.pasaAgenda
import io.github.odps.homeserver.ui.pieAgenda
import io.github.odps.homeserver.ui.semanaQueViene
import io.github.odps.homeserver.ui.TramoAgenda
import io.github.odps.homeserver.ui.tramosAgenda
import io.github.odps.homeserver.ui.vencidasAgenda
import io.github.odps.homeserver.ui.vencioAgenda
import io.github.odps.homeserver.ui.vieneAgenda
import java.time.LocalDate
import java.time.LocalDateTime
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class FilasAgendaTest {
    private val hoy = LocalDate.parse("2026-11-02")
    private fun suceso(dia: String, ultimo: String? = null, de: String? = null, a: String? = null) = AgendaSuceso("1", titulo = "x", dia = dia, ultimo = ultimo, empieza = de, acaba = a)
    private fun fila(s: AgendaSuceso, dia: String) = AgendaFila.Suceso("k", s, LocalDate.parse(dia))
    private fun dia(n: Long, vararg f: AgendaFila) = AgendaUnDia(hoy.plusDays(n), emptyList(), f.toList())

    @Test fun `los dias se dicen como se hablan`() {
        assertEquals(listOf("ayer", "hoy", "mañana", "el jueves 5", "el martes 1 de diciembre"), listOf(-1L, 0, 1, 3, 29).map { diaAgenda(hoy.plusDays(it), hoy) })
        assertEquals(listOf("Pasa a mañana", "Pasa al jueves 5"), listOf(1L, 3).map { pasaAAgenda(hoy.plusDays(it), hoy) })
        assertEquals(LocalDate.parse("2026-11-09"), semanaQueViene(hoy)) // hoy es lunes
    }

    @Test fun `lo que viene`() {
        val f = fila(suceso("2026-11-02", de = "13:00", a = "14:00"), "2026-11-02")
        assertEquals("A las 13:00, en\u00a02\u00a0h\u00a010\u00a0min", vieneAgenda(f, hoy, LocalDateTime.parse("2026-11-02T10:50:30")))
        assertEquals("A las 13:00, en\u00a01\u00a0min", vieneAgenda(f, hoy, LocalDateTime.parse("2026-11-02T12:59:30")))
        assertEquals("Mañana a la 1:00", vieneAgenda(fila(suceso("2026-11-03", de = "01:00"), "2026-11-03"), hoy.plusDays(1), hoy.atTime(20, 0)))
    }

    @Test fun `un evento, en su dia y en su ficha`() {
        val cena = suceso("2026-11-03", "2026-11-04", "22:00", "01:00")
        assertEquals("", pieAgenda(fila(cena, "2026-11-03")))
        assertEquals(listOf("Ahora, hasta mañana a la 1:00", "Ahora, hasta la 1:00"), listOf(3, 4).map { pasaAgenda(cena, hoy.withDayOfMonth(it)) })
        assertEquals("Hasta la 1:00", pieAgenda(fila(cena, "2026-11-04")))
        // El fin va en la columna de las horas, menos en una rutina, que es una línea y sin su dirección.
        val clase = suceso("2026-11-03", de = "10:00", a = "14:30").copy(lugar = "Calle de Ejemplo 3")
        assertEquals(listOf("Calle de Ejemplo 3", "Hasta las 14:30"), listOf(clase, clase.copy(rutina = true)).map { pieAgenda(fila(it, "2026-11-03")) })
        assertEquals("Martes 3 de noviembre, de 22:00 a 1:00", cuandoAgenda(cena))
        val viaje = suceso("2026-11-04", "2026-11-06")
        assertEquals("Día 2 de 3", pieAgenda(fila(viaje, "2026-11-05")))
        assertEquals("Del miércoles 4 de noviembre al viernes 6 de noviembre", cuandoAgenda(viaje))
        val curso = suceso("2026-11-04", "2026-11-06", "09:00", "14:00")
        assertEquals("Todo el día", pieAgenda(fila(curso, "2026-11-05")))
        assertEquals("Del miércoles 4 de noviembre a las 9:00 al viernes 6 de noviembre a las 14:00", cuandoAgenda(curso))
    }

    @Test fun `las tareas`() {
        assertEquals("Era para las 10:00", eraParaAgenda(AgendaTarea("1", titulo = "x", dia = "2026-11-02", hora = "10:00"), hoy))
        assertEquals("Era para el viernes 30 de octubre", eraParaAgenda(AgendaTarea("1", titulo = "x", dia = "2026-10-30"), hoy))
        assertEquals("Mañana a las 9:30", paraAgenda(AgendaTarea("1", titulo = "x", dia = "2026-11-03", hora = "09:30"), hoy))
        assertNull(paraAgenda(AgendaTarea("1", titulo = "x"), hoy))
        assertEquals(
            listOf("9:30", "ayer", "vie 30", "1 jul"),
            listOf("2026-11-02", "2026-11-01", "2026-10-30", "2026-07-01").map { vencioAgenda(AgendaTarea("1", titulo = "x", dia = it, hora = "09:30"), hoy) },
        )
        assertEquals(listOf("1 vencida", "2 vencidas"), listOf(1, 2).map(::vencidasAgenda))
    }

    @Test fun `en un choque se dice para cuando es ahora`() {
        fun no(otra: AgendaTarea) = AgendaNo("k", "task.update", "x", "Ahora es «x».", AgendaNo.Clase.CHOCA, AgendaEscrito("x"), null, otra)
        assertEquals("Ahora es «x». Mañana a las 9:30.", motivoAgenda(no(AgendaTarea("1", titulo = "x", dia = "2026-11-03", hora = "09:30")), hoy))
        assertEquals("Ahora es «x». Sin fecha.", motivoAgenda(no(AgendaTarea("1", titulo = "x")), hoy))
        assertEquals("Ahora es «x».", motivoAgenda(no(AgendaTarea("1", titulo = "x", hecha = true)), hoy))
        val evento = AgendaNo("k", "event.update", "x", "Ahora es «x».", AgendaNo.Clase.CHOCA, AgendaEscrito("x"), null, otro = suceso("2026-11-03", de = "09:30", a = "10:00"))
        assertEquals("Ahora es «x». Martes 3 de noviembre, de 9:30 a 10:00.", motivoAgenda(evento, hoy))
    }

    @Test fun `los dias libres van juntos`() {
        val algo = AgendaFila.Tarea("t", AgendaTarea("1", titulo = "x"))
        val t = tramosAgenda(listOf(dia(1), dia(2, algo), dia(3), dia(4), dia(5, algo), dia(6), dia(7), dia(8)))
        assertEquals(
            listOf("Mar 3: nada", "", "Jue 5 y vie 6: nada", "", "Del dom 8 al mar 10: nada"),
            t.map { if (it is TramoAgenda.Libres) libresAgenda(it) else "" },
        )
        assertEquals("hoy, lunes 2 de noviembre, 2 cosas", celdaAgenda(AgendaUnDia(hoy, listOf(AgendaCumple("Marcos")), listOf(algo)), hoy))
    }

    @Test fun `los envios`() {
        assertEquals("En reparto · Correos · llega hoy", envioAgenda(AgendaEnvio("Tienda", "Correos", "out_for_delivery", "2026-11-02"), hoy))
        assertEquals("En camino", envioAgenda(AgendaEnvio(null, "Correos", "algo_nuevo", "2026-10-30"), hoy))
    }
}
