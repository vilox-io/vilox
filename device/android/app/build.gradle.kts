import java.nio.ByteBuffer
import java.nio.channels.FileChannel
import java.nio.charset.StandardCharsets
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.nio.file.StandardOpenOption
import java.util.Properties
import org.gradle.work.DisableCachingByDefault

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

@DisableCachingByDefault(because = "Each Android Agent APK needs a newly reserved installation version")
abstract class ReserveAndroidAgentVersion : DefaultTask() {
    @get:Input abstract val releaseName: Property<String>
    @get:Input abstract val minimumCode: Property<Int>
    @get:Internal abstract val counterFile: RegularFileProperty
    @get:OutputFile abstract val metadataFile: RegularFileProperty

    init { outputs.upToDateWhen { false } }

    @TaskAction
    fun reserveVersion() {
        val counter = counterFile.get().asFile.toPath()
        Files.createDirectories(counter.parent)
        var previous = 0
        val code = FileChannel.open(counter.resolveSibling(counter.fileName.toString() + ".lock"),
            StandardOpenOption.CREATE, StandardOpenOption.WRITE).use { lockChannel ->
            lockChannel.lock().use {
                previous = if (Files.exists(counter)) {
                    Files.readString(counter).trim().toIntOrNull()
                        ?: throw GradleException("Android Agent version counter is invalid: $counter")
                } else minimumCode.get()
                if (previous < 1) throw GradleException("Android Agent version counter must be positive: $counter")
                val next = maxOf(previous.toLong(), minimumCode.get().toLong()) + 1
                if (next > Int.MAX_VALUE) throw GradleException("Android Agent versionCode is exhausted")
                val temporary = Files.createTempFile(counter.parent, "agent-version-", ".tmp")
                try {
                    FileChannel.open(temporary, StandardOpenOption.WRITE).use { channel ->
                        val bytes = ByteBuffer.wrap("$next\n".toByteArray(StandardCharsets.UTF_8))
                        while (bytes.hasRemaining()) channel.write(bytes)
                        channel.force(true)
                    }
                    Files.move(temporary, counter, StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
                } finally {
                    Files.deleteIfExists(temporary)
                }
                next.toInt()
            }
        }
        val name = "${releaseName.get()}+build.$code"
        val metadata = metadataFile.get().asFile
        metadata.parentFile.mkdirs()
        metadata.writeText("versionCode=$code\nversionName=$name\npreviousVersionCode=$previous\nminimumVersionCode=${minimumCode.get()}\n")
        logger.lifecycle("Android Agent $name (versionCode $code, previous $previous)")
    }
}

// The release metadata above is the minimum, never the emitted APK version.
// Both direct Gradle builds and isolated packaging share this application counter;
// a clean or a temporary source copy cannot reset it. Sync/help do not reserve it.
val reserveAgentVersion = tasks.register<ReserveAndroidAgentVersion>("reserveAgentVersion") {
    releaseName.set(requireNotNull(android.defaultConfig.versionName))
    minimumCode.set(requireNotNull(android.defaultConfig.versionCode))
    counterFile.fileValue(gradle.gradleUserHomeDir.resolve("vilox/android-agent/${android.defaultConfig.applicationId}.version-code"))
    metadataFile.set(layout.buildDirectory.file("generated/agent-version/metadata.properties"))
}
val agentVersionMetadata = reserveAgentVersion.flatMap { it.metadataFile }.map { file ->
    Properties().apply { file.asFile.inputStream().use { load(it) } }
}
androidComponents.onVariants { variant ->
    variant.outputs.forEach { output ->
        output.versionCode.set(agentVersionMetadata.map { it.getProperty("versionCode").toInt() })
        output.versionName.set(agentVersionMetadata.map { it.getProperty("versionName") })
    }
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
