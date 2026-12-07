package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.MostJson
import io.most.shared.PageControl
import io.most.shared.PageSnapshot
import java.time.Instant
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive

internal enum class ProviderExportState { NoExports, Processing, Ready, Unavailable, Unknown, Ambiguous }

/** [key] identifies an observed UI row; an undated row key is not a durable archive receipt. */
internal data class ProviderExportEntry(
    val key: String,
    val providerDate: String?,
    val state: ProviderExportState,
    val control: PageControl?,
    val sourcePage: PageSnapshot,
    val scopedPage: PageSnapshot,
    val cardText: String,
    val section: String,
    val semantic: String,
    val documentSignature: String = "",
)

internal data class ProviderExportListing(
    val state: ProviderExportState,
    val entries: List<ProviderExportEntry> = emptyList(),
    val requestControl: PageControl? = null,
    val requestAllowed: Boolean = false,
    val requestKey: String? = null,
    val issue: String? = null,
    /** Value-free page structure for diagnostics: fixed labels and counts only, never page text. */
    val diagnostic: String = "",
)

@Serializable
internal data class ProviderExportCardSnapshot(
    val text: String,
    val section: String = "",
    val controlIndices: List<Int> = emptyList(),
    val statusText: String = "",
)

@Serializable
internal data class ProviderExportDocument(
    val version: Int,
    val page: PageSnapshot,
    val cards: List<ProviderExportCardSnapshot> = emptyList(),
    val issue: String = "",
)

@Serializable
private data class ProviderExportGesture(val document: ProviderExportDocument, val selectedControl: Int)

private fun String.exportLine() = replace(Regex("[\\s\\u00a0]+"), " ").trim()
private fun String.exportLines() = lineSequence().map(String::exportLine).filter(String::isNotEmpty).toList()
private val exportActions = setOf("Download", "Download archive", "Cancel", "Create export", "Request archive", "Request new archive")
private val readySummary = Regex("Your request that was made at\\s+([\\s\\S]+?)\\s+is now available for download\\.\\s+By clicking the button below you will begin downloading the following items:")
private val metaFormat = "Export to Device · Once · JSON"
private val metaPreparing = "Your information is being prepared for export."
private val emptyMarkers = setOf("No exports", "No exports available", "No downloads available")
private val linkedInPendingMarkers = setOf("Request pending", "Request in progress")
private val metaExpiredMarkers = setOf("Unavailable", "Expired", "Download expired")
private val metaActivityTabs = setOf("Current activity", "Past activity")

/**
 * Meta shows no "No exports" copy for an empty list, only an empty Current activity tab. When the
 * tabs are exposed as controls, Current activity has to be the selected one, so an empty Past
 * activity tab never hides a running export.
 */
private fun metaCurrentActivityShown(page: PageSnapshot, lines: List<String>): Boolean {
    if ("Current activity" !in lines) return false
    val tabs = page.controls.filter { it.label.exportLine() in metaActivityTabs }
    if (tabs.isEmpty()) return true
    return tabs.singleOrNull { it.label.exportLine() == "Current activity" }?.checked == true &&
        tabs.none { it.label.exportLine() == "Past activity" && it.checked == true }
}

private fun semanticCard(guide: AccountExportGuide, text: String): String {
    if (guide != AccountExportGuide.LinkedIn) return text.exportLines().filter { it !in exportActions }.joinToString("\n")
    val summary = readySummary.find(text) ?: return text.exportLines().filter { it in linkedInPendingMarkers }
        .let { if (it.size == 1) "processing" else it.joinToString("\n") }
    val sections = text.substring(summary.range.last + 1).substringBefore("Download archive")
        .split(',', '\n').map { it.trim().trimStart('•', '◦', '-').trim().removeSuffix(".") }
        .filter(String::isNotEmpty).sorted()
    return (listOf(summary.groupValues[1].exportLine()) + sections).joinToString("\n")
}

private val signatureActions = setOf("Download", "Download archive", "Request pending", "Request in progress")
private fun exportDocumentSignature(guide: AccountExportGuide, document: ProviderExportDocument): String =
    JsonArray(document.cards.map { card ->
        val actions = document.page.controls.filter { it.i in card.controlIndices && it.label.exportLine() in signatureActions }
            .map { "${it.role}:${it.label.exportLine()}:${it.disabled}:${it.checked}" }.sorted()
        JsonArray(listOf(JsonPrimitive(card.section), JsonPrimitive(card.statusText),
            JsonPrimitive(semanticCard(guide, card.text)), JsonArray(actions.map(::JsonPrimitive)))).toString()
    }.sorted().map(::JsonPrimitive)).toString()

