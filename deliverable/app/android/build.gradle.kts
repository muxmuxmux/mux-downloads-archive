import java.net.URI
import java.security.MessageDigest
import java.util.Properties

plugins {
    id("com.android.application")
    kotlin("android")
    kotlin("plugin.serialization")
    kotlin("plugin.compose")
    id("com.mikepenz.aboutlibraries.plugin")
}

// Keep the two opt-in metadata entry points in Kotlin source and remove their stock class files.
val steamUpstream by configurations.creating {
    isCanBeConsumed = false
    isTransitive = false
}
val steamLibrary by tasks.registering(Jar::class) {
    archiveFileName.set("javasteam-1.8.0-most.jar")
    from({ zipTree(steamUpstream.singleFile) }) {
        exclude("META-INF/MANIFEST.MF")
        exclude("in/dragonbra/javasteam/steam/authentication/AuthSessionDetails*.class")
        exclude("in/dragonbra/javasteam/steam/handlers/steamuser/SteamUser*.class")
    }
}

// libmost.so is built by ../../scripts/build-core-android.sh into deliverable/build/core-android.
val fdroid = providers.gradleProperty("muxFdroid").map(String::toBooleanStrict).getOrElse(false)
val play = providers.gradleProperty("muxPlay").map(String::toBooleanStrict).getOrElse(false)
require(!play || !fdroid) { "muxPlay and muxFdroid are mutually exclusive" }
// The direct (sideload) edition is neither Play nor F-Droid; only it updates itself (apps.md "Direct Android updates").
val direct = !play && !fdroid
// Every build defaults to the current public release's version (android-release.md "Version codes").
val releaseVersionFile = Properties().apply {
    layout.projectDirectory.file("release-version.properties").asFile.inputStream().use { load(it) }
}
val coordinatedVersionCode = providers.gradleProperty("muxReleaseVersionCode").orNull
val playVersionCode = if (play) providers.gradleProperty("muxPlayVersionCode").orNull else null
require(coordinatedVersionCode == null || playVersionCode == null || coordinatedVersionCode == playVersionCode) {
    "The Play and coordinated release version codes must agree"
}
val releaseVersionCode = (coordinatedVersionCode ?: playVersionCode ?: if (play) "" else releaseVersionFile.getProperty("versionCode"))
    .toIntOrNull()?.takeIf { it in 1..2_100_000_000 } ?: error("Set the approved Android version code")
val releaseVersionName = providers.gradleProperty("muxReleaseVersionName").getOrElse(releaseVersionFile.getProperty("versionName"))
require(releaseVersionName.matches(Regex("[0-9]+\\.[0-9]+\\.[0-9]+"))) { "Use an Android release version such as 1.0.0" }
val coreDir = rootProject.file(if (fdroid) "../build/core-android-fdroid" else "../build/core-android")
if (fdroid) layout.buildDirectory.set(layout.projectDirectory.dir("build/fdroid"))
if (play) layout.buildDirectory.set(layout.projectDirectory.dir("build/play"))

