package io.most.app

import android.app.Activity
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.lifecycleScope
import io.most.shared.ExchangeFolder
import io.most.shared.SettingsExchangeHook
import kotlinx.coroutines.launch

internal class SettingsExchangeActivity(private val activity: ComponentActivity) : DefaultLifecycleObserver {
    private val context get() = activity.applicationContext
    private val inbox = registerPicker(ExchangeFolder.Inbox)
    private val outbox = registerPicker(ExchangeFolder.Outbox)

    private fun registerPicker(direction: ExchangeFolder) =
        activity.registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
            val intent = result.data
            val tree = intent?.data
            if (result.resultCode == Activity.RESULT_OK && tree != null) {
                activity.lifecycleScope.launch { SettingsExchangeAndroid.select(context, direction, tree, intent.flags) }
            }
        }

    private val pick: (ExchangeFolder) -> Unit = { direction ->
        try {
            val launcher = if (direction == ExchangeFolder.Inbox) inbox else outbox
            launcher.launch(SettingsExchangeAndroid.picker(direction))
        } catch (_: Exception) {
            SettingsExchangeAndroid.pickerFailed(context)
        }
    }

    private val clear: (ExchangeFolder) -> Unit = { direction ->
        activity.lifecycleScope.launch { SettingsExchangeAndroid.clear(context, direction) }
    }

    private val sync: () -> Unit = {
        activity.lifecycleScope.launch { SettingsExchangeAndroid.sync(context) }
    }

    fun bind() {
        SettingsExchangeHook.pick = pick
        SettingsExchangeHook.clear = clear
        SettingsExchangeHook.sync = sync
        activity.lifecycle.addObserver(this)
        activity.lifecycleScope.launch { SettingsExchangeAndroid.restore(context) }
    }

    override fun onDestroy(owner: LifecycleOwner) {
        if (SettingsExchangeHook.pick === pick) SettingsExchangeHook.pick = null
        if (SettingsExchangeHook.clear === clear) SettingsExchangeHook.clear = null
        if (SettingsExchangeHook.sync === sync) SettingsExchangeHook.sync = null
    }
}
