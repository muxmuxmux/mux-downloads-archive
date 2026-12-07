package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

// GitHub-flavoured markdown rendered natively (github.md "Rendering"): no web view, so nothing in a
// comment can run or load. Raw HTML tags are dropped with their text kept, images become their alt
// text with a link, and links open only after the user confirms. The mux assistant's replies use the
// same renderer in their own flavour (mux-ai.md "Replies").

/**
 * Which Markdown a body is written in. [GitHub] is a GitHub comment. [Assistant] is a mux assistant
 * reply: model output, so raw HTML stays literal text and GitHub's references are not links; tables
 * render, code blocks have Copy, and incomplete Markdown at the end of the text (it may still be
 * streaming) reads as it will once complete. Parsing is a function of the text alone.
 */
data class MdFlavor(
    /** Raw HTML tags and comments show as literal text instead of being dropped. */
    val htmlAsText: Boolean = false,
    /** GitHub's @mention and #123 links. */
    val githubRefs: Boolean = true,
    val tables: Boolean = false,
    /** Incomplete Markdown at the end of the text is read for streaming (mux-ai.md "Replies"). */
    val partial: Boolean = false,
    /** A Copy button on code blocks. */
    val codeCopy: Boolean = false,
) {
    companion object {
        val GitHub = MdFlavor()
        val Assistant = MdFlavor(htmlAsText = true, githubRefs = false, tables = true, partial = true, codeCopy = true)
    }
}

/** A table column's alignment, from its separator cell (`:--`, `:-:`, `--:`). */
enum class MdAlign { Start, Center, End }

/** One block of a markdown body. */
sealed class MdBlock {
    data class Paragraph(val text: String) : MdBlock()
    data class Heading(val level: Int, val text: String) : MdBlock()
    data class Code(val lang: String, val text: String) : MdBlock()
    data class Quote(val text: String) : MdBlock()
    /** A list item; [task] is null for a plain item, else whether its box is ticked. */
    data class ListItem(val ordered: Boolean, val number: Int, val text: String, val task: Boolean?, val depth: Int) : MdBlock()
    data object Rule : MdBlock()
    /** A table; every row has as many cells as [header]. */
    data class Table(val header: List<String>, val align: List<MdAlign>, val rows: List<List<String>>) : MdBlock()
}

private val htmlComment = Regex("(?s)<!--.*?-->")
private val headingRe = Regex("^(#{1,6})\\s+(.*?)\\s*#*\\s*$")
private val bulletRe = Regex("^(\\s*)([-*+])\\s+(.*)$")
private val orderedRe = Regex("^(\\s*)(\\d{1,9})[.)]\\s+(.*)$")
private val taskRe = Regex("^\\[([ xX])]\\s+(.*)$")
private val ruleRe = Regex("^\\s{0,3}([-*_])(\\s*\\1){2,}\\s*$")
private val tagRe = Regex("</?[a-zA-Z][^>]*>")
/** A line holding only the start of a block marker, still waiting for its text. */
private val pendingMarkerRe = Regex("^\\s*(#{1,6}|[-*+]|\\d{1,9}[.)]|`{1,2}|~{1,2}|>|[-*_]{2})\\s*$")
private val pendingFenceRe = Regex("^\\s*(`{1,2}|~{1,2})\\s*$")
private val tableDelimRe = Regex("^\\s*\\|?\\s*:?-+:?\\s*(\\|\\s*:?-+:?\\s*)*\\|?\\s*$")
/** The start of a table's separator row, still streaming. */
private val partialDelimRe = Regex("^\\s*\\|[\\s:|-]*$")
/** A link or image at the end of the text whose address has not closed yet: `[label` or `[label](http…`. */
private val partialLinkRe = Regex("!?\\[([^\\]\\n]*)(?:]\\([^)\\s]*)?$")

