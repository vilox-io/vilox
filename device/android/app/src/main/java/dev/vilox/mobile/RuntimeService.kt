package dev.vilox.mobile

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.ServiceInfo
import android.content.pm.PackageManager
import android.os.Binder
import android.os.Build
import android.os.IBinder
import java.io.Closeable
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

/** The operator-started executor is active background work, not a cached App. */
class RuntimeService : Service() {
    override fun onCreate() {
        super.onCreate()
        val notifications = getSystemService(NotificationManager::class.java)
        if (Build.VERSION.SDK_INT >= 26) {
            notifications.createNotificationChannel(NotificationChannel(CHANNEL_ID, "设备自动化", NotificationManager.IMPORTANCE_LOW))
        }
        val notification = notification(this)
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    override fun onBind(intent: Intent): IBinder = Binder()
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int = START_NOT_STICKY

    companion object {
        const val CHANNEL_ID = "vilox-execution"
        private const val NOTIFICATION_ID = 1

        fun notificationsEnabled(context: Context): Boolean {
            if (Build.VERSION.SDK_INT >= 33 && context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return false
            val manager = context.getSystemService(NotificationManager::class.java)
            if (!manager.areNotificationsEnabled()) return false
            return Build.VERSION.SDK_INT < 26 || manager.getNotificationChannel(CHANNEL_ID)?.importance != NotificationManager.IMPORTANCE_NONE
        }

        private fun notification(context: Context): Notification {
            val open = PendingIntent.getActivity(context, 0, Intent(context, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            val builder = if (Build.VERSION.SDK_INT >= 26) Notification.Builder(context, CHANNEL_ID) else {
                @Suppress("DEPRECATION")
                Notification.Builder(context)
            }
            return builder.setSmallIcon(R.drawable.ic_runtime_notification).setContentTitle("Vilox Mobile")
                .setContentText("工作中")
                .setContentIntent(open).setShowWhen(false).setOnlyAlertOnce(true)
                .setOngoing(true).setCategory(Notification.CATEGORY_SERVICE).build()
        }

        /** Also called after the operator grants notification access in Mobile. */
        fun refreshNotification(context: Context) {
            if (RuntimeState.server != null && notificationsEnabled(context)) {
                context.getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, notification(context))
            }
        }

        /** Wait for the actual foreground service before publishing the executor. */
        fun start(context: Context): Closeable {
            val intent = Intent(context, RuntimeService::class.java)
            val ready = CompletableFuture<Unit>()
            val connection = object : ServiceConnection {
                override fun onServiceConnected(name: ComponentName, service: IBinder) { ready.complete(Unit) }
                override fun onServiceDisconnected(name: ComponentName) { ready.completeExceptionally(IllegalStateException("EXECUTOR_SERVICE_DISCONNECTED")) }
            }
            var bound = false
            val release = {
                try {
                    if (bound) {
                        bound = false
                        context.unbindService(connection)
                    }
                } finally {
                    context.stopService(intent)
                }
                Unit
            }
            try {
                if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(intent) else context.startService(intent)
                bound = context.bindService(intent, connection, 0)
                check(bound) { "EXECUTOR_SERVICE_BIND_FAILED" }
                ready.get(5, TimeUnit.SECONDS)
                return Closeable { release() }
            } catch (error: Exception) {
                try { release() } catch (cleanup: Exception) { error.addSuppressed(cleanup) }
                throw error
            }
        }
    }
}
