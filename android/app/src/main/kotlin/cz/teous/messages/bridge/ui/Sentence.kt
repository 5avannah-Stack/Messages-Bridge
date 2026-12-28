package cz.teous.messages.bridge.ui

import android.content.res.Resources
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cz.teous.messages.bridge.R

/** Messages' own id in the sentence, beside the networks'. */
const val MESSAGES = "messages"

/**
 * The sentence as the strings have it: {nets} and {messages} stand for names and *stars* round what weighs most. A fault
 * weighs more than what works, so "at once" is plain beside one.
 */
fun sentence(res: Resources, clauses: List<Clause>, names: Map<String, String>): String {
    val fault = clauses.any { it is Clause.LoggedOut || it is Clause.Lost || it is Clause.Failing || it is Clause.ServerDown }
    return clauses.joinToString(" ") { c ->
        fun of(id: Int, networks: List<String>) = res.getQuantityString(id, networks.size).replace("{nets}", list(res, networks, names))
        when (c) {
            is Clause.AtOnce -> of(R.plurals.say_at_once, c.networks).plainIf(fault)
            is Clause.HalfHour -> of(R.plurals.say_half_hour, c.networks).plainIf(fault)
            is Clause.StandBy -> of(R.plurals.say_standby, c.networks).plainIf(fault)
            is Clause.ThroughServer -> of(R.plurals.say_through_server, c.networks).plainIf(fault)
            is Clause.ServerDown -> of(R.plurals.say_server_down, c.networks)
            is Clause.Lost -> of(R.plurals.say_lost, c.networks)
            is Clause.Failing -> of(R.plurals.say_failing, c.networks)
            is Clause.LoggedOut -> of(R.plurals.say_logged_out, c.networks)
            is Clause.Nowhere -> of(R.plurals.say_nowhere, c.networks)
            Clause.AllLost -> res.getString(R.string.say_all_lost)
            Clause.NoMessages -> res.getString(R.string.say_no_messages)
            Clause.ForeignMessages -> res.getString(R.string.say_foreign_messages)
            Clause.Nothing -> res.getString(R.string.say_nothing)
            Clause.Offline -> res.getString(R.string.say_offline)
        }
    }
}

private fun String.plainIf(plain: Boolean) = if (plain) replace("*", "") else this

/** "{whatsapp}, {signal} and {instagram}". */
private fun list(res: Resources, networks: List<String>, names: Map<String, String>): String {
    val marks = networks.filter { it in names }.map { "{$it}" }
    return if (marks.size < 2) marks.joinToString() else marks.dropLast(1).joinToString(", ") + " " + res.getString(R.string.and) + " " + marks.last()
}

/** The same sentence as TalkBack reads it. */
fun spoken(sentence: String, names: Map<String, String>): String =
    names.entries.fold(sentence.replace("*", "").replace(' ', ' ')) { s, (id, name) -> s.replace("{$id}", name) }

/** The page's sentence. Every name in it, with its mark, is a button ([onName]). [marked] tells where a mark stands. */
@Composable
fun Sentence(text: String, names: Map<String, String>, hidden: (String) -> Boolean, marked: Modifier.(String) -> Modifier, onName: (String) -> Unit, modifier: Modifier = Modifier) {
    val density = LocalDensity.current
    // One scale for the words and the marks: Android enlarges small text more than large, which would part them. Up to 1.3 a
    // name and its mark still fit a narrow phone's line.
    val scale = density.fontScale.coerceAtMost(1.3f)
    CompositionLocalProvider(LocalDensity provides Density(density.density, 1f)) {
        val said = spoken(text, names)
        BasicText(
            styled(text, names, onName),
            modifier.semantics { contentDescription = said; liveRegion = LiveRegionMode.Polite },
            style = Type.Sentence.run { copy(fontSize = fontSize * scale, lineHeight = lineHeight * scale, letterSpacing = letterSpacing * scale) },
            inlineContent = names.keys.associateWith { id ->
                InlineTextContent(Placeholder(((DISC + 8) * scale).sp, (DISC * scale).sp, PlaceholderVerticalAlign.TextCenter)) {
                    // The name beside it is the button for TalkBack and a keyboard.
                    Box(Modifier.fillMaxSize().pointerInput(id, onName) { detectTapGestures { onName(id) } }, contentAlignment = Alignment.CenterStart) {
                        Mark(id, (DISC * scale).dp, (26 * scale).dp, Modifier.marked(id).graphicsLayer { alpha = if (hidden(id)) 0f else 1f })
                    }
                }
            },
        )
    }
}

private fun styled(text: String, names: Map<String, String>, onName: (String) -> Unit): AnnotatedString = buildAnnotatedString {
    val bold = SpanStyle(color = Colors.Text, fontWeight = FontWeight.Bold)
    val link = TextLinkStyles(bold, focusedStyle = SpanStyle(textDecoration = TextDecoration.Underline), pressedStyle = SpanStyle(color = Colors.Quiet))
    text.split("*").forEachIndexed { i, part ->
        withStyle(if (i % 2 == 1) bold else SpanStyle()) {
            var from = 0
            for (m in Regex("\\{(\\w+)\\}").findAll(part)) {
                append(part.substring(from, m.range.first))
                val id = m.groupValues[1]
                appendInlineContent(id)
                withLink(LinkAnnotation.Clickable(id, link) { onName(id) }) { append(WORD_JOINER + names.getValue(id)) }
                from = m.range.last + 1
            }
            append(part.substring(from))
        }
    }
}

private const val DISC = 40
/** Keeps a mark and its name on one line. */
private const val WORD_JOINER = "\u2060"
