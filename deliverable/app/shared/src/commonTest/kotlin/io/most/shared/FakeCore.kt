package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.long
import kotlinx.serialization.json.put

/** An in-memory core that answers the item-text, preference, media and send requests. */
class FakeCore : CoreClient {
    val texts = mutableMapOf<Pair<Long, String>, ItemText>()
    val prefs = mutableMapOf<Long, MutableMap<String, String>>()
    val media = mutableMapOf<String, String>()
    val sent = mutableListOf<Pair<Long, String>>()
    /** Conversations an explicit read receipt went to; [receiptErrors] fail with their message. */
    val receipts = mutableListOf<Long>()
    val receiptErrors = mutableMapOf<Long, String>()
    var conversationItems = mutableMapOf<Long, List<Item>>()
    private var nextItem = 1000L

    override val events: SharedFlow<JsonObject> = MutableSharedFlow()

    private fun JsonObject.str(k: String) = (this[k] as? JsonPrimitive)?.content ?: ""
    private fun JsonObject.num(k: String) = (this[k] as? JsonPrimitive)?.long ?: 0L

    override suspend fun call(method: String, params: JsonObject): JsonElement = when (method) {
        "item.texts" -> {
            val ids = (params["item_ids"] as JsonArray).map { (it as JsonPrimitive).long }.toSet()
            JsonArray(texts.values.filter { it.itemId in ids }.map { MostJson.encodeToJsonElement(it) })
        }
        "item.text.put" -> {
            val t = ItemText(params.num("item_id"), params.str("kind"), params.str("lang"), params.str("source_lang"),
                params.str("text"), params.str("engine"))
            texts[t.itemId to t.kind] = t
            JsonNull
        }
        "item.text.delete" -> { texts.remove(params.num("item_id") to params.str("kind")); JsonNull }
        "prefs.get" -> JsonObject((prefs[params.num("conversation_id")] ?: emptyMap()).mapValues { JsonPrimitive(it.value) })
        "prefs.set" -> {
            val m = prefs.getOrPut(params.num("conversation_id")) { mutableMapOf() }
            val v = params.str("value")
            if (v.isEmpty()) m.remove(params.str("key")) else m[params.str("key")] = v
            JsonNull
        }
        "media.path" -> media[params.str("uri")]?.let { buildJsonObject { put("path", it) } } ?: throw CoreError("media is not stored on this device")
        "channel.items" -> JsonArray((conversationItems[params.num("conversation_id")] ?: emptyList()).map { MostJson.encodeToJsonElement(it) })
        "channel.send" -> {
            val conv = params.num("conversation_id")
            sent += conv to params.str("text")
            MostJson.encodeToJsonElement(Item(id = nextItem++, conversationId = conv, fromMe = true, summary = params.str("text")))
        }
        "channel.send_receipt" -> {
            val conv = params.num("conversation_id")
            receiptErrors[conv]?.let { throw CoreError(it) }
            receipts += conv
            JsonNull
        }
        else -> throw CoreError("unknown method $method")
    }
}
