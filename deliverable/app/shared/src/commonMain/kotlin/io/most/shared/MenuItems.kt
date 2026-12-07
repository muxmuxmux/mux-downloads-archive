package io.most.shared

import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.size
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.MenuDefaults
import androidx.compose.material3.MenuItemColors
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.unit.dp

// Menu items (views.md "Buttons"): every item of a dropdown menu starts with an icon, the app's own
// glyph for what it does; destructive items are in the error colour.

/** The leading icon of a menu item; a null [icon] keeps the icon column's space (an unchecked choice). */
fun menuIcon(icon: ImageVector?): @Composable () -> Unit = {
    if (icon != null) Icon(icon, contentDescription = null, modifier = Modifier.size(20.dp))
    else Spacer(Modifier.size(20.dp))
}

/** A choice's leading icon: a check while it is the current one. */
fun menuCheck(selected: Boolean): @Composable () -> Unit = menuIcon(if (selected) Glyphs.Check else null)

/** The error-coloured text and icon of a destructive item (Delete, Leave, Remove). */
@Composable
fun destructiveMenuColors(): MenuItemColors = MenuDefaults.itemColors(
    textColor = MaterialTheme.colorScheme.error,
    leadingIconColor = MaterialTheme.colorScheme.error,
)

/** A plain menu item: [icon], then [text]; [destructive] items are in the error colour. */
@Composable
fun MenuItem(text: String, icon: ImageVector?, onClick: () -> Unit, enabled: Boolean = true, destructive: Boolean = false) {
    DropdownMenuItem(text = { Text(text) }, onClick = onClick, enabled = enabled, leadingIcon = menuIcon(icon),
        colors = if (destructive) destructiveMenuColors() else MenuDefaults.itemColors())
}

/** The glyphs of menu actions that have none in [Glyphs]. 24×24, stroked like the rest. */
object MenuGlyphs {
    /** Incognito: a figure's brimmed hat over round glasses. */
    val Incognito: ImageVector = glyph("incognito") {
        stroked(1.8f) {
            moveTo(3f, 10.5f); lineTo(21f, 10.5f)
            moveTo(5.8f, 10.5f); lineTo(7.6f, 4.5f); lineTo(16.4f, 4.5f); lineTo(18.2f, 10.5f)
            circle(7.5f, 16f, 2.8f)
            circle(16.5f, 16f, 2.8f)
            moveTo(10.3f, 16f); curveTo(11.2f, 15f, 12.8f, 15f, 13.7f, 16f)
        }
    }

    /** Merge suggestions: two lines joining into one, with an arrowhead. */
    val Merge: ImageVector = glyph("merge") {
        stroked(1.8f) {
            moveTo(6f, 3.5f); lineTo(6f, 7.5f); curveTo(6f, 11.5f, 12f, 11.5f, 12f, 15.5f); lineTo(12f, 20.5f)
            moveTo(18f, 3.5f); lineTo(18f, 7.5f); curveTo(18f, 11.5f, 12f, 11.5f, 12f, 15.5f)
            moveTo(8.5f, 17.5f); lineTo(12f, 20.8f); lineTo(15.5f, 17.5f)
        }
    }

    /** Delete: a bin with a lid. */
    val Delete: ImageVector = glyph("delete") {
        stroked(1.8f) {
            moveTo(4f, 6.5f); lineTo(20f, 6.5f)
            moveTo(9.5f, 6.5f); lineTo(9.5f, 4f); lineTo(14.5f, 4f); lineTo(14.5f, 6.5f)
            moveTo(6f, 6.5f); lineTo(7f, 20f); lineTo(17f, 20f); lineTo(18f, 6.5f)
            moveTo(10f, 10.5f); lineTo(10f, 16f)
            moveTo(14f, 10.5f); lineTo(14f, 16f)
        }
    }

    /** Copy: two overlapping sheets. */
    val Copy: ImageVector = glyph("copy") {
        stroked(1.8f) {
            moveTo(8.5f, 8.5f); lineTo(19.5f, 8.5f); lineTo(19.5f, 20.5f); lineTo(8.5f, 20.5f); close()
            moveTo(15.5f, 8.5f); lineTo(15.5f, 3.5f); lineTo(4.5f, 3.5f); lineTo(4.5f, 15.5f); lineTo(8.5f, 15.5f)
        }
    }

    /** Share: three linked dots. */
    val Share: ImageVector = glyph("share") {
        stroked(1.8f) {
            moveTo(8f, 10.8f); lineTo(16f, 6.7f)
            moveTo(8f, 13.2f); lineTo(16f, 17.3f)
            circle(18f, 5.5f, 2.3f)
            circle(6f, 12f, 2.3f)
            circle(18f, 18.5f, 2.3f)
        }
    }