private fun linkedInReady(page: PageSnapshot): LinkedInArchiveAction.Ready? {
    val downloads = page.controls.filter { it.role in setOf("button", "link") && it.label.exportLine() == "Download archive" }
    if (downloads.size != 1) return null
    // Availability is what the provider currently offers, not an expiry inferred from local time.
    return runCatching { linkedInArchiveAction(page.copy(controls = page.controls.map {
        if (it.i == downloads.single().i) it.copy(disabled = false) else it
    }), Instant.MIN) }.getOrNull() as? LinkedInArchiveAction.Ready
}

/** An explicit replacement remains available beside a ready or failed/disabled download. */
internal fun linkedInReplacementRequest(page: PageSnapshot): PageControl? {
    val ready = linkedInReady(page)?.takeIf { it.archiveKey != null } ?: return null
    if (ready.requestTime.isBlank()) return null
    return page.controls.singleOrNull {
        it.role in setOf("button", "link") && !it.disabled && it.label.exportLine() == "Request new archive"
    }
}

internal fun linkedInReplacementRequestKey(page: PageSnapshot): String? =
    linkedInReplacementRequest(page)?.let { linkedInReady(page)?.archiveKey }

/**
 * Only identifies navigation from the official activity, never the final export submission.
 * The caller must verify the exact linked provider identity and current session; labels do not
 * authenticate an account. Execute the returned control with allowSubmit=false, since PageControl
 * does not describe an HTML form's submission type.
 */
internal fun metaNewExportRequest(page: PageSnapshot): PageControl? {
    if (page.facebookProfileChooser) return null
    if (listOf(AccountExportGuide.Facebook, AccountExportGuide.Instagram).none { exportPolicy(it).acceptsSetup(page.url) }) return null
    val lines = page.text.exportLines()
    if (lines.count { it == "Export your information" } != 1 ||
        lines.none { it in setOf("Current activity", "Available downloads", "Requested", "Past activity") || it in emptyMarkers } || lines.any {
            it in setOf("Confirm your export", "Choose a profile", "Choose where to export", "Format", "Date range",
                "Choose specific info to export", "Confirm your password", "Security check", "Security check required")
        }) return null
    if (page.controls.any { it.label.exportLine() in setOf("Request archive", "Request new archive", "Start export", "Confirm export", "Submit request") }) return null
    return page.controls.singleOrNull {
        it.role in setOf("button", "link") && !it.disabled && it.checked == null && it.label.exportLine() == "Create export"
    }
}

private fun linkedInPending(page: PageSnapshot): Boolean =
    exportPolicy(AccountExportGuide.LinkedIn).acceptsSetup(page.url) &&
        page.text.exportLines().any { it in linkedInExportHeadings } &&
        page.text.exportLines().count { it in linkedInPendingMarkers } == 1 &&
        page.controls.none { it.role in setOf("button", "link") && !it.disabled && it.label.exportLine() == "Download archive" }

private fun unknown(issue: String, state: ProviderExportState = ProviderExportState.Unknown) =
    ProviderExportListing(state, issue = issue)

