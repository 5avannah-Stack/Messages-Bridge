package cz.teous.messages.bridge.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.tappableElement
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.geometry.lerp
import androidx.compose.ui.geometry.toRect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.isTraversalGroup
import androidx.compose.ui.semantics.paneTitle
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.util.lerp
import cz.teous.messages.bridge.R
import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.core.Hub
import kotlin.math.roundToInt

/** What the page can do. Logging in happens in Messages, so nothing here changes an account. */
class StatusActions(
    val openMessages: () -> Unit, val openStore: () -> Unit, val turnOn: () -> Unit, val allow: () -> Unit, val source: () -> Unit,
    /** Opens Messages on the page that connects this network here, or null with a Messages that has no such page. */
    val connect: ((String) -> Unit)? = null,
)

/**
 * The app's one page: a sentence that says whether the chats reach Messages, the step that is missing when they don't, and a
 * card for each network behind its name.
 */
@Composable
fun StatusScreen(hub: Hub, messages: MessagesApp, access: Access, internet: Internet, actions: StatusActions) {
    val accounts by hub.accounts.collectAsState()
    val standby by hub.standby.collectAsState()
    val server by hub.server.collectAsState()
    StatusScreen(Known(accounts, standby, server, messages, access, internet), remember(hub) { hub.networks().associate { it.id to it.name } }, actions)
}

/** [names] are the networks' names by id. */
@Composable
fun StatusScreen(known: Known, names: Map<String, String>, actions: StatusActions) {
    val answer = answer(known)
    val all = names + (MESSAGES to stringResource(R.string.messages))
    // The network whose card is open; [shown] keeps it until the card has gone back into its mark.
    var open by rememberSaveable { mutableStateOf<String?>(null) }
    var shown by remember { mutableStateOf(open) }
    val marks = remember { mutableStateMapOf<String, Rect>() }
    val card = remember { Animatable(if (open == null) 0f else 1f) }
    LaunchedEffect(open) {
        open?.let { if (it != shown) card.snapTo(0f); shown = it }
        card.animateTo(if (open == null) 0f else 1f, tween(if (open == null) BACK_MS else OPEN_MS, easing = Ease))
        if (open == null) shown = null
    }
    BackHandler(open != null) { open = null }
    val toMessages = if (answer.step == Step.Store) actions.openStore else actions.openMessages

    BoxWithConstraints(Modifier.fillMaxSize().background(Color.Black)) {
        val light by animateFloatAsState(if (open == null) 1f else .34f, tween(200, easing = LinearEasing), label = "light")
        val foot = WindowInsets.tappableElement.asPaddingValues().calculateBottomPadding() + FOOT.dp
        AnimatedContent(
            answer,
            Modifier.fillMaxSize().graphicsLayer { alpha = light }.then(if (open != null) Modifier.clearAndSetSemantics {} else Modifier),
            transitionSpec = { fadeIn(tween(220, easing = LinearEasing)) togetherWith fadeOut(tween(80, easing = LinearEasing)) },
            label = "answer",
        ) { now ->
            Page(now, all, foot, direct = actions.connect != null, hidden = { it == shown }, marked = { id -> onGloballyPositioned { if (now == answer) marks[id] = it.boundsInRoot() } }) { id ->
                if (id == MESSAGES) toMessages() else open = id
            }
        }
        if (open != null) Box(Modifier.fillMaxSize().pointerInput(Unit) { detectTapGestures { open = null } })
        shown?.let { id ->
            known.accounts.firstOrNull { it.network == id }?.let { a ->
                NetworkCard(a, names[id] ?: id, id in known.standby, known.server[id], { marks[id] }, card::value, maxWidth, maxHeight, foot, actions)
            }
        }
        Foot(answer.step, all, actions, toMessages, Modifier.align(Alignment.BottomCenter).padding(bottom = foot))
    }
}

