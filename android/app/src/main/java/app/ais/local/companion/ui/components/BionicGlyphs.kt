package app.ais.local.companion.ui.components

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import app.ais.local.companion.ui.theme.MineralColors
import app.ais.local.companion.ui.theme.MineralMetrics

enum class BionicSymbolId {
    BrandMark,
    Overview,
    Accounts,
    Models,
    Network,
    Diagnostics,
}

private val MechanicalEasing = CubicBezierEasing(0.2f, 0.9f, 0.25f, 1.0f)

@Composable
fun BionicSymbolGlyph(
    symbol: BionicSymbolId,
    modifier: Modifier = Modifier,
    size: Dp = 74.dp,
    gleamKey: Int = 0,
    nodeAccent: Color = MineralColors.StatusOkText,
) {
    val gleam = remember { Animatable(0f) }
    LaunchedEffect(gleamKey) {
        if (gleamKey > 0) {
            gleam.snapTo(0f)
            gleam.animateTo(1f, tween(MineralMetrics.DurationGleamMs / 3, easing = MechanicalEasing))
            gleam.animateTo(0f, tween((MineralMetrics.DurationGleamMs * 2) / 3, easing = MechanicalEasing))
        }
    }
    val g = gleam.value

    Canvas(modifier = modifier.size(size)) {
        val bone = MineralColors.Bone200
        val sugilite = MineralColors.Sugilite600
        val mist = MineralColors.MistViolet300
        val gleamHalo = MineralColors.MistViolet200.copy(alpha = 0.36f * g)

        when (symbol) {
            BionicSymbolId.BrandMark -> drawBrandMark(bone, sugilite, mist, gleamHalo)
            BionicSymbolId.Overview -> drawOverviewHub(bone, sugilite, mist, nodeAccent, gleamHalo)
            BionicSymbolId.Accounts -> drawAccountsBranch(bone, sugilite, mist, gleamHalo)
            BionicSymbolId.Models -> drawModelsCalyx(bone, sugilite, mist, gleamHalo)
            BionicSymbolId.Network -> drawNetworkConduit(bone, sugilite, mist, gleamHalo)
            BionicSymbolId.Diagnostics -> drawDiagnosticsStrata(bone, sugilite, mist, gleamHalo)
        }
    }
}

private fun DrawScope.s(v: Float, vb: Float = 120f): Float = (v / vb) * size.minDimension

private fun DrawScope.p(x: Float, y: Float, vb: Float = 120f): Offset = Offset(s(x, vb), s(y, vb))

private fun DrawScope.stroke(w: Float, vb: Float = 120f, dashed: Boolean = false): Stroke = Stroke(
    width = s(w, vb).coerceAtLeast(1f),
    cap = StrokeCap.Square,
    join = StrokeJoin.Miter,
    pathEffect = if (dashed) PathEffect.dashPathEffect(floatArrayOf(s(2.5f, vb), s(4.5f, vb))) else null,
)

private fun DrawScope.drawDiamond(cx: Float, cy: Float, r: Float, fill: Color, border: Color, vb: Float = 120f) {
    val path = Path().apply {
        moveTo(s(cx, vb), s(cy - r, vb))
        lineTo(s(cx + r, vb), s(cy, vb))
        lineTo(s(cx, vb), s(cy + r, vb))
        lineTo(s(cx - r, vb), s(cy, vb))
        close()
    }
    drawPath(path, color = fill)
    drawPath(path, color = border, style = stroke(1.5f, vb))
}

private fun DrawScope.drawHexagon(cx: Float, cy: Float, r: Float, fill: Color?, border: Color, sw: Float = 1.4f) {
    val dx = r * 0.866f
    val dy = r * 0.5f
    val path = Path().apply {
        moveTo(s(cx), s(cy - r))
        lineTo(s(cx + dx), s(cy - dy))
        lineTo(s(cx + dx), s(cy + dy))
        lineTo(s(cx), s(cy + r))
        lineTo(s(cx - dx), s(cy + dy))
        lineTo(s(cx - dx), s(cy - dy))
        close()
    }
    if (fill != null) drawPath(path, color = fill)
    drawPath(path, color = border, style = stroke(sw))
}