/** Safe fallback for the existing single-card snapshots. Multiple cards need DOM row evidence. */
internal fun scanProviderExports(guide: AccountExportGuide, accountName: String, page: PageSnapshot): ProviderExportListing {
    if (!exportPolicy(guide).acceptsSetup(page.url) || accountName.isBlank()) return unknown("page")
    val lines = page.text.exportLines()
    val root = if (guide == AccountExportGuide.LinkedIn) lines.any { it in linkedInExportHeadings }
        else "Export your information" in lines
    if (!root) return unknown("unrecognized_page")
    val downloads = page.controls.filter { it.role in setOf("button", "link") && it.label.exportLine() in setOf("Download", "Download archive") }
    if (guide == AccountExportGuide.LinkedIn && lines.count { it in linkedInPendingMarkers } > 1)
        return unknown("duplicate_pending_status", ProviderExportState.Ambiguous)
    if (downloads.size > 1 || guide != AccountExportGuide.LinkedIn && lines.count { it.endsWith(" (${guide.provider})") } > 1)
        return unknown("scoped_cards_required", ProviderExportState.Ambiguous)
    val card = if (guide == AccountExportGuide.LinkedIn) {
        if (readySummary.containsMatchIn(page.text) || lines.any { it in setOf("Request pending", "Request in progress") })
            ProviderExportCardSnapshot(page.text, controlIndices = page.controls.map { it.i }) else null
    } else {
        val profile = "${accountName.exportLine()} (${guide.provider})"
        val start = lines.indexOf(profile)
        if (start < 0) null else {
            val after = lines.drop(start)
            val end = after.indexOf("Download").takeIf { it >= 0 }?.plus(1) ?: after.size
            val section = listOf("Available downloads", "Requested", "Past activity").singleOrNull { it in lines }.orEmpty()
            ProviderExportCardSnapshot(after.take(end).joinToString("\n"), section, page.controls.map { it.i },
                metaPreparing.takeIf { it in lines }.orEmpty())
        }
    }
    return scanProviderExports(guide, accountName, ProviderExportDocument(1, page, listOfNotNull(card)))
}

// Account, session and control-integrity failures never fall back to a request.
private val noFallbackIssues = setOf("page", "changed_account", "confirmation", "duplicate_controls",
    "duplicate_card_controls", "unsupported_version", "page_limit")
private val metaFormLines = setOf("Confirm your export", "Choose a profile", "Choose where to export", "Format", "Date range",
    "Choose specific info to export", "Confirm your password", "Security check", "Security check required")

/**
 * The provider's own export-request control when Mux cannot classify the list but sees nothing
 * ready to import. It only opens or starts the provider's request; later steps verify the form.
 */
internal fun providerFallbackRequest(guide: AccountExportGuide, page: PageSnapshot): PageControl? {
    if (!exportPolicy(guide).acceptsSetup(page.url)) return null
    val lines = page.text.exportLines()
    val clickable = page.controls.filter { it.role in setOf("button", "link") && !it.disabled }
    if (clickable.any { it.label.exportLine() in setOf("Download", "Download archive") }) return null
    return if (guide == AccountExportGuide.LinkedIn) {
        if (lines.none { it in linkedInExportHeadings }) null
        else clickable.singleOrNull { it.label.exportLine() in setOf("Request archive", "Request new archive") }
    } else {
        if (page.facebookProfileChooser || "Export your information" !in lines || lines.any { it in metaFormLines }) null
        else clickable.singleOrNull { it.checked == null && it.label.exportLine() == "Create export" }
    }
}

private fun providerPageShape(guide: AccountExportGuide, page: PageSnapshot): String {
    val lines = page.text.exportLines()
    fun count(vararg labels: String) = page.controls.count { it.label.exportLine() in labels }
    fun tab(label: String) = page.controls.filter { it.label.exportLine() == label }.joinToString("") {
        "${it.role.take(3)}:${when (it.checked) { true -> "y"; false -> "n"; null -> "-" }}"
    }.ifEmpty { "none" }
    val roots = if (guide == AccountExportGuide.LinkedIn) lines.count { it in linkedInExportHeadings }
        else lines.count { it == "Export your information" }
    return "roots=$roots current=${tab("Current activity")} past=${tab("Past activity")} " +
        "current_text=${"Current activity" in lines} past_text=${"Past activity" in lines} " +
        "create=${count("Create export")} request=${count("Request archive", "Request new archive")} " +
        "download=${count("Download", "Download archive")} empty_text=${lines.any { it in emptyMarkers }} " +
        "form=${lines.any { it in metaFormLines }} dialog=${page.dialogOpen}"
}

internal fun scanProviderExports(guide: AccountExportGuide, accountName: String, document: ProviderExportDocument): ProviderExportListing {
    val listing = scanProviderExportsStrict(guide, accountName, document)
    val shaped = listing.copy(diagnostic = providerPageShape(guide, document.page))
    if (listing.state !in setOf(ProviderExportState.Unknown, ProviderExportState.Ambiguous) ||
        listing.issue in noFallbackIssues || accountName.isBlank() ||
        listing.entries.any { it.state == ProviderExportState.Ready }) return shaped
    val request = providerFallbackRequest(guide, document.page) ?: return shaped
    return shaped.copy(entries = shaped.entries.map { it.copy(control = null) }, requestControl = request, requestAllowed = true)
}

