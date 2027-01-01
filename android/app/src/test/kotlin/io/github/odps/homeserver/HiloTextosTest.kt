package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.HiloApartado
import io.github.odps.homeserver.nucleo.HiloDinero
import io.github.odps.homeserver.nucleo.HiloFuente
import io.github.odps.homeserver.nucleo.HiloLectura
import io.github.odps.homeserver.nucleo.HiloMadriguera
import io.github.odps.homeserver.nucleo.HiloPalabra
import io.github.odps.homeserver.nucleo.HiloParrafo
import io.github.odps.homeserver.nucleo.HiloPaso
import io.github.odps.homeserver.nucleo.HiloPuerta
import io.github.odps.homeserver.ui.AcentoHilo
import io.github.odps.homeserver.ui.FuenteHilo
import io.github.odps.homeserver.ui.TextoHilo
import io.github.odps.homeserver.ui.TrozoHilo
import io.github.odps.homeserver.ui.antesHilo
import io.github.odps.homeserver.ui.apuntadoHilo
import io.github.odps.homeserver.ui.buscaPalabraHilo
import io.github.odps.homeserver.ui.comoVaHilo
import io.github.odps.homeserver.ui.cuandoPuertaHilo
import io.github.odps.homeserver.ui.dichoHilo
import io.github.odps.homeserver.ui.fuentesHilo
import io.github.odps.homeserver.ui.gastadoHilo
import io.github.odps.homeserver.ui.malTopeHilo
import io.github.odps.homeserver.ui.pegaHilo
import io.github.odps.homeserver.ui.sinProbarHilo
import io.github.odps.homeserver.ui.topeHilo
import io.github.odps.homeserver.ui.trazandoHilo
import java.io.File
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class HiloTextosTest {
    private val hoy = LocalDate.parse("2026-12-09")

    /** Con los espacios que no se parten vistos como los demás. */
    private fun String.liso() = replace('\u00a0', ' ').replace("\u2060", "")

    @Test
    fun `el tope se explica con cuando vuelve`() {
        assertEquals("Este mes ya no se escribe más: has llegado a los 40 €. Se sigue el 1 de enero, o antes si subes el tope. Lo que ya está escrito se puede leer.", topeHilo(HiloDinero(40_00, 40_13, true), hoy).liso())
        assertEquals("Lo que queda este mes, 0,80 €, no llega para otra lectura. Se sigue el 1 de enero. Lo que ya está escrito se puede leer.", topeHilo(HiloDinero(100_00, 99_20, true), hoy).liso())
        assertEquals("Tienes el tope a 0 €, así que no se escribe nada más. Lo que ya está escrito se puede leer.", topeHilo(HiloDinero(0, 0, true), hoy).liso())
        assertEquals("Tienes el tope a 0 €, así que no se escribe nada más.", sinProbarHilo(HiloDinero(0, 5_00, true), hoy).liso())
        assertEquals(
            "Lo que queda este mes, 1,70 €, no llega para otra lectura. Se sigue el 1 de enero, o antes si subes el tope. Si esta ya estaba a medias y llega para lo que le falta, se acaba. Lo que ya está escrito se puede leer.",
            topeHilo(HiloDinero(40_00, 38_30, true), hoy, enCola = true).liso(),
        )
        assertEquals(topeHilo(HiloDinero(0, 0, true), hoy), topeHilo(HiloDinero(0, 0, true), hoy, enCola = true))
        assertEquals("Este mes llevas 12,40 €", gastadoHilo(HiloDinero(40_00, 12_40), hoy).first.liso())
        assertEquals("Este mes no has gastado nada", gastadoHilo(HiloDinero(40_00), hoy).first)
        assertEquals("No se escribe nada más", gastadoHilo(HiloDinero(0, 12_40, true), hoy).first)
    }

    @Test
    fun `una puerta no promete lo que el tope no deja escribir`() {
        fun cuando(d: HiloDinero, lista: Boolean = false) = cuandoPuertaHilo(HiloPuerta("p", lista = lista), d, hoy).liso()
        assertEquals("Lista en unos 25 minutos", cuando(HiloDinero(40_00, 12_40)))
        assertEquals("Ya está escrita", cuando(HiloDinero(0, 0, true), lista = true))
        assertEquals("Se escribirá el 1 de enero, o si subes el tope", cuando(HiloDinero(40_00, 39_00, true)))
        assertEquals("Se escribirá el 1 de enero", cuando(HiloDinero(100_00, 98_00))) // para la lectura llegaría; con su camino, no
        assertEquals("Con el tope a 0 € no se escribe", cuando(HiloDinero(0, 0, true)))
    }

    @Test
    fun `de un camino se dice si despues llega para su lectura`() {
        val llega = "Se está trazando el camino, de cinco a siete pasos, y después se escribe la primera lectura. En total, unos 25 minutos."
        val noLlega = "Se está trazando el camino, de cinco a siete pasos. Para escribir su primera lectura no llega lo que queda este mes."
        fun camino(como: String, d: HiloDinero) = trazandoHilo(HiloMadriguera("m", camino = como), d)
        assertEquals(llega, camino("queued", HiloDinero(40_00, 12_40)))
        assertEquals(noLlega, camino("queued", HiloDinero(40_00, 38_00)))
        assertEquals(llega, camino("writing", HiloDinero(40_00, 38_00)))
        assertEquals(noLlega, camino("writing", HiloDinero(40_00, 39_00, true)))
    }

    @Test
    fun `un tope que no vale se dice antes de mandarlo`() {
        listOf("0", "3", "40", "12,50", "100").forEach { assertNull(it, malTopeHilo(it)) }
        listOf("", " ", "2,99", "100,01", "1", "mucho", ",", ".", " , ").forEach { assertNotNull(it, malTopeHilo(it)) }
    }

    @Test
    fun `cada paso se dice con sus palabras`() {
        fun p(estado: String, escritura: String = "none", opinion: String = "", abierta: Boolean = false, minutos: Int = 0, antes: List<Int> = emptyList()) =
            comoVaHilo(HiloPaso("1", estado = estado, escritura = escritura, opinion = opinion, abierta = abierta, minutos = minutos, antes = antes), parado = false)
        assertEquals("Leída, y te gustó", p("read", opinion = "liked"))
        assertEquals("Leída: ya lo sabías", p("read", opinion = "known"))
        assertEquals("Lista para leer · 9 min", p("ready", minutos = 9))
        assertEquals("A medias · 9 min", p("ready", abierta = true, minutos = 9))
        assertEquals("Antes, esto: pasos 2 y 3", p("closed", antes = listOf(2, 3)))
        assertEquals("Todavía no", p("closed"))
        assertEquals("Escribiéndose", p("writing", "writing"))
        assertEquals("En la cola", p("queued", "queued"))
        assertEquals("Parado por el tope", comoVaHilo(HiloPaso("1", estado = "queued", escritura = "queued"), parado = true))
        assertEquals("pasos 1, 2 y 3", antesHilo(listOf(1, 2, 3)))
    }

    @Test
    fun `el dibujo se dice y la opinion se contesta`() {
        val pasos = listOf("read", "ready", "closed", "closed").map { HiloPaso(it, estado = it) }
        assertEquals("Un hilo de 4 pasos: 1 leído, 1 abierto y 2 que todavía no.", dichoHilo(pasos))
        assertEquals("Apuntado.", apuntadoHilo("liked", null))
        assertEquals("Apuntado. Las próximas irán más despacio.", apuntadoHilo("lost", HiloPaso("1", estado = "open")))
        assertTrue("ya está en marcha" in apuntadoHilo("lost", HiloPaso("1", estado = "ready", escritura = "ready")))
    }

    @Test
    fun `no se separa lo que va junto`() {
        assertEquals("60\u00a0minutos, base\u00a060, siglo\u00a0XVI, 300\u00a0a.\u00a0C.", pegaHilo("60 minutos, base 60, siglo XVI, 300 a. C."))
        assertEquals("el cielo —\u2060el día\u2060— y no", pegaHilo("el cielo —el día— y no"))
    }

    @Test
    fun `una palabra se encuentra entera y en plural`() {
        assertEquals(3..8, buscaPalabraHilo("Un Fósil", "fósil")?.let { it.first..it.last + 1 })
        assertEquals("fósiles", "los fósiles".let { it.substring(buscaPalabraHilo(it, "fósil")!!) })
        assertNull(buscaPalabraHilo("microfósil y fosilizado", "fósil"))
        assertNull(buscaPalabraHilo("nada", ""))
        assertEquals("base\u00a060", "en base\u00a060".let { it.substring(buscaPalabraHilo(it, "base 60")!!) })
    }

    @Test
    fun `cada palabra se toca una vez y donde sale primero`() {
        fun apartado(titulo: String, vararg parrafos: String) = HiloApartado(titulo, parrafos.map { HiloParrafo(it) })
        val texto = TextoHilo(
            HiloLectura(
                titulo = "De prueba",
                apartados = listOf(apartado("El sexagesimal", "Sin nada.", "Contaban en base 60, sexagesimal."), apartado("Otro", "Más sexagesimales y un gnomon.")),
                objecion = apartado("La pega", "La metrología dice otra cosa."),
                prueba = "Busca un gnomon.",
                palabras = listOf("sexagesimal", "gnomon", "metrología", "no sale", "base 60").map { HiloPalabra(it, "algo") },
            ),
        )
        val tocadas = texto.trozos.flatMapIndexed { i, t -> t.palabras.map { (donde, n) -> Triple(i, t.texto.substring(donde).liso(), n) } }
        assertEquals(listOf(Triple(2, "base 60", 4), Triple(2, "sexagesimal", 0), Triple(4, "gnomon", 1), Triple(6, "metrología", 2)), tocadas)
        assertEquals("TITULO PARRAFO PARRAFO TITULO PARRAFO TITULO_OBJECION PARRAFO_OBJECION PRUEBA", texto.trozos.joinToString(" ") { it.tipo.name })
        assertEquals(0f, texto.visto(0), 0f)
        assertEquals(1f, texto.visto(texto.trozos.size), 0f)
        val sube = texto.trozos.indices.map { texto.visto(it, 0.5f) }
        assertEquals(sube.sorted(), sube)
    }

    @Test
    fun `una fuente solo se abre si es https`() {
        val (wiki, otras) = fuentesHilo(
            listOf(
                HiloFuente("Hour", "https://en.wikipedia.org/w/index.php?title=Hour&oldid=1"),
                HiloFuente("Una página", "https://www.ejemplo.com/a", contraste = true),
                HiloFuente("Sin cifrar", "http://ejemplo.com/"),
                HiloFuente("Un truco", "javascript:alert(1)"),
                HiloFuente("Otro truco", "https://alguien@ejemplo.com/"),
                HiloFuente("", "nada"),
            ),
        )
        assertEquals(listOf(FuenteHilo("Hour", "https://en.wikipedia.org/w/index.php?title=Hour&oldid=1", "en inglés")), wiki)
        assertEquals(listOf("https://www.ejemplo.com/a", null, null, null), otras.map { it.enlace })
        assertEquals("ejemplo.com", otras[0].nota)
    }

    @Test
    fun `el color de los recursos es el de la app`() {
        fun de(carpeta: String) = Regex("""<color name="hilo">#(\w{6})<""").find(File(System.getProperty("raiz")!!, "android/app/src/main/res/$carpeta/hilo.xml").readText())!!.groupValues[1]
        fun hex(c: androidx.compose.ui.graphics.Color) = "%06x".format(c.value.toLong() ushr 32 and 0xffffff)
        assertEquals(listOf("ac1986", "ff7fd0"), listOf(de("values"), de("values-night")))
        assertEquals(listOf(hex(AcentoHilo.claro), hex(AcentoHilo.oscuro)), listOf(de("values"), de("values-night")))
    }
}