/** The cells of a table row, without its outer pipes; `\|` is a literal pipe. */
internal fun tableCells(line: String): List<String> {
    var t = line.trim()
    if (t.startsWith("|")) t = t.drop(1)
    if (t.endsWith("|") && !t.endsWith("\\|")) t = t.dropLast(1)
    val cells = mutableListOf<String>()
    val cell = StringBuilder()
    var i = 0
    while (i < t.length) {
        val c = t[i]
        if (c == '\\' && t.getOrNull(i + 1) == '|') { cell.append('|'); i += 2; continue }
        if (c == '|') { cells += cell.toString().trim(); cell.clear() } else cell.append(c)
        i++
    }
    cells += cell.toString().trim()
    return cells
}

private fun tableAlign(delim: String, columns: Int): List<MdAlign> {
    val cells = tableCells(delim)
    return List(columns) { i ->
        val c = cells.getOrNull(i).orEmpty()
        when {
            c.startsWith(":") && c.endsWith(":") && c.length > 1 -> MdAlign.Center
            c.endsWith(":") -> MdAlign.End
            else -> MdAlign.Start
        }
    }
}

/** Whether the text before the last line leaves a code fence open. */
private fun fenceOpen(lines: List<String>): Boolean {
    var open: String? = null
    for (l in lines) {
        val t = l.trim()
        if (open == null && (t.startsWith("```") || t.startsWith("~~~"))) open = t.take(3)
        else if (open != null && t.startsWith(open)) open = null
    }
    return open != null
}

/**
 * [text] with its unclosed inline Markdown closed at its end, for the last block of a reply that
 * may still be streaming (mux-ai.md "Replies"): a link whose address has not closed shows its label,
 * an open code span, emphasis or strikethrough runs to the end, and a marker with nothing after it
 * yet is dropped. Closers are joined by a zero-width space so the inline parser pairs them.
 */
internal fun closeInline(text: String): String {
    var s = text
    // A lone `~` at the end may be the start of `~~`.
    if (s.endsWith("~") && !s.endsWith("~~")) s = s.dropLast(1).trimEnd()
    partialLinkRe.find(s)?.let { m ->
        // Not when the bracket sits inside a code span.
        if (s.substring(0, m.range.first).count { it == '`' } % 2 == 0) s = s.substring(0, m.range.first) + m.groupValues[1]
    }
    val open = ArrayList<Pair<String, Int>>()
    var i = 0
    scan@ while (i < s.length) {
        val c = s[i]
        when {
            c == '\\' -> { i += 2; continue@scan }
            c == '`' -> {
                var n = 0
                while (i + n < s.length && s[i + n] == '`') n++
                val run = "`".repeat(n)
                val close = s.indexOf(run, i + n)
                if (close < 0) { open += run to i; break@scan }
                i = close + n
                continue@scan
            }
        }
        if (c == ']' && s.getOrNull(i + 1) == '(') {
            val close = s.indexOf(')', i + 2)
            if (close >= 0) {
                i = close + 1
                continue
            }
        }
        val two = if (i + 1 < s.length) s.substring(i, i + 2) else ""
        if (two == "**" || two == "__" || two == "~~") {
            val prev = s.getOrNull(i - 1)
            if (open.lastOrNull()?.first == two) open.removeAt(open.lastIndex)
            else if (two != "__" || prev == null || !prev.isLetterOrDigit()) open += two to i
            i += 2
            continue
        }
        if (c == '*' || c == '_') {
            val prev = s.getOrNull(i - 1)
            val next = s.getOrNull(i + 1)
            val closes = open.lastOrNull()?.first == c.toString() && prev != null && !prev.isWhitespace() &&
                (c == '*' || next == null || !next.isLetterOrDigit())
            val opens = (prev == null || !(prev.isLetterOrDigit() || prev == '_' || prev == '*')) && (next == null || !next.isWhitespace())
            if (closes) open.removeAt(open.lastIndex) else if (opens) open += c.toString() to i
        }
        i++
    }
    if (open.isEmpty()) return s
    // The first character of a closing `**` or `~~` that has not fully arrived waits for the rest.
    val top = open.last()
    if (top.first.length == 2 && top.first[0] != '`' && s.endsWith(top.first[0]) && s.length - 1 > top.second + 2) s = s.dropLast(1)
    val closers = mutableListOf<String>()
    for ((marker, at) in open.asReversed()) {
        if (s.substring(at + marker.length).isBlank()) {
            // Nothing after the marker yet: it shows nothing.
            s = s.substring(0, at).trimEnd()
            closers.clear()
        } else closers += marker
    }
    if (closers.isEmpty()) return s
    return s.trimEnd() + closers.joinToString("\u200B")
}

