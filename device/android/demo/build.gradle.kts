plugins { id("com.android.application"); id("org.jetbrains.kotlin.android") }
android { namespace="dev.vilox.demo"; compileSdk=36
 buildToolsVersion="36.0.0"
 defaultConfig { applicationId="dev.vilox.demo"; minSdk=24; targetSdk=35; versionCode = 4; versionName="1.1.1" }
 testOptions { unitTests.isIncludeAndroidResources = true }
 compileOptions { sourceCompatibility=JavaVersion.VERSION_11; targetCompatibility=JavaVersion.VERSION_11 }; kotlinOptions { jvmTarget="11" }
}
dependencies {
 testImplementation("junit:junit:4.13.2")
 testImplementation("org.robolectric:robolectric:4.16.1")
}
