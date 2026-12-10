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

// Release payloads use the Vilox Android release identity. Builds fail closed
// when the operator has not supplied it; the flagship model is one publisher
// key for every Android device, unlike the per-device iOS/Harmony material.
fun signingValue(property: String, environment: String): String? =
    providers.gradleProperty(property).orNull?.takeIf { it.isNotBlank() }
        ?: providers.environmentVariable(environment).orNull?.takeIf { it.isNotBlank() }

val androidKeystorePath = signingValue("viloxAndroidKeystore", "VILOX_ANDROID_KEYSTORE")
val androidKeystorePassword = signingValue("viloxAndroidKeystorePassword", "VILOX_ANDROID_KEYSTORE_PASSWORD")
val androidKeyAlias = signingValue("viloxAndroidKeyAlias", "VILOX_ANDROID_KEY_ALIAS") ?: "vilox"
val androidKeyPassword = signingValue("viloxAndroidKeyPassword", "VILOX_ANDROID_KEY_PASSWORD") ?: androidKeystorePassword

android {
    namespace = "dev.vilox.mobile"
    compileSdk = 36
    buildToolsVersion = "36.0.0"
    defaultConfig { applicationId = "dev.vilox.mobile"; minSdk = 24; targetSdk = 35; versionCode = viloxExecutorVersionCode.toInt(); versionName = "0.0.8"; testInstrumentationRunner = "dev.vilox.mobile.ViloxInstrumentation" }
    buildFeatures { compose = true }
    compileOptions { isCoreLibraryDesugaringEnabled = true; sourceCompatibility = JavaVersion.VERSION_11; targetCompatibility = JavaVersion.VERSION_11 }
    kotlinOptions { jvmTarget = "11" }
    signingConfigs {
        create("release") {
            if (androidKeystorePath != null && androidKeystorePassword != null) {
                storeFile = file(androidKeystorePath)
                storePassword = androidKeystorePassword
                keyAlias = androidKeyAlias
                keyPassword = androidKeyPassword
            }
        }
    }
    buildTypes {
        release {
            signingConfig = signingConfigs.getByName("release")
            isMinifyEnabled = false
        }
    }
}

gradle.taskGraph.whenReady {
    if (hasTask(":app:assembleRelease")) {
        val missing = listOfNotNull(
            "VILOX_ANDROID_KEYSTORE".takeUnless { androidKeystorePath != null && file(androidKeystorePath).isFile },
            "VILOX_ANDROID_KEYSTORE_PASSWORD".takeUnless { androidKeystorePassword != null },
        )
        if (missing.isNotEmpty()) {
            throw GradleException(
                "Android executor release signing material is missing (${missing.joinToString()}); " +
                    "run scripts/prepare-android-signing.py for this checkout",
            )
        }
    }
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
