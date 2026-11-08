package dev.vilox.mobile.vpn

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import java.net.Inet6Address

/** One read of Android's current routing facts; it neither selects nor binds a network. */
internal data class VpnNetworkSnapshot(val underlyingNetworkHandle: Long, val dnsAddress: String) {
    companion object {
        fun current(context: Context, ownedPlan: VpnCapturePlan? = null): VpnNetworkSnapshot {
            val manager = context.getSystemService(ConnectivityManager::class.java)
            val networks = manager.allNetworks
            for (candidate in networks) {
                val facts = manager.getNetworkCapabilities(candidate) ?: error("VPN_CURRENT_NETWORK_CAPABILITIES_UNAVAILABLE")
                if (!facts.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) continue
                // API 30 exposes a VPN's owner UID to its owning App. A UID
                // alone is insufficient: ownedPlan comes from the current
                // controller's actual TUN and its exact live store owner.
                check(ownedPlan != null && Build.VERSION.SDK_INT >= 30 && facts.ownerUid == context.applicationInfo.uid) { "VPN_OTHER_SESSION_ACTIVE" }
            }
            val network = if (ownedPlan == null) manager.activeNetwork ?: error("VPN_CURRENT_NETWORK_UNAVAILABLE")
                else networks.singleOrNull { it.networkHandle == ownedPlan.underlyingNetworkHandle }
                    ?: error("VPN_UNDERLYING_NETWORK_CHANGED")
            val capabilities = manager.getNetworkCapabilities(network) ?: error("VPN_CURRENT_NETWORK_CAPABILITIES_UNAVAILABLE")
            check(!capabilities.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) { "VPN_CURRENT_NETWORK_IS_VPN" }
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