private fun DrawScope.drawBrandMark(bone: Color, sugilite: Color, mist: Color, gleamHalo: Color) {
    val vb = 48f
    val oct = Path().apply {
        moveTo(s(14f, vb), s(4f, vb)); lineTo(s(34f, vb), s(4f, vb))
        lineTo(s(44f, vb), s(14f, vb)); lineTo(s(44f, vb), s(34f, vb))
        lineTo(s(34f, vb), s(44f, vb)); lineTo(s(14f, vb), s(44f, vb))
        lineTo(s(4f, vb), s(34f, vb)); lineTo(s(4f, vb), s(14f, vb))
        close()
    }
    drawPath(oct, color = bone.copy(alpha = 0.72f), style = stroke(1.6f, vb))
    drawLine(bone, p(24f, 39f, vb), p(24f, 22f, vb), strokeWidth = s(1.7f, vb))
    drawLine(bone.copy(alpha = 0.8f), p(19f, 39f, vb), p(29f, 39f, vb), strokeWidth = s(1.5f, vb))
    val leftBranch = Path().apply {
        moveTo(s(24f, vb), s(27f, vb)); lineTo(s(14f, vb), s(19f, vb)); lineTo(s(14f, vb), s(13f, vb))
    }
    val rightBranch = Path().apply {
        moveTo(s(24f, vb), s(27f, vb)); lineTo(s(34f, vb), s(19f, vb)); lineTo(s(34f, vb), s(13f, vb))
    }
    drawPath(leftBranch, bone, style = stroke(1.6f, vb))
    drawPath(rightBranch, bone, style = stroke(1.6f, vb))
    drawLine(mist, p(24f, 22f, vb), p(24f, 11f, vb), strokeWidth = s(1.8f, vb))
    drawCircle(sugilite.copy(alpha = 0.8f), radius = s(6.5f, vb), center = p(24f, 22f, vb), style = stroke(1.1f, vb, dashed = true))
    if (gleamHalo.alpha > 0.01f) {
        drawCircle(gleamHalo, radius = s(9f, vb), center = p(24f, 22f, vb))
    }
    drawDiamond(24f, 22f, 4.2f, sugilite, mist, vb)
    drawCircle(mist, radius = s(2.4f, vb), center = p(24f, 10f, vb))
    drawCircle(bone, radius = s(2.1f, vb), center = p(14f, 12f, vb))
    drawCircle(bone, radius = s(2.1f, vb), center = p(34f, 12f, vb))
}

