package cz.teous.messages.bridge.ui

import android.app.Application
import android.graphics.Bitmap
import android.graphics.Canvas
import androidx.activity.ComponentActivity
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performFirstLinkClick
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.unit.dp
import androidx.core.graphics.createBitmap
import cz.teous.messages.bridge.R
import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.core.Hub
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File

// Draws the page with synthetic accounts at the width of a narrow phone to build/screens/*.png (build/screens/cs in
// Czech), so it can be looked at without one. Texts are checked through the app's strings, so ScreensCzechTest runs the
// same in Czech.
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w367dp-h808dp-xxhdpi", application = Application::class)
open class ScreensTest {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()

    private val res get() = compose.activity.resources
    private val names = mapOf("whatsapp" to "WhatsApp", "signal" to "Signal", "instagram" to "Instagram")
    private val pressed = mutableListOf<String>()

    private fun save(name: String) {
        val czech = res.configuration.locales[0].language == "cs"
        val dir = File(if (czech) "build/screens/cs" else "build/screens").apply { mkdirs() }
        // Compose's own capture waits for a frame Robolectric never sends, so the window is drawn by hand.
        val shot = compose.runOnIdle {
            val window = compose.activity.window.decorView
            createBitmap(window.width, window.height).also { window.draw(Canvas(it)) }
        }
        File(dir, "$name.png").outputStream().use { shot.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun show(vararg states: Int, messages: MessagesApp = MessagesApp.Ready, access: Access = Access.On, standby: Set<String> = emptySet(), internet: Internet = Internet.Works, server: Map<String, Boolean> = emptyMap(), older: Boolean = false): Answer {
        val accounts = names.keys.zip(states.toList()) { id, state ->
            Hub.account(id, state).apply { displayName = if (id == "instagram") LONG_NAME else "+1 000 000 0001" }
        }
        val actions = StatusActions({ pressed += "messages" }, { pressed += "store" }, { pressed += "turnOn" }, { pressed += "allow" }, { pressed += "source" }, if (older) null else { id -> pressed += id })
        val known = Known(accounts, standby, server, messages, access, internet)
        compose.setContent { StatusScreen(known, names, actions) }
        return answer(known)
    }

    /** The sentence is whole and over the button, and the button does [does]. */
    private fun check(shot: String, answer: Answer, button: Int, does: String, white: Boolean = answer.step.needed) {
        assertEquals(white, answer.step.needed)
        val all = names + (MESSAGES to res.getString(R.string.messages))
        val said = compose.onNode(hasContentDescription(spoken(sentence(res, answer.clauses, all), all)))
        said.assertIsDisplayed()
        save(shot)
        val label = compose.onNodeWithText(if (button == R.string.connect) res.getString(button, names[does]) else res.getString(button))
        val (text, foot) = said.getUnclippedBoundsInRoot() to label.getUnclippedBoundsInRoot()
        assertTrue("$text over $foot", text.top >= 24.dp && text.bottom < foot.top)
        assertTrue("$text in the window", text.left >= 0.dp && text.right <= 367.dp)
        label.performClick()
        assertEquals(listOf(does), pressed)
    }

    @Test
    fun works() {
        val a = show(AccountState.CONNECTED, AccountState.SLEEPING, AccountState.SLEEPING)
        check("ok", a, R.string.open_messages, "messages")
    }

    @Test
    fun noAccess() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.SLEEPING, access = Access.Off)
        check("wake", a, R.string.turn_on, "turnOn")
    }

