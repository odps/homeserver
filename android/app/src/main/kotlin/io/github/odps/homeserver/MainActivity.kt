package io.github.odps.homeserver

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import io.github.odps.homeserver.ui.AppsNativas
import io.github.odps.homeserver.ui.MesaPapeles
import io.github.odps.homeserver.ui.Raiz
import io.github.odps.homeserver.ui.Rutas
import io.github.odps.homeserver.ui.Tema
import kotlinx.coroutines.launch

/** Abrir la app que diga [APP]; el segundo, para añadir algo. Los puede mandar cualquiera: solo llevan a un sitio. */
const val VER_APP = "io.github.odps.homeserver.VER_APP"
const val ANADIR_EN = "io.github.odps.homeserver.ANADIR_EN"
const val APP = "app"

/** Con [VER_APP], qué abrir dentro. Solo lo atiende [AccesoActivity]: abrir una noticia la da por leída, y eso no lo decide otra app. */
private const val COSA = "cosa"
private const val SEGUIR_LEYENDO = "io.github.odps.homeserver.SEGUIR_LEYENDO"

/** Abre la app en [que], y cierra la página del navegador que hubiera encima. */
fun Context.abreLaApp(que: String?, app: String? = null) = startActivity(intentDe(que, app))

/** Con [cosa], por la actividad cerrada: es la única que puede traerla. */
internal fun Context.intentDe(que: String?, app: String? = null, cosa: String? = null): Intent =
    if (cosa != null) Intent(que, null, this, AccesoActivity::class.java).putExtra(APP, app).putExtra(COSA, cosa).setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_ANIMATION)
    else Intent(que, null, this, MainActivity::class.java).putExtra(APP, app)
        .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)

/**
 * Los accesos del icono (`xml/accesos.xml`). Android los abre cerrando lo que hubiera, y se perdería lo que se
 * estuviera escribiendo: lo que cierra es esta, que está sola en su tarea, y ella vuelve a la app como estaba.
 *
 * Y por aquí entra lo que se toca en un widget y hay que abrir dentro: no está exportada, y a la principal la llama cualquiera.
 */
class AccesoActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val app = intent.getStringExtra(APP)
        aplicacion.cosaTocada.value = intent.getStringExtra(COSA)?.let { cosa -> app?.let { it to cosa } }
        abreLaApp(intent.action, app)
        finish()
    }
}

private val PESTANAS = setOf(Rutas.NOTICIAS, Rutas.INICIO)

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

    /** Al salir, los widgets que solo enseñan se rehacen: la portada de un libro se baja después de saber por dónde va. */
    override fun onStop() {
        super.onStop()
        MesaPapeles.guarda() // con la cámara delante, Android puede cerrar la app
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PINTORES.forEach { it.enUnMomento(aplicacion) }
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
        if (intent.action == VER_APP || intent.action == ANADIR_EN) intent.getStringExtra(APP)?.takeIf { it in AppsNativas || intent.action == VER_APP && it in PESTANAS }?.let { app ->
            if (intent.action == ANADIR_EN) aplicacion.anadirEn.value = app
            aplicacion.appTocada.value = app
        }
        if (intent.action == SEGUIR_LEYENDO) aplicacion.seguirLeyendo.value = true
        if (intent.action == Intent.ACTION_VIEW) intent.data?.let(aplicacion.union::llega)
    }
}
