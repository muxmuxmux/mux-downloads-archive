plugins {
    id("com.android.application") version "8.13.0" apply false
    id("com.android.library") version "8.13.0" apply false
    id("com.android.test") version "8.13.0" apply false
    kotlin("multiplatform") version "2.2.21" apply false
    kotlin("android") version "2.2.21" apply false
    kotlin("jvm") version "2.2.21" apply false
    kotlin("plugin.serialization") version "2.2.21" apply false
    kotlin("plugin.compose") version "2.2.21" apply false
    id("org.jetbrains.compose") version "1.9.3" apply false
    // The open-source licences screen's Android libraries (views.md "About"): build time only.
    id("com.mikepenz.aboutlibraries.plugin") version "13.1.0" apply false
}
