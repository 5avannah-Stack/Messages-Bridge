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
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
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

    private fun now(vararg states: Int, standby: Set<String> = emptySet(), messages: MessagesApp = MessagesApp.Ready, access: Access = Access.On, internet: Internet = Internet.Works, server: Map<String, Boolean> = emptyMap()) =
        answer(Known(accounts(*states), standby, server, messages, access, internet))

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
        now(SLEEPING, SLEEPING, SLEEPING, access = Access.Off), Step.TurnOn(backup = false),
        "WhatsApp, Signal and Instagram reach Messages only every half hour.", "WhatsApp, Signal a Instagram chodí do Messages jen každou půlhodinu.",
    )

    @Test
    fun aRefusedSwitch() = check(
        now(LOGGED_OUT, SLEEPING, LOGGED_OUT, access = Access.Refused), Step.Allow(backup = false),
        "Signal reaches Messages only every half hour.", "Signal chodí do Messages jen každou půlhodinu.",
    )

    @Test
    fun loggedOutByTheNetwork() = check(
        now(BAD_CREDENTIALS, SLEEPING, SLEEPING), Step.Again("whatsapp"),
        "Signal and Instagram reach Messages at once. WhatsApp logged you out.", "Signal a Instagram chodí do Messages hned. WhatsApp tě odhlásil.",
    )

    @Test
    fun loggedOutAndNoAccess() = check(
        now(BAD_CREDENTIALS, BAD_CREDENTIALS, SLEEPING, access = Access.Off), Step.Again("whatsapp"),
        "Instagram reaches Messages only every half hour. WhatsApp and Signal logged you out.", "Instagram chodí do Messages jen každou půlhodinu. WhatsApp a Signal tě odhlásily.",
    )

    @Test
    fun nothingConnected() {
        val new = now(LOGGED_OUT, LOGGED_OUT, LOGGED_OUT, access = Access.Off)
        check(new, Step.First("whatsapp"), "Nothing reaches Messages yet.", "Do Messages zatím nic nechodí.")
        assertEquals(3, new.notLoggedIn.size)
    }

    /** Standby waits for Messages' own word. The access is for the day the server is down, so it's asked for without a white button. */
    @Test
    fun standingBy() = check(
        now(SLEEPING, CONNECTED, SLEEPING, standby = names.keys, access = Access.Off), Step.TurnOn(backup = true),
        "WhatsApp, Signal and Instagram stand by while your server works.", "WhatsApp, Signal a Instagram jsou v záloze, dokud funguje tvůj server.",
    )

    @Test
    fun oneStandingBy() = check(
        now(SLEEPING, SLEEPING, LOGGED_OUT, standby = setOf("signal")), Step.None,
        "WhatsApp reaches Messages at once. Signal stands by while your server works.", "WhatsApp chodí do Messages hned. Signal je v záloze, dokud funguje tvůj server.",
    )

    /** Every network arrives through the server and none is here: nothing is missing, and WhatsApp is the first backup. */
    @Test
    fun allOnTheServer() {
        val served = now(LOGGED_OUT, LOGGED_OUT, LOGGED_OUT, access = Access.Off, server = mapOf("whatsapp" to true, "signal" to true, "instagram" to true))
        check(
            served, Step.Backup("whatsapp"),
            "WhatsApp, Signal and Instagram reach Messages through your server.", "WhatsApp, Signal a Instagram chodí do Messages přes tvůj server.",
        )
        assertFalse(served.step.needed)
        assertEquals(emptyList<String>(), served.notLoggedIn)
    }

    /** WhatsApp here and on the server, Signal only on the server, Instagram only here. */
    @Test
    fun oneOfEach() = check(
        now(SLEEPING, LOGGED_OUT, CONNECTED, standby = setOf("whatsapp"), server = mapOf("whatsapp" to true, "signal" to true)), Step.Backup("signal"),
        "Instagram reaches Messages at once. WhatsApp stands by while your server works. Signal reaches Messages through your server.",
        "Instagram chodí do Messages hned. WhatsApp je v záloze, dokud funguje tvůj server. Signal chodí do Messages přes tvůj server.",
    )

    /** Signal's code has to be scanned from another screen, so it isn't the one to start with. */
    @Test
    fun signalComesLast() {
        assertEquals(Step.Backup("instagram"), now(SLEEPING, LOGGED_OUT, LOGGED_OUT, standby = setOf("whatsapp"), server = mapOf("whatsapp" to true, "signal" to true, "instagram" to true)).step)
        assertEquals(Step.Backup("signal"), now(SLEEPING, LOGGED_OUT, SLEEPING, server = mapOf("signal" to true)).step)
    }

    @Test
    fun onTheServerAndOneNowhere() {
        val some = now(LOGGED_OUT, LOGGED_OUT, LOGGED_OUT, server = mapOf("signal" to true))
        check(some, Step.Backup("signal"), "Signal reaches Messages through your server.", "Signal chodí do Messages přes tvůj server.")
        assertEquals(listOf("whatsapp", "instagram"), some.notLoggedIn)
    }

    /** The server is down and only WhatsApp is here to take over. */
    @Test
    fun theServerIsDown() {
        val down = now(SLEEPING, LOGGED_OUT, LOGGED_OUT, server = mapOf("whatsapp" to false, "signal" to false, "instagram" to false))
        check(
            down, Step.Instead("instagram"),
            "WhatsApp reaches Messages at once. Your server isn't delivering Signal and Instagram right now.",
            "WhatsApp chodí do Messages hned. Tvůj server teď Signal a Instagram nedoručuje.",
        )
        assertTrue(down.step.needed)
    }

    /** The network ended the session here, and the server still delivers it: nothing is lost. */
    @Test
    fun loggedOutHereAndOnTheServer() = check(
        now(BAD_CREDENTIALS, LOGGED_OUT, LOGGED_OUT, server = mapOf("whatsapp" to true)), Step.Backup("whatsapp"),
        "WhatsApp reaches Messages through your server.", "WhatsApp chodí do Messages přes tvůj server.",
    )

    @Test
    fun loggedOutHereAndTheServerIsDown() = check(
        now(BAD_CREDENTIALS, LOGGED_OUT, LOGGED_OUT, server = mapOf("whatsapp" to false)), Step.Again("whatsapp"),
        "WhatsApp logged you out.", "WhatsApp tě odhlásil.",
    )

    @Test
    fun offlineWithAServer() = check(
        now(LOGGED_OUT, LOGGED_OUT, LOGGED_OUT, internet = Internet.None, server = mapOf("whatsapp" to true)), Step.None,
        "This phone is offline. New messages come once it's back online.", "Telefon je bez internetu. Nové zprávy dorazí, až se zase připojí.",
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

    /** Sleeping networks don't notice it, and one still thinks it's connected. */
    @Test
    fun offline() = check(
        now(CONNECTED, SLEEPING, SLEEPING, access = Access.Off, internet = Internet.None), Step.None,
        "This phone is offline. New messages come once it's back online.", "Telefon je bez internetu. Nové zprávy dorazí, až se zase připojí.",
    )

    @Test
    fun offlineAndLoggedOut() = check(
        now(BAD_CREDENTIALS, SLEEPING, SLEEPING, internet = Internet.None), Step.Again("whatsapp"),
        "This phone is offline. New messages come once it's back online. WhatsApp logged you out.", "Telefon je bez internetu. Nové zprávy dorazí, až se zase připojí. WhatsApp tě odhlásil.",
    )

    /** Android can doubt an internet that works: a network connected through it knows better. */
    @Test
    fun aDoubtedInternet() {
        assertEquals(listOf(Clause.Offline), now(SLEEPING, SLEEPING, SLEEPING, internet = Internet.Unproven).clauses)
        assertEquals(listOf(Clause.AtOnce(listOf("whatsapp", "signal", "instagram"))), now(CONNECTED, SLEEPING, SLEEPING, internet = Internet.Unproven).clauses)
    }

    /**
     * Whatever happens: no false "at once", every network that is here or on the server is in the sentence once, and one that
     * the server delivers is never said to be missing.
     */
    @Test
    fun theSentenceIsTrueInEveryState() {
        val states = listOf(LOGGED_OUT, CONNECTING, CONNECTED, SLEEPING, TRANSIENT_DISCONNECT, BAD_CREDENTIALS, UNKNOWN_ERROR)
        val ids = listOf("whatsapp", "signal", "instagram")
        val standbys = (0 until 8).map { bits -> ids.filterIndexedTo(HashSet()) { i, _ -> bits shr i and 1 == 1 } }
        val word = listOf(null, true, false)
        val servers = word.flatMap { a -> word.flatMap { b -> word.map { c -> ids.zip(listOf(a, b, c)).mapNotNull { (id, w) -> w?.let { id to it } }.toMap() } } }
        for (a in states) for (b in states) for (c in states) {
            val accounts = accounts(a, b, c)
            for (standby in standbys) for (server in servers) for (m in MessagesApp.entries) for (access in Access.entries) for (internet in Internet.entries) {
                isTrue(Known(accounts, standby, server, m, access, internet))
            }
        }
    }

    private fun isTrue(k: Known) {
        val got = answer(k)
        // Put together only for a failure: this runs two million times.
        fun that(ok: Boolean) { if (!ok) fail("${k.accounts.map { it.state }} ${k.copy(accounts = emptyList())}: $got") }
        val away = k.accounts.filter { it.state == LOGGED_OUT || it.state == BAD_CREDENTIALS }.map { it.network }
        val named = got.clauses.flatMap {
            when (it) {
                is Clause.AtOnce -> it.networks
                is Clause.HalfHour -> it.networks
                is Clause.StandBy -> it.networks
                is Clause.ThroughServer -> it.networks
                is Clause.ServerDown -> it.networks
                is Clause.Lost -> it.networks
                is Clause.Failing -> it.networks
                is Clause.LoggedOut -> it.networks
                is Clause.Nowhere -> it.networks
                Clause.AllLost, Clause.NoMessages, Clause.ForeignMessages, Clause.Nothing, Clause.Offline -> emptyList()
            }
        }
        val step = got.step
        that(got.clauses.isNotEmpty() && named.size == named.toSet().size)
        that(got.notLoggedIn == k.accounts.filter { it.state == LOGGED_OUT && it.network !in k.server }.map { it.network })
        for (clause in got.clauses) when (clause) {
            is Clause.AtOnce -> {
                that(k.messages == MessagesApp.Ready && k.access == Access.On && k.internet != Internet.None)
                that(k.internet == Internet.Works || k.accounts.any { it.state == CONNECTED })
                that(k.accounts.filter { it.network in clause.networks }.all { it.state in WORKING && it.network !in k.standby })
            }
            is Clause.ThroughServer -> that(clause.networks.all { it in away && k.server[it] == true })
            is Clause.ServerDown -> that(clause.networks.all { it in away && k.server[it] == false })
            is Clause.LoggedOut -> that(clause.networks.none { k.server[it] == true })
            else -> Unit
        }
        if (k.messages != MessagesApp.Ready) return that(step == Step.Store)
        if (Clause.AllLost !in got.clauses && Clause.Offline !in got.clauses) that(named.toSet() == k.accounts.map { it.network }.toSet() - got.notLoggedIn.toSet())
        // The step connects only what isn't here, and only a backup when nothing is wrong with it.
        if (step is Step.Connect) that(step.network in away)
        if (step is Step.Backup) that(k.server[step.network] == true)
        if (step is Step.First) that(k.server.isEmpty() && away.size == 3)
        val ended = k.accounts.any { it.state == BAD_CREDENTIALS && k.server[it.network] != true }
        that(ended == step is Step.Again)
    }

    private companion object {
        val WORKING = setOf(CONNECTING, CONNECTED, SLEEPING)
    }
}
