package dev.vilox.mobile

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.net.ServerSocket

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35])
class RuntimeServiceTest {
    @Test fun notificationAccessIncludesBothRuntimePermissionAndChannelSettings() {
        val context = RuntimeEnvironment.getApplication()
        val manager = context.getSystemService(NotificationManager::class.java)
        shadowOf(manager).setNotificationsEnabled(false)
        assertFalse(RuntimeService.notificationsEnabled(context))
        shadowOf(manager).setNotificationsEnabled(true)
        if (Build.VERSION.SDK_INT >= 33) {
            shadowOf(context).denyPermissions(Manifest.permission.POST_NOTIFICATIONS)
            assertFalse(RuntimeService.notificationsEnabled(context))
            shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        }
        assertTrue(RuntimeService.notificationsEnabled(context))
        if (Build.VERSION.SDK_INT >= 26) {
            manager.createNotificationChannel(NotificationChannel(RuntimeService.CHANNEL_ID, "test", NotificationManager.IMPORTANCE_NONE))
            assertFalse(RuntimeService.notificationsEnabled(context))
        }
    }

    @Test fun grantingPermissionCanShowTheWorkingNotificationWithoutRestartingTheExecutor() {
        val context = RuntimeEnvironment.getApplication()
        if (Build.VERSION.SDK_INT >= 33) shadowOf(context).denyPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val manager = context.getSystemService(NotificationManager::class.java)
        val controller = Robolectric.buildService(RuntimeService::class.java).create()
        val server = ServerSocket(0)
        try {
            RuntimeState.server = server
            if (Build.VERSION.SDK_INT >= 33) {
                assertFalse(RuntimeService.notificationsEnabled(context))
                shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
            }
            RuntimeService.refreshNotification(context)
            val active = manager.activeNotifications.single()
            assertEquals("Vilox Mobile", active.notification.extras.getString(Notification.EXTRA_TITLE))
            assertEquals("工作中", active.notification.extras.getString(Notification.EXTRA_TEXT))
            RuntimeService.refreshNotification(context)
            assertEquals(active.id, manager.activeNotifications.single().id)
        } finally {
            RuntimeState.server = null
            server.close()
            controller.destroy()
        }
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun activeExecutionIsVisibleAndDoesNotRestartAfterBeingStopped() {
        val controller = Robolectric.buildService(RuntimeService::class.java).create()
        val service = controller.get()
        val shadow = shadowOf(service)
        try {
            val notification = shadow.lastForegroundNotification
            assertNotNull(notification)
            assertTrue(shadow.isLastForegroundNotificationAttached)
            assertTrue(notification.flags and Notification.FLAG_ONGOING_EVENT != 0)
            assertEquals("Vilox Mobile", notification.extras.getString(Notification.EXTRA_TITLE))
            assertEquals("工作中", notification.extras.getString(Notification.EXTRA_TEXT))
            assertNotNull(notification.contentIntent)
            if (Build.VERSION.SDK_INT >= 34) assertEquals(ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE, service.foregroundServiceType)
            assertEquals(Service.START_NOT_STICKY, service.onStartCommand(Intent(), 0, 1))
        } finally {
            controller.destroy()
        }
        assertFalse(shadow.isLastForegroundNotificationAttached)
    }

    @Test fun foregroundStartFailureIsNotPublishedAsAConnectedService() {
        val controller = Robolectric.buildService(RuntimeService::class.java)
        val service = controller.get()
        val shadow = shadowOf(service)
        val refusal = SecurityException("foreground service not allowed")
        shadow.setThrowInStartForeground(refusal)
        val error = assertThrows(Exception::class.java) { controller.create() }
        assertTrue(generateSequence<Throwable>(error) { it.cause }.any { it === refusal })
        assertFalse(shadow.isLastForegroundNotificationAttached)
    }
}
