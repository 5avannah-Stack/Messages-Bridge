package cz.teous.messages.bridge.ui

import android.graphics.BlurMaskFilter
import android.view.HapticFeedbackConstants
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.input.InputMode
import androidx.compose.ui.platform.LocalInputModeManager
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/*
 * The few pieces of Next's phone look this page stands on: its movement, sizes, colours and the light on a surface's edge.
 * The kit itself isn't in this repo.
 */

val Ease = CubicBezierEasing(.2f, .8f, .2f, 1f)
const val OPEN_MS = 280
const val BACK_MS = 200

object Colors {
    val Text = Color.White
    /** The sentence's plain words. */
    val Quiet = Color.White.copy(alpha = .62f)
    val Text2 = Color.White.copy(alpha = .88f)
    val Text3 = Color.White.copy(alpha = .74f)
    val Button = Color(0xFF212121)
    val Disc = Color(0xFF232325)
    val Card = Color(0xFF101010)
    val Problem = Color(0xFFFF7A72)
    val ProblemDot = Color(0xFFFF5B52)
}

object Type {
    private val full = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.None)
    private fun style(size: Int, weight: Int, line: Int, color: Color = Colors.Text) =
        TextStyle(color = color, fontSize = size.sp, fontWeight = FontWeight(weight), lineHeight = line.sp, lineHeightStyle = full)

    val Sentence = style(35, 500, 47, Colors.Quiet).copy(letterSpacing = (-.525).sp)
    val More = style(18, 400, 26, Colors.Text2)
    val Label = style(15, 400, 21, Colors.Text3)
    val Small = style(14, 500, 20)
    val Button = style(17, 600, 22)
    val Name = style(24, 700, 30).copy(letterSpacing = (-.24).sp)
    val Who = style(16, 400, 22, Colors.Text2)
    val State = style(16, 400, 22, Color.White.copy(alpha = .8f))
}

/** A CSS `box-shadow: inset 0 dy blur color`, in dp. */
private class EdgeLight(val dy: Float, val blur: Float, val color: Color)

private val lens = listOf(EdgeLight(.75f, 0f, Color.White.copy(alpha = .3f)), EdgeLight(-1f, 1f, Color.White.copy(alpha = .2f)))
private val pane = listOf(EdgeLight(1f, .5f, Color.White.copy(alpha = .1f)), EdgeLight(-1f, .5f, Color.White.copy(alpha = .14f)))

/** A round piece, such as a mark's disc or a button: [color] with light on its upper and lower edge. */
fun DrawScope.drawPiece(rect: Rect, color: Color) = drawLit(rect, rect.minDimension / 2, color, lens)

/** The card's dark glass, over black. */
fun DrawScope.drawPane(rect: Rect, radius: Float) = drawLit(rect, radius, Colors.Card, pane)

private fun DrawScope.drawLit(rect: Rect, radius: Float, color: Color, light: List<EdgeLight>) {
    drawRoundRect(color, rect.topLeft, rect.size, CornerRadius(radius))
    val shape = Path().apply { addRoundRect(RoundRect(rect, CornerRadius(radius))) }
    clipPath(shape) { for (l in light) drawEdge(rect, radius, l) }
}

/** Everything outside the shape, moved and blurred, seen from inside it. */
private fun DrawScope.drawEdge(rect: Rect, radius: Float, light: EdgeLight) {
    val sigma = light.blur / 2 * density
    val moved = rect.translate(0f, light.dy * density)
    val around = rect.inflate(sigma * 3 + 4 * density)
    val path = android.graphics.Path().apply {
        fillType = android.graphics.Path.FillType.EVEN_ODD
        addRect(around.left, around.top, around.right, around.bottom, android.graphics.Path.Direction.CW)
        addRoundRect(moved.left, moved.top, moved.right, moved.bottom, radius, radius, android.graphics.Path.Direction.CW)
    }
    drawIntoCanvas {
        it.nativeCanvas.drawPath(path, android.graphics.Paint().apply {
            isAntiAlias = true
            color = light.color.toArgb()
            if (sigma > .5f) maskFilter = BlurMaskFilter((sigma - .5f) / .57735f, BlurMaskFilter.Blur.NORMAL)
        })
    }
}

/** A button: dimmed under a finger, a light tick, and a white ring round it while a keyboard is on it. */
@Composable
fun Modifier.press(label: String? = null, onClick: () -> Unit): Modifier {
    val touch = remember { MutableInteractionSource() }
    val pressed by touch.collectIsPressedAsState()
    val focused by touch.collectIsFocusedAsState()
    val ring = focused && LocalInputModeManager.current.inputMode == InputMode.Keyboard
    val view = LocalView.current
    return graphicsLayer { alpha = if (pressed) .6f else 1f }
        .drawWithContent {
            drawContent()
            if (ring) {
                val out = 3.dp.toPx()
                drawRoundRect(
                    Color.White, Offset(-out, -out), Size(size.width + 2 * out, size.height + 2 * out),
                    CornerRadius(minOf(size.width, size.height) / 2 + out), Stroke(2.dp.toPx()),
                )
            }
        }
        .clickable(touch, indication = null, role = Role.Button, onClickLabel = label) {
            view.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
            onClick()
        }
}
