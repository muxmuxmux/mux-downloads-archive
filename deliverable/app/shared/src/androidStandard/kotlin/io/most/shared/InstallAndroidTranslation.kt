package io.most.shared

import android.content.Context
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.launch

fun installAndroidTranslation(context: Context) {
    val mlkit = MlKitTranslationEngine()
    val gemini = GeminiNanoEngine { mlkit.languages }
    GeminiNano.engine = gemini
    LanguageTools.translation = RoutedTranslationEngine(gemini, mlkit, OpusMtEngine(context))
    LanguageTools.geminiStatus = { gemini.refresh(); gemini.statusText }
    MainScope().launch { gemini.refresh() }
}