/** Splits a markdown body into blocks. */
fun parseMarkdown(body: String, flavor: MdFlavor = MdFlavor.GitHub): List<MdBlock> {
    val out = mutableListOf<MdBlock>()
    val normalized = body.replace("\r\n", "\n")
    val lines = (if (flavor.htmlAsText) normalized else normalized.replace(htmlComment, "")).split("\n").toMutableList()
    if (flavor.partial && lines.isNotEmpty()) {
        // A last line holding only the start of a block marker waits for its text; inside an open
        // code fence, only a closing fence's first backticks do.
        val last = lines.last()
        val inFence = fenceOpen(lines.dropLast(1))
        if (if (inFence) pendingFenceRe.matches(last) else pendingMarkerRe.matches(last)) lines.removeAt(lines.lastIndex)
    }
    var i = 0
    val para = StringBuilder()
    var inItem = false
    fun flush() {
        val t = para.toString().trim()
        if (t.isNotEmpty()) out += MdBlock.Paragraph(t)
        para.clear()
    }
    fun tableStart(at: Int): Boolean {
        if (!flavor.tables) return false
        val line = lines[at]
        if ('|' !in line) return false
        val next = lines.getOrNull(at + 1)
        if (next != null && tableDelimRe.matches(next) && (line.trim().startsWith("|") || '|' in next)) return true
        // Streaming: a header row, perhaps with the start of its separator, ends the text.
        return flavor.partial && line.trim().startsWith("|") &&
            (at == lines.lastIndex || at + 1 == lines.lastIndex && next != null && partialDelimRe.matches(next))
    }
    while (i < lines.size) {
        val line = lines[i]
        val t = line.trim()
        val wasItem = inItem
        inItem = false
        when {
            t.startsWith("```") || t.startsWith("~~~") -> {
                flush()
                val fence = t.take(3)
                val lang = t.drop(3).trim()
                val code = StringBuilder()
                i++
                while (i < lines.size && !lines[i].trim().startsWith(fence)) {
                    if (code.isNotEmpty()) code.append('\n')
                    code.append(lines[i])
                    i++
                }
                out += MdBlock.Code(lang, code.toString())
            }
            t.isEmpty() -> flush()
            headingRe.matches(t) -> {
                flush()
                val m = headingRe.find(t)!!
                out += MdBlock.Heading(m.groupValues[1].length, m.groupValues[2])
            }
            tableStart(i) -> {
                flush()
                val header = tableCells(line)
                var j = i + 1
                val next = lines.getOrNull(j)
                val align = if (next != null && tableDelimRe.matches(next)) {
                    j++
                    tableAlign(next, header.size)
                } else {
                    if (next != null) j++
                    List(header.size) { MdAlign.Start }
                }
                val rows = mutableListOf<List<String>>()
                while (j < lines.size && lines[j].isNotBlank() && '|' in lines[j]) {
                    val cells = tableCells(lines[j])
                    rows += List(header.size) { k -> cells.getOrElse(k) { "" } }
                    j++
                }
                out += MdBlock.Table(header, align, rows)
                i = j
                continue
            }
            ruleRe.matches(line) -> { flush(); out += MdBlock.Rule }
            t.startsWith(">") -> {
                flush()
                val quote = StringBuilder()
                while (i < lines.size && lines[i].trim().startsWith(">")) {
                    if (quote.isNotEmpty()) quote.append('\n')
                    quote.append(lines[i].trim().removePrefix(">").removePrefix(" "))
                    i++
                }
                out += MdBlock.Quote(quote.toString())
                continue
            }
            bulletRe.matches(line) || orderedRe.matches(line) -> {
                flush()
                val b = bulletRe.find(line)
                val o = if (b == null) orderedRe.find(line) else null
                val indent = (b ?: o)!!.groupValues[1].length
                var text = (b ?: o)!!.groupValues[3]
                var task: Boolean? = null
                taskRe.find(text)?.let { task = it.groupValues[1] != " "; text = it.groupValues[2] }
                out += MdBlock.ListItem(ordered = o != null, number = o?.groupValues?.get(2)?.toIntOrNull() ?: 0, text = text,
                    task = task, depth = indent / 2)
                inItem = true
            }
            // An indented line right under a list item continues its text.
            wasItem && para.isEmpty() && line.startsWith("  ") -> {
                val item = out.last() as MdBlock.ListItem
                out[out.lastIndex] = item.copy(text = item.text + " " + t)
                inItem = true
            }
            else -> {
                if (para.isNotEmpty()) para.append('\n')
                para.append(t)
            }
        }
        i++
    }
    flush()
    if (flavor.partial) {
        // The last block may still be streaming: its open inline Markdown closes at the end.
        when (val b = out.lastOrNull()) {
            is MdBlock.Paragraph -> out[out.lastIndex] = b.copy(text = closeInline(b.text))
            is MdBlock.Heading -> out[out.lastIndex] = b.copy(text = closeInline(b.text))
            is MdBlock.ListItem -> out[out.lastIndex] = b.copy(text = closeInline(b.text))
            else -> {}
        }
    }
    return out
}

