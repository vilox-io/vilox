package dev.vilox.mobile.vpn

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.ProxyInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor

class VpnCaptureService : VpnService() {
    private var selected: VpnCapturePlan? = null
    private var packageReceiver: BroadcastReceiver? = null
    private var networkCallback: ConnectivityManager.NetworkCallback? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            val current = selected
            if (current != null && intent.getStringExtra("captureId") == current.captureId && intent.getStringExtra("generation") == current.generation) {
                VpnCaptureRuntime.controller.serviceStopped(this, "VPN_STOPPED_BY_USER")
            }
            return START_NOT_STICKY
        }
        val captureId = intent?.getStringExtra("captureId") ?: return START_NOT_STICKY
        val generation = intent.getStringExtra("generation") ?: return START_NOT_STICKY
        VpnCaptureRuntime.controller.attach(this, captureId, generation)
        return START_NOT_STICKY
    }

    internal fun establishTunnel(plan: VpnCapturePlan, network: Network): ParcelFileDescriptor {
        val builder = Builder().setSession("Vilox · ${plan.networkSessionId}").setMtu(1500).setBlocking(false)
            .addAddress("192.0.2.1", 32).addAddress("2001:db8::1", 128)
            .addRoute("0.0.0.0", 0).addRoute("::", 0)
            .addDnsServer("192.0.2.2").addDnsServer("2001:db8::2")
            .setUnderlyingNetworks(arrayOf(network))
        for (host in plan.captureHostAddresses) {
            builder.addRoute(host, if (host.contains(':')) 128 else 32)
        }
        for (app in plan.apps) builder.addAllowedApplication(app.packageName)
        if (Build.VERSION.SDK_INT >= 29) {
            val separator = plan.proxyAddress.lastIndexOf(':')
            val host = plan.proxyAddress.substring(0, separator).removeSurrounding("[", "]")
            val port = plan.proxyAddress.substring(separator + 1).toInt()
            builder.setHttpProxy(ProxyInfo.buildDirectProxy(host, port))
        }
        val descriptor = builder.establish() ?: throw IllegalStateException("VPN_ESTABLISH_NOT_AUTHORIZED")
        selected = plan
        return descriptor
    }

    /** Protect and bind the original, not a duplicate socket, before Go connect. */
    internal fun protectSocket(plan: VpnCapturePlan, network: Network, socketFd: Int): Boolean {
        plan.network(this, rejectOtherVpn = false)
        if (!protect(socketFd)) return false
        ParcelFileDescriptor.fromFd(socketFd).use { duplicate -> network.bindSocket(duplicate.fileDescriptor) }
        return true
    }

    internal fun observeIdentity(plan: VpnCapturePlan, network: Network) {
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(context: Context, intent: Intent) {
                val changed = intent.data?.schemeSpecificPart
                val uid = intent.getIntExtra(Intent.EXTRA_UID, -1)
                if (plan.apps.any { it.packageName == changed || it.uid == uid }) {
                    VpnCaptureRuntime.controller.serviceStopped(this@VpnCaptureService, "VPN_TARGET_IDENTITY_CHANGED")
                }
            }
        }
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_PACKAGE_ADDED); addAction(Intent.ACTION_PACKAGE_REMOVED); addAction(Intent.ACTION_PACKAGE_REPLACED)
            addDataScheme("package")
        }
        if (Build.VERSION.SDK_INT >= 33) registerReceiver(receiver, filter, RECEIVER_NOT_EXPORTED) else {
            @Suppress("DEPRECATION")
            registerReceiver(receiver, filter)
        }
        packageReceiver = receiver
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onLost(lost: Network) {
                if (lost == network) VpnCaptureRuntime.controller.serviceStopped(this@VpnCaptureService, "VPN_UNDERLYING_NETWORK_LOST")
            }
            override fun onCapabilitiesChanged(changed: Network, capabilities: NetworkCapabilities) {
                if (changed == network && capabilities.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) {
                    VpnCaptureRuntime.controller.serviceStopped(this@VpnCaptureService, "VPN_UNDERLYING_NETWORK_CHANGED")
                }
            }
        }
        getSystemService(ConnectivityManager::class.java).registerNetworkCallback(NetworkRequest.Builder().clearCapabilities().build(), callback)
        networkCallback = callback
    }

    internal fun showCaptureNotification(plan: VpnCapturePlan) {
        val manager = getSystemService(NotificationManager::class.java)
        if (Build.VERSION.SDK_INT >= 26) manager.createNotificationChannel(NotificationChannel(CHANNEL, "Vilox App 网络捕获", NotificationManager.IMPORTANCE_LOW))
        val stop = Intent(this, VpnCaptureService::class.java).setAction(ACTION_STOP)
            .putExtra("captureId", plan.captureId).putExtra("generation", plan.generation)
        val action = PendingIntent.getService(this, 0, stop, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        val builder = if (Build.VERSION.SDK_INT >= 26) Notification.Builder(this, CHANNEL) else {
            @Suppress("DEPRECATION")
            Notification.Builder(this)
        }
        val notification = builder.setSmallIcon(android.R.drawable.stat_notify_sync).setContentTitle("Vilox App 网络捕获")
            .setContentText(plan.apps.joinToString { it.packageName }).setOngoing(true)
            .addAction(Notification.Action.Builder(null, "停止捕获", action).build()).build()
        if (Build.VERSION.SDK_INT >= 34) startForeground(NOTIFICATION, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
        else startForeground(NOTIFICATION, notification)
    }

    internal fun finishCapture() {
        @Suppress("DEPRECATION")
        stopForeground(true)
        stopSelf()
    }

    override fun onRevoke() {
        VpnCaptureRuntime.controller.serviceStopped(this, "VPN_CONSENT_REVOKED")
        super.onRevoke()
    }

    override fun onDestroy() {
        VpnCaptureRuntime.controller.serviceStopped(this, "VPN_SERVICE_DESTROYED")
        var cleanupError: Throwable? = null
        fun cleanup(operation: () -> Unit) {
            try { operation() } catch (error: Throwable) {
                if (cleanupError == null) cleanupError = error else cleanupError!!.addSuppressed(error)
            }
        }
        packageReceiver?.let { cleanup { unregisterReceiver(it) } }
        networkCallback?.let { cleanup { getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(it) } }
        packageReceiver = null
        networkCallback = null
        cleanup { super.onDestroy() }
        VpnCaptureRuntime.controller.serviceDestroyed(this, cleanupError?.toString())
    }

    companion object {
        const val CHANNEL = "vilox_app_network_capture"
        const val NOTIFICATION = 19283
        const val ACTION_STOP = "dev.vilox.mobile.vpn.STOP"
    }
}
