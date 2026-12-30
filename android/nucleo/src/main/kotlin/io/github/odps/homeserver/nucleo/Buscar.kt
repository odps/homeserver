package io.github.odps.homeserver.nucleo

import java.text.Normalizer
import java.time.ZoneId

// Buscar en lo que ya está en el móvil: nada sale a la red. No se mira en Papeles, Cartera, Gastos ni Dossier, que van
// aparte, ni en lo que tienen de ellos los avisos y la agenda; tampoco en el chat ni en el diario, que hablan de todo.

/** Donde se busca, por el orden en que sale. */
val DONDE_SE_BUSCA = listOf("agenda", "compra", "libros", "leer", "noticias", "series", "entreno", "habitos", "casa", "coche", "avisos")

private const val DIGESTS = 7 // los días de noticias que se miran
private val TILDES = Regex("\\p{Mn}+")

private fun String.llana() = Normalizer.normalize(this, Normalizer.Form.NFD).replace(TILDES, "").lowercase()

/** [app]: uno de [DONDE_SE_BUSCA]. [enlace]: el de una noticia. */
class Hallazgo(val app: String, val titulo: String, val detalle: String = "", val dia: String? = null, val enlace: String? = null, mas: String = "") {
    // Quitar las tildes cuesta: una vez, y no con cada letra que se escribe.
    internal val llano = "$titulo $detalle $mas".llana()
}

/** Lo que tiene todas las palabras de [texto], sin mirar tildes ni mayúsculas. Con menos de dos letras, nada. */
fun List<Hallazgo>.busca(texto: String): List<Hallazgo> {
    val palabras = texto.llana().split(' ', '\n').filter { it.isNotEmpty() }
    if (palabras.sumOf { it.length } < 2) return emptyList()
    return filter { h -> palabras.all { it in h.llano } }
}

/** Todo lo guardado en lo que se puede buscar. Lee el disco: una vez, al abrir el buscador. */
suspend fun Homeserver.paraBuscar(): List<Hallazgo> {
    val hay = ArrayList<Hallazgo>()
    val suyas = enLocal {
        portada.carga()
        portada.estado.value.valor?.apps?.mapTo(HashSet()) { it.id }
    }.orEmpty()
    suspend fun de(app: String, pon: suspend (MutableList<Hallazgo>) -> Unit) {
        if (app in suyas) pon(hay)
    }
    de("agenda") { l ->
        val hoy = "${reloj.instant().atZone(ZoneId.of("Europe/Madrid")).toLocalDate()}"
        val v = agenda.hoy.loGuardado()
        v?.tareas.orEmpty().filter { !it.hecha && !it.esDePapeles }.forEach { l += Hallazgo("agenda", it.titulo, listOfNotNull("Tarea", it.hora, it.lugar).joinToString(" · "), it.dia, mas = it.notas.orEmpty()) }
        val dias = v?.dias.orEmpty() + agenda.meses.guardadas().flatMap { m -> agenda.meses[m].loGuardado()?.dias.orEmpty() }
        // Lo que se repite, una vez: la próxima. Lo pasado, detrás y del más cercano al más lejano.
        val (luego, antes) = dias.flatMap { it.sucesos }.filter { !it.esDePapeles }.sortedBy { it.dia }.partition { (it.ultimo ?: it.dia) >= hoy }
        (luego + antes.reversed()).distinctBy { it.id }.forEach { l += Hallazgo("agenda", it.titulo, listOfNotNull(it.empieza, it.lugar).joinToString(" · "), it.dia, mas = it.notas.orEmpty()) }
    }
    de("compra") { l ->
        val v = compra.loGuardado()
        v?.secciones.orEmpty().forEach { s -> s.cosas.forEach { l += Hallazgo("compra", it.nombre, listOfNotNull(it.cantidad, it.nota, if (it.hecha) "en el carro" else null).joinToString(" · ")) } }
        v?.porMandar.orEmpty().forEach { l += Hallazgo("compra", it.texto) }
    }
    de("libros") { l ->
        val todos = libros.biblioteca.loGuardado()?.libros ?: libros.inicio.loGuardado()?.leyendo.orEmpty()
        todos.forEach { l += Hallazgo("libros", it.titulo, listOfNotNull(it.autores.joinToString(", ").ifEmpty { null }, it.serie).joinToString(" · ")) }
    }
    de("leer") { l -> leer.lista.loGuardado()?.filas.orEmpty().forEach { l += Hallazgo("leer", it.titulo.ifEmpty { it.enlace }, listOfNotNull(it.sitio.ifEmpty { null }, if (it.archivado) "archivado" else null).joinToString(" · ")) } }
    de("noticias") { l ->
        val de = enLocal {
            dias.carga()
            (listOf(null) + dias.estado.value.valor?.dias.orEmpty().take(DIGESTS).map { it.dia }).mapNotNull { d -> (digest(d) as Homeserver.Guardable).run { carga(); estado.value.valor } }
        }
        de.distinctBy { it.dia }.flatMap { d -> d.secciones.flatMap { s -> s.noticias.map { d.dia to it } } }.distinctBy { it.second.enlace }
            .forEach { (dia, n) -> l += Hallazgo("noticias", n.titulo, n.medio, dia, n.enlace, mas = n.extracto.orEmpty()) }
    }
    de("series") { l -> series.lista.loGuardado()?.series.orEmpty().forEach { l += Hallazgo("series", it.nombre, it.comoVa?.nombre.orEmpty()) } }
    de("entreno") { l -> entreno.hoy.loGuardado()?.rutinas.orEmpty().forEach { r -> l += Hallazgo("entreno", r.nombre, r.ejercicios.joinToString(", ") { it.nombre }) } }
    de("habitos") { l -> habitos.pantalla.loGuardado()?.habitos.orEmpty().filter { !it.archivado }.forEach { l += Hallazgo("habitos", it.nombre) } }
    de("casa") { l -> casa.hoy.loGuardado()?.tareas.orEmpty().forEach { l += Hallazgo("casa", it.nombre, it.nota.orEmpty(), "${it.toca}") } }
    de("coche") { l -> coche.todo.loGuardado()?.vehiculos.orEmpty().forEach { c -> c.tareas.forEach { l += Hallazgo("coche", it.nombre, c.nombre, it.dia?.toString()) } } }
    val avisos = enLocal {
        bandeja.carga()
        bandeja.estado.value.valor?.avisos.orEmpty()
    }
    // Los de Agenda no: repiten lo que ya sale, y los de un vencimiento dicen qué documento es.
    avisos.filter { it.app == null || it.app in suyas && it.app in DONDE_SE_BUSCA && it.app != "agenda" }.forEach {
        hay += Hallazgo("avisos", it.titulo, it.cuerpo.orEmpty().lineSequence().firstOrNull().orEmpty(), "${it.hora.atZone(ZoneId.systemDefault()).toLocalDate()}", mas = it.cuerpo.orEmpty())
    }
    return hay.filter { it.titulo.isNotBlank() }
}
