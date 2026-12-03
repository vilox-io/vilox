plugins { id("com.android.application"); id("org.jetbrains.kotlin.android"); id("org.jetbrains.kotlin.plugin.compose") }
android {
    namespace = "dev.vilox.lab"
    compileSdk = 36
    buildToolsVersion = "36.0.0"
    defaultConfig { applicationId = "dev.vilox.lab"; minSdk = 26; targetSdk = 35; versionCode = 4; versionName = "1.1.1" }
    buildFeatures { compose = true }
    // Keep the Release settings for Lab and give internal DOM acceptance
    // its own debuggable APK with the same local signing certificate.
    val release = buildTypes.getByName("release") {
        signingConfig = signingConfigs.getByName("debug")
    }
    buildTypes.create("webviewAcceptance") {
        initWith(release)
        isDebuggable = true
    }
    compileOptions { sourceCompatibility = JavaVersion.VERSION_11; targetCompatibility = JavaVersion.VERSION_11 }
    kotlinOptions { jvmTarget = "11" }
    // hybrid.html is shared by all Lab platforms.
    sourceSets["main"].assets.srcDir("../../web")
}
androidComponents {
    onVariants { variant ->
        val buildNumber = ((System.currentTimeMillis() / 1000) - 1_700_000_000).toInt()
        variant.outputs.forEach { output -> output.versionCode.set(buildNumber) }
    }
}
dependencies {
    implementation(platform("androidx.compose:compose-bom:2025.08.01"))
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.ui:ui")
    // H2 prior knowledge (gRPC, HTTP/2 screens), WebSocket and streaming SSE.
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
}

// Fail a build whose Lab metadata drifted from the single product release source.
val verifyLabRelease by tasks.registering(Exec::class) {
    commandLine("python3", rootProject.file("../../../scripts/sync-lab.py"), "--check")
}
tasks.named("preBuild").configure { dependsOn(verifyLabRelease) }
