package io.github.odps.homeserver.nucleo

import java.io.File
import java.nio.file.Files
import java.time.Duration
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneId
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val DIAS = """{"day":"2026-03-10","days":[
 {"day":"2026-03-10","birthdays":[{"name":"Ana","age":30}],"entries":[
  {"id":"1","title":"Trabajo","day":"2026-03-10","start":"08:00","end":"15:00","routine":true},
  {"id":"2","title":"Dentista","day":"2026-03-10","start":"17:00","end":"18:00"},
  {"id":"3","title":"Vacaciones","day":"2026-03-09","last_day":"2026-03-12"},
  {"id":"5","title":"Caduca: DNI","day":"2026-03-10","notes":"Vencimiento de Papeles. Los datos y los avisos se cambian allí."},
  {"id":"6","title":"Caduca: DNI","day":"2026-03-10","notes":"Cambiadas","source":"papeles"}]},
 {"day":"2026-03-11","entries":[
  {"id":"3","title":"Vacaciones","day":"2026-03-09","last_day":"2026-03-12"},
  {"id":"4","title":"Taller","day":"2026-03-11","start":"13:15"}]}],
 "tasks":[{"id":"a","title":"Renovar el carné","day":"2026-03-01"},{"id":"b","title":"Sin fecha"},{"id":"c","title":"Llamar","day":"2026-03-10","time":"12:00"},{"id":"d","title":"Hecha","day":"2026-03-10","done":true},{"id":"e","title":"El DNI","day":"2026-03-10","source":"papeles"}]}"""

private const val TITULARES = """{"day":"2026-03-10","sections":[
 {"title":"España","kind":"spain","items":[{"title":"E1","link":"https://a.example/1","source":"Un periódico"},{"title":"E2","link":"https://a.example/2"},{"title":"E3","link":"https://a.example/3"}]},
 {"title":"Mundo","kind":"world","items":[{"title":"M1","link":"https://a.example/4","read":true},{"title":"E1 otra vez","link":"https://a.example/1"},{"title":"M2","link":"https://a.example/5"}]},
 {"title":"Una red","kind":"network","items":[{"title":"R1","link":"https://a.example/6"}]}]}"""

class WidgetsTest {
    private val s = Servidor()
    private val m = Movil(s)
    private val carpeta: File = Files.createTempDirectory("widgets").toFile()

    @After fun cierra() {
        s.close()
        carpeta.deleteRecursively()
    }

    private fun a(hora: String, dia: String = "2026-03-10"): Instant = LocalDateTime.parse("${dia}T$hora").atZone(ZoneId.of("Europe/Madrid")).toInstant()
    private fun <T> de(v: T?, cuando: Instant?) = Estado(v, cuando, cargando = false, fallo = null)
    private fun <T> nada() = de<T>(null, null)

    private fun agenda(ahora: Instant, que: String? = DIAS, cuando: Instant = ahora, horas: Boolean = false, apps: Set<String>? = setOf("agenda")) =
        widgetAgenda(que?.let { de(entiende(AgendaHoy.serializer(), it), cuando) } ?: nada(), apps, horas, ahora)

    private fun List<FilaWidgetAgenda>.dichas() = map {
        when (it) {
            is FilaWidgetAgenda.Dia -> "-- ${it.texto}"
            is FilaWidgetAgenda.Cosa -> listOfNotNull(it.cuando, it.texto, it.hasta).joinToString("|")
        }
    }

    // ---- Agenda ----

    @Test fun `la agenda dice lo que queda de hoy y lo de mañana, sin rutinas ni papeles`() {
        val v = agenda(a("09:00"))
        assertEquals("Martes 10", v.de)
        assertEquals(listOf("12:00|Llamar", "17:00|Dentista", "|Vacaciones", "|Cumpleaños de Ana", "-- Mañana", "13:15|Taller"), v.filas.dichas())
        assertNull(v.frase)
        assertFalse("DNI" in v.toString())
        // En marcha, lo primero; y lo que ya pasó no está.
        assertEquals("ahora|Dentista|hasta las 18:00", agenda(a("17:00")).filas.dichas().first())
        assertEquals("|Vacaciones", agenda(a("18:00")).filas.dichas().first())
        assertEquals(
            listOf("A las 12:00, Llamar", "A las 17:00, Dentista, hasta las 18:00", "Todo el día, Vacaciones", "Todo el día, Cumpleaños de Ana", "Mañana a las 13:15, Taller"),
            v.filas.filterIsInstance<FilaWidgetAgenda.Cosa>().map { it.dice },
        )
    }

