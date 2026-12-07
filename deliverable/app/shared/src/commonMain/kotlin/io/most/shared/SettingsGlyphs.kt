package io.most.shared

import androidx.compose.ui.graphics.vector.ImageVector

// The icons of Settings' groups (views.md "Settings"), drawn like the other glyphs on a 24×24 grid.

object SettingsGlyphs {
    /** Accounts: two linked rings. */
    val Accounts: ImageVector = glyph("settings_accounts") {
        stroked(1.8f) {
            moveTo(10f, 14f); lineTo(14f, 10f)
            moveTo(9f, 7.5f); lineTo(10.8f, 5.7f)
            curveTo(12.6f, 3.9f, 15.4f, 3.9f, 17.2f, 5.7f); lineTo(18.3f, 6.8f)
            curveTo(20.1f, 8.6f, 20.1f, 11.4f, 18.3f, 13.2f); lineTo(16.5f, 15f)
            moveTo(15f, 16.5f); lineTo(13.2f, 18.3f)
            curveTo(11.4f, 20.1f, 8.6f, 20.1f, 6.8f, 18.3f); lineTo(5.7f, 17.2f)
            curveTo(3.9f, 15.4f, 3.9f, 12.6f, 5.7f, 10.8f); lineTo(7.5f, 9f)
        }
    }

    /** Notifications: a bell. */
    val Bell: ImageVector = glyph("settings_bell") {
        stroked(1.8f) {
            moveTo(6f, 16.5f); lineTo(6f, 11f)
            curveTo(6f, 7.7f, 8.7f, 5f, 12f, 5f)
            curveTo(15.3f, 5f, 18f, 7.7f, 18f, 11f)
            lineTo(18f, 16.5f); lineTo(19.5f, 18f); lineTo(4.5f, 18f); close()
            moveTo(10f, 20.5f); lineTo(14f, 20.5f)
            moveTo(12f, 3f); lineTo(12f, 5f)
        }
    }

    /** Messaging: a speech bubble with lines of text. */
    val Chat: ImageVector = glyph("settings_chat") {
        stroked(1.8f) {
            moveTo(4f, 5.5f); lineTo(20f, 5.5f); lineTo(20f, 16f); lineTo(10f, 16f); lineTo(6f, 19.5f); lineTo(6f, 16f)
            lineTo(4f, 16f); close()
            moveTo(8f, 9.5f); lineTo(16f, 9.5f)
            moveTo(8f, 12.5f); lineTo(13f, 12.5f)
        }
    }

    /** Graph: three linked nodes. */
    val Graph: ImageVector = glyph("settings_graph") {
        stroked(1.8f) {
            moveTo(7f, 4f); arcTo(2.5f, 2.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 7f, 9f)
            arcTo(2.5f, 2.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 7f, 4f); close()
            moveTo(17f, 8f); arcTo(2.5f, 2.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 17f, 13f)
            arcTo(2.5f, 2.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 17f, 8f); close()
            moveTo(9f, 15f); arcTo(2.5f, 2.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 9f, 20f)
            arcTo(2.5f, 2.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 9f, 15f); close()
            moveTo(9.3f, 7.3f); lineTo(14.7f, 9.7f)
            moveTo(15.2f, 12.3f); lineTo(10.8f, 16f)
            moveTo(7.4f, 9f); lineTo(8.6f, 15f)
        }
    }

    /** Privacy & security: a shield. */
    val Shield: ImageVector = glyph("settings_shield") {
        stroked(1.8f) {
            moveTo(12f, 3.5f); lineTo(19f, 6f); lineTo(19f, 11.5f)
            curveTo(19f, 15.6f, 16f, 18.9f, 12f, 20.5f)
            curveTo(8f, 18.9f, 5f, 15.6f, 5f, 11.5f)
            lineTo(5f, 6f); close()
            moveTo(9f, 12f); lineTo(11.2f, 14.2f); lineTo(15f, 10f)
        }
    }

    /** Battery & background: a battery with a charge level. */
    val Battery: ImageVector = glyph("settings_battery") {
        stroked(1.8f) {
            moveTo(3.5f, 7.5f); lineTo(18f, 7.5f); lineTo(18f, 16.5f); lineTo(3.5f, 16.5f); close()
            moveTo(20.5f, 10.5f); lineTo(20.5f, 13.5f)
        }
        filled { moveTo(5.5f, 9.5f); lineTo(12f, 9.5f); lineTo(12f, 14.5f); lineTo(5.5f, 14.5f); close() }
    }

