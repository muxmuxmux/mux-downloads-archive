package io.most.shared

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.LinearOutSlowInEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathFillType
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.rotate
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.onLongClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.atan2
import kotlin.math.cos
import kotlin.math.floor
import kotlin.math.min
import kotlin.math.sin

// The rotary dial (phone.md "Rotary dial"): a vintage desk phone drawn in Compose, whose finger
// wheel enters digits and whose handset, lifted off the cradle, places the call. Angles are in
// degrees in screen terms: 0 points right, 90 points down, and positive turns clockwise.

/** Where the finger stop sits: the lower right of the wheel. */
const val RotaryStopAngle = 60f

/** The angle between two neighbouring holes, and between digit 1 and the stop. */
const val RotaryHoleStep = 30f

/** How far short of the stop a release still counts as reaching it. */
const val RotaryStopTolerance = 1f

/** The digits in hole order, from the one nearest the stop to the farthest. */
const val RotaryDigits = "1234567890"

/** An angle in [0, 360). */
fun normalizeDegrees(angle: Float): Float = ((angle % 360f) + 360f) % 360f

private fun angularDistance(a: Float, b: Float): Float {
    val d = normalizeDegrees(a - b)
    return min(d, 360f - d)
}

private fun holeIndex(digit: Char): Int = RotaryDigits.indexOf(digit) + 1

/** The resting angle of [digit]'s hole: 1 a step counter-clockwise of the stop, 0 ten steps. */
fun rotaryHoleAngle(digit: Char): Float = normalizeDegrees(RotaryStopAngle - RotaryHoleStep * holeIndex(digit))

/** How far clockwise [digit]'s hole turns to reach the stop: 30° for 1, up to 300° for 0. */
fun rotaryStopTravel(digit: Char): Float = RotaryHoleStep * holeIndex(digit)

/** The hole a touch at [angle] lands in, or null between the last hole and the stop. */
fun rotaryDigitAt(angle: Float): Char? {
    val nearest = RotaryDigits.minBy { angularDistance(angle, rotaryHoleAngle(it)) }
    return nearest.takeIf { angularDistance(angle, rotaryHoleAngle(it)) < RotaryHoleStep / 2 }
}

/**
 * The clockwise turn from [startAngle] to [currentAngle], clamped to 0..[maxTravel] (the stop).
 * [previous] is the turn so far: the step that keeps closest to it is taken, so a turn past 180°
 * is followed continuously and a counter-clockwise turn stays at 0.
 */
fun rotaryTravel(startAngle: Float, currentAngle: Float, maxTravel: Float = 360f, previous: Float = 0f): Float {
    val d = normalizeDegrees(currentAngle - startAngle)
    val raw = if (abs(d - previous) <= abs(d - 360f - previous)) d else d - 360f
    return raw.coerceIn(0f, maxTravel)
}

/** The digit a release enters: [digit] when the turn reached its stop, else null. */
fun rotaryDigitOnRelease(digit: Char, travel: Float): Char? =
    digit.takeIf { travel >= rotaryStopTravel(digit) - RotaryStopTolerance }

/** Whether a handset released [liftPx] above its cradle places the call. */
fun handsetLiftCalls(liftPx: Float, thresholdPx: Float): Boolean = thresholdPx > 0f && liftPx >= thresholdPx

/** How far the handset must be lifted to call. */
const val HandsetLiftThreshold = 72

/** The widest the drawn phone gets; it is centred in wider spaces. */
const val RotaryPhoneMaxWidth = 340

/** The phone's height over its width. */
const val RotaryPhoneAspect = 1.04f

/** What TalkBack reads for the handset; the visible hint can fade, this stays. */
const val LiftHint = "Lift the handset to call"

private fun angleOf(v: Offset): Float = normalizeDegrees((atan2(v.y, v.x) * 180.0 / PI).toFloat())

private fun pointAt(center: Offset, radius: Float, angle: Float): Offset {
    val r = angle * PI.toFloat() / 180f
    return Offset(center.x + radius * cos(r), center.y + radius * sin(r))
}

// The palette: oxblood bakelite, an ivory number plate and a nickel finger stop.
private val BodyTop = Color(0xFF8C3A32)
private val BodyBottom = Color(0xFF5A211D)
private val BodyEdge = Color(0xFF3A1512)
private val BodyShine = Color(0x33FFFFFF)
private val Plate = Color(0xFFF2E8D3)
private val PlateRim = Color(0xFFB9A98A)
private val Ink = Color(0xFF2B211C)
private val Wheel = Color(0xE0211A18)
private val WheelEdge = Color(0xFF0E0B0A)
private val Nickel = Color(0xFFD4D7DA)
private val NickelDark = Color(0xFF8D9297)

