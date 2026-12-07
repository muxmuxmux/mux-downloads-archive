package io.most.shared

import android.content.ContentUris
import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Environment
import android.provider.BaseColumns
import android.provider.MediaStore
import android.provider.MediaStore.MediaColumns
import android.util.Log
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/** Move only published media contributed by this installation. Retry unfinished work on startup. */
suspend fun migrateLegacyGalleryFolders(context: Context): Unit = withContext(Dispatchers.IO) {
    val prefs = context.getSharedPreferences("gallery_migrations", Context.MODE_PRIVATE)
    val completeKey = "mux_folder_v1"
    if (prefs.getBoolean(completeKey, false)) return@withContext

    val volume = MediaStore.VOLUME_EXTERNAL_PRIMARY
    val folders = listOf(
        MediaStore.Images.Media.getContentUri(volume) to Environment.DIRECTORY_PICTURES,
        MediaStore.Video.Media.getContentUri(volume) to Environment.DIRECTORY_MOVIES,
    )
    var moved = 0
    var failed = 0
    var denied = 0
    for ((collection, directory) in folders) {
        val resolver = context.contentResolver
        val selection = "${MediaColumns.OWNER_PACKAGE_NAME} = ? AND " +
            "${MediaColumns.RELATIVE_PATH} = ? AND ${MediaColumns.IS_PENDING} = 0"
        val args = arrayOf(context.packageName, "$directory/most/")
        val ids = try {
            resolver.query(collection, arrayOf(BaseColumns._ID), selection, args, null)?.use { rows ->
                buildList<Long> { while (rows.moveToNext()) add(rows.getLong(0)) }
            } ?: error("MediaStore query unavailable")
        } catch (_: SecurityException) {
            denied++
            continue
        } catch (_: RuntimeException) {
            failed++
            continue
        }

        val destination = ContentValues().apply { put(MediaColumns.RELATIVE_PATH, "$directory/Mux/") }
        for (id in ids) {
            val item: Uri = ContentUris.withAppendedId(collection, id)
            try {
                if (resolver.update(item, destination, selection, args) == 1) moved++ else failed++
            } catch (_: SecurityException) {
                denied++
            } catch (_: RuntimeException) {
                failed++
            }
        }
    }
    if (failed == 0 && denied == 0 && !prefs.edit().putBoolean(completeKey, true).commit()) failed++
    Log.i("most", "Gallery folder migration: moved=$moved failed=$failed denied=$denied")
}
