package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.DossierCandidatura
import io.github.odps.homeserver.nucleo.DossierInicio
import io.github.odps.homeserver.nucleo.DossierOferta
import io.github.odps.homeserver.nucleo.DossierRequisito
import io.github.odps.homeserver.ui.cubreDossier
import io.github.odps.homeserver.ui.faseDossier
import io.github.odps.homeserver.ui.ficheroDossier
import io.github.odps.homeserver.ui.fraseDossier
import io.github.odps.homeserver.ui.gruposDossier
import io.github.odps.homeserver.ui.movidaDossier
import io.github.odps.homeserver.ui.plazoDossier
import io.github.odps.homeserver.ui.puestoDossier
import io.github.odps.homeserver.ui.requisitoDossier
import io.github.odps.homeserver.ui.sitioDossier
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class DossierTextosTest {
    private val hoy = LocalDate.parse("2026-12-29")
    private fun con(vararg estados: String) = estados.mapIndexed { i, e -> DossierCandidatura("$i", estado = e) }

    @Test fun `por estados, primero lo que esta mas cerca, y uno nuevo no se pierde`() {
        val todas = con("draft", "sent", "rejected", "interview", "sent", "ghosted", "no_response")
        assertEquals(
            listOf("En entrevistas" to 1, "Enviadas" to 2, "Borradores" to 1, "ghosted" to 1),
            gruposDossier(todas, true).map { it.first to it.second.size },
        )
        assertEquals(listOf("Sin respuesta", "Rechazadas"), gruposDossier(todas, false).map { it.first })
    }

    @Test fun `la frase dice lo que esta mas cerca`() {
        fun frase(vararg e: String, ofertas: Int = 0) = fraseDossier(DossierInicio(con(*e), ofertas = List(ofertas) { DossierOferta("o$it") }))
        assertEquals("Una entrevista en marcha", frase("sent", "interview", "draft"))
        assertEquals("2 enviadas, a la espera", frase("sent", "sent", "rejected", ofertas = 3))
        assertEquals("3 ofertas por validar", frase("draft", ofertas = 3))
        assertEquals("Nada en marcha", frase("rejected", "declined"))
        assertEquals("Nada en marcha", fraseDossier(DossierInicio()))
    }

    @Test fun `las fechas`() {
        assertEquals(listOf("hoy", "ayer", "hace 9 días", "2 nov", "", "pronto"), listOf("2026-12-29", "2026-12-28", "2026-12-20", "2026-11-02", "", "pronto").map { movidaDossier(it, hoy) })
        assertEquals("El plazo acaba mañana", plazoDossier("2026-12-30", hoy))
        assertEquals("Plazo hasta el 10 ene", plazoDossier("2027-01-10", hoy))
        assertEquals("El plazo acabó el 2 dic", plazoDossier("2026-12-02", hoy))
        assertNull(plazoDossier(null, hoy))
        assertNull(plazoDossier("cuando sea", hoy))
    }

    @Test fun `lo demas`() {
        assertEquals("Sin título", puestoDossier("", " "))
        assertEquals("Otra", puestoDossier("", "Otra"))
        assertEquals("Falta algo que contestar en la web", faseDossier(DossierOferta("a", fase = "needs-you")))
        assertNull(faseDossier(DossierOferta("a", fase = "otra")))
        val pide = listOf(DossierRequisito("a", "covered", true, "Cuatro años"), DossierRequisito("b", "partial"), DossierRequisito("c", "gap"))
        assertEquals("Cubres 1 de 3, y 1 a medias", cubreDossier(pide))
        assertEquals(listOf("Imprescindible · Lo cubres · Cuatro años", "A medias", "No sale en tu perfil"), pide.map(::requisitoDossier))
        assertEquals("empleo.example", sitioDossier("https://www.empleo.example/1?a=b"))
        assertEquals("trampa.example", sitioDossier("https://empleo.example@trampa.example/a|b c"))
        assertNull(sitioDossier("no es una dirección"))
        assertNull(sitioDossier("intent://empleo.example/1"))
        assertEquals("Currículum - Ejemplo S L.pdf", ficheroDossier("resume", "../Ejemplo S. L."))
        assertEquals("Carta.pdf", ficheroDossier("letter", ""))
    }
}
