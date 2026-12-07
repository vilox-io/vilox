plugins { id("com.android.application"); id("org.jetbrains.kotlin.android"); id("org.jetbrains.kotlin.plugin.compose"); id("org.jetbrains.kotlin.plugin.serialization") }
// The executor version is derived from its content hash: identical source
// produces an identical version, and only real executor changes advance it.
val viloxExecutorSourceHash = Regex("""sourceHash\s*=\s*"([0-9a-f]{64})"""")
    .find(file("src/main/java/dev/vilox/mobile/NativeIdentity.kt").readText())
    ?.groupValues?.get(1) ?: throw GradleException("NativeIdentity sourceHash missing")
val viloxExecutorVersionCode = (viloxExecutorSourceHash.substring(0, 8).toLong(16) and 0x3FFFFFFF) + 500_000_000
android {
    namespace = "dev.vilox.mobile"
    compileSdk = 36
    buildToolsVersion = "36.0.0"
    defaultConfig { applicationId = "dev.vilox.mobile"; minSdk = 24; targetSdk = 35; versionCode = viloxExecutorVersionCode.toInt(); versionName = "1.1.1"; testInstrumentationRunner = "dev.vilox.mobile.ViloxInstrumentation" }
    buildFeatures { compose = true }
    compileOptions { isCoreLibraryDesugaringEnabled = true; sourceCompatibility = JavaVersion.VERSION_11; targetCompatibility = JavaVersion.VERSION_11 }
    kotlinOptions { jvmTarget = "11" }
}

dependencies {
    coreLibraryDesugaring("com.android.tools:desugar_jdk_libs:2.1.5")
    implementation("androidx.core:core:1.16.0")
    implementation(platform("androidx.compose:compose-bom:2025.08.01"))
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.9.0")
}
