package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals

// A jump to a search result, a quoted message or the unread divider finds its row by key (views.md
// "Network filter and search"), so rows that are not messages never shift it.
class RowKeysTest {
    private val ids = listOf(105L, 104L, 103L, 102L, 101L) // newest first, as the reversed timeline emits them

    /** A person timeline as PersonScreen emits it, with the optional extra rows below the messages. */
    private fun emit(keys: RowKeys, pending: Boolean, moments: Boolean, empty: Boolean = false) = keys.rows(null) {
        if (pending) item(key = "pending-sends") {}
        if (moments) item(key = "moments-now") {}
        items(ids.size, key = { personRowKey(ids[it]) }) {}
        if (empty) item {}
    }

    @Test
    fun rowsWithAContentTypeAreRecordedToo() {
        val keys = RowKeys()
        keys.rows(null) {
            item(key = "typing") {}
            for (id in ids) item(key = id, contentType = "message") {}
            items(2, key = { "more-$it" }, contentType = { "email" }) {}
        }
        // The quoted message and a search hit, as the chat finds them.
        assertEquals(3, keys.indexOf(103L))
        assertEquals(1, keys.indexOf(105L))
        assertEquals(7, keys.indexOf("more-1"))
    }

    @Test
    fun aSearchHitIsFoundByKeyWhateverSitsBelowIt() {
        val keys = RowKeys()
        emit(keys, pending = false, moments = false)
        assertEquals(2, keys.indexOf(personRowKey(103)))
        // Pending bubbles and moments add rows below the messages: the hit's row moves with them.
        emit(keys, pending = true, moments = true)
        assertEquals(4, keys.indexOf(personRowKey(103)))
        // Counting positions in the entries, as before, would land two rows off.
        assertNotEquals(ids.indexOf(103L), keys.indexOf(personRowKey(103)))
        assertEquals(-1, keys.indexOf(personRowKey(999)))
    }

    @Test
    fun theChannelViewFindsTheQuotedMessageAndTheDividerByKey() {
        val keys = RowKeys()
        keys.rows(null) {
            item(key = "typing") {}
            item(key = "pending-sends") {}
            for (id in ids) {
                item(key = id) {}
                if (id == 103L) item(key = "unread") {}
            }
        }
        assertEquals(4, keys.indexOf(103L))
        assertEquals(5, keys.indexOf("unread"))
        assertEquals(6, keys.indexOf(102L), "rows above the divider shift by it, and the key still finds them")
    }

    @Test
    fun rowsWithoutKeysStillTakeTheirPlace() {
        val keys = RowKeys()
        keys.rows(null) {
            item {} // a row the screen emits without a key
            items(ids.size, key = { personRowKey(ids[it]) }) {}
        }
        assertEquals(1, keys.indexOf(personRowKey(105)))
    }

    @Test
    fun eachEmissionReplacesTheKeysAndBumpsTheVersion() {
        val keys = RowKeys()
        val v0 = keys.version
        emit(keys, pending = true, moments = false)
        assertEquals(v0 + 1, keys.version)
        emit(keys, pending = false, moments = false)
        assertEquals(v0 + 2, keys.version)
        assertEquals(-1, keys.indexOf("pending-sends"))
        assertEquals(0, keys.indexOf(personRowKey(105)))
    }
}
