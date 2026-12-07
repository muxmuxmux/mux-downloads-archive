package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.MostJson
import io.most.shared.PageControl
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonPrimitive

/** File identity within one already-authorized archive collection; never an archive identity alone. */
@Serializable
internal data class MetaArchivePart(
    val index: Int,
    val total: Int,
    val sizeLabel: String,
    val control: PageControl,
)

@Serializable
internal data class MetaArchivePartsPage(
    val url: String,
    val account: String = "",
    val ownerName: String,
    val parts: List<MetaArchivePart>,
) {
    /** Control indices may change after a provider rerender; numbered file evidence must not. */
    fun sameCollection(other: MetaArchivePartsPage): Boolean =
        url == other.url && account == other.account && ownerName == other.ownerName &&
            parts.map { Triple(it.index, it.total, it.sizeLabel) } ==
            other.parts.map { Triple(it.index, it.total, it.sizeLabel) }
}

@Serializable
internal data class MetaArchivePartGesture(val page: MetaArchivePartsPage, val partIndex: Int, val href: String? = null)

private fun String.partLine() = replace(Regex("[\\s\\u00a0]+"), " ").trim()
private val partSize = Regex("(?:0|[1-9][0-9]*)(?:[.,][0-9]+)? (?:B|KB|MB|GB|TB|KiB|MiB|GiB|TiB)")

/** Requires a complete numbered list. Browser/session ancestry and authenticated profile are separate checks. */
internal fun verifiedMetaArchiveParts(
    page: MetaArchivePartsPage, guide: AccountExportGuide, name: String,
): MetaArchivePartsPage? {
    if (guide == AccountExportGuide.LinkedIn || name.isBlank() ||
        !exportPolicy(guide).acceptsSetup(page.url) || page.ownerName != name.partLine()) return null
    val count = page.parts.size
    if (count !in 1..1000 || page.parts.map { it.index } != (1..count).toList() ||
        page.parts.any { it.total != count || !partSize.matches(it.sizeLabel) ||
            it.control.i < 0 || it.control.role !in setOf("button", "link") || it.control.label != "Download" } ||
        page.parts.map { it.control.i }.distinct().size != count) return null
    return page
}

internal fun decodeMetaArchiveParts(raw: String?, guide: AccountExportGuide, name: String): MetaArchivePartsPage? =
    runCatching {
        val text = (Json.parseToJsonElement(raw.orEmpty()) as JsonPrimitive).content
        verifiedMetaArchiveParts(MostJson.decodeFromString(MetaArchivePartsPage.serializer(), text), guide, name)
    }.getOrNull()

/** A trusted click reports the numbered row before the provider changes the document. */
internal fun decodeMetaArchivePartGesture(raw: String?, guide: AccountExportGuide, name: String): MetaArchivePartGesture? =
    runCatching {
        val gesture = MostJson.decodeFromString(MetaArchivePartGesture.serializer(), raw.orEmpty())
        val page = verifiedMetaArchiveParts(gesture.page, guide, name) ?: return null
        gesture.takeIf { page.parts.any { part -> part.index == it.partIndex && !part.control.disabled } }
    }.getOrNull()

/** Dedicated row evidence avoids inferring repeated Download controls from global text order. */
internal object MetaArchiveParts {
    private val observe = """
function line(s){return (s||'').replace(/[\s\u00a0]+/g,' ').trim();}
function visible(e){
 if(!e||e.closest('[inert],[aria-hidden=true]'))return false;
 if(typeof e.checkVisibility==='function'&&!e.checkVisibility({opacityProperty:true,visibilityProperty:true,contentVisibilityAuto:true}))return false;
 var r=e.getBoundingClientRect();if(!r.width||!r.height)return false;
 for(var p=e;p;p=p.parentElement){var c=getComputedStyle(p);
  if(c.visibility!=='visible'||Number(c.opacity)===0||c.contentVisibility==='hidden')return false;}
 return true;
}
function label(e){var a=e.getAttribute('aria-label');if(a)return line(a);
 var by=e.getAttribute('aria-labelledby');if(by){var s=by.split(' ').map(function(id){var x=document.getElementById(id);return x?x.innerText:'';}).join(' ');if(line(s))return line(s);}
 return line(e.innerText);}
function role(e){return e.getAttribute('role')||(e.tagName.toLowerCase()==='a'?'link':'button');}
function disabled(e){return e.disabled===true||e.getAttribute('aria-disabled')==='true';}
var buttons=Array.from(document.querySelectorAll('button,a[href],[role=button],[role=link]')).filter(visible);
function account(prefix){var a=Array.from(document.querySelectorAll('[aria-label]')).filter(function(e){return visible(e)&&line(e.getAttribute('aria-label')).toLowerCase().startsWith(prefix.toLowerCase());});return a.length===1?a[0].getAttribute('aria-label'):'';}
function snapshot(name,prefix){
 var headings=Array.from(document.querySelectorAll('h1,h2,h3,h4,h5,h6,[role=heading]')).filter(function(e){return visible(e)&&line(e.innerText)==='Download your files';});
 if(headings.length!==1)return null;
 var panel=headings[0].closest('[role=dialog],[aria-modal=true],dialog');
 var downloads=buttons.filter(function(e){return label(e)==='Download'&&(!panel||panel.contains(e));});
 if(!downloads.length||downloads.length>1000)return null;
 var parts=[],rows=[];
 for(var button of downloads){
  var found=null;
  for(var p=button.parentElement;p&&p!==document.body;p=p.parentElement){
   var text=(p.innerText||'').split(/\r?\n/).map(line).filter(Boolean);
   if(text.length!==4||text[0]!==name||text[3]!=='Download')continue;
   var number=/^File ([1-9][0-9]*) of ([1-9][0-9]*)$/.exec(text[1]);
   if(!number||!/^(?:0|[1-9][0-9]*)(?:[.,][0-9]+)? (?:B|KB|MB|GB|TB|KiB|MiB|GiB|TiB)$/.test(text[2]))continue;
   var own=Array.from(p.querySelectorAll('button,a[href],[role=button],[role=link]')).filter(function(e){return visible(e)&&label(e)==='Download';});
   if(own.length!==1||own[0]!==button)continue;
   found={row:p,index:Number(number[1]),total:Number(number[2]),size_label:text[2],control:{i:buttons.indexOf(button),role:role(button),label:'Download',checked:null,disabled:disabled(button)}};
   break;
  }
  if(!found||rows.includes(found.row))return null;
  rows.push(found.row);delete found.row;parts.push(found);
 }
 parts.sort(function(a,b){return a.index-b.index;});
 if(parts.some(function(p,i){return p.index!==i+1||p.total!==parts.length;}))return null;
 return {url:location.href,account:account(prefix),owner_name:name,parts:parts};
}
"""