/** The sentence in the middle, what to do under it, and the networks nobody has logged in to. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun Page(answer: Answer, names: Map<String, String>, foot: Dp, direct: Boolean, hidden: (String) -> Boolean, marked: Modifier.(String) -> Modifier, onName: (String) -> Unit) {
    val top = WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + 40.dp
    BoxWithConstraints(Modifier.fillMaxSize().padding(top = top, bottom = foot + (BUTTON + 28).dp), contentAlignment = Alignment.TopCenter) {
        Column(
            Modifier.widthIn(max = WIDEST.dp).fillMaxWidth().verticalScroll(rememberScrollState()).heightIn(min = maxHeight).padding(start = 24.dp, end = 20.dp),
            verticalArrangement = Arrangement.Center,
        ) {
            Sentence(sentence(LocalResources.current, answer.clauses, names), names, hidden, marked, onName)
            val more = when (val step = answer.step) {
                is Step.TurnOn -> stringResource(if (step.backup) R.string.more_turn_on_backup else R.string.more_turn_on)
                is Step.Allow -> stringResource(R.string.more_allow)
                // The button says it all.
                is Step.First -> if (direct) null else stringResource(R.string.more_log_in)
                is Step.Again -> if (direct) stringResource(R.string.more_again, names.getValue(step.network)) else stringResource(R.string.more_log_in_again)
                is Step.Instead -> stringResource(R.string.more_instead, names.getValue(step.network))
                is Step.Backup -> stringResource(R.string.more_backup, names.getValue(step.network))
                Step.None, Step.Store -> null
            }
            if (more != null) BasicText(more, Modifier.padding(top = 22.dp), Type.More)
            if (answer.notLoggedIn.isNotEmpty()) {
                BasicText(stringResource(R.string.state_logged_out), Modifier.padding(top = 34.dp, bottom = 10.dp), Type.Label)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(22.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    for (id in answer.notLoggedIn) {
                        Column(Modifier.widthIn(min = 64.dp).press { onName(id) }, horizontalAlignment = Alignment.CenterHorizontally) {
                            Mark(id, 52.dp, 26.dp, Modifier.marked(id).graphicsLayer { alpha = if (hidden(id)) 0f else 1f })
                            Spacer(Modifier.height(7.dp))
                            BasicText(names[id] ?: id, style = Type.Small)
                        }
                    }
                }
            }
        }
    }
}

/** A network's mark, or Messages', on its disc. */
@Composable
fun Mark(id: String, side: Dp, glyph: Dp, modifier: Modifier = Modifier) {
    Box(modifier.size(side).drawBehind { drawPiece(size.toRect(), Colors.Disc) }, contentAlignment = Alignment.Center) {
        Image(rememberVectorPainter(Icons.network(id)), contentDescription = null, modifier = Modifier.size(glyph))
    }
}

