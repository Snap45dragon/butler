package io.github.snap45dragon.butler

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp

/** Butler's colours: warm brass on deep navy, with call green and red. */
object Brand {
    val Brass = Color(0xFFE8B04B)
    val BrassDark = Color(0xFF9A6B12)
    val Night = Color(0xFF0E1117)
    val Panel = Color(0xFF171B23)
    val PanelHigh = Color(0xFF212733)
    val Answer = Color(0xFF22B45E)
    val Decline = Color(0xFFE5484D)
    val Muted = Color(0xFF8B93A3)
}

private val Dark = darkColorScheme(
    primary = Brand.Brass,
    onPrimary = Color(0xFF241800),
    primaryContainer = Color(0xFF3A2C0E),
    onPrimaryContainer = Color(0xFFFFDEA6),
    secondary = Color(0xFF9DB4D6),
    background = Brand.Night,
    surface = Brand.Night,
    surfaceContainerLowest = Color(0xFF0A0C11),
    surfaceContainerLow = Color(0xFF131720),
    surfaceContainer = Brand.Panel,
    surfaceContainerHigh = Brand.PanelHigh,
    surfaceContainerHighest = Color(0xFF2A3140),
    onSurface = Color(0xFFE8EAEF),
    onSurfaceVariant = Color(0xFFA6ADBB),
    outline = Color(0xFF3A4252),
    outlineVariant = Color(0xFF283040),
    error = Color(0xFFFF8A80),
)

private val Light = lightColorScheme(
    primary = Brand.BrassDark,
    onPrimary = Color.White,
    primaryContainer = Color(0xFFFFE2AC),
    onPrimaryContainer = Color(0xFF2B1D00),
    secondary = Color(0xFF4A6287),
    background = Color(0xFFF6F6F8),
    surface = Color(0xFFF6F6F8),
    surfaceContainerLowest = Color.White,
    surfaceContainerLow = Color(0xFFF9F9FB),
    surfaceContainer = Color.White,
    surfaceContainerHigh = Color(0xFFEEEFF3),
    surfaceContainerHighest = Color(0xFFE6E8EE),
    onSurface = Color(0xFF151821),
    onSurfaceVariant = Color(0xFF5B6273),
    outline = Color(0xFFC6CAD4),
    outlineVariant = Color(0xFFE1E3E9),
)

private val type = Typography().let {
    it.copy(
        displaySmall = it.displaySmall.copy(fontWeight = FontWeight.SemiBold, letterSpacing = (-0.5).sp),
        headlineMedium = it.headlineMedium.copy(fontWeight = FontWeight.SemiBold),
        headlineSmall = it.headlineSmall.copy(fontWeight = FontWeight.SemiBold),
        titleLarge = it.titleLarge.copy(fontWeight = FontWeight.SemiBold),
        titleMedium = it.titleMedium.copy(fontWeight = FontWeight.SemiBold),
        labelLarge = it.labelLarge.copy(fontWeight = FontWeight.SemiBold, letterSpacing = 0.2.sp),
    )
}

val Caption = TextStyle(fontSize = 12.sp, letterSpacing = 1.2.sp, fontWeight = FontWeight.SemiBold)

@Composable
fun ButlerTheme(dark: Boolean = isSystemInDarkTheme(), content: @Composable () -> Unit) =
    MaterialTheme(colorScheme = if (dark) Dark else Light, typography = type, content = content)
