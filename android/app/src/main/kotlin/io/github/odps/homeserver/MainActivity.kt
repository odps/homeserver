package io.github.odps.homeserver

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import io.github.odps.homeserver.ui.MesaPapeles
import io.github.odps.homeserver.ui.Raiz
import io.github.odps.homeserver.ui.Tema
import kotlinx.coroutines.launch

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        if (!isTaskRoot) {
            finish()
            vuelveALaDeAbajo()
            return
        }
        if (savedInstanceState == null) {
            aplicacion.aMano.borraCamara() // si no es nueva, puede estar volviendo de la cámara
            atiende(intent)
        }
        aplicacion.push.alAbrir(nueva = savedInstanceState == null)
        setContent { Tema { Raiz(nucleo, aplicacion.union) } }
    }

    override fun onStart() {
        super.onStart()
        MesaPapeles.recoge(aplicacion)
        aplicacion.ambito.launch { aplicacion.push.repasa() }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        atiende(intent)
    }

    /**
     * La app ya está abierta, debajo de una página del navegador. Desde el icono, esa página se
     * queda; con un enlace para la app, se cierra. Uno de otra unión no toca nada: lo puede
     * mandar cualquiera.
     */
    private fun vuelveALaDeAbajo() {
        val enlace = intent.data.takeIf { intent.action == Intent.ACTION_VIEW } ?: return
        if (aplicacion.union.esDeOtraVez(enlace)) return
        startActivity(
            Intent(Intent.ACTION_VIEW, enlace, this, MainActivity::class.java)
                .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP),
        )
    }

    private fun atiende(intent: Intent) {
        // Desde «recientes», Android repite el enlace de la última vez.
        if (intent.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY != 0) return
        Notificaciones.avisoDe(intent)?.let { aplicacion.avisoTocado.value = it }
        if (Notificaciones.esDelChat(intent)) aplicacion.chatTocado.value = true
        CompraTocada.de(intent)?.let { aplicacion.compraTocada.value = it }
        if (intent.action == VER_HABITOS) aplicacion.appTocada.value = "habitos"
        if (intent.action == VER_LEER) aplicacion.appTocada.value = "leer"
        if (intent.action == Intent.ACTION_VIEW) intent.data?.let(aplicacion.union::llega)
    }
}