// The hole ring, as fractions of the wheel's radius.
private const val HoleRing = 0.70f
private const val HoleRadius = 0.135f
private const val WheelInner = 0.44f
private const val WheelOuter = 0.97f

/**
 * The rotary phone: the lift hint, the body with its handset on the cradle and the finger wheel.
 * [onDigit] gets each dialled digit; [onCall] places the call, with whether to pick the SIM.
 */
@Composable
internal fun RotaryPhone(canCall: Boolean, onDigit: (Char) -> Unit, onCall: (Boolean) -> Unit, modifier: Modifier = Modifier) {
    val hintSeen by DialPadStyleHook.liftHintSeen.collectAsState()
    Column(modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
        AnimatedVisibility(!hintSeen, exit = fadeOut(tween(600)) + shrinkVertically(tween(600))) { LiftHintRow() }
        BoxWithConstraints(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
            val w = if (maxWidth < RotaryPhoneMaxWidth.dp) maxWidth else RotaryPhoneMaxWidth.dp
            Box(Modifier.width(w).height(w * RotaryPhoneAspect)) {
                Canvas(Modifier.size(w, w * RotaryPhoneAspect)) { drawBody() }
                Handset(canCall, onCall, Modifier.align(Alignment.TopCenter).width(w * 0.94f).height(w * 0.25f))
                RotaryWheel(onDigit, w * 0.74f, Modifier.align(Alignment.BottomCenter).padding(bottom = w * 0.05f))
            }
        }
    }
}

