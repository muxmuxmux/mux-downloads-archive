package io.most.shared

import android.content.Context

fun installAndroidTranslation(context: Context) {
    LanguageTools.translation = OpusMtEngine(context)
}
