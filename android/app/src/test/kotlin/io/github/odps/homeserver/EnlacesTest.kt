package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.Aviso
import io.github.odps.homeserver.ui.AppsNativas
import io.github.odps.homeserver.ui.Rutas
import io.github.odps.homeserver.ui.Sitio
import io.github.odps.homeserver.ui.enlaceDe
import io.github.odps.homeserver.ui.sitioDe
import java.io.File
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class EnlacesTest {
    private val todas = AppsNativas.keys + setOf("noticias", "otra")
    private fun va(enlace: String, suyas: Set<String>? = todas, chat: Boolean = true) = sitioDe(enlace, suyas, chat)

    @Test
    fun `cada app a su pantalla`() {
        AppsNativas.keys.forEach { assertEquals(it, Sitio.Aqui("app/$it"), va("/$it/")) }
        assertEquals(Sitio.Aqui("app/agenda"), va("/agenda"))
        assertEquals(Sitio.Aqui(Rutas.INICIO), va("/"))
        assertEquals(Sitio.Aqui(Rutas.NOTICIAS), va("/noticias/"))
        assertEquals(Sitio.Aqui("noticias/2026-12-30"), va("/noticias/dia/2026-12-30"))
        assertEquals(Sitio.Aqui(Rutas.AVISOS), va("/avisos/"))
        assertEquals(Sitio.Aqui(Rutas.TALIA), va("/asistente/"))
    }

    @Test
    fun `lo que no tiene pantalla se abre en la web`() {
        listOf("/agenda/correo/3", "/agenda/?dia=2026-12-30", "/agenda/#hoy", "/hilo/paso/3", "/noticias/dia/ayer", "/administracion/#security", "/_cuenta", "/otra/")
            .forEach { assertEquals(it, Sitio.EnLaWeb, va(it)) }
        assertEquals(Sitio.EnLaWeb, va("/asistente/", chat = false))
    }

    @Test
    fun `una app con candado nunca sale por la web`() {
        assertEquals(setOf("cartera", "papeles"), AppsNativas.values.filter { it.candado }.map { it.id }.toSet())
        listOf("cartera", "papeles").forEach { app ->
            listOf("/$app", "/$app/", "/$app/3", "/$app/?q=x", "/$app#x", "/$app/a%20b")
                .forEach { assertEquals(it, Sitio.Aqui("app/$app"), va(it)) }
            listOf("/agenda/../$app/", "/agenda/%2e%2e/$app/", "/agenda/%2E./$app/", "/./$app/", "//$app/", "/%63${app.drop(1)}/", "/agenda/..%2f$app", "/agenda//$app/", "/${app.uppercase()}/")
                .forEach { assertEquals(it, Sitio.Ninguno, va(it)) }
        }
    }

    @Test
    fun `un enlace de fuera o falso no es de aqui`() {
        listOf(
            "", "agenda/", "https://prueba.example/agenda/", "//prueba.example/agenda/", "/\\prueba.example/", "/agenda/\\..\\", "javascript:alert(1)",
            "intent:#Intent;end", "file:///data/", "/agenda/\n", " /agenda/", "/agenda/\u0000", "/app:8443/",
        ).forEach { assertEquals(it, Sitio.Ninguno, va(it)) }
    }

    @Test
    fun `una app que no es de la cuenta la contesta el servidor`() {
        assertEquals(Sitio.EnLaWeb, va("/cartera/", suyas = setOf("agenda")))
        assertEquals(Sitio.Aqui("app/cartera"), va("/cartera/", suyas = null)) // aún no se sabe: detrás de la huella
    }

    @Test
    fun `un aviso de dossier sabe de quien es`() {
        val a = Aviso(id = "1", titulo = "x", hora = Instant.EPOCH)
        assertEquals(null, enlaceDe(a))
        assertEquals("/dossier/", enlaceDe(a.copy(app = "dossier")))
        assertEquals("/agenda/", enlaceDe(a.copy(app = "agenda", enlace = "/agenda/")))
    }

    @Test
    fun `de otra app solo se leen sus ficheros`() {
        val yo = "io.github.odps.homeserver"
        assertTrue(esDeFuera("content", "media", yo))
        assertTrue(esDeFuera("content", "10@com.android.providers.media.documents", yo))
        assertFalse(esDeFuera("file", null, yo))
        assertFalse(esDeFuera("file", "media", yo))
        assertFalse(esDeFuera("content", "$yo.camara", yo))
        assertFalse(esDeFuera("content", "0@$yo.camara", yo))
        assertFalse(esDeFuera("content", null, yo))
        assertFalse(esDeFuera(null, null, yo))
    }

    @Test
    fun `los accesos del icono piden lo que la app atiende`() {
        val main = File("src/main")
        val xml = main.resolve("res/xml/accesos.xml").readText()
        val codigo = main.walk().filter { it.extension == "kt" }.joinToString("\n") { it.readText() }
        val acciones = Regex("""android:action="([^"]+)"""").findAll(xml).map { it.groupValues[1] }.toList()
        assertEquals(4, acciones.size)
        acciones.forEach { assertTrue(it, "\"$it\"" in codigo) }
        Regex("""android:value="([^"]+)"""").findAll(xml).forEach { assertTrue(it.groupValues[1] in AppsNativas) }
    }
}