    /** Reply: an arrow curving back to the left. */
    val Reply: ImageVector = glyph("reply") {
        stroked(1.8f) {
            moveTo(9.5f, 5.5f); lineTo(3.5f, 11f); lineTo(9.5f, 16.5f)
            moveTo(3.5f, 11f); lineTo(14f, 11f)
            curveTo(17.6f, 11f, 20.5f, 13.9f, 20.5f, 17.5f); lineTo(20.5f, 19f)
        }
    }

    /** Reply all: Reply with a second arrowhead. */
    val ReplyAll: ImageVector = glyph("reply_all") {
        stroked(1.8f) {
            moveTo(7.5f, 6f); lineTo(2.5f, 11f); lineTo(7.5f, 16f)
            moveTo(12.5f, 6f); lineTo(7.5f, 11f); lineTo(12.5f, 16f)
            moveTo(7.5f, 11f); lineTo(15f, 11f)
            curveTo(18.3f, 11f, 21f, 13.7f, 21f, 17f); lineTo(21f, 19f)
        }
    }

    /** Forward: Reply mirrored. */
    val Forward: ImageVector = glyph("forward") {
        stroked(1.8f) {
            moveTo(14.5f, 5.5f); lineTo(20.5f, 11f); lineTo(14.5f, 16.5f)
            moveTo(20.5f, 11f); lineTo(10f, 11f)
            curveTo(6.4f, 11f, 3.5f, 13.9f, 3.5f, 17.5f); lineTo(3.5f, 19f)
        }
    }

    /** Edit: a pencil. */
    val Edit: ImageVector = glyph("edit") {
        stroked(1.8f) {
            moveTo(4f, 20f); lineTo(4.8f, 15.8f); lineTo(16f, 4.6f); lineTo(19.4f, 8f); lineTo(8.2f, 19.2f); close()
            moveTo(13.6f, 7f); lineTo(17f, 10.4f)
        }
    }

    /** Unmute: a bell. */
    val Bell: ImageVector = glyph("bell") {
        stroked(1.8f) {
            moveTo(6f, 16.5f); lineTo(6f, 11f)
            curveTo(6f, 7.7f, 8.7f, 5f, 12f, 5f)
            curveTo(15.3f, 5f, 18f, 7.7f, 18f, 11f)
            lineTo(18f, 16.5f); lineTo(19.5f, 18f); lineTo(4.5f, 18f); close()
            moveTo(10f, 20.5f); lineTo(14f, 20.5f)
        }
    }

    /** Info: an "i" in a circle. */
    val Info: ImageVector = glyph("info") {
        stroked(1.8f) {
            circle(12f, 12f, 8.5f)
            moveTo(12f, 11f); lineTo(12f, 16.5f)
            moveTo(12f, 7.8f); lineTo(12f, 7.9f)
        }
    }

    /** View raw data: angle brackets. */
    val Code: ImageVector = glyph("code") {
        stroked(1.8f) {
            moveTo(8.5f, 7f); lineTo(3.5f, 12f); lineTo(8.5f, 17f)
            moveTo(15.5f, 7f); lineTo(20.5f, 12f); lineTo(15.5f, 17f)
        }
    }

    /** Save: an arrow down into a tray. */
    val Download: ImageVector = glyph("download") {
        stroked(1.8f) {
            moveTo(12f, 3.5f); lineTo(12f, 15f)
            moveTo(7f, 10f); lineTo(12f, 15f); lineTo(17f, 10f)
            moveTo(4f, 16.5f); lineTo(4f, 20f); lineTo(20f, 20f); lineTo(20f, 16.5f)
        }
    }

    /** Star. */
    val Star: ImageVector = glyph("star") {
        stroked(1.8f) {
            moveTo(12f, 3.5f); lineTo(14.6f, 9f); lineTo(20.5f, 9.6f); lineTo(16f, 13.6f); lineTo(17.3f, 19.5f)
            lineTo(12f, 16.5f); lineTo(6.7f, 19.5f); lineTo(8f, 13.6f); lineTo(3.5f, 9.6f); lineTo(9.4f, 9f); close()
        }
    }

    /** Move to: a folder. */
    val Folder: ImageVector = glyph("folder") {
        stroked(1.8f) {
            moveTo(3.5f, 6f); lineTo(9.5f, 6f); lineTo(11.5f, 8f); lineTo(20.5f, 8f); lineTo(20.5f, 19f); lineTo(3.5f, 19f); close()
        }
    }

    /** Report spam: a flag. */
    val Flag: ImageVector = glyph("flag") {
        stroked(1.8f) {
            moveTo(5f, 21f); lineTo(5f, 4f)
            moveTo(5f, 4.5f); lineTo(19f, 4.5f); lineTo(16f, 9f); lineTo(19f, 13.5f); lineTo(5f, 13.5f)
        }
    }

    /** Refresh: a circular arrow. */
    val Refresh: ImageVector = glyph("refresh") {
        stroked(1.8f) {
            moveTo(19.5f, 12f)
            arcTo(7.5f, 7.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 17f, 6.4f)
            moveTo(17.5f, 3f); lineTo(17.5f, 7f); lineTo(13.5f, 7f)
        }
    }

