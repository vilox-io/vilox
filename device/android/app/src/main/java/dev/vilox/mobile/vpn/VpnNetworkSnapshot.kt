package dev.vilox.mobile.vpn

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import java.net.Inet6Address

/** One read of Android's current routing facts; it neither selects nor binds a network. */
internal data class VpnNetworkSnapshot(val underlyingNetworkHandle: Long, val dnsAddress: String) {
    companion object {
        fun current(context: Context): VpnNetworkSnapshot {
            val manager = context.getSystemService(ConnectivityManager::class.java)
            val network = manager.activeNetwork ?: error("VPN_CURRENT_NETWORK_UNAVAILABLE")
            val capabilities = manager.getNetworkCapabilities(network) ?: error("VPN_CURRENT_NETWORK_CAPABILITIES_UNAVAILABLE")
            check(!capabilities.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) { "VPN_CURRENT_NETWORK_IS_VPN" }
            check(manager.allNetworks.none { manager.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true }) { "VPN_OTHER_SESSION_ACTIVE" }
            val link = manager.getLinkProperties(network) ?: error("VPN_CURRENT_LINK_PROPERTIES_UNAVAILABLE")
            val dns = link.dnsServers.firstOrNull() ?: error("VPN_CURRENT_NETWORK_DNS_UNAVAILABLE")
            val host = requireNotNull(dns.hostAddress) { "VPN_CURRENT_DNS_ADDRESS_UNAVAILABLE" }
            val endpoint = if (dns is Inet6Address) "[$host]:53" else "$host:53"
            val handle = network.networkHandle
            check(handle > 0) { "VPN_CURRENT_NETWORK_HANDLE_INVALID" }
            return VpnNetworkSnapshot(handle, endpoint)
        }
    }
}
