package cz.teous.messages.bridge.ui

import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.contract.BridgeContract

/** Whether Messages is here, and whether it's the real one (the bridge talks only to Messages signed with its own key). */
enum class MessagesApp { Missing, Foreign, Ready }

/** The bridge's notification access: on, off, or off because Android may have refused the switch. */
enum class Access { On, Off, Refused }

/** A part of the page's sentence. The networks in it are named by id, in the app's order. */
sealed interface Clause {
    data class AtOnce(val networks: List<String>) : Clause
    data class HalfHour(val networks: List<String>) : Clause
    data class StandBy(val networks: List<String>) : Clause
    /** They arrive through the person's own server, and this phone couldn't take over. */
    data class ThroughServer(val networks: List<String>) : Clause
    /** The person's own server has them and doesn't deliver them, and this phone hasn't got them. */
    data class ServerDown(val networks: List<String>) : Clause
    data class Lost(val networks: List<String>) : Clause
    /** Every network there is has lost its connection, so none needs naming. */
    data object AllLost : Clause
    data class Failing(val networks: List<String>) : Clause
    data class LoggedOut(val networks: List<String>) : Clause
    data class Nowhere(val networks: List<String>) : Clause
    data object NoMessages : Clause
    data object ForeignMessages : Clause
    data object Nothing : Clause
    /** The phone has no internet, whatever each network thinks. */
    data object Offline : Clause
}

/** The one thing to do now. [needed] is false when everything works without it, and then its button isn't white. */
sealed class Step(val needed: Boolean) {
    data object None : Step(false)
    data object Store : Step(true)
    /** A step that connects [network] in Messages. */
    sealed class Connect(needed: Boolean) : Step(needed) { abstract val network: String }
    /** Nothing is connected yet. */
    data class First(override val network: String) : Connect(true)
    data class Again(override val network: String) : Connect(true)
    /** The person's server has it and doesn't deliver it, so this phone can. */
    data class Instead(override val network: String) : Connect(true)
    /** The person's server delivers it, and this phone can take over when it doesn't. */
    data class Backup(override val network: String) : Connect(false)
    /** The notification access. With [backup] only networks that stand by for the server wait for it. */
    data class TurnOn(val backup: Boolean) : Step(!backup)
    data class Allow(val backup: Boolean) : Step(!backup)
}

/** The page's whole answer: its sentence, the step it asks for and the networks that aren't connected anywhere. */
data class Answer(val clauses: List<Clause>, val step: Step, val notLoggedIn: List<String>)

/**
 * All that the page knows. [server] are the networks on the person's own server, each with whether it delivers them; empty
 * without one, and with a Messages that doesn't say.
 */
data class Known(
    val accounts: List<AccountState>, val standby: Set<String> = emptySet(), val server: Map<String, Boolean> = emptyMap(),
    val messages: MessagesApp = MessagesApp.Ready, val access: Access = Access.On, val internet: Internet = Internet.Works,
)

/**
 * What is true now. "At once" stands only for a network that is logged in here and not in trouble, with Messages here and the
 * notification access on. One that stands by for the person's server waits, and one that is only on the server is never
 * said to be missing: it arrives, and connecting it here makes this phone its backup.
 *
 * A sleeping network doesn't notice that the phone went offline, and a connected one only after a while, so the phone's
 * internet is asked too. Android can doubt an internet that works, and a network connected through it proves it does.
 *
 * The step is the one that blocks most: Messages itself, a network that ended its session, one the server doesn't deliver,
 * then the access; after those, what only makes a backup.
 */
fun answer(known: Known): Answer = with(known) {
    val (away, here) = accounts.partition { it.state == AccountState.LOGGED_OUT || it.state == AccountState.BAD_CREDENTIALS }
    val served = away.map { it.network }.filter { server[it] == true }
    val out = away.filter { it.state == AccountState.BAD_CREDENTIALS }.map { it.network } - served.toSet()
    val unserved = away.map { it.network }.filter { server[it] == false } - out.toSet()
    val notLoggedIn = away.map { it.network } - served.toSet() - out.toSet() - unserved.toSet()

    if (messages != MessagesApp.Ready) {
        val why = if (messages == MessagesApp.Missing) Clause.NoMessages else Clause.ForeignMessages
        return Answer(listOfNotNull(Clause.Nowhere(here.map { it.network }).takeIf { here.isNotEmpty() }, why), Step.Store, notLoggedIn)
    }
    val connected = here.size + out.size + served.size + unserved.size
    if (connected == 0) return Answer(listOf(Clause.Nothing), if (notLoggedIn.isEmpty()) Step.None else Step.First(first(notLoggedIn)), notLoggedIn)

    val offline = internet == Internet.None || (internet == Internet.Unproven && accounts.none { it.state == AccountState.CONNECTED })
    if (offline && connected > out.size) {
        val logIn = Clause.LoggedOut(out).takeIf { out.isNotEmpty() }
        return Answer(listOfNotNull(Clause.Offline, logIn), if (out.isEmpty()) Step.None else Step.Again(first(out)), notLoggedIn)
    }

    val (waiting, active) = here.partition { it.network in standby }
    val lost = active.filter { it.state == AccountState.TRANSIENT_DISCONNECT }.map { it.network }
    val failing = active.filter { it.state == AccountState.UNKNOWN_ERROR }.map { it.network }
    val reaching = active.map { it.network } - lost.toSet() - failing.toSet()
    val clauses = buildList {
        if (reaching.isNotEmpty()) add(if (access == Access.On) Clause.AtOnce(reaching) else Clause.HalfHour(reaching))
        if (waiting.isNotEmpty()) add(Clause.StandBy(waiting.map { it.network }))
        if (served.isNotEmpty()) add(Clause.ThroughServer(served))
        if (lost.size == connected) add(Clause.AllLost) else if (lost.isNotEmpty()) add(Clause.Lost(lost))
        if (failing.isNotEmpty()) add(Clause.Failing(failing))
        if (unserved.isNotEmpty()) add(Clause.ServerDown(unserved))
        if (out.isNotEmpty()) add(Clause.LoggedOut(out))
    }
    fun letIn(backup: Boolean) = if (access == Access.Refused) Step.Allow(backup) else Step.TurnOn(backup)
    val step = when {
        out.isNotEmpty() -> Step.Again(first(out))
        unserved.isNotEmpty() -> Step.Instead(first(unserved))
        reaching.isNotEmpty() && access != Access.On -> letIn(backup = false)
        served.isNotEmpty() -> Step.Backup(first(served))
        waiting.isNotEmpty() && access != Access.On -> letIn(backup = true)
        else -> Step.None
    }
    Answer(clauses, step, notLoggedIn)
}

/** Which of [networks], at least one, to connect first: Signal comes last, since its code has to be scanned from another screen. */
private fun first(networks: List<String>): String = networks.minBy { it == BridgeContract.SIGNAL }