    /** A missing numbered manifest is not evidence that its visible provider dialog closed. */
    fun visibleDialogScript(): String = """(function(){try{${observe}
return Array.from(document.querySelectorAll('[role=dialog],[aria-modal=true],dialog')).some(visible)||
 Array.from(document.querySelectorAll('h1,h2,h3,h4,h5,h6,[role=heading]')).some(function(e){return visible(e)&&line(e.innerText)==='Download your files';});
}catch(e){return null;}})()"""

    fun snapshotScript(policy: ExportBrowserPolicy, name: String): String =
        """(function(){try{$observe return JSON.stringify(snapshot(${JsonPrimitive(name.partLine())},${JsonPrimitive(policy.accountLabelPrefix)}));}catch(e){return 'null';}})()"""

    fun clickScript(policy: ExportBrowserPolicy, page: MetaArchivePartsPage, partIndex: Int, token: String? = null): String {
        if (!policy.acceptsSetup(page.url)) return "false"
        val part = page.parts.singleOrNull { it.index == partIndex && !it.control.disabled } ?: return "false"
        val expected = MostJson.encodeToString(MetaArchivePartsPage.serializer(), page)
        val authorize = token?.let { """
var href=e instanceof HTMLAnchorElement&&e.href.length<=16384?e.href:null;
var approved=window.prompt(${JsonPrimitive(it)},JSON.stringify({page:actual,part_index:file.index,href:href}));
if(approved==='queued')return true;
if(approved!=='allow')return false;
""" }.orEmpty()
        return """(function(){try{$observe
var want=$expected,actual=snapshot(want.owner_name,${JsonPrimitive(policy.accountLabelPrefix)});
if(!actual||actual.url!==want.url||actual.account!==(want.account||'')||actual.owner_name!==want.owner_name||actual.parts.length!==want.parts.length)return false;
if(actual.parts.some(function(p,i){var w=want.parts[i];return p.index!==w.index||p.total!==w.total||p.size_label!==w.size_label||p.control.i!==w.control.i||p.control.role!==w.control.role||p.control.label!==w.control.label||p.control.disabled!==!!w.control.disabled;}))return false;
var file=actual.parts.find(function(p){return p.index===$partIndex;}),e=buttons[${part.control.i}];
if(!file||file.control.disabled||!e||disabled(e)||file.control.i!==${part.control.i})return false;
if(e.form&&(e.type==='submit'||e.type==='image'))return false;
e.scrollIntoView({block:'center'});
$authorize
e.click();return true;
}catch(e){return false;}})()"""
    }

    /** A verified manual file tap reaches the provider only after the native binding permits it. */
    fun manualGestureScript(policy: ExportBrowserPolicy, name: String, token: String): String =
        """(function(){try{
var token=${JsonPrimitive(token)};
if(window.__muxPartGestureToken===token)return true;
window.__muxPartGestureToken=token;
document.addEventListener('click',function(event){
 if(window.__muxPartGestureToken!==token||!event.isTrusted||!(event.target instanceof Element))return;
 var button=event.target.closest('button,a[href],[role=button],[role=link]');if(!button)return;
 (function(){$observe
  if(label(button)!=='Download')return;
  var filePage=Array.from(document.querySelectorAll('h1,h2,h3,h4,h5,h6,[role=heading]')).some(function(e){return visible(e)&&line(e.innerText)==='Download your files';});
  if(!filePage)return;
  var allowed=false;
  try{
   var page=snapshot(${JsonPrimitive(name.partLine())},${JsonPrimitive(policy.accountLabelPrefix)});
   var part=page&&page.parts.find(function(p){return buttons[p.control.i]===button&&!p.control.disabled;});
   var response=window.prompt(token,page&&part?JSON.stringify({page:page,part_index:part.index}):'{}');
   allowed=!!(page&&part&&response==='allow');
  }catch(error){}
  if(!allowed){event.preventDefault();event.stopImmediatePropagation();}
 })();
},true);
return true;
}catch(e){return false;}})()"""
}
