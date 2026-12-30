package io.github.odps.homeserver

import androidx.compose.ui.graphics.Color
import io.github.odps.homeserver.ui.AcentoAgenda
import io.github.odps.homeserver.ui.AcentoLeer
import io.github.odps.homeserver.ui.AcentoLibros
import io.github.odps.homeserver.ui.Claro
import io.github.odps.homeserver.ui.Oscuro
import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class WidgetsColoresTest {
    private val main = File(System.getProperty("raiz")!!, "android/app/src/main")

    @Test
    fun `los colores de los widgets son los de la app`() {
        fun de(carpeta: String) = Regex("""<color name="(\w+)">#(\w{6})<""").findAll(main.resolve("res/$carpeta/widgets.xml").readText()).associate { it.groupValues[1] to it.groupValues[2] }
        fun hex(c: Color) = "%06x".format(c.value.toLong() ushr 32 and 0xffffff)
        fun son(c: List<Color>) = listOf("rule", "rule_soft", "danger", "agenda", "leer", "libros").zip(c.map(::hex)).toMap()
        assertEquals(son(listOf(Claro.rule, Claro.ruleSoft, Claro.danger, AcentoAgenda.claro, AcentoLeer.claro, AcentoLibros.claro)), de("values"))
        assertEquals(son(listOf(Oscuro.rule, Oscuro.ruleSoft, Oscuro.danger, AcentoAgenda.oscuro, AcentoLeer.oscuro, AcentoLibros.oscuro)), de("values-night"))
    }

    @Test
    fun `lo de los widgets que solo ensenan no se puede cambiar desde fuera`() {
        val suyos = main.resolve("kotlin/io/github/odps/homeserver").listFiles()!!.filter { it.name.startsWith("Widget") && it.name !in setOf("WidgetCompra.kt", "WidgetHabitos.kt") }
        assertEquals(5, suyos.size)
        suyos.forEach { f ->
            val texto = f.readText()
            assertFalse(f.name, "MUTABLE" in texto.replace("FLAG_IMMUTABLE", "") || "PendingIntentTemplate" in texto)
            // Y ninguno mira lo que no puede salir en la pantalla de inicio.
            listOf("gastos", "papeles", "cartera", "dossier").forEach { assertFalse("${f.name}: $it", "nucleo.$it" in texto) }
        }
        val manifiesto = main.resolve("AndroidManifest.xml").readText()
        Regex("""<(?:receiver|activity)\s[^>]*android:name="\.(?:Widget|PonAgenda)[^>]*>""").findAll(manifiesto).toList().let { hay ->
            assertEquals(7, hay.size)
            hay.forEach { assertTrue(it.value, "android:exported=\"false\"" in it.value) }
        }
    }
}
