plugins { id("com.android.application"); id("org.jetbrains.kotlin.android") }
android { namespace="dev.vilox.fixture"; compileSdk=36
 defaultConfig { applicationId="dev.vilox.fixture"; minSdk=29; targetSdk=36; versionCode = 1900000; versionName="1.9.0" }
 compileOptions { sourceCompatibility=JavaVersion.VERSION_17; targetCompatibility=JavaVersion.VERSION_17 }; kotlinOptions { jvmTarget="17" }
}
