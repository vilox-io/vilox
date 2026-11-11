package dev.vilox.mobile.vpn

import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import android.os.Looper
import android.os.SystemClock
import org.json.JSONObject
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.locks.ReentrantLock

/** Native API integration must publish each callback as its owned NetworkSession fact. */
fun interface VpnCaptureEvents {
    fun publish(plan: VpnCapturePlan, actualEventJson: String): Boolean
}

class VpnCaptureController {
    private class Session(val plan: VpnCapturePlan, val events: VpnCaptureEvents, var state: String) {
        val changed = java.lang.Object()
        val stopRequested = AtomicBoolean(false)
        val finished = CountDownLatch(1)
        val serviceDestroyed = CountDownLatch(1)
        val nativeLock = Any()
        val stopLock = ReentrantLock()
        var serviceCleanupError: String? = null
        var consentPending = false
        var consentActivity: VpnConsentActivity? = null
        var consentDestroyed = CountDownLatch(0)
        var service: VpnCaptureService? = null
        var dnsResolver: PlatformDnsResolver? = null
        var dnsRetired = true
        var handle = 0L
        var tunClosed = true
        var retired = true
        var error: String? = null
        fun receipt() = VpnCaptureReceipt(plan.captureId, plan.generation, plan.networkSessionId, plan.routeId, plan.planHash,
            state, plan.apps.toList(), plan.underlyingNetworkHandle, tunClosed, retired && dnsRetired && handle == 0L && finished.count == 0L && consentDestroyed.count == 0L && (service == null || (serviceDestroyed.count == 0L && serviceCleanupError == null)), error)
    }
    private var current: Session? = null

    @Synchronized
    fun prepare(context: Context, requested: VpnCapturePlan, events: VpnCaptureEvents): VpnCaptureReceipt {
        check(Build.VERSION.SDK_INT >= 29) { "VPN_PLATFORM_DNS_UNAVAILABLE" }
        val plan = requested.frozen()
        val previous = current
        if (previous != null) {
            synchronized(previous.changed) {
                if (previous.plan == plan) return previous.receipt()
                check(previous.receipt().producersRetired && previous.tunClosed && previous.state in setOf("closed", "failed")) { "VPN_CAPTURE_OWNER_BUSY" }
            }
        }
        plan.validateApps(context)
        plan.network(context, rejectOtherVpn = true)
        val session = Session(plan, events, if (VpnService.prepare(context) == null) "prepared" else "consent_required")
        current = session
        return session.receipt()
    }

