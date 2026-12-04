plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
}

android {
    namespace = "com.github.kanocz.lansync"
    // The AndroidX libraries in use need 37.1 or later to compile. The
    // target stays 36: targeting 37 closes the local network until the
    // app asks for ACCESS_LOCAL_NETWORK.
    compileSdk {
        version = release(37) { minorApiLevel = 2 }
    }

    defaultConfig {
        applicationId = "com.github.kanocz.lansync"
        minSdk = 33
        targetSdk = 36
        versionCode = 1
        versionName = "1.0.0"
        ndk { abiFilters += "arm64-v8a" }
    }
    buildTypes {
        release {
            isMinifyEnabled = false
            // The debug key of this machine: updates install over each
            // other as long as the APK is built here.
            signingConfig = signingConfigs.getByName("debug")
        }
    }
    buildFeatures { compose = true }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

dependencies {
    // The Go core, built by ../build.sh.
    implementation(files("libs/lansync.aar"))
    implementation(platform("androidx.compose:compose-bom:2026.12.00"))
    implementation("androidx.compose.material3:material3")
    implementation("androidx.activity:activity-compose:1.13.0")
    implementation("androidx.work:work-runtime:2.12.0")

    testImplementation("junit:junit:4.13.2")
    // org.json is part of Android; tests on the JVM need the library.
    testImplementation("org.json:json:20260814")
}
