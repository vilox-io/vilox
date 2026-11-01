package dev.vilox.mobile.vpn

import android.Manifest
import android.app.Application
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.NetworkInfo
import android.os.Build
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
import org.robolectric.shadows.ShadowNetwork
import org.robolectric.shadows.ShadowNetworkCapabilities
import org.robolectric.shadows.ShadowNetworkInfo
import org.robolectric.shadows.ShadowVpnService

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35])
@GraphicsMode(GraphicsMode.Mode.LEGACY)
class VpnCapturePlanTest {
    private lateinit var app: Application
    private lateinit var plan: VpnCapturePlan
    private val events = VpnCaptureEvents { _, _ -> true }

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
        plan = VpnCapturePlan("capture-${java.util.UUID.randomUUID()}", "generation-1", "network-session-1", "route-1", "frozen-plan-sha", listOf(AllowedCaptureApp("fixture.target", 10321)), "127.0.0.1:18181", "192.0.2.53:53", network.networkHandle)
        ShadowVpnService.setPrepareResult(null)
    }

    private fun install(name: String, uid: Int) {
        shadowOf(app.packageManager).installPackage(PackageInfo().apply {
            packageName = name
            applicationInfo = ApplicationInfo().apply { packageName = name; this.uid = uid }
        })
        shadowOf(app.packageManager).setPackagesForUid(uid, name)
    }
    private fun rejects(code: String, operation: () -> Unit) {
        try { operation(); fail("accepted $code") } catch (error: IllegalArgumentException) {
            assertTrue(error.toString(), error.message.orEmpty().contains(code))
        } catch (error: IllegalStateException) {
            assertTrue(error.toString(), error.message.orEmpty().contains(code))
        }
    }

    @Test fun requiresExactNonemptyUidAllowlist() {
        rejects("VPN_EXACT_APP_ALLOWLIST_REQUIRED") { plan.copy(apps = emptyList()).validateApps(app) }
        rejects("VPN_EXACT_APP_ALLOWLIST_REQUIRED") { plan.copy(apps = plan.apps + plan.apps).validateApps(app) }
        rejects("VPN_TARGET_UID_CHANGED") { plan.copy(apps = listOf(AllowedCaptureApp("fixture.target", 10322))).validateApps(app) }
    }
    @Test fun rejectsExtraSharedUidAppRatherThanCapturingIt() {
        install("fixture.sibling", 10321)
        shadowOf(app.packageManager).setPackagesForUid(10321, "fixture.target", "fixture.sibling")
        rejects("VPN_SHARED_UID_NOT_AUTHORIZED") { plan.validateApps(app) }
        plan.copy(apps = plan.apps + AllowedCaptureApp("fixture.sibling", 10321)).validateApps(app)
    }
    @Test fun rejectsAgentUidEvenWhenPackageNameDiffers() {
        install("fixture.agentSibling", app.applicationInfo.uid)
        rejects("VPN_TARGET_UID_CHANGED") { plan.copy(apps = listOf(AllowedCaptureApp("fixture.agentSibling", app.applicationInfo.uid))).validateApps(app) }
    }
    @Test fun requiresFullPackageVisibilityOnApi30AndLater() {
        if (Build.VERSION.SDK_INT >= 30) {
            shadowOf(app).denyPermissions(Manifest.permission.QUERY_ALL_PACKAGES)
            rejects("VPN_PACKAGE_VISIBILITY_INCOMPLETE") { plan.validateApps(app) }
        }
    }
    @Test fun freezesCallerAllowlistAndRejectsStaleOwner() {
        val mutableApps = plan.apps.toMutableList()
        val controller = VpnCaptureController()
        controller.prepare(app, plan.copy(apps = mutableApps), events)
        mutableApps.clear()
        assertEquals(listOf(AllowedCaptureApp("fixture.target", 10321)), controller.status(plan.captureId, plan.generation).apps)
        rejects("VPN_CAPTURE_OWNER_MISMATCH") { controller.status(plan.captureId, "stale-generation") }
        rejects("VPN_CAPTURE_OWNER_BUSY") { controller.prepare(app, plan.copy(captureId = "other"), events) }
    }
    @Test fun consentResultCannotBypassActualPlatformGrant() {
        val controller = VpnCaptureController()
        ShadowVpnService.setPrepareResult(Intent("actual.system.consent"))
        assertEquals("consent_required", controller.prepare(app, plan, events).state)
        controller.launchConsent(app, plan.captureId, plan.generation)
        val intent = shadowOf(app).nextStartedActivity
        assertEquals(VpnConsentActivity::class.java.name, intent.component!!.className)
        rejects("VPN_CAPTURE_NOT_PREPARED") { controller.start(app, plan.captureId, plan.generation) }
        controller.consentResult(app, plan.captureId, plan.generation, true)
        assertEquals("consent_denied", controller.status(plan.captureId, plan.generation).state)
    }
    @Test fun exactGrantAllowsPreparedStateWithoutStartingVpn() {
        val controller = VpnCaptureController()
        ShadowVpnService.setPrepareResult(Intent("actual.system.consent"))
        controller.prepare(app, plan, events)
        ShadowVpnService.setPrepareResult(null)
        controller.consentResult(app, plan.captureId, plan.generation, true)
        assertEquals("prepared", controller.status(plan.captureId, plan.generation).state)
    }
    @Test fun stopBeforeEffectReleasesOwnerWithoutLoadingJni() {
        val controller = VpnCaptureController()
        controller.prepare(app, plan, events)
        val stopped = controller.stop(plan.captureId, plan.generation, 0)
        assertEquals("closed", stopped.state)
        assertTrue(stopped.tunClosed && stopped.producersRetired)
        assertEquals("prepared", controller.prepare(app, plan.copy(captureId = "new-owner"), events).state)
    }
    @Test fun cancellationWaitsForActualConsentActivityDestroyCallback() {
        val controller = VpnCaptureRuntime.controller
        ShadowVpnService.setPrepareResult(Intent("actual.system.consent"))
        controller.prepare(app, plan, events)
        controller.launchConsent(app, plan.captureId, plan.generation)
        val activity = Robolectric.buildActivity(VpnConsentActivity::class.java, shadowOf(app).nextStartedActivity).create().start().resume()
        val stopped = controller.stop(plan.captureId, plan.generation, 0)
        assertFalse(stopped.producersRetired)
        rejects("VPN_CAPTURE_OWNER_BUSY") { controller.prepare(app, plan.copy(captureId = "new-owner"), events) }
        activity.pause().stop().destroy()
        val closed = controller.status(plan.captureId, plan.generation)
        assertEquals("closed", closed.state)
        assertTrue(closed.producersRetired)
    }
    @Test fun lateConsentDispatchCannotRetireUntilItsActualActivityIsDestroyed() {
        val controller = VpnCaptureRuntime.controller
        ShadowVpnService.setPrepareResult(Intent("actual.system.consent"))
        controller.prepare(app, plan, events)
        controller.launchConsent(app, plan.captureId, plan.generation)
        val intent = shadowOf(app).nextStartedActivity
        assertFalse(controller.stop(plan.captureId, plan.generation, 0).producersRetired)
        rejects("VPN_CAPTURE_OWNER_BUSY") { controller.prepare(app, plan.copy(captureId = "new-owner"), events) }
        val activity = Robolectric.buildActivity(VpnConsentActivity::class.java, intent).create()
        assertTrue(activity.get().isFinishing)
        assertFalse(controller.status(plan.captureId, plan.generation).producersRetired)
        activity.destroy()
        assertTrue(controller.status(plan.captureId, plan.generation).producersRetired)
    }
    @Test fun zeroBudgetStopDoesNotBlockBehindAnotherStopOwner() {
        val controller = VpnCaptureController()
        controller.prepare(app, plan, events)
        val currentField = VpnCaptureController::class.java.getDeclaredField("current").apply { isAccessible = true }
        val current = requireNotNull(currentField.get(controller))
        val lockField = current.javaClass.getDeclaredField("stopLock").apply { isAccessible = true }
        val lock = lockField.get(current) as java.util.concurrent.locks.ReentrantLock
        val held = java.util.concurrent.CountDownLatch(1)
        val release = java.util.concurrent.CountDownLatch(1)
        val owner = Thread { lock.lock(); try { held.countDown(); release.await() } finally { lock.unlock() } }
        owner.start()
        try {
            assertTrue(held.await(5, java.util.concurrent.TimeUnit.SECONDS))
            val began = System.nanoTime()
            val immediate = controller.stop(plan.captureId, plan.generation, 0)
            assertFalse(immediate.producersRetired)
            assertTrue("zero-budget stop blocked", System.nanoTime() - began < 1_000_000_000)
        } finally { release.countDown(); owner.join(5000) }
        assertTrue(controller.stop(plan.captureId, plan.generation, 0).producersRetired)
    }
    @Test fun refusesMissingFrozenNetworkAndOtherVpn() {
        rejects("VPN_UNDERLYING_NETWORK_CHANGED") { plan.copy(underlyingNetworkHandle = 42).network(app, true) }
        val network = ShadowNetwork.newInstance(99)
        val connectivity = shadowOf(app.getSystemService(ConnectivityManager::class.java))
        connectivity.addNetwork(network, ShadowNetworkInfo.newInstance(NetworkInfo.DetailedState.CONNECTED, ConnectivityManager.TYPE_VPN, 0, true, true))
        val caps = ShadowNetworkCapabilities.newInstance()
        shadowOf(caps).addTransportType(NetworkCapabilities.TRANSPORT_VPN)
        connectivity.setNetworkCapabilities(network, caps)
        rejects("VPN_OTHER_SESSION_ACTIVE") { VpnCaptureController().prepare(app, plan, events) }
    }
}
