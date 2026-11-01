package dev.vilox.mobile

import android.Manifest
import android.app.Application
import android.content.Intent
import android.content.ContextWrapper
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.NetworkInfo
import dev.vilox.mobile.vpn.VpnCaptureRuntime
import dev.vilox.mobile.vpn.VpnConsentActivity
import org.json.JSONArray
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.annotation.Implements
import org.robolectric.annotation.Implementation
import android.system.Os
import android.system.OsConstants
import java.net.InetAddress
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowNetwork
import org.robolectric.shadows.ShadowNetworkCapabilities
import org.robolectric.shadows.ShadowNetworkInfo
import org.robolectric.shadows.ShadowVpnService
import java.io.File
import java.io.RandomAccessFile
import java.util.UUID

/** Routes real canonical JSON through NativeRuntime and its asset schema, not a replacement API. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [CaptureInetPtonShadow::class])
@GraphicsMode(GraphicsMode.Mode.LEGACY)
class NativeNetworkCaptureTest {
    private lateinit var app: Application
    private lateinit var runtime: NativeRuntime
    private lateinit var owner: JSONObject
    private lateinit var config: BootstrapConfig
    private var networkHandle = 0L

    @Before fun setup() {
        app = RuntimeEnvironment.getApplication()
        shadowOf(app).grantPermissions(Manifest.permission.QUERY_ALL_PACKAGES)
        install("fixture.target", 10321)
        val network = ShadowNetwork.newInstance(47)
        val connectivity = shadowOf(app.getSystemService(ConnectivityManager::class.java))
        connectivity.addNetwork(network, ShadowNetworkInfo.newInstance(NetworkInfo.DetailedState.CONNECTED, ConnectivityManager.TYPE_WIFI, 0, true, true))
        val caps = ShadowNetworkCapabilities.newInstance()
        shadowOf(caps).addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
        connectivity.setNetworkCapabilities(network, caps)
        networkHandle = network.networkHandle
        ShadowVpnService.setPrepareResult(null)
        val id = UUID.randomUUID().toString()
        owner = JSONObject().put("deviceId", "device").put("preparationId", "preparation")
            .put("networkSessionId", "network-$id").put("routeId", "route-$id").put("captureId", "capture-$id").put("generation", "generation-$id")
        config = BootstrapConfig("device", "preparation", listOf("fixture.target"), "127.0.0.1", 37191, "/data/local/tmp/vilox-app-command-preparation.sh")
        runtime = newRuntime()
    }

    @After fun close() {
        CaptureStore.application(app).find(owner)?.let { record ->
            record.live?.stop(record.plan.captureId, record.plan.generation, 0)
            record.refresh()
        }
        runtime.close()
    }

    private fun newRuntime() = NativeRuntime(ShadowInstrumentation.getInstrumentation().uiAutomation, config, app, 0)
    private fun install(name: String, uid: Int) {
        shadowOf(app.packageManager).installPackage(PackageInfo().apply {
            packageName = name
            applicationInfo = ApplicationInfo().apply { packageName = name; this.uid = uid }
        })
        shadowOf(app.packageManager).setPackagesForUid(uid, name)
    }
    private fun request(method: String, input: JSONObject) = runtime.request("/v2/network-capture/$method", input)
    private fun input() = JSONObject().put("protocolVersion", "2.0.0").put("owner", JSONObject(owner.toString()))
    private fun preparation() = input().put("requestId", "prepare").put("appIds", JSONArray(listOf("fixture.target")))
        .put("proxyAddress", "127.0.0.1:18181").put("dnsAddress", "192.0.2.53:53").put("underlyingNetworkHandle", networkHandle.toString())
    private fun prepare() = request("prepare", preparation())
    private fun mutation(id: String, hash: String) = input().put("requestId", id).put("planHash", hash)
    private fun status(id: String? = null) = request("status", input().also { if (id != null) it.put("requestId", id) })
    private fun rejected(code: String, action: () -> Unit) {
        val error = assertThrows(Exception::class.java) { action() }
        assertTrue(error.toString(), error.toString().contains(code))
    }
    private fun record() = requireNotNull(CaptureStore.application(app).find(owner))
    private fun directory(): File = File(app.filesDir, "network-capture").listFiles()!!.single { file ->
        File(file, "record.json").takeIf { it.exists() }?.readText()?.contains(owner.getString("captureId")) == true
    }

    @Test fun unknownOwnerIsNotRetirementProof() {
        val actual = status("lost-reply")
        assertEquals("unknown", actual.getString("state"))
        assertFalse(actual.getBoolean("tunClosed"))
        assertFalse(actual.getBoolean("producersRetired"))
        assertEquals("0", actual.getString("eventHighWatermark"))
        assertEquals(0, actual.getJSONArray("actualApps").length())
        assertFalse(actual.has("operation"))
        assertNull(shadowOf(app).nextStartedService)
        assertNull(shadowOf(app).nextStartedActivity)
    }

    @Test fun preparesActualUidFrozenPlanAndDurableStateWithoutStartingVpn() {
        val actual = prepare()
        assertEquals("prepared", actual.getString("state"))
        assertEquals(10321, actual.getJSONArray("actualApps").getJSONObject(0).getInt("uid"))
        assertEquals("fixture.target", actual.getJSONArray("actualApps").getJSONObject(0).getString("appId"))
        assertTrue(actual.getString("planHash").matches(Regex("[0-9a-f]{64}")))
        assertEquals("completed", actual.getJSONObject("operation").getString("state"))
        assertEquals("1", actual.getString("eventHighWatermark"))
        assertNull(shadowOf(app).nextStartedService)
        assertNull(shadowOf(app).nextStartedActivity)
        rejected("NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED") { request("prepare", preparation()) }
        val changed = preparation().put("requestId", "new-prepare").put("proxyAddress", "127.0.0.1:22222")
        rejected("NETWORK_CAPTURE_PLAN_ALREADY_PREPARED") { request("prepare", changed) }
        assertEquals(actual.getString("planHash"), status().getString("planHash"))
        assertEquals("127.0.0.1:18181", status().getString("proxyAddress"))
    }

    @Test fun checksBootstrapIdentityScopeAndCompleteSharedUidMembership() {
        val forged = preparation().put("owner", JSONObject(owner.toString()).put("preparationId", "other"))
        rejected("NETWORK_CAPTURE_BOOTSTRAP_CHANGED") { request("prepare", forged) }
        install("fixture.other", 10422)
        rejected("NETWORK_CAPTURE_APP_NOT_AUTHORIZED") { request("prepare", preparation().put("appIds", JSONArray(listOf("fixture.other")))) }
        install("fixture.sibling", 10321)
        shadowOf(app.packageManager).setPackagesForUid(10321, "fixture.target", "fixture.sibling")
        rejected("VPN_SHARED_UID_NOT_AUTHORIZED") { prepare() }
        assertEquals("unknown", status().getString("state"))
        assertNull(shadowOf(app).nextStartedActivity)
    }

    @Test fun schemaAndFrozenPlanRejectInvalidMutationBeforeAdmissionOrDispatch() {
        rejected("unknown field") { request("prepare", preparation().put("uid", 10321)) }
        rejected("protocol constant mismatch") { request("status", input().put("protocolVersion", "1.0.0")) }
        val hash = prepare().getString("planHash")
        rejected("required field missing") { request("stop", mutation("missing-budget", hash)) }
        assertThrows(IllegalArgumentException::class.java) { request("stop", mutation("fraction", hash).put("timeoutMs", 0.5)) }
        rejected("NETWORK_CAPTURE_WAIT_BUDGET_INVALID") { request("stop", mutation("overflow", hash).put("timeoutMs", java.math.BigInteger("9223372036854775808"))) }
        rejected("NETWORK_CAPTURE_PLAN_CHANGED") { request("consent", mutation("wrong-plan", "0".repeat(64))) }
        assertFalse(status("missing-budget").has("operation"))
        assertFalse(status("fraction").has("operation"))
        assertFalse(status("overflow").has("operation"))
        assertFalse(status("wrong-plan").has("operation"))
        assertNull(shadowOf(app).nextStartedService)
        assertNull(shadowOf(app).nextStartedActivity)
    }

    @Test fun requiresLiteralEndpointAndExactExistingNetworkWithoutProbing() {
        for (address in listOf("example.test:8080", "http://127.0.0.1:8080", "user@127.0.0.1:8080", "127.0.0.1:8080/path", "127.0.0.1:0", "[::1]:8080#fragment")) {
            assertThrows(IllegalArgumentException::class.java) { request("prepare", preparation().put("proxyAddress", address)) }
        }
        NativeNetworkCapture.numericEndpoint("[::1]:8080")
        rejected("VPN_UNDERLYING_NETWORK_CHANGED") { request("prepare", preparation().put("underlyingNetworkHandle", "1")) }
        assertEquals("unknown", status().getString("state"))
        assertNull(shadowOf(app).nextStartedActivity)
        assertNull(shadowOf(app).nextStartedService)
    }

    @Test fun failedStartIsDurableAndStrictOperationHasOnlyThreeFields() {
        ShadowVpnService.setPrepareResult(Intent("actual.system.consent"))
        val prepared = prepare()
        assertEquals("consent_required", prepared.getString("state"))
        val start = mutation("start-before-consent", prepared.getString("planHash"))
        rejected("VPN_CAPTURE_NOT_PREPARED") { request("start", start) }
        val result = status("start-before-consent")
        assertEquals("consent_required", result.getString("state"))
        assertTrue(result.getString("error").contains("VPN_CAPTURE_NOT_PREPARED"))
        val operation = result.getJSONObject("operation")
        assertEquals(setOf("requestId", "kind", "state"), operation.keys().asSequence().toSet())
        assertEquals("failed", operation.getString("state"))
        rejected("NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED") { request("start", start) }
        assertNull(shadowOf(app).nextStartedService)
        // The private failed-status ledger survives a new reader without re-adopting resources.
        val recovered = requireNotNull(CaptureStore(File(app.filesDir, "network-capture")).find(owner))
        assertEquals("failed", recovered.operation("start-before-consent")!!.getString("state"))
        assertTrue(recovered.operationError("start-before-consent")!!.contains("VPN_CAPTURE_NOT_PREPARED"))
        assertEquals("unresolved", recovered.latest!!.state)
        assertNull(recovered.live)
    }

    @Test fun explicitConsentLateDispatchRemainsOwnedAcrossStopUntilActualDestroy() {
        ShadowVpnService.setPrepareResult(Intent("actual.system.consent"))
        val hash = prepare().getString("planHash")
        assertNull(shadowOf(app).nextStartedActivity)
        val consent = request("consent", mutation("consent", hash))
        assertTrue(consent.getBoolean("consentRequired"))
        val intent = shadowOf(app).nextStartedActivity
        assertEquals(VpnConsentActivity::class.java.name, intent.component!!.className)
        assertEquals(Intent.FLAG_ACTIVITY_NEW_TASK, intent.flags and Intent.FLAG_ACTIVITY_NEW_TASK)
        rejected("NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED") { request("consent", mutation("consent", hash)) }
        assertNull(shadowOf(app).nextStartedActivity)
        val stopping = request("stop", mutation("stop", hash).put("timeoutMs", 0))
        assertEquals("stopping", stopping.getString("state"))
        assertFalse(stopping.getBoolean("producersRetired"))
        val activity = Robolectric.buildActivity(VpnConsentActivity::class.java, intent).create()
        try {
            assertTrue(activity.get().isFinishing)
            assertFalse(status().getBoolean("producersRetired"))
        } finally { activity.destroy() }
        val closed = status("stop")
        assertEquals("closed", closed.getString("state"))
        assertTrue(closed.getBoolean("producersRetired"))
        assertTrue(closed.getBoolean("tunClosed"))
        assertNull(shadowOf(app).nextStartedService)
    }

    @Test fun thrownConsentDispatchCannotBeReplayedOrBeClaimedRetired() {
        ShadowVpnService.setPrepareResult(Intent("actual.system.consent"))
        val hash = prepare().getString("planHash")
        val dispatchUnknown = object : ContextWrapper(app) {
            override fun startActivity(intent: Intent) {
                super.startActivity(intent)
                throw SecurityException("dispatch receipt lost after admission")
            }
        }
        val boundary = NativeNetworkCapture(dispatchUnknown, config)
        rejected("dispatch receipt lost") { boundary.request("/v2/network-capture/consent", mutation("unknown-consent", hash)) }
        val dispatched = shadowOf(app).nextStartedActivity
        val unknown = status("unknown-consent")
        assertEquals("unresolved", unknown.getString("state"))
        assertFalse(unknown.getBoolean("producersRetired"))
        assertTrue(unknown.getString("error").contains("dispatch receipt lost"))
        assertEquals("failed", unknown.getJSONObject("operation").getString("state"))
        rejected("NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED") { request("consent", mutation("unknown-consent", hash)) }
        assertNull(shadowOf(app).nextStartedActivity)
        assertFalse(request("stop", mutation("stop-unknown", hash).put("timeoutMs", 0)).getBoolean("producersRetired"))
        val activity = Robolectric.buildActivity(VpnConsentActivity::class.java, dispatched).create()
        try { assertTrue(activity.get().isFinishing) } finally { activity.destroy() }
        assertTrue(status().getBoolean("producersRetired"))
    }

    @Test fun captureAndGenerationCannotBeReusedToAliasAnotherFrozenOwner() {
        val prepared = prepare()
        request("stop", mutation("stop", prepared.getString("planHash")).put("timeoutMs", 0))
        val other = JSONObject(owner.toString()).put("routeId", "different-route")
        rejected("NETWORK_CAPTURE_OWNER_CHANGED") { request("prepare", preparation().put("owner", other)) }
        rejected("NETWORK_CAPTURE_OWNER_CHANGED") { request("status", input().put("owner", other)) }
        val cold = CaptureStore(File(app.filesDir, "network-capture"))
        rejected("NETWORK_CAPTURE_OWNER_CHANGED") { cold.find(other) }
        assertEquals("closed", status().getString("state"))
        assertEquals(prepared.getString("planHash"), status().getString("planHash"))
    }

    @Test fun replacingOrClosingUiSessionDoesNotRetireOrForgetCapture() {
        val prepared = prepare()
        val hello = runtime.request("/v2/hello", JSONObject().put("deviceId", "device"))
        val session = JSONObject().put("sessionId", hello.getJSONObject("session").getString("sessionId"))
        runtime.request("/v2/session/stop", session)
        runtime.request("/v2/session/open", session)
        assertEquals("prepared", status().getString("state"))
        assertEquals(prepared.getString("planHash"), status().getString("planHash"))
        runtime.close()
        runtime = newRuntime()
        assertEquals(prepared.getString("planHash"), status().getString("planHash"))
        assertFalse(status().getBoolean("producersRetired"))
        val changedScope = NativeNetworkCapture(app, config.copy(allowedApps = listOf("fixture.other")))
        rejected("NETWORK_CAPTURE_APP_NOT_AUTHORIZED") { changedScope.request("/v2/network-capture/status", input()) }
    }

    @Test fun captureStatusAndZeroBudgetStopDoNotWaitOnTheUiLifecycleEvenInRuntimeFinally() {
        val hash = prepare().getString("planHash")
        val lifecycle = requireNotNull(NativeRuntime::class.java.getDeclaredField("lifecycle").apply { isAccessible = true }.get(runtime))
        val held = java.util.concurrent.CountDownLatch(1)
        val release = java.util.concurrent.CountDownLatch(1)
        val uiOwner = Thread { synchronized(lifecycle) { held.countDown(); release.await() } }
        val caller = java.util.concurrent.Executors.newSingleThreadExecutor()
        val prior = RuntimeState.runtime
        RuntimeState.runtime = runtime
        uiOwner.start()
        try {
            assertTrue(held.await(5, java.util.concurrent.TimeUnit.SECONDS))
            val actual = caller.submit<JSONObject> { status() }.get(5, java.util.concurrent.TimeUnit.SECONDS)
            assertEquals("prepared", actual.getString("state"))
            val stopped = caller.submit<JSONObject> { request("stop", mutation("stop-outside-ui", hash).put("timeoutMs", 0)) }.get(5, java.util.concurrent.TimeUnit.SECONDS)
            assertEquals("closed", stopped.getString("state"))
            assertTrue(stopped.getBoolean("producersRetired"))
            assertEquals("UI owner was released before capture completed", 1L, release.count)
        } finally {
            release.countDown(); uiOwner.join(5000)
            RuntimeState.runtime = prior
            caller.shutdownNow()
        }
    }

    @Test fun stopBudgetRejectsRepresentationOverflowBeforeAdmissionAndAcceptsExactIntegerJsonNumbers() {
        val hash = prepare().getString("planHash")
        rejected("NETWORK_CAPTURE_WAIT_DURATION_UNREPRESENTABLE") {
            request("stop", mutation("duration-overflow", hash).put("timeoutMs", Long.MAX_VALUE / 1_000_000 + 1))
        }
        assertFalse(status("duration-overflow").has("operation"))
        val stopped = request("stop", mutation("exact-zero", hash).put("timeoutMs", 0.0))
        assertEquals("closed", stopped.getString("state"))
        assertTrue(stopped.getBoolean("producersRetired"))
    }

    @Test fun eventPagesPreserveExactUtf8AndOnlyExposeFullyCommittedFrames() {
        prepare()
        val actual = "{\"kind\":\"udp443_blocked\",\"message\":\"中文😀\",\"originalDestination\":\"203.0.113.8:443\"}"
        assertTrue(record().event(actual))
        File(directory(), "events.jsonl").appendText("{\"halfFrame\":")
        val first = request("events", input().put("after", "0").put("limit", 1))
        assertEquals("2", first.getString("eventHighWatermark"))
        assertEquals("1", first.getString("nextAfter"))
        assertEquals(1, first.getJSONArray("events").length())
        assertTrue(record().event("{\"kind\":\"tunnel_closed\"}"))
        val second = request("events", input().put("after", first.getString("nextAfter")).put("limit", 100))
        assertEquals("3", second.getString("eventHighWatermark"))
        val entry = second.getJSONArray("events").getJSONObject(0)
        assertEquals(actual, entry.getString("eventJson"))
        assertEquals("81a1f49a6e288a87f5f16f1c82ff765451b3ba74c394809ebedd3d4468d62737", entry.getString("sha256"))
        assertEquals("3", second.getString("nextAfter"))
        val done = request("events", input().put("after", "3").put("limit", 100))
        assertEquals(0, done.getJSONArray("events").length())
        rejected("NETWORK_CAPTURE_CURSOR_INVALID") { request("events", input().put("after", "4").put("limit", 100)) }
    }

    @Test fun journalAppendFailureReturnsFalseAndStatusKeepsExplicitError() {
        prepare()
        val index = File(directory(), "events.index")
        RandomAccessFile(index, "rw").use { it.seek(it.length()); it.writeByte(1); it.fd.sync() }
        val prior = record().highWatermark()
        assertFalse(record().event("{\"kind\":\"opaque_gap\"}"))
        assertEquals(prior, record().highWatermark())
        assertTrue(status().getString("error").contains("NETWORK_CAPTURE_JOURNAL_FAILED"))
        val saved = requireNotNull(CaptureStore(File(app.filesDir, "network-capture")).find(owner))
        assertEquals(prior, saved.highWatermark())
        assertEquals("NETWORK_CAPTURE_JOURNAL_PARTIAL_INDEX", saved.failure)
        assertEquals(prior.toString(), saved.events(0, 100).getString("nextAfter"))
        assertFalse(saved.event("{\"kind\":\"no_silent_resume\"}"))
    }

    @Test fun oversizedEventFailsExplicitlyRatherThanReturningAFalseEmptyPage() {
        prepare()
        assertTrue(record().event("{\"kind\":\"large_fact\",\"body\":\"" + "x".repeat(8 * 1024 * 1024) + "\"}"))
        rejected("NETWORK_CAPTURE_EVENT_TOO_LARGE") { request("events", input().put("after", "1").put("limit", 100)) }
        assertEquals("2", status().getString("eventHighWatermark"))
        assertEquals("1", request("events", input().put("after", "0").put("limit", 1)).getString("nextAfter"))
    }

    @Test fun coldReaderPreservesCommittedOperationPrefixAndMarksPartialTailAsFailure() {
        prepare()
        File(directory(), "operations.jsonl").appendText("{\"requestId\":\"incomplete")
        val cold = requireNotNull(CaptureStore(File(app.filesDir, "network-capture")).find(owner))
        assertEquals("NETWORK_CAPTURE_OPERATION_PARTIAL_FRAME", cold.failure)
        assertEquals("completed", cold.operation("prepare")!!.getString("state"))
        assertEquals("unresolved", cold.latest!!.state)
        assertFalse(cold.latest!!.producersRetired)
        rejected("NETWORK_CAPTURE_JOURNAL_FAILED") { cold.admit("new-mutation", "start") }
    }

    @Test fun completedStopCanBeReadWithoutReplayingAndNextOwnerCannotAlterOldReceipt() {
        val hash = prepare().getString("planHash")
        val stopped = request("stop", mutation("stop", hash).put("timeoutMs", 0))
        assertEquals("closed", stopped.getString("state"))
        assertTrue(stopped.getBoolean("tunClosed") && stopped.getBoolean("producersRetired"))
        rejected("NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED") { request("stop", mutation("stop", hash).put("timeoutMs", 0)) }
        val oldOwner = JSONObject(owner.toString())
        owner = JSONObject(owner.toString()).put("captureId", "new-${UUID.randomUUID()}")
        val next = prepare()
        val old = request("status", input().put("owner", oldOwner).put("requestId", "stop"))
        assertEquals("closed", old.getString("state"))
        assertEquals(hash, old.getString("planHash"))
        assertEquals("completed", old.getJSONObject("operation").getString("state"))
        assertNotEquals(hash, next.getString("planHash"))
    }
}

/** Robolectric ShadowLinux omits inet_pton; model only that libc boundary, with no name lookup. */
@Implements(Os::class)
class CaptureInetPtonShadow {
    companion object {
        @JvmStatic @Implementation fun inet_pton(family: Int, host: String): InetAddress? {
            if (family == OsConstants.AF_INET) {
                val parts = host.split('.')
                if (parts.size != 4 || parts.any { it.isEmpty() || it.length > 3 || it.any { c -> c !in '0'..'9' } || (it.length > 1 && it[0] == '0') || it.toInt() > 255 }) return null
                return InetAddress.getByAddress(parts.map { it.toInt().toByte() }.toByteArray())
            }
            if (family != OsConstants.AF_INET6 || ':' !in host || host.any { it !in "0123456789abcdefABCDEF:." }) return null
            return try { InetAddress.getByName(host) } catch (_: java.net.UnknownHostException) { null }
        }
    }
}
