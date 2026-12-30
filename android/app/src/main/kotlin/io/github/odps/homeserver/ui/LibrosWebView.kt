package io.github.odps.homeserver.ui

import android.annotation.SuppressLint
import android.content.Context
import android.view.View
import android.view.ViewGroup
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebMessage
import android.webkit.WebMessagePort
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.core.net.toUri
import androidx.core.view.doOnLayout
import io.github.odps.homeserver.nucleo.Fichero
import io.github.odps.homeserver.nucleo.Libro
import io.github.odps.homeserver.nucleo.LibroSitio
import java.io.ByteArrayInputStream
import java.io.IOException
import java.io.InputStream
import org.json.JSONObject

// No existe ni puede existir (RFC 2606): lo que no conteste [contesta] no tiene a dónde ir.
private const val ORIGEN = "https://lector.invalid"

// La de la web (apps/libros/web.go), más cerrada. El libro se pinta en iframes `blob:`, que la heredan: sus
// scripts no se ejecutan, y no puede pedir nada de fuera, ni con un estilo ni con una imagen. Los nuestros, por su
// nombre y no con 'self': /libro/ también es de este origen, y da lo que diga el libro.
private const val CSP = "default-src 'none'; script-src $ORIGEN/lector.js $ORIGEN/foliate/; style-src 'unsafe-inline' blob:; img-src blob: data:; font-src blob: data:; " +
    "media-src blob:; frame-src blob:; connect-src 'self' blob:; base-uri 'none'; form-action 'none'"

private val CABECERAS = mapOf(
    "Content-Security-Policy" to CSP, "X-Content-Type-Options" to "nosniff", "Referrer-Policy" to "no-referrer",
    "X-DNS-Prefetch-Control" to "off", "Cache-Control" to "no-store",
)

private val TROZO = Regex("/libro/(\\d{1,12})-(\\d{1,12})")
private val PROPIO = Regex("/(lector\\.html|lector\\.js|foliate/[a-z0-9-]+\\.js|foliate/vendor/[a-z0-9-]+\\.js)")

/**
 * foliate-js, el lector de la web, en un WebView sin red, ficheros, contenido, cookies ni nada guardado. Con la
 * página solo se habla por un puerto de mensajes, que no ven los iframes del libro: no hay objetos de la app dentro.
 */
