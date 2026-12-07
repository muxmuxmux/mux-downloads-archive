// Generates the app's Baseline Profile on an emulator (android-release.md "Baseline Profile"):
//   ./gradlew -PmuxBaselineProfile :baselineprofile:connectedBenchmarkAndroidTest
// It installs only io.most.app.benchmark, a fresh account-less package, and drives the setup
// screen, the empty hub and Settings. Copy the pulled baseline-prof.txt to
// android/src/main/baseline-prof.txt.
plugins {
    id("com.android.test")
    kotlin("android")
}

android {
    namespace = "io.most.baselineprofile"
    compileSdk = 36

    defaultConfig {
        minSdk = 29
        targetSdk = 35
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        testInstrumentationRunnerArguments["androidx.benchmark.enabledRules"] = "BaselineProfile"
        testInstrumentationRunnerArguments["targetAppId"] = "io.most.app.benchmark"
    }

    buildTypes {
        create("benchmark") {
            isDebuggable = true
            signingConfig = signingConfigs.getByName("debug")
            matchingFallbacks += listOf("release")
        }
    }

    targetProjectPath = ":android"
    experimentalProperties["android.experimental.self-instrumenting"] = true

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

kotlin {
    compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) }
}

dependencies {
    implementation("androidx.test.ext:junit:1.2.1")
    implementation("androidx.test.uiautomator:uiautomator:2.3.0")
    implementation("androidx.benchmark:benchmark-macro-junit4:1.4.1")
}

// Only the benchmark variant has a target to drive.
androidComponents {
    beforeVariants { it.enable = it.buildType == "benchmark" }
}