    /** Why do I see this?: a question mark in a circle. */
    val Help: ImageVector = glyph("help") {
        stroked(1.8f) {
            circle(12f, 12f, 8.5f)
            moveTo(9.5f, 9.5f)
            curveTo(9.5f, 8f, 10.6f, 7f, 12f, 7f)
            curveTo(13.4f, 7f, 14.5f, 8f, 14.5f, 9.3f)
            curveTo(14.5f, 11.3f, 12f, 11.3f, 12f, 13.5f)
            moveTo(12f, 16.6f); lineTo(12f, 16.7f)
        }
    }

    /** Undo: an arrow turning back. */
    val Undo: ImageVector = glyph("undo") {
        stroked(1.8f) {
            moveTo(8f, 5f); lineTo(4f, 9f); lineTo(8f, 13f)
            moveTo(4f, 9f); lineTo(14.5f, 9f)
            curveTo(17.5f, 9f, 20f, 11.5f, 20f, 14.5f)
            curveTo(20f, 17.5f, 17.5f, 20f, 14.5f, 20f); lineTo(9f, 20f)
        }
    }

    /** Exclude, Remove: a struck-through circle. */
    val Block: ImageVector = glyph("block") {
        stroked(1.8f) {
            circle(12f, 12f, 8.5f)
            moveTo(6f, 6f); lineTo(18f, 18f)
        }
    }

    /** Move up. */
    val ArrowUp: ImageVector = glyph("arrow_up") {
        stroked(2f) {
            moveTo(12f, 19f); lineTo(12f, 5f)
            moveTo(6f, 11f); lineTo(12f, 5f); lineTo(18f, 11f)
        }
    }

    /** Move left, for a pin in the pin strip. */
    val ArrowLeft: ImageVector = glyph("arrow_left") {
        stroked(2f) {
            moveTo(19f, 12f); lineTo(5f, 12f)
            moveTo(11f, 6f); lineTo(5f, 12f); lineTo(11f, 18f)
        }
    }

    /** Move right, for a pin in the pin strip. */
    val ArrowRight: ImageVector = glyph("arrow_right") {
        stroked(2f) {
            moveTo(5f, 12f); lineTo(19f, 12f)
            moveTo(13f, 6f); lineTo(19f, 12f); lineTo(13f, 18f)
        }
    }

    /** Settings: a cog. */
    val Settings: ImageVector = glyph("settings") {
        stroked(1.8f) {
            circle(12f, 12f, 3f)
            for (i in 0 until 8) {
                val a = i * kotlin.math.PI / 4
                val c = kotlin.math.cos(a).toFloat()
                val s = kotlin.math.sin(a).toFloat()
                moveTo(12f + 6f * c, 12f + 6f * s); lineTo(12f + 8.8f * c, 12f + 8.8f * s)
            }
            circle(12f, 12f, 6f)
        }
    }

    /** A failed send: a warning triangle. */
    val Warning: ImageVector = glyph("warning") {
        stroked(1.8f) {
            moveTo(12f, 3.5f); lineTo(21f, 19.5f); lineTo(3f, 19.5f); close()
            moveTo(12f, 9.5f); lineTo(12f, 14f)
            moveTo(12f, 16.8f); lineTo(12f, 16.9f)
        }
    }

    /** Report email: an exclamation mark inside an outlined octagon. */
    val Report: ImageVector = glyph("report") {
        stroked(1.8f) {
            moveTo(8.5f, 3.5f); lineTo(15.5f, 3.5f); lineTo(20.5f, 8.5f); lineTo(20.5f, 15.5f)
            lineTo(15.5f, 20.5f); lineTo(8.5f, 20.5f); lineTo(3.5f, 15.5f); lineTo(3.5f, 8.5f); close()
            moveTo(12f, 7.8f); lineTo(12f, 12.9f)
            moveTo(12f, 16.2f); lineTo(12f, 16.3f)
        }
    }

    /** Leave, Unsubscribe: an arrow leaving a door. */
    val Leave: ImageVector = glyph("leave") {
        stroked(1.8f) {
            moveTo(10f, 4f); lineTo(4.5f, 4f); lineTo(4.5f, 20f); lineTo(10f, 20f)
            moveTo(9f, 12f); lineTo(20f, 12f)
            moveTo(16f, 8f); lineTo(20f, 12f); lineTo(16f, 16f)
        }
    }
}

/** A circle path of radius [r] around ([cx], [cy]). */
private fun androidx.compose.ui.graphics.vector.PathBuilder.circle(cx: Float, cy: Float, r: Float) {
    moveTo(cx - r, cy)
    arcTo(r, r, 0f, isMoreThanHalf = true, isPositiveArc = true, cx + r, cy)
    arcTo(r, r, 0f, isMoreThanHalf = true, isPositiveArc = true, cx - r, cy)
    close()
}