/** One run of inline text with its styles. */
data class MdSpan(val text: String, val bold: Boolean = false, val italic: Boolean = false, val code: Boolean = false,
    val strike: Boolean = false, val link: String? = null)

private val inlineRe = Regex(
    "(`+)(.+?)\\1" + // code
        "|!\\[([^\\]]*)]\\(([^)\\s]+)[^)]*\\)" + // image
        "|\\[([^\\]]+)]\\(([^)\\s]+)[^)]*\\)" + // link
        "|\\*\\*(.+?)\\*\\*|__(.+?)__" + // bold
        "|~~(.+?)~~" + // strike
        "|(?<![\\w*])\\*(?!\\s)(.+?)(?<!\\s)\\*(?![\\w*])|(?<!\\w)_(?!\\s)(.+?)(?<!\\s)_(?!\\w)" + // italic
        "|(https?://[^\\s<>()]+[^\\s<>().,;:!?'\"])" + // bare URL
        "|(?<![\\w/@])@([A-Za-z0-9](?:[A-Za-z0-9-]{0,38})(?:/[A-Za-z0-9_.-]+)?)" + // mention
        "|(?<![\\w&/#])#(\\d+)\\b", // issue reference
)

private fun safeUrl(url: String): String? =
    url.takeIf { it.startsWith("https://", ignoreCase = true) || it.startsWith("http://", ignoreCase = true) || it.startsWith("mailto:", ignoreCase = true) }

/**
 * Parses inline markdown into styled spans. [repo] ("owner/name") turns #123 into a link to that
 * repository's issue, where [flavor] has GitHub's references.
 */
