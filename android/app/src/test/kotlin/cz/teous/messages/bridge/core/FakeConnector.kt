package cz.teous.messages.bridge.core

import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.contract.LoginFlow
import cz.teous.messages.bridge.contract.LoginStep
import cz.teous.messages.bridge.contract.Message
import cz.teous.messages.bridge.contract.NetworkInfo
import cz.teous.messages.bridge.contract.Person
import java.io.File
import java.util.Collections
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/** A network that talks to nobody: tests drive it through [sink] and read what the hub asked of it. */
class FakeConnector(val dir: File, val sink: ConnectorSink) : Connector {
    override val info = NetworkInfo().apply {
        id = ID
        name = "Fake"
        loginFlows = arrayOf(LoginFlow().apply { id = "code"; name = "Code" })
        capabilities = NetworkInfo.CAP_MEDIA or NetworkInfo.CAP_REACTIONS or NetworkInfo.CAP_REPLIES or NetworkInfo.CAP_EDIT or NetworkInfo.CAP_DELETE
        maxMediaBytes = 1_000
    }
    override val wakePackages = setOf("org.example.fake")
    override var isLoggedIn = File(dir, "paired").exists()
    val calls: MutableList<String> = Collections.synchronizedList(mutableListOf())
    val sent: MutableList<Pair<Outgoing, ByteArray?>> = Collections.synchronizedList(mutableListOf())
    var failSend = false

    /** Connecting takes until the test says so. */
    @Volatile var slow = false

    /** Disconnecting takes until the test opens it. */
    @Volatile var letGo: CountDownLatch? = null

    override fun startLogin(flowId: String, loginId: String) = LoginStep().apply {
        type = LoginStep.TYPE_DISPLAY
        this.loginId = loginId
        stepId = "show"
        network = ID
        displayType = LoginStep.DISPLAY_CODE
        displayData = "ABCD-EFGH"
    }

    override fun submitLogin(loginId: String, stepId: String, values: Map<String, String>) = throw IllegalStateException("nothing to submit")

    override fun cancelLogin(loginId: String) {
        calls += "cancelLogin"
    }

    override fun connect() {
        calls += "connect"
        if (!slow) connected()
    }

    fun connected() = sink.state(AccountState().apply { state = AccountState.CONNECTED; displayName = "10000000001" })

    override fun disconnect() {
        calls += "disconnect"
        letGo?.await(5, TimeUnit.SECONDS)
        calls += "disconnected"
        sink.state(AccountState().apply { state = AccountState.TRANSIENT_DISCONNECT })
    }

    override fun logout() {
        calls += "logout"
        isLoggedIn = false
    }

    override fun send(chatId: String, out: Outgoing): String {
        if (failSend) throw java.io.IOException("offline")
        sent += out to out.file?.readBytes()
        return "remote-${out.localId}"
    }

    override fun react(chatId: String, message: Message, emoji: String, remove: Boolean) {
        if (failSend) throw IllegalStateException("synthetic failure")
        calls += "${if (remove) "unreact" else "react"} ${message.id} $emoji"
    }

    override fun edit(chatId: String, message: Message, text: String) {
        if (failSend) throw IllegalStateException("synthetic failure")
        sink.change(chatId, message.id, Change(text, message.timeMs + 500, null))
    }

    override fun delete(chatId: String, message: Message) {
        if (failSend) throw IllegalStateException("synthetic failure")
        sink.change(chatId, message.id, Change(null, 0, null))
    }

    /** What its servers have, by source. */
    val files = mutableMapOf<String, String>()

    override fun fetchMedia(message: Message, source: String): File {
        calls += "fetch $source"
        return File(dir, "media/${message.id}").apply { writeText(files[source] ?: throw MediaGone()) }
    }

    var people = emptyList<Person>()
    var picture: File? = null

    override fun people(chatId: String): List<Person> {
        if (failSend) throw IllegalStateException("synthetic failure")
        return people
    }

    override fun picture(id: String) = picture

    override fun markRead(chatId: String, message: Message) {
        calls += "markRead ${message.id}"
    }

    override fun close() = Unit

    companion object {
        const val ID = "fake"
    }
}
