package dev.vilox.mobile.vpn

import android.Manifest
import android.os.Build
import android.content.Context
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities

data class AllowedCaptureApp(val packageName: String, val uid: Int)

/** The Engine freezes this for a NetworkSession/route, independently of test attempts. */
data class VpnCapturePlan(
    val captureId: String,
    val generation: String,
    val networkSessionId: String,
    val routeId: String,
    val planHash: String,
    val apps: List<AllowedCaptureApp>,
    val proxyAddress: String,
    val dnsAddress: String,
    val captureHostAddresses: List<String>,
    val underlyingNetworkHandle: Long,
) {
    fun frozen(): VpnCapturePlan = copy(apps = apps.map { it.copy() }, captureHostAddresses = captureHostAddresses.toList())

    fun validateApps(context: Context) {
        require(captureId.isNotEmpty() && generation.isNotEmpty() && networkSessionId.isNotEmpty() && routeId.isNotEmpty() && planHash.isNotEmpty()) { "VPN_OWNER_REQUIRED" }
        require(apps.isNotEmpty() && apps.map { it.packageName }.toSet().size == apps.size) { "VPN_EXACT_APP_ALLOWLIST_REQUIRED" }
        // Package visibility filters shared-UID siblings too. Without complete
        // visibility, addAllowedApplication would authorize an unproved UID.
        require(Build.VERSION.SDK_INT < 30 || context.checkSelfPermission(Manifest.permission.QUERY_ALL_PACKAGES) == PackageManager.PERMISSION_GRANTED) { "VPN_PACKAGE_VISIBILITY_INCOMPLETE" }
        val manager = context.packageManager
        val authorized = apps.map { it.packageName }.toSet()
        for (app in apps) {
            @Suppress("DEPRECATION")
            val actual = manager.getApplicationInfo(app.packageName, 0)
            require(actual.uid == app.uid && actual.uid != context.applicationInfo.uid) { "VPN_TARGET_UID_CHANGED" }
            val shared = manager.getPackagesForUid(app.uid)?.toSet() ?: throw IllegalStateException("VPN_TARGET_UID_UNRESOLVED")
            require(shared.isNotEmpty() && shared.all { it in authorized }) { "VPN_SHARED_UID_NOT_AUTHORIZED" }
        }
    }

    fun network(context: Context, rejectOtherVpn: Boolean): Network {
        val manager = context.getSystemService(ConnectivityManager::class.java)
        if (rejectOtherVpn) {
            require(manager.allNetworks.none { manager.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true }) { "VPN_OTHER_SESSION_ACTIVE" }
        }
        val network = manager.allNetworks.singleOrNull { it.networkHandle == underlyingNetworkHandle }
            ?: throw IllegalStateException("VPN_UNDERLYING_NETWORK_CHANGED")
        val capabilities = manager.getNetworkCapabilities(network)
            ?: throw IllegalStateException("VPN_UNDERLYING_NETWORK_UNAVAILABLE")
        require(!capabilities.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) { "VPN_UNDERLYING_NETWORK_IS_VPN" }
        return network
    }
}

data class VpnCaptureReceipt(
    val captureId: String,
    val generation: String,
    val networkSessionId: String,
    val routeId: String,
    val planHash: String,
    val state: String,
    val apps: List<AllowedCaptureApp>,
    val underlyingNetworkHandle: Long,
    val tunClosed: Boolean,
    val producersRetired: Boolean,
    val error: String?,
)