    /** A pending request owns admission; only an admitted Activity owns destruction. */
    fun launchConsent(context: Context, captureId: String, generation: String) {
        check(Looper.myLooper() != Looper.getMainLooper()) { "VPN_BLOCKING_CONSENT_REQUIRES_BACKGROUND_THREAD" }
        val session = selected(captureId, generation)
        synchronized(session.changed) {
            check(session.state in setOf("consent_required", "consent_denied") && !session.stopRequested.get() && !session.consentPending && session.consentDestroyed.count == 0L) { "VPN_CONSENT_NOT_PENDING" }
            session.state = "consent_required"
            session.consentPending = true
        }
        try {
            context.startActivity(Intent(context, VpnConsentActivity::class.java)
                .putExtra("captureId", captureId).putExtra("generation", generation).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        } catch (error: Throwable) {
            // Fence any late delivery before retiring this pending admission.
            // An already admitted Activity still owns its actual onDestroy.
            val consent = synchronized(session.changed) {
                session.state = "unresolved"
                addError(session, error.toString())
                session.stopRequested.set(true)
                session.consentPending = false
                session.finished.countDown()
                changed(session)
                session.consentActivity
            }
            consent?.runOnUiThread { consent.cancelConsent() }
            throw error
        }
        // A configuration handoff can have no live Activity while the original
        // request still awaits a result. Cancellation closes admission, whereas
        // every already admitted instance must deliver its real onDestroy.
        synchronized(session.changed) {
            while (session.consentPending || session.consentDestroyed.count != 0L) session.changed.wait()
            check(!session.stopRequested.get()) { "VPN_CONSENT_CANCELLED" }
            when (session.state) {
                "prepared", "consent_denied" -> Unit
                "failed" -> error("VPN_CONSENT_NOT_GRANTED")
                else -> error("VPN_CONSENT_RESULT_UNCONFIRMED")
            }
        }
    }

    internal fun attachConsent(activity: VpnConsentActivity, captureId: String, generation: String): Boolean {
        synchronized(this) {
            val session = current?.takeIf { it.plan.captureId == captureId && it.plan.generation == generation } ?: return false
            synchronized(session.changed) {
                if (!session.consentPending || session.stopRequested.get() || session.state != "consent_required" || session.consentActivity != null) return false
                session.consentActivity = activity
                session.consentDestroyed = CountDownLatch(1)
                return true
            }
        }
    }

    internal fun consentResult(context: Context, captureId: String, generation: String, approved: Boolean) {
        synchronized(this) {
            val session = current?.takeIf { it.plan.captureId == captureId && it.plan.generation == generation } ?: return
            synchronized(session.changed) {
                // A stale or rejected Activity cannot publish for its successor.
                if (context !== session.consentActivity || !session.consentPending || session.stopRequested.get()) return
                check(session.state == "consent_required") { "VPN_CONSENT_NOT_PENDING" }
                session.state = when {
                    !approved -> "consent_denied"
                    VpnService.prepare(context) == null -> "prepared"
                    else -> {
                        addError(session, "VPN_CONSENT_NOT_GRANTED")
                        // No TUN producer was started; actual Activity destruction
                        // remains independently guarded by consentDestroyed.
                        session.finished.countDown()
                        "failed"
                    }
                }
                changed(session)
            }
        }
    }

    internal fun consentDestroyed(activity: VpnConsentActivity) {
        synchronized(this) {
            val session = current ?: return
            synchronized(session.changed) {
                if (session.consentActivity !== activity) return
                session.consentActivity = null
                session.consentDestroyed.countDown()
                if (!activity.isChangingConfigurations || session.stopRequested.get() || session.state != "consent_required") session.consentPending = false
                changed(session)
            }
        }
    }

    fun start(context: Context, captureId: String, generation: String): VpnCaptureReceipt {
        val session = selected(captureId, generation)
        synchronized(session.changed) {
            check(session.state == "prepared" && session.consentDestroyed.count == 0L && !session.stopRequested.get()) { "VPN_CAPTURE_NOT_PREPARED" }
            check(VpnService.prepare(context) == null) { "VPN_CONSENT_REQUIRED" }
            session.plan.validateApps(context)
            session.plan.network(context, rejectOtherVpn = true)
            session.state = "starting"
            session.retired = false
        }
        try { NativeTunnel.ensureLoaded() } catch (error: Throwable) {
            synchronized(session.changed) {
                session.state = "failed"; session.retired = true; session.error = error.toString()
                session.finished.countDown()
                changed(session)
            }
            throw error
        }
        try {
            val intent = Intent(context, VpnCaptureService::class.java).putExtra("captureId", captureId).putExtra("generation", generation)
            val component = if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(intent) else context.startService(intent)
            check(component != null) { "VPN_SERVICE_DISPATCH_REJECTED" }
        } catch (error: Throwable) {
            // A platform dispatch failure cannot prove a late Service will not attach.
            synchronized(session.changed) { session.state = "unresolved"; session.error = error.toString(); session.stopRequested.set(true); changed(session) }
            throw error
        }
        return status(captureId, generation)
    }

    internal fun attach(service: VpnCaptureService, captureId: String, generation: String) {
        val session = selected(captureId, generation)
        synchronized(session.changed) {
            check(session.state in setOf("starting", "stopping", "unresolved") && session.service == null) { "VPN_SERVICE_OWNER_MISMATCH" }
            session.service = service
        }
        Thread({ run(session, service) }, "vilox-vpn-${session.plan.captureId}").start()
    }

    private fun run(session: Session, service: VpnCaptureService) {
        var parcel: ParcelFileDescriptor? = null
        var detached = false
        var confirmedRetired = false
        var confirmedTunClosed = false
        try {
            if (session.stopRequested.get()) {
                synchronized(session.changed) { session.retired = true; session.tunClosed = true; session.state = "retiring" }
                return
            }
            val plan = session.plan
            val network = plan.network(service, rejectOtherVpn = true)
            val dnsResolver = PlatformDnsResolver(network)
            synchronized(session.changed) { session.dnsResolver = dnsResolver; session.dnsRetired = false }
            service.observeIdentity(plan, network)
            plan.validateApps(service)
            plan.network(service, rejectOtherVpn = true)
            check(VpnService.prepare(service) == null) { "VPN_CONSENT_REVOKED" }
            parcel = service.establishTunnel(plan, network)
            synchronized(session.changed) { session.tunClosed = false }
            // Builder resolves package names in the system process. Recheck
            // with observers already active before any native packet dispatch.
            plan.validateApps(service)
            plan.network(service, rejectOtherVpn = false)
            service.showCaptureNotification(plan)
            if (session.stopRequested.get()) {
                parcel.close()
                parcel = null
                synchronized(session.changed) { session.tunClosed = true; session.retired = true; session.state = "retiring" }
                return
            }
            // dnsAddress is an observed plan snapshot, not a chosen resolver.
            // Android resolves each raw transaction on the pinned Network.
            val configuration = JSONObject().put("proxyAddress", plan.proxyAddress).toString()
            val fd = parcel.detachFd()
            detached = true // JNI takes ownership on entry even when construction fails.
            val handle = NativeTunnel.start(fd, configuration, object : NativeTunnel.Callbacks {
                override fun protect(socketFd: Int): Boolean = !session.stopRequested.get() && service.protectSocket(plan, network, socketFd)
                override fun resolveDns(originalQuery: ByteArray): ByteArray = dnsResolver.resolve(originalQuery)
                override fun cancelDns() = dnsResolver.cancel()
                override fun onEvent(actualEventJson: String): Boolean = session.events.publish(plan, actualEventJson)
            })
            synchronized(session.nativeLock) {
                synchronized(session.changed) {
                    session.handle = handle; session.state = if (session.stopRequested.get()) "stopping" else "active"
                    changed(session)
                }
                if (session.stopRequested.get()) NativeTunnel.stop(handle)
            }
            val result = JSONObject(NativeTunnel.waitForRetirement(handle, -1))
            synchronized(session.changed) {
                session.retired = result.getBoolean("retired")
                session.tunClosed = session.retired && !result.has("retirementError")
                confirmedRetired = session.retired
                confirmedTunClosed = session.tunClosed
                session.error = listOfNotNull(session.error, if (result.has("error")) result.getString("error") else null).distinct().joinToString("; ").ifEmpty { null }
                session.state = if (session.retired && session.tunClosed) "retiring" else "unresolved"
                changed(session)
            }
            if (result.getBoolean("retired")) {
                synchronized(session.nativeLock) {
                    NativeTunnel.release(handle)
                    synchronized(session.changed) { session.handle = 0 }
                }
            }
        } catch (error: Throwable) {
            var closeError: Throwable? = null
            if (!detached) {
                try { parcel?.close() } catch (failed: Throwable) { closeError = failed }
            }
            synchronized(session.changed) {
                session.error = listOfNotNull(error.toString(), closeError?.toString()).joinToString("; ")
                if (!detached) {
                    session.retired = closeError == null
                    session.tunClosed = closeError == null
                } else if (session.handle == 0L && error is NativeTunnel.StartFailure) {
                    session.retired = error.fdClosed
                    session.tunClosed = error.fdClosed
                } else {
                    session.retired = confirmedRetired
                    session.tunClosed = confirmedTunClosed
                }
                // Unknown adoption or a retained JNI handle remains owned.
                session.state = if (session.retired && session.tunClosed && session.handle == 0L) "failed" else "unresolved"
                changed(session)
            }
        } finally {
            try {
                synchronized(session.changed) { session.dnsResolver }?.awaitRetirement()
                synchronized(session.changed) { session.dnsRetired = true }
            } catch (error: Throwable) {
                synchronized(session.changed) { addError(session, error.toString()); session.state = "unresolved" }
            }
            val retired = synchronized(session.changed) { session.retired && session.tunClosed && session.dnsRetired }
            if (retired) {
                try {
                    service.finishCapture()
                    session.serviceDestroyed.await()
                    synchronized(session.changed) {
                        if (session.serviceCleanupError != null) session.state = "unresolved"
                        else if (session.state == "retiring") session.state = "closed"
                    }
                } catch (error: Throwable) {
                    synchronized(session.changed) { session.error = listOfNotNull(session.error, error.toString()).joinToString("; "); session.state = "unresolved" }
                }
            }
            synchronized(session.changed) {
                session.finished.countDown()
                changed(session)
            }
        }
    }

    /** Call on an executor thread. -1 has no implicit deadline; 0 only requests Stop. */
    fun stop(captureId: String, generation: String, timeoutMs: Long = -1): VpnCaptureReceipt {
        require(timeoutMs >= -1) { "VPN_WAIT_BUDGET_INVALID" }
        check(timeoutMs == 0L || Looper.myLooper() != Looper.getMainLooper()) { "VPN_BLOCKING_STOP_REQUIRES_BACKGROUND_THREAD" }
        val session = selected(captureId, generation)
        val began = SystemClock.elapsedRealtime()
        fun remaining(): Long = if (timeoutMs < 0) -1 else maxOf(0, timeoutMs - (SystemClock.elapsedRealtime() - began))
        synchronized(session.changed) {
            session.stopRequested.set(true)
            // This cancels future admission, not an actual producer's lifetime.
            // Late/recreated Activities must fail attach before system consent.
            session.consentPending = false
            changed(session)
        }
        val acquired = if (timeoutMs < 0) { session.stopLock.lockInterruptibly(); true }
            else session.stopLock.tryLock(remaining(), TimeUnit.MILLISECONDS)
        if (!acquired) return synchronized(session.changed) { session.receipt() }
        try {
            fun await(latch: CountDownLatch): Boolean {
                val budget = remaining()
                return if (budget < 0) { latch.await(); true } else latch.await(budget, TimeUnit.MILLISECONDS)
            }
            synchronized(session.changed) {
                session.stopRequested.set(true)
                if (session.state in setOf("prepared", "consent_required", "consent_denied")) {
                    session.state = if (session.consentDestroyed.count == 0L) "closed" else "stopping"
                    session.finished.countDown()
                } else if (!session.retired) session.state = "stopping"
                changed(session)
            }
            val consent = synchronized(session.changed) { session.consentActivity }
            consent?.runOnUiThread { consent.cancelConsent() }
            requestNativeStop(session)
            if (!await(session.finished) || !await(session.consentDestroyed)) {
                synchronized(session.changed) {
                    session.state = if (timeoutMs == 0L) "stopping" else "unresolved"
                    changed(session)
                    return session.receipt()
                }
            }
            // Handle reconciliation belongs to this admitted Stop. Status
            // only observes the resulting lifecycle and never calls Stop.
            synchronized(session.nativeLock) {
                val handle = synchronized(session.changed) { session.handle }
                if (handle != 0L) {
                    val result = JSONObject(NativeTunnel.waitForRetirement(handle, remaining()))
                    synchronized(session.changed) {
                        session.retired = result.getBoolean("retired")
                        session.tunClosed = session.retired && !result.has("retirementError")
                        addError(session, if (result.has("error")) result.getString("error") else null)
                    }
                    if (result.getBoolean("retired")) {
                        NativeTunnel.release(handle)
                        synchronized(session.changed) { session.handle = 0 }
                    }
                }
            }
            val service = synchronized(session.changed) { if (session.retired && session.tunClosed && session.dnsRetired) session.service else null }
            if (service != null && session.serviceDestroyed.count != 0L) {
                service.finishCapture()
                await(session.serviceDestroyed)
            }
            synchronized(session.changed) {
                val complete = session.retired && session.tunClosed && session.dnsRetired && session.handle == 0L && session.consentDestroyed.count == 0L &&
                    (session.service == null || (session.serviceDestroyed.count == 0L && session.serviceCleanupError == null))
                session.state = if (complete) "closed" else "unresolved"
                changed(session)
                return session.receipt()
            }
        } finally { session.stopLock.unlock() }
    }

    private fun requestNativeStop(session: Session) = synchronized(session.nativeLock) {
        val handle = synchronized(session.changed) { session.handle }
        if (handle != 0L) NativeTunnel.stop(handle)
        else synchronized(session.changed) { session.dnsResolver }?.cancel()
    }

    private fun addError(session: Session, error: String?) {
        session.error = listOfNotNull(session.error, error).distinct().joinToString("; ").ifEmpty { null }
    }

    internal fun serviceStopped(service: VpnCaptureService, reason: String) {
        val session = synchronized(this) { current } ?: return
        synchronized(session.changed) {
            if (session.service !== service || session.retired) return
            addError(session, reason)
            session.stopRequested.set(true)
            session.state = "stopping"
            changed(session)
        }
        requestNativeStop(session)
    }

    internal fun serviceDestroyed(service: VpnCaptureService, cleanupError: String?) {
        val session = synchronized(this) { current } ?: return
        synchronized(session.changed) {
            if (session.service !== service) return
            session.serviceCleanupError = cleanupError
            addError(session, cleanupError)
            session.serviceDestroyed.countDown()
            changed(session)
        }
    }

    fun status(captureId: String, generation: String): VpnCaptureReceipt {
        val session = selected(captureId, generation)
        return synchronized(session.changed) { session.receipt() }
    }

    /** Waits for existing lifecycle work, never dispatches Start or Stop. */
    internal fun awaitSettlement(captureId: String, generation: String, kind: String, current: () -> Unit): VpnCaptureReceipt {
        val session = selected(captureId, generation)
        synchronized(session.changed) {
            while (true) {
                current()
                val receipt = session.receipt()
                val pending = when (kind) {
                    "start" -> session.state == "starting"
                    "stop" -> session.state in setOf("stopping", "retiring") ||
                        session.state == "closed" && !receipt.producersRetired ||
                        session.state == "failed" && session.retired && session.finished.count != 0L
                    else -> false
                }
                if (!pending) return receipt
                session.changed.wait()
            }
        }
    }

    // Called only under changed. The final producer/Activity/Service callbacks
    // can finish a previously admitted zero-budget Stop without another Stop.
    private fun changed(session: Session) {
        if (session.stopRequested.get() && session.tunClosed && session.receipt().producersRetired) session.state = "closed"
        session.changed.notifyAll()
    }

    @Synchronized
    internal fun routingPlan(): VpnCapturePlan? {
        val session = current ?: return null
        return synchronized(session.changed) {
            if (session.tunClosed || session.retired || session.stopRequested.get()) null else session.plan.frozen()
        }
    }

    @Synchronized
    internal fun routingSnapshot(context: Context, plan: VpnCapturePlan): VpnNetworkSnapshot {
        val session = selected(plan.captureId, plan.generation)
        return synchronized(session.changed) {
            // The store checked this exact live owner before entry. Recheck
            // under the current-session lock so replacement cannot lend its
            // VPN identity to an earlier capture's routing observation.
            check(session.plan == plan && !session.tunClosed && !session.retired && !session.stopRequested.get()) { "VPN_ROUTING_OWNER_CHANGED" }
            VpnNetworkSnapshot.current(context, plan)
        }
    }

    @Synchronized
    private fun selected(captureId: String, generation: String): Session = current?.takeIf {
        it.plan.captureId == captureId && it.plan.generation == generation
    } ?: throw IllegalStateException("VPN_CAPTURE_OWNER_MISMATCH")
}

object VpnCaptureRuntime { val controller = VpnCaptureController() }
