plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.kotlin.serialization)
}

android {
    namespace = "io.github.snap45dragon.butler"
    compileSdk {
        version = release(37) { minorApiLevel = 2 } // Compose 1.13 needs 37.1 or later
    }

    defaultConfig {
        applicationId = "io.github.snap45dragon.butler"
        minSdk = 26
        // 36, not 37: an app targeting 37 needs the ACCESS_LOCAL_NETWORK runtime permission
        // to reach butler on the home network; without it connections time out.
        targetSdk = 36
        versionCode = 1
        versionName = "0.1.0"
    }
    buildFeatures { compose = true }
    lint { warningsAsErrors = false; abortOnError = true; checkReleaseBuilds = true }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

dependencies {
    implementation(platform(libs.compose.bom))
    implementation(libs.compose.material3)
    implementation(libs.compose.ui)
    implementation(libs.activity.compose)
    implementation(libs.lifecycle.runtime.compose)
    implementation(libs.lifecycle.viewmodel.compose)
    implementation(libs.core.ktx)
    implementation(libs.coroutines.android)
    implementation(libs.serialization.json)
    implementation(libs.okhttp)
    implementation(libs.okhttp.sse)
    implementation(libs.webrtc)
    implementation(libs.code.scanner)
    implementation(libs.fragment)
    testImplementation(libs.junit)
}
