package dev.vilox.mobile

import android.app.Application
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkInfo
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowConnectivityManager
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowNetwork
import org.robolectric.shadows.ShadowNetworkCapabilities
import org.robolectric.shadows.ShadowNetworkInfo
import java.io.File
import java.net.InetAddress
import java.net.Inet6Address

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [CaptureInetPtonShadow::class])
@GraphicsMode(GraphicsMode.Mode.LEGACY)
class NativeNetworkCaptureRoutingTest {
    private lateinit var app: Application
    private lateinit var runtime: NativeRuntime
    private lateinit var manager: ConnectivityManager
    private lateinit var connectivity: ShadowConnectivityManager
    private lateinit var network: Network
    private var captureDirectoryExisted = false

    @Before fun setup() {
        app = RuntimeEnvironment.getApplication()
        manager = app.getSystemService(ConnectivityManager::class.java)
        connectivity = shadowOf(manager)
        connectivity.clearAllNetworks()
        network = select(0x400001, NetworkCapabilities.TRANSPORT_WIFI, "192.0.2.53", "198.51.100.53")
        captureDirectoryExisted = File(app.filesDir, "network-capture").exists()
        // Routing does not resolve/install the authorized package or open a capture.
        runtime = NativeRuntime(ShadowInstrumentation.getInstrumentation().uiAutomation,
            BootstrapConfig("device", "preparation", listOf("fixture.target"), "127.0.0.1", 37191,
                "/data/local/tmp/vilox-app-command-preparation.sh"), app, 0)
    }

    @After fun closeWithoutAnyCaptureEffect() {
        runtime.close()
        assertEquals(captureDirectoryExisted, File(app.filesDir, "network-capture").exists())
        assertNull(shadowOf(app).nextStartedActivity)
        assertNull(shadowOf(app).nextStartedService)
        assertTrue(connectivity.networkCallbacks.isEmpty())
        assertTrue(connectivity.networkCallbackPendingIntents.isEmpty())
        assertNull(manager.boundNetworkForProcess)
    }

    private fun request() = JSONObject().put("protocolVersion", "2.0.0").put("deviceId", "device").put("preparationId", "preparation")
    private fun routing(input: JSONObject = request()) = runtime.request("/v2/network-capture/routing", input)
    private fun link(vararg dns: String) = LinkProperties().apply { setDnsServers(dns.map { InetAddress.getByName(it) }) }
    private fun capabilities(transport: Int) = ShadowNetworkCapabilities.newInstance().also { shadowOf(it).addTransportType(transport) }
    private fun select(netId: Int, transport: Int, vararg dns: String): Network {
        val info = ShadowNetworkInfo.newInstance(NetworkInfo.DetailedState.CONNECTED, ConnectivityManager.TYPE_WIFI, 0, true, true)
        // Robolectric keys activeNetwork by this integer; production reads only activeNetwork.
        shadowOf(info).setConnectionType(netId)
        connectivity.setActiveNetworkInfo(info)
        return requireNotNull(manager.activeNetwork).also {
            connectivity.setNetworkCapabilities(it, capabilities(transport))
            connectivity.setLinkProperties(it, link(*dns))
        }
    }
    private fun addOther(netId: Int, transport: Int, vararg dns: String): Network {
        val other = ShadowNetwork.newInstance(netId)
        connectivity.addNetwork(other, ShadowNetworkInfo.newInstance(NetworkInfo.DetailedState.CONNECTED, ConnectivityManager.TYPE_WIFI, 0, true, true))
        connectivity.setNetworkCapabilities(other, capabilities(transport))
        connectivity.setLinkProperties(other, link(*dns))
        return other
    }
    private fun rejects(code: String, action: () -> Unit) {
        val error = assertThrows(Exception::class.java) { action() }
        assertTrue(error.toString(), error.toString().contains(code))
    }

    @Test fun readsSystemFirstDnsAndPreservesOpaqueLargeHandleAsDecimalString() {
        assertTrue(network.networkHandle > 9_007_199_254_740_992L)
        val actual = routing()
        assertEquals("device", actual.getString("deviceId"))
        assertEquals("preparation", actual.getString("preparationId"))
        assertEquals(network.networkHandle.toString(), actual.getString("underlyingNetworkHandle"))
        assertTrue(actual.get("underlyingNetworkHandle") is String)
        assertEquals("192.0.2.53:53", actual.getString("dnsAddress"))
        assertEquals(setOf("deviceId", "preparationId", "underlyingNetworkHandle", "dnsAddress"), actual.keys().asSequence().toSet())
    }

    @Test fun firstIpv6DnsKeepsItsAddressAndBracketsInsteadOfFallingBackToIpv4() {
        val ipv6 = InetAddress.getByName("2001:db8::53")
        connectivity.setLinkProperties(network, LinkProperties().apply {
            setDnsServers(listOf(ipv6, InetAddress.getByName("192.0.2.53")))
        })
        val actual = routing()
        assertEquals("[${ipv6.hostAddress}]:53", actual.getString("dnsAddress"))
        NativeNetworkCapture.numericEndpoint(actual.getString("dnsAddress"))
        assertEquals(network.networkHandle.toString(), actual.getString("underlyingNetworkHandle"))
    }

