package io.github.odps.homeserver.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import io.github.odps.homeserver.nucleo.Homeserver

/** Una app con pantalla aquí. Las demás se abren en la web. */
class AppNativa(
    /** El del servidor: «gastos». */
    val id: String,
    val titulo: String,
    val acento: Acento,
    /** Pide la huella y no sale en capturas: [Puerta]. */
    val candado: Boolean = false,
    /** Lleva su propia navegación por dentro, con `BackHandler`; `vuelve` va a donde se abrió: casi siempre, el inicio. */
    val pantalla: @Composable (Homeserver, () -> Unit) -> Unit,
)

/** Todas. El inicio y la navegación salen de aquí. */
val AppsNativas = listOf(
    AppNativa("compra", "Compra", AcentoCompra) { n, vuelve -> PantallaCompra(n, vuelve) },
    AppNativa("agenda", "Agenda", AcentoAgenda) { n, vuelve -> PantallaAgenda(n, vuelve) },
    AppNativa("cartera", "Cartera", AcentoCartera, candado = true) { n, vuelve -> PantallaCartera(n, vuelve) },
    AppNativa("casa", "Casa", AcentoCasa) { n, vuelve -> PantallaCasa(n, vuelve) },
    AppNativa("coche", "Coche", AcentoCoche) { n, vuelve -> PantallaCoche(n, vuelve) },
    AppNativa("dossier", "Dossier", AcentoDossier) { n, vuelve -> PantallaDossier(n, vuelve) },
    AppNativa("entreno", "Entreno", AcentoEntreno) { n, vuelve -> PantallaEntreno(n, vuelve) },
    AppNativa("gastos", "Gastos", AcentoGastos) { n, vuelve -> PantallaGastos(n, vuelve) },
    AppNativa("habitos", "Hábitos", AcentoHabitos) { n, vuelve -> PantallaHabitos(n, vuelve) },
    AppNativa("hilo", "Hilo", AcentoHilo) { n, vuelve -> PantallaHilo(n, vuelve) },
    AppNativa("leer", "Guardados", AcentoLeer) { n, vuelve -> PantallaLeer(n, vuelve) },
    AppNativa("libros", "Libros", AcentoLibros) { n, vuelve -> PantallaLibros(n, vuelve) },
    AppNativa("papeles", "Papeles", AcentoPapeles, candado = true) { n, vuelve -> PantallaPapeles(n, vuelve) },
    AppNativa("series", "Series", AcentoSeries) { n, vuelve -> PantallaSeries(n, vuelve) },
).associateBy { it.id }

@Composable
fun PantallaApp(app: AppNativa, nucleo: Homeserver, vuelve: () -> Unit) = Tema(app.acento) {
    if (app.candado) Puerta(app, nucleo, vuelve) { app.pantalla(nucleo, vuelve) } else app.pantalla(nucleo, vuelve)
}

/** Mientras una app no tiene pantalla: abre la web nada más entrar. */
@Composable
fun AunEnLaWeb(id: String, nucleo: Homeserver, vuelve: () -> Unit) {
    val web = web(nucleo)
    var abierta by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        if (!abierta) web.abre(app = id)
        abierta = true
    }
    Column(Modifier.fillMaxSize()) {
        AltoApp(AppsNativas.getValue(id).titulo, "", vuelve)
        Vacio("Está en la web", texto = "Se abre en el navegador, ya con tu cuenta.", modifier = Modifier.padding(horizontal = Medida.s3), boton = "Abrir en la web") { web.abre(app = id) }
    }
}
