pluginManagement { repositories { google(); mavenCentral(); gradlePluginPortal() }; resolutionStrategy { eachPlugin {
    if (requested.id.id == "com.android.library") useModule("com.android.tools.build:gradle:8.10.0")
} } }
dependencyResolutionManagement { repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS); repositories { google(); mavenCentral() } }
rootProject.name = "vilox-vpntunnel"
