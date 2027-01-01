package io.github.odps.homeserver.ui

import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

// Los valores de platform/ui/tokens.json, que también hace el CSS de la web. TokensTest
// compara los dos.

class Colores(
    val paper: Color,
    val card: Color,
    val ink: Color,
    val ink2: Color,
    val muted: Color,
    val field: Color,
    val rule: Color,
    val ruleSoft: Color,
    val danger: Color,
    val dangerSoft: Color,
    val ok: Color,
    val okSoft: Color,
    val warn: Color,
    val warnSoft: Color,
)

val Claro = Colores(
    paper = Color(0xfff3f2ee),
    card = Color(0xfffbfaf7),
    ink = Color(0xff14161a),
    ink2 = Color(0xff43474e),
    muted = Color(0xff62656c),
    field = Color(0xff87898d),
    rule = Color(0xffd6d5cf),
    ruleSoft = Color(0xffe6e4de),
    danger = Color(0xffb42318),
    dangerSoft = Color(0xfffbe6e3),
    ok = Color(0xff1d7a46),
    okSoft = Color(0xffe0f0e6),
    warn = Color(0xff9a5a07),
    warnSoft = Color(0xfff8ead3),
)

val Oscuro = Colores(
    paper = Color(0xff0f1113),
    card = Color(0xff181b1e),
    ink = Color(0xffeef0f2),
    ink2 = Color(0xffc4c8ce),
    muted = Color(0xff959aa1),
    field = Color(0xff656970),
    rule = Color(0xff30343a),
    ruleSoft = Color(0xff22262a),
    danger = Color(0xffff8a7a),
    dangerSoft = Color(0xff331a16),
    ok = Color(0xff6fd49a),
    okSoft = Color(0xff13261b),
    warn = Color(0xfff2b45c),
    warnSoft = Color(0xff33250f),
)

/** El acento de una app en la web (ui.Accent). El de encima y el suave salen de él. */
class Acento(val claro: Color, val oscuro: Color)

val AcentoInicio = Acento(Color(0xff4a55cc), Color(0xff8c9bff))
val AcentoNoticias = Acento(Color(0xff48443a), Color(0xffc6c1b5))
val AcentoCompra = Acento(Color(0xff2f6b45), Color(0xff7fd39c))
val AcentoTalia = Acento(Color(0xff8a36ab), Color(0xffc48fe2))
val AcentoAgenda = Acento(Color(0xffad411d), Color(0xfffb7a3c))
val AcentoCartera = Acento(Color(0xff2b5c86), Color(0xff8cc0ec))
val AcentoCasa = Acento(Color(0xff765643), Color(0xffbfa18c))
val AcentoCoche = Acento(Color(0xff586172), Color(0xffa6b0bf))

/** De su propio repositorio: el `accent` de su globals.css. */
val AcentoDossier = Acento(Color(0xff2a5cda), Color(0xff87afff))

val AcentoEntreno = Acento(Color(0xffa82a58), Color(0xffee8496))
val AcentoGastos = Acento(Color(0xff10595f), Color(0xff64b4be))
val AcentoHabitos = Acento(Color(0xff3f5808), Color(0xff94b964))
val AcentoHilo = Acento(Color(0xffac1986), Color(0xffff7fd0))
val AcentoLeer = Acento(Color(0xff6d6408), Color(0xffcdb666))
val AcentoLibros = Acento(Color(0xff2f6f5e), Color(0xff72c9ad))
val AcentoPapeles = Acento(Color(0xff63529a), Color(0xffbfb5f8))
val AcentoSeries = Acento(Color(0xff7a3b69), Color(0xffe3a6d2))

object Letra {
    val label = 12.sp
    val small = 13.44.sp
    val body = 15.04.sp
    val text = 16.sp
    val value = 20.sp
    val head = 27.2.sp
    val title = 27.2.sp

    /** La frase que manda en la pantalla, y si es solo un número. */
    val manda = 33.6.sp
    val numero = 48.sp

    /** Con el móvil tumbado, los títulos. */
    val bajo = 24.sp
}

object Medida {
    val rS = 10.dp
    val r = 14.dp
    val rL = 18.dp
    val s1 = 5.6.dp
    val s2 = 9.6.dp
    val s3 = 16.dp
    val s4 = 28.8.dp
    val s5 = 48.dp

    /** Donde se toca: el mínimo de Android, que es más que el de la web. */
    val tap = 48.dp

    /** Más ancho no se lee mejor: de lado y en tableta, el contenido se queda aquí, centrado. */
    val ancho = 640.dp
}

val Suave = CubicBezierEasing(.2f, .7f, .2f, 1f)
const val RAPIDO = 180
