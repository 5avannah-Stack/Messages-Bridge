package cz.teous.messages.bridge.core

import org.junit.Assert.assertNull
import org.json.JSONObject
import android.database.sqlite.SQLiteDatabase
import android.app.Application
import org.robolectric.RuntimeEnvironment
import cz.teous.messages.bridge.contract.Chat
import cz.teous.messages.bridge.contract.Message
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class NetworkStoreTest {
    private val context = RuntimeEnvironment.getApplication()
    private val dir = File(context.cacheDir, "store-${System.nanoTime()}").apply { mkdirs() }
    private val store = NetworkStore(context, "fake", dir)

    @After
    fun tearDown() {
        store.close()
        dir.deleteRecursively()
    }

    private fun put(id: String, timeMs: Long) = store.putMessage(Message().apply {
        chatId = "c"
        this.id = id
        this.timeMs = timeMs
        kind = Message.KIND_TEXT
        text = id
    })

    @Test
    fun historyPagesNewestFirstWithTies() {
        put("a", 1)
        put("b", 2)
        put("c", 2)
        put("d", 3)
        val first = store.history("c", 0, null, 2)
        assertEquals(listOf("d", "c"), first.messages.map { it.id })
        assertTrue(first.hasMore)
        val last = first.messages.last()
        val second = store.history("c", last.timeMs, last.id, 2)
        assertEquals(listOf("b", "a"), second.messages.map { it.id })
        assertFalse(second.hasMore)
    }

    /** A store from before contract 7 keeps what it has, and learns how to fetch a photo when history brings it again. */
    @Test
    fun anOlderStoreIsBroughtUpToDate() {
        SQLiteDatabase.openOrCreateDatabase(File(dir, "bridge.db"), null).use { old ->
            old.execSQL(
                """CREATE TABLE chat (
                    id TEXT PRIMARY KEY, name TEXT, type INTEGER NOT NULL, phone TEXT, handle TEXT,
                    last_ms INTEGER NOT NULL DEFAULT 0, unread INTEGER NOT NULL DEFAULT 0, preview TEXT,
                    e2ee INTEGER NOT NULL DEFAULT 0)""",
            )
            old.execSQL(
                """CREATE TABLE message (
                    chat_id TEXT NOT NULL, id TEXT NOT NULL, sender_id TEXT, sender_name TEXT, sender_phone TEXT,
                    from_me INTEGER NOT NULL, time_ms INTEGER NOT NULL, kind INTEGER NOT NULL, text TEXT, mime TEXT,
                    file_name TEXT, size INTEGER NOT NULL DEFAULT 0, duration_s INTEGER NOT NULL DEFAULT 0,
                    media_state INTEGER NOT NULL DEFAULT 0, media_path TEXT, history INTEGER NOT NULL DEFAULT 0,
                    reply_to TEXT, local_id TEXT, PRIMARY KEY (chat_id, id))""",
            )
            old.execSQL(
                """CREATE TABLE reaction (
                    chat_id TEXT NOT NULL, message_id TEXT NOT NULL, who TEXT NOT NULL, name TEXT,
                    emoji TEXT NOT NULL, time_ms INTEGER NOT NULL, PRIMARY KEY (chat_id, message_id, who))""",
            )
            old.execSQL("INSERT INTO chat (id, type) VALUES ('c', ${Chat.TYPE_DIRECT})")
            old.execSQL("INSERT INTO message (chat_id, id, from_me, time_ms, kind) VALUES ('c', 'p', 0, 1, ${Message.KIND_IMAGE})")
            old.version = 2
        }
        val photo = store.message("c", "p")!!
        assertEquals(Message.MEDIA_NONE, photo.mediaState)
        assertFalse(store.putMessage(photo.apply { mime = "image/jpeg" }, "where"))
        assertEquals(Message.MEDIA_AWAY, store.message("c", "p")!!.mediaState)
        assertEquals("where", store.source("c", "p"))
        store.putChat(Chat().apply { id = "c"; unread = -1; serverId = "synthetic" })
        store.putChat(Chat().apply { id = "c"; unread = -1 })
        assertEquals("synthetic", store.chat("c")!!.serverId)
        assertEquals(listOf("p"), store.change("c", "p", Change(null, 2, null)))
    }

    @Test
    fun chatMergeKeepsWhatAnUpdateLeavesOut() {
        store.putChat(Chat().apply { id = "c"; name = "Synthetic Group"; type = Chat.TYPE_GROUP; unread = 3; lastTimeMs = 10 })
        store.putChat(Chat().apply { id = "c"; unread = -1; lastTimeMs = 5 })
        val chat = store.chat("c")!!
        assertEquals("Synthetic Group", chat.name)
        assertEquals(Chat.TYPE_GROUP, chat.type)
        assertEquals(3, chat.unread)
        assertEquals(10, chat.lastTimeMs)
    }

    @Test
    fun aMessageMovesItsChatOn() {
        put("a", 100)
        val chat = store.chat("c")!!
        assertEquals(100, chat.lastTimeMs)
        assertEquals("a", chat.preview)
        assertEquals(1, chat.unread)
        assertFalse(put("a", 100))
    }

    /** As the networks write it; an edit leaves the card behind, since it was for the text before. */
    @Test
    fun aLinksCardStaysWithItsText() {
        val told = JSONObject("""{"id":"l","chat":"c","timestamp":5,"kind":"text","text":"see https://example.invalid/a","link":{"url":"https://example.invalid/a","title":"A page","image":"AQID"}}""")
        store.putMessage(GoEvents.message("test", told))
        val link = store.message("c", "l")!!.link!!
        assertEquals(listOf("https://example.invalid/a", "A page", null, 3), listOf(link.url, link.title, link.text, link.image?.size))
        store.change("c", "l", Change("never mind", 9, null))
        assertNull(store.message("c", "l")!!.link)
    }
}
