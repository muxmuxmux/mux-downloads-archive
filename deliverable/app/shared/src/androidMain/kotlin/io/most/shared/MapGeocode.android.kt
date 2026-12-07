package io.most.shared

import android.content.Context
import android.location.Address
import android.location.Geocoder
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import java.util.Locale
import kotlin.coroutines.resume

/**
 * Exact addresses through Android's built-in Geocoder (graph.md "Exact addresses"): Google's
 * geocoding through Google Play services on a Play phone. Only the address text is passed; no
 * other service is ever asked, and nothing is logged.
 */
class AndroidAddressGeocoder(private val context: Context) : AddressGeocoder {
    override suspend fun geocode(address: String): GeocodeOutcome {
        if (!Geocoder.isPresent()) return GeocodeOutcome.Failed
        val g = Geocoder(context, Locale.getDefault())
        val found: List<Address>? = withTimeoutOrNull(10_000) {
            if (Build.VERSION.SDK_INT >= 33) {
                suspendCancellableCoroutine { cont ->
                    runCatching {
                        g.getFromLocationName(address, 1, object : Geocoder.GeocodeListener {
                            override fun onGeocode(addresses: MutableList<Address>) { if (cont.isActive) cont.resume(addresses) }
                            override fun onError(errorMessage: String?) { if (cont.isActive) cont.resume(null) }
                        })
                    }.onFailure { if (cont.isActive) cont.resume(null) }
                }
            } else {
                withContext(Dispatchers.IO) {
                    @Suppress("DEPRECATION")
                    runCatching { g.getFromLocationName(address, 1) }.getOrElse { null }
                }
            }
        }
        if (found == null) return GeocodeOutcome.Failed
        val a = found.firstOrNull { it.hasLatitude() && it.hasLongitude() } ?: return GeocodeOutcome.NotFound
        return GeocodeOutcome.Found(a.latitude, a.longitude)
    }
}

/** Whether the phone is on an unmetered network (Wi-Fi), as the lookups require. */
fun unmeteredNetwork(context: Context): Boolean {
    val cm = context.getSystemService(ConnectivityManager::class.java) ?: return false
    val caps = cm.getNetworkCapabilities(cm.activeNetwork) ?: return false
    return caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED) && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
}