private fun DrawScope.drawOverviewHub(bone: Color, sugilite: Color, mist: Color, nodeAccent: Color, gleamHalo: Color) {
    drawCircle(bone.copy(alpha = 0.22f), radius = s(46f), center = p(60f, 60f), style = stroke(0.9f))
    drawCircle(bone.copy(alpha = 0.42f), radius = s(31f), center = p(60f, 60f), style = stroke(1.0f, dashed = true))
    drawLine(bone.copy(alpha = 0.35f), p(60f, 10f), p(60f, 18f), strokeWidth = s(1.1f))
    drawLine(bone.copy(alpha = 0.35f), p(60f, 102f), p(60f, 110f), strokeWidth = s(1.1f))
    drawLine(bone.copy(alpha = 0.35f), p(10f, 60f), p(18f, 60f), strokeWidth = s(1.1f))
    drawLine(bone.copy(alpha = 0.35f), p(102f, 60f), p(110f, 60f), strokeWidth = s(1.1f))

    val conduits = listOf(
        Pair(Path().apply { moveTo(s(60f), s(60f)); lineTo(s(60f), s(28f)); lineTo(s(76f), s(16f)) }, bone.copy(alpha = 0.78f)),
        Pair(Path().apply { moveTo(s(60f), s(60f)); lineTo(s(88f), s(60f)); lineTo(s(100f), s(44f)) }, mist.copy(alpha = 0.92f)),
        Pair(Path().apply { moveTo(s(60f), s(60f)); lineTo(s(60f), s(92f)); lineTo(s(44f), s(104f)) }, bone.copy(alpha = 0.78f)),
        Pair(Path().apply { moveTo(s(60f), s(60f)); lineTo(s(32f), s(60f)); lineTo(s(20f), s(76f)) }, bone.copy(alpha = 0.78f)),
    )
    conduits.forEach { (path, col) -> drawPath(path, col, style = stroke(1.6f)) }
    drawLine(bone.copy(alpha = 0.35f), p(44f, 44f), p(26f, 26f), strokeWidth = s(1.1f))
    drawLine(bone.copy(alpha = 0.35f), p(76f, 76f), p(94f, 94f), strokeWidth = s(1.1f))

    if (gleamHalo.alpha > 0.01f) {
        drawCircle(gleamHalo, radius = s(22f), center = p(60f, 60f))
    }
    drawDiamond(60f, 60f, 11f, sugilite, mist)
    drawCircle(MineralColors.Bone100, radius = s(3f), center = p(60f, 60f))
    drawCircle(nodeAccent, radius = s(3.4f), center = p(76f, 16f))
    drawCircle(mist, radius = s(3.4f), center = p(100f, 44f))
    drawCircle(bone.copy(alpha = 0.75f), radius = s(3.2f), center = p(44f, 104f))
    drawCircle(bone.copy(alpha = 0.75f), radius = s(3.2f), center = p(20f, 76f))
    drawRect(bone.copy(alpha = 0.55f), topLeft = p(23f, 23f), size = Size(s(6f), s(6f)), style = stroke(1.1f))
    drawRect(bone.copy(alpha = 0.55f), topLeft = p(91f, 91f), size = Size(s(6f), s(6f)), style = stroke(1.1f))
}

private fun DrawScope.drawAccountsBranch(bone: Color, sugilite: Color, mist: Color, gleamHalo: Color) {
    drawLine(bone.copy(alpha = 0.82f), p(34f, 106f), p(34f, 16f), strokeWidth = s(1.7f))
    drawLine(bone.copy(alpha = 0.5f), p(24f, 106f), p(44f, 106f), strokeWidth = s(1.4f))
    drawLine(bone.copy(alpha = 0.3f), p(18f, 56f), p(26f, 56f), strokeWidth = s(1f))
    drawLine(bone.copy(alpha = 0.3f), p(18f, 82f), p(26f, 82f), strokeWidth = s(1f))
    drawLine(bone.copy(alpha = 0.3f), p(18f, 32f), p(26f, 32f), strokeWidth = s(1f))

    val b1 = Path().apply { moveTo(s(34f), s(82f)); lineTo(s(64f), s(82f)); lineTo(s(82f), s(64f)) }
    val b2 = Path().apply { moveTo(s(34f), s(56f)); lineTo(s(68f), s(56f)); lineTo(s(88f), s(36f)) }
    val b3 = Path().apply { moveTo(s(34f), s(32f)); lineTo(s(58f), s(32f)); lineTo(s(70f), s(20f)) }
    drawPath(b1, bone.copy(alpha = 0.65f), style = stroke(1.5f))
    drawPath(b2, mist, style = stroke(1.7f))
    drawPath(b3, bone.copy(alpha = 0.65f), style = stroke(1.4f))

    if (gleamHalo.alpha > 0.01f) {
        drawCircle(gleamHalo, radius = s(18f), center = p(88f, 36f))
    }
    drawHexagon(88f, 36f, 10.5f, sugilite, mist, 1.6f)
    drawHexagon(82f, 64f, 8f, null, bone.copy(alpha = 0.78f), 1.4f)
    drawHexagon(70f, 20f, 6f, null, bone.copy(alpha = 0.58f), 1.3f)

    drawCircle(mist, radius = s(3.6f), center = p(34f, 56f))
    drawCircle(bone.copy(alpha = 0.7f), radius = s(2.6f), center = p(34f, 82f))
    drawCircle(bone.copy(alpha = 0.55f), radius = s(2.4f), center = p(34f, 32f))
    drawCircle(MineralColors.Bone100, radius = s(2.6f), center = p(88f, 36f))
}