// sherpa-onnx for friends' voices (talk-mode.md "Friends' voices"): the pinned release's Android JNI
// library, with ONNX Runtime linked in statically so it cannot clash with onnxruntime-android. The
// archive is downloaded once into build/third_party and checked against its SHA-256, like whisper.cpp.
// The F-Droid edition, which builds every native library from source, leaves it out.
val sherpaVersion = "2.0.3"
val sherpaSha256 = "fe4ccf7b36a0cb479724df2f1ba0b8fcf896c12118151ee7a25569565e2fbebb"
val thirdPartyDir = rootProject.file("../build/third_party")
val sherpaDir = thirdPartyDir.resolve("sherpa-onnx-$sherpaVersion")
val sherpaJniLibs by tasks.registering {
    val archive = thirdPartyDir.resolve("sherpa-onnx-v$sherpaVersion-android-static-link-onnxruntime.tar.bz2")
    val lib = sherpaDir.resolve("jniLibs/arm64-v8a/libsherpa-onnx-jni.so")
    inputs.property("sha256", sherpaSha256)
    outputs.file(lib)
    onlyIf { !fdroid }
    doLast {
        fun sha256(f: File): String = MessageDigest.getInstance("SHA-256").let { md ->
            f.inputStream().use { input ->
                val buf = ByteArray(1 shl 16)
                while (true) { val n = input.read(buf); if (n < 0) break; md.update(buf, 0, n) }
            }
            md.digest().joinToString("") { "%02x".format(it) }
        }
        if (!archive.exists() || sha256(archive) != sherpaSha256) {
            thirdPartyDir.mkdirs()
            val url = "https://github.com/k2-fsa/sherpa-onnx/releases/download/v$sherpaVersion/${archive.name}"
            val part = File(archive.path + ".part")
            URI(url).toURL().openStream().use { input -> part.outputStream().use { input.copyTo(it) } }
            val got = sha256(part)
            if (got != sherpaSha256) {
                part.delete()
                throw GradleException("sherpa-onnx download has SHA-256 $got, expected $sherpaSha256")
            }
            part.renameTo(archive)
        }
        copy {
            from(tarTree(resources.bzip2(archive))) { include("jniLibs/arm64-v8a/libsherpa-onnx-jni.so") }
            into(sherpaDir)
        }
        if (!lib.exists()) throw GradleException("$lib is missing from ${archive.name}")
    }
}
tasks.matching { it.name == "preBuild" }.configureEach { dependsOn(sherpaJniLibs) }

