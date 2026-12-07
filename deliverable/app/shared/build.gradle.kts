plugins {
    kotlin("multiplatform")
    kotlin("plugin.serialization")
    kotlin("plugin.compose")
    id("org.jetbrains.compose")
    id("com.android.library")
}

val fdroid = providers.gradleProperty("muxFdroid").map(String::toBooleanStrict).getOrElse(false)
val emailSanitizer = "com.googlecode.owasp-java-html-sanitizer:owasp-java-html-sanitizer:20261110.1"
val edition = if (fdroid) "androidFdroid" else "androidStandard"
if (fdroid) layout.buildDirectory.set(layout.projectDirectory.dir("build/fdroid"))

kotlin {
    if (!fdroid) jvm("desktop") {
        compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) }
    }

    androidTarget {
        compilerOptions {
            jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17)
        }
    }

    sourceSets {
        commonMain.dependencies {
            api(compose.runtime)
            api(compose.foundation)
            api(compose.material3)
            api(compose.ui)
            implementation(compose.components.resources)
            api("org.jetbrains.kotlinx:kotlinx-serialization-json:1.9.0")
            api("org.jetbrains.kotlinx:kotlinx-coroutines-core:1.10.2")
            // Lottie stickers and animated custom emoji (chat-networks.md "Animated emoji and
            // stickers"). 2.0.2 is the last release built for Compose 1.9 and Kotlin 2.1.
            implementation("io.github.alexzhirkevich:compottie:2.0.2")
        }
        commonTest.dependencies {
            implementation(kotlin("test"))
            implementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.10.2")
        }
        androidMain {
            kotlin.srcDir("src/$edition/kotlin")
            kotlin.srcDir("src/jvmShared/kotlin")
        }
        if (!fdroid) named("desktopMain") {
            kotlin.srcDir("src/jvmShared/kotlin")
            resources.srcDir("src/androidStandard/resources")
            dependencies {
                implementation("com.google.zxing:core:3.5.3")
                implementation(emailSanitizer)
            }
        }
        if (!fdroid) named("desktopTest") {
            dependencies { runtimeOnly(compose.desktop.currentOs) }
        }
        if (fdroid) androidUnitTest {
            kotlin.srcDir("src/androidFdroidTest/kotlin")
        }
        androidMain.dependencies {
            implementation("androidx.activity:activity-compose:1.10.1")
            implementation("androidx.webkit:webkit:1.14.0")
            // Links open in Chrome Custom Tabs (links.md "Tap and long-press").
            implementation("androidx.browser:browser:1.10.0")
            // Email HTML sanitizer (email.md, Rendering).
            implementation(emailSanitizer)
            // OPUS-MT (Mongolian) on ONNX Runtime.
            implementation("com.microsoft.onnxruntime:onnxruntime-android:1.32.0")
            implementation("androidx.camera:camera-camera2:1.4.2")
            implementation("androidx.camera:camera-lifecycle:1.4.2")
            implementation("androidx.camera:camera-view:1.4.2")
            implementation("androidx.lifecycle:lifecycle-runtime-compose:2.9.4")
            implementation("com.google.zxing:core:3.5.3")
        }
    }
}

compose.resources {
    packageOfResClass = "io.most.shared.resources"
}

if (!fdroid) apply(from = "android-standard-dependencies.gradle.kts")

// The git commit the About page shows (views.md "About"); empty outside a git checkout.
val gitCommit: String = runCatching {
    providers.exec {
        commandLine("git", "rev-parse", "--short=7", "HEAD")
        workingDir = rootProject.projectDir
        isIgnoreExitValue = true
    }.standardOutput.asText.get().trim()
}.getOrDefault("")

android {
    namespace = "io.most.shared"
    sourceSets["main"].resources.srcDirs("src/$edition/resources", "src/commonMain/resources")
    compileSdk = 36
    defaultConfig {
        minSdk = 29
        buildConfigField("boolean", "FDROID", fdroid.toString())
        buildConfigField("String", "GIT_COMMIT", "\"$gitCommit\"")
    }
    buildFeatures {
        buildConfig = true
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    // The navigation tests run Compose's runtime headless; its tracing calls android.os.Trace.
    testOptions {
        unitTests.isReturnDefaultValues = true
    }
}
