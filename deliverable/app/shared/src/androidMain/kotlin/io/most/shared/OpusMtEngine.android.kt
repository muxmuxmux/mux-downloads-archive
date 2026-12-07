package io.most.shared

import ai.onnxruntime.OnnxTensor
import ai.onnxruntime.OrtEnvironment
import ai.onnxruntime.OrtSession
import android.content.Context
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.nio.FloatBuffer
import java.nio.LongBuffer
import java.security.MessageDigest
import java.text.Normalizer
import kotlin.coroutines.coroutineContext

actual fun normalizeNfkc(text: String): String = Normalizer.normalize(text, Normalizer.Form.NFKC)

/**
 * Downloads [url] to [dest] over https only, checking its size and SHA-256 before it is kept.
 * [onBytes] gets the bytes received so far.
 */
internal suspend fun downloadVerified(url: String, dest: File, size: Long, sha256: String, onBytes: (Long) -> Unit = {}) = withContext(Dispatchers.IO) {
    dest.parentFile?.mkdirs()
    val part = File(dest.path + ".part")
    try {
        var u = URL(url)
        var conn: HttpURLConnection
        var hops = 0
        while (true) {
            conn = u.openConnection() as HttpURLConnection
            conn.instanceFollowRedirects = false
            conn.connectTimeout = 20_000
            conn.readTimeout = 30_000
            val code = conn.responseCode
            if (code in 300..399 && hops++ < 5) {
                val next = URL(u, conn.getHeaderField("Location") ?: break)
                conn.disconnect()
                if (next.protocol != "https") throw IllegalStateException("Refusing a non-https download")
                u = next
                continue
            }
            if (code != 200) throw IllegalStateException("Download failed (HTTP $code)")
            break
        }
        val digest = MessageDigest.getInstance("SHA-256")
        var received = 0L
        conn.inputStream.use { input ->
            part.outputStream().use { out ->
                val buf = ByteArray(256 * 1024)
                while (true) {
                    coroutineContext.ensureActive()
                    val n = input.read(buf)
                    if (n < 0) break
                    out.write(buf, 0, n)
                    digest.update(buf, 0, n)
                    received += n
                    onBytes(received)
                }
            }
        }
        conn.disconnect()
        val hash = digest.digest().joinToString("") { "%02x".format(it) }
        if (received != size || hash != sha256) throw IllegalStateException("The downloaded model failed its integrity check")
        if (!part.renameTo(dest)) throw IllegalStateException("Could not store the model")
    } finally {
        part.delete()
    }
}

/** An OPUS-MT ONNX export (encoder plus decoder without cache) on ONNX Runtime. */
internal class OnnxSeq2Seq(encoder: File, decoder: File) : Seq2SeqRunner {
    private val env = OrtEnvironment.getEnvironment().also { it.setTelemetry(false) } // never phone home (safety.md)
    private val options = OrtSession.SessionOptions().apply {
        setIntraOpNumThreads(Runtime.getRuntime().availableProcessors().coerceIn(1, 4))
    }
    private val enc = env.createSession(encoder.absolutePath, options)
    private val dec = env.createSession(decoder.absolutePath, options)

    private class Encoded(val hidden: FloatArray, val n: Int, val dim: Int)

    private fun longs(values: LongArray) = OnnxTensor.createTensor(env, LongBuffer.wrap(values), longArrayOf(1, values.size.toLong()))

    override fun encode(ids: LongArray): Any {
        longs(ids).use { input ->
            longs(LongArray(ids.size) { 1 }).use { mask ->
                enc.run(mapOf("input_ids" to input, "attention_mask" to mask)).use { r ->
                    val t = r.get(0) as OnnxTensor
                    val shape = t.info.shape
                    val buf = t.floatBuffer
                    val out = FloatArray(buf.remaining())
                    buf.get(out)
                    return Encoded(out, shape[1].toInt(), shape[2].toInt())
                }
            }
        }
    }