fun parseInline(text: String, repo: String = "", base: MdSpan = MdSpan(""), flavor: MdFlavor = MdFlavor.GitHub): List<MdSpan> {
    val out = mutableListOf<MdSpan>()
    fun plain(s: String) {
        val cleaned = if (flavor.htmlAsText) s else s.replace(tagRe, "")
        if (cleaned.isNotEmpty()) out += base.copy(text = cleaned)
    }
    var at = 0
    for (m in inlineRe.findAll(text)) {
        plain(text.substring(at, m.range.first))
        val g = m.groupValues
        when {
            g[1].isNotEmpty() -> out += base.copy(text = g[2].trim(), code = true)
            g[4].isNotEmpty() -> out += base.copy(text = g[3].ifBlank { "image" }, italic = true, link = safeUrl(g[4]))
            g[6].isNotEmpty() -> out += parseInline(g[5], repo, base.copy(link = g[6].takeIf { flavor == MdFlavor.Assistant && isMuxLocalLink(it) } ?: safeUrl(g[6]) ?: base.link), flavor)
            g[7].isNotEmpty() || g[8].isNotEmpty() -> out += parseInline(g[7].ifEmpty { g[8] }, repo, base.copy(bold = true), flavor)
            g[9].isNotEmpty() -> out += parseInline(g[9], repo, base.copy(strike = true), flavor)
            g[10].isNotEmpty() || g[11].isNotEmpty() -> out += parseInline(g[10].ifEmpty { g[11] }, repo, base.copy(italic = true), flavor)
            g[12].isNotEmpty() -> out += base.copy(text = g[12], link = base.link ?: g[12])
            // Without GitHub's references, @name and #123 are plain text.
            !flavor.githubRefs -> out += base.copy(text = m.value)
            g[13].isNotEmpty() -> out += base.copy(text = "@" + g[13], bold = true,
                link = base.link ?: ("https://github.com/" + if ('/' in g[13]) "orgs/" + g[13].replace("/", "/teams/") else g[13]))
            g[14].isNotEmpty() -> out += base.copy(text = "#" + g[14],
                link = base.link ?: repo.takeIf { it.isNotBlank() }?.let { "https://github.com/$it/issues/${g[14]}" })
        }
        at = m.range.last + 1
    }
    plain(text.substring(at))
    return out
}

private val LinkBlue = Color(0xFF1A73E8)

/** Styled spans as an AnnotatedString whose links are [LINK_TAG] annotations for [LinkText] (links.md). */
fun spansToAnnotated(
    spans: List<MdSpan>, codeBg: Color, onMuxLocalLink: ((String) -> Unit)? = null,
): AnnotatedString = buildAnnotatedString {
    for (s in spans) {
        val style = SpanStyle(
            fontWeight = if (s.bold) FontWeight.SemiBold else null,
            fontStyle = if (s.italic) FontStyle.Italic else null,
            fontFamily = if (s.code) FontFamily.Monospace else null,
            background = if (s.code) codeBg else Color.Unspecified,
            textDecoration = if (s.strike) TextDecoration.LineThrough else null,
        )
        val link = s.link
        if (link != null && isMuxLocalScheme(link)) {
            if (onMuxLocalLink == null) withStyle(style) { append(s.text) }
            else withLink(LinkAnnotation.Clickable(link, TextLinkStyles(SpanStyle(color = LinkBlue))) {
                onMuxLocalLink(link)
            }) { withStyle(style) { append(s.text) } }
        } else if (link != null) {
            pushStringAnnotation(LINK_TAG, link)
            withStyle(style.merge(SpanStyle(color = LinkBlue))) { append(s.text) }
            pop()
        } else withStyle(style) { append(s.text) }
    }
}

