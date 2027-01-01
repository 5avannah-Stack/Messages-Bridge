package cz.teous.messages.bridge.core

import android.util.Base64
import cz.teous.messages.bridge.contract.Chat
import cz.teous.messages.bridge.contract.LinkPreview
import cz.teous.messages.bridge.contract.Message
import cz.teous.messages.bridge.contract.Person
import cz.teous.messages.bridge.contract.Reaction
import cz.teous.messages.bridge.contract.Typing
import java.io.File
import org.json.JSONArray
import org.json.JSONObject

/**
 * Reads the chats and messages the Go networks (networks/whatsapp, signalbridge and instagram) write as JSON into the
 * contract's types. All write the same shape; each network's own events (state, login) stay in its connector.
 */
internal object GoEvents {
    fun chat(network: String, json: JSONObject, endToEnd: Boolean) = Chat().apply {
        this.network = network
        id = json.getString("id")
        name = json.text("name")
        // One that only touches a chat doesn't say which it is, and the store keeps what it knows.
        type = if (!json.has("group")) 0 else if (json.getBoolean("group")) Chat.TYPE_GROUP else Chat.TYPE_DIRECT
        phone = json.text("phone")
        handle = json.text("handle")
        serverId = json.text("serverId")
        lastTimeMs = json.optLong("lastMs")
        unread = json.optInt("unread", -1)
        this.endToEnd = endToEnd
    }

    fun message(network: String, json: JSONObject) = Message().apply {
        this.network = network
        chatId = json.getString("chat")
        id = json.getString("id")
        senderId = json.text("sender")
        senderName = json.text("pushName")
        senderPhone = json.text("senderPhone")
        fromMe = json.optBoolean("fromMe")
        timeMs = json.getLong("timestamp")
        kind = kind(json.optString("kind"))
        text = json.text("text")
        mime = json.text("mime")
        fileName = json.text("fileName")
        size = json.optLong("size")
        durationS = json.optInt("seconds")
        mediaState = when {
            json.optBoolean("media") -> Message.MEDIA_PENDING
            source(json) != null -> Message.MEDIA_AWAY
            else -> Message.MEDIA_NONE
        }
        history = json.optBoolean("history")
        replyToId = json.text("replyTo")
        editedMs = json.optLong("edited")
        reactions = json.optJSONArray("reactions")?.let { a -> Array(a.length()) { reaction(a.getJSONObject(it)) } }
        link = json.optJSONObject("link")?.let(::link)
    }

    /** A link's card, as the networks and [NetworkStore] write it. */
    fun link(json: JSONObject) = LinkPreview().apply {
        url = json.getString("url")
        title = json.getString("title")
        text = json.text("text")
        image = json.text("image")?.let { Base64.decode(it, Base64.DEFAULT) }
    }

    fun json(link: LinkPreview): String =
        JSONObject().put("url", link.url).put("title", link.title).put("text", link.text).put("image", link.image?.let { Base64.encodeToString(it, Base64.NO_WRAP) }).toString()

    /** What the network takes to fetch the message's media later ([Connector.fetchMedia]). */
    fun source(json: JSONObject): String? = json.text("source")

    /** Runs a Go network's FetchMedia, whose error for a file nobody has is the word "gone". */
    fun fetch(run: () -> String): File = try {
        File(run())
    } catch (e: Exception) {
        throw if (e.message == "gone") MediaGone() else e
    }

    /** A group's people, as the networks' People writes them. */
    fun people(list: String): List<Person> = JSONArray(list).let { all ->
        List(all.length()) { i ->
            val json = all.getJSONObject(i)
            Person().apply {
                id = json.getString("id")
                name = json.text("name")
                phone = json.text("phone")
                admin = json.optBoolean("admin")
                me = json.optBoolean("me")
            }
        }
    }

    /** Hands [sink] an event about a message that is there already, or about who reads and writes. Other kinds are the connector's. */
    fun told(kind: String, json: JSONObject, sink: ConnectorSink) {
        when (kind) {
            "edited" -> sink.change(json.getString("chat"), json.getString("id"), Change(json.getString("text"), json.optLong("timestamp"), json.text("by")))
            "deleted" -> sink.change(json.getString("chat"), json.getString("id"), Change(null, 0, json.text("by")))
            "seen" -> sink.seen(json.text("chat"), json.getString("sender"), json.text("pushName"), json.optJSONArray("ids")?.let { a -> List(a.length(), a::getString) }.orEmpty(), json.optLong("upToMs"))
            "typing" -> sink.typing(Typing().apply {
                chatId = json.getString("chat")
                senderId = json.getString("sender")
                senderName = json.text("pushName")
                typing = json.optBoolean("on")
            })
        }
    }

    /** One person's reaction; an empty emoji means they took it back. */
    fun reaction(json: JSONObject) = Reaction().apply {
        senderId = json.text("sender")
        senderName = json.text("pushName")
        fromMe = json.optBoolean("fromMe")
        emoji = json.optString("emoji")
        timeMs = json.optLong("timestamp")
    }

    fun kind(name: String) = when (name) {
        "text" -> Message.KIND_TEXT
        "image" -> Message.KIND_IMAGE
        "video" -> Message.KIND_VIDEO
        "audio" -> Message.KIND_AUDIO
        "voice" -> Message.KIND_VOICE
        "file" -> Message.KIND_FILE
        "sticker" -> Message.KIND_STICKER
        else -> Message.KIND_OTHER
    }

    /** What SendMedia calls each kind; null for what the networks can't send as media. */
    fun mediaKind(kind: Int) = when (kind) {
        Message.KIND_IMAGE -> "image"
        Message.KIND_VIDEO -> "video"
        Message.KIND_AUDIO -> "audio"
        Message.KIND_VOICE -> "voice"
        Message.KIND_FILE -> "file"
        else -> null
    }

    private fun JSONObject.text(name: String): String? = (opt(name) as? String)?.ifEmpty { null }
}