    override fun nextLogits(encoded: Any, sourceLength: Int, prefix: LongArray): FloatArray {
        val e = encoded as Encoded
        OnnxTensor.createTensor(env, FloatBuffer.wrap(e.hidden), longArrayOf(1, e.n.toLong(), e.dim.toLong())).use { hidden ->
            longs(LongArray(e.n) { 1 }).use { mask ->
                longs(prefix).use { ids ->
                    dec.run(mapOf("input_ids" to ids, "encoder_hidden_states" to hidden, "encoder_attention_mask" to mask)).use { r ->
                        val t = r.get(0) as OnnxTensor
                        val vocab = t.info.shape[2].toInt()
                        val buf = t.floatBuffer
                        val out = FloatArray(vocab)
                        buf.position((prefix.size - 1) * vocab)
                        buf.get(out)
                        return out
                    }
                }
            }
        }
    }

    override fun close() {
        enc.close()
        dec.close()
        options.close()
    }
}

/**
 * OPUS-MT for Mongolian (apps.md "OPUS-MT"): one model per direction, downloaded on the user's tap
 * into the app's private files under opus/, verified file by file. One model is loaded at a time.
 */
class OpusMtEngine(context: Context) : TranslationEngine {
    private val root = File(context.applicationContext.filesDir, "opus")
    private val lock = Mutex()
    private var loadedId: String? = null
    private var loadedRunner: Seq2SeqRunner? = null
    private var loaded: MarianTranslator? = null

    override val available = true
    override val languages = listOf("en", "mn")
    override val name = "opus-mt"

    private fun dir(m: OpusModel) = File(root, m.id)
    private fun installed(m: OpusModel) = m.files.all { File(dir(m), it.path).length() == it.sizeBytes }

    override fun supports(from: String, to: String) = OpusModels.forPair(from, to) != null
    override suspend fun identify(text: String): String? = null
    override suspend fun installedModels(): Set<String> = OpusModels.all.filter { installed(it) }.map { it.id }.toSet()
    override suspend fun missingModels(from: String, to: String): List<String> =
        listOfNotNull(OpusModels.forPair(from, to)?.takeIf { !installed(it) }?.id)
    override fun modelInfo(id: String): TranslationModel = OpusModels.byId(id)?.info ?: super.modelInfo(id)
    override val offeredModels: List<TranslationModel> = OpusModels.all.map { it.info }

    override suspend fun download(langs: List<String>) {
        for (id in langs) {
            val m = OpusModels.byId(id) ?: continue
            for (f in m.files) {
                val dest = File(dir(m), f.path)
                if (dest.length() != f.sizeBytes) downloadVerified(m.url(f), dest, f.sizeBytes, f.sha256)
            }
        }
    }

    override suspend fun delete(lang: String) {
        val m = OpusModels.byId(lang) ?: return
        lock.withLock {
            if (loadedId == m.id) unload()
            dir(m).deleteRecursively()
        }
    }

    private fun unload() {
        loadedRunner?.close()
        loadedRunner = null
        loaded = null
        loadedId = null
    }

    override suspend fun translate(text: String, from: String, to: String): String = lock.withLock {
        val m = OpusModels.forPair(from, to) ?: throw IllegalStateException("OPUS-MT has no ${languageName(from)} → ${languageName(to)} model")
        if (!installed(m)) throw IllegalStateException("The ${m.info.label} is not downloaded")
        withContext(Dispatchers.Default) {
            if (loadedId != m.id) {
                unload()
                val d = dir(m)
                val runner = OnnxSeq2Seq(File(d, "onnx/encoder_model_quantized.onnx"), File(d, "onnx/decoder_model_quantized.onnx"))
                loadedRunner = runner
                loaded = MarianTranslator(runner, SentencePiece.load(File(d, "source.spm").readBytes()),
                    MarianTranslator.parseVocab(File(d, "vocab.json").readText()), m.targetToken)
                loadedId = m.id
            }
            loaded!!.translate(text)
        }
    }

    override suspend fun translateDetailed(text: String, from: String, to: String) = Translated(translate(text, from, to), name, lowQuality = true)
}
