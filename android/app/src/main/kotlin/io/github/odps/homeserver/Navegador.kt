package io.github.odps.homeserver

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.widget.Toast
import androidx.browser.customtabs.CustomTabColorSchemeParams
import androidx.browser.customtabs.CustomTabsIntent
import androidx.compose.ui.graphics.toArgb
import androidx.core.net.toUri
import io.github.odps.homeserver.ui.Claro
import io.github.odps.homeserver.ui.Colores
import io.github.odps.homeserver.ui.Oscuro

/**
 * Abre una página en una ficha del navegador, encima de la app. Solo páginas: un titular
 * viene de fuera, y otro tipo de enlace podría abrir otra cosa.
 */
fun Context.abre(url: String, compartir: Boolean = false) {
    val uri = url.toUri()
    if (!esPagina(uri)) return dice("Ese enlace no se puede abrir.")
    val ficha = CustomTabsIntent.Builder()
        .setShowTitle(true)
        .setShareState(if (compartir) CustomTabsIntent.SHARE_STATE_ON else CustomTabsIntent.SHARE_STATE_OFF)
        .setDefaultColorSchemeParams(barra(Claro))
        .setColorSchemeParams(CustomTabsIntent.COLOR_SCHEME_DARK, barra(Oscuro))
        .build()
    try {
        ficha.launchUrl(this, uri)
    } catch (_: ActivityNotFoundException) {
        dice("No hay ningún navegador en este móvil.")
    }
}

fun Context.comparte(titulo: String, enlace: String) {
    val envio = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_SUBJECT, titulo).putExtra(Intent.EXTRA_TEXT, enlace)
    startActivity(Intent.createChooser(envio, null))
}

private fun esPagina(u: Uri) = u.scheme?.lowercase() in setOf("https", "http") && !u.host.isNullOrEmpty()

private fun barra(c: Colores) =
    CustomTabColorSchemeParams.Builder().setToolbarColor(c.paper.toArgb()).setNavigationBarColor(c.paper.toArgb()).build()

private fun Context.dice(texto: String) = Toast.makeText(this, texto, Toast.LENGTH_LONG).show()
