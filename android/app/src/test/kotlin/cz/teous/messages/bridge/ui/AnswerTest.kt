package cz.teous.messages.bridge.ui

import android.app.Application
import android.content.res.Configuration
import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.contract.AccountState.BAD_CREDENTIALS
import cz.teous.messages.bridge.contract.AccountState.CONNECTED
import cz.teous.messages.bridge.contract.AccountState.CONNECTING
import cz.teous.messages.bridge.contract.AccountState.LOGGED_OUT
import cz.teous.messages.bridge.contract.AccountState.SLEEPING
import cz.teous.messages.bridge.contract.AccountState.TRANSIENT_DISCONNECT
import cz.teous.messages.bridge.contract.AccountState.UNKNOWN_ERROR
import cz.teous.messages.bridge.core.Hub
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.util.Locale

/** One test for each thing the page can say, in both languages, and one over every state there is. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class AnswerTest {
    private val names = mapOf("whatsapp" to "WhatsApp", "signal" to "Signal", "instagram" to "Instagram", MESSAGES to "Messages")

    private fun accounts(vararg states: Int) = listOf("whatsapp", "signal", "instagram").zip(states.toList()) { id, s -> Hub.account(id, s) }

    private fun said(answer: Answer, language: String): String {
        val context = RuntimeEnvironment.getApplication()
        val res = context.createConfigurationContext(Configuration(context.resources.configuration).apply { setLocale(Locale.forLanguageTag(language)) }).resources
        return spoken(sentence(res, answer.clauses, names), names)
    }

    private fun check(answer: Answer, step: Step, en: String, cs: String) {
        assertEquals(step, answer.step)
        assertEquals(en, said(answer, "en"))
        assertEquals(cs, said(answer, "cs"))
    }

    private fun now(vararg states: Int, standby: Set<String> = emptySet(), messages: MessagesApp = MessagesApp.Ready, access: Access = Access.On) =
        answer(accounts(*states), standby, messages, access)

    @Test
    fun everythingWorks() = check(
        now(CONNECTED, SLEEPING, CONNECTING), Step.None,
        "WhatsApp, Signal and Instagram reach Messages at once.", "WhatsApp, Signal a Instagram chodí do Messages hned.",
    )

    @Test
    fun oneNetwork() {
        val one = now(SLEEPING, LOGGED_OUT, LOGGED_OUT)
        check(one, Step.None, "WhatsApp reaches Messages at once.", "WhatsApp chodí do Messages hned.")
        assertEquals(listOf("signal", "instagram"), one.notLoggedIn)
    }

    @Test
    fun noAccess() = check(
        now(SLEEPING, SLEEPING, SLEEPING, access = Access.Off), Step.TurnOn,
        "WhatsApp, Signal and Instagram reach Messages only every half hour.", "WhatsApp, Signal a Instagram chodí do Messages jen každou půlhodinu.",
    )

    @Test
    fun aRefusedSwitch() = check(
        now(LOGGED_OUT, SLEEPING, LOGGED_OUT, access = Access.Refused), Step.Allow,
        "Signal reaches Messages only every half hour.", "Signal chodí do Messages jen každou půlhodinu.",
    )

    @Test
    fun loggedOutByTheNetwork() = check(
        now(BAD_CREDENTIALS, SLEEPING, SLEEPING), Step.LogInAgain,
        "Signal and Instagram reach Messages at once. WhatsApp logged you out.", "Signal a Instagram chodí do Messages hned. WhatsApp tě odhlásil.",
    )

    @Test
    fun loggedOutAndNoAccess() = check(
        now(BAD_CREDENTIALS, BAD_CREDENTIALS, SLEEPING, access = Access.Off), Step.LogInAgain,
        "Instagram reaches Messages only every half hour. WhatsApp and Signal logged you out.", "Instagram chodí do Messages jen každou půlhodinu. WhatsApp a Signal tě odhlásily.",
    )

    @Test
    fun nothingConnected() {
        val new = now(LOGGED_OUT, LOGGED_OUT, LOGGED_OUT, access = Access.Off)
        check(new, Step.LogIn, "Nothing reaches Messages yet.", "Do Messages zatím nic nechodí.")
        assertEquals(3, new.notLoggedIn.size)
    }

    /** Standby waits for Messages' own word, so it needs no access. */
    @Test
    fun standingBy() = check(
        now(SLEEPING, CONNECTED, SLEEPING, standby = names.keys, access = Access.Off), Step.None,
        "WhatsApp, Signal and Instagram stand by while your server works.", "WhatsApp, Signal a Instagram jsou v záloze, dokud funguje tvůj server.",
    )

    @Test
    fun oneStandingBy() = check(
        now(SLEEPING, SLEEPING, LOGGED_OUT, standby = setOf("signal")), Step.None,
        "WhatsApp reaches Messages at once. Signal stands by while your server works.", "WhatsApp chodí do Messages hned. Signal je v záloze, dokud funguje tvůj server.",
    )

    @Test
    fun connectionLost() = check(
        now(TRANSIENT_DISCONNECT, TRANSIENT_DISCONNECT, LOGGED_OUT), Step.None,
        "Connection lost, trying again.", "Spojení se ztratilo, zkouším to znovu.",
    )

    @Test
    fun oneConnectionLost() = check(
        now(TRANSIENT_DISCONNECT, CONNECTED, LOGGED_OUT), Step.None,
        "Signal reaches Messages at once. WhatsApp lost the connection and is trying again.", "Signal chodí do Messages hned. WhatsApp ztratil spojení a zkouší to znovu.",
    )

    @Test
    fun oneFailing() = check(
        now(CONNECTED, LOGGED_OUT, UNKNOWN_ERROR), Step.None,
        "WhatsApp reaches Messages at once. Instagram isn't working right now.", "WhatsApp chodí do Messages hned. Instagram teď nefunguje.",
    )

    @Test
    fun messagesMissing() = check(
        now(SLEEPING, SLEEPING, SLEEPING, messages = MessagesApp.Missing), Step.Store,
        "WhatsApp, Signal and Instagram have nowhere to go. Messages isn't installed.", "WhatsApp, Signal a Instagram nemají kam chodit. Messages není nainstalované.",
    )

    @Test
    fun messagesMissingAndNothingConnected() = check(
        now(LOGGED_OUT, LOGGED_OUT, LOGGED_OUT, messages = MessagesApp.Missing), Step.Store,
        "Messages isn't installed.", "Messages není nainstalované.",
    )

    @Test
    fun messagesOfSomeoneElse() = check(
        now(SLEEPING, LOGGED_OUT, LOGGED_OUT, messages = MessagesApp.Foreign), Step.Store,
        "WhatsApp has nowhere to go. This copy of Messages isn't signed by its maker.", "WhatsApp nemá kam chodit. Tahle kopie Messages není podepsaná autorem.",
    )

    /** Whatever happens: no false "at once", and every network somebody logged in to is in the sentence once. */
    @Test
    fun theSentenceIsTrueInEveryState() {
        val states = listOf(LOGGED_OUT, CONNECTING, CONNECTED, SLEEPING, TRANSIENT_DISCONNECT, BAD_CREDENTIALS, UNKNOWN_ERROR)
        val ids = listOf("whatsapp", "signal", "instagram")
        val standbys = (0 until 8).map { bits -> ids.filterIndexedTo(HashSet()) { i, _ -> bits shr i and 1 == 1 } }
        for (a in states) for (b in states) for (c in states) for (standby in standbys) for (m in MessagesApp.entries) for (access in Access.entries) {
            val accounts = accounts(a, b, c)
            val got = answer(accounts, standby, m, access)
            val where = "$a $b $c $standby $m $access: $got"
            val atOnce = got.clauses.filterIsInstance<Clause.AtOnce>().flatMap { it.networks }
            if (atOnce.isNotEmpty()) assertTrue(where, m == MessagesApp.Ready && access == Access.On)
            for (x in accounts) {
                val works = x.state == CONNECTING || x.state == CONNECTED || x.state == SLEEPING
                if (x.network in atOnce) assertTrue(where, works && x.network !in standby)
            }
            val named = got.clauses.flatMap {
                when (it) {
                    is Clause.AtOnce -> it.networks
                    is Clause.HalfHour -> it.networks
                    is Clause.StandBy -> it.networks
                    is Clause.Lost -> it.networks
                    is Clause.Failing -> it.networks
                    is Clause.LoggedOut -> it.networks
                    is Clause.Nowhere -> it.networks
                    Clause.AllLost, Clause.NoMessages, Clause.ForeignMessages, Clause.Nothing -> emptyList()
                }
            }
            assertEquals(where, named.distinct(), named)
            val loggedIn = accounts.filter { it.state != LOGGED_OUT }
            if (m == MessagesApp.Ready && Clause.AllLost !in got.clauses) assertEquals(where, loggedIn.map { it.network }.toSet(), named.toSet())
            assertEquals(where, accounts.filter { it.state == LOGGED_OUT }.map { it.network }, got.notLoggedIn)
            if (m == MessagesApp.Ready && loggedIn.any { it.state == BAD_CREDENTIALS }) assertEquals(where, Step.LogInAgain, got.step)
            assertTrue(where, got.clauses.isNotEmpty())
        }
    }
}