private fun scanProviderExportsStrict(guide: AccountExportGuide, accountName: String, document: ProviderExportDocument): ProviderExportListing {
    val page = document.page
    if (document.version != 1) return unknown("unsupported_version")
    if (document.issue.isNotEmpty()) return unknown(document.issue,
        if (document.issue == "ambiguous") ProviderExportState.Ambiguous else ProviderExportState.Unknown)
    if (!exportPolicy(guide).acceptsSetup(page.url) || accountName.isBlank()) return unknown("page")
    val lines = page.text.exportLines()
    if (page.account.isNotBlank() && page.account.exportLine().startsWith("Account:") &&
        page.account.exportLine().removePrefix("Account:").trim() != accountName.exportLine()) return unknown("changed_account")
    if (page.controls.any { it.i < 0 } || page.controls.map { it.i }.distinct().size != page.controls.size)
        return unknown("duplicate_controls", ProviderExportState.Ambiguous)
    if (guide == AccountExportGuide.LinkedIn && !lines.any { it in linkedInExportHeadings } ||
        guide != AccountExportGuide.LinkedIn && "Export your information" !in lines) return unknown("unrecognized_page")
    if (document.cards.isEmpty() && guide == AccountExportGuide.LinkedIn && lines.count { it in linkedInPendingMarkers } > 1)
        return unknown("duplicate_pending_status", ProviderExportState.Ambiguous)
    if (document.cards.isEmpty() && guide == AccountExportGuide.LinkedIn && linkedInPending(page))
        return scanProviderExports(guide, accountName, document.copy(cards = listOf(
            ProviderExportCardSnapshot(page.text, controlIndices = page.controls.map { it.i }))))
    val entries = mutableListOf<ProviderExportEntry>()
    val seenControls = mutableSetOf<Int>()
    for (card in document.cards) {
        if (card.text.isBlank() || !page.text.exportLine().contains(card.text.exportLine()) ||
            card.section.isNotEmpty() && card.section !in lines || card.statusText.isNotEmpty() && card.statusText !in lines)
            return unknown("changed_card")
        if (card.controlIndices.distinct().size != card.controlIndices.size ||
            card.controlIndices.any { index -> page.controls.none { it.i == index } || !seenControls.add(index) })
            return unknown("duplicate_card_controls", ProviderExportState.Ambiguous)
        val controls = page.controls.filter { it.i in card.controlIndices }
        val scoped = page.copy(text = if (guide == AccountExportGuide.LinkedIn)
            (listOf(lines.first { it in linkedInExportHeadings }) + card.text).joinToString("\n")
        else listOf("Export your information", card.section, card.statusText, card.text).filter(String::isNotBlank).joinToString("\n"),
            controls = controls)
        val semantic = semanticCard(guide, card.text)
        var date: String? = null
        var key: String? = null
        var control: PageControl? = null
        val state = if (guide == AccountExportGuide.LinkedIn) {
            if (controls.any { !it.disabled && it.label.exportLine() == "Download archive" } &&
                controls.any { it.label.exportLine() in setOf("Request pending", "Request in progress") })
                return unknown("conflicting_export", ProviderExportState.Ambiguous)
            val ready = linkedInReady(scoped)
            if (ready != null && ready.archiveKey != null) {
                date = ready.requestTime; key = ready.archiveKey
                val download = controls.single { it.label.exportLine() == "Download archive" && it.role in setOf("button", "link") }
                if (download.disabled) ProviderExportState.Unavailable else { control = download; ProviderExportState.Ready }
            } else if (linkedInPending(scoped)) ProviderExportState.Processing
            else ProviderExportState.Unknown
        } else {
            val observedDates = card.text.exportLines().filter { it.startsWith("Requested on ") }
            val validDate = observedDates.singleOrNull()?.removePrefix("Requested on ")?.let(::parseMetaReceiptDate)
            val ready = if (observedDates.size > 1 || observedDates.isNotEmpty() && validDate == null) null
                else metaReadyArchive(guide, accountName, scoped)
            if (ready != null) {
                date = ready.requested; key = ready.key; control = ready.control
                ProviderExportState.Ready
            } else {
                val profile = "${accountName.exportLine()} (${guide.provider})"
                val cardLines = card.text.exportLines()
                val dates = cardLines.filter { it.startsWith("Requested on ") }
                date = dates.singleOrNull()?.removePrefix("Requested on ")?.let(::parseMetaReceiptDate)?.toString()
                val expired = cardLines.any { it in metaExpiredMarkers }
                // An expired row never enables an action, so its original format does not matter.
                if (profile !in cardLines || metaFormat !in cardLines && !expired || dates.size > 1 || dates.isNotEmpty() && date == null)
                    ProviderExportState.Unknown
                else if (metaFormat in cardLines && card.section == "Requested" && card.statusText == metaPreparing && date != null)
                    ProviderExportState.Processing
                else if (expired) ProviderExportState.Unavailable
                else ProviderExportState.Unknown
            }
        }
        key = key ?: linkedInArchiveKey("observed-export-row\n${guide.network}\n${accountName.exportLine()}\n${card.section}\n$semantic")
        entries += ProviderExportEntry(key, date, state, control, page, scoped, card.text, card.section, semantic)
    }
    if (page.controls.any { it.role in setOf("button", "link") &&
            it.label.exportLine() in setOf("Download", "Download archive", "Request pending", "Request in progress") && it.i !in seenControls &&
            !(guide == AccountExportGuide.LinkedIn && it.disabled && it.label.exportLine() == "Download archive" &&
                entries.isNotEmpty() && entries.all { row -> row.state == ProviderExportState.Processing }) })
        return unknown("unscoped_export_control")
    if (entries.map { it.key }.distinct().size != entries.size) return unknown("duplicate_exports", ProviderExportState.Ambiguous)
    if (entries.any { it.state == ProviderExportState.Unknown }) return ProviderExportListing(ProviderExportState.Unknown,
        entries.map { it.copy(control = null) }, issue = "unrecognized_export")
    if (entries.isNotEmpty() && lines.any { it in emptyMarkers }) return unknown("conflicting_empty_state", ProviderExportState.Ambiguous)
    val knownEmpty = if (guide == AccountExportGuide.LinkedIn)
        linkedInRequestOption(page) != null || linkedInLargerArchiveSelection(page) != null
    else (lines.any { it in emptyMarkers } || metaCurrentActivityShown(page, lines)) && metaNewExportRequest(page) != null &&
        page.controls.none { it.label.exportLine() == "Download" } &&
        lines.none { it.endsWith(" (Facebook)") || it.endsWith(" (Instagram)") }
    if (entries.isEmpty() && !knownEmpty) return unknown("unrecognized_exports")
    val state = when {
        entries.isEmpty() -> ProviderExportState.NoExports
        entries.any { it.state == ProviderExportState.Ready } -> ProviderExportState.Ready
        entries.any { it.state == ProviderExportState.Processing } -> ProviderExportState.Processing
        else -> ProviderExportState.Unavailable
    }
    val request = if (guide == AccountExportGuide.LinkedIn) {
        linkedInReplacementRequest(page) ?: if (knownEmpty) page.controls.singleOrNull {
            it.role == "button" && !it.disabled && it.label.exportLine() == "Request archive"
        } else null
    } else metaNewExportRequest(page)
    return ProviderExportListing(state, entries.map { it.copy(documentSignature = exportDocumentSignature(guide, document)) }, request, request != null,
        if (guide == AccountExportGuide.LinkedIn) linkedInReplacementRequestKey(page) else null)
}

