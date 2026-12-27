package cz.teous.messages.bridge.ui

import cz.teous.messages.bridge.contract.AccountState

/** Whether Messages is here, and whether it's T's (the bridge talks only to Messages signed with his key). */
enum class MessagesApp { Missing, Foreign, Ready }

/** The bridge's notification access: on, off, or off because Android may have refused the switch. */
enum class Access { On, Off, Refused }

/** A part of the page's sentence. The networks in it are named by id, in the app's order. */
sealed interface Clause {
    data class AtOnce(val networks: List<String>) : Clause
    data class HalfHour(val networks: List<String>) : Clause
    data class StandBy(val networks: List<String>) : Clause
    data class Lost(val networks: List<String>) : Clause
    /** Every network there is has lost its connection, so none needs naming. */
    data object AllLost : Clause
    data class Failing(val networks: List<String>) : Clause
    data class LoggedOut(val networks: List<String>) : Clause
    data class Nowhere(val networks: List<String>) : Clause
    data object NoMessages : Clause
    data object ForeignMessages : Clause
    data object Nothing : Clause
}

/** The one thing to do now, by what blocks first: Messages itself, a login, then Android's notification access. */
enum class Step { None, Store, LogIn, LogInAgain, TurnOn, Allow }

/** The page's whole answer: its sentence, the step it asks for and the networks nobody has logged in to. */
data class Answer(val clauses: List<Clause>, val step: Step, val notLoggedIn: List<String>)

/**
 * What is true now. "At once" stands only for a network that is logged in and not in trouble, with Messages here and the
 * notification access on. A network on standby waits for Messages' own word, so the access doesn't matter to it.
 */
fun answer(accounts: List<AccountState>, standby: Set<String>, messages: MessagesApp, access: Access): Answer {
    val loggedIn = accounts.filter { it.state != AccountState.LOGGED_OUT }
    val notLoggedIn = (accounts - loggedIn.toSet()).map { it.network }
    val (out, inUse) = loggedIn.partition { it.state == AccountState.BAD_CREDENTIALS }
    val names = inUse.map { it.network }

    if (messages != MessagesApp.Ready) {
        val why = if (messages == MessagesApp.Missing) Clause.NoMessages else Clause.ForeignMessages
        return Answer(listOfNotNull(Clause.Nowhere(names).takeIf { names.isNotEmpty() }, why), Step.Store, notLoggedIn)
    }
    if (loggedIn.isEmpty()) return Answer(listOf(Clause.Nothing), Step.LogIn, notLoggedIn)

    val (waiting, active) = inUse.partition { it.network in standby }
    val lost = active.filter { it.state == AccountState.TRANSIENT_DISCONNECT }.map { it.network }
    val failing = active.filter { it.state == AccountState.UNKNOWN_ERROR }.map { it.network }
    val reaching = active.map { it.network } - lost.toSet() - failing.toSet()
    val clauses = buildList {
        if (reaching.isNotEmpty()) add(if (access == Access.On) Clause.AtOnce(reaching) else Clause.HalfHour(reaching))
        if (waiting.isNotEmpty()) add(Clause.StandBy(waiting.map { it.network }))
        if (lost.size == loggedIn.size) add(Clause.AllLost) else if (lost.isNotEmpty()) add(Clause.Lost(lost))
        if (failing.isNotEmpty()) add(Clause.Failing(failing))
        if (out.isNotEmpty()) add(Clause.LoggedOut(out.map { it.network }))
    }
    val step = when {
        out.isNotEmpty() -> Step.LogInAgain
        reaching.isEmpty() || access == Access.On -> Step.None
        access == Access.Refused -> Step.Allow
        else -> Step.TurnOn
    }
    return Answer(clauses, step, notLoggedIn)
}
