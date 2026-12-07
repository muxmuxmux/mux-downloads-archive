pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}
dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}
rootProject.name = "most"
include(":shared")
if (!providers.gradleProperty("muxDesktopOnly").isPresent) include(":android")
// The Baseline Profile generator, only when asked for (-PmuxBaselineProfile): it installs the
// separate io.most.app.benchmark package on an emulator, never the app itself.
if (providers.gradleProperty("muxBaselineProfile").isPresent) include(":baselineprofile")
if (!providers.gradleProperty("muxFdroid").map(String::toBooleanStrict).getOrElse(false)) {
    include(":desktop")
}
