package io.github.odps.homeserver.ui

import androidx.compose.animation.core.tween
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp

@Immutable
class Aspecto(val color: Colores, val accent: Color, val accentInk: Color, val accentSoft: Color)

val LocalAspecto = staticCompositionLocalOf<Aspecto> { error("fuera del tema") }

val aspecto: Aspecto @Composable get() = LocalAspecto.current
val color: Colores @Composable get() = LocalAspecto.current.color

object Estilo {
    private val serif = TextStyle(fontFamily = FontFamily.Serif, fontWeight = FontWeight.SemiBold, lineBreak = LineBreak.Heading)
    private val sans = TextStyle(fontFamily = FontFamily.SansSerif, lineBreak = LineBreak.Paragraph)

    val titulo = serif.copy(fontSize = Letra.title, lineHeight = 1.12.em, letterSpacing = (-.03).em)
    val portada = serif.copy(fontSize = Letra.head, lineHeight = 1.18.em, letterSpacing = (-.02).em)
    val seccion = serif.copy(fontSize = 24.sp, lineHeight = 1.15.em, letterSpacing = (-.02).em)
    val titular = serif.copy(fontSize = 18.2.sp, lineHeight = 1.3.em, letterSpacing = (-.005).em, lineBreak = LineBreak.Paragraph)
    val lectura = titular.copy(fontSize = 17.sp, lineHeight = 1.5.em, fontWeight = FontWeight.Normal)
    val texto = sans.copy(fontSize = Letra.text, lineHeight = 1.5.em)
    val cuerpo = sans.copy(fontSize = Letra.body, lineHeight = 1.5.em)
    val menor = sans.copy(fontSize = Letra.small, lineHeight = 1.4.em)
    val fila = sans.copy(fontSize = Letra.text, lineHeight = 1.35.em, fontWeight = FontWeight.SemiBold)
    val boton = sans.copy(fontSize = 15.sp, lineHeight = 1.2.em, fontWeight = FontWeight.SemiBold)
    val etiqueta = sans.copy(fontSize = Letra.label, lineHeight = 1.3.em, letterSpacing = .14.em, fontWeight = FontWeight.Bold)
    val manda = serif.copy(fontSize = Letra.manda, lineHeight = 1.05.em, letterSpacing = (-.03).em)

    /** Como [manda], para números que se comparan: Entreno y Cartera. */
    val marcador = sans.copy(fontSize = Letra.manda, lineHeight = 1.1.em, letterSpacing = (-.03).em, fontWeight = FontWeight(650), fontFeatureSettings = "tnum")
    val cifra = TextStyle(fontFamily = FontFamily.Monospace, fontSize = 12.8.sp, lineHeight = 1.4.em)
}

/** Movimientos cortos. Con «quitar animaciones», Android los deja en nada. */
fun <T> corto(ms: Int = RAPIDO) = tween<T>(ms, easing = Suave)

@Composable
fun Tema(acento: Acento = AcentoInicio, dentro: @Composable () -> Unit) {
    val oscuro = isSystemInDarkTheme()
    val c = if (oscuro) Oscuro else Claro
    val a = if (oscuro) acento.oscuro else acento.claro
    val sobre = if (oscuro) Color(0xff0b0d0f) else Color.White
    // La misma mezcla que hace platform/ui/tokens.go.
    val suave = a.copy(alpha = if (oscuro) .14f else .13f).compositeOver(c.card)
    val esquema = (if (oscuro) darkColorScheme() else lightColorScheme()).copy(
        primary = a, onPrimary = sobre, primaryContainer = suave, onPrimaryContainer = c.ink,
        background = c.paper, onBackground = c.ink, surface = c.paper, onSurface = c.ink, onSurfaceVariant = c.ink2,
        surfaceContainer = c.card, surfaceContainerHigh = c.card, surfaceContainerHighest = c.ruleSoft, surfaceTint = c.card,
        outline = c.field, outlineVariant = c.rule, error = c.danger, errorContainer = c.dangerSoft,
        inverseSurface = c.ink, inverseOnSurface = c.paper, inversePrimary = if (oscuro) acento.claro else acento.oscuro,
    )
    CompositionLocalProvider(LocalAspecto provides Aspecto(c, a, sobre, suave)) {
        MaterialTheme(
            colorScheme = esquema,
            typography = Typography(
                displaySmall = Estilo.titulo, headlineSmall = Estilo.seccion, titleLarge = Estilo.seccion, bodyLarge = Estilo.texto,
                bodyMedium = Estilo.cuerpo, bodySmall = Estilo.menor, labelLarge = Estilo.boton, labelSmall = Estilo.etiqueta,
            ),
            shapes = Shapes(
                small = androidx.compose.foundation.shape.RoundedCornerShape(Medida.rS),
                medium = androidx.compose.foundation.shape.RoundedCornerShape(Medida.r),
                large = androidx.compose.foundation.shape.RoundedCornerShape(Medida.rL),
            ),
            content = dentro,
        )
    }
}