android {
    namespace = "io.most.app"
    compileSdk = 36

    defaultConfig {
        applicationId = if (play) "app.getmux" else "io.most.app"
        testInstrumentationRunner = providers.gradleProperty("muxTestInstrumentationRunner")
            .getOrElse("io.most.app.ProviderArchiveInstrumentation")
        minSdk = 29
        targetSdk = if (play) 36 else 35
        versionCode = releaseVersionCode
        versionName = releaseVersionName
        buildConfigField("boolean", "DIRECT_EDITION", direct.toString())
        ndk {
            abiFilters += "arm64-v8a"
        }
        externalNativeBuild {
            cmake {
                arguments += "-DMOST_CORE_DIR=${coreDir.absolutePath}"
                arguments += "-DMOST_THIRD_PARTY_DIR=${rootProject.file("../build/third_party").absolutePath}"
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
        }
        // The Baseline Profile generator's target: the release build as a separate package
        // (io.most.app.benchmark) with its own data, signed with the debug key, so it never
        // replaces or reads the installed app.
        create("benchmark") {
            initWith(getByName("release"))
            applicationIdSuffix = ".benchmark"
            signingConfig = signingConfigs.getByName("debug")
            matchingFallbacks += listOf("release")
            isDebuggable = false
            isProfileable = true
        }
    }

    externalNativeBuild {
        cmake {
            path = file("src/main/cpp/CMakeLists.txt")
            version = "3.22.1"
            if (fdroid) buildStagingDirectory = layout.projectDirectory.dir(".cxx/fdroid").asFile
            if (play) buildStagingDirectory = layout.projectDirectory.dir(".cxx/play").asFile
        }
    }
    ndkVersion = "27.1.12297006"

    sourceSets["main"].jniLibs.srcDirs(coreDir.resolve("jniLibs"))
    if (!fdroid) sourceSets["main"].jniLibs.srcDirs(sherpaDir.resolve("jniLibs"))
    if (play) sourceSets["release"].manifest.srcFile("src/play/AndroidManifest.xml")

    packaging {
        jniLibs {
            pickFirsts += "**/libmost.so"
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlin {
        compilerOptions {
            jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17)
        }
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
}

// The direct edition alone may install its own updates (REQUEST_INSTALL_PACKAGES, and on Android 12+
// without a prompt, UPDATE_PACKAGES_WITHOUT_USER_ACTION).
androidComponents {
    onVariants { variant ->
        if (direct) variant.sources.manifests.addStaticManifestFile("src/direct/AndroidManifest.xml")
    }
}

dependencies {
    implementation(project(":shared"))
    steamUpstream("in.dragonbra:javasteam:1.8.0")
    implementation(files(steamLibrary))
    implementation("com.google.protobuf:protobuf-java:4.31.1")
    implementation("com.google.zxing:core:3.5.3")
    implementation("com.squareup.okhttp3:okhttp:5.3.2")
    implementation("com.squareup.okhttp3:okhttp-coroutines:5.3.2")
    implementation("io.ktor:ktor-client-core:3.3.3")
    implementation("io.ktor:ktor-client-cio:3.3.3")
    implementation("io.ktor:ktor-client-websockets:3.3.3")
    implementation("org.apache.commons:commons-lang3:3.20.0")
    implementation("androidx.core:core-ktx:1.16.0")
    implementation("androidx.activity:activity-compose:1.10.1")
    // Installs src/main/baseline-prof.txt on sideloaded installs too (the Baseline Profile).
    implementation("androidx.profileinstaller:profileinstaller:1.4.1")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.9.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    testImplementation("junit:junit:4.13.2")
}

tasks.register("checkCoreLibrary") {
    doFirst {
        val lib = coreDir.resolve("jniLibs/arm64-v8a/libmost.so")
        if (!lib.exists()) {
            throw GradleException("Missing $lib. Run deliverable/scripts/build-core-android.sh${if (fdroid) " fdroid" else ""} first.")
        }
    }
}
tasks.matching { it.name == "preBuild" }.configureEach { dependsOn("checkCoreLibrary") }

// The open-source licences screen (views.md "About"). AboutLibraries reads the Maven metadata of the
// release runtime classpath (offline: no GitHub or SPDX lookups); gen-licenses.py merges it with the
// Go modules linked into libmost.so and the native, data and model entries of deliverable/licenses,
// into one gzipped JSON that ships as a Java resource of the APK.
aboutLibraries {
    offlineMode = true
    collect {
        fetchRemoteLicense = false
        fetchRemoteFunding = false
        includePlatform = false
        filterVariants.add("release")
    }
    export {
        outputFile = layout.buildDirectory.file("generated/aboutlibraries/android.json")
        variant = "release"
        prettyPrint = false
        excludeFields.addAll("developers", "funding", "description", "organization")
    }
}

val licensesDir = layout.buildDirectory.dir("generated/licenses")
val deliverableDir = rootProject.file("..")
val generateLicenses = tasks.register<Exec>("generateLicenses") {
    dependsOn("exportLibraryDefinitions")
    val androidJson = layout.buildDirectory.file("generated/aboutlibraries/android.json")
    inputs.file(androidJson)
    inputs.property("fdroid", fdroid)
    inputs.files(
        deliverableDir.resolve("core/go.mod"), deliverableDir.resolve("core/go.sum"),
        deliverableDir.resolve("deps.lock"), deliverableDir.resolve("scripts/gen-licenses.py"),
        deliverableDir.resolve("NOTICE"), deliverableDir.resolve("LICENSE"),
    )
    inputs.dir(deliverableDir.resolve("licenses"))
    outputs.dir(licensesDir)
    commandLine(
        "python3", deliverableDir.resolve("scripts/gen-licenses.py").absolutePath,
        "--android", androidJson.get().asFile.absolutePath,
        "--out", licensesDir.get().file("most-licenses.json.gz").asFile.absolutePath,
    )
    if (fdroid) args("--fdroid") else args("--notice", deliverableDir.resolve("NOTICE").absolutePath)
}
android.sourceSets["main"].resources.srcDir(licensesDir)
tasks.matching { it.name == "preBuild" }.configureEach { dependsOn(generateLicenses) }
