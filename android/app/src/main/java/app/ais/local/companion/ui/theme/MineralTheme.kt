package app.ais.local.companion.ui.theme

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp

private val MineralDarkScheme = darkColorScheme(
    primary = MineralColors.Sugilite600,
    onPrimary = MineralColors.Bone100,
    primaryContainer = MineralColors.Sugilite700,
    onPrimaryContainer = MineralColors.MistViolet200,
    secondary = MineralColors.MistViolet300,
    onSecondary = MineralColors.Charcoal950,
    secondaryContainer = MineralColors.Ceramic700,
    onSecondaryContainer = MineralColors.Bone100,
    background = MineralColors.Charcoal900,
    onBackground = MineralColors.Bone100,
    surface = MineralColors.Charcoal850,
    onSurface = MineralColors.Bone100,
    surfaceVariant = MineralColors.Ceramic800,
    onSurfaceVariant = MineralColors.Bone200,
    outline = MineralColors.Etched,
    outlineVariant = MineralColors.Groove,
    error = MineralColors.StatusError,
    onError = MineralColors.Bone100,
    errorContainer = MineralColors.StatusErrorSurface,
    onErrorContainer = MineralColors.StatusErrorText,
)

val MineralTypography = Typography(
    headlineLarge = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Normal,
        fontSize = 26.sp,
        lineHeight = 32.sp,
        letterSpacing = (-0.4).sp,
        color = MineralColors.Bone100,
    ),
    titleMedium = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.SemiBold,
        fontSize = 16.sp,
        lineHeight = 22.sp,
        color = MineralColors.Bone100,
    ),
    bodyMedium = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Normal,
        fontSize = 14.sp,
        lineHeight = 21.sp,
        color = MineralColors.Bone200,
    ),
    bodySmall = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Normal,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        color = MineralColors.Ash400,
    ),
    labelMedium = TextStyle(
        fontFamily = FontFamily.Monospace,
        fontWeight = FontWeight.Medium,
        fontSize = 11.sp,
        lineHeight = 15.sp,
        letterSpacing = 0.8.sp,
        color = MineralColors.MistViolet300,
    ),
    labelSmall = TextStyle(
        fontFamily = FontFamily.Monospace,
        fontWeight = FontWeight.Normal,
        fontSize = 10.5.sp,
        lineHeight = 14.sp,
        letterSpacing = 0.5.sp,
        color = MineralColors.Ash400,
    ),
)

@Composable
fun MineralBloomTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = MineralDarkScheme,
        typography = MineralTypography,
        content = content,
    )
}
