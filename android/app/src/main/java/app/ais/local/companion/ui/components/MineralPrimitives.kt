package app.ais.local.companion.ui.components

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.ais.local.companion.ui.theme.MineralColors
import app.ais.local.companion.ui.theme.MineralMetrics

enum class StatusTone { OK, WARN, ERROR, IDLE, BRAND }

enum class CeramicButtonStyle { PRIMARY, SECONDARY, GHOST, DANGER }

fun statusToneColors(tone: StatusTone): Triple<Color, Color, Color> = when (tone) {
    StatusTone.OK -> Triple(MineralColors.StatusOkSurface, MineralColors.StatusOkText, MineralColors.StatusOk)
    StatusTone.WARN -> Triple(MineralColors.StatusWarnSurface, MineralColors.StatusWarnText, MineralColors.StatusWarn)
    StatusTone.ERROR -> Triple(MineralColors.StatusErrorSurface, MineralColors.StatusErrorText, MineralColors.StatusError)
    StatusTone.BRAND -> Triple(MineralColors.BrandSurface, MineralColors.MistViolet300, MineralColors.MistViolet300)
    StatusTone.IDLE -> Triple(MineralColors.StatusIdleSurface, MineralColors.StatusIdleText, MineralColors.StatusIdle)
}

@Composable
fun StatusDiamondBadge(
    label: String,
    tone: StatusTone,
    modifier: Modifier = Modifier,
) {
    val (bg, fg, dot) = statusToneColors(tone)
    Row(
        modifier = modifier
            .clip(RoundedCornerShape(MineralMetrics.RadiusXs))
            .background(bg)
            .border(1.dp, dot.copy(alpha = 0.38f), RoundedCornerShape(MineralMetrics.RadiusXs))
            .padding(horizontal = 8.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        Box(
            modifier = Modifier
                .size(6.dp)
                .rotate(45f)
                .background(dot, RoundedCornerShape(1.dp)),
        )
        Text(
            text = label,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            fontWeight = FontWeight.Medium,
            color = fg,
            maxLines = 1,
        )
    }
}

@Composable
fun MonolithEditorialHeader(
    index: String,
    sectionName: String,
    subTag: String,
    title: String,
    subtitle: String,
    symbol: BionicSymbolId,
    gleamKey: Int = 0,
    nodeAccent: Color = MineralColors.StatusOkText,
) {
    Column(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(top = 12.dp, bottom = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(
                modifier = Modifier
                    .weight(1f)
                    .padding(end = 12.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = "$index // $sectionName",
                        fontFamily = FontFamily.Monospace,
                        fontSize = 11.sp,
                        letterSpacing = 1.sp,
                        color = MineralColors.MistViolet300,
                        maxLines = 1,
                    )
                    if (subTag.isNotEmpty()) {
                        Text(
                            text = "· $subTag",
                            fontFamily = FontFamily.Monospace,
                            fontSize = 10.5.sp,
                            color = MineralColors.Ash400,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                Text(
                    text = title,
                    fontSize = 25.sp,
                    fontWeight = FontWeight.Normal,
                    letterSpacing = (-0.4).sp,
                    color = MineralColors.Bone100,
                )
                Text(
                    text = subtitle,
                    fontSize = 13.sp,
                    lineHeight = 19.sp,
                    color = MineralColors.Ash400,
                )
            }
            BionicSymbolGlyph(
                symbol = symbol,
                size = 74.dp,
                gleamKey = gleamKey,
                nodeAccent = nodeAccent,
            )
        }
        HorizontalDivider(thickness = 1.dp, color = MineralColors.Etched)
    }
}

@Composable
fun MonolithSectionHeader(
    code: String,
    title: String,
    trailing: (@Composable () -> Unit)? = null,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 18.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            modifier = Modifier.weight(1f),
        ) {
            Text(
                text = code,
                fontFamily = FontFamily.Monospace,
                fontSize = 10.5.sp,
                color = MineralColors.Ash500,
            )
            Text(
                text = title,
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                color = MineralColors.Bone100,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (trailing != null) trailing()
    }
}

@Composable
fun CeramicButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    style: CeramicButtonStyle = CeramicButtonStyle.SECONDARY,
    enabled: Boolean = true,
    compact: Boolean = false,
) {
    val bg = when (style) {
        CeramicButtonStyle.PRIMARY -> MineralColors.Sugilite600
        CeramicButtonStyle.SECONDARY -> MineralColors.Ceramic700
        CeramicButtonStyle.GHOST -> Color.Transparent
        CeramicButtonStyle.DANGER -> MineralColors.StatusErrorSurface
    }
    val fg = when (style) {
        CeramicButtonStyle.PRIMARY -> MineralColors.Bone100
        CeramicButtonStyle.SECONDARY -> MineralColors.Bone100
        CeramicButtonStyle.GHOST -> MineralColors.Bone200
        CeramicButtonStyle.DANGER -> MineralColors.StatusErrorText
    }
    val borderColor = when (style) {
        CeramicButtonStyle.PRIMARY -> MineralColors.AccentRim
        CeramicButtonStyle.SECONDARY -> MineralColors.Etched
        CeramicButtonStyle.GHOST -> MineralColors.Groove
        CeramicButtonStyle.DANGER -> MineralColors.StatusError.copy(alpha = 0.45f)
    }

    val shape = RoundedCornerShape(MineralMetrics.RadiusSm)
    Surface(
        modifier = modifier
            .defaultMinSize(minHeight = if (compact) 40.dp else MineralMetrics.MinTouchTarget)
            .clip(shape)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick),
        color = if (enabled) bg else bg.copy(alpha = 0.42f),
        shape = shape,
        border = BorderStroke(1.dp, if (enabled) borderColor else borderColor.copy(alpha = 0.4f)),
    ) {
        Box(
            modifier = Modifier.padding(horizontal = if (compact) 12.dp else 16.dp, vertical = 8.dp),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = text,
                fontSize = if (compact) 12.5.sp else 13.5.sp,
                fontWeight = FontWeight.Medium,
                color = if (enabled) fg else fg.copy(alpha = 0.45f),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
fun RecessedSlot(
    value: String,
    modifier: Modifier = Modifier,
    monospace: Boolean = true,
    muted: Boolean = false,
    trailing: (@Composable RowScope.() -> Unit)? = null,
) {
    val shape = RoundedCornerShape(MineralMetrics.RadiusSm)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .clip(shape)
            .background(MineralColors.Charcoal950)
            .border(1.dp, MineralColors.Groove, shape)
            .padding(start = 12.dp, end = 6.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(
            text = value,
            modifier = Modifier.weight(1f),
            fontFamily = if (monospace) FontFamily.Monospace else FontFamily.SansSerif,
            fontSize = 13.sp,
            color = if (muted) MineralColors.Ash400 else MineralColors.Bone100,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (trailing != null) trailing()
    }
}

@Composable
fun EngravedBanner(
    text: String,
    tone: StatusTone = StatusTone.IDLE,
    modifier: Modifier = Modifier,
    actionLabel: String? = null,
    onAction: (() -> Unit)? = null,
) {
    val (bg, fg, accent) = statusToneColors(tone)
    val shape = RoundedCornerShape(MineralMetrics.RadiusSm)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(bg)
            .border(1.dp, accent.copy(alpha = 0.34f), shape),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .width(3.dp)
                .heightIn(min = 44.dp)
                .background(accent),
        )
        Text(
            text = text,
            modifier = Modifier
                .weight(1f)
                .padding(horizontal = 12.dp, vertical = 10.dp),
            fontSize = 12.5.sp,
            lineHeight = 18.sp,
            color = fg,
        )
        if (actionLabel != null && onAction != null) {
            CeramicButton(
                text = actionLabel,
                onClick = onAction,
                style = CeramicButtonStyle.GHOST,
                compact = true,
                modifier = Modifier.padding(end = 8.dp),
            )
        }
    }
}

@Composable
fun MechanicalSwitch(
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit,
    enabled: Boolean = true,
) {
    val trackShape = RoundedCornerShape(3.dp)
    val thumbShape = RoundedCornerShape(2.dp)
    Box(
        modifier = Modifier
            .size(width = 48.dp, height = 48.dp)
            .clickable(enabled = enabled, role = Role.Switch) { onCheckedChange(!checked) },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(width = 42.dp, height = 24.dp)
                .clip(trackShape)
                .background(if (checked) MineralColors.Sugilite600.copy(alpha = 0.42f) else MineralColors.Charcoal950)
                .border(1.dp, if (checked) MineralColors.MistViolet300 else MineralColors.Etched, trackShape)
                .padding(3.dp),
            contentAlignment = if (checked) Alignment.CenterEnd else Alignment.CenterStart,
        ) {
            Box(
                modifier = Modifier
                    .size(16.dp)
                    .background(
                        if (checked) MineralColors.MistViolet200 else MineralColors.Ash400,
                        thumbShape,
                    ),
            )
        }
    }
}

@Composable
fun <T> SegmentedMineralBar(
    options: List<Pair<T, String>>,
    selected: T,
    onSelect: (T) -> Unit,
    modifier: Modifier = Modifier,
) {
    val outer = RoundedCornerShape(MineralMetrics.RadiusSm)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(outer)
            .background(MineralColors.Charcoal950)
            .border(1.dp, MineralColors.Groove, outer)
            .padding(3.dp),
        horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        options.forEach { (value, label) ->
            val active = value == selected
            val inner = RoundedCornerShape(3.dp)
            Box(
                modifier = Modifier
                    .weight(1f)
                    .defaultMinSize(minHeight = 40.dp)
                    .clip(inner)
                    .background(if (active) MineralColors.Ceramic700 else Color.Transparent)
                    .border(
                        width = 1.dp,
                        color = if (active) MineralColors.AccentRim else Color.Transparent,
                        shape = inner,
                    )
                    .clickable(role = Role.Tab) { onSelect(value) }
                    .padding(horizontal = 6.dp, vertical = 6.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = label,
                    fontSize = 12.sp,
                    fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                    color = if (active) MineralColors.Bone100 else MineralColors.Ash400,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

@Composable
fun MineralTextField(
    value: String,
    onValueChange: (String) -> Unit,
    label: String,
    modifier: Modifier = Modifier,
    placeholder: String = "",
    singleLine: Boolean = true,
    monospace: Boolean = false,
    keyboardOptions: KeyboardOptions = KeyboardOptions.Default,
    visualTransformation: VisualTransformation = VisualTransformation.None,
    enabled: Boolean = true,
) {
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(5.dp)) {
        Text(
            text = label,
            fontSize = 12.sp,
            fontWeight = FontWeight.Medium,
            color = MineralColors.Bone200,
        )
        OutlinedTextField(
            value = value,
            onValueChange = onValueChange,
            modifier = Modifier.fillMaxWidth(),
            enabled = enabled,
            singleLine = singleLine,
            placeholder = if (placeholder.isNotEmpty()) {
                { Text(placeholder, fontSize = 13.sp, color = MineralColors.Ash500) }
            } else null,
            textStyle = androidx.compose.ui.text.TextStyle(
                fontFamily = if (monospace) FontFamily.Monospace else FontFamily.SansSerif,
                fontSize = 13.5.sp,
                color = MineralColors.Bone100,
            ),
            keyboardOptions = keyboardOptions,
            visualTransformation = visualTransformation,
            shape = RoundedCornerShape(MineralMetrics.RadiusSm),
            colors = OutlinedTextFieldDefaults.colors(
                focusedContainerColor = MineralColors.Charcoal950,
                unfocusedContainerColor = MineralColors.Charcoal950,
                disabledContainerColor = MineralColors.Charcoal950.copy(alpha = 0.5f),
                focusedBorderColor = MineralColors.MistViolet300,
                unfocusedBorderColor = MineralColors.Etched,
                disabledBorderColor = MineralColors.Groove,
                cursorColor = MineralColors.MistViolet300,
            ),
        )
    }
}

@Composable
fun TechnicalTag(
    text: String,
    brand: Boolean = false,
    warn: Boolean = false,
) {
    val bg = when {
        warn -> MineralColors.StatusWarnSurface
        brand -> MineralColors.BrandSurface
        else -> MineralColors.Charcoal950
    }
    val border = when {
        warn -> MineralColors.StatusWarn.copy(alpha = 0.36f)
        brand -> MineralColors.AccentRim
        else -> MineralColors.Groove
    }
    val fg = when {
        warn -> MineralColors.StatusWarnText
        brand -> MineralColors.MistViolet300
        else -> MineralColors.Bone200
    }
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(MineralMetrics.RadiusXs))
            .background(bg)
            .border(1.dp, border, RoundedCornerShape(MineralMetrics.RadiusXs))
            .padding(horizontal = 6.dp, vertical = 2.dp),
    ) {
        Text(
            text = text,
            fontFamily = FontFamily.Monospace,
            fontSize = 10.5.sp,
            color = fg,
            maxLines = 1,
        )
    }
}