    @Test fun `solo las horas no dice ni titulos ni nombres`() {
        val v = agenda(a("17:30"), horas = true)
        assertEquals(listOf("ahora|Cita|hasta las 18:00", "|Cita", "|Cumpleaños", "-- Mañana", "13:15|Cita"), v.filas.dichas())
        assertEquals("17:00|Cita, hasta las 18:00", agenda(a("13:00"), horas = true).filas.dichas().first())
        listOf("Dentista", "Vacaciones", "Ana", "Taller", "Llamar").forEach { assertFalse(it, it in "$v${agenda(a("09:00"), horas = true)}") }
    }

    @Test fun `la agenda de ayer dice de cuando es, y la de hace un mes no dice nada de hoy`() {
        val ayer = agenda(a("09:00", "2026-03-11"), cuando = a("21:30"))
        assertEquals("De ayer a las 21:30", ayer.de)
        assertEquals("13:15|Taller", ayer.filas.dichas().first())
        assertFalse("Dentista" in ayer.toString())
        val vieja = agenda(a("09:00", "2026-04-20"), cuando = a("21:30"))
        assertEquals("Del 10 de marzo", vieja.de)
        assertEquals(emptyList<FilaWidgetAgenda>(), vieja.filas)
        assertEquals("De hoy aún no se sabe nada. Toca para ponerla al día.", vieja.frase)
    }

    @Test fun `sin nada, sin la app o sin haberla abierto, una frase`() {
        val vacia = """{"day":"2026-03-10","days":[],"tasks":[]}"""
        assertEquals("Nada más hoy ni mañana.", agenda(a("09:00"), vacia).frase)
        assertEquals("Abre Agenda una vez, y la tendrás aquí.", agenda(a("09:00"), null).frase)
        // Aunque quede algo guardado de cuando la tenía.
        val sin = agenda(a("09:00"), apps = setOf("compra"))
        assertEquals("Agenda no está en tu cuenta.", sin.frase)
        assertEquals(emptyList<FilaWidgetAgenda>(), sin.filas)
    }

    @Test fun `se rehace cuando empieza o acaba algo, y siempre a medianoche`() {
        assertEquals(a("12:01"), agenda(a("09:00")).hasta)
        assertEquals(a("17:01"), agenda(a("15:00")).hasta)
        assertEquals(a("18:00"), agenda(a("17:01")).hasta)
        val medianoche = a("00:00", "2026-03-11")
        assertEquals(medianoche, agenda(a("18:00")).hasta)
        assertEquals(medianoche, agenda(a("18:00"), null).hasta)
        // El día que se cambia la hora tiene 23.
        assertEquals(Duration.ofHours(23), Duration.between(a("00:00", "2026-03-29"), agenda(a("00:00", "2026-03-29"), null).hasta))
        assertEquals(medianoche, widgetNoticias(nada(), null, a("23:59")).hasta)
    }

    @Test fun `lo que no cabe se cuenta, y mañana no se queda solo`() {
        val f = agenda(a("09:00")).filas
        assertEquals(listOf("12:00|Llamar"), f.caben(1).dichas())
        assertEquals(4, f.caben(5).size)
        assertEquals(5, f.cosas())
        val manana = agenda(a("09:00"), """{"days":[{"day":"2026-03-10"},{"day":"2026-03-11","entries":[{"id":"4","title":"Taller","day":"2026-03-11","start":"13:15"}]}]}""").filas
        assertEquals(listOf("mañana|13:15 Taller"), manana.caben(1).dichas())
        assertEquals(listOf("-- Mañana", "13:15|Taller"), manana.caben(2).dichas())
    }

    // ---- Noticias ----

    private fun noticias(ahora: Instant, que: String? = TITULARES, apps: Set<String>? = setOf("noticias")) = widgetNoticias(que?.let { de(entiende(Digest.serializer(), it), ahora) } ?: nada(), apps, ahora)

    @Test fun `los titulares van por secciones, sin repetir y sin los leidos`() {
        val v = noticias(a("09:00"))
        assertEquals("Martes, 10 de marzo", v.de)
        assertEquals(listOf("E1", "E2", "M2", "E3"), v.filas.map { it.titulo })
        assertEquals(listOf("R1"), noticias(a("09:00"), """{"day":"2026-03-10","sections":[{"title":"Una red","kind":"network","items":[{"title":"R1","link":"x"}]}]}""").filas.map { it.titulo })
    }

    @Test fun `la misma en varios medios sale una vez, y ninguna si ya se ha leido`() {
        fun una(leida: Boolean) = """{"day":"2026-03-10","sections":[{"title":"A","items":[{"title":"Igual","link":"1","read":$leida},{"title":"Otra","link":"2"}]},{"title":"B","items":[{"title":"igual ","link":"3"}]}]}"""
        assertEquals(listOf("1", "2"), noticias(a("09:00"), una(false)).filas.map { it.enlace })
        assertEquals(listOf("2"), noticias(a("09:00"), una(true)).filas.map { it.enlace })
    }