private fun DrawScope.drawModelsCalyx(bone: Color, sugilite: Color, mist: Color, gleamHalo: Color) {
    drawCircle(bone.copy(alpha = 0.24f), radius = s(44f), center = p(60f, 60f), style = stroke(0.9f))
    drawCircle(sugilite.copy(alpha = 0.85f), radius = s(26f), center = p(60f, 60f), style = stroke(1.2f))
    drawLine(bone.copy(alpha = 0.7f), p(60f, 16f), p(60f, 44f), strokeWidth = s(1.4f))
    drawLine(bone.copy(alpha = 0.7f), p(60f, 76f), p(60f, 104f), strokeWidth = s(1.4f))
    drawLine(bone.copy(alpha = 0.7f), p(16f, 60f), p(44f, 60f), strokeWidth = s(1.4f))
    drawLine(bone.copy(alpha = 0.7f), p(76f, 60f), p(104f, 60f), strokeWidth = s(1.4f))

    drawLine(mist.copy(alpha = 0.75f), p(29f, 29f), p(48f, 48f), strokeWidth = s(1.3f))
    drawLine(mist.copy(alpha = 0.75f), p(72f, 72f), p(91f, 91f), strokeWidth = s(1.3f))
    drawLine(mist.copy(alpha = 0.75f), p(91f, 29f), p(72f, 48f), strokeWidth = s(1.3f))
    drawLine(mist.copy(alpha = 0.75f), p(48f, 72f), p(29f, 91f), strokeWidth = s(1.3f))

    if (gleamHalo.alpha > 0.01f) {
        drawCircle(gleamHalo, radius = s(20f), center = p(60f, 60f))
    }
    drawDiamond(60f, 60f, 12f, Color.Transparent, mist)
    drawCircle(sugilite, radius = s(4.2f), center = p(60f, 60f))
    drawCircle(mist, radius = s(4.2f), center = p(60f, 60f), style = stroke(1.2f))

    drawCircle(mist, radius = s(3.2f), center = p(60f, 16f))
    drawCircle(bone.copy(alpha = 0.8f), radius = s(3f), center = p(104f, 60f))
    drawCircle(bone.copy(alpha = 0.8f), radius = s(3f), center = p(60f, 104f))
    drawCircle(bone.copy(alpha = 0.8f), radius = s(3f), center = p(16f, 60f))
    drawCircle(mist, radius = s(2.5f), center = p(91f, 29f), style = stroke(1.3f))
    drawCircle(bone.copy(alpha = 0.6f), radius = s(2.5f), center = p(29f, 29f), style = stroke(1.2f))
    drawCircle(bone.copy(alpha = 0.6f), radius = s(2.5f), center = p(91f, 91f), style = stroke(1.2f))
    drawCircle(mist, radius = s(2.5f), center = p(29f, 91f), style = stroke(1.3f))
}