internal fun decodeProviderExportListing(raw: String?, guide: AccountExportGuide, accountName: String): ProviderExportListing =
    runCatching {
        val text = (Json.parseToJsonElement(raw.orEmpty()) as JsonPrimitive).content
        scanProviderExports(guide, accountName, MostJson.decodeFromString(ProviderExportDocument.serializer(), text))
    }.getOrElse { unknown("parse") }

internal fun decodeProviderExportGesture(raw: String?, guide: AccountExportGuide, accountName: String): ProviderExportEntry? =
    runCatching {
        val gesture = MostJson.decodeFromString(ProviderExportGesture.serializer(), raw.orEmpty())
        val listing = scanProviderExports(guide, accountName, gesture.document)
        if (listing.state in setOf(ProviderExportState.Unknown, ProviderExportState.Ambiguous, ProviderExportState.NoExports)) return null
        listing.entries.singleOrNull { it.state == ProviderExportState.Ready && it.control?.i == gesture.selectedControl }
    }.getOrNull()

/** Snapshot schema is ours, not an assumed provider API/version. No provider state is read from credentials. */
internal object ProviderExportList {
    private val observe = """
function line(s){return (s||'').replace(/[\s\u00a0]+/g,' ').trim();}
function visible(e){if(!e||e.closest('[inert],[aria-hidden=true]'))return false;if(typeof e.checkVisibility==='function'&&!e.checkVisibility({opacityProperty:true,visibilityProperty:true,contentVisibilityAuto:true}))return false;var r=e.getBoundingClientRect();if(!r.width||!r.height)return false;
for(var p=e;p;p=p.parentElement){var c=getComputedStyle(p);if(c.visibility!=='visible'||Number(c.opacity)===0||c.contentVisibility==='hidden')return false;}return true;}
var selector='button,a[href],input[type=checkbox],input[type=radio],select,[role=button],[role=checkbox],[role=radio],[role=option],[role=combobox],[role=listbox],[role=menuitemradio],[role=link],[role=tab]';
var els=Array.from(document.querySelectorAll(selector)).filter(function(e){var r=e.getBoundingClientRect();return r.width>0&&r.height>0;});
function name(e){var l=e.getAttribute('aria-label');if(l)return l;var by=e.getAttribute('aria-labelledby');if(by){var t=by.split(' ').map(function(id){var x=document.getElementById(id);return x?x.innerText:'';}).join(' ');if(t.trim())return t;}if(e.id){var lab=Array.from(e.labels||[])[0];if(lab)return lab.innerText;}var p=e.closest('label');if(p)return p.innerText;return e.innerText||e.value||'';}
function role(e){var r=e.getAttribute('role');if(r)return r;var t=e.tagName.toLowerCase();if(t==='a')return 'link';if(t==='select')return 'select';if(t==='input')return e.type;return t;}
function describe(e,i){var a=e.getAttribute('aria-checked')||e.getAttribute('aria-selected'),checked=a==='true'?true:a==='false'?false:(e.type==='checkbox'||e.type==='radio'?e.checked:null);return {i:i,role:role(e),label:line(name(e)).slice(0,160),checked:checked,disabled:e.disabled===true||e.getAttribute('aria-disabled')==='true'};}
function account(prefix){var a=Array.from(document.querySelectorAll('[aria-label]')).filter(function(e){return visible(e)&&line(e.getAttribute('aria-label')).toLowerCase().startsWith(prefix.toLowerCase());});return a.length===1?a[0].getAttribute('aria-label'):'';}
function headings(e){return Array.from(e.querySelectorAll('h1,h2,h3,h4,h5,h6,[role=heading]')).filter(visible).map(function(h){return line(h.innerText);});}
function controls(e){return els.map(function(c,i){return e.contains(c)&&visible(c)?i:-1;}).filter(function(i){return i>=0;});}
function section(e){for(var p=e;p&&p!==document.body.parentElement;p=p.parentElement){var h=headings(p).filter(function(s){return ['Available downloads','Requested','Past activity'].includes(s);});if(h.length===1)return {name:h[0],status:(p.innerText||'').split(/\r?\n/).map(line).includes('Your information is being prepared for export.')?'Your information is being prepared for export.':''};if(h.length>1)return {name:'',status:''};}return {name:'',status:''};}
function semantic(card,network){if(network!=='linkedin')return card.text.split(/\r?\n/).map(line).filter(function(s){return s&&!['Download','Download archive','Cancel','Create export','Request archive','Request new archive'].includes(s);}).join('\n');var re=/Your request that was made at\s+([\s\S]+?)\s+is now available for download\.\s+By clicking the button below you will begin downloading the following items:/,m=re.exec(card.text);if(!m){var status=card.text.split(/\r?\n/).map(line).filter(function(s){return ['Request pending','Request in progress'].includes(s);});return status.length===1?'processing':status.join('\n');}return [line(m[1])].concat(card.text.slice(m.index+m[0].length).split('Download archive')[0].split(/,|\n/).map(function(s){return s.trim().replace(/^[•◦-]+/,'').trim().replace(/\.$/,'');}).filter(Boolean).sort()).join('\n');}
function signature(doc,network){return JSON.stringify(doc.cards.map(function(card){var actions=card.control_indices.map(function(i){return doc.page.controls.find(function(c){return c.i===i;});}).filter(function(c){return c&&['Download','Download archive','Request pending','Request in progress'].includes(c.label);}).map(function(c){return c.role+':'+c.label+':'+c.disabled+':'+c.checked;}).sort();return JSON.stringify([card.section,card.status_text,semantic(card,network),actions]);}).sort());}
${ExportBrowser.facebookProfileChooserScript}
function capture(network,provider,expectedName,prefix){
var page={url:location.href,account:account(prefix),text:(document.body?document.body.innerText:'').slice(0,20000),controls:els.map(describe),dialog_open:Array.from(document.querySelectorAll('dialog[open],[role=dialog],[aria-modal=true]')).some(visible)},cards=[],seen=[];
var doc={version:1,page:page,cards:cards,issue:''};
var roots=headings(document).filter(function(h){return network==='linkedin'?['Download my data','Download your data','Export your data'].includes(h):h==='Export your information';});if(roots.length!==1){doc.issue=roots.length>1?'ambiguous':'unrecognized_page';return doc;}
if(Array.from(document.querySelectorAll('input[type=password]')).some(visible)){doc.issue='confirmation';return doc;}
if(provider==='Facebook'&&facebookProfileChooser().open){doc.issue='unrecognized_page';return doc;}
function add(e,region){if(seen.includes(e))return;seen.push(e);cards.push({text:e.innerText||'',section:region.name,control_indices:controls(e),status_text:region.status});}
if(network==='linkedin'){
 var actions=els.filter(function(e){return visible(e)&&['Download archive','Request pending','Request in progress'].includes(line(name(e)));});
 for(var button of actions){if(seen.some(function(card){return card.contains(button);}))continue;var found=null;
  for(var p=button;p&&p!==document.body.parentElement;p=p.parentElement){var text=p.innerText||'',ready=(text.match(/is now available for download\./g)||[]).length;
   if(line(name(button))==='Download archive'){if(ready!==1)continue;var d=controls(p).filter(function(i){return line(name(els[i]))==='Download archive';});if(d.length!==1){doc.issue='ambiguous';return doc;}found=p;break;}
   if(ready===0&&controls(p).filter(function(i){return ['Request pending','Request in progress'].includes(line(name(els[i])));}).length===1){found=p;break;}
  }
  if(!found){if(line(name(button))==='Download archive'&&describe(button,els.indexOf(button)).disabled&&page.text.split(/\r?\n/).map(line).some(function(s){return ['Request pending','Request in progress'].includes(s);}))continue;doc.issue='unrecognized_export';return doc;}add(found,{name:'',status:''});
 }
 var statusNodes=Array.from(document.querySelectorAll('body *'));if(statusNodes.length>12000){doc.issue='page_limit';return doc;}
 var statuses=statusNodes.filter(function(e){var text=line(e.innerText);return visible(e)&&['Request pending','Request in progress'].includes(text)&&!Array.from(e.children).some(function(c){return visible(c)&&line(c.innerText)===text;});});
 for(var status of statuses){
  if(seen.some(function(card){return card.contains(status);}))continue;
  var click=status.closest('button,a[href],[role=button],[role=link]');if(click&&actions.includes(click))continue;
  if(controls(status).some(function(i){var c=describe(els[i],i);return c.label==='Download archive'&&!c.disabled;})){doc.issue='ambiguous';return doc;}
  add(status,{name:'',status:''});
 }
}else{
 var nodes=Array.from(document.querySelectorAll('body *'));if(nodes.length>12000){doc.issue='page_limit';return doc;}
 var suffix=' ('+provider+')',profiles=nodes.filter(function(e){var raw=e.innerText||'',t=line(raw);return visible(e)&&t.endsWith(suffix)&&raw.split(/\r?\n/).map(line).filter(Boolean).length===1&&t.length<240&&!Array.from(e.children).some(function(c){return line(c.innerText)===t;});});
 for(var profile of profiles){var expected=line(profile.innerText);if(expected!==expectedName+suffix){doc.issue='changed_account';return doc;}
  var found=null;
  for(var p=profile.parentElement;p&&p!==document.body.parentElement;p=p.parentElement){var lines=(p.innerText||'').split(/\r?\n/).map(line).filter(Boolean),formats=lines.filter(function(s){return s==='Export to Device · Once · JSON';}).length,expired=lines.some(function(s){return ['Unavailable','Expired','Download expired'].includes(s);});if(lines.filter(function(s){return s===expected;}).length!==1||formats>1||formats===0&&!expired)continue;
   var region=section(p),ids=controls(p),downloads=ids.filter(function(i){return line(name(els[i]))==='Download';});
   if(region.name==='Available downloads'&&downloads.length===1&&(lines[lines.indexOf(expected)+1]!=='Available information'||lines[lines.indexOf(expected)+2]!=='Export to Device · Once · JSON')){doc.issue='unrecognized_export';return doc;}
   if(region.name==='Available downloads'&&downloads.length!==1){if(downloads.length>1){doc.issue='ambiguous';return doc;}continue;}
   if(downloads.length===1||region.name==='Requested'&&lines.some(function(s){return s.startsWith('Requested on ');})||lines.some(function(s){return ['Unavailable','Expired','Download expired'].includes(s);})){found={element:p,region:region};break;}
  }
  if(!found){doc.issue='unrecognized_export';return doc;}add(found.element,found.region);
 }
}
if(cards.length&&page.text.split(/\r?\n/).map(line).some(function(s){return ['No exports','No exports available','No downloads available'].includes(s);}))doc.issue='ambiguous';
return doc;
}
"""

