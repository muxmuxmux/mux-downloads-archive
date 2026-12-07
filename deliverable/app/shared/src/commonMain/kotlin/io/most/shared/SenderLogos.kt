package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Sender logos (sender-logos.md): the switches in Settings → Privacy & security, a person's logo options in
// Choose photo, and the verified mark.

/** The two global switches, both on by default (sender-logos.md "Settings"). */
@Serializable
data class LogoSettings(val bimi: Boolean = true, val favicon: Boolean = true)

/** One sender logo the picker offers: its domain, its picture and, for BIMI, whether it is a VMC. */
@Serializable
data class LogoOption(val domain: String = "", val avatar: String = "", val verified: Boolean = false, val status: String = "")

/** person.logos's answer. */
@Serializable
data class PersonLogoOptions(
    val settings: LogoSettings = LogoSettings(),
    val bimi: LogoOption? = null,
    val favicon: LogoOption? = null,
    val faviconStatus: String = "",
    val verified: Boolean = false,
)

/** The website-icon risk note, in Settings and in the picker. */
const val WEBSITE_ICON_RISK =
    "Any website can use another company's logo as its icon. Website icons are shown only for authenticated mail, " +
        "and never for a domain that imitates one you already write to."

/** Settings' line about when logos are looked up. */
const val LOGO_LOOKUPS_NOTE =
    "Sender logos require Gmail authentication. Website icons also accept DKIM aligned with the sender's domain, " +
        "and a recipient shows one only when their domain's mail is authenticated. Domains are checked at most once a day."

suspend fun Api.logoSettings(): LogoSettings = client.request("logos.settings")

suspend fun Api.setLogoSettings(bimi: Boolean? = null, favicon: Boolean? = null): LogoSettings =
    client.request("logos.set_settings", buildJsonObject {
        bimi?.let { put("bimi", it) }
        favicon?.let { put("favicon", it) }
    })

/** A person's sender-logo options; [fetch] looks the website icon up now (views.md "Choose photo"). */
suspend fun Api.personLogos(personId: Long, fetch: Boolean): PersonLogoOptions =
    client.request("person.logos", buildJsonObject { put("person_id", personId); put("fetch", fetch) })

/** The candidate key of a pinned sender logo or initials. */
fun logoKey(kind: String) = "logo:$kind"

/** The logo kind a candidate key pins ("bimi", "favicon", "initials"), or null for any other key. */
fun logoKind(key: String): String? = key.removePrefix("logo:").takeIf { key.startsWith("logo:") && it.isNotBlank() }

/** A sender-logo tile of the picker. */
data class LogoTile(
    val key: String,
    val label: String,
    val avatar: String = "",
    /** "ready", "loading" (the website icon is being fetched) or "none" (the site has no icon). */
    val state: String = "ready",
    val verified: Boolean = false,
) {
    val selectable get() = state == "ready"
}

/**
 * The picker's sender-logo tiles (views.md "Choose photo"): the BIMI logo when one is valid, the
 * website icon when the person can have one (loading until [options] has looked it up), and
 * Initials. [options] is null while the first answer is on its way.
 */
fun personLogoTiles(options: PersonLogoOptions?): List<LogoTile> {
    val out = mutableListOf<LogoTile>()
    options?.bimi?.takeIf { it.avatar.isNotBlank() }?.let {
        out += LogoTile(logoKey("bimi"), "Brand logo", it.avatar, verified = it.verified)
    }
    options?.favicon?.let {
        val label = "Website icon from ${it.domain}"
        out += when {
            it.status == "" -> LogoTile(logoKey("favicon"), label, state = "loading")
            it.status == "ok" && it.avatar.isNotBlank() -> LogoTile(logoKey("favicon"), label, it.avatar)
            else -> LogoTile(logoKey("favicon"), label, state = "none")
        }
    }
    out += LogoTile(logoKey("initials"), "Initials")
    return out
}

/** The picker's note under a brand logo (sender-logos.md "Picture priority"). */
const val BRAND_LOGO_NOTE =
    "Brand logo: published by the sender's domain and shown only when the email passes the domain's authentication checks. " +
        "It is the automatic picture; you can pick another one here."

/** Whether the picker explains the brand logo: only when it offers one. */
fun showsBrandLogoNote(options: PersonLogoOptions?): Boolean = options?.bimi?.avatar?.isNotBlank() == true

/** Whether the picker shows the website-icon risk note: only when it offers a website icon. */
fun showsWebsiteIconRisk(options: PersonLogoOptions?): Boolean = options?.favicon != null

/** Whether the picker must fetch the website icon: offered but not looked up yet. */
fun needsWebsiteIconFetch(options: PersonLogoOptions?): Boolean = options?.favicon?.status == ""

/** The small "verified" tick at the foot of a VMC logo (views.md "Contact profile"). */
@Composable
fun VerifiedBadge(size: Int = 22) {
    Box(
        Modifier.size(size.dp).clip(CircleShape).background(MaterialTheme.colorScheme.surface).padding((size / 10).dp),
        contentAlignment = Alignment.Center,
    ) {
        Box(Modifier.fillMaxWidth().clip(CircleShape).background(MaterialTheme.colorScheme.primary).size((size - size / 5).dp),
            contentAlignment = Alignment.Center) {
            Text("✓", color = MaterialTheme.colorScheme.onPrimary, fontSize = (size * 0.5).sp, fontWeight = FontWeight.Bold)
        }
    }
}

/** Settings → Privacy & security's Sender logos section (sender-logos.md "Settings"). */
@Composable
fun SenderLogosSettings(api: Api) {
    var settings by remember { mutableStateOf<LogoSettings?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        settings = try { api.logoSettings() } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    fun set(bimi: Boolean? = null, favicon: Boolean? = null) {
        scope.launch {
            try { settings = api.setLogoSettings(bimi, favicon); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    val s = settings ?: LogoSettings()
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        Text("Sender logos", style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary)
        Spacer(Modifier.size(6.dp))
        SwitchRow("Brand logos (BIMI)", "Logos that companies publish with a certificate that checks the brand",
            s.bimi, enabled = settings != null) { set(bimi = it) }
        SwitchRow("Use website icons for email contacts", WEBSITE_ICON_RISK, s.favicon, enabled = settings != null) { set(favicon = it) }
        Text(LOGO_LOOKUPS_NOTE, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(top = 4.dp))
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
    }
}

@Composable
private fun SwitchRow(title: String, summary: String, checked: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            Text(summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.width(12.dp))
        Switch(checked = checked, enabled = enabled, onCheckedChange = onChange)
    }
}