    @Test fun `las noticias de ayer no se dicen de hoy`() {
        // Bajadas esta madrugada, y del resumen de ayer: manda el día del resumen.
        assertEquals("De ayer, martes 10", noticias(a("05:00", "2026-03-11")).de)
        assertEquals("Del 10 de marzo", noticias(a("05:00", "2026-03-14")).de)
        assertEquals("De hoy aún no hay nada. Toca para ver si ha llegado.", noticias(a("05:00", "2026-03-11"), """{"day":"2026-03-10"}""").frase)
        assertEquals("Aún no hay noticias de hoy.", noticias(a("05:00"), """{"day":"2026-03-10"}""").frase)
        assertEquals("Ya has leído todo lo que hay.", noticias(a("05:00"), """{"day":"2026-03-10","all_read":true}""").frase)
        assertEquals("Noticias no está en tu cuenta.", noticias(a("05:00"), apps = emptySet()).frase)
        assertTrue(noticias(a("05:00"), apps = emptySet()).filas.isEmpty())
        assertEquals("Abre Noticias una vez, y las tendrás aquí.", noticias(a("05:00"), null, null).frase)
    }

    // ---- «Hoy toca» ----

    private val todas = setOf("agenda", "entreno", "habitos", "libros")

    private fun hoy(ahora: Instant, cuando: Instant = ahora, agenda: String = DIAS, apps: Set<String>? = todas) =
        widgetHoy(de(entiende(AgendaHoy.serializer(), agenda), cuando), nada(), nada(), nada(), apps, ahora)

    @Test fun `hoy toca es la franja del inicio`() {
        val ahora = a("09:00")
        val v = hoy(ahora)
        assertEquals(lineasDeHoy(de(entiende(AgendaHoy.serializer(), DIAS), ahora), nada(), nada(), nada(), todas, ahora), v.filas)
        assertEquals("Martes, 10 de marzo" to "Martes 10", v.de to v.corto)
        assertEquals("De ayer a las 21:30", hoy(a("09:00", "2026-03-11"), cuando = a("21:30")).de)
        assertEquals(a("12:01"), v.hasta)
        assertEquals("Vencida, Renovar el carné. Agenda", v.filas.first { it.mal }.dice("Agenda"))
        assertEquals("2 tareas vencidas. Agenda", LineaHoy("agenda", "", "2 tareas vencidas", true, ahora).dice("Agenda"))
    }

    @Test fun `que no haya nada solo se dice si se sabe`() {
        val vacia = """{"day":"2026-03-10","days":[],"tasks":[]}"""
        assertEquals("Hoy no te espera nada.", hoy(a("09:00"), agenda = vacia, apps = setOf("agenda", "libros", "gastos")).frase)
        val nose = "De hoy no se sabe todo. Toca para ponerlo al día."
        assertEquals(nose, hoy(a("09:00"), agenda = vacia).frase) // de hábitos no se sabe
        assertEquals(nose, hoy(a("09:00", "2026-03-12"), cuando = a("09:00"), agenda = vacia, apps = setOf("agenda")).frase)
        assertTrue(hoy(a("09:00"), apps = null).filas.isEmpty())
        assertTrue(hoy(a("09:00"), apps = setOf("gastos", "papeles")).run { filas.isEmpty() && frase != null })
    }

    // ---- Seguir leyendo ----

    private val libros = de(
        entiende(LibrosInicio.serializer(), """{"reading":[{"id":"1","title":"La isla","status":"reading","cover":"v1","progress":{"location":"x","fraction":0.42,"label":"Capítulo 3","at":"2026-03-09T08:00:00Z"}},{"id":"2","title":"Otro","status":"reading"}]}"""),
        a("09:00"),
    )
    private val leer = de(
        LeerLista(listOf("5", "6", "7").map { LeerFila(it, titulo = "Artículo $it", sitio = "Un periódico", estado = "ready", minutos = 20, guardado = Instant.EPOCH, archivado = it == "7") }), a("09:00"),
    )

    private fun leido(cuando: String, parte: Float = .4f) = LeerSitio(3, parte).apply { hora = Instant.parse(cuando).toEpochMilli() }

    private fun leyendo(sitios: Map<String, LeerSitio> = emptyMap(), apps: Set<String>? = setOf("libros", "leer")) = widgetLeyendo(libros, leer, sitios, apps, a("09:00", "2026-04-20"))