    @Test fun unsupportedScopedFirstIpv6DnsFailsWithoutRemovingScopeOrSelectingNextDns() {
        val scoped = Inet6Address.getByAddress(null, InetAddress.getByName("fe80::53").address, 3)
        connectivity.setLinkProperties(network, LinkProperties().apply {
            setDnsServers(listOf(scoped, InetAddress.getByName("192.0.2.53")))
        })
        assertTrue(manager.getLinkProperties(network)!!.dnsServers.first().hostAddress!!.contains("%3"))
        rejects("NETWORK_CAPTURE_LITERAL_ENDPOINT_REQUIRED") { routing() }
    }

    @Test fun usesCurrentNetworkAndDoesNotPickAnotherAvailableNetworkOrCachePreviousRouting() {
        addOther(51, NetworkCapabilities.TRANSPORT_WIFI, "203.0.113.53")
        assertEquals(network.networkHandle.toString(), routing().getString("underlyingNetworkHandle"))
        val current = select(0x400003, NetworkCapabilities.TRANSPORT_CELLULAR, "198.51.100.11", "192.0.2.53")
        val actual = routing()
        assertEquals(current.networkHandle.toString(), actual.getString("underlyingNetworkHandle"))
        assertEquals("198.51.100.11:53", actual.getString("dnsAddress"))
        assertNotEquals(network, current)
    }

    @Test fun unavailableCurrentNetworkDoesNotFallBackToAnAvailableWifi() {
        connectivity.setDefaultNetworkActive(false)
        rejects("VPN_CURRENT_NETWORK_UNAVAILABLE") { routing() }
        assertTrue(manager.allNetworks.isNotEmpty())
    }

    @Test fun refusesCurrentVpnInsteadOfReadingDnsFromAnotherUnderlyingNetwork() {
        addOther(51, NetworkCapabilities.TRANSPORT_WIFI, "203.0.113.53")
        connectivity.setNetworkCapabilities(network, capabilities(NetworkCapabilities.TRANSPORT_VPN))
        rejects("VPN_CURRENT_NETWORK_IS_VPN") { routing() }
    }

    @Test fun refusesExistingOtherVpnEvenWhenCurrentNetworkIsNonVpn() {
        addOther(51, NetworkCapabilities.TRANSPORT_VPN, "203.0.113.53")
        rejects("VPN_OTHER_SESSION_ACTIVE") { routing() }
        assertEquals(network, manager.activeNetwork)
    }

    @Test fun missingCapabilitiesIsUnavailable() {
        connectivity.setNetworkCapabilities(network, null)
        rejects("VPN_CURRENT_NETWORK_CAPABILITIES_UNAVAILABLE") { routing() }
    }

    @Test fun missingLinkPropertiesIsUnavailable() {
        connectivity.setLinkProperties(network, null)
        rejects("VPN_CURRENT_LINK_PROPERTIES_UNAVAILABLE") { routing() }
    }

    @Test fun noDnsOnCurrentNetworkDoesNotSelectAnotherNetworkDnsOrInventOne() {
        addOther(51, NetworkCapabilities.TRANSPORT_WIFI, "203.0.113.53")
        connectivity.setLinkProperties(network, LinkProperties())
        rejects("VPN_CURRENT_NETWORK_DNS_UNAVAILABLE") { routing() }
    }

    @Test fun validatesBootstrapBeforeReadingNetworkAndRejectsRequestShapeDrift() {
        connectivity.setDefaultNetworkActive(false)
        rejects("NETWORK_CAPTURE_BOOTSTRAP_CHANGED") { routing(request().put("deviceId", "other-device")) }
        rejects("NETWORK_CAPTURE_BOOTSTRAP_CHANGED") { routing(request().put("preparationId", "other-preparation")) }
        rejects("protocol constant mismatch") { routing(request().put("protocolVersion", "1.0.0")) }
        rejects("unknown field") { routing(request().put("dnsAddress", "192.0.2.1:53")) }
        rejects("required field missing") { routing(request().also { it.remove("preparationId") }) }
    }

    @Test fun resultSchemaRequiresStringHandleAndEveryFrozenRoutingField() {
        val valid = routing()
        val validator = SchemaValidator(app)
        validator.validate("NativeNetworkCaptureRoutingResult", valid)
        assertThrows(IllegalArgumentException::class.java) {
            validator.validate("NativeNetworkCaptureRoutingResult", JSONObject(valid.toString()).put("underlyingNetworkHandle", network.networkHandle))
        }
        for (field in listOf("deviceId", "preparationId", "underlyingNetworkHandle", "dnsAddress")) {
            assertThrows(IllegalArgumentException::class.java) {
                validator.validate("NativeNetworkCaptureRoutingResult", JSONObject(valid.toString()).also { it.remove(field) })
            }
        }
        rejects("unknown field") { validator.validate("NativeNetworkCaptureRoutingResult", JSONObject(valid.toString()).put("owner", JSONObject())) }
    }
}