@Composable
private fun LiftHintRow() {
    val bob by rememberInfiniteTransition().animateFloat(
        0f, -5f, infiniteRepeatable(tween(700, easing = LinearOutSlowInEasing), RepeatMode.Reverse),
    )
    Row(Modifier.padding(bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        Icon(Glyphs.ArrowDown, contentDescription = null, tint = MaterialTheme.colorScheme.primary,
            modifier = Modifier.size(18.dp).graphicsLayer { translationY = bob * density }.rotate(180f))
        Spacer(Modifier.width(6.dp))
        Text(LiftHint, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary)
    }
}

/** The body: a rounded trapezoid with a sheen, two cradle prongs on top. */
private fun DrawScope.drawBody() {
    val w = size.width
    val h = size.height
    val top = w * 0.17f
    val inset = w * 0.12f
    val r = w * 0.08f
    val body = Path().apply {
        moveTo(inset + r, top)
        lineTo(w - inset - r, top)
        quadraticTo(w - inset, top, w - inset + r * 0.3f, top + r)
        lineTo(w - r * 0.2f, h - r)
        quadraticTo(w, h, w - r, h)
        lineTo(r, h)
        quadraticTo(0f, h, r * 0.2f, h - r)
        lineTo(inset - r * 0.3f, top + r)
        quadraticTo(inset, top, inset + r, top)
        close()
    }
    drawPath(body, Brush.verticalGradient(listOf(BodyTop, BodyBottom), startY = top, endY = h))
    drawPath(body, BodyEdge, style = Stroke(w * 0.008f))
    // A soft highlight along the upper left, as on polished bakelite.
    drawOval(BodyShine, topLeft = Offset(inset + r, top + w * 0.02f), size = Size(w * 0.32f, w * 0.06f))
    // The cradle: a raised bridge with a prong at each end.
    val prongW = w * 0.09f
    for (x in listOf(w * 0.21f, w * 0.79f)) {
        drawRoundRect(BodyBottom, topLeft = Offset(x - prongW / 2, w * 0.11f), size = Size(prongW, top - w * 0.11f + r),
            cornerRadius = CornerRadius(prongW / 2))
        drawRoundRect(BodyEdge, topLeft = Offset(x - prongW / 2, w * 0.11f), size = Size(prongW, top - w * 0.11f + r),
            cornerRadius = CornerRadius(prongW / 2), style = Stroke(w * 0.006f))
    }
}

/** The handset on its cradle: it follows an upward drag, and lifted far enough it places the call. */
@Composable
private fun Handset(canCall: Boolean, onCall: (Boolean) -> Unit, modifier: Modifier) {
    val call by rememberUpdatedState(onCall)
    val lift = remember { Animatable(0f) }
    val scope = rememberCoroutineScope()
    val threshold = with(LocalDensity.current) { HandsetLiftThreshold.dp.toPx() }
    val haptics = LocalHapticFeedback.current
    fun place(pickSim: Boolean) {
        // The call goes out at once; the lift animation runs alongside it.
        call(pickSim)
        DialPadStyleHook.markLiftHintSeen()
        scope.launch {
            lift.animateTo(threshold * 2.2f, tween(260))
            delay(900)
            lift.animateTo(0f, spring(Spring.DampingRatioMediumBouncy))
        }
    }
    val drop: () -> Unit = { scope.launch { lift.animateTo(0f, spring(Spring.DampingRatioMediumBouncy)) } }
    Canvas(
        modifier
            .dialProbe("handset")
            // Gestures sit outside the lift's translation, so the drag reads the finger's own travel.
            .pointerInput(canCall, threshold) {
                if (!canCall) return@pointerInput
                var lifted = 0f
                detectVerticalDragGestures(
                    onDragStart = { lifted = lift.value },
                    onDragEnd = {
                        // Only a deliberate release past the threshold places the call.
                        if (handsetLiftCalls(lifted, threshold)) {
                            haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                            place(false)
                        } else drop()
                    },
                    onDragCancel = drop,
                ) { change, dy ->
                    change.consume()
                    lifted = (lifted - dy).coerceIn(0f, threshold * 2f)
                    val now = lifted
                    scope.launch { lift.snapTo(now) }
                }
            }
            .pointerInput(canCall) {
                // Holding the handset picks the SIM, as holding Call does.
                if (canCall) detectTapGestures(onLongPress = { call(true) })
            }
            .semantics {
                contentDescription = "Handset. $LiftHint"
                role = Role.Button
                if (canCall) {
                    onClick(label = "Call") { place(false); true }
                    onLongClick(label = "Call with another SIM") { call(true); true }
                }
            }
            .graphicsLayer {
                val t = (lift.value / threshold).coerceIn(0f, 1.5f)
                translationY = -lift.value
                rotationZ = -6f * t
            },
    ) { drawHandset(lift.value > 0f) }
}

/** The handset: a grip with an earpiece and a mouthpiece cup at each end. */
private fun DrawScope.drawHandset(lifted: Boolean) {
    val w = size.width
    val h = size.height
    val cupW = w * 0.24f
    val cupH = h * 0.62f
    val gripH = h * 0.34f
    val gripTop = h * 0.08f
    val shade = Brush.verticalGradient(listOf(BodyTop, BodyBottom), startY = 0f, endY = h)
    if (lifted) drawRoundRect(Color(0x22000000), topLeft = Offset(w * 0.08f, h * 0.9f), size = Size(w * 0.84f, h * 0.08f),
        cornerRadius = CornerRadius(h * 0.04f))
    for (left in listOf(w * 0.02f, w * 0.98f - cupW)) {
        drawRoundRect(shade, topLeft = Offset(left, gripTop + gripH * 0.4f), size = Size(cupW, cupH),
            cornerRadius = CornerRadius(cupW * 0.45f, cupH * 0.5f))
        drawRoundRect(BodyEdge, topLeft = Offset(left, gripTop + gripH * 0.4f), size = Size(cupW, cupH),
            cornerRadius = CornerRadius(cupW * 0.45f, cupH * 0.5f), style = Stroke(w * 0.007f))
    }
    drawRoundRect(shade, topLeft = Offset(w * 0.1f, gripTop), size = Size(w * 0.8f, gripH), cornerRadius = CornerRadius(gripH / 2))
    drawRoundRect(BodyEdge, topLeft = Offset(w * 0.1f, gripTop), size = Size(w * 0.8f, gripH), cornerRadius = CornerRadius(gripH / 2),
        style = Stroke(w * 0.007f))
    drawRoundRect(BodyShine, topLeft = Offset(w * 0.18f, gripTop + gripH * 0.18f), size = Size(w * 0.5f, gripH * 0.22f),
        cornerRadius = CornerRadius(gripH * 0.11f))
}

/** The number plate under the wheel, the wheel with its ten holes, and the finger stop. */
@Composable
private fun RotaryWheel(onDigit: (Char) -> Unit, size: Dp, modifier: Modifier) {
    val enter by rememberUpdatedState(onDigit)
    val turn = remember { Animatable(0f) }
    var returning by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val haptics = LocalHapticFeedback.current
    val measurer = rememberTextMeasurer()
    // A tick for each hole position the wheel passes on its way back.
    LaunchedEffect(turn) {
        snapshotFlow { floor(turn.value / RotaryHoleStep).toInt() }.distinctUntilChanged().collect {
            if (returning) haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
        }
    }
    Box(modifier.size(size).dialProbe("dial")) {
        Canvas(
            Modifier.size(size).pointerInput(Unit) {
                awaitEachGesture {
                    val down = awaitFirstDown()
                    val c = Offset(this.size.width / 2f, this.size.height / 2f)
                    val r = this.size.width / 2f
                    val v = down.position - c
                    val fromCentre = v.getDistance() / r
                    val digit = if (fromCentre in WheelInner..WheelOuter) rotaryDigitAt(angleOf(v)) else null
                    if (digit == null) return@awaitEachGesture
                    down.consume()
                    returning = false
                    scope.launch { turn.snapTo(0f) }
                    val outcome = withTimeoutOrNull(viewConfiguration.longPressTimeoutMillis) {
                        var moved = false
                        while (!moved) {
                            val change = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: return@withTimeoutOrNull false
                            if (!change.pressed) return@withTimeoutOrNull false
                            moved = (change.position - down.position).getDistance() > viewConfiguration.touchSlop
                            change.consume()
                        }
                        true
                    }
                    when (outcome) {
                        null -> {
                            // Held without turning: the digit goes in directly.
                            haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                            enter(digit)
                            do {
                                val e = awaitPointerEvent()
                                e.changes.forEach { it.consume() }
                            } while (e.changes.any { it.id == down.id && it.pressed })
                        }
                        false -> Unit
                        true -> {
                            val start = angleOf(v)
                            val max = rotaryStopTravel(digit)
                            var travel = 0f
                            var atStop = false
                            while (true) {
                                val change = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: break
                                if (!change.pressed) break
                                travel = rotaryTravel(start, angleOf(change.position - c), max, travel)
                                if (change.positionChange() != Offset.Zero) change.consume()
                                val reached = rotaryDigitOnRelease(digit, travel) != null
                                if (reached && !atStop) haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                                atStop = reached
                                val now = travel
                                scope.launch { turn.snapTo(now) }
                            }
                            rotaryDigitOnRelease(digit, travel)?.let(enter)
                            val from = travel
                            scope.launch {
                                turn.snapTo(from)
                                returning = true
                                turn.animateTo(0f, tween((from * 1.8f).toInt().coerceAtLeast(120), easing = LinearOutSlowInEasing))
                                returning = false
                            }
                        }
                    }
                }
            },
        ) { drawWheel(turn.value, measurer) }
        // Each hole is a button for TalkBack, named by its digit; the drawing has no semantics.
        val hole = size * (HoleRadius * 2f)
        for (d in RotaryDigits) {
            val p = pointAt(Offset.Zero, HoleRing / 2f, rotaryHoleAngle(d))
            Box(
                Modifier
                    .offset(x = size * (0.5f + p.x) - hole / 2, y = size * (0.5f + p.y) - hole / 2)
                    .size(hole)
                    .dialProbe("hole:$d")
                    .semantics {
                        contentDescription = "$d"
                        role = Role.Button
                        onClick(label = "Dial $d") { enter(d); true }
                    },
            )
        }
    }
}

private fun DrawScope.drawWheel(turn: Float, measurer: androidx.compose.ui.text.TextMeasurer) {
    val r = size.minDimension / 2f
    val c = center
    // The number plate, with each digit where its hole rests.
    drawCircle(PlateRim, r * 1.0f, c)
    drawCircle(Plate, r * 0.96f, c)
    val digitStyle = TextStyle(color = Ink, fontSize = (r * 0.17f / density).sp, fontWeight = FontWeight.SemiBold)
    for (d in RotaryDigits) {
        val p = pointAt(c, r * HoleRing, rotaryHoleAngle(d))
        val laid = measurer.measure(d.toString(), digitStyle)
        drawText(laid, topLeft = Offset(p.x - laid.size.width / 2f, p.y - laid.size.height / 2f))
    }
    // The finger wheel, turned by the drag, with the holes cut through it.
    rotate(turn, c) {
        val wheel = Path().apply {
            fillType = PathFillType.EvenOdd
            addOval(Rect(c, r * WheelOuter))
            addOval(Rect(c, r * WheelInner))
            for (d in RotaryDigits) addOval(Rect(pointAt(c, r * HoleRing, rotaryHoleAngle(d)), r * HoleRadius))
        }
        drawPath(wheel, Wheel)
        drawCircle(WheelEdge, r * WheelOuter, c, style = Stroke(r * 0.02f))
        for (d in RotaryDigits) {
            drawCircle(Nickel.copy(alpha = 0.55f), r * HoleRadius, pointAt(c, r * HoleRing, rotaryHoleAngle(d)), style = Stroke(r * 0.018f))
        }
        // The centre card, with a fine ring.
        drawCircle(Plate, r * 0.36f, c)
        drawCircle(PlateRim, r * 0.36f, c, style = Stroke(r * 0.02f))
        drawCircle(PlateRim, r * 0.22f, c, style = Stroke(r * 0.01f))
    }
    // The finger stop: a nickel hook over the wheel's edge, past digit 1.
    val inner = pointAt(c, r * (HoleRing + HoleRadius * 0.2f), RotaryStopAngle)
    val outer = pointAt(c, r * 1.04f, RotaryStopAngle)
    drawLine(NickelDark, inner, outer, strokeWidth = r * 0.075f, cap = StrokeCap.Round)
    drawLine(Nickel, inner, outer, strokeWidth = r * 0.05f, cap = StrokeCap.Round)
}
