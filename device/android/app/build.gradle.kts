import java.util.Properties

plugins { id("com.android.application"); id("org.jetbrains.kotlin.android"); id("org.jetbrains.kotlin.plugin.compose"); id("org.jetbrains.kotlin.plugin.serialization") }

// contracts/generate.py owns this file and advances the code only when the
// Android executor's source identity changes. Rebuilding identical sources
// keeps the version stable, so prepare can skip a redundant install; Android
// still sees a strictly increasing version whenever the executor really differs.
val viloxExecutorVersion = Properties().apply {
    file("executor-version.properties").inputStream().use { load(it) }
}
val viloxExecutorSourceHash = viloxExecutorVersion.getProperty("sourceHash")
    ?: throw GradleException("executor-version.properties is missing sourceHash")
val viloxExecutorVersionCode = viloxExecutorVersion.getProperty("versionCode")?.toLongOrNull()
    ?: throw GradleException("executor-version.properties is missing versionCode")
val nativeIdentitySourceHash = Regex("""sourceHash\s*=\s*"([0-9a-f]{64})"""")
    .find(file("src/main/java/dev/vilox/mobile/NativeIdentity.kt").readText())
    ?.groupValues?.get(1)
if (nativeIdentitySourceHash != viloxExecutorSourceHash) {
    throw GradleException("executor-version.properties and NativeIdentity.kt disagree; run python3 contracts/generate.py")
}
if (viloxExecutorVersionCode !in 2_000_000_000L..2_100_000_000L) {
    throw GradleException("executor versionCode is outside the supported monotonic range")
}

android {
    namespace = "dev.vilox.mobile"
    compileSdk = 36
    buildToolsVersion = "36.0.0"
    defaultConfig { applicationId = "dev.vilox.mobile"; minSdk = 24; targetSdk = 35; versionCode = viloxExecutorVersionCode.toInt(); versionName = "0.4.0"; testInstrumentationRunner = "dev.vilox.mobile.ViloxInstrumentation" }
    buildFeatures { compose = true }
    compileOptions { isCoreLibraryDesugaringEnabled = true; sourceCompatibility = JavaVersion.VERSION_11; targetCompatibility = JavaVersion.VERSION_11 }
    kotlinOptions { jvmTarget = "11" }
    testOptions { unitTests.isReturnDefaultValues = true }
    // The release build type carries no signing config deliberately: Android
    // follows the same local-signing model as the iOS and HarmonyOS physical
    // executors. Payloads ship unsigned and device preparation signs one
    // frozen copy on the machine that runs the Engine with that machine's
    // stable local identity, so no publisher private key ever enters the
    // repository, the payload, or any upload. Debug builds keep the Android
    // plugin's default debug signing for direct device development.
    buildTypes { release { isMinifyEnabled = false } }
}

dependencies {
    coreLibraryDesugaring("com.android.tools:desugar_jdk_libs:2.1.5")
    implementation("androidx.core:core:1.16.0")
    implementation(platform("androidx.compose:compose-bom:2025.08.01"))
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.9.0")
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
}
