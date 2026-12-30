package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.Aviso
import io.github.odps.homeserver.nucleo.Respuesta
import io.github.odps.homeserver.nucleo.TipoAdjunto
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class NotificacionesTest {
    private fun aviso(app: String?) = Aviso("1", Instant.EPOCH, "Gimnasio: cobro de 30 €", " Mañana, en la tarjeta. ", app)

    @Test fun `tal cual, si no se pide otra cosa`() {
        assertEquals(Dicho("Gimnasio: cobro de 30 €", "Mañana, en la tarjeta."), aviso("gastos").dicho(false))
        assertEquals(Dicho("Talia", "Has gastado 120 €."), Respuesta("Has gastado 120 €.").dicho(false))
        assertEquals("Talia necesita tu respuesta", Respuesta("Toca para leerlo.", pregunta = true).dicho(false)!!.titulo)
    }

    @Test fun `ocultas, solo dicen de quien son`() {
        assertEquals(Dicho("Tienes un aviso de Gastos", null), aviso("gastos").dicho(true))
        assertEquals(Dicho("Tienes un aviso de Agenda", null), aviso("agenda").dicho(true)) // también un vencimiento
        assertEquals(Dicho("Tienes un aviso de Noticias", null), aviso("noticias").dicho(true))
        assertEquals(Dicho("Tienes un aviso de Talia", null), aviso("asistente").dicho(true))
        assertEquals(Dicho("Tienes un aviso de tu servidor", null), aviso(null).dicho(true))
        assertEquals(Dicho("Talia te ha contestado", null), Respuesta("Has gastado 120 €.").dicho(true))
        assertEquals(Dicho("Talia necesita tu respuesta", null), Respuesta("¿Lo apunto?", pregunta = true).dicho(true))
        assertNull(Respuesta(null).dicho(true))
    }

    @Test fun `compartir con Talia pregunta por lo que hay`() {
        assertEquals("Ya tienes una foto sin enviar. ¿La cambio?", preguntaSiCambia(TipoAdjunto.FOTO))
        assertEquals("Ya tienes un PDF sin enviar. ¿Lo cambio?", preguntaSiCambia(TipoAdjunto.PDF))
    }
}
