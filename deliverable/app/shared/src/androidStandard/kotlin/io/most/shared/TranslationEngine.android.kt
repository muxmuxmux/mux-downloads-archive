package io.most.shared

import com.google.android.gms.tasks.Task
import com.google.mlkit.common.model.DownloadConditions
import com.google.mlkit.common.model.RemoteModelManager
import com.google.mlkit.nl.languageid.LanguageIdentification
import com.google.mlkit.nl.translate.TranslateLanguage
import com.google.mlkit.nl.translate.TranslateRemoteModel
import com.google.mlkit.nl.translate.Translation
import com.google.mlkit.nl.translate.Translator
import com.google.mlkit.nl.translate.TranslatorOptions
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

private suspend fun <T> Task<T>.await(): T = suspendCancellableCoroutine { cont ->
    addOnSuccessListener { cont.resume(it) }
    addOnFailureListener { cont.resumeWithException(it) }
    addOnCanceledListener { cont.cancel() }
}

/**
 * ML Kit on-device translation and language identification (apps.md "On-device language tools").
 * Text is processed on the device; models are downloaded only through [download], on the user's tap.
 */
class MlKitTranslationEngine : TranslationEngine {
    private val identifier by lazy { LanguageIdentification.getClient() }
    private val models by lazy { RemoteModelManager.getInstance() }
    private val translators = HashMap<Pair<String, String>, Translator>()

    override val available = true

    override val languages: List<String> = TranslateLanguage.getAllLanguages().toList()

    override suspend fun identify(text: String): String? {
        val tag = identifier.identifyLanguage(text).await()
        if (tag == "und") return null
        // Language ID answers BCP-47 tags ("sk", "mn", "zh-Latn"); translation takes the language.
        return TranslateLanguage.fromLanguageTag(tag) ?: tag.substringBefore('-')
    }

    override suspend fun installedModels(): Set<String> =
        models.getDownloadedModels(TranslateRemoteModel::class.java).await().map { it.language }.toSet()

    override suspend fun download(langs: List<String>) {
        val any = DownloadConditions.Builder().build()
        for (l in langs) models.download(TranslateRemoteModel.Builder(l).build(), any).await()
    }

    override suspend fun delete(lang: String) {
        synchronized(translators) {
            translators.keys.filter { it.first == lang || it.second == lang }.forEach { translators.remove(it)?.close() }
        }
        models.deleteDownloadedModel(TranslateRemoteModel.Builder(lang).build()).await()
    }

    override suspend fun translate(text: String, from: String, to: String): String {
        val t = synchronized(translators) {
            translators.getOrPut(from to to) {
                Translation.getClient(TranslatorOptions.Builder().setSourceLanguage(from).setTargetLanguage(to).build())
            }
        }
        return t.translate(text).await()
    }
}