    fun snapshotScript(guide: AccountExportGuide, accountName: String): String =
        """(function(){try{$observe return JSON.stringify(capture(${JsonPrimitive(guide.network)},${JsonPrimitive(guide.provider)},${JsonPrimitive(accountName.exportLine())},${JsonPrimitive(exportPolicy(guide).accountLabelPrefix)}));}catch(e){return '{}';}})()"""

    fun selectScript(guide: AccountExportGuide, accountName: String, entry: ProviderExportEntry): String {
        val control = entry.control?.takeIf { entry.state == ProviderExportState.Ready && !it.disabled } ?: return "false"
        if (!exportPolicy(guide).acceptsSetup(entry.sourcePage.url) || entry.documentSignature.isEmpty()) return "false"
        return """(function(){try{$observe
var doc=capture(${JsonPrimitive(guide.network)},${JsonPrimitive(guide.provider)},${JsonPrimitive(accountName.exportLine())},${JsonPrimitive(exportPolicy(guide).accountLabelPrefix)});
if(doc.issue||signature(doc,${JsonPrimitive(guide.network)})!==${JsonPrimitive(entry.documentSignature)}||doc.page.url!==${JsonPrimitive(entry.sourcePage.url)}||doc.page.account!==${JsonPrimitive(entry.sourcePage.account)})return false;
var matches=doc.cards.filter(function(card){return card.section===${JsonPrimitive(entry.section)}&&semantic(card,${JsonPrimitive(guide.network)})===${JsonPrimitive(entry.semantic)};});if(matches.length!==1)return false;
var options=matches[0].control_indices.filter(function(i){var c=describe(els[i],i);return !c.disabled&&c.role===${JsonPrimitive(control.role)}&&c.label===${JsonPrimitive(control.label)};});if(options.length!==1)return false;
var e=els[options[0]];if(e.form&&(e.type==='submit'||e.type==='image'))return false;e.scrollIntoView({block:'center'});e.click();return true;
}catch(e){return false;}})()"""
    }

    fun manualGestureScript(guide: AccountExportGuide, accountName: String, token: String): String =
        """(function(){try{
var token=${JsonPrimitive(token)};if(window.__muxExportListGestureToken===token)return true;window.__muxExportListGestureToken=token;
document.addEventListener('click',function(event){
if(window.__muxExportListGestureToken!==token||!event.isTrusted||!(event.target instanceof Element))return;
var button=event.target.closest('button,a[href],[role=button],[role=link]');if(!button)return;
(function(){$observe
if(!['Download','Download archive'].includes(line(name(button))))return;
if(headings(document).includes('Download your files'))return;
var allowed=false;try{var doc=capture(${JsonPrimitive(guide.network)},${JsonPrimitive(guide.provider)},${JsonPrimitive(accountName.exportLine())},${JsonPrimitive(exportPolicy(guide).accountLabelPrefix)}),index=els.indexOf(button);
var response=window.prompt(token,JSON.stringify({document:doc,selected_control:index}));allowed=index>=0&&!doc.issue&&response==='allow';}catch(error){}
if(!allowed){event.preventDefault();event.stopImmediatePropagation();}
})();
},true);return true;
}catch(e){return false;}})()"""
}
