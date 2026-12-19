import java.util.Properties

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.kotlin.serialization)
}

// Firebase settings from google-services.json (git-ignored; docs/deploy.md). Read here
// rather than with Google's plugin so the app still builds without it, just without ringing.
val firebase: Map<String, String> = file("google-services.json").takeIf { it.exists() }?.let { f ->
    val root = groovy.json.JsonSlurper().parse(f) as Map<*, *>
    val project = root["project_info"] as Map<*, *>
    val client = (root["client"] as List<*>).map { it as Map<*, *> }.first {
        val info = (it["client_info"] as Map<*, *>)["android_client_info"] as Map<*, *>
        info["package_name"] == "io.github.snap45dragon.butler"
    }
    mapOf(
        "PROJECT_ID" to project["project_id"].toString(),
        "SENDER_ID" to project["project_number"].toString(),
        "APP_ID" to (client["client_info"] as Map<*, *>)["mobilesdk_app_id"].toString(),
        "API_KEY" to ((client["api_key"] as List<*>).first() as Map<*, *>)["current_key"].toString(),
    )
} ?: emptyMap()

// The release signing key stays outside the repo: a properties file (storeFile,
// storePassword, keyAlias, keyPassword) at $BUTLER_SIGNING, by default
// ~/.config/butler/signing.properties. Without it the release build is unsigned.
val releaseKey = Properties().also { props ->
    val f = file(System.getenv("BUTLER_SIGNING") ?: "${System.getProperty("user.home")}/.config/butler/signing.properties")
    if (f.exists()) f.inputStream().use { props.load(it) }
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
        versionCode = 5
        versionName = "0.4.1"
        for (key in listOf("PROJECT_ID", "SENDER_ID", "APP_ID", "API_KEY")) {
            buildConfigField("String", "FIREBASE_$key", "\"${firebase[key].orEmpty()}\"")
        }
    }
    signingConfigs {
        if (releaseKey.isNotEmpty()) create("release") {
            storeFile = file(releaseKey.getProperty("storeFile"))
            storePassword = releaseKey.getProperty("storePassword")
            keyAlias = releaseKey.getProperty("keyAlias")
            keyPassword = releaseKey.getProperty("keyPassword")
        }
    }
    buildTypes {
        release {
            // Not shrunk: WebRTC and serialization would need keep rules, and the APK is
            // installed by hand, so its size matters little.
            isMinifyEnabled = false
            signingConfig = signingConfigs.findByName("release")
        }
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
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
    implementation(platform(libs.firebase.bom))
    implementation(libs.firebase.messaging)
    testImplementation(libs.junit)
}
