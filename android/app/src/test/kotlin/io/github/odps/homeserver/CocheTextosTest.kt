package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.CocheApunte
import io.github.odps.homeserver.nucleo.CocheGasolineras
import io.github.odps.homeserver.nucleo.CocheHecho
import io.github.odps.homeserver.nucleo.CocheMes
import io.github.odps.homeserver.nucleo.CocheQueda
import io.github.odps.homeserver.nucleo.CocheRepostaje
import io.github.odps.homeserver.nucleo.CocheTarea
import io.github.odps.homeserver.nucleo.CocheVehiculo
import io.github.odps.homeserver.ui.cocheCuando
import io.github.odps.homeserver.ui.cocheDeCuando
import io.github.odps.homeserver.ui.cocheDeDonde
import io.github.odps.homeserver.ui.cocheEnCorto
import io.github.odps.homeserver.ui.cocheEuros
import io.github.odps.homeserver.ui.cocheHaSalido
import io.github.odps.homeserver.ui.cocheHechaDicho
import io.github.odps.homeserver.ui.cocheInicial
import io.github.odps.homeserver.ui.cocheMes
import io.github.odps.homeserver.ui.cocheSinPartir
import java.time.Instant
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Test

class CocheTextosTest {
    private val hoy = LocalDate.of(2026, 11, 6)

    @Test
    fun `cuando toca cada cosa`() {
        fun de(dias: Long?, km: Int? = null) = cocheCuando(CocheTarea("a", nombre = "ITV", dia = dias?.let(hoy::plusDays), km = km), 44_000, hoy)
        assertEquals(listOf("Vence hoy"), de(0))
        assertEquals(listOf("Vence mañana"), de(1))
        assertEquals(listOf("El 9 dic, en 33 días"), de(33))
        assertEquals(listOf("El 15 mar 2027, en 4 meses"), de(129))
        assertEquals(listOf("El 7 nov 2033, en 7 años"), de(7 * 365 + 3))
        assertEquals(listOf("Venció el 20 oct, hace 17 días", "A los 45.600 km, faltan ≈ 1.600"), de(-17, 45_600))
        assertEquals(listOf("Tocaba a los 43.000 km"), de(null, 43_000))
        assertEquals(listOf("Sin fecha"), de(null))
        fun corto(dias: Long?, km: Int? = null) = cocheEnCorto(CocheTarea("a", nombre = "ITV", dia = dias?.let(hoy::plusDays), km = km), 44_000, hoy)
        assertEquals(
            listOf("Venció hace 5 días", "Venció ayer", "Vence hoy", "Vence mañana", "En 9 días", "Faltan ≈ 1.600 km", "Tocaba a los 43.000 km", "Sin fecha"),
            listOf(corto(-5), corto(-1), corto(0), corto(1), corto(9), corto(null, 45_600), corto(null, 43_000), corto(null)),
        )
        val hecha = CocheTarea("a", nombre = "ITV", dia = hoy.plusYears(1), hecha = CocheHecho(hoy.minusDays(1)))
        assertEquals(listOf("Hecho el 5 nov · por mandar", "La próxima, el 6 nov 2027"), cocheCuando(hecha, 0, hoy))
    }

    @Test
    fun `primero lo que aprieta`() {
        fun de(dias: Long, pronto: Long, vencida: Long) = cocheCuando(
            CocheTarea("a", nombre = "Aceite", dia = hoy.plusDays(dias), km = 43_000, prontoDesde = hoy.plusDays(pronto), vencidaDesde = hoy.plusDays(vencida)), 44_000, hoy,
        ).first()
        assertEquals("Tocaba a los 43.000 km", de(129, -9, 0)) // vencida por km: la fecha queda lejos
        assertEquals("Tocaba a los 43.000 km", de(129, 0, 5))
        assertEquals("Venció el 20 oct, hace 17 días", de(-17, -47, -16))
        assertEquals("El 26 nov, en 20 días", de(20, -10, 5))
    }

    @Test
    fun `de donde salen los km`() {
        val c = CocheVehiculo("a", "Ibiza", ultimoKm = 43_980, ultimoDia = LocalDate.of(2026, 10, 3), kmAlDia = 40.17)
        assertEquals("Estimados: unos 40 al día desde los 43.980 apuntados el 3 oct", cocheDeDonde(c, hoy))
        assertEquals("Apuntados el 3 oct", cocheDeDonde(c.copy(kmAlDia = null), hoy))
        assertEquals("Apuntados hoy", cocheDeDonde(c.copy(ultimoDia = hoy), hoy))
    }

    @Test
    fun `lo que se dice al apuntar`() {
        val a = CocheApunte("a", hoy, 44_590, 37.2, 5353)
        val r = CocheRepostaje("r", hoy, 44_590, 37.2, 1.439, 5353, consumo = 6.1)
        assertEquals("6,1 l/100 km · 1,439 €/l", cocheHaSalido(CocheQueda.Bien(r), a, "l"))
        assertEquals("Apuntado: 1,439 €/l", cocheHaSalido(CocheQueda.Bien(r.copy(consumo = null)), a, "l"))
        assertEquals("Apuntado: 1,439 €/kWh. El consumo, en cuanto llegue a tu servidor.", cocheHaSalido(CocheQueda.Espera, a, "kWh"))
        val t = CocheTarea("t", nombre = "ITV", dia = LocalDate.of(2028, 11, 6), km = 60_000)
        assertEquals("ITV: hecho. La próxima, el 6 nov 2028 o a los 60.000 km.", cocheHechaDicho(CocheQueda.Bien(t), "ITV", hoy))
        assertEquals("ITV: hecho, y sin próxima fecha.", cocheHechaDicho(CocheQueda.Bien(t.copy(dia = null, km = null)), "ITV", hoy))
    }

    @Test
    fun `los meses y los precios dicen de cuando son`() {
        assertEquals(listOf("Este mes", "Octubre", "Diciembre de 2025"), listOf("2026-11", "2026-10", "2025-12").map { cocheMes(CocheMes(it), hoy) })
        assertEquals("D", cocheInicial(CocheMes("2025-12")))
        assertEquals("1.110,50 €", cocheEuros(111_050))
        fun de(t: String) = cocheDeCuando(CocheGasolineras("Valencia", "Gasolina 95 E5", Instant.parse(t)), hoy)
        assertEquals("Precios de hoy" to false, de("2026-11-05T23:30:00Z")) // en Madrid ya es 6
        assertEquals("Precios del 3 nov, hace 3 días: pueden haber cambiado" to true, de("2026-11-03T10:00:00Z"))
    }

    @Test
    fun `un numero no se separa de lo que cuenta`() =
        assertEquals("A los 97.000\u00a0km, faltan ≈\u00a02.266", cocheSinPartir("A los 97.000 km, faltan ≈ 2.266"))
}
