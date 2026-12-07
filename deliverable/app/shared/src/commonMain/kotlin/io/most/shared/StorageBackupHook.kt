package io.most.shared

/** Platform hosts own document picking and backup lifecycle. */
object StorageBackupHook {
    var schedule: (() -> Unit)? = null
    var importData: (() -> Unit)? = null
    var export: (() -> Unit)? = null
}
