package cz.teous.messages.bridge.core

import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper
import cz.teous.messages.bridge.contract.Chat
import cz.teous.messages.bridge.contract.HistoryPage
import cz.teous.messages.bridge.contract.Message
import cz.teous.messages.bridge.contract.Reaction
import cz.teous.messages.bridge.contract.SendResult
import java.io.File
import org.json.JSONObject

/**
 * One network's chats, history and sends, in `bridge.db` inside the network's folder, which also holds the
 * connector's own state and the media. Logging out deletes the whole folder.
 */
class NetworkStore(context: Context, val network: String, val dir: File) :
    SQLiteOpenHelper(context, File(dir, "bridge.db").path, null, 5) {

    val mediaDir = File(dir, "media").apply { mkdirs() }
    val outboxDir = File(dir, "outbox").apply { mkdirs() }

    override fun onConfigure(db: SQLiteDatabase) {
        db.enableWriteAheadLogging()
    }

    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL(
            """CREATE TABLE chat (
                id TEXT PRIMARY KEY, name TEXT, type INTEGER NOT NULL, phone TEXT, handle TEXT,
                last_ms INTEGER NOT NULL DEFAULT 0, unread INTEGER NOT NULL DEFAULT 0, preview TEXT,
                e2ee INTEGER NOT NULL DEFAULT 0, server_id TEXT)""",
        )
        db.execSQL(
            """CREATE TABLE message (
                chat_id TEXT NOT NULL, id TEXT NOT NULL, sender_id TEXT, sender_name TEXT, sender_phone TEXT,
                from_me INTEGER NOT NULL, time_ms INTEGER NOT NULL, kind INTEGER NOT NULL, text TEXT, mime TEXT,
                file_name TEXT, size INTEGER NOT NULL DEFAULT 0, duration_s INTEGER NOT NULL DEFAULT 0,
                media_state INTEGER NOT NULL DEFAULT 0, media_path TEXT, history INTEGER NOT NULL DEFAULT 0,
                reply_to TEXT, local_id TEXT, source TEXT, edited_ms INTEGER NOT NULL DEFAULT 0,
                deleted INTEGER NOT NULL DEFAULT 0, link TEXT, PRIMARY KEY (chat_id, id))""",
        )
        db.execSQL("CREATE INDEX message_time ON message (chat_id, time_ms, id)")
        db.execSQL(
            """CREATE TABLE send (
                local_id TEXT PRIMARY KEY, chat_id TEXT NOT NULL, state INTEGER NOT NULL, message_id TEXT,
                error TEXT, time_ms INTEGER NOT NULL)""",
        )
        createReactions(db)
        createChanges(db)
    }

    override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
        if (oldVersion < 2) createReactions(db)
        if (oldVersion < 3) {
            db.execSQL("ALTER TABLE message ADD COLUMN source TEXT")
            db.execSQL("ALTER TABLE chat ADD COLUMN server_id TEXT")
        }
        if (oldVersion < 4) {
            db.execSQL("ALTER TABLE message ADD COLUMN edited_ms INTEGER NOT NULL DEFAULT 0")
            db.execSQL("ALTER TABLE message ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0")
            createChanges(db)
        }
        if (oldVersion < 5) db.execSQL("ALTER TABLE message ADD COLUMN link TEXT")
    }

    /**
     * One row per person and message; `who` is empty for the person's own. One taken back stays as an empty emoji, so an
     * older copy from history can't bring it back.
     */
    private fun createReactions(db: SQLiteDatabase) = db.execSQL(
        """CREATE TABLE reaction (
            chat_id TEXT NOT NULL, message_id TEXT NOT NULL, who TEXT NOT NULL, name TEXT, emoji TEXT NOT NULL,
            time_ms INTEGER NOT NULL, PRIMARY KEY (chat_id, message_id, who))""",
    )

    /**
     * `change` keeps an edit or a delete (without text) that came before its message, as history can bring them. `seen` is
     * how far each of the others has read the person's messages.
     */
    private fun createChanges(db: SQLiteDatabase) {
        db.execSQL("CREATE TABLE change (chat_id TEXT NOT NULL, id TEXT NOT NULL, text TEXT, time_ms INTEGER NOT NULL, who TEXT, PRIMARY KEY (chat_id, id))")
        db.execSQL("CREATE TABLE seen (chat_id TEXT NOT NULL, who TEXT NOT NULL, name TEXT, up_to_ms INTEGER NOT NULL, PRIMARY KEY (chat_id, who))")
    }

    companion object {
        /** A send's state before SendResult's SENT or FAILED. */
        const val QUEUED = 0
    }

    /** Merges [chat] in: empty fields keep what's stored, a negative unread keeps the count. */
    fun putChat(chat: Chat) {
        val db = writableDatabase
        db.beginTransaction()
        try {
            val old = chat(chat.id)
            val v = ContentValues().apply {
                put("id", chat.id)
                put("name", chat.name?.ifEmpty { null } ?: old?.name)
                put("type", if (chat.type != 0) chat.type else old?.type ?: Chat.TYPE_DIRECT)
                put("phone", chat.phone?.ifEmpty { null } ?: old?.phone)
                put("handle", chat.handle?.ifEmpty { null } ?: old?.handle)
                put("last_ms", maxOf(chat.lastTimeMs, old?.lastTimeMs ?: 0))
                put("unread", if (chat.unread >= 0) chat.unread else old?.unread ?: 0)
                put("preview", chat.preview?.ifEmpty { null } ?: old?.preview)
                put("e2ee", if (chat.endToEnd || old?.endToEnd == true) 1 else 0)
                put("server_id", chat.serverId?.ifEmpty { null } ?: old?.serverId)
            }
            db.insertWithOnConflict("chat", null, v, SQLiteDatabase.CONFLICT_REPLACE)
            db.setTransactionSuccessful()
        } finally {
            db.endTransaction()
        }
    }

    fun chat(id: String): Chat? =
        readableDatabase.rawQuery("SELECT * FROM chat WHERE id = ?", arrayOf(id)).use { if (it.moveToFirst()) it.chat() else null }

    fun chats(offset: Int, limit: Int): List<Chat> =
        readableDatabase.rawQuery("SELECT * FROM chat ORDER BY last_ms DESC, id LIMIT ? OFFSET ?", arrayOf("$limit", "$offset"))
            .use { c -> buildList { while (c.moveToNext()) add(c.chat()) } }

    /**
     * Stores [m] unless it's already there, and moves its chat along: last activity, preview, and one more unread for
     * a live message from someone else. Returns false for a repeat, which can still say how to fetch media the store had no
     * [source] for.
     */
    fun putMessage(m: Message, source: String? = null): Boolean {
        val db = writableDatabase
        db.beginTransaction()
        try {
            waiting(m)?.let { c -> if (c.text != null) m.apply { text = c.text; editedMs = c.atMs; link = null } else m.strip() }
            val from = source.takeUnless { m.deleted }
            val v = ContentValues().apply {
                put("chat_id", m.chatId)
                put("id", m.id)
                put("sender_id", m.senderId)
                put("sender_name", m.senderName)
                put("sender_phone", m.senderPhone)
                put("from_me", if (m.fromMe) 1 else 0)
                put("time_ms", m.timeMs)
                put("kind", m.kind)
                put("text", m.text)
                put("mime", m.mime)
                put("file_name", m.fileName)
                put("size", m.size)
                put("duration_s", m.durationS)
                put("media_state", m.mediaState)
                put("history", if (m.history) 1 else 0)
                put("reply_to", m.replyToId)
                put("local_id", m.localId)
                put("source", from)
                put("edited_ms", m.editedMs)
                put("deleted", if (m.deleted) 1 else 0)
                put("link", m.link?.let(GoEvents::json))
            }
            if (db.insertWithOnConflict("message", null, v, SQLiteDatabase.CONFLICT_IGNORE) == -1L) {
                if (source != null) {
                    db.execSQL(
                        "UPDATE message SET source = ?, mime = ?, media_state = CASE WHEN media_path IS NULL THEN ? ELSE media_state END " +
                            "WHERE chat_id = ? AND id = ? AND source IS NULL AND deleted = 0",
                        arrayOf(source, m.mime, Message.MEDIA_AWAY, m.chatId, m.id),
                    )
                    db.setTransactionSuccessful()
                }
                return false
            }
            // No upsert: Android 10 ships SQLite 3.22, which predates ON CONFLICT DO UPDATE.
            db.execSQL("INSERT OR IGNORE INTO chat (id, type) VALUES (?, ?)", arrayOf(m.chatId, Chat.TYPE_DIRECT))
            db.execSQL(
                "UPDATE chat SET unread = unread + ?, preview = CASE WHEN ? >= last_ms THEN ? ELSE preview END, " +
                    "last_ms = MAX(last_ms, ?) WHERE id = ?",
                arrayOf(if (!m.fromMe && !m.history) 1 else 0, m.timeMs, m.text, m.timeMs, m.chatId),
            )
            db.setTransactionSuccessful()
            return true
        } finally {
            db.endTransaction()
        }
    }

    /** What a delete leaves of a message. */
    private fun Message.strip() {
        deleted = true
        kind = Message.KIND_TEXT
        text = null
        mime = null
        fileName = null
        size = 0
        durationS = 0
        mediaState = Message.MEDIA_NONE
        replyToId = null
        reactions = null
        link = null
        editedMs = 0
    }

    private fun group(chatId: String) =
        readableDatabase.rawQuery("SELECT type FROM chat WHERE id = ?", arrayOf(chatId)).use { it.moveToFirst() && it.getInt(0) == Chat.TYPE_GROUP }

    /** The change that came before [m], or before the album it is in, if whoever made it may. */
    private fun waiting(m: Message): Change? =
        readableDatabase.rawQuery(
            "SELECT text, time_ms, who FROM change WHERE chat_id = ? AND (id = ? OR (text IS NULL AND substr(?, 1, length(id) + 1) = id || '|')) ORDER BY text IS NULL DESC LIMIT 1",
            arrayOf(m.chatId, m.id, m.id),
        ).use { if (it.moveToFirst()) Change(it.getString(0), it.getLong(1), it.getString(2)) else null }?.takeIf { it.fits(m, group(m.chatId)) }

    /**
     * Applies [change] to message [id], and a delete to the rest of its album, or keeps it until the message comes. Returns
     * the messages it changed.
     */
    fun change(chatId: String, id: String, change: Change): List<String> {
        val db = writableDatabase
        val files = ArrayList<String>()
        val changed = ArrayList<String>()
        db.beginTransaction()
        try {
            val messages = (if (change.text != null) db.rawQuery("SELECT * FROM message WHERE chat_id = ? AND id = ?", arrayOf(chatId, id))
            else db.rawQuery("SELECT * FROM message WHERE chat_id = ? AND (id = ? OR substr(id, 1, length(?) + 1) = ? || '|')", arrayOf(chatId, id, id, id)))
                .use { c -> buildList { while (c.moveToNext()) add(c.message() to c.str("media_path")) } }
            if (messages.isEmpty()) await(db, chatId, id, change)
            val group = group(chatId)
            for ((m, path) in messages) {
                if (m.deleted || !change.fits(m, group) || (change.text != null && (m.editedMs >= change.atMs || m.text == change.text))) continue
                if (change.text != null) {
                    db.execSQL("UPDATE message SET text = ?, edited_ms = ?, link = NULL WHERE chat_id = ? AND id = ?", arrayOf(change.text, change.atMs, chatId, m.id))
                } else {
                    db.execSQL(
                        "UPDATE message SET deleted = 1, kind = ${Message.KIND_TEXT}, text = NULL, edited_ms = 0, mime = NULL, file_name = NULL, size = 0, duration_s = 0, " +
                            "media_state = ${Message.MEDIA_NONE}, media_path = NULL, reply_to = NULL, source = NULL, link = NULL WHERE chat_id = ? AND id = ?",
                        arrayOf(chatId, m.id),
                    )
                    db.execSQL("DELETE FROM reaction WHERE chat_id = ? AND message_id = ?", arrayOf(chatId, m.id))
                    path?.let(files::add)
                }
                // last_ms can also be the chat's own, later than any message, so the preview goes by the newest message.
                db.execSQL(
                    "UPDATE chat SET preview = ? WHERE id = ? AND NOT EXISTS (SELECT 1 FROM message WHERE chat_id = ? AND time_ms > ?)",
                    arrayOf(change.text, chatId, chatId, m.timeMs),
                )
                changed += m.id
            }
            db.setTransactionSuccessful()
        } finally {
            db.endTransaction()
        }
        files.forEach { File(it).delete() }
        return changed
    }

    /** Keeps [change] for a message that isn't here yet. A delete is final, and of two edits the newer one counts. */
    private fun await(db: SQLiteDatabase, chatId: String, id: String, change: Change) {
        val before = db.rawQuery("SELECT text, time_ms, who FROM change WHERE chat_id = ? AND id = ?", arrayOf(chatId, id))
            .use { if (it.moveToFirst()) Change(it.getString(0), it.getLong(1), it.getString(2)) else null }
        if (before != null && (before.text == null || (change.text != null && change.atMs < before.atMs))) return
        val v = ContentValues().apply {
            put("chat_id", chatId)
            put("id", id)
            put("text", change.text)
            put("time_ms", change.atMs)
            put("who", change.by)
        }
        db.insertWithOnConflict("change", null, v, SQLiteDatabase.CONFLICT_REPLACE)
    }

    /** Records how far [who] has read, as [ConnectorSink.seen] says it. Returns the chats where that is news. */
    fun seen(chatId: String?, who: String, name: String?, ids: List<String>, upToMs: Long): List<String> {
        val upTo = LinkedHashMap<String, Long>()
        if (chatId != null && upToMs > 0) upTo[chatId] = upToMs
        for (id in ids) {
            readableDatabase.rawQuery("SELECT chat_id, time_ms FROM message WHERE id = ? AND from_me = 1", arrayOf(id)).use {
                while (it.moveToNext()) {
                    val chat = it.getString(0)
                    if (chatId == null || chat == chatId) upTo[chat] = maxOf(upTo[chat] ?: 0, it.getLong(1))
                }
            }
        }
        val news = upTo.filter { (chat, at) ->
            at > readableDatabase.rawQuery("SELECT up_to_ms FROM seen WHERE chat_id = ? AND who = ?", arrayOf(chat, who)).use { if (it.moveToFirst()) it.getLong(0) else 0 }
        }
        news.forEach { (chat, at) -> writableDatabase.execSQL("INSERT OR REPLACE INTO seen (chat_id, who, name, up_to_ms) VALUES (?, ?, ?, ?)", arrayOf(chat, who, name, at)) }
        return news.keys.toList()
    }

    /**
     * Stores [r] in place of that person's reaction before it, unless that one is newer. The message may still be on its
     * way. Returns whether anything changed.
     */
    fun putReaction(chatId: String, messageId: String, r: Reaction): Boolean {
        val who = if (r.fromMe) "" else r.senderId ?: return false
        val db = writableDatabase
        db.beginTransaction()
        try {
            val before = db.rawQuery("SELECT emoji, time_ms FROM reaction WHERE chat_id = ? AND message_id = ? AND who = ?", arrayOf(chatId, messageId, who))
                .use { if (it.moveToFirst()) it.getString(0) to it.getLong(1) else null }
            if (before != null && before.second > r.timeMs) return false
            val v = ContentValues().apply {
                put("chat_id", chatId)
                put("message_id", messageId)
                put("who", who)
                put("name", r.senderName)
                put("emoji", r.emoji)
                put("time_ms", r.timeMs)
            }
            db.insertWithOnConflict("reaction", null, v, SQLiteDatabase.CONFLICT_REPLACE)
            db.setTransactionSuccessful()
            return before?.first.orEmpty() != r.emoji
        } finally {
            db.endTransaction()
        }
    }

    private fun reactions(chatId: String, messageId: String): Array<Reaction>? =
        readableDatabase.rawQuery("SELECT * FROM reaction WHERE chat_id = ? AND message_id = ? AND emoji <> '' ORDER BY time_ms, who", arrayOf(chatId, messageId))
            .use { c -> buildList { while (c.moveToNext()) add(c.reaction()) } }.ifEmpty { null }?.toTypedArray()

    fun message(chatId: String, id: String): Message? =
        readableDatabase.rawQuery("SELECT * FROM message WHERE chat_id = ? AND id = ?", arrayOf(chatId, id))
            .use { if (it.moveToFirst()) it.message() else null }

    /** Media's place once it's saved; null while it's pending or failed. */
    fun mediaFile(chatId: String, id: String): File? =
        readableDatabase.rawQuery("SELECT media_path FROM message WHERE chat_id = ? AND id = ? AND media_state = ?", arrayOf(chatId, id, "${Message.MEDIA_READY}"))
            .use { if (it.moveToFirst()) it.getString(0)?.let(::File) else null }?.takeIf(File::exists)

    /** What the network takes to fetch a message's media ([Connector.fetchMedia]). */
    fun source(chatId: String, id: String): String? =
        readableDatabase.rawQuery("SELECT source FROM message WHERE chat_id = ? AND id = ?", arrayOf(chatId, id))
            .use { if (it.moveToFirst()) it.getString(0) else null }

    /** Media saved at [file], or with null [state]: not here, to be fetched or never to be had. */
    fun setMedia(chatId: String, id: String, file: File?, state: Int = Message.MEDIA_FAILED) {
        val v = ContentValues().apply {
            put("media_state", if (file != null) Message.MEDIA_READY else state)
            put("media_path", file?.path)
        }
        writableDatabase.update("message", v, "chat_id = ? AND id = ?", arrayOf(chatId, id))
    }

    /** Older than (beforeMs, beforeId), newest first; beforeMs 0 starts at the newest. */
    fun history(chatId: String, beforeMs: Long, beforeId: String?, limit: Int): HistoryPage {
        val rows = if (beforeMs == 0L) {
            readableDatabase.rawQuery(
                "SELECT * FROM message WHERE chat_id = ? ORDER BY time_ms DESC, id DESC LIMIT ?",
                arrayOf(chatId, "${limit + 1}"),
            )
        } else {
            readableDatabase.rawQuery(
                "SELECT * FROM message WHERE chat_id = ? AND (time_ms < ? OR (time_ms = ? AND id < ?)) " +
                    "ORDER BY time_ms DESC, id DESC LIMIT ?",
                arrayOf(chatId, "$beforeMs", "$beforeMs", beforeId ?: "", "${limit + 1}"),
            )
        }.use { c -> buildList { while (c.moveToNext()) add(c.message()) } }
        return HistoryPage().apply {
            messages = rows.take(limit).toTypedArray()
            hasMore = rows.size > limit
        }
    }

    fun markRead(chatId: String) {
        writableDatabase.execSQL("UPDATE chat SET unread = 0 WHERE id = ?", arrayOf(chatId))
    }

    fun putSend(r: SendResult) {
        val v = ContentValues().apply {
            put("local_id", r.localId)
            put("chat_id", r.chatId)
            put("state", r.state)
            put("message_id", r.messageId)
            put("error", r.error)
            put("time_ms", r.timeMs)
        }
        writableDatabase.insertWithOnConflict("send", null, v, SQLiteDatabase.CONFLICT_REPLACE)
    }

    fun send(localId: String): SendResult? =
        readableDatabase.rawQuery("SELECT * FROM send WHERE local_id = ?", arrayOf(localId)).use { if (it.moveToFirst()) it.sendResult() else null }

    /** Sends still queued, such as those a killed process left behind. */
    fun queuedSends(): List<SendResult> =
        readableDatabase.rawQuery("SELECT * FROM send WHERE state = $QUEUED", null).use { c -> buildList { while (c.moveToNext()) add(c.sendResult()) } }

    private fun Cursor.str(name: String): String? = getString(getColumnIndexOrThrow(name))
    /** A NOT NULL column. */
    private fun Cursor.req(name: String): String = getString(getColumnIndexOrThrow(name))
    private fun Cursor.int(name: String): Int = getInt(getColumnIndexOrThrow(name))
    private fun Cursor.long(name: String): Long = getLong(getColumnIndexOrThrow(name))

    private fun Cursor.chat() = Chat().also {
        it.network = network
        it.id = req("id")
        it.name = str("name")
        it.type = int("type")
        it.phone = str("phone")
        it.handle = str("handle")
        it.lastTimeMs = long("last_ms")
        it.unread = int("unread")
        it.preview = str("preview")
        it.endToEnd = int("e2ee") == 1
        it.serverId = str("server_id")
        readableDatabase.rawQuery("SELECT kind, from_me, deleted FROM message WHERE chat_id = ? ORDER BY time_ms DESC, id DESC LIMIT 1", arrayOf(it.id)).use { last ->
            if (last.moveToFirst()) {
                it.lastKind = last.getInt(0)
                it.lastFromMe = last.getInt(1) == 1
                it.lastDeleted = last.getInt(2) == 1
            }
        }
        it.seenMs = readableDatabase.rawQuery("SELECT MAX(up_to_ms) FROM seen WHERE chat_id = ?", arrayOf(it.id)).use { c -> if (c.moveToFirst()) c.getLong(0) else 0 }
        if (it.seenMs > 0) it.seenBy = seenBy(it.id, it.seenMs)
    }

    /** Who has read the newest of the person's messages that someone has read, by the name they have or last wrote under. */
    private fun seenBy(chatId: String, seenMs: Long): Array<String>? {
        val newest = readableDatabase.rawQuery("SELECT MAX(time_ms) FROM message WHERE chat_id = ? AND from_me = 1 AND time_ms <= CAST(? AS INTEGER)", arrayOf(chatId, "$seenMs"))
            .use { if (it.moveToFirst()) it.getLong(0) else 0 }
        return readableDatabase.rawQuery(
            "SELECT COALESCE(name, (SELECT sender_name FROM message WHERE chat_id = seen.chat_id AND sender_id = seen.who AND sender_name IS NOT NULL ORDER BY time_ms DESC LIMIT 1)) " +
                "FROM seen WHERE chat_id = ? AND up_to_ms >= CAST(? AS INTEGER) ORDER BY up_to_ms, who",
            arrayOf(chatId, "$newest"),
        ).use { c -> buildList { while (c.moveToNext()) c.getString(0)?.let(::add) } }.ifEmpty { null }?.toTypedArray()
    }

    private fun Cursor.message() = Message().also {
        it.network = network
        it.chatId = req("chat_id")
        it.id = req("id")
        it.senderId = str("sender_id")
        it.senderName = str("sender_name")
        it.senderPhone = str("sender_phone")
        it.fromMe = int("from_me") == 1
        it.timeMs = long("time_ms")
        it.kind = int("kind")
        it.text = str("text")
        it.mime = str("mime")
        it.fileName = str("file_name")
        it.size = long("size")
        it.durationS = int("duration_s")
        it.mediaState = int("media_state")
        it.history = int("history") == 1
        it.replyToId = str("reply_to")
        it.localId = str("local_id")
        it.reactions = reactions(it.chatId, it.id)
        it.editedMs = long("edited_ms")
        it.deleted = int("deleted") == 1
        it.link = str("link")?.let { json -> GoEvents.link(JSONObject(json)) }
    }

    private fun Cursor.reaction() = Reaction().also {
        it.senderId = req("who").ifEmpty { null }
        it.fromMe = it.senderId == null
        it.senderName = str("name")
        it.emoji = req("emoji")
        it.timeMs = long("time_ms")
    }

    private fun Cursor.sendResult() = SendResult().also {
        it.localId = req("local_id")
        it.chatId = req("chat_id")
        it.state = int("state")
        it.messageId = str("message_id")
        it.error = str("error")
        it.timeMs = long("time_ms")
    }
}
