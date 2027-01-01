package cz.teous.messages.bridge.core

import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.contract.Chat
import cz.teous.messages.bridge.contract.LoginStep
import cz.teous.messages.bridge.contract.Message
import cz.teous.messages.bridge.contract.NetworkInfo
import cz.teous.messages.bridge.contract.Person
import cz.teous.messages.bridge.contract.Reaction
import cz.teous.messages.bridge.contract.Typing
import java.io.File

/**
 * One network, as the hub sees it. A connector speaks its network's protocol and nothing else: the hub keeps chats,
 * history, events and the connection policy (docs/OVERVIEW.md). Network calls block; the hub calls them off the main
 * thread. A new network adds a connector and one line in [Networks].
 */
interface Connector {
    val info: NetworkInfo

    /** Apps whose notifications mean this network has news, such as com.whatsapp. */
    val wakePackages: Set<String>

    val isLoggedIn: Boolean

    /** The first step of [flowId]. Later steps of a DISPLAY step go to [ConnectorSink.login] with the same [loginId]. */
    fun startLogin(flowId: String, loginId: String): LoginStep
    fun submitLogin(loginId: String, stepId: String, values: Map<String, String>): LoginStep
    fun cancelLogin(loginId: String)

    fun connect()
    fun disconnect()

    /** Logs out on the network. The hub wipes the network's folder afterwards. */
    fun logout()

    /** Sends and returns the network's id for the message. */
    fun send(chatId: String, out: Outgoing): String

    /** Gives [message] the person's reaction [emoji] in place of any before it, or with [remove] takes that one back. */
    fun react(chatId: String, message: Message, emoji: String, remove: Boolean)

    /** Changes the text of [message], the person's own. The network's own event then says so, through the sink. */
    fun edit(chatId: String, message: Message, text: String)

    /** Deletes [message], the person's own, for everyone. The network's own event then says so, through the sink. */
    fun delete(chatId: String, message: Message)

    /**
     * Fetches the media of [message], which came without it, by the source it came with. Blocks while it does, and throws
     * [MediaGone] when nobody has it any more.
     */
    fun fetchMedia(message: Message, source: String): File

    /** Who is in the group [chatId]. Blocks while it asks the network. */
    fun people(chatId: String): List<Person>

    /** The picture of a chat or a person, fetched when it's older than a day and the network is connected; null without one. */
    fun picture(id: String): File?

    /** Read receipts for [message] and everything before it in [chatId]. */
    fun markRead(chatId: String, message: Message)

    fun close()
}

/** A message's media is on no server and no device any more. */
class MediaGone : Exception("media gone")

/** A message on its way out; [file] is the bridge's own copy of the media. */
data class Outgoing(
    val localId: String,
    val text: String?,
    val kind: Int,
    val file: File?,
    val mime: String?,
    val fileName: String?,
    val durationS: Int,
    val replyToId: String?,
    /** The message [replyToId] names, for a network whose replies carry what they answer; null when it isn't kept. */
    val replyTo: Message?,
)

/**
 * An edit to [text], or with null a delete for everyone. [by] is who made it: "me" for the person, and null when the
 * network has made sure of it.
 */
data class Change(val text: String?, val atMs: Long, val by: String?) {
    /**
     * Whether the one who made it may change [m]. WhatsApp leaves that to the receiver: only a message's sender edits it,
     * and only they or a [group]'s admin, whom WhatsApp checks, delete it.
     */
    fun fits(m: Message, group: Boolean): Boolean = when {
        by == null -> true
        by == ME -> m.fromMe
        text == null && group -> true
        m.fromMe -> false
        else -> {
            // The same person can be named by number in one message and by WhatsApp's own id in the next.
            val sender = m.senderId.orEmpty()
            by.substringAfter('@') != sender.substringAfter('@') || by.substringBefore('@') == sender.substringBefore('@').substringBefore(':')
        }
    }

    companion object {
        const val ME = "me"
    }
}

/** What a connector reports. Every call may come from any thread. */
interface ConnectorSink {
    fun state(state: AccountState)

    /** A chat's details. Empty fields keep what's stored; unread < 0 keeps the stored count. */
    fun chat(chat: Chat)

    /**
     * A message, live or from history. Repeats are ignored. [source] is what the network takes to fetch its media later
     * ([Connector.fetchMedia]); null when it has none.
     */
    fun message(message: Message, source: String? = null)

    /** Someone reacted to a message; an empty emoji takes theirs back. */
    fun reaction(chatId: String, messageId: String, reaction: Reaction)

    /** A message's text was changed, or it was deleted for everyone. The message may still be on its way. */
    fun change(chatId: String, messageId: String, change: Change)

    /** [who] has read the person's messages up to the newest of [ids], in whichever chats those are, or up to [upToMs] in [chatId]. */
    fun seen(chatId: String?, who: String, name: String?, ids: List<String>, upToMs: Long)

    /** Someone is writing, or stopped. */
    fun typing(typing: Typing)

    /** The media of a message is saved at [file], or failed when [file] is null. */
    fun media(chatId: String, messageId: String, file: File?)

    /** The person read [chatId] up to [messageId] on another device. */
    fun readElsewhere(chatId: String, messageId: String)

    fun login(step: LoginStep)
}

/** Builds a network's connector over its own folder. */
fun interface ConnectorFactory {
    fun create(dir: File, sink: ConnectorSink): Connector
}
