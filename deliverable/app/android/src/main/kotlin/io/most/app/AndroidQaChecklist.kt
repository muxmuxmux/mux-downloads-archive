package io.most.app

import android.content.Context
import io.most.shared.QaChecklist
import java.io.IOException

internal fun loadQaChecklist(context: Context): QaChecklist {
    val preferences = context.getSharedPreferences("most", Context.MODE_PRIVATE)
    val manifest = try {
        context.assets.open("most-qa.json").bufferedReader().use { it.readText() }
    } catch (_: IOException) {
        null
    }
    val progressKey = "qa_checklist_progress"
    return QaChecklist(manifest, preferences.getString(progressKey, null)) {
        preferences.edit().putString(progressKey, it).apply()
    }
}