/** The text of [body] without Markdown marks, for Copy text (mux-ai.md "Replies"). */
fun markdownPlainText(body: String, flavor: MdFlavor = MdFlavor.GitHub): String {
    fun inline(text: String) = parseInline(text, "", flavor = flavor).joinToString("") { it.text }
    val out = StringBuilder()
    var prev: MdBlock? = null
    for (b in parseMarkdown(body, flavor)) {
        if (prev != null) out.append(if (prev is MdBlock.ListItem && b is MdBlock.ListItem) "\n" else "\n\n")
        when (b) {
            is MdBlock.Paragraph -> out.append(inline(b.text))
            is MdBlock.Heading -> out.append(inline(b.text))
            is MdBlock.Code -> out.append(b.text)
            is MdBlock.Quote -> out.append(markdownPlainText(b.text, flavor))
            is MdBlock.ListItem -> {
                out.append("  ".repeat(b.depth))
                out.append(when {
                    b.task == true -> "☑ "
                    b.task == false -> "☐ "
                    b.ordered -> "${b.number}. "
                    else -> "• "
                })
                out.append(inline(b.text))
            }
            MdBlock.Rule -> out.append("———")
            is MdBlock.Table -> out.append((listOf(b.header) + b.rows).joinToString("\n") { row -> row.joinToString("\t") { inline(it) } })
        }
        prev = b
    }
    return out.toString().replace("\u200B", "")
}

/**
 * A markdown body as native blocks (github.md "Rendering", mux-ai.md "Replies"). [textStyle] is the
 * body text's style; null uses bodyMedium.
 */
@Composable
fun MarkdownView(
    body: String, repo: String, modifier: Modifier = Modifier,
    flavor: MdFlavor = MdFlavor.GitHub, textStyle: TextStyle? = null,
    onMuxLocalLink: ((String) -> Unit)? = null,
) {
    val blocks = remember(body, flavor) { parseMarkdown(body, flavor) }
    val codeBg = MaterialTheme.colorScheme.surfaceContainerHighest
    val openMuxLink by rememberUpdatedState(onMuxLocalLink)
    val bodyStyle = textStyle ?: MaterialTheme.typography.bodyMedium
    @Composable
    fun inline(text: String, style: TextStyle = bodyStyle) {
        val annotated = remember(text, repo, codeBg, flavor, onMuxLocalLink != null) {
            val open: ((String) -> Unit)? = if (onMuxLocalLink == null) null else { url -> openMuxLink?.invoke(url) }
            spansToAnnotated(parseInline(text, repo, flavor = flavor), codeBg, open)
        }
        LinkText(annotated, style = style)
    }
    Column(modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
        for (b in blocks) when (b) {
            is MdBlock.Paragraph -> inline(b.text)
            is MdBlock.Heading -> inline(b.text, when (b.level) {
                1 -> MaterialTheme.typography.titleMedium
                2 -> MaterialTheme.typography.titleSmall
                else -> MaterialTheme.typography.labelLarge
            })
            is MdBlock.Code -> Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(6.dp)).background(codeBg)) {
                if (flavor.codeCopy) {
                    val clipboard = LocalClipboardManager.current
                    Row(Modifier.fillMaxWidth().padding(start = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                        Text(b.lang, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            maxLines = 1, modifier = Modifier.weight(1f))
                        Text("Copy", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary,
                            modifier = Modifier.clickable(onClickLabel = "Copy code") { clipboard.setText(AnnotatedString(b.text)) }
                                .padding(horizontal = 8.dp, vertical = 4.dp))
                    }
                }
                Box(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState())
                    .padding(start = 8.dp, end = 8.dp, bottom = 8.dp, top = if (flavor.codeCopy) 0.dp else 8.dp)) {
                    Text(b.text, fontFamily = FontFamily.Monospace, fontSize = 12.sp, lineHeight = 16.sp, softWrap = false)
                }
            }
            is MdBlock.Quote -> {
                val bar = MaterialTheme.colorScheme.outlineVariant
                // The bar runs the quote's full height.
                Box(Modifier.drawBehind { drawRect(bar, size = Size(3.dp.toPx(), size.height)) }.padding(start = 11.dp)) {
                    MarkdownView(b.text, repo, flavor = flavor, textStyle = textStyle, onMuxLocalLink = onMuxLocalLink)
                }
            }
            is MdBlock.ListItem -> Row(Modifier.padding(start = (12 * b.depth).dp)) {
                val mark = when {
                    b.task == true -> "☑"
                    b.task == false -> "☐"
                    b.ordered -> "${b.number}."
                    else -> "•"
                }
                Text(mark, style = bodyStyle, modifier = Modifier.width(22.dp))
                inline(b.text)
            }
            MdBlock.Rule -> Box(Modifier.fillMaxWidth().height(1.dp).background(MaterialTheme.colorScheme.outlineVariant))
            is MdBlock.Table -> MdTableView(b) { text, bold ->
                inline(text, if (bold) bodyStyle.copy(fontWeight = FontWeight.SemiBold) else bodyStyle)
            }
        }
    }
}

