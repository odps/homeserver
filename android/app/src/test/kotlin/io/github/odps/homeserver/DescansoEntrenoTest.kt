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

    /** Sin esto, con la pantalla apagada hay móviles que no avisan hasta que se enciende. */
    @Test fun `la cuenta la lleva un servicio en primer plano, cerrado`() {
        val manifiesto = File(System.getProperty("raiz"), "android/app/src/main/AndroidManifest.xml").readText()
        val suyo = Regex("<service[^>]*\"\\.ServicioDescanso\"[^>]*>").find(manifiesto)?.value.orEmpty()
        assertTrue(suyo, "android:exported=\"false\"" in suyo && "android:foregroundServiceType=\"specialUse\"" in suyo)
        listOf("FOREGROUND_SERVICE", "FOREGROUND_SERVICE_SPECIAL_USE", "WAKE_LOCK").forEach { assertTrue(it, "\"android.permission.$it\"" in manifiesto) }
    }
}