    @Test fun `se sigue con lo ultimo que se leyo, sea libro o articulo`() {
        leyendo().filas.single().run {
            assertEquals(listOf("libros", "1", "La isla", "42 % · Capítulo 3"), listOf(app, id, titulo, como))
            assertNotNull(libro)
        }
        assertEquals("1", leyendo(mapOf("5" to leido("2026-03-08T08:00:00Z"))).filas.single().id)
        leyendo(mapOf("5" to leido("2026-03-09T09:00:00Z"), "6" to leido("2026-03-09T10:00:00Z"), "7" to leido("2026-03-09T11:00:00Z"))).filas.single().run {
            assertEquals(listOf("leer", "6", "Artículo 6", "Quedan 12 min · Un periódico", 12), listOf(app, id, titulo, como, minutos))
            assertNull(libro)
        }
        // Apuntado por una versión que no guardaba la hora: vale si no hay otra cosa.
        assertEquals("1", leyendo(mapOf("5" to LeerSitio(3, .4f))).filas.single().id)
        assertEquals("5", leyendo(mapOf("5" to LeerSitio(3, .4f)), setOf("leer")).filas.single().id)
    }

    @Test fun `de una app que no se tiene no sale nada`() {
        val leidos = mapOf("5" to leido("2026-03-10T08:00:00Z"))
        assertEquals("libros", leyendo(leidos, setOf("libros")).filas.single().app)
        assertEquals("No tienes nada a medias. Toca para elegir qué leer.", leyendo(apps = setOf("leer")).frase)
        assertTrue(leyendo(leidos, setOf("compra")).run { filas.isEmpty() && frase != null })
        assertEquals("Abre lo que estés leyendo una vez, y lo tendrás aquí.", widgetLeyendo(nada(), nada(), leidos, null, a("09:00")).frase)
    }

    // ---- Qué cabe ----

    @Test fun `cada forma cabe en la siguiente, y nunca son mas de las que admite Android`() {
        for (letra in listOf(.85f, 1f, 1.3f, 1.5f, 2f)) {
            FilasDeWidget.entries.forEach { w ->
                val f = w.formas(letra, 20)
                assertTrue("$w $letra ${f.size}", f.size in 1..16)
                assertEquals(f.size, f.distinctBy { it.ancho to it.alto }.size)
                f.groupBy { it.ancho to it.renglones }.values.forEach { g -> g.filter { it.cabecera }.zipWithNext().forEach { (x, y) -> assertTrue(y.filas == x.filas + 1 && y.alto >= x.alto + 48) } }
                assertTrue(f.any { !it.cabecera && it.alto <= 110 }) // la más baja entra en una casilla
                if (letra > 1.4f) assertTrue(f.all { it.apilada })
                assertTrue(w.formas(letra, 1).all { it.filas == 1 })
            }
            formasLeyendo(letra).let { f -> assertTrue(f.size == 7 && f.distinctBy { it.ancho to it.alto }.size == 7 && f.minOf { it.alto } <= 122) }
        }
        // En uno normal, de cuatro casillas por tres, se ve lo que hace falta.
        fun filas(w: FilasDeWidget, alto: Int) = w.formas(1f, 9).filter { it.ancho <= 300 && it.alto <= alto }.maxOf { it.filas }
        assertEquals(listOf(2, 2, 1), FilasDeWidget.entries.map { filas(it, 104) })
        assertEquals(listOf(3, 3, 2), FilasDeWidget.entries.map { filas(it, 224) })
        assertEquals(listOf(3, 3, 2), FilasDeWidget.entries.map { filas(it, 250) })
        assertEquals(listOf(5, 3, 4), FilasDeWidget.entries.map { filas(it, 360) })
        // Y al 200 %, de los que tienen nombre, más de una fila.
        assertEquals(listOf(2, 2, 1), FilasDeWidget.entries.map { w -> w.formas(2f, 9).filter { it.cabecera && it.ancho <= 360 && it.alto <= 344 }.maxOf { it.filas } })
    }

    // ---- De dónde sale ----

    @Test fun `se lee del movil sin pedir nada, y al desvincular no queda`() = runBlocking {
        m.carpeta = carpeta
        fun deLosWidgets(h: Homeserver) = listOf(h.inicio, h.digest(null), h.agenda.hoy, h.entreno.hoy, h.habitos.pantalla, h.libros.inicio, h.leer.lista)
        deLosWidgets(m.unido()).forEach { assertTrue(it.refresca()) }
        val otra = m.otraVez()
        s.pedidos.clear()
        assertNull(otra.agenda.hoy.estado.value.valor)
        otra.cargaGuardado()
        deLosWidgets(otra).forEach { assertNotNull(it.estado.value.valor) }
        assertNull(otra.libros.portadaGuardada("019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d21"))
        assertTrue(s.pedidos.isEmpty())

        val id = otra.leer.lista.estado.value.valor!!.filas.first().id
        otra.leer.quedaEn(id, LeerSitio(2, .5f))
        assertEquals(m.reloj.millis(), m.otraVez().leer.run { leeSitios(); sitios.value.getValue(id).hora })
        otra.desvincula()
        otra.cargaGuardado()
        assertNull(otra.agenda.hoy.estado.value.valor)
        assertNull(otra.digest(null).estado.value.valor)
        assertTrue(otra.leer.sitios.value.isEmpty())
    }
}