    /** Appearance: a painter's palette. */
    val Palette: ImageVector = glyph("settings_palette") {
        stroked(1.8f) {
            moveTo(12f, 3.5f)
            curveTo(7.3f, 3.5f, 3.5f, 7.3f, 3.5f, 12f)
            curveTo(3.5f, 16.7f, 7.3f, 20.5f, 12f, 20.5f)
            curveTo(13.2f, 20.5f, 13.6f, 19.6f, 13f, 18.6f)
            curveTo(12.3f, 17.4f, 13f, 16f, 14.5f, 16f)
            lineTo(16.5f, 16f)
            curveTo(18.7f, 16f, 20.5f, 14.2f, 20.5f, 12f)
            curveTo(20.5f, 7.3f, 16.7f, 3.5f, 12f, 3.5f); close()
        }
        filled {
            moveTo(8f, 10.5f); arcTo(1.3f, 1.3f, 0f, isMoreThanHalf = true, isPositiveArc = true, 8f, 13.1f)
            arcTo(1.3f, 1.3f, 0f, isMoreThanHalf = true, isPositiveArc = true, 8f, 10.5f); close()
            moveTo(11f, 6.5f); arcTo(1.3f, 1.3f, 0f, isMoreThanHalf = true, isPositiveArc = true, 11f, 9.1f)
            arcTo(1.3f, 1.3f, 0f, isMoreThanHalf = true, isPositiveArc = true, 11f, 6.5f); close()
            moveTo(15.5f, 8f); arcTo(1.3f, 1.3f, 0f, isMoreThanHalf = true, isPositiveArc = true, 15.5f, 10.6f)
            arcTo(1.3f, 1.3f, 0f, isMoreThanHalf = true, isPositiveArc = true, 15.5f, 8f); close()
        }
    }

    /** Logs: a page with lines. */
    val Logs: ImageVector = glyph("settings_logs") {
        stroked(1.8f) {
            moveTo(6f, 3.5f); lineTo(14f, 3.5f); lineTo(18f, 7.5f); lineTo(18f, 20.5f); lineTo(6f, 20.5f); close()
            moveTo(14f, 3.5f); lineTo(14f, 7.5f); lineTo(18f, 7.5f)
            moveTo(9f, 11.5f); lineTo(15f, 11.5f)
            moveTo(9f, 14.5f); lineTo(15f, 14.5f)
            moveTo(9f, 17.5f); lineTo(13f, 17.5f)
        }
    }

    /** About: an i in a circle. */
    val Info: ImageVector = glyph("settings_info") {
        stroked(1.8f) {
            moveTo(12f, 3.5f)
            arcTo(8.5f, 8.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 12f, 20.5f)
            arcTo(8.5f, 8.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 12f, 3.5f); close()
            moveTo(12f, 11f); lineTo(12f, 16.5f)
            moveTo(12f, 7.8f); lineTo(12f, 8f)
        }
    }

    /** One-time codes: a key. */
    val Key: ImageVector = glyph("settings_key") {
        stroked(1.8f) {
            moveTo(8f, 9f); arcTo(3.5f, 3.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 8f, 16f)
            arcTo(3.5f, 3.5f, 0f, isMoreThanHalf = true, isPositiveArc = true, 8f, 9f); close()
            moveTo(11.5f, 12.5f); lineTo(20f, 12.5f); lineTo(20f, 15.5f)
            moveTo(17f, 12.5f); lineTo(17f, 15f)
        }
    }

    /** A row that opens another page. */
    val Chevron: ImageVector = glyph("settings_chevron") {
        stroked(2f) { moveTo(9.5f, 6f); lineTo(15.5f, 12f); lineTo(9.5f, 18f) }
    }

    /** A shortcut to a setting whose home is elsewhere. */
    val Shortcut: ImageVector = glyph("settings_shortcut") {
        stroked(1.8f) {
            moveTo(7f, 17f); lineTo(17f, 7f)
            moveTo(9f, 7f); lineTo(17f, 7f); lineTo(17f, 15f)
        }
    }
}

/** The icon of a Settings page: its own, or its group's. */
fun settingsIcon(s: SettingsSection): ImageVector = when (s) {
    SettingsSection.Accounts -> SettingsGlyphs.Accounts
    SettingsSection.MuxAI -> Glyphs.Talk
    SettingsSection.McpServer -> McpGlyphs.Server
    SettingsSection.AccountsGlobal -> MenuGlyphs.Settings
    SettingsSection.Notifications -> SettingsGlyphs.Bell
    SettingsSection.Messaging -> SettingsGlyphs.Chat
    SettingsSection.Contacts -> Glyphs.Group
    SettingsSection.Profiles -> Glyphs.Layers
    SettingsSection.Graph -> SettingsGlyphs.Graph
    SettingsSection.Storage -> Glyphs.Layers
    SettingsSection.Tracking -> Glyphs.Parcel
    SettingsSection.Privacy -> SettingsGlyphs.Shield
    SettingsSection.Battery -> SettingsGlyphs.Battery
    SettingsSection.Appearance -> SettingsGlyphs.Palette
    SettingsSection.Developer -> MenuGlyphs.Settings
    SettingsSection.Logs -> SettingsGlyphs.Logs
    SettingsSection.Performance -> SettingsGlyphs.Logs
    SettingsSection.About -> SettingsGlyphs.Info
    SettingsSection.Codes -> SettingsGlyphs.Key
    SettingsSection.Replies -> SettingsGlyphs.Chat
    SettingsSection.GooglePhotos -> Glyphs.Group
    SettingsSection.MyAddresses -> Glyphs.Group
    SettingsSection.HiddenPeople -> Glyphs.EyeOff
    SettingsSection.GraphHistory -> SettingsGlyphs.Graph
}
