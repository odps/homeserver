package io.github.odps.homeserver

import io.github.odps.homeserver.ui.Acento
import io.github.odps.homeserver.ui.AcentoAgenda
import io.github.odps.homeserver.ui.AcentoCompra
import io.github.odps.homeserver.ui.AcentoInicio
import io.github.odps.homeserver.ui.AcentoLibros
import io.github.odps.homeserver.ui.AcentoNoticias
import io.github.odps.homeserver.ui.AcentoTalia
import io.github.odps.homeserver.ui.AppsNativas
import io.github.odps.homeserver.ui.Claro
import io.github.odps.homeserver.ui.Colores
import io.github.odps.homeserver.ui.Letra
import io.github.odps.homeserver.ui.Medida
import io.github.odps.homeserver.ui.Oscuro
import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Test

/** Los colores y las medidas de la app son los de la web. */
class TokensTest {
    private val raiz = File(System.getProperty("raiz")!!)
    private val tokens = raiz.resolve("platform/ui/tokens.json").readText()

    private fun hex(color: Long) = "#%06x".format(color ushr 32 and 0xffffff)

    /** Los campos de una clase, con el nombre que tienen en el CSS: ruleSoft → rule-soft. */
    private fun campos(c: Colores) = Colores::class.java.declaredFields.filter { it.type == Long::class.java }.associate {
        it.isAccessible = true
        it.name.replace(Regex("([A-Z]|\\d)")) { m -> "-" + m.value.lowercase() } to hex(it.getLong(c))
    }

    @Test
    fun `los colores son los de tokens json`() {
        val web = Regex(""""name": "([a-z0-9-]+)", "light": "(#\w{6})", "dark": "(#\w{6})"""").findAll(tokens).map { it.destructured }
            // Subir y bajar son de las gráficas, que aquí no hay; el azul de la matrícula, de Coche.
            .filter { (n) -> !n.startsWith("up") && !n.startsWith("down") && n != "matricula" }.toList()
        assertEquals(web.associate { (n, claro) -> n to claro }, campos(Claro))
        assertEquals(web.associate { (n, _, oscuro) -> n to oscuro }, campos(Oscuro))
    }

    @Test
    fun `las letras y las medidas son las de tokens json`() {
        fun valor(nombre: String): Float {
            val v = Regex(""""name": "$nombre", "value": "(?:clamp\((?:min\()?)?([\d.]+)(rem|px)""").find(tokens)!!.destructured
            return v.component1().toFloat() * if (v.component2() == "rem") 16 else 1
        }
        mapOf(
            "t-label" to Letra.label, "t-small" to Letra.small, "t-body" to Letra.body, "t-text" to Letra.text,
            "t-value" to Letra.value, "t-head" to Letra.head, "t-title" to Letra.title,
        ).forEach { (n, l) -> assertEquals(n, valor(n), l.value, .01f) }
        mapOf(
            "r-s" to Medida.rS, "r" to Medida.r, "r-l" to Medida.rL,
            "s1" to Medida.s1, "s2" to Medida.s2, "s3" to Medida.s3, "s4" to Medida.s4, "s5" to Medida.s5,
        ).forEach { (n, m) -> assertEquals(n, valor(n), m.value, .01f) }
    }

    @Test
    fun `los acentos son los de sus paginas`() {
        fun compara(fichero: String, a: Acento, desde: String = "") {
            val (claro, oscuro) = Regex("""ui\.Accent\{Light: "(#\w+)", Dark: "(#\w+)"""").find(raiz.resolve(fichero).readText().substringAfter(desde))!!.destructured
            assertEquals(fichero, claro to oscuro, hex(a.claro.value.toLong()) to hex(a.oscuro.value.toLong()))
        }
        compara("internal/gateway/hub/hub.go", AcentoInicio)
        // Las que llevan a otra dentro lo tienen donde lo ven las dos.
        compara("platform/juntas/juntas.go", AcentoNoticias, "var Noticias =")
        compara("platform/juntas/juntas.go", AcentoAgenda, "var Agenda =")
        compara("apps/asistente/app.go", AcentoTalia)
        compara("apps/compra/web.go", AcentoCompra)
        // Dossier está en otro repositorio, Libros tiene su propia hoja de estilo, y Hábitos y Guardados van en la web con el de la que las lleva.
        AppsNativas.values.filter { it.id !in setOf("dossier", "libros", "agenda", "habitos", "leer") }.forEach { compara("apps/${it.id}/web.go", it.acento) }
        val libros = Regex("""--accent: (#\w{6});""").findAll(raiz.resolve("apps/libros/web/assets/app.css").readText()).map { it.groupValues[1] }.distinct().toList()
        assertEquals(libros, listOf(AcentoLibros.claro, AcentoLibros.oscuro).map { hex(it.value.toLong()) })
    }

    @Test
    fun `los colores del arranque y del widget son los de la app`() {
        fun enXml(carpeta: String) = Regex("""<color name="(\w+)">(#\w{6})<""").findAll(raiz.resolve("android/app/src/main/res/$carpeta/colores.xml").readText())
            .associate { it.groupValues[1] to it.groupValues[2] }
        fun compara(carpeta: String, c: Colores, compra: Long) {
            val suyos = enXml(carpeta)
            assertEquals(setOf("paper", "card", "ink", "muted", "field", "compra"), suyos.keys)
            assertEquals((campos(c) + ("compra" to hex(compra))).filterKeys { it in suyos }, suyos)
        }
        compara("values", Claro, AcentoCompra.claro.value.toLong())
        compara("values-night", Oscuro, AcentoCompra.oscuro.value.toLong())
    }
}
