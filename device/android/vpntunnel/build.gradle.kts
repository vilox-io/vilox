plugins { id("com.android.library") version "8.10.0"; id("org.jetbrains.kotlin.android") version "2.2.21" }
android {
    namespace = "dev.vilox.vpntunnel"
    compileSdk = 36
    ndkVersion = "27.2.12479018"
    buildToolsVersion = "36.0.0"
    defaultConfig { minSdk = 24 }
    sourceSets.getByName("main").java.srcDir("../app/src/main/java/dev/vilox/mobile/vpn")
    sourceSets.getByName("main").jniLibs.srcDir("build/jniLibs")
    sourceSets.getByName("test").java.srcDir("test")
    testOptions { unitTests.isIncludeAndroidResources = true }
    compileOptions { sourceCompatibility = JavaVersion.VERSION_11; targetCompatibility = JavaVersion.VERSION_11 }
    kotlinOptions { jvmTarget = "11" }
}
dependencies { testImplementation("junit:junit:4.13.2"); testImplementation("org.robolectric:robolectric:4.16.1") }
