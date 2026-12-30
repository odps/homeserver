package io.github.odps.homeserver

import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DescansoEntrenoTest {
    /** Al actualizar, Android quita la cuenta atrás: hay que enterarse para volver a ponerla, y solo se lo dice el sistema. */
    @Test fun `se entera de que se ha actualizado la app, y no lo llama nadie mas`() {
        val manifiesto = File(System.getProperty("raiz"), "android/app/src/main/AndroidManifest.xml").readText()
        val suyo = Regex("<receiver[^>]*\"\\.DescansoEntreno\"[^>]*[^/]>.*?</receiver>", RegexOption.DOT_MATCHES_ALL).find(manifiesto)?.value.orEmpty()
        assertTrue(suyo, "android:exported=\"false\"" in suyo)
        assertEquals(listOf("android.intent.action.MY_PACKAGE_REPLACED"), Regex("<action android:name=\"([^\"]+)\"").findAll(suyo).map { it.groupValues[1] }.toList())
    }
}
