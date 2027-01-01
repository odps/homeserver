package io.github.odps.homeserver.ui

import android.content.res.AssetManager
import android.util.Xml
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import java.io.IOException
import org.xmlpull.v1.XmlPullParser
import org.xmlpull.v1.XmlPullParserException

/** Iconos de línea, con los mismos trazos que los de la web. */
object Iconos {
    val inicio = linea("M4 11 12 4.5 20 11M6 9.6V19.5H18V9.6M10 19.5v-5h4v5")
    val noticias = linea("M4 5h13v13a2 2 0 0 0 2 2H6a2 2 0 0 1-2-2zM17 9h3v9a1.9 1.9 0 0 1-1 2M7.5 9h6M7.5 12.5h6M7.5 16h3.5")
    val avisos = linea("M6 16v-5a6 6 0 0 1 12 0v5l1.5 2h-15ZM10 20.5a2 2 0 0 0 4 0")
    val yo = linea("M12 12a3.8 3.8 0 1 0 0-7.6 3.8 3.8 0 0 0 0 7.6ZM4.5 20c.7-3.6 3.6-5.4 7.5-5.4s6.8 1.8 7.5 5.4")
    val ajustes = linea("M4 7h9M17 7h3M17 7a2 2 0 1 1-4 0a2 2 0 1 1 4 0ZM4 17h3M11 17h9M11 17a2 2 0 1 1-4 0a2 2 0 1 1 4 0Z")
    val hecho = linea("M5 12.5 10 17.5 19.5 7")
    val leida = linea("M20.5 12a8.5 8.5 0 1 1-17 0a8.5 8.5 0 1 1 17 0ZM8.2 12.3l2.7 2.7 5-5.6")
    val sinLeer = linea("M20.5 12a8.5 8.5 0 1 1-17 0a8.5 8.5 0 1 1 17 0Z")
    val guardar = linea("M6.5 4.5h11v15.3L12 15.6l-5.5 4.2Z")
    val guardada = linea("M6.5 4.5h11v15.3L12 15.6l-5.5 4.2Z", lleno = true)
    val compartir = linea("M12 15V4M7.8 7.8 12 3.6l4.2 4.2M6 11.5H5v8.5h14v-8.5h-1")
    val sigue = linea("M9.5 5.5 16 12l-6.5 6.5")
    val vuelve = linea("M14.5 5.5 8 12l6.5 6.5")
    val abre = linea("M6 9.5 12 15.5 18 9.5")
    val talia = linea("M6.5 5h11A2.5 2.5 0 0 1 20 7.5v6.5a2.5 2.5 0 0 1-2.5 2.5H12.5L8 20.5v-4H6.5A2.5 2.5 0 0 1 4 14V7.5A2.5 2.5 0 0 1 6.5 5ZM8.5 10.8h.01M12 10.8h.01M15.5 10.8h.01")
    val chatNuevo = linea("M6.5 5h11A2.5 2.5 0 0 1 20 7.5v6.5a2.5 2.5 0 0 1-2.5 2.5H12.5L8 20.5v-4H6.5A2.5 2.5 0 0 1 4 14V7.5A2.5 2.5 0 0 1 6.5 5ZM12 8v5.5M9.2 10.8h5.6")
    val mas = linea("M12 5v14M5 12h14")
    val cierra = linea("M6.5 6.5l11 11M17.5 6.5l-11 11")
    val manda = linea("M12 19V5M5.5 11.5 12 5l6.5 6.5")
    val baja = linea("M12 5v14M5.5 12.5 12 19l6.5-6.5")
    val micro = linea("M12 4a2.5 2.5 0 0 1 2.5 2.5v5a2.5 2.5 0 0 1-5 0v-5A2.5 2.5 0 0 1 12 4zM6 11.5a6 6 0 0 0 12 0M12 17.5V21")
    val camara = linea("M4 8.5h3.6L9.2 6h5.6l1.6 2.5H20V19H4ZM15.3 13.4a3.3 3.3 0 1 1-6.6 0a3.3 3.3 0 1 1 6.6 0Z")
    val foto = linea("M4 5h16v14H4ZM4 16l4.8-4.8 3.7 3.7 2.6-2.6L20 17M15.8 9h.01")
    val pdf = linea("M6.5 3.5h7.5l4 4v13H6.5ZM14 3.5v4h4M9.5 12h5M9.5 15.5h5")
    val lugar = linea("M12 21c-4.4-4.4-6.6-7.7-6.6-10.6a6.6 6.6 0 0 1 13.2 0C18.6 13.3 16.4 16.6 12 21ZM14.4 10.4a2.4 2.4 0 1 1-4.8 0a2.4 2.4 0 1 1 4.8 0Z")
    val puntos = linea("M5.5 12h.01M12 12h.01M18.5 12h.01", grueso = 2.8f)

