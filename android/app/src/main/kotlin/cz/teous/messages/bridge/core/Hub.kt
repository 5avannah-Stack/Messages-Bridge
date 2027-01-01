package cz.teous.messages.bridge.core

import android.content.Context
import android.os.ParcelFileDescriptor
import android.os.RemoteException
import android.util.Log
import cz.teous.messages.bridge.contract.AccountState
import cz.teous.messages.bridge.contract.Chat
import cz.teous.messages.bridge.contract.Event
import cz.teous.messages.bridge.contract.HistoryPage
import cz.teous.messages.bridge.contract.IBridgeListener
import cz.teous.messages.bridge.contract.LoginStep
import cz.teous.messages.bridge.contract.Message
import cz.teous.messages.bridge.contract.NetworkInfo
import cz.teous.messages.bridge.contract.Person
import cz.teous.messages.bridge.contract.Reaction
import cz.teous.messages.bridge.contract.SendRequest
import cz.teous.messages.bridge.contract.SendResult
import cz.teous.messages.bridge.contract.Typing
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.asExecutor
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import java.io.File
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.ExecutionException
import java.util.concurrent.Executor
import java.util.concurrent.FutureTask
import java.util.concurrent.ScheduledExecutorService
import java.util.concurrent.TimeUnit

/**
 * The bridge's core, the same for every network: it owns each network's store and connector, turns what connectors
 * report into stored events, pushes them to Messages or wakes it, and decides when a network stays connected
 * (docs/OVERVIEW.md, Staying connected). IBridge's calls land here after the caller check.
 *
 * It never logs message text, numbers or names.
 */
