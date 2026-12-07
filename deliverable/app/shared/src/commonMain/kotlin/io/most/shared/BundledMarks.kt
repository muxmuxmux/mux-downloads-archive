package io.most.shared

import androidx.compose.ui.graphics.ImageBitmap

/**
 * A bitmap network mark bundled unaltered with the app (views.md "Network branding"), by name
 * (marks/<name>.png in the platform's resources), or null where the platform has none. Only the
 * colour icons draw it; the one-colour icons keep the app's own glyph.
 */
expect fun bundledMark(name: String): ImageBitmap?
