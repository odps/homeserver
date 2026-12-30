package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.Aviso
import java.time.LocalDate

/** Las de la navegación de [Raiz]. */
object Rutas {
    const val INICIO = "inicio"
    const val NOTICIAS = "noticias"
    const val DIA = "noticias/{dia}"
    const val TALIA = "talia"
    const val APP = "app/{id}"
    const val AVISOS = "avisos"
    const val YO = "yo"

    fun app(id: String) = "app/$id"
    fun dia(dia: String) = "noticias/$dia"
}

/** Adónde lleva un enlace de un aviso o de Talia. */
sealed interface Sitio {
    /** Una pantalla de aquí. */
    data class Aqui(val ruta: String) : Sitio
    data object EnLaWeb : Sitio

    /** No es una ruta de tu servidor: no se abre. */
    data object Ninguno : Sitio
}

// La app tiene que ir escrita tal cual: «/%63artera/» también es Cartera para el servidor, y se saltaría su huella.
private val camino = Regex("/([a-z0-9_-]+)(?:/(.*))?")
private val escondido = Regex("%(2e|2f|5c)", RegexOption.IGNORE_CASE) // punto, barra y barra invertida

/**
 * De «/agenda/» a su pantalla. Una página de dentro («/libros/ficha/3») se abre en la web, que es quien la conoce;
 * las que llevan candado, nunca: allí no hay huella que poner. [suyas]: las apps de la cuenta, o null si aún no se sabe.
 */
fun sitioDe(enlace: String, suyas: Set<String>?, chat: Boolean): Sitio {
    if (enlace.any { it.isISOControl() || it.isWhitespace() || it == '\\' }) return Sitio.Ninguno
    val hasta = enlace.indexOfAny(charArrayOf('?', '#')).takeIf { it >= 0 } ?: enlace.length
    if (enlace == "/") return Sitio.Aqui(Rutas.INICIO)
    val (app, dentro) = camino.matchEntire(enlace.take(hasta))?.destructured ?: return Sitio.Ninguno
    val trozos = dentro.split('/')
    if (escondido in dentro || trozos.any { it == "." || it == ".." } || "" in trozos.dropLast(1)) return Sitio.Ninguno
    val entera = dentro.isEmpty() && hasta == enlace.length // la app, y no una página suya
    val nativa = AppsNativas[app]
    return when {
        app == "avisos" && entera -> Sitio.Aqui(Rutas.AVISOS)
        app == "asistente" && entera && chat -> Sitio.Aqui(Rutas.TALIA)
        suyas != null && app !in suyas -> Sitio.EnLaWeb // el servidor dirá por qué no
        app == "noticias" && entera -> Sitio.Aqui(Rutas.NOTICIAS)
        app == "noticias" && trozos.size == 2 && trozos[0] == "dia" && esDia(trozos[1]) -> Sitio.Aqui(Rutas.dia(trozos[1]))
        nativa != null && (entera || nativa.candado) -> Sitio.Aqui(Rutas.app(app))
        else -> Sitio.EnLaWeb
    }
}

private fun esDia(s: String) = runCatching { LocalDate.parse(s) }.isSuccess

/** El enlace de un aviso. Los de Dossier van a otro puerto, y el servidor no lo da: se sabe por su app. */
fun enlaceDe(a: Aviso): String? = a.enlace ?: "/dossier/".takeIf { a.app == "dossier" }