private fun DrawScope.drawNetworkConduit(bone: Color, sugilite: Color, mist: Color, gleamHalo: Color) {
    val top = Path().apply {
        moveTo(s(14f), s(42f)); lineTo(s(44f), s(42f)); lineTo(s(54f), s(52f))
        lineTo(s(66f), s(52f)); lineTo(s(76f), s(42f)); lineTo(s(106f), s(42f))
    }
    val bot = Path().apply {
        moveTo(s(14f), s(78f)); lineTo(s(44f), s(78f)); lineTo(s(54f), s(68f))
        lineTo(s(66f), s(68f)); lineTo(s(76f), s(78f)); lineTo(s(106f), s(78f))
    }
    val gate = Path().apply {
        moveTo(s(52f), s(32f)); lineTo(s(68f), s(32f)); lineTo(s(76f), s(40f)); lineTo(s(76f), s(80f))
        lineTo(s(68f), s(88f)); lineTo(s(52f), s(88f)); lineTo(s(44f), s(80f)); lineTo(s(44f), s(40f))
        close()
    }
    drawPath(top, mist, style = stroke(1.7f))
    drawPath(bot, bone.copy(alpha = 0.78f), style = stroke(1.6f))
    drawPath(gate, bone.copy(alpha = 0.52f), style = stroke(1.3f))
    drawLine(bone.copy(alpha = 0.35f), p(60f, 20f), p(60f, 100f), strokeWidth = s(1f), pathEffect = PathEffect.dashPathEffect(floatArrayOf(s(2.5f), s(4f))))
    if (gleamHalo.alpha > 0.01f) {
        drawCircle(gleamHalo, radius = s(18f), center = p(60f, 60f))
    }
    drawRect(sugilite, topLeft = p(54f, 54f), size = Size(s(12f), s(12f)))
    drawRect(mist, topLeft = p(54f, 54f), size = Size(s(12f), s(12f)), style = stroke(1.5f))
    drawCircle(mist, radius = s(3.2f), center = p(14f, 42f))
    drawCircle(mist, radius = s(3.2f), center = p(106f, 42f))
    drawCircle(bone.copy(alpha = 0.75f), radius = s(2.8f), center = p(14f, 78f))
    drawCircle(bone.copy(alpha = 0.75f), radius = s(2.8f), center = p(106f, 78f))
}

private fun DrawScope.drawDiagnosticsStrata(bone: Color, sugilite: Color, mist: Color, gleamHalo: Color) {
    val lines = listOf(
        Triple(24f, 96f, 22f),
        Triple(20f, 100f, 37f),
        Triple(16f, 104f, 52f),
        Triple(16f, 104f, 68f),
        Triple(20f, 100f, 83f),
        Triple(24f, 96f, 98f),
    )
    lines.forEachIndexed { idx, (x1, x2, y) ->
        val col = if (idx == 2) mist.copy(alpha = 0.85f) else bone.copy(alpha = 0.5f)
        drawLine(col, p(x1, y), p(x2, y), strokeWidth = s(if (idx == 2) 1.5f else 1.25f))
    }
    val spine = Path().apply {
        moveTo(s(44f), s(14f)); lineTo(s(44f), s(52f)); lineTo(s(60f), s(68f)); lineTo(s(60f), s(106f))
    }
    drawPath(spine, sugilite, style = stroke(1.9f))
    drawLine(mist, p(76f, 37f), p(60f, 52f), strokeWidth = s(1.4f))
    if (gleamHalo.alpha > 0.01f) {
        drawCircle(gleamHalo, radius = s(16f), center = p(44f, 52f))
    }
    drawCircle(bone.copy(alpha = 0.8f), radius = s(2.6f), center = p(44f, 22f))
    drawCircle(bone.copy(alpha = 0.8f), radius = s(2.6f), center = p(44f, 37f))
    drawCircle(sugilite, radius = s(4f), center = p(44f, 52f))
    drawCircle(mist, radius = s(4f), center = p(44f, 52f), style = stroke(1.4f))
    drawCircle(mist, radius = s(3.4f), center = p(60f, 68f))
    drawCircle(bone.copy(alpha = 0.8f), radius = s(2.6f), center = p(60f, 83f))
    drawCircle(bone.copy(alpha = 0.8f), radius = s(2.6f), center = p(60f, 98f))
    drawCircle(mist, radius = s(2.5f), center = p(76f, 37f))
}
