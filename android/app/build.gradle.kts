import java.io.File

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

val repoRoot = rootDir.parentFile
val magSoProp = (findProperty("aisMagLibrary") as String?)?.takeIf { it.isNotBlank() }
    ?: File(repoRoot, ".work/android-mag/libais-1.0.0-arm64.so").takeIf { it.isFile }?.absolutePath
val magAbiProp = (findProperty("aisMagAbi") as String?)?.takeIf { it.isNotBlank() } ?: "arm64-v8a"
val versionCodeProp = (findProperty("aisVersionCode") as String?)?.toIntOrNull() ?: 12
val versionNameProp = (findProperty("aisVersionName") as String?)?.takeIf { it.isNotBlank() } ?: "1.0.0"
val sharedKeystore = File(repoRoot, ".work/android/debug.jks")

val stageNativeAndAssets by tasks.registering {
    doLast {
        val jniOut = file("build/generated/aisJniLibs/$magAbiProp")
        jniOut.deleteRecursively()
        jniOut.mkdirs()
        if (magSoProp != null && File(magSoProp).isFile) {
            File(magSoProp).copyTo(File(jniOut, "libais.so"), overwrite = true)
        }
        val assetsOut = file("build/generated/aisAssets")
        assetsOut.mkdirs()
        val licenseFile = File(repoRoot, "internal/receive/LICENSE-upstream.txt")
        if (licenseFile.isFile) {
            licenseFile.copyTo(File(assetsOut, "LICENSE-upstream.txt"), overwrite = true)
        }
        val legacySrcRoot = File(rootDir, "src")
        val legacyOut = file("build/generated/aisLegacyJava")
        legacyOut.deleteRecursively()
        if (legacySrcRoot.isDirectory) {
            legacySrcRoot.walkTopDown()
                .filter { it.isFile && it.extension == "java" && it.name != "MainActivity.java" }
                .forEach { srcFile ->
                    val rel = srcFile.relativeTo(legacySrcRoot)
                    val dest = File(legacyOut, rel.path)
                    dest.parentFile.mkdirs()
                    srcFile.copyTo(dest, overwrite = true)
                }
        }
    }
}

android {
    namespace = "app.ais.local.companion"
    compileSdk = 36

    defaultConfig {
        applicationId = "app.ais.local.companion"
        minSdk = 26
        targetSdk = 36
        versionCode = versionCodeProp
        versionName = versionNameProp
        buildConfigField("boolean", "HAS_MAG_RUNTIME", (magSoProp != null).toString())
        ndk {
            abiFilters += magAbiProp
        }
    }

    signingConfigs {
        if (sharedKeystore.isFile) {
            create("aisDev") {
                storeFile = sharedKeystore
                storePassword = "android"
                keyAlias = "androiddebugkey"
                keyPassword = "android"
                enableV1Signing = false
                enableV2Signing = true
                enableV3Signing = true
            }
        }
    }

    buildTypes {
        debug {
            if (sharedKeystore.isFile) {
                signingConfig = signingConfigs.getByName("aisDev")
            }
        }
        release {
            isMinifyEnabled = false
            if (sharedKeystore.isFile) {
                signingConfig = signingConfigs.getByName("aisDev")
            }
        }
    }

    sourceSets {
        getByName("main") {
            java.srcDirs("src/main/java", "build/generated/aisLegacyJava")
            jniLibs.srcDir("build/generated/aisJniLibs")
            assets.srcDir("build/generated/aisAssets")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    packaging {
        jniLibs {
            useLegacyPackaging = false
        }
    }
}

tasks.named("preBuild") {
    dependsOn(stageNativeAndAssets)
}

dependencies {
    val composeBom = platform("androidx.compose:compose-bom:2024.10.01")
    implementation(composeBom)
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui-tooling-preview")
}
