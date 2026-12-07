package io.most.shared

import java.util.Locale

actual fun deviceLanguage(): String = Locale.getDefault().language