class Hub(
    private val context: Context,
    private val root: File,
    factories: Map<String, ConnectorFactory>,
    /** Network calls: sends, connects, read receipts. */
    private val work: Executor,
    /** Holds running out, and batching pushes. */
    private val timer: ScheduledExecutorService,
    /** Tells Messages events wait, when no listener is set. */
    private val wakeMessages: () -> Unit,
    /** Keeps the phone from suspending for this long, as many at once as it likes. */
    private val stayAwake: (Long) -> Unit = {},
    private val now: () -> Long = System::currentTimeMillis,
) {
    private inner class Slot(val id: String, val factory: ConnectorFactory) {
        val dir get() = File(root, "networks/$id")
        lateinit var store: NetworkStore
        lateinit var connector: Connector
        @Volatile var state: AccountState = AccountState()
        @Volatile var holdUntil = 0L
        @Volatile var loginId: String? = null
        @Volatile var wantDisconnect = false
        /** What is being fetched, by chat and message. */
        val fetching = ConcurrentHashMap<String, Any>()
        /** The catch-up wants it (CatchUp). */
        @Volatile var catchingUp = false
        /**
         * Connecting and letting go, one at a time and in order: a wake can come while the network still lets go, and a
         * connect beside that would go down with the old connection, with nothing to bring it up again.
         */
        @OptIn(ExperimentalCoroutinesApi::class)
        val link: Executor = work.asCoroutineDispatcher().limitedParallelism(1).asExecutor()
        /** On standby for Messages' server bridge (setStandby). Kept in the network's folder, so logout clears it. */
        @Volatile var standby = false
        /** When the network last connected, for standby's daily connection. */
        @Volatile var lastUpMs = 0L

        fun open() {
            dir.mkdirs()
            store = NetworkStore(context, id, dir)
            connector = factory.create(dir, Sink(this))
            state = account(id, if (connector.isLoggedIn) AccountState.SLEEPING else AccountState.LOGGED_OUT)
            standby = File(dir, STANDBY_FILE).exists()
            lastUpMs = File(dir, LAST_UP_FILE).takeIf { it.exists() }?.readText()?.trim()?.toLongOrNull() ?: 0L
        }
    }

    private val slots: Map<String, Slot> = factories.mapValues { (id, f) -> Slot(id, f).apply { open() } }
    private val log = EventLog(context, File(root, "events.db"))
    private val lock = Any()
    @Volatile private var listener: IBridgeListener? = null
    private val outgoing = ArrayList<Event>()
    private var flushScheduled = false
    private var lastWakeMs = 0L
    private var wakeScheduled = false
    private var lastPushed = 0L
    private var ackCheckScheduled = false
    @Volatile private var lastActivityMs = 0L

    private val _accounts = MutableStateFlow(slots.values.map { it.state })
    /** For the status page. */
    val accounts: StateFlow<List<AccountState>> = _accounts
    private val _standby = MutableStateFlow(standing())
    /** The networks on standby, for the status page: a network can go on it and off it with its state unchanged. */
    val standby: StateFlow<Set<String>> = _standby

    private val serverFile = File(root, "server")
    private val _server = MutableStateFlow(readServer())
    /** The networks on the person's own server, each with whether it delivers them, as Messages last said. */
    val server: StateFlow<Map<String, Boolean>> = _server

    init {
        // A send the process died in the middle of never finished; say so instead of leaving Messages waiting.
        for (slot in slots.values) for (q in slot.store.queuedSends()) {
            finishSend(slot, q.localId, q.chatId, null, "interrupted")
        }
    }

    /** Takes Messages' word on the person's server ([server]), for as long as it says nothing else. */
    fun setServer(networks: Map<String, Boolean>) {
        val known = networks.filterKeys { it in slots }
        if (known == _server.value) return
        serverFile.writeText(known.entries.joinToString("\n") { "${it.key} ${it.value}" })
        _server.value = known
    }

    private fun readServer(): Map<String, Boolean> =
        if (!serverFile.exists()) emptyMap()
        else serverFile.readLines().map { it.split(' ') }.filter { it.size == 2 && it[0] in slots }.associate { it[0] to it[1].toBoolean() }

    private fun standing() = slots.values.filter { it.standby }.mapTo(LinkedHashSet<String>()) { it.id }

    val networkIds: Set<String> get() = slots.keys
    fun networks(): List<NetworkInfo> = slots.values.map { it.connector.info }
    fun accountStates(): List<AccountState> = slots.values.map { it.state }
    fun wakePackages(): Map<String, Set<String>> = slots.mapValues { it.value.connector.wakePackages }
    val lastActivity: Long get() = lastActivityMs

    private fun slot(network: String) = slots[network] ?: throw IllegalArgumentException("unknown network $network")

    // Login

    fun startLogin(network: String, flowId: String): LoginStep {
        val slot = slot(network)
        check(!slot.connector.isLoggedIn) { "already logged in" }
        require(slot.connector.info.loginFlows.any { it.id == flowId }) { "unknown login flow $flowId" }
        slot.loginId?.let { slot.connector.cancelLogin(it) }
        val loginId = UUID.randomUUID().toString()
        slot.loginId = loginId
        return slot.connector.startLogin(flowId, loginId)
    }

    fun submitLogin(loginId: String, stepId: String, values: Map<String, String>): LoginStep {
        val slot = slots.values.firstOrNull { it.loginId == loginId } ?: throw IllegalStateException("no such login")
        return slot.connector.submitLogin(loginId, stepId, values).also { onLoginStep(slot, it) }
    }

    fun cancelLogin(loginId: String) {
        val slot = slots.values.firstOrNull { it.loginId == loginId } ?: return
        slot.loginId = null
        slot.connector.cancelLogin(loginId)
    }

    private fun onLoginStep(slot: Slot, step: LoginStep) {
        if (step.type == LoginStep.TYPE_COMPLETE || step.type == LoginStep.TYPE_FAILED) {
            slot.loginId = null
            // History sync arrives in the minutes after pairing.
            if (step.type == LoginStep.TYPE_COMPLETE) hold(slot, HOLD_AFTER_LOGIN_MS)
        }
    }

    fun logout(network: String) {
        val slot = slot(network)
        try {
            if (slot.connector.isLoggedIn) slot.connector.logout()
        } finally {
            slot.connector.close()
            slot.store.close()
            slot.dir.deleteRecursively()
            log.dropNetwork(network)
            slot.open()
            _standby.value = standing()
            setState(slot, account(network, AccountState.LOGGED_OUT))
        }
    }

    // Connecting

    /**
     * Keeps [network], or every network when null, connected for [ms] from now: a notification or catch-up wake. A
     * network on standby skips it unless it hasn't been connected for [KEEPALIVE_MS], which keeps a linked device from
     * being unlinked and shows an ended session before Messages needs it.
     */
    fun wake(network: String?, ms: Long) {
        val targets = if (network == null) slots.values else listOf(slot(network))
        targets.filter(::due).forEach { hold(it, ms) }
    }

    private fun due(slot: Slot) = !slot.standby || now() - slot.lastUpMs >= KEEPALIVE_MS

    /** Connects every network for the catch-up, until [endCatchUp]. False when there is none to connect. */
    fun startCatchUp(): Boolean {
        val targets = slots.values.filter { due(it) && canConnect(it) }
        targets.forEach {
            it.catchingUp = true
            reconcile(it)
        }
        return targets.isNotEmpty()
    }

    /** Whether a network the catch-up waits for hasn't come up yet. */
    val comingUp: Boolean
        get() = slots.values.any { it.catchingUp && (it.state.state == AccountState.CONNECTING || it.state.state == AccountState.TRANSIENT_DISCONNECT) }

    fun endCatchUp() {
        // Letting go outlasts the catch-up's own job, which keeps the phone awake until now.
        stayAwake(LET_GO_MS)
        slots.values.filter { it.catchingUp }.forEach {
            it.catchingUp = false
            reconcile(it)
        }
    }

    private fun canConnect(slot: Slot) = slot.connector.isLoggedIn && slot.state.state != AccountState.BAD_CREDENTIALS

    /**
     * Puts [network] on standby or takes it off (docs/CONTRACT.md, Standby). Messages does this for its person's server
     * bridges: while the server's bridge works, this one stays quiet, and it connects when Messages asks.
     */
    fun setStandby(network: String, standby: Boolean) {
        val slot = slot(network)
        if (slot.standby == standby) return
        slot.standby = standby
        val file = File(slot.dir, STANDBY_FILE)
        if (standby) file.writeText("1") else file.delete()
        _standby.value = standing()
        reconcile(slot)
    }

    fun connect(network: String) = hold(slot(network), HOLD_CONNECT_MS)

    /**
     * Keeps [slot] connected for [ms], and the phone awake with it. Suspended, the phone would hear nothing, and the
     * window would end only once somebody turned the screen on: the socket is dead by then, but still counts as
     * connected, so the next notification would wait on it for nothing.
     */
    private fun hold(slot: Slot, ms: Long) {
        slot.holdUntil = maxOf(slot.holdUntil, now() + ms)
        if (canConnect(slot)) stayAwake(ms + LET_GO_MS)
        reconcile(slot)
        timer.schedule({ reconcile(slot) }, ms + 50, TimeUnit.MILLISECONDS)
    }

    /** Connects or lets go, by what wants the network now. A login in progress runs its own connection. */
    private fun reconcile(slot: Slot) {
        if (slot.loginId != null || !slot.connector.isLoggedIn) return
        val wanted = (listener != null && !slot.standby) || slot.catchingUp || now() < slot.holdUntil
        val s = slot.state.state
        val up = s == AccountState.CONNECTED || s == AccountState.CONNECTING || s == AccountState.TRANSIENT_DISCONNECT
        when {
            wanted && !up && s != AccountState.BAD_CREDENTIALS -> {
                slot.wantDisconnect = false
                setState(slot, account(slot.id, AccountState.CONNECTING, slot.state))
                slot.link.execute {
                    try {
                        slot.connector.connect()
                    } catch (e: Exception) {
                        Log.w(TAG, "${slot.id}: connect failed (${e.javaClass.simpleName})")
                        setState(slot, account(slot.id, AccountState.TRANSIENT_DISCONNECT, slot.state, e.message))
                    }
                }
            }
            !wanted && up -> {
                slot.wantDisconnect = true
                slot.link.execute { slot.connector.disconnect() }
                setState(slot, account(slot.id, AccountState.SLEEPING, slot.state))
            }
        }
    }

    private fun setState(slot: Slot, state: AccountState) {
        slot.state = state
        if (state.state == AccountState.CONNECTED) {
            slot.lastUpMs = now()
            runCatching { File(slot.dir, LAST_UP_FILE).writeText(slot.lastUpMs.toString()) }
        }
        _accounts.value = slots.values.map { it.state }
        emit(Event.TYPE_ACCOUNT, slot.id, now())
    }

    // Reading

    fun chats(network: String, offset: Int, limit: Int): List<Chat> = slot(network).store.chats(offset.coerceAtLeast(0), limit.coerceIn(1, MAX_PAGE))

    fun history(network: String, chatId: String, beforeMs: Long, beforeId: String?, limit: Int): HistoryPage =
        slot(network).store.history(chatId, beforeMs, beforeId, limit.coerceIn(1, MAX_PAGE)).apply { fit(messages.asList()) }

    /** Takes the links' pictures off the last of [messages] once they'd make the answer larger than Android passes between apps, 1 MB. */
    private fun fit(messages: List<Message>) {
        var left = MAX_PICTURES
        for (link in messages.mapNotNull { it.link }) {
            left -= link.image?.size ?: 0
            if (left < 0) link.image = null
        }
    }

    fun message(network: String, chatId: String, messageId: String): Message? = slot(network).store.message(chatId, messageId)

    fun openMedia(network: String, chatId: String, messageId: String): ParcelFileDescriptor {
        val slot = slot(network)
        val file = slot.store.mediaFile(chatId, messageId) ?: fetch(slot, chatId, messageId)
        return ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
    }

    /** Fetches media that came without its file, on the caller's thread, so sends don't wait for it. */
    private fun fetch(slot: Slot, chatId: String, messageId: String): File {
        val source = slot.store.source(chatId, messageId) ?: throw IllegalStateException("media not ready")
        val message = slot.store.message(chatId, messageId) ?: throw IllegalArgumentException("unknown message")
        check(slot.connector.isLoggedIn) { "not logged in" }
        hold(slot, HOLD_CONNECT_MS)
        // The connect the hold started comes first there.
        FutureTask {}.also(slot.link::execute).get()
        // Two asking for the same photo get the same fetch.
        val lock = slot.fetching.computeIfAbsent("$chatId\n$messageId") { Any() }
        try {
            return synchronized(lock) {
                slot.store.mediaFile(chatId, messageId) ?: slot.connector.fetchMedia(message, source).also {
                    slot.store.setMedia(chatId, messageId, it)
                    emit(Event.TYPE_MEDIA, slot.id, now(), chatId, messageId)
                }
            }
        } catch (e: Exception) {
            Log.w(TAG, "${slot.id}: media failed (${e.javaClass.simpleName})")
            if (e is MediaGone) {
                slot.store.setMedia(chatId, messageId, null)
                emit(Event.TYPE_MEDIA, slot.id, now(), chatId, messageId)
            }
            throw IllegalStateException(e.message ?: e.javaClass.simpleName)
        } finally {
            slot.fetching.remove("$chatId\n$messageId")
        }
    }

    /** Asks the network on the caller's thread, as [fetch] does. */
    fun people(network: String, chatId: String): List<Person> {
        val slot = slot(network)
        check(slot.connector.isLoggedIn) { "not logged in" }
        require(slot.store.chat(chatId)?.type == Chat.TYPE_GROUP) { "not a group" }
        hold(slot, HOLD_CONNECT_MS)
        // The connect the hold started comes first there.
        FutureTask {}.also(slot.link::execute).get()
        return told(slot, "people") { slot.connector.people(chatId) }
    }

    fun openPicture(network: String, id: String): ParcelFileDescriptor? {
        val slot = slot(network)
        check(slot.connector.isLoggedIn) { "not logged in" }
        return told(slot, "picture") { slot.connector.picture(id)?.let { ParcelFileDescriptor.open(it, ParcelFileDescriptor.MODE_READ_ONLY) } }
    }

    private fun <T> told(slot: Slot, what: String, ask: () -> T): T = try {
        ask()
    } catch (e: Exception) {
        Log.w(TAG, "${slot.id}: $what failed (${e.javaClass.simpleName})")
        throw IllegalStateException(e.message ?: e.javaClass.simpleName)
    }

    // Writing

    fun send(request: SendRequest): String {
        val slot = slot(request.network)
        check(slot.connector.isLoggedIn) { "not logged in" }
        require(request.chatId.isNotEmpty()) { "no chat" }
        val media = request.media
        if (media != null && slot.connector.info.capabilities and NetworkInfo.CAP_MEDIA == 0) {
            throw UnsupportedOperationException("${request.network} sends no media")
        }
        val localId = request.localId?.takeIf { it.isNotEmpty() } ?: UUID.randomUUID().toString()
        require(slot.store.send(localId) == null) { "localId already used" }
        // The copy happens before send() returns, so Messages may close its end (docs/CONTRACT.md, Sending).
        val file = media?.let { pfd ->
            val out = File(slot.store.outboxDir, localId.filter { it.isLetterOrDigit() || it == '-' })
            ParcelFileDescriptor.AutoCloseInputStream(pfd).use { input -> out.outputStream().use { input.copyTo(it) } }
            val max = slot.connector.info.maxMediaBytes
            if (max > 0 && out.length() > max) {
                out.delete()
                throw IllegalArgumentException("media larger than $max bytes")
            }
            out
        }
        slot.store.putSend(SendResult().apply {
            this.localId = localId
            chatId = request.chatId
            state = NetworkStore.QUEUED
            timeMs = now()
        })
        val out = Outgoing(localId, request.text, request.kind, file, request.mime, request.fileName, request.durationS, request.replyToId, request.replyToId?.let { slot.store.message(request.chatId, it) })
        hold(slot, HOLD_CONNECT_MS)
        work.execute {
            try {
                val id = slot.connector.send(request.chatId, out)
                finishSend(slot, localId, request.chatId, id, null)
            } catch (e: Exception) {
                Log.w(TAG, "${slot.id}: send failed (${e.javaClass.simpleName})")
                finishSend(slot, localId, request.chatId, null, e.message ?: e.javaClass.simpleName)
            } finally {
                file?.delete()
            }
        }
        return localId
    }

    private fun finishSend(slot: Slot, localId: String, chatId: String, messageId: String?, error: String?) {
        slot.store.putSend(SendResult().apply {
            this.localId = localId
            this.chatId = chatId
            state = if (messageId != null) SendResult.SENT else SendResult.FAILED
            this.messageId = messageId
            this.error = error
            timeMs = now()
        })
        emit(Event.TYPE_SEND, slot.id, now(), chatId, localId)
    }

    /** Waits for the network, so Messages knows whether the reaction it already shows is there. */
    fun react(network: String, chatId: String, messageId: String, emoji: String?) {
        val slot = slot(network)
        check(slot.connector.isLoggedIn) { "not logged in" }
        if (slot.connector.info.capabilities and NetworkInfo.CAP_REACTIONS == 0) throw UnsupportedOperationException("$network has no reactions")
        val message = slot.store.message(chatId, messageId) ?: throw IllegalArgumentException("unknown message")
        val given = emoji.orEmpty()
        // Taking one back names it, as Signal and Instagram want.
        val named = given.ifEmpty { message.reactions?.firstOrNull { it.fromMe }?.emoji ?: return }
        ask(slot, "reaction") { slot.connector.react(chatId, message, named, remove = given.isEmpty()) }
        reacted(slot, chatId, messageId, Reaction().apply { fromMe = true; this.emoji = given; timeMs = now() })
    }

    /** Waits for the network, which says what changed through its own event before this returns. */
    fun edit(network: String, chatId: String, messageId: String, text: String) {
        require(text.isNotEmpty()) { "no text" }
        val (slot, message) = own(network, chatId, messageId, NetworkInfo.CAP_EDIT)
        // An edited caption would have to carry its photo again.
        if (message.kind != Message.KIND_TEXT) throw UnsupportedOperationException("only a text can be edited")
        ask(slot, "edit") { slot.connector.edit(chatId, message, text) }
    }

    /** As [edit]. */
    fun delete(network: String, chatId: String, messageId: String) {
        val (slot, message) = own(network, chatId, messageId, NetworkInfo.CAP_DELETE)
        ask(slot, "delete") { slot.connector.delete(chatId, message) }
    }

    private fun own(network: String, chatId: String, messageId: String, capability: Int): Pair<Slot, Message> {
        val slot = slot(network)
        check(slot.connector.isLoggedIn) { "not logged in" }
        if (slot.connector.info.capabilities and capability == 0) throw UnsupportedOperationException("$network can't do this")
        val message = slot.store.message(chatId, messageId)
        require(message != null && message.fromMe && !message.deleted) { "not a message of the person's" }
        return slot to message
    }

    /** Runs [block] on the network's thread, after what was sent before it, and waits for it. */
    private fun ask(slot: Slot, what: String, block: () -> Unit) {
        hold(slot, HOLD_CONNECT_MS)
        val task = FutureTask(block)
        work.execute(task)
        try {
            task.get()
        } catch (e: ExecutionException) {
            val cause = e.cause ?: e
            Log.w(TAG, "${slot.id}: $what failed (${cause.javaClass.simpleName})")
            throw IllegalStateException(cause.message ?: cause.javaClass.simpleName)
        }
    }

    private fun reacted(slot: Slot, chatId: String, messageId: String, reaction: Reaction) {
        if (slot.store.putReaction(chatId, messageId, reaction)) emit(Event.TYPE_REACTION, slot.id, now(), chatId, messageId)
    }

    fun markRead(network: String, chatId: String, messageId: String) {
        val slot = slot(network)
        val message = slot.store.message(chatId, messageId) ?: throw IllegalArgumentException("unknown message")
        slot.store.markRead(chatId)
        emit(Event.TYPE_CHAT, network, now(), chatId)
        if (slot.connector.isLoggedIn) {
            hold(slot, HOLD_CONNECT_MS)
            work.execute {
                try {
                    slot.connector.markRead(chatId, message)
                } catch (e: Exception) {
                    Log.w(TAG, "$network: read receipt failed (${e.javaClass.simpleName})")
                }
            }
        }
    }

    // Events

    fun setListener(l: IBridgeListener?) {
        synchronized(lock) {
            listener?.asBinder()?.let { runCatching { it.unlinkToDeath(death, 0) } }
            listener = l
            l?.asBinder()?.linkToDeath(death, 0)
        }
        slots.values.forEach { reconcile(it) }
    }

    private val death = android.os.IBinder.DeathRecipient { listenerDied() }

    /** Messages died with its listener set. What it hadn't acked waits, so it's woken for that. */
    private fun listenerDied() {
        setListener(null)
        queue(null)
    }

    fun events(afterSeq: Long, limit: Int): List<Event> = log.after(afterSeq, limit.coerceIn(1, MAX_PAGE)).mapNotNull(::materialize).also { all -> fit(all.mapNotNull { it.message }) }

    fun ack(seq: Long) = log.ack(seq)

    /** Turns a stored row into the event Messages reads, from the network's current data; gone data drops it. */
    private fun materialize(row: EventLog.Row): Event? {
        val slot = slots[row.network] ?: return null
        val event = Event().apply {
            seq = row.seq
            type = row.type
            network = row.network
            timeMs = row.timeMs
        }
        when (row.type) {
            Event.TYPE_ACCOUNT -> event.account = slot.state
            Event.TYPE_CHAT -> event.chat = row.chatId?.let(slot.store::chat) ?: return null
            Event.TYPE_MESSAGE, Event.TYPE_MEDIA, Event.TYPE_REACTION, Event.TYPE_CHANGED -> event.message = slot.store.message(row.chatId ?: return null, row.messageId ?: return null) ?: return null
            Event.TYPE_SEND -> event.send = slot.store.send(row.messageId ?: return null) ?: return null
            Event.TYPE_READ -> {
                event.chatId = row.chatId
                event.messageId = row.messageId
            }
            else -> return null
        }
        return event
    }

    /** Stores an event and queues it for the listener. Under the lock, so pushes keep seq order. */
    private fun emit(type: Int, network: String, timeMs: Long, chatId: String? = null, messageId: String? = null) {
        lastActivityMs = now()
        synchronized(lock) {
            val row = log.append(type, network, timeMs, chatId, messageId)
            queue(if (listener != null) materialize(row) else null)
        }
    }

    /** Login steps go only to a listener: they mean nothing later, so they get seq 0 and aren't stored. */
    private fun emitLogin(network: String, step: LoginStep) {
        lastActivityMs = now()
        if (listener == null) return
        queue(Event().apply {
            type = Event.TYPE_LOGIN
            this.network = network
            timeMs = now()
            login = step
        })
    }

    /** As a login step, this means nothing later. */
    private fun emitTyping(network: String, typing: Typing) {
        if (listener == null) return
        queue(Event().apply {
            type = Event.TYPE_TYPING
            this.network = network
            timeMs = now()
            this.typing = typing
        })
    }

    /** Batches pushes, so a history sync of thousands of messages makes a few binder calls, not thousands. */
    private fun queue(event: Event?) {
        synchronized(lock) {
            if (event != null) outgoing.add(event)
            if (!flushScheduled) {
                flushScheduled = true
                timer.schedule(::flush, FLUSH_MS, TimeUnit.MILLISECONDS)
            }
        }
    }

    private fun flush() {
        val (l, batch) = synchronized(lock) {
            flushScheduled = false
            val batch = outgoing.toList()
            outgoing.clear()
            listener to batch
        }
        if (l == null) {
            if (log.pending() > 0) announce()
            return
        }
        try {
            batch.chunked(PUSH_BATCH).forEach { l.onEvents(it.toTypedArray()) }
        } catch (e: RemoteException) {
            listenerDied()
            return
        }
        batch.lastOrNull { it.seq > 0 }?.let { checkRead(it.seq) }
    }

    /**
     * Wakes Messages, at most once per [WAKE_GAP_MS]: it reads everything stored each time. A wake that falls in the gap
     * comes right after it, once, since connecting wakes Messages too and the message itself often follows within a
     * second.
     */
    private fun announce() {
        synchronized(lock) {
            val since = now() - lastWakeMs
            if (since in 0 until WAKE_GAP_MS) {
                if (wakeScheduled) return
                wakeScheduled = true
                timer.schedule({
                    synchronized(lock) {
                        wakeScheduled = false
                        lastWakeMs = now()
                    }
                    if (log.pending() > 0) wakeMessages()
                }, WAKE_GAP_MS - since, TimeUnit.MILLISECONDS)
                return
            }
            lastWakeMs = now()
        }
        wakeMessages()
    }

    /**
     * Wakes Messages when it hasn't acked what was pushed up to [seq] after [ACK_MS]. Android freezes an app in the
     * background, also with its listener set, and a push then waits unread, while a broadcast thaws it.
     */
    private fun checkRead(seq: Long) {
        synchronized(lock) {
            lastPushed = seq
            if (ackCheckScheduled) return
            ackCheckScheduled = true
        }
        timer.schedule({
            val pushed = synchronized(lock) {
                ackCheckScheduled = false
                lastPushed
            }
            if (log.after(0, 1).any { it.seq <= pushed }) announce()
        }, ACK_MS, TimeUnit.MILLISECONDS)
    }

    private inner class Sink(private val slot: Slot) : ConnectorSink {
        override fun state(state: AccountState) {
            // A disconnect the hub asked for is sleep, not a lost connection.
            val s = if (slot.wantDisconnect && state.state == AccountState.TRANSIENT_DISCONNECT) {
                account(slot.id, AccountState.SLEEPING, slot.state)
            } else {
                state.also { it.network = slot.id; if (it.sinceMs == 0L) it.sinceMs = now() }
            }
            setState(slot, s)
        }

        override fun chat(chat: Chat) {
            chat.network = slot.id
            slot.store.putChat(chat)
            emit(Event.TYPE_CHAT, slot.id, now(), chat.id)
        }

        override fun message(message: Message, source: String?) {
            message.network = slot.id
            val fresh = slot.store.putMessage(message, source)
            // A repeat from a later history sync can still bring reactions given since.
            val given = message.reactions.orEmpty().count { slot.store.putReaction(message.chatId, message.id, it) }
            when {
                fresh -> emit(Event.TYPE_MESSAGE, slot.id, now(), message.chatId, message.id)
                given > 0 -> emit(Event.TYPE_REACTION, slot.id, now(), message.chatId, message.id)
            }
        }

        override fun reaction(chatId: String, messageId: String, reaction: Reaction) {
            if (reaction.timeMs == 0L) reaction.timeMs = now()
            reacted(slot, chatId, messageId, reaction)
        }

        override fun change(chatId: String, messageId: String, change: Change) {
            val changed = slot.store.change(chatId, messageId, if (change.atMs == 0L) change.copy(atMs = now()) else change)
            changed.forEach { emit(Event.TYPE_CHANGED, slot.id, now(), chatId, it) }
            if (changed.isNotEmpty()) emit(Event.TYPE_CHAT, slot.id, now(), chatId)
        }

        override fun seen(chatId: String?, who: String, name: String?, ids: List<String>, upToMs: Long) {
            slot.store.seen(chatId, who, name, ids, upToMs).forEach { emit(Event.TYPE_CHAT, slot.id, now(), it) }
        }

        override fun typing(typing: Typing) = emitTyping(slot.id, typing)

        override fun media(chatId: String, messageId: String, file: File?) {
            // A live file that didn't come can still be fetched when it's opened.
            slot.store.setMedia(chatId, messageId, file, if (slot.store.source(chatId, messageId) != null) Message.MEDIA_AWAY else Message.MEDIA_FAILED)
            emit(Event.TYPE_MEDIA, slot.id, now(), chatId, messageId)
        }

        override fun readElsewhere(chatId: String, messageId: String) {
            slot.store.markRead(chatId)
            emit(Event.TYPE_READ, slot.id, now(), chatId, messageId)
        }

        override fun login(step: LoginStep) {
            step.network = slot.id
            onLoginStep(slot, step)
            emitLogin(slot.id, step)
        }
    }

    fun close() {
        slots.values.forEach {
            it.connector.close()
            it.store.close()
        }
        log.close()
    }

    companion object {
        private const val TAG = "Bridge"
        const val HOLD_CONNECT_MS = 60_000L
        const val HOLD_AFTER_LOGIN_MS = 5 * 60_000L
        private const val MAX_PAGE = 500
        private const val MAX_PICTURES = 400 * 1024
        private const val PUSH_BATCH = 50
        private const val FLUSH_MS = 30L
        private const val WAKE_GAP_MS = 2_000L
        /** How long Messages gets to ack a push. */
        const val ACK_MS = 5_000L
        /** What letting go of a connection takes, and handing Messages the last events. */
        private const val LET_GO_MS = 5_000L
        /** A network on standby still connects once this long after it last did. */
        const val KEEPALIVE_MS = 24 * 60 * 60_000L
        private const val STANDBY_FILE = "standby"
        private const val LAST_UP_FILE = "last-up"

        fun account(network: String, state: Int, from: AccountState? = null, error: String? = null) = AccountState().apply {
            this.network = network
            this.state = state
            accountId = from?.accountId
            displayName = from?.displayName
            this.error = error
            sinceMs = System.currentTimeMillis()
        }
    }
}