/** The one button, white when something is missing, and the source code beside it. */
@Composable
private fun Foot(step: Step, names: Map<String, String>, actions: StatusActions, toMessages: () -> Unit, modifier: Modifier = Modifier) {
    val connect = actions.connect
    val (label, act) = when {
        step is Step.Connect && connect != null -> stringResource(R.string.connect, names.getValue(step.network)) to { connect(step.network) }
        step == Step.Store -> stringResource(R.string.get_messages) to toMessages
        step is Step.TurnOn -> stringResource(R.string.turn_on) to actions.turnOn
        step is Step.Allow -> stringResource(R.string.allow) to actions.allow
        else -> stringResource(R.string.open_messages) to toMessages
    }
    Row(modifier.widthIn(max = WIDEST.dp).fillMaxWidth().padding(horizontal = 18.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        BigButton(label, step.needed, act, Modifier.weight(1f))
        val source = stringResource(R.string.source) + ", " + stringResource(R.string.licence)
        Box(
            Modifier.size(BUTTON.dp).press(onClick = actions.source).semantics { contentDescription = source }.drawBehind { drawPiece(size.toRect(), Colors.Button) },
            contentAlignment = Alignment.Center,
        ) { Image(rememberVectorPainter(Icons.Code), contentDescription = null, modifier = Modifier.size(24.dp)) }
    }
}

@Composable
private fun BigButton(label: String, bright: Boolean, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val ground by animateColorAsState(if (bright) Color.White else Colors.Button, tween(160, easing = LinearEasing), label = "ground")
    Box(
        modifier.heightIn(min = BUTTON.dp).press(onClick = onClick).drawBehind { if (bright) drawRoundRect(ground, cornerRadius = CornerRadius(size.height / 2)) else drawPiece(size.toRect(), ground) }
            .padding(horizontal = 18.dp, vertical = 8.dp),
        contentAlignment = Alignment.Center,
    ) { BasicText(label, style = Type.Button.copy(color = if (bright) Color.Black else Color.White, textAlign = TextAlign.Center)) }
}

/**
 * A network's card: who is logged in, how it stands, and the way to Messages when it needs a login. It grows out of the mark
 * at [from] with [progress] from 0 to 1, and the mark goes with it to its place in the card.
 */
@Composable
private fun NetworkCard(
    a: AccountState, name: String, standby: Boolean, server: Boolean?, from: () -> Rect?, progress: () -> Float, width: Dp, height: Dp, foot: Dp,
    actions: StatusActions,
) {
    val density = LocalDensity.current
    val top = WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + 10.dp
    val wide = minOf(width - 24.dp, WIDEST.dp)
    val most = height - top - foot - (BUTTON + 18).dp
    var tall by remember { mutableFloatStateOf(0f) }

    /** Where the card rests: beside its mark's height, and clear of the status bar and the button. */
    fun rest(): Rect = with(density) {
        val x = (width - wide).toPx() / 2
        val lowest = (height - foot - (BUTTON + 18).dp).toPx() - tall
        val y = ((from()?.center?.y ?: (height.toPx() / 2)) - tall / 2).coerceAtMost(lowest).coerceAtLeast(top.toPx())
        Rect(Offset(x, y), Size(wide.toPx(), tall))
    }
    fun start(): Rect = from() ?: rest().let { Rect(it.center, 0f) }
    fun now(): Rect = lerp(start(), rest(), progress())

    Box(
        Modifier.fillMaxSize().drawWithContent {
            if (tall == 0f) return@drawWithContent
            val at = now()
            val r = lerp(start().minDimension / 2, 30.dp.toPx(), progress())
            drawPane(at, r)
            clipPath(Path().apply { addRoundRect(RoundRect(at, CornerRadius(r))) }) { this@drawWithContent.drawContent() }
        },
    ) {
        Column(
            Modifier.offset { now().let { IntOffset((it.center.x - wide.toPx() / 2).roundToInt(), it.top.roundToInt()) } }
                .graphicsLayer { alpha = ((progress() - .5f) / .5f).coerceIn(0f, 1f) }
                .width(wide).heightIn(max = most).onSizeChanged { tall = it.height.toFloat() }
                .semantics { paneTitle = name; isTraversalGroup = true }
                .pointerInput(Unit) { detectTapGestures {} }
                .verticalScroll(rememberScrollState()).padding(horizontal = 18.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            val needsLogin = a.state == AccountState.LOGGED_OUT || a.state == AccountState.BAD_CREDENTIALS
            val who = a.displayName.takeIf { a.state != AccountState.LOGGED_OUT }
            Spacer(Modifier.height((IN + MARK).dp))
            BasicText(name, Modifier.padding(top = 16.dp), Type.Name.copy(textAlign = TextAlign.Center))
            if (who != null) BasicText(who, Modifier.padding(top = 4.dp), Type.Who.copy(textAlign = TextAlign.Center))
            Row(Modifier.padding(top = 12.dp, bottom = 16.dp), horizontalArrangement = Arrangement.spacedBy(7.dp), verticalAlignment = Alignment.CenterVertically) {
                val bad = a.state == AccountState.BAD_CREDENTIALS || a.state == AccountState.LOGGED_OUT && server == false
                if (bad) Box(Modifier.size(8.dp).drawBehind { drawCircle(Colors.ProblemDot) })
                BasicText(stringResource(stateText(a.state, standby, server)), style = Type.State.copy(color = if (bad) Colors.Problem else Type.State.color, textAlign = TextAlign.Center))
            }
            if (needsLogin) {
                // What arrives through the server works without it, so the card says what it's for and its button isn't white.
                if (server == true) BasicText(stringResource(R.string.more_backup, name), Modifier.padding(bottom = 12.dp), Type.Who.copy(textAlign = TextAlign.Center))
                val connect = actions.connect
                BigButton(
                    if (connect != null) stringResource(R.string.connect, name) else stringResource(R.string.open_messages), server != true,
                    { if (connect != null) connect(a.network) else actions.openMessages() }, Modifier.fillMaxWidth().padding(top = 8.dp),
                )
            }
            Spacer(Modifier.height(if (needsLogin) 28.dp else 18.dp))
        }
    }
    // The mark on its way, over the card.
    val side = MARK.dp
    Box(
        Modifier.size(side).graphicsLayer {
            if (tall == 0f) { alpha = 0f; return@graphicsLayer }
            val end = rest().let { Rect(Offset(it.center.x - size.width / 2, it.top + IN.dp.toPx()), size) }
            val at = lerp(start(), end, progress())
            translationX = at.center.x - size.width / 2
            translationY = at.center.y - size.height / 2
            scaleX = at.width / size.width
            scaleY = scaleX
        },
    ) { Mark(a.network, side, side / 2) }
}

private fun stateText(state: Int, standby: Boolean, server: Boolean?): Int = when {
    state == AccountState.LOGGED_OUT -> when (server) {
        true -> R.string.state_through_server
        false -> R.string.state_server_down
        null -> R.string.state_logged_out
    }
    state == AccountState.BAD_CREDENTIALS -> R.string.state_bad_credentials
    standby -> R.string.state_standby
    state == AccountState.CONNECTING -> R.string.state_connecting
    state == AccountState.CONNECTED -> R.string.state_connected
    state == AccountState.SLEEPING -> R.string.state_sleeping
    state == AccountState.TRANSIENT_DISCONNECT -> R.string.state_transient
    else -> R.string.state_error
}

private const val FOOT = 14
private const val BUTTON = 54
/** The mark in a card, and the room over it. */
private const val MARK = 104
private const val IN = 34
/** On a tablet or a phone on its side the page stays this wide, in the middle. */
private const val WIDEST = 560