    @Test
    fun refusedSwitch() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.SLEEPING, access = Access.Refused)
        check("unlock", a, R.string.allow, "allow")
    }

    @Test
    fun loggedOut() {
        val a = show(AccountState.BAD_CREDENTIALS, AccountState.SLEEPING, AccountState.SLEEPING)
        check("login", a, R.string.connect, "whatsapp", white = true)
    }

    @Test
    fun oneNetwork() {
        val a = show(AccountState.SLEEPING, AccountState.LOGGED_OUT, AccountState.LOGGED_OUT)
        check("one", a, R.string.open_messages, "messages")
    }

    @Test
    fun nothingYet() {
        val a = show(AccountState.LOGGED_OUT, AccountState.LOGGED_OUT, AccountState.LOGGED_OUT)
        check("new", a, R.string.connect, "whatsapp", white = true)
    }

    @Test
    fun standby() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.SLEEPING, standby = names.keys)
        check("standby", a, R.string.open_messages, "messages")
    }

    @Test
    fun allOnTheServer() {
        val a = show(AccountState.LOGGED_OUT, AccountState.LOGGED_OUT, AccountState.LOGGED_OUT, access = Access.Off, server = names.keys.associateWith { true })
        check("server", a, R.string.connect, "whatsapp", white = false)
    }

    /** WhatsApp here and on the server, Signal only on the server, Instagram only here: also the longest without a fault. */
    @Test
    fun oneOfEach() {
        val a = show(AccountState.SLEEPING, AccountState.LOGGED_OUT, AccountState.SLEEPING, standby = setOf("whatsapp"), server = mapOf("whatsapp" to true, "signal" to true))
        check("mix", a, R.string.connect, "signal", white = false)
    }

    @Test
    fun serverDown() {
        val a = show(AccountState.SLEEPING, AccountState.LOGGED_OUT, AccountState.LOGGED_OUT, server = names.keys.associateWith { false })
        check("server-down", a, R.string.connect, "instagram", white = true)
    }

    /** The access is all that's left, and nothing waits for it while the server works. */
    @Test
    fun standbyWithoutAccess() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.SLEEPING, access = Access.Off, standby = names.keys, server = names.keys.associateWith { true })
        check("standby-access", a, R.string.turn_on, "turnOn", white = false)
    }

    /** A Messages without the page that connects one network opens as it is. */
    @Test
    fun anOlderMessages() {
        val a = show(AccountState.LOGGED_OUT, AccountState.LOGGED_OUT, AccountState.LOGGED_OUT, older = true)
        check("older", a, R.string.open_messages, "messages", white = true)
    }

    @Test
    fun lost() {
        val a = show(AccountState.TRANSIENT_DISCONNECT, AccountState.TRANSIENT_DISCONNECT, AccountState.TRANSIENT_DISCONNECT)
        check("lost", a, R.string.open_messages, "messages")
    }

    @Test
    fun offline() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.SLEEPING, internet = Internet.None)
        check("offline", a, R.string.open_messages, "messages")
    }

    @Test
    fun noMessages() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.SLEEPING, messages = MessagesApp.Missing)
        check("missing", a, R.string.get_messages, "store")
    }

    @Test
    fun foreignMessages() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.SLEEPING, messages = MessagesApp.Foreign)
        check("foreign", a, R.string.get_messages, "store")
    }

    /** The longest thing the page can say: every network in a state of its own. */
    @Test
    fun longest() {
        val a = show(AccountState.BAD_CREDENTIALS, AccountState.SLEEPING, AccountState.SLEEPING, access = Access.Off, standby = setOf("signal"))
        check("longest", a, R.string.connect, "whatsapp")
    }

    /** At the largest text the page scrolls, and the button stays. */
    @Test
    @Config(fontScale = 2f)
    fun largeText() {
        show(AccountState.BAD_CREDENTIALS, AccountState.SLEEPING, AccountState.SLEEPING, access = Access.Off, standby = setOf("signal"))
        compose.onNodeWithText(res.getString(R.string.connect, "WhatsApp")).assertIsDisplayed()
        save("large")
    }

    @Test
    fun cardOfANetworkThatLoggedOut() {
        show(AccountState.SLEEPING, AccountState.LOGGED_OUT, AccountState.BAD_CREDENTIALS)
        compose.onNodeWithText("Signal").performClick()
        compose.onNodeWithText(res.getString(R.string.state_logged_out)).assertIsDisplayed()
        save("card-signal")
        compose.runOnIdle { compose.activity.onBackPressedDispatcher.onBackPressed() }
        compose.waitForIdle()
        // Only the page's own word over the networks nobody has logged in to is left.
        compose.onAllNodesWithText(res.getString(R.string.state_logged_out)).assertCountEquals(1)
        save("card-closed")
    }

    @Test
    fun cardOfANetworkOnTheServer() {
        val a = show(AccountState.SLEEPING, AccountState.LOGGED_OUT, AccountState.LOGGED_OUT, standby = setOf("whatsapp"), server = names.keys.associateWith { true })
        val all = names + (MESSAGES to res.getString(R.string.messages))
        compose.onNode(hasContentDescription(spoken(sentence(res, a.clauses, all), all))).performFirstLinkClick { (it.item as LinkAnnotation.Clickable).tag == "signal" }
        compose.onNodeWithText(res.getString(R.string.state_through_server)).assertIsDisplayed()
        save("card-server")
        compose.onNodeWithText(res.getString(R.string.connect, "Signal")).performClick()
        assertEquals(listOf("signal"), pressed)
    }

    /** A name in the sentence opens its card, and the longest name an account can have fits it. */
    @Test
    fun cardFromTheSentence() {
        val a = show(AccountState.SLEEPING, AccountState.SLEEPING, AccountState.BAD_CREDENTIALS)
        val all = names + (MESSAGES to res.getString(R.string.messages))
        val said = spoken(sentence(res, a.clauses, all), all)
        compose.onNode(hasContentDescription(said)).performFirstLinkClick { (it.item as LinkAnnotation.Clickable).tag == "instagram" }
        compose.onNodeWithText(LONG_NAME).assertIsDisplayed()
        compose.onNodeWithText(res.getString(R.string.state_bad_credentials)).assertIsDisplayed()
        save("card-instagram")
    }

    companion object {
        const val LONG_NAME = "synthetic.person.with_a_very_long_name.of.their.own"
    }
}

@Config(sdk = [35], qualifiers = "cs-w367dp-h808dp-xxhdpi", application = Application::class)
class ScreensCzechTest : ScreensTest()
