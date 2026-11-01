plugins { id("com.android.application"); id("org.jetbrains.kotlin.android"); id("org.jetbrains.kotlin.plugin.compose"); id("org.jetbrains.kotlin.plugin.serialization") }
android {
    namespace = "dev.vilox.mobile"
    compileSdk = 36
    buildToolsVersion = "36.0.0"
    ndkVersion = "27.2.12479018"
    defaultConfig { applicationId = "dev.vilox.mobile"; minSdk = 24; targetSdk = 35; versionCode = 4; versionName = "1.1.1"; testInstrumentationRunner = "dev.vilox.mobile.ViloxInstrumentation" }
    buildFeatures { compose = true }
    testOptions { unitTests.isIncludeAndroidResources = true }
    sourceSets.getByName("test").resources.srcDir("../../../contracts/testdata")
    compileOptions { isCoreLibraryDesugaringEnabled = true; sourceCompatibility = JavaVersion.VERSION_11; targetCompatibility = JavaVersion.VERSION_11 }
    kotlinOptions { jvmTarget = "11" }
}
// Source classes are compiled by :app; only native libraries are generated here.
val vpnNativeModule = rootProject.layout.projectDirectory.dir("../../engine/internal/vpntunnel")
val vpnNativeBuilder = rootProject.layout.projectDirectory.file("vpntunnel/build.py")
val vpnNativeOutput = layout.buildDirectory.dir("generated/vpntunnel")
val vpnSdk = androidComponents.sdkComponents.sdkDirectory
val vpnGoVersion = providers.exec { commandLine("go", "version"); environment("GOTOOLCHAIN", "local") }.standardOutput.asText
val buildVpnNative by tasks.registering(Exec::class) {
    group = "build"
    description = "Build arm64/x86_64 VPN JNI from its locked Go and C sources, offline"
    inputs.files(fileTree(vpnNativeModule) {
        include("**/*.go", "**/*.c", "**/*.h", "go.mod", "go.sum")
        exclude("**/*_test.go")
    }).withPathSensitivity(PathSensitivity.RELATIVE)
    inputs.file(vpnNativeBuilder).withPathSensitivity(PathSensitivity.RELATIVE)
    inputs.file(vpnSdk.map { it.file("ndk/27.2.12479018/source.properties") })
    inputs.property("goVersion", vpnGoVersion)
    outputs.dir(vpnNativeOutput)
    doFirst {
        commandLine("python3", vpnNativeBuilder.asFile.absolutePath, "--sdk", vpnSdk.get().asFile.absolutePath,
            "--output", vpnNativeOutput.get().asFile.absolutePath)
    }
}
val verifyVpnNative by tasks.registering(Exec::class) {
    group = "verification"
    description = "Verify current VPN source/tool receipts, both JNI exports and ELF alignment before packaging"
    dependsOn(buildVpnNative)
    // Verification deliberately runs on every build, even when compilation is up-to-date.
    doFirst {
        commandLine("python3", vpnNativeBuilder.asFile.absolutePath, "--sdk", vpnSdk.get().asFile.absolutePath,
            "--output", vpnNativeOutput.get().asFile.absolutePath, "--verify-only")
    }
}
android.sourceSets.getByName("main").jniLibs.srcDir(files(vpnNativeOutput.map { it.dir("jniLibs") }).builtBy(verifyVpnNative))
tasks.named("preBuild") { dependsOn(verifyVpnNative) }

dependencies {
    coreLibraryDesugaring("com.android.tools:desugar_jdk_libs:2.1.5")
    implementation("androidx.core:core:1.16.0")
    implementation(platform("androidx.compose:compose-bom:2025.08.01"))
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.9.0")
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.robolectric:robolectric:4.16.1")
}