    private fun linea(d: String, lleno: Boolean = false, grueso: Float = 1.7f): ImageVector = ImageVector.Builder("", 24.dp, 24.dp, 24f, 24f)
        .addPath(
            addPathNodes(d), fill = if (lleno) SolidColor(Color.Black) else null, stroke = SolidColor(Color.Black),
            strokeLineWidth = grueso, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round,
        ).build()
}

/**
 * El icono de una app: el icon.svg de su web, que Gradle mete en la app tal cual. El del
 * servidor es [SERVIDOR]. De una que no conoce, su inicial.
 */
@Composable
fun IconoApp(id: String, titulo: String, lado: Dp, modifier: Modifier = Modifier) {
    val assets = LocalContext.current.assets
    val dibujo = remember(id) { dibujos.getOrPut(id) { leeSvg(assets, id) } }
    val forma = RoundedCornerShape(percent = 22)
    if (dibujo != null) {
        Image(rememberVectorPainter(dibujo), null, modifier.size(lado).clip(forma))
    } else {
        Box(modifier.size(lado).clip(forma).background(aspecto.accentSoft), Alignment.Center) {
            // En dp: la letra es un dibujo, y no crece dentro de una caja que no crece.
            val alto = with(LocalDensity.current) { (lado * .44f).toSp() }
            Text(titulo.trim().take(1).uppercase(), style = Estilo.seccion.copy(fontSize = alto), color = aspecto.accent)
        }
    }
}

const val SERVIDOR = "hub"

private val dibujos = HashMap<String, ImageVector?>()

private fun leeSvg(assets: AssetManager, id: String): ImageVector? {
    if (!id.all { it in 'a'..'z' || it in '0'..'9' || it == '_' }) return null
    return try {
        assets.open("iconos/$id.svg").use { entrada ->
            dibuja(Xml.newPullParser().apply { setInput(entrada, null) })
        }
    } catch (_: IOException) {
        null
    } catch (_: XmlPullParserException) {
        null
    }
}

private val matriz = Regex("""matrix\((\S+) 0 0 (\S+) (\S+) (\S+)\)""")

/** Lo que usan nuestros iconos de SVG, y nada más: rect, path, circle, un degradado de fondo y, en la «D» de Dossier, una escala. */
private fun dibuja(x: XmlPullParser): ImageVector {
    val v = ImageVector.Builder("", 64.dp, 64.dp, 64f, 64f)
    val degradado = mutableListOf<Color>()
    fun texto(n: String) = x.getAttributeValue(null, n)
    fun num(n: String, si: Float = 0f) = texto(n)?.toFloat() ?: si
    fun pinta(n: String): Brush? = when (val s = texto(n)) {
        null, "none" -> null
        else -> if (s.startsWith("url(")) Brush.linearGradient(degradado, Offset.Zero, Offset(64f, 64f)) else SolidColor(hex(s))
    }
    while (x.next() != XmlPullParser.END_DOCUMENT) {
        if (x.eventType != XmlPullParser.START_TAG) continue
        val d = when (x.name) {
            "stop" -> null.also { degradado += hex(texto("stop-color")) }
            "path" -> texto("d")
            "circle" -> {
                val r = num("r")
                "M${num("cx") - r} ${num("cy")}a$r $r 0 1 0 ${2 * r} 0a$r $r 0 1 0 ${-2 * r} 0Z"
            }
            "rect" -> {
                // El fondo va a sangre: la forma la recorta IconoApp.
                val r = if (num("width") == 64f) 0f else num("rx")
                val (w, h) = num("width") - 2 * r to num("height") - 2 * r
                "M${num("x") + r} ${num("y")}h${w}a$r $r 0 0 1 $r ${r}v${h}a$r $r 0 0 1 ${-r} ${r}h${-w}a$r $r 0 0 1 ${-r} ${-r}v${-h}a$r $r 0 0 1 $r ${-r}Z"
            }
            else -> null
        } ?: continue
        val m = texto("transform")?.let(matriz::matchEntire)?.destructured?.toList()?.map { it.toFloat() }
        if (m != null) v.addGroup(scaleX = m[0], scaleY = m[1], translationX = m[2], translationY = m[3])
        v.addPath(
            addPathNodes(d), fill = pinta("fill"), stroke = pinta("stroke"), fillAlpha = num("opacity", 1f),
            strokeLineWidth = num("stroke-width", 1f),
            strokeLineCap = if (texto("stroke-linecap") == "round") StrokeCap.Round else StrokeCap.Butt,
            strokeLineJoin = if (texto("stroke-linejoin") == "round") StrokeJoin.Round else StrokeJoin.Miter,
        )
        if (m != null) v.clearGroup()
    }
    return v.build()
}

private fun hex(s: String): Color {
    val h = s.removePrefix("#")
    val seis = if (h.length == 3) h.map { "$it$it" }.joinToString("") else h
    return Color(0xff000000 or seis.toLong(16))
}
