package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.EntrenoAviso
import io.github.odps.homeserver.nucleo.EntrenoCiclo
import io.github.odps.homeserver.nucleo.EntrenoConocido
import io.github.odps.homeserver.nucleo.EntrenoDia
import io.github.odps.homeserver.nucleo.EntrenoEjercicio
import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoMesa
import io.github.odps.homeserver.nucleo.EntrenoPaso
import io.github.odps.homeserver.nucleo.EntrenoPlan
import io.github.odps.homeserver.nucleo.EntrenoRutina
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.EntrenoSesion
import io.github.odps.homeserver.nucleo.EntrenoTipo
import io.github.odps.homeserver.nucleo.EntrenoUltima
import io.github.odps.homeserver.ui.IndiceEntreno
import io.github.odps.homeserver.ui.LIBRE
import io.github.odps.homeserver.ui.ajuste
import io.github.odps.homeserver.ui.avisosDe
import io.github.odps.homeserver.ui.cambioEntreno
import io.github.odps.homeserver.ui.comoAproximacion
import io.github.odps.homeserver.ui.conComas
import io.github.odps.homeserver.ui.conRir
import io.github.odps.homeserver.ui.conocidosEntreno
import io.github.odps.homeserver.ui.cuandoToca
import io.github.odps.homeserver.ui.cuentaAtras
import io.github.odps.homeserver.ui.diaEntreno
import io.github.odps.homeserver.ui.duraEntreno
import io.github.odps.homeserver.ui.empieza
import io.github.odps.homeserver.ui.faltaEntreno
import io.github.odps.homeserver.ui.faltanSeries
import io.github.odps.homeserver.ui.hechasDe
import io.github.odps.homeserver.ui.leeNumEntreno
import io.github.odps.homeserver.ui.marcaDe
import io.github.odps.homeserver.ui.masPeso
import io.github.odps.homeserver.ui.menosPeso
import io.github.odps.homeserver.ui.minutosEntreno
import io.github.odps.homeserver.ui.numEntreno
import io.github.odps.homeserver.ui.numerosEntreno
import io.github.odps.homeserver.ui.objetivoEntreno
import io.github.odps.homeserver.ui.parejaDe
import io.github.odps.homeserver.ui.planLibre
import io.github.odps.homeserver.ui.propuestaEntreno
import io.github.odps.homeserver.ui.rutinaAhora
import io.github.odps.homeserver.ui.semanaEntreno
import io.github.odps.homeserver.ui.sigueEntreno
import io.github.odps.homeserver.ui.sinPartir
import io.github.odps.homeserver.ui.textoPareja
import io.github.odps.homeserver.ui.textoSerie
import io.github.odps.homeserver.ui.tipo
import io.github.odps.homeserver.ui.ultimaEntreno
import io.github.odps.homeserver.ui.vanEntreno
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
        assertEquals(listOf("Falta 1", "Faltan 2"), listOf(1, 2).map(::faltanSeries))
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
        assertEquals("e", rutinaAhora(v(), null, hoy).id)
        assertEquals("t", rutinaAhora(v(), "t", hoy).id)
        assertEquals("t", rutinaAhora(v("remo" to 1), null, hoy).id)
        assertEquals("e", rutinaAhora(v("remo" to 1, "banca" to 1), null, hoy).id)
        assertEquals(LIBRE, rutinaAhora(EntrenoHoy("$hoy"), null, hoy).id) // sin rutinas
        assertEquals("t", rutinaAhora(v("banca" to 1), "t", hoy).id) // en la que se ha entrado
    }

    @Test fun `en una sesion libre va lo que se anade y lo que ya se ha apuntado`() {
        val remo = planLibre(v(), EntrenoConocido("remo", "Remo"))
        val plancha = EntrenoConocido("plancha", "Plancha", EntrenoTipo.TIEMPO).plan()
        assertEquals(0 to 62.5, remo.series to remo.propuesta.kg) // con lo que propone su rutina
        assertEquals(30, plancha.propuesta.segundos)
        val mesa = EntrenoMesa("$hoy").empieza(LIBRE).copy(anadidos = listOf(remo, plancha))
        fun claves(r: EntrenoRutina) = r.ejercicios.map { it.clave }
        val libre = rutinaAhora(v("banca" to 3, "remo" to 1), null, hoy, mesa)
        assertEquals(LIBRE to listOf("remo", "plancha", "banca"), libre.id to claves(libre))
        assertNull(faltaEntreno(libre, v("banca" to 3)))
        assertEquals("4 series", vanEntreno(libre, v("banca" to 3, "remo" to 1)))
        // Cada serie, como la anterior: no hay otra cosa prevista.
        assertEquals(EntrenoSerie(repes = 9, kg = 50.0), propuestaEntreno(remo, EntrenoSerie("x", repes = 9, kg = 50.0)).serie(EntrenoTipo.REPES))
        // Añadido a una rutina, va al final y no la alarga; el que ya estaba, no sale dos veces.
        val conMas = rutinaAhora(v(), null, hoy, EntrenoMesa("$hoy", "e", listOf(plan("banca"), plancha)))
        assertEquals("e" to listOf("banca", "militar", "plancha"), conMas.id to claves(conMas))
        assertEquals(minutosEntreno(empuje), minutosEntreno(conMas))
        // Lo de una no va con otra.
        assertEquals(listOf("remo"), claves(rutinaAhora(v(), "t", hoy, mesa)))
        assertEquals(emptyList<EntrenoPlan>(), mesa.empieza("e").anadidos)
        assertEquals(mesa, mesa.empieza(LIBRE))
    }

    @Test fun `el calentamiento no cuenta y sigue con la rutina`() {
        val banca = plan("banca").copy(aproximacion = listOf(EntrenoSerie(repes = 10, kg = 20.0), EntrenoSerie(repes = 6, kg = 37.5)))
        val r = empuje.copy(calentamiento = listOf(EntrenoPaso("bici", "Bici", "5 min")), ejercicios = listOf(banca, plan("militar", 3)))
        val v = EntrenoHoy("$hoy", rutinas = listOf(r))
        val mesa = EntrenoMesa("$hoy", "e", listOf(plan("remo", 0)), setOf("bici", marcaDe(banca, banca.aproximacion[0])))
        val ahora = rutinaAhora(v, null, hoy, mesa)
        assertEquals(r.calentamiento, ahora.calentamiento)
        assertEquals("0 de 5 series", vanEntreno(ahora, v))
        assertEquals(0, faltaEntreno(ahora, v))
        assertEquals(minutosEntreno(empuje), minutosEntreno(ahora))
        assertEquals(listOf("banca 10 × 20 kg", "banca 6 × 37,5 kg"), banca.aproximacion.map { marcaDe(banca, it) })
        // Al pasar a otra rutina, lo que se ha calentado sigue hecho; una sesión libre no lleva calentamiento.
        assertEquals(mesa.calentado, mesa.empieza("t").calentado)
        assertEquals(emptyList<EntrenoPaso>(), rutinaAhora(v, LIBRE, hoy, mesa).calentamiento)
        // Añadido a otra, sin las de aproximación: eran para su sitio en esta.
        assertEquals(0, planLibre(v, EntrenoConocido("banca", "Banca")).aproximacion.size)
    }

    @Test fun `una pareja se alterna serie a serie`() {
        fun par(clave: String, series: Int, con: String? = "1") = plan(clave, series).copy(pareja = con)
        val r = EntrenoRutina("p", "Torso", ejercicios = listOf(par("press", 3), par("curl", 2, null), par("remo", 2)))
        /** Por dónde pasa quien va siempre a donde se le lleva. */
        fun orden(r: EntrenoRutina, desde: Int = 0): String {
            val van = LinkedHashMap<String, Int>()
            val dicho = StringBuilder()
            var i: Int? = desde
            while (i != null) {
                val p = r.ejercicios[i]
                // Como en la pantalla: se pregunta antes de que la serie salga en lo hecho.
                val sigue = if (r.parejaDe(i).isEmpty() && (van[p.clave] ?: 0) + 1 < p.series) i else sigueEntreno(r, v(*van.toList().toTypedArray()), i, mas = 1)
                van.merge(p.clave, 1, Int::plus)
                dicho.append(p.clave[0])
                i = sigue
            }
            return "$dicho"
        }
        assertEquals("prprpcc", orden(r))
        assertEquals("ccrprpp", orden(r, 1))
        assertEquals("rprppcc", orden(r, 2)) // empezando por el segundo; lo que le sobre a uno, seguido
        assertEquals("En pareja con remo" to null, textoPareja(r, 0) to textoPareja(r, 1))
        // Tres también, en su orden.
        val tres = r.copy(ejercicios = listOf(par("a", 2), par("b", 1), par("c", 2)))
        assertEquals("abcac", orden(tres))
        assertEquals("En pareja con c y a", textoPareja(tres, 1))
        // Su pareja no sale esta semana, o es el mismo ejercicio dos veces: va solo.
        assertNull(textoPareja(r.copy(ejercicios = listOf(par("a", 2), par("b", 2, "2"))), 0))
        assertNull(textoPareja(r.copy(ejercicios = listOf(par("a", 2), par("a", 2))), 0))
        // Desde el botón «Siguiente», con este hecho: antes al otro que al de después.
        assertEquals(0, sigueEntreno(r, v("remo" to 2, "press" to 1), 2))
        assertEquals(1, sigueEntreno(r, v("remo" to 2, "press" to 3), 2))
        assertNull(sigueEntreno(r, v("remo" to 2, "press" to 3, "curl" to 2), 2))
        // Añadido suelto a otra sesión, va por su cuenta.
        assertNull(planLibre(EntrenoHoy("$hoy", rutinas = listOf(r)), EntrenoConocido("remo", "Remo")).pareja)
    }

    @Test fun `las de aproximacion se ven y no cuentan`() {
        val hechas = listOf("ramp", null, "work").mapIndexed { i, t -> EntrenoSerie("$i", repes = 6, clase = t) }
        val v = EntrenoHoy("$hoy", rutinas = listOf(empuje), sesion = EntrenoSesion("$hoy", Instant.EPOCH, ejercicios = listOf(EntrenoEjercicio("militar", "Militar", series = hechas))))
        assertEquals(listOf(null, 1, 2), numerosEntreno(hechas))
        assertEquals("2 de 5 series", vanEntreno(empuje, v))
        assertEquals(1, faltaEntreno(empuje, v, 1))
        assertEquals(2, v.sesion!!.series)
        // Sin tocar la casilla, lo no dicho sigue sin decirse; quitarla es decir que cuenta.
        assertEquals(listOf(null, "ramp"), listOf(false, true).map { hechas[1].comoAproximacion(it).clase })
        assertEquals(listOf("work", "ramp"), listOf(false, true).map { hechas[0].comoAproximacion(it).clase })
    }

    @Test fun `por lado, y sin RIR si el plan no lo busca`() {
        val p = plan("zancada").copy(cadaLado = true, objetivo = "3×12 · 10.5 kg por mano")
        assertEquals("3×12 por lado · 10,5 kg por mano", objetivoEntreno(p))
        assertEquals("3×10–15 por lado · 10 kg", objetivoEntreno(p.copy(objetivo = "3×10–15 por lado · 10 kg")))
        assertEquals("3×12", objetivoEntreno(p.copy(cadaLado = false, objetivo = "3×12")))
        assertEquals("", objetivoEntreno(p.copy(objetivo = "")))
        assertEquals("12 por lado × 10 kg · RIR 2", textoSerie(EntrenoSerie(repes = 12, kg = 10.0, rir = 2), cadaLado = true))
        assertEquals(listOf("12 reps por lado", "30 s por lado", "20 m por lado"), listOf(EntrenoSerie(repes = 12), EntrenoSerie(segundos = 30), EntrenoSerie(metros = 20.0)).map { textoSerie(it, cadaLado = true) })
        val sinRir = p.copy(propuesta = EntrenoSerie(repes = 12))
        assertEquals(listOf(true, false, true), listOf(p, sinRir, sinRir.copy(series = 0)).map { it.conRir })
        assertNull(propuestaEntreno(sinRir, EntrenoSerie(repes = 9, kg = 8.0, rir = 1)).rir)
    }

    @Test fun `por donde va el plan, y cuando toca cada sesion`() {
        val c = EntrenoCiclo("Ciclo", 3, 12, "Acumulación", "2026-10-19")
        assertEquals("Semana 3 de 12 · Acumulación", semanaEntreno(c, hoy))
        assertEquals("Semana 3 de 12", semanaEntreno(c.copy(fase = ""), hoy))
        assertEquals("Semana 1 de 12 · Empieza el lunes 9", semanaEntreno(c.copy(semana = 1, estado = "waiting", empieza = "2026-11-09"), hoy))
        assertEquals("Semana 1 de 12 · Empieza el 11 de enero", semanaEntreno(c.copy(semana = 1, estado = "waiting", empieza = "2027-01-11"), hoy))
        assertEquals("Plan acabado", semanaEntreno(c.copy(estado = "done"), hoy))
        val semana = mapOf(0L to "a", 1L to "b", 3L to "c").map { (d, id) -> EntrenoDia("${hoy.plusDays(d)}", id) }
        fun r(id: String) = empuje.copy(id = id, enPlan = true)
        val rutinas = listOf(r("a"), r("b").copy(opcional = true), r("c"), r("d"), r("e").copy(ejercicios = emptyList()), tiron)
        val v = EntrenoHoy("$hoy", semana, rutinas, ciclo = c)
        assertEquals(listOf("Hoy toca", "Toca mañana · opcional", "Toca el viernes", "Otra del plan", "Esta semana no toca", "Otra rutina"), rutinas.map { cuandoToca(v, it, hoy) })
        assertEquals("La siguiente", cuandoToca(v.copy(semana = emptyList()), rutinas[0], hoy))
        assertEquals(listOf("Hoy toca", "Otra rutina"), v.copy(ciclo = null).let { x -> listOf(rutinas[0], rutinas[1]).map { cuandoToca(x, it, hoy) } })
        assertEquals("Otra rutina", cuandoToca(EntrenoHoy("$hoy", rutinas = listOf(tiron), ciclo = c), tiron, hoy)) // de él no toca nada esta semana
        // Hacer a mano una de las otras: es la que se ve, también con el plan en marcha.
        assertEquals("t", rutinaAhora(v, null, hoy, EntrenoMesa("$hoy", "t")).id)
    }

    @Test fun `hoy toca solo si es de hoy`() {
        fun r(id: String, dia: Int) = empuje.copy(id = id, dias = listOf(dia), enPlan = true)
        val rutinas = listOf(r("a", 1), r("b", 3), tiron)
        /** [va]: lo que pone hoy un servidor anterior. */
        fun dice(hoy: LocalDate, estado: String, va: String?, luego: Map<Long, String>) = rutinas.map { x ->
            val semana = (0..6L).map { EntrenoDia("${hoy.plusDays(it)}", if (it == 0L) va else luego[it]) }
            cuandoToca(EntrenoHoy("$hoy", semana, rutinas, ciclo = EntrenoCiclo("x", 1, 6, empieza = "2026-11-02", estado = estado)).en(hoy), x, hoy)
        }
        listOf("a", null).forEach { va ->
            assertEquals(listOf("Toca el lunes", "Toca el miércoles", "Otra rutina"), dice(hoy.minusDays(3), "waiting", va, mapOf(2L to "a", 4L to "b")))
        }
        listOf("b", null).forEach { va -> assertEquals(listOf("Toca el lunes", "Toca mañana", "Otra rutina"), dice(hoy, "running", va, mapOf(1L to "b", 6L to "a"))) }
        assertEquals(listOf("Hoy toca", "Toca el miércoles", "Otra rutina"), dice(hoy.minusDays(1), "running", "a", mapOf(2L to "b")))
        // Se ha dejado el plan y no hay otras: hoy no toca nada.
        val dejado = EntrenoHoy("$hoy", (0..6L).map { EntrenoDia("${hoy.plusDays(it)}") }, listOf(empuje))
        assertEquals("Otra rutina", cuandoToca(dejado.en(hoy), empuje, hoy))
        assertEquals("Hoy toca", cuandoToca(dejado.copy(semana = emptyList()), empuje, hoy)) // lo guardado es de hace más
    }

    @Test fun `la molestia se recuerda en cada ejercicio que carga la zona`() {
        val codo = EntrenoAviso("pain", "Apuntaste molestia en el codo: 6 de 10, hoy. Hoy lo cargan banca y 1 ejercicio más.", "banca")
        val sube = EntrenoAviso("jump", "banca: 5.120 kg movidos en los últimos 7 días; antes, 2.400 por semana de media.", "banca")
        val (banca, militar) = listOf("banca", "militar").map { plan(it).copy(molestia = "Apuntaste molestia en el codo: 6 de 10, hoy.") }
        val v = EntrenoHoy("$hoy", rutinas = listOf(tiron, empuje.copy(ejercicios = listOf(banca, militar))), avisos = listOf(codo, sube))
        fun dicen(v: EntrenoHoy, p: EntrenoPlan) = avisosDe(v, p).map { it.texto }
        assertEquals(listOf(banca.molestia, sube.texto), dicen(v, banca)) // los miles, con su punto
        assertEquals(listOf(banca.molestia), dicen(v, militar))
        assertEquals(emptyList<String>(), dicen(v, tiron.ejercicios[0]))
        // Añadido a otra sesión, también; y vale lo que diga la rutina ahora, no lo que se copió al añadirlo.
        assertEquals(listOf(banca.molestia), dicen(v, plan("militar", 0)))
        assertEquals(emptyList<String>(), dicen(v.copy(rutinas = listOf(tiron), avisos = emptyList()), militar))
        // Un servidor anterior solo manda el aviso del primero.
        assertEquals(listOf(codo.texto, sube.texto), dicen(v.copy(rutinas = listOf(empuje)), plan("banca")))
    }

    @Test fun `la movilidad se marca aparte del calentamiento`() {
        val gato = EntrenoPaso("cat_cow", "Gato y camello")
        val r = empuje.copy(calentamiento = listOf(gato), movilidad = listOf(gato))
        val mesa = EntrenoMesa("$hoy", "e", calentado = setOf(gato.id))
        assertEquals(false, marcaDe(gato) in mesa.calentado)
        assertEquals(minutosEntreno(empuje) to "0 de 5 series", minutosEntreno(r) to vanEntreno(r, v()))
    }

    @Test fun `se busca por el principio de las palabras, sin tildes`() {
        val banca = EntrenoConocido("b", "Press de banca", que = "Pecho · barra", otros = listOf("bench press"), ultima = EntrenoUltima("2026-10-20", "3×6"))
        val mancuernas = EntrenoConocido("m", "Press de banca con mancuernas", que = "Pecho · mancuernas")
        val inclinado = EntrenoConocido("i", "Press inclinado con mancuernas", que = "Pecho · mancuernas", ultima = EntrenoUltima("2026-10-27", "3×10"))
        val curl = EntrenoConocido("c", "Curl de bíceps", que = "Bíceps · mancuernas")
        val indice = IndiceEntreno(listOf(curl, mancuernas, inclinado, banca))
        fun busca(t: String) = indice.busca(t).joinToString("") { it.clave }
        assertEquals("ib", busca("  ")) // los hechos, del último al primero
        assertEquals("bm", busca("press banca"))
        assertEquals("bm", busca("BANCA"))
        assertEquals("m", busca("banca manc"))
        assertEquals("imc", busca("mancuernas")) // antes por su nombre que por el material
        assertEquals("c", busca("biceps"))
        assertEquals("b", busca("bench"))
        assertEquals("ibm", busca("pecho"))
        assertEquals("", busca("anca")) // por el principio
        assertEquals("", busca("press zzz"))
        // Sin catálogo, los de las rutinas.
        assertEquals(listOf("remo", "banca", "militar"), conocidosEntreno(v(), null).map { it.clave })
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
        assertEquals(40, minutosEntreno(empuje.copy(minutos = 40))) // si la persona lo ha dicho
        assertEquals("48 min", duraEntreno(Instant.EPOCH, Instant.ofEpochSecond(48 * 60 + 30)))
        assertEquals("1 h 12 min", duraEntreno(Instant.EPOCH, Instant.ofEpochSecond(72 * 60)))
        assertEquals("1 h", duraEntreno(Instant.EPOCH, Instant.ofEpochSecond(3600)))
        assertEquals(listOf("2:30", "1:00", "0:01", "0:00", "0:00"), listOf(150_000L, 59_001, 1, 0, -5000).map(::cuentaAtras))
        assertEquals(listOf("hoy", "ayer", "27 oct"), listOf("2026-11-03", "2026-11-02", "2026-10-27").map { diaEntreno(it, hoy) })
        assertEquals(listOf("+0,3", "−0,6", "igual"), listOf(.3, -.6, 0.0).map(::cambioEntreno))
    }

    @Test
    fun `una linea solo se parte tras sus puntos`() {
        assertEquals("8\u00a0×\u00a075\u00a0kg\u00a0· RIR\u00a02", sinPartir("8 × 75 kg · RIR 2"))
        assertEquals("3×12 por\u00a0lado\u00a0· 10\u00a0kg por\u00a0mano", sinPartir("3×12 por lado · 10 kg por mano"))
    }
}