@SuppressLint("SetJavaScriptEnabled") // solo el de los assets: lo asegura la CSP
class LibrosWebView(
    contexto: Context, private val libro: Libro, private val fichero: Fichero, private val abre: LibroSitio?,
    private var como: LibrosComo, private val oye: LibrosOye,
) : LibrosMando {
    private val assets = contexto.assets
    private var puerto: WebMessagePort? = null
    private var cerrado = false

    val vista = WebView(contexto).apply {
        settings.apply {
            javaScriptEnabled = true
            blockNetworkLoads = true // lo nuestro llega por shouldInterceptRequest, que va antes
            allowFileAccess = false
            allowContentAccess = false
            domStorageEnabled = false
            cacheMode = WebSettings.LOAD_NO_CACHE
            safeBrowsingEnabled = false // no hay páginas que mirar
            setGeolocationEnabled(false)
            setSupportZoom(false)
        }
        overScrollMode = View.OVER_SCROLL_NEVER
        isVerticalScrollBarEnabled = false
        isHorizontalScrollBarEnabled = false
        setBackgroundColor(como.fondo.toArgb())
        webViewClient = Cliente()
        loadUrl("$ORIGEN/lector.html")
    }

    private inner class Cliente : WebViewClient() {
        override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest) = contesta(request)

        // De aquí no se sale. Pero también pregunta por los iframes `blob:`, que son los capítulos: con un sí, no se cargarían.
        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = request.isForMainFrame || request.url.scheme != "blob"

        override fun onPageFinished(view: WebView, url: String) {
            if (puerto != null || url != "$ORIGEN/lector.html") return
            view.doOnLayout { conecta(view) } // sin ancho no sabría qué cabe en una página
        }

        private fun conecta(view: WebView) {
            if (puerto != null || cerrado) return
            val (este, otro) = view.createWebMessageChannel()
            puerto = este
            este.setWebMessageCallback(object : WebMessagePort.WebMessageCallback() {
                override fun onMessage(port: WebMessagePort, message: WebMessage) = llega(JSONObject(message.data))
            })
            // Un navegador del sistema muy viejo no entiende el lector: sin esto, «Abriendo…» para siempre.
            view.evaluateJavascript("!!customElements.get('foliate-view')") { if (it != "true" && !cerrado) oye.mal() }
            view.postWebMessage(WebMessage("", arrayOf(otro)), ORIGEN.toUri())
            manda("abre", *comoVa(), "nombre" to "libro.${libro.formato}", "tamano" to fichero.tamano, *sitio(abre))
        }

        // Un libro que agota la memoria se lleva su proceso, y sin esto también la app. O se lo lleva Android con la app detrás.
        override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
            puerto = null
            if (!cerrado) oye.mal(seFue = !detail.didCrash())
            return true
        }
    }

    private fun llega(m: JSONObject) {
        fun texto(n: String) = m.optString(n).ifEmpty { null }
        when (m.optString("que")) {
            "va" -> oye.va(texto("lugar") ?: return, m.optDouble("parte", 0.0), texto("texto"), m.optBoolean("suya"), texto("a"))
            "centro" -> oye.centro()
            "enlace" -> texto("a")?.let(oye::enlace)
            "mal" -> oye.mal()
            "abierto" -> {
                val i = m.getJSONArray("indice")
                oye.abierto((0 until i.length()).map { n -> i.getJSONObject(n).let { LibrosCapitulo(it.optString("texto"), it.optString("a"), it.optInt("nivel")) } })
            }
        }
    }

    private fun manda(que: String, vararg con: Pair<String, Any?>) {
        puerto?.postMessage(WebMessage(JSONObject(mapOf("que" to que, *con)).toString()))
    }

    private fun comoVa(): Array<Pair<String, Any?>> {
        fun Color.web() = "#%06x".format(toArgb() and 0xffffff)
        return arrayOf("fondo" to como.fondo.web(), "tinta" to como.tinta.web(), "enlace" to como.enlace.web(), "oscuro" to como.oscuro, "impone" to como.impone, "letra" to como.letra)
    }
    private fun sitio(s: LibroSitio?) = arrayOf<Pair<String, Any?>>("lugar" to s?.lugar, "parte" to s?.parte)

    override fun sigue() = manda("sigue")
    override fun vuelve() = manda("vuelve")
    override fun aParte(parte: Double) = manda("parte", "parte" to parte)
    override fun a(capitulo: LibrosCapitulo) = manda("a", "a" to capitulo.a)
    override fun aSitio(s: LibroSitio) = manda("lugar", *sitio(s))
    override fun ajusta(como: LibrosComo) {
        if (como == this.como) return
        this.como = como
        vista.setBackgroundColor(como.fondo.toArgb())
        manda("ajusta", *comoVa())
    }

    override fun close() {
        cerrado = true
        puerto?.close()
        puerto = null
        (vista.parent as? ViewGroup)?.removeView(vista)
        vista.destroy()
        fichero.close()
    }

    /** Todo lo que pide la página, en un hilo del navegador. null sería «a la red»: solo para lo que va dentro del propio libro. */
    private fun contesta(p: WebResourceRequest): WebResourceResponse? {
        if (p.url.scheme == "data" || p.url.scheme == "blob") return null
        val ruta = p.url.path.orEmpty()
        val nuestra = p.method == "GET" && p.url.toString().startsWith("$ORIGEN/") && ".." !in ruta
        try {
            val trozo = TROZO.matchEntire(ruta)
            if (nuestra && trozo != null) {
                val (desde, hasta) = trozo.destructured
                return bien("application/octet-stream", null, Trozo(fichero, desde.toLong(), hasta.toLong()))
            }
            if (nuestra && PROPIO.matches(ruta)) return bien(if (ruta.endsWith(".js")) "text/javascript" else "text/html", "utf-8", assets.open("libros$ruta"))
        } catch (_: IOException) {
        }
        return WebResourceResponse("text/plain", "utf-8", 404, "No", CABECERAS, ByteArrayInputStream(ByteArray(0)))
    }

    private fun bien(tipo: String, letras: String?, que: InputStream) = WebResourceResponse(tipo, letras, 200, "OK", CABECERAS, que)

    /** Un trozo del libro, que se descifra según se lee. */
    private class Trozo(private val de: Fichero, private var va: Long, private val hasta: Long) : InputStream() {
        override fun read(): Int = ByteArray(1).let { if (read(it, 0, 1) < 0) -1 else it[0].toInt() and 0xff }
        override fun read(b: ByteArray, off: Int, len: Int): Int {
            if (len == 0) return 0
            val n = if (va >= hasta) 0 else de.lee(va, b, off, minOf(len.toLong(), hasta - va).toInt())
            va += n
            return if (n == 0) -1 else n
        }

        override fun available() = (hasta - va).coerceIn(0, Int.MAX_VALUE.toLong()).toInt()
    }
}
