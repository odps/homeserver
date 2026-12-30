package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.EntrenoEjercicio
import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoPlan
import io.github.odps.homeserver.nucleo.EntrenoRutina
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.EntrenoSesion
import io.github.odps.homeserver.nucleo.EntrenoTipo
import io.github.odps.homeserver.ui.ajuste
import io.github.odps.homeserver.ui.cambioEntreno
import io.github.odps.homeserver.ui.conComas
import io.github.odps.homeserver.ui.cuentaAtras
import io.github.odps.homeserver.ui.diaEntreno
import io.github.odps.homeserver.ui.duraEntreno
import io.github.odps.homeserver.ui.faltaEntreno
import io.github.odps.homeserver.ui.hechasDe
import io.github.odps.homeserver.ui.leeNumEntreno
import io.github.odps.homeserver.ui.masPeso
import io.github.odps.homeserver.ui.menosPeso
import io.github.odps.homeserver.ui.minutosEntreno
import io.github.odps.homeserver.ui.numEntreno
import io.github.odps.homeserver.ui.propuestaEntreno
import io.github.odps.homeserver.ui.rutinaAhora
import io.github.odps.homeserver.ui.sinPartir
import io.github.odps.homeserver.ui.textoSerie
import io.github.odps.homeserver.ui.tipo
import io.github.odps.homeserver.ui.ultimaEntreno
import java.time.Instant
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class FilasEntrenoTest {
    private val hoy = LocalDate.parse("2026-11-03") // martes
    private fun plan(clave: String, series: Int = 2) =
        EntrenoPlan(clave, clave, series = series, propuesta = EntrenoSerie(repes = 6, kg = 62.5, rir = 2), descanso = 120)

    private val empuje = EntrenoRutina("e", "Empuje", listOf(2), listOf(plan("banca"), plan("militar", 3)))
    private val tiron = EntrenoRutina("t", "Tirón", emptyList(), listOf(plan("remo")))
    private fun v(vararg hechas: Pair<String, Int>) = EntrenoHoy(
        "$hoy", rutinas = listOf(tiron, empuje),
        sesion = if (hechas.isEmpty()) null else EntrenoSesion(
            "$hoy", Instant.EPOCH, ejercicios = hechas.map { (k, n) -> EntrenoEjercicio(k, k, series = List(n) { EntrenoSerie("$k$it", repes = 6) }) },
        ),
    )

    @Test fun `una serie se cuenta en una linea`() {
        assertEquals("6 × 62,5 kg · RIR 2", textoSerie(EntrenoSerie(repes = 6, kg = 62.5, rir = 2)))
        assertEquals("12 reps", textoSerie(EntrenoSerie(repes = 12)))
        assertEquals("40 s · 10 kg", textoSerie(EntrenoSerie(segundos = 40, kg = 10.0)))
        assertEquals("25 m · 22 kg por lado", textoSerie(EntrenoSerie(metros = 25.0, kg = 22.0), porLado = true))
        assertEquals("3×6 · 62,5 kg · RIR 2", conComas("3×6 · 62.5 kg · RIR 2"))
        assertEquals("sube a 62,5 kg y vuelve a 6. Luego", conComas("sube a 62.5 kg y vuelve a 6. Luego"))
        assertEquals(listOf("60", "100", "78,4"), listOf(60.0, 100.0, 78.4).map(::numEntreno))
    }

    @Test fun `los numeros se escriben con coma o con punto`() {
        assertEquals(listOf(62.5, 62.5, 60.0, null, null, null), listOf("62,5", " 62.5 ", "60", "", "-3", "NaN").map(::leeNumEntreno))
    }

    @Test fun `el peso sube y baja de disco en disco`() {
        assertEquals(listOf(1.0, 10.0, 12.5, 65.0), listOf(0.0, 9.0, 10.0, 62.5).map(::masPeso))
        assertEquals(listOf(0.0, 0.0, 9.0, 10.0, 60.0), listOf(0.0, .5, 10.0, 12.5, 62.5).map(::menosPeso))
    }

    @Test fun `la siguiente serie sigue con el peso que se ha puesto hoy`() {
        val p = plan("banca")
        assertEquals(EntrenoSerie(repes = 6, kg = 62.5, rir = 2), propuestaEntreno(p, null).serie(EntrenoTipo.REPES))
        assertEquals(EntrenoSerie(repes = 6, kg = 60.0, rir = 2), propuestaEntreno(p, EntrenoSerie(repes = 4, kg = 60.0, rir = 0)).serie(EntrenoTipo.REPES))
        // Al corregir se cambia el campo que trae la serie, y solo queda ese.
        val s = EntrenoSerie("a", segundos = 40)
        assertEquals(EntrenoSerie("a", segundos = 45), s.ajuste().copy(cantidad = 45.0).serie(s.tipo(EntrenoTipo.REPES), s))
    }

    @Test fun `la que se deshace es la que se ha apuntado aqui, aunque detras venga otra`() {
        val hechas = listOf("mia", "de-talia").map { EntrenoSerie(it, repes = 6) }
        assertEquals("mia", ultimaEntreno(hechas, "mia")!!.id)
        assertEquals("de-talia", ultimaEntreno(hechas, "ya-quitada")!!.id)
        assertNull(ultimaEntreno(emptyList(), "mia"))
    }

    @Test fun `la rutina es la que toca, la elegida o la que se ha empezado`() {
        assertEquals("e", rutinaAhora(v(), null, hoy)!!.id)
        assertEquals("t", rutinaAhora(v(), "t", hoy)!!.id)
        assertEquals("t", rutinaAhora(v("remo" to 1), null, hoy)!!.id)
        assertEquals("e", rutinaAhora(v("remo" to 1, "banca" to 1), null, hoy)!!.id)
        assertNull(rutinaAhora(EntrenoHoy("$hoy"), null, hoy))
        assertEquals("t", rutinaAhora(v("banca" to 1), "t", hoy)!!.id) // en la que se ha entrado
    }

    @Test fun `lo que falta empieza por donde se va y da la vuelta`() {
        assertEquals(0, faltaEntreno(empuje, v()))
        assertEquals(1, faltaEntreno(empuje, v("banca" to 2), 0))
        assertEquals(0, faltaEntreno(empuje, v("militar" to 3), 1))
        assertNull(faltaEntreno(empuje, v("banca" to 4, "militar" to 3)))
        assertEquals(3, hechasDe(empuje, v("banca" to 4, "militar" to 1)))
    }

    @Test fun `tiempos y dias`() {
        assertEquals(15, minutosEntreno(empuje))
        assertEquals("48 min", duraEntreno(Instant.EPOCH, Instant.ofEpochSecond(48 * 60 + 30)))
        assertEquals("1 h 12 min", duraEntreno(Instant.EPOCH, Instant.ofEpochSecond(72 * 60)))
        assertEquals("1 h", duraEntreno(Instant.EPOCH, Instant.ofEpochSecond(3600)))
        assertEquals(listOf("2:30", "1:00", "0:01", "0:00", "0:00"), listOf(150_000L, 59_001, 1, 0, -5000).map(::cuentaAtras))
        assertEquals(listOf("hoy", "ayer", "27 oct"), listOf("2026-11-03", "2026-11-02", "2026-10-27").map { diaEntreno(it, hoy) })
        assertEquals(listOf("+0,3", "−0,6", "igual"), listOf(.3, -.6, 0.0).map(::cambioEntreno))
    }

    @Test
    fun `una linea solo se parte por sus puntos`() = assertEquals("8\u00a0×\u00a075\u00a0kg · RIR\u00a02", sinPartir("8 × 75 kg · RIR 2"))
}
