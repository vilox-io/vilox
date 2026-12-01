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

/** Native API integration must publish each callback as its owned NetworkSession fact. */
fun interface VpnCaptureEvents {
    fun publish(plan: VpnCapturePlan, actualEventJson: String): Boolean
}

/**
 * One live VPN capture. TUN close and tunnel stop are the whole lifecycle:
 * there is no durable receipt, generation reconciliation, or retirement proof
 * after the capture ends.
 */
class VpnCaptureController {
    private class Session(val plan: VpnCapturePlan, val events: VpnCaptureEvents) {
        val changed = java.lang.Object()
        val stopRequested = AtomicBoolean(false)
        val nativeStopSent = AtomicBoolean(false)
        val finished = CountDownLatch(1)
        val nativeLock = Any()
        var state = "prepared"
        var error: String? = null
        var consentPending = false
        var consentActivity: VpnConsentActivity? = null
        var consentSettled = CountDownLatch(1)
        var service: VpnCaptureService? = null
        var dnsResolver: PlatformDnsResolver? = null
        var dnsClosed = true
        var handle = 0L
        var tunClosed = true

        fun producersRetired(): Boolean = handle == 0L && dnsClosed
        fun receipt() = VpnCaptureReceipt(plan.captureId, plan.generation, plan.networkSessionId, plan.routeId, plan.planHash,
            state, plan.apps.toList(), plan.underlyingNetworkHandle, tunClosed, producersRetired(), error)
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
                check(previous.tunClosed && previous.producersRetired() && previous.state in setOf("closed", "failed")) {
                    "VPN_CAPTURE_OWNER_BUSY"
                }
            }
        }
        plan.validateApps(context)
        plan.network(context, rejectOtherVpn = true)
        val session = Session(plan, events)
        session.state = if (VpnService.prepare(context) == null) "prepared" else "consent_required"
        current = session
        return session.receipt()
    }

    fun launchConsent(context: Context, captureId: String, generation: String) {
        check(Looper.myLooper() != Looper.getMainLooper()) { "VPN_BLOCKING_CONSENT_REQUIRES_BACKGROUND_THREAD" }
        val session = selected(captureId, generation)
        synchronized(session.changed) {
            check(session.state in setOf("consent_required", "consent_denied") && !session.stopRequested.get() &&
                !session.consentPending && session.consentActivity == null) { "VPN_CONSENT_NOT_PENDING" }
            session.state = "consent_required"
            session.consentPending = true
            session.consentSettled = CountDownLatch(1)
        }
        try {
            context.startActivity(Intent(context, VpnConsentActivity::class.java)
                .putExtra("captureId", captureId).putExtra("generation", generation).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        } catch (error: Throwable) {
            synchronized(session.changed) {
                session.state = "failed"
                addError(session, error.toString())
                session.stopRequested.set(true)
                session.consentPending = false
                session.consentSettled.countDown()
                session.finished.countDown()
                session.changed.notifyAll()
            }
            throw error
        }
        session.consentSettled.await()
        synchronized(session.changed) {
            check(!session.stopRequested.get()) { "VPN_CONSENT_CANCELLED" }
            when (session.state) {
                "prepared", "consent_denied" -> Unit
                "failed" -> error("VPN_CONSENT_NOT_GRANTED")
                else -> error("VPN_CONSENT_NOT_PENDING")
            }
        }
    }

    internal fun attachConsent(activity: VpnConsentActivity, captureId: String, generation: String): Boolean {
        synchronized(this) {
            val session = current?.takeIf { it.plan.captureId == captureId && it.plan.generation == generation } ?: return false
            synchronized(session.changed) {
                if (!session.consentPending || session.stopRequested.get() || session.state != "consent_required" ||
                    session.consentActivity != null) return false
                session.consentActivity = activity
                return true
            }
        }
    }

    internal fun consentResult(context: Context, captureId: String, generation: String, approved: Boolean) {
        synchronized(this) {
            val session = current?.takeIf { it.plan.captureId == captureId && it.plan.generation == generation } ?: return
            synchronized(session.changed) {
                if (context !== session.consentActivity || !session.consentPending || session.stopRequested.get()) return
                check(session.state == "consent_required") { "VPN_CONSENT_NOT_PENDING" }
                session.state = when {
                    !approved -> "consent_denied"
                    VpnService.prepare(context) == null -> "prepared"
                    else -> {
                        addError(session, "VPN_CONSENT_NOT_GRANTED")
                        "failed"
                    }
                }
                session.consentPending = false
                session.consentSettled.countDown()
                session.changed.notifyAll()
            }
        }
    }

    internal fun consentDestroyed(activity: VpnConsentActivity) {
        synchronized(this) {
            val session = current ?: return
            synchronized(session.changed) {
                if (session.consentActivity !== activity) return
                session.consentActivity = null
                if (!activity.isChangingConfigurations) {
                    session.consentPending = false
                    if (session.stopRequested.get() && session.state in setOf("consent_required", "consent_denied")) session.state = "closed"
                    session.consentSettled.countDown()
                }
                session.changed.notifyAll()
            }
        }
    }

    fun start(context: Context, captureId: String, generation: String): VpnCaptureReceipt {
        val session = selected(captureId, generation)
        synchronized(session.changed) {
            check(session.state == "prepared" && !session.stopRequested.get()) { "VPN_CAPTURE_NOT_PREPARED" }
            check(VpnService.prepare(context) == null) { "VPN_CONSENT_REQUIRED" }
            session.plan.validateApps(context)
            session.plan.network(context, rejectOtherVpn = true)
            session.state = "starting"
        }
        try {
            NativeTunnel.ensureLoaded()
        } catch (error: Throwable) {
            synchronized(session.changed) {
                session.state = "failed"
                addError(session, error.toString())
                session.finished.countDown()
                session.changed.notifyAll()
            }
            throw error
        }
        try {
            val intent = Intent(context, VpnCaptureService::class.java).putExtra("captureId", captureId).putExtra("generation", generation)
            val component = if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(intent) else context.startService(intent)
            check(component != null) { "VPN_SERVICE_DISPATCH_REJECTED" }
        } catch (error: Throwable) {
            synchronized(session.changed) {
                session.state = "failed"
                addError(session, error.toString())
                session.finished.countDown()
                session.changed.notifyAll()
            }
            throw error
        }
        return status(captureId, generation)
    }

    internal fun attach(service: VpnCaptureService, captureId: String, generation: String) {
        val session = selected(captureId, generation)
        synchronized(session.changed) {
            check(session.service == null) { "VPN_SERVICE_OWNER_MISMATCH" }
            session.service = service
        }
        Thread({ run(session, service) }, "vilox-vpn-${session.plan.captureId}").start()
    }

    private fun run(session: Session, service: VpnCaptureService) {
        var parcel: ParcelFileDescriptor? = null
        var detached = false
        try {
            synchronized(session.changed) {
                if (session.stopRequested.get()) {
                    session.state = "closed"
                    return
                }
            }
            val plan = session.plan
            val network = plan.network(service, rejectOtherVpn = true)
            val dnsResolver = PlatformDnsResolver(network)
            synchronized(session.changed) { session.dnsResolver = dnsResolver; session.dnsClosed = false }
            service.observeIdentity(plan, network)
            plan.validateApps(service)
            plan.network(service, rejectOtherVpn = true)
            check(VpnService.prepare(service) == null) { "VPN_CONSENT_REVOKED" }
            parcel = service.establishTunnel(plan, network)
            synchronized(session.changed) { session.tunClosed = false }
            plan.validateApps(service)
            plan.network(service, rejectOtherVpn = false)
            service.showCaptureNotification(plan)
            if (session.stopRequested.get()) {
                parcel.close()
                parcel = null
                synchronized(session.changed) { session.tunClosed = true }
                return
            }
            val configuration = JSONObject().put("proxyAddress", plan.proxyAddress).toString()
            val fd = parcel.detachFd()
            detached = true
            val handle = NativeTunnel.start(fd, configuration, object : NativeTunnel.Callbacks {
                override fun protect(socketFd: Int): Boolean = !session.stopRequested.get() && service.protectSocket(plan, network, socketFd)
                override fun resolveDns(originalQuery: ByteArray): ByteArray = dnsResolver.resolve(originalQuery)
                override fun cancelDns() = dnsResolver.cancel()
                override fun onEvent(actualEventJson: String): Boolean = session.events.publish(plan, actualEventJson)
            })
            synchronized(session.nativeLock) {
                synchronized(session.changed) {
                    session.handle = handle
                    session.state = if (session.stopRequested.get()) "stopping" else "active"
                    session.changed.notifyAll()
                }
                if (session.stopRequested.get()) NativeTunnel.stop(handle)
            }
            val result = JSONObject(NativeTunnel.waitForRetirement(handle, -1))
            result.optString("error").takeIf { it.isNotEmpty() }?.let { synchronized(session.changed) { addError(session, it) } }
            synchronized(session.nativeLock) {
                NativeTunnel.release(handle)
                synchronized(session.changed) { session.handle = 0 }
            }
        } catch (error: Throwable) {
            if (!detached) {
                try { parcel?.close() } catch (closeError: Throwable) { error.addSuppressed(closeError) }
                synchronized(session.changed) { session.tunClosed = true }
            } else if (error is NativeTunnel.StartFailure && error.fdClosed) {
                synchronized(session.changed) { session.tunClosed = true }
            }
            synchronized(session.changed) {
                addError(session, error.toString())
                session.state = "failed"
            }
        } finally {
            val dnsResolver = synchronized(session.changed) { session.dnsResolver }
            if (dnsResolver != null) {
                try {
                    dnsResolver.awaitRetirement()
                    synchronized(session.changed) { session.dnsResolver = null; session.dnsClosed = true }
                } catch (error: Throwable) {
                    synchronized(session.changed) { addError(session, error.toString()) }
                }
            }
            try { service.finishCapture() } catch (error: Throwable) {
                synchronized(session.changed) { addError(session, error.toString()) }
            }
            synchronized(session.changed) {
                if (session.state != "failed") session.state = if (session.error == null) "closed" else "failed"
                session.finished.countDown()
                session.changed.notifyAll()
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
            if (session.state in setOf("prepared", "consent_required", "consent_denied")) {
                session.state = "closed"
                session.consentPending = false
                session.consentSettled.countDown()
                session.finished.countDown()
            } else if (session.state != "failed" && session.state != "closed") {
                session.state = "stopping"
            }
            session.changed.notifyAll()
        }
        val consent = synchronized(session.changed) { session.consentActivity }
        consent?.runOnUiThread { consent.cancelConsent() }
        requestNativeStop(session)
        if (timeoutMs == 0L) return synchronized(session.changed) { session.receipt() }
        val budget = remaining()
        val complete = if (budget < 0) { session.finished.await(); true } else session.finished.await(budget, TimeUnit.MILLISECONDS)
        return synchronized(session.changed) {
            if (complete && session.state != "failed") session.state = "closed"
            session.receipt()
        }
    }

    private fun requestNativeStop(session: Session) = synchronized(session.nativeLock) {
        val handle = synchronized(session.changed) { session.handle }
        if (handle != 0L) {
            if (session.nativeStopSent.compareAndSet(false, true)) NativeTunnel.stop(handle)
        } else {
            synchronized(session.changed) { session.dnsResolver }?.cancel()
        }
    }

    private fun addError(session: Session, error: String?) {
        session.error = listOfNotNull(session.error, error).distinct().joinToString("; ").ifEmpty { null }
    }

    internal fun serviceStopped(service: VpnCaptureService, reason: String) {
        val session = synchronized(this) { current } ?: return
        synchronized(session.changed) {
            if (session.service !== service || session.state == "closed") return
            if (reason != "VPN_STOPPED_BY_USER") addError(session, reason)
            session.stopRequested.set(true)
            if (session.state != "failed") session.state = "stopping"
            session.changed.notifyAll()
        }
        requestNativeStop(session)
    }

    internal fun serviceDestroyed(service: VpnCaptureService, cleanupError: String?) {
        val session = synchronized(this) { current } ?: return
        synchronized(session.changed) {
            if (session.service == null) {
                if (session.state in setOf("starting", "stopping")) {
                    addError(session, "VPN_SERVICE_DESTROYED")
                    session.state = "failed"
                    session.finished.countDown()
                }
            } else if (session.service === service) {
                session.service = null
                if (cleanupError != null) addError(session, cleanupError)
            }
            session.changed.notifyAll()
        }
    }

    fun status(captureId: String, generation: String): VpnCaptureReceipt {
        val session = selected(captureId, generation)
        return synchronized(session.changed) { session.receipt() }
    }

    @Synchronized
    internal fun routingPlan(): VpnCapturePlan? {
        val session = current ?: return null
        return synchronized(session.changed) {
            if (session.state != "active" || session.tunClosed) null else session.plan.frozen()
        }
    }

    @Synchronized
    internal fun routingSnapshot(context: Context, plan: VpnCapturePlan): VpnNetworkSnapshot {
        val session = selected(plan.captureId, plan.generation)
        return synchronized(session.changed) {
            check(session.plan == plan && session.state == "active" && !session.tunClosed) { "VPN_ROUTING_OWNER_CHANGED" }
            VpnNetworkSnapshot.current(context, plan)
        }
    }

    @Synchronized
    private fun selected(captureId: String, generation: String): Session = current?.takeIf {
        it.plan.captureId == captureId && it.plan.generation == generation
    } ?: throw IllegalStateException("VPN_CAPTURE_OWNER_MISMATCH")
}

object VpnCaptureRuntime { val controller = VpnCaptureController() }
