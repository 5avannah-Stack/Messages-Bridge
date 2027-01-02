package cz.teous.messages.bridge.core

import android.app.Application
import android.os.DeadObjectException
import android.os.ParcelFileDescriptor
import org.json.JSONObject
import org.robolectric.RuntimeEnvironment
import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.contract.Chat
import cz.teous.messages.bridge.contract.Event
import cz.teous.messages.bridge.contract.IBridgeListener
import cz.teous.messages.bridge.contract.LinkPreview
import cz.teous.messages.bridge.contract.LoginStep
import cz.teous.messages.bridge.contract.Message
import cz.teous.messages.bridge.contract.Person
import cz.teous.messages.bridge.contract.Reaction
import cz.teous.messages.bridge.contract.SendRequest
import cz.teous.messages.bridge.contract.SendResult
import cz.teous.messages.bridge.contract.Typing
import cz.teous.messages.bridge.wake.CatchUp
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.File
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicInteger

/** Everything is synthetic: +1 000 numbers, made-up names, a network that talks to nobody. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class HubTest {
    private val context = RuntimeEnvironment.getApplication()
    private lateinit var root: File
    private lateinit var fake: FakeConnector
    private val wakes = AtomicInteger()
    private val hubs = mutableListOf<Hub>()

    @Before
    fun setUp() {
        root = File(context.cacheDir, "hub-${System.nanoTime()}").apply { mkdirs() }
    }

    @After
    fun tearDown() {
        hubs.forEach { it.close() }
        root.deleteRecursively()
    }

    private val awake = CopyOnWriteArrayList<Long>()

    private fun hub(paired: Boolean = true, threads: Int = 1, now: () -> Long = System::currentTimeMillis): Hub {
        // Paired before the hub opens, as a store left by an earlier run; a logout's fresh connector isn't.
        if (paired) File(root, "networks/${FakeConnector.ID}").apply { mkdirs() }.resolve("paired").writeText("1")
        val factory = ConnectorFactory { dir, sink -> FakeConnector(dir, sink).also { fake = it } }
        return Hub(context, root, mapOf(FakeConnector.ID to factory), Executors.newFixedThreadPool(threads), Executors.newSingleThreadScheduledExecutor(), { wakes.incrementAndGet() }, { awake += it }, now)
            .also { hubs += it }
    }

    private fun message(id: String, timeMs: Long, fromMe: Boolean = false, history: Boolean = false) = Message().apply {
        chatId = CHAT
        this.id = id
        senderId = if (fromMe) "10000000001@s.whatsapp.net" else CHAT
        this.fromMe = fromMe
        this.timeMs = timeMs
        kind = Message.KIND_TEXT
        text = "synthetic $id"
        this.history = history
    }

    private fun waitFor(what: String, ms: Long = 5_000, check: () -> Boolean) {
        val until = System.currentTimeMillis() + ms
        while (!check()) {
            if (System.currentTimeMillis() > until) throw AssertionError("timed out waiting for $what")
            Thread.sleep(10)
        }
    }

    @Test
    fun messagesBecomeStoredEventsUntilAcked() {
        val hub = hub()
        fake.sink.message(message("a", 1_000))
        fake.sink.message(message("a", 1_000))   // a repeat
        fake.sink.message(message("b", 2_000, history = true))
        val events = hub.events(0, 100).filter { it.type == Event.TYPE_MESSAGE }
        assertEquals(listOf("a", "b"), events.map { it.message?.id })
        assertTrue(events.zipWithNext().all { (x, y) -> x.seq < y.seq })
        // Only the live one from them counts as unread.
        assertEquals(1, hub.chats(FakeConnector.ID, 0, 10).single().unread)
        // With nobody listening, Messages gets the data-free wake.
        waitFor("wake") { wakes.get() > 0 }
        hub.ack(events.last().seq)
        assertTrue(hub.events(0, 100).none { it.seq <= events.last().seq })
    }

    /** Messages reads and acks everything stored, as a wake makes it. */
    private fun read(hub: Hub): List<String> {
        val events = hub.events(0, 500)
        events.lastOrNull()?.let { hub.ack(it.seq) }
        return events.filter { it.type == Event.TYPE_MESSAGE }.mapNotNull { it.message?.id }
    }

    @Test
    fun aWakeThatFallsInTheGapIsMadeUpOnce() {
        val hub = hub()
        fake.sink.message(message("a", 1_000))
        waitFor("wake") { wakes.get() == 1 }
        assertEquals(listOf("a"), read(hub))
        // The second and third of a burst come within the gap: one more wake brings both, right after it.
        fake.sink.message(message("b", 2_000))
        Thread.sleep(100)
        fake.sink.message(message("c", 3_000))
        assertEquals(1, wakes.get())
        waitFor("the wake after the gap") { wakes.get() == 2 }
        assertEquals(listOf("b", "c"), read(hub))
        Thread.sleep(2_500)
        assertEquals(2, wakes.get())
    }

    @Test
    fun whatAListenerMissedWakesMessages() {
        val hub = hub()
        // Its process died before the push arrived.
        hub.setListener(object : IBridgeListener.Stub() {
            override fun onEvents(events: Array<Event>) = throw DeadObjectException()
        })
        fake.sink.message(message("a", 1_000))
        waitFor("wake") { wakes.get() > 0 }
        assertTrue("a" in read(hub))
    }

    @Test
    fun aPushNobodyReadsIsFollowedByAWake() {
        val hub = hub()
        // Android froze Messages with its listener still set: pushes go out and nothing reads them.
        hub.setListener(object : IBridgeListener.Stub() {
            override fun onEvents(events: Array<Event>) = Unit
        })
        fake.sink.message(message("a", 1_000))
        waitFor("wake", 10_000) { wakes.get() > 0 }
        assertTrue("a" in read(hub))
    }

    @Test
    fun aPushMessagesReadsNeedsNoWake() {
        val hub = hub()
        hub.setListener(object : IBridgeListener.Stub() {
            override fun onEvents(events: Array<Event>) = hub.ack(events.last().seq)
        })
        fake.sink.message(message("a", 1_000))
        Thread.sleep(Hub.ACK_MS + 500)
        assertEquals(0, wakes.get())
    }

    @Test
    fun eventsSurviveARestart() {
        hub().also { fake.sink.message(message("a", 1_000)) }.close()
        hubs.clear()
        val again = hub()
        assertEquals("a", again.events(0, 100).single { it.type == Event.TYPE_MESSAGE }.message?.id)
    }

    @Test
    fun listenerGetsPushesInOrderAndLoginSteps() {
        val hub = hub(paired = false)
        val got = CopyOnWriteArrayList<Event>()
        hub.setListener(object : IBridgeListener.Stub() {
            override fun onEvents(events: Array<Event>) {
                got.addAll(events)
            }
        })
        val step = hub.startLogin(FakeConnector.ID, "code")
        assertEquals(LoginStep.DISPLAY_CODE, step.displayType)
        fake.sink.login(LoginStep().apply { type = LoginStep.TYPE_COMPLETE; loginId = step.loginId; stepId = "done"; accountId = "10000000001" })
        repeat(120) { fake.sink.message(message("m$it", 1_000L + it)) }
        waitFor("pushes") { got.count { it.type == Event.TYPE_MESSAGE } == 120 }
        val login = got.single { it.type == Event.TYPE_LOGIN }
        assertEquals(0, login.seq)
        assertEquals(LoginStep.TYPE_COMPLETE, login.login?.type)
        val seqs = got.filter { it.seq > 0 }.map { it.seq }
        assertEquals(seqs.sorted(), seqs)
    }

    @Test
    fun sendReportsSentAndFailed() {
        val hub = hub()
        val media = File(root, "photo.jpg").apply { writeBytes(byteArrayOf(1, 2, 3)) }
        val id = hub.send(SendRequest().apply {
            network = FakeConnector.ID
            chatId = CHAT
            localId = "local-1"
            text = "caption"
            kind = Message.KIND_IMAGE
            this.media = ParcelFileDescriptor.open(media, ParcelFileDescriptor.MODE_READ_ONLY)
            mime = "image/jpeg"
        })
        assertEquals("local-1", id)
        waitFor("sent") { sendResult(hub, "local-1") != null }
        val ok = sendResult(hub, "local-1")!!
        assertEquals(SendResult.SENT, ok.state)
        assertEquals("remote-local-1", ok.messageId)
        assertEquals(listOf<Byte>(1, 2, 3), fake.sent.single().second?.toList())

        fake.failSend = true
        hub.send(SendRequest().apply { network = FakeConnector.ID; chatId = CHAT; localId = "local-2"; text = "hi"; kind = Message.KIND_TEXT })
        waitFor("failed") { sendResult(hub, "local-2") != null }
        assertEquals(SendResult.FAILED, sendResult(hub, "local-2")?.state)
    }

    @Test
    fun anOldPhotoIsFetchedWhenItsOpened() {
        val hub = hub()
        fun photo(id: String) = message(id, 1_000, history = true).apply { kind = Message.KIND_IMAGE; mediaState = Message.MEDIA_AWAY }
        fun state(id: String) = hub.message(FakeConnector.ID, CHAT, id)?.mediaState
        fake.sink.message(photo("old"), "where")
        fake.sink.message(photo("lost"), "nowhere")
        fake.files["where"] = "a photo"
        repeat(2) {
            val text = ParcelFileDescriptor.AutoCloseInputStream(hub.openMedia(FakeConnector.ID, CHAT, "old")).use { it.readBytes().decodeToString() }
            assertEquals("a photo", text)
        }
        assertEquals("once, connected first", listOf("connect", "fetch where"), fake.calls.toList())
        assertEquals(Message.MEDIA_READY, state("old"))
        assertThrows(IllegalStateException::class.java) { hub.openMedia(FakeConnector.ID, CHAT, "lost") }
        assertEquals(Message.MEDIA_FAILED, state("lost"))

        // A live one whose download failed can be asked for again.
        fake.sink.message(photo("live").apply { mediaState = Message.MEDIA_PENDING }, "where")
        fake.sink.media(CHAT, "live", null)
        assertEquals(Message.MEDIA_AWAY, state("live"))
    }

    private fun sendResult(hub: Hub, localId: String) = hub.events(0, 500).firstOrNull { it.type == Event.TYPE_SEND && it.send?.localId == localId }?.send

    @Test(expected = IllegalArgumentException::class)
    fun mediaOverTheNetworksLimitIsRefused() {
        val hub = hub()
        val big = File(root, "big.bin").apply { writeBytes(ByteArray(2_000)) }
        hub.send(SendRequest().apply {
            network = FakeConnector.ID
            chatId = CHAT
            kind = Message.KIND_FILE
            media = ParcelFileDescriptor.open(big, ParcelFileDescriptor.MODE_READ_ONLY)
        })
    }

    @Test
    fun aSendCutShortByTheProcessDyingEndsFailed() {
        hub().also {
            NetworkStore(context, FakeConnector.ID, File(root, "networks/${FakeConnector.ID}")).use { store ->
                store.putSend(SendResult().apply { localId = "lost"; chatId = CHAT; state = NetworkStore.QUEUED; timeMs = 1 })
            }
        }.close()
        hubs.clear()
        val again = hub()
        val result = sendResult(again, "lost")
        assertEquals(SendResult.FAILED, result?.state)
        assertEquals("interrupted", result?.error)
    }

    @Test
    fun aWakeConnectsAndTheNetworkSleepsAfter() {
        val hub = hub()
        assertEquals(AccountState.SLEEPING, hub.accountStates().single().state)
        hub.wake(FakeConnector.ID, 200)
        waitFor("connected") { hub.accountStates().single().state == AccountState.CONNECTED }
        waitFor("asleep") { fake.calls.contains("disconnect") && hub.accountStates().single().state == AccountState.SLEEPING }
        assertEquals("10000000001", hub.accountStates().single().displayName)
        // The phone stays awake for as long as the window and letting go take, or both would wait for the screen.
        assertTrue(awake.single() >= 200)
    }

    @Test
    fun aNetworkNobodyLoggedInToKeepsNothingAwake() {
        hub(paired = false).wake(null, 200)
        assertTrue(awake.isEmpty())
    }

    @Test
    fun aWakeWhileTheNetworkLetsGoConnectsItAgain() {
        val hub = hub(threads = 4)
        val letGo = CountDownLatch(1)
        fake.letGo = letGo
        hub.wake(FakeConnector.ID, 100)
        waitFor("letting go") { "disconnect" in fake.calls }
        hub.wake(FakeConnector.ID, 10_000)
        Thread.sleep(100)
        // Not beside the disconnect, which would take the new connection down with the old one.
        assertEquals(listOf("connect", "disconnect"), fake.calls.toList())
        letGo.countDown()
        waitFor("connected again") { fake.calls.toList() == listOf("connect", "disconnect", "disconnected", "connect") }
        waitFor("connected") { hub.accountStates().single().state == AccountState.CONNECTED }
    }

    @Test
    fun theCatchUpWaitsForASlowConnectionAndLetsGo() {
        var clock = 1_000_000L
        val hub = hub { clock }
        fake.slow = true
        val from = clock
        var newsAt = 0L
        CatchUp.run(hub, { clock }, { false }) { ms ->
            clock += ms
            if (clock - from == 30_000L) fake.connected()
            if (clock - from == 40_000L) {
                newsAt = clock
                fake.sink.message(message("a", 1_000))
            }
        }
        assertEquals(CatchUp.QUIET_MS, clock - newsAt)
        waitFor("asleep") { "disconnected" in fake.calls && hub.accountStates().single().state == AccountState.SLEEPING }
    }

    @Test
    fun theCatchUpEndsByItselfWithoutAConnection() {
        var clock = 1_000_000L
        val hub = hub { clock }
        fake.slow = true
        val from = clock
        CatchUp.run(hub, { clock }, { false }) { clock += it }
        assertEquals(CatchUp.MAX_MS, clock - from)
        waitFor("asleep") { "disconnected" in fake.calls }
    }

    @Test
    fun aGroupStaysAGroupWhenAMessageTouchesIt() {
        val hub = hub()
        fake.sink.chat(GoEvents.chat(FakeConnector.ID, JSONObject("""{"id":"$CHAT","name":"Synthetic Group","group":true,"lastMs":1,"unread":0}"""), endToEnd = false))
        fake.sink.chat(GoEvents.chat(FakeConnector.ID, JSONObject("""{"id":"$CHAT","lastMs":2,"unread":-1}"""), endToEnd = false))
        val chat = hub.chats(FakeConnector.ID, 0, 10).single()
        assertEquals(Chat.TYPE_GROUP, chat.type)
        assertEquals("Synthetic Group", chat.name)
    }

    @Test
    fun markReadClearsUnreadAndTellsTheNetwork() {
        val hub = hub()
        fake.sink.message(message("a", 1_000))
        hub.markRead(FakeConnector.ID, CHAT, "a")
        assertEquals(0, hub.chats(FakeConnector.ID, 0, 10).single().unread)
        waitFor("receipt") { fake.calls.contains("markRead a") }
    }

    private fun reaction(emoji: String, timeMs: Long, who: String = CHAT) = Reaction().apply { senderId = who; this.emoji = emoji; this.timeMs = timeMs }

    private fun shown(hub: Hub, id: String) = hub.message(FakeConnector.ID, CHAT, id)?.reactions.orEmpty().map { it.emoji to it.fromMe }

    @Test
    fun reactionsShowOnTheirMessageAndTellMessages() {
        val hub = hub()
        // One can come before its message: it waits, and no event names a message that isn't there.
        fake.sink.reaction(CHAT, "a", reaction("👍", 5))
        assertTrue(hub.events(0, 100).none { it.type == Event.TYPE_REACTION })
        fake.sink.message(message("a", 1_000))
        assertEquals(listOf("👍" to false), shown(hub, "a"))
        hub.ack(hub.events(0, 100).last().seq)

        // A new one replaces the person's old one; the same again, or an older one from history, changes nothing.
        fake.sink.reaction(CHAT, "a", reaction("❤️", 10))
        fake.sink.reaction(CHAT, "a", reaction("❤️", 11))
        fake.sink.message(message("a", 1_000, history = true).apply { reactions = arrayOf(reaction("👍", 5)) })
        assertEquals(listOf("❤️"), hub.events(0, 100).single { it.type == Event.TYPE_REACTION }.message?.reactions?.map { it.emoji })
        fake.sink.reaction(CHAT, "a", reaction("", 12))
        assertTrue(shown(hub, "a").isEmpty())
    }

    @Test
    fun reactingGivesReplacesAndTakesBack() {
        val hub = hub()
        fake.sink.message(message("a", 1_000))
        hub.react(FakeConnector.ID, CHAT, "a", null)   // nothing to take back
        hub.react(FakeConnector.ID, CHAT, "a", "👍")
        assertEquals(listOf("👍" to true), shown(hub, "a"))
        hub.react(FakeConnector.ID, CHAT, "a", "❤️")
        hub.react(FakeConnector.ID, CHAT, "a", null)
        assertTrue(shown(hub, "a").isEmpty())
        assertEquals(listOf("react a 👍", "react a ❤️", "unreact a ❤️"), fake.calls.filter { "react" in it })

        // One the network refuses is said so, and isn't kept.
        fake.failSend = true
        assertThrows(IllegalStateException::class.java) { hub.react(FakeConnector.ID, CHAT, "a", "👍") }
        assertTrue(shown(hub, "a").isEmpty())
    }

    @Test
    fun editsAndDeletesReachTheirMessageAndTellMessages() {
        val hub = hub()
        fun now(id: String) = hub.message(FakeConnector.ID, CHAT, id)!!
        fun listed() = hub.chats(FakeConnector.ID, 0, 10).single()
        fake.sink.message(message("a", 1_000))
        fake.sink.change(CHAT, "a", Change("better", 1_100, CHAT))
        fake.sink.change(CHAT, "a", Change("an older one", 1_050, CHAT))
        assertEquals("better" to 1_100L, now("a").run { text to editedMs })
        assertEquals("better", listed().preview)
        assertEquals("a", hub.events(0, 100).single { it.type == Event.TYPE_CHANGED }.message?.id)

        // The other side can't touch what the person wrote.
        fake.sink.message(message("mine", 2_000, fromMe = true))
        fake.sink.change(CHAT, "mine", Change(null, 2_100, CHAT))
        fake.sink.change(CHAT, "mine", Change("forged", 2_100, CHAT))
        assertEquals("synthetic mine", now("mine").text)

        // An album goes whole, with its files.
        val file = File(root, "album.jpg").apply { writeText("synthetic") }
        for (id in listOf("p", "p|1")) fake.sink.message(message(id, 3_000).apply { kind = Message.KIND_IMAGE; text = null; mediaState = Message.MEDIA_PENDING })
        fake.sink.media(CHAT, "p|1", file)
        assertEquals(Message.KIND_IMAGE, listed().lastKind)
        fake.sink.reaction(CHAT, "p", reaction("👍", 3_100))
        fake.sink.change(CHAT, "p", Change(null, 3_200, CHAT))
        assertEquals(listOf(true, true), listOf("p", "p|1").map { now(it).deleted })
        assertNull(now("p").reactions)
        assertFalse(file.exists())
        assertTrue(listed().lastDeleted)
        assertNull(listed().preview)

        // Both can come before their message.
        fake.sink.change(CHAT, "late", Change("later", 4_100, CHAT))
        fake.sink.change(CHAT, "gone", Change(null, 4_100, CHAT))
        fake.sink.message(message("late", 4_000))
        fake.sink.message(message("gone", 4_001))
        assertEquals("later", now("late").text)
        assertTrue(now("gone").run { deleted && text == null })

        hub.edit(FakeConnector.ID, CHAT, "mine", "mine, better")
        assertEquals("mine, better", now("mine").text)
        assertThrows(IllegalArgumentException::class.java) { hub.edit(FakeConnector.ID, CHAT, "a", "x") }
        fake.failSend = true
        assertThrows(IllegalStateException::class.java) { hub.delete(FakeConnector.ID, CHAT, "mine") }
        assertFalse(now("mine").deleted)
        fake.failSend = false
        hub.delete(FakeConnector.ID, CHAT, "mine")
        assertTrue(now("mine").deleted)
    }

    @Test
    fun aChatSaysHowFarItsMessagesWereReadAndWhoWrites() {
        val hub = hub()
        val pushed = CopyOnWriteArrayList<Event>()
        for (i in 1..3) fake.sink.message(message("m$i", i * 1_000L, fromMe = true))
        // Signal's receipts don't say which chat they're about.
        fake.sink.seen(null, CHAT, "Synthetic Friend", listOf("m1", "m2", "elsewhere"), 0)
        fake.sink.seen(CHAT, CHAT, null, listOf("m1"), 0)
        hub.chats(FakeConnector.ID, 0, 10).single().run {
            assertEquals(2_000, seenMs)
            assertEquals(listOf("Synthetic Friend"), seenBy?.toList())
        }
        fake.sink.seen(CHAT, "10000000003@s.whatsapp.net", "Second Friend", emptyList(), 3_500)
        assertEquals(listOf("Second Friend"), hub.chats(FakeConnector.ID, 0, 10).single().seenBy?.toList())

        hub.setListener(object : IBridgeListener.Stub() {
            override fun onEvents(events: Array<out Event>) { pushed += events }
        })
        fake.sink.typing(Typing().apply { chatId = CHAT; senderId = CHAT; typing = true })
        waitFor("typing") { pushed.any { it.type == Event.TYPE_TYPING && it.seq == 0L && it.typing?.typing == true } }
        assertEquals("nothing of it is kept", 0, hub.events(0, 100).count { it.type == Event.TYPE_TYPING })
    }

    @Test
    fun aReplyCarriesTheMessageItAnswers() {
        val hub = hub()
        fake.sink.message(message("a", 1_000))
        hub.send(SendRequest().apply { network = FakeConnector.ID; chatId = CHAT; localId = "local-1"; text = "hi"; kind = Message.KIND_TEXT; replyToId = "a" })
        waitFor("sent") { fake.sent.isNotEmpty() }
        assertEquals("synthetic a", fake.sent.single().first.replyTo?.text)
    }

    @Test
    fun logoutWipesTheNetwork() {
        val hub = hub()
        fake.sink.chat(Chat().apply { id = CHAT; name = "Synthetic Friend"; type = Chat.TYPE_DIRECT; unread = -1 })
        fake.sink.message(message("a", 1_000))
        hub.logout(FakeConnector.ID)
        assertTrue(hub.chats(FakeConnector.ID, 0, 10).isEmpty())
        assertFalse(fake.isLoggedIn)
        assertEquals(AccountState.LOGGED_OUT, hub.accountStates().single().state)
        assertTrue(hub.events(0, 100).none { it.type == Event.TYPE_MESSAGE })
    }

    @Test
    fun aNetworkOnStandbyConnectsOnlyWhenAsked() {
        val hub = hub()
        // Connected once just now, so the daily connection isn't due.
        hub.wake(FakeConnector.ID, 200)
        waitFor("connected") { hub.accountStates().single().state == AccountState.CONNECTED }
        hub.setStandby(FakeConnector.ID, true)
        waitFor("asleep") { hub.accountStates().single().state == AccountState.SLEEPING }
        fake.calls.clear()
        hub.setListener(object : IBridgeListener.Stub() {
            override fun onEvents(events: Array<out Event>?) = Unit
        })
        hub.wake(FakeConnector.ID, 200)
        hub.wake(null, 200)
        Thread.sleep(300)
        assertFalse(fake.calls.contains("connect"))
        hub.connect(FakeConnector.ID)
        waitFor("connected when asked") { fake.calls.contains("connect") }
        hub.setStandby(FakeConnector.ID, false)
        assertEquals(emptySet<String>(), hub.standby.value)
    }

    @Test
    fun aNetworkOnStandbyStillConnectsOnceADay() {
        var clock = Hub.KEEPALIVE_MS + 1_000_000L
        val hub = hub(now = { clock })
        hub.setStandby(FakeConnector.ID, true)
        // Never connected: the daily connection is due at once.
        hub.wake(null, 200)
        waitFor("first connection") { fake.calls.contains("connect") }
        waitFor("connected") { hub.accountStates().single().state == AccountState.CONNECTED }
        fake.calls.clear()
        clock += 60_000
        hub.wake(null, 200)
        Thread.sleep(300)
        assertFalse(fake.calls.contains("connect"))
        clock += Hub.KEEPALIVE_MS
        hub.wake(null, 200)
        waitFor("next day's connection") { fake.calls.contains("connect") }
    }

    @Test
    fun standbySurvivesARestartAndLogoutClearsIt() {
        hub().apply { setStandby(FakeConnector.ID, true) }.close()
        hubs.clear()
        val again = hub()
        assertEquals(setOf(FakeConnector.ID), again.standby.value)
        again.logout(FakeConnector.ID)
        assertEquals(emptySet<String>(), again.standby.value)
    }

    @Test
    fun whatTheServerHasSurvivesARestartAndIsReplacedWhole() {
        hub().apply { setServer(mapOf(FakeConnector.ID to false, "unheard-of" to true)) }.close()
        hubs.clear()
        val again = hub()
        assertEquals(mapOf(FakeConnector.ID to false), again.server.value)
        again.setServer(emptyMap())
        assertEquals(emptyMap<String, Boolean>(), again.server.value)
    }

    companion object {
        const val CHAT = "10000000002@s.whatsapp.net"
    }

    @Test
    fun aGroupsPeopleAreAskedOfTheNetworkAndPicturesDontWakeIt() {
        val hub = hub()
        fake.sink.chat(Chat().apply { id = CHAT; name = "Synthetic Group"; type = Chat.TYPE_GROUP; unread = -1 })
        fake.people = GoEvents.people("""[{"id":"1","phone":"10000000001","admin":true,"me":true},{"id":"2","name":"Synthetic Friend"}]""")
        assertNull(hub.openPicture(FakeConnector.ID, CHAT))
        fake.picture = File(fake.dir, "face.jpg").apply { writeText("synthetic") }
        assertEquals("synthetic", ParcelFileDescriptor.AutoCloseInputStream(hub.openPicture(FakeConnector.ID, CHAT)).use { String(it.readBytes()) })
        assertFalse("connect" in fake.calls)

        val (me, friend) = hub.people(FakeConnector.ID, CHAT)
        assertEquals(listOf("1", null, "10000000001", true, true), listOf(me.id, me.name, me.phone, me.admin, me.me))
        assertEquals(listOf("2", "Synthetic Friend", null, false, false), listOf(friend.id, friend.name, friend.phone, friend.admin, friend.me))
        assertTrue("connect" in fake.calls)
        fake.failSend = true
        assertThrows(IllegalStateException::class.java) { hub.people(FakeConnector.ID, CHAT) }
        assertThrows(IllegalArgumentException::class.java) { hub.people(FakeConnector.ID, "nobody") }
    }

    /** Android passes at most 1 MB between apps in one answer, and a page can hold many links. */
    @Test
    fun aPageOfLinksFitsInOneAnswer() {
        val hub = hub()
        repeat(12) { i -> fake.sink.message(message("l$i", 100L + i).apply { link = LinkPreview().apply { url = "https://example.invalid/$i"; title = "Page $i"; image = ByteArray(60_000) } }) }
        waitFor("the links") { hub.history(FakeConnector.ID, CHAT, 0, null, 50).messages.size == 12 }
        val links = hub.history(FakeConnector.ID, CHAT, 0, null, 50).messages.map { it.link!! }
        assertEquals(6, links.takeWhile { it.image != null }.size)
        assertTrue(links.drop(6).all { it.image == null && it.title.isNotEmpty() })
    }
}