/** Where a table's columns and rows fell at its last layout, for drawing its lines. */
private class MdTableGrid {
    var widths by mutableStateOf(IntArray(0))
    var heights by mutableStateOf(IntArray(0))
}

/**
 * A table with aligned columns, as wide as its widest cells (each at most 240 dp, wrapping past
 * that), scrolling horizontally when wider than its container (mux-ai.md "Replies").
 */
@Composable
private fun MdTableView(table: MdBlock.Table, cell: @Composable (text: String, header: Boolean) -> Unit) {
    val columns = table.header.size.coerceAtLeast(1)
    val rows = listOf(table.header) + table.rows
    val grid = remember { MdTableGrid() }
    val line = MaterialTheme.colorScheme.outlineVariant
    val headerBg = MaterialTheme.colorScheme.surfaceContainerHighest
    val maxCell = with(LocalDensity.current) { 240.dp.roundToPx() }
    Box(Modifier.horizontalScroll(rememberScrollState())) {
        Layout(
            content = {
                rows.forEachIndexed { r, cells ->
                    for (c in 0 until columns) {
                        Box(Modifier.padding(horizontal = 8.dp, vertical = 4.dp)) { cell(cells.getOrElse(c) { "" }, r == 0) }
                    }
                }
            },
            modifier = Modifier.drawBehind {
                val widths = grid.widths
                val heights = grid.heights
                if (heights.isEmpty()) return@drawBehind
                val stroke = 1.dp.toPx()
                drawRect(headerBg, size = Size(size.width, heights[0].toFloat()))
                var y = 0f
                for (h in heights) {
                    drawRect(line, topLeft = Offset(0f, y), size = Size(size.width, stroke))
                    y += h
                }
                drawRect(line, topLeft = Offset(0f, size.height - stroke), size = Size(size.width, stroke))
                var x = 0f
                for (w in widths) {
                    drawRect(line, topLeft = Offset(x, 0f), size = Size(stroke, size.height))
                    x += w
                }
                drawRect(line, topLeft = Offset(size.width - stroke, 0f), size = Size(stroke, size.height))
            },
        ) { measurables, _ ->
            val placeables = measurables.map { it.measure(Constraints(maxWidth = maxCell)) }
            val widths = IntArray(columns)
            val heights = IntArray(rows.size)
            placeables.forEachIndexed { k, p ->
                widths[k % columns] = maxOf(widths[k % columns], p.width)
                heights[k / columns] = maxOf(heights[k / columns], p.height)
            }
            grid.widths = widths
            grid.heights = heights
            layout(widths.sum(), heights.sum()) {
                var y = 0
                for (r in rows.indices) {
                    var x = 0
                    for (c in 0 until columns) {
                        val p = placeables[r * columns + c]
                        val dx = when (table.align.getOrElse(c) { MdAlign.Start }) {
                            MdAlign.Start -> 0
                            MdAlign.Center -> (widths[c] - p.width) / 2
                            MdAlign.End -> widths[c] - p.width
                        }
                        p.place(x + dx, y)
                        x += widths[c]
                    }
                    y += heights[r]
                }
            }
        }
    }
}
