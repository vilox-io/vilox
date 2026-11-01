package dev.vilox.mobile

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import dev.vilox.mobile.protocol.NativeActResult
import dev.vilox.mobile.protocol.NativeActTiming
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowInstrumentation
import java.net.ServerSocket

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35])
class RuntimeServiceTest {
    private fun runtime() = NativeRuntime(ShadowInstrumentation.getInstrumentation().uiAutomation,
        BootstrapConfig("device", "prepare_test", listOf("example.app"), "127.0.0.1", 37191,
            "/data/local/tmp/vilox-app-command-prepare_test.sh"), RuntimeEnvironment.getApplication(), 0)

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
        val runtime = runtime()
        try {
            RuntimeState.server = server
            RuntimeState.runtime = runtime
            if (Build.VERSION.SDK_INT >= 33) {
                assertFalse(RuntimeService.notificationsEnabled(context))
                shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
            }
            RuntimeService.refreshNotification(context)
            val active = manager.activeNotifications.single()
            assertEquals("Vilox Agent", active.notification.extras.getString(Notification.EXTRA_TITLE))
            assertEquals("Vilox 正在控制此设备", active.notification.extras.getString(Notification.EXTRA_TEXT))
            assertEquals("停止设备控制", active.notification.actions.single().title.toString())
            RuntimeService.refreshNotification(context)
            assertEquals(active.id, manager.activeNotifications.single().id)
        } finally {
            RuntimeState.server = null
            RuntimeState.runtime = null
            runtime.close()
            server.close()
            controller.destroy()
        }
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun foregroundBootstrapIsVisibleAndDoesNotRestartAfterBeingStopped() {
        val controller = Robolectric.buildService(RuntimeService::class.java).create()
        val service = controller.get()
        val shadow = shadowOf(service)
        try {
            val notification = shadow.lastForegroundNotification
            assertNotNull(notification)
            assertTrue(shadow.isLastForegroundNotificationAttached)
            assertTrue(notification.flags and Notification.FLAG_ONGOING_EVENT != 0)
            assertEquals("Vilox Agent", notification.extras.getString(Notification.EXTRA_TITLE))
            assertEquals("Vilox Agent 正在启动", notification.extras.getString(Notification.EXTRA_TEXT))
            assertTrue(notification.actions.isNullOrEmpty())
            assertNotNull(notification.contentIntent)
            if (Build.VERSION.SDK_INT >= 34) assertEquals(ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE, service.foregroundServiceType)
            assertEquals(Service.START_NOT_STICKY, service.onStartCommand(Intent(), 0, 1))
        } finally {
            controller.destroy()
        }
        assertFalse(shadow.isLastForegroundNotificationAttached)
    }

    @Test fun notificationStopPreservesTheActiveActionAndItsUnknownResultForReconciliation() {
        val context = RuntimeEnvironment.getApplication()
        if (Build.VERSION.SDK_INT >= 33) shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val runtime = runtime()
        val session = NativeRuntime::class.java.getDeclaredField("session").apply { isAccessible = true }.get(runtime) as ExecutionSession
        val action = session.beginAction("active", session.id, "1", "request") as ExecutionSession.ActionAdmission.Accepted
        val server = ServerSocket(0)
        RuntimeState.runtime = runtime; RuntimeState.server = server
        val controller = Robolectric.buildService(RuntimeService::class.java).create()
        try {
            val notification = shadowOf(controller.get()).lastForegroundNotification
            notification.actions.single().actionIntent.send()
            val intent = shadowOf(context).nextStartedService
            assertEquals(RuntimeService::class.java.name, intent.component!!.className)
            assertEquals(RuntimeService.ACTION_STOP, intent.action)
            assertEquals(Service.START_NOT_STICKY, controller.get().onStartCommand(intent, 0, 1))
            assertEquals("stopping", session.status().state)
            assertEquals("active", session.status().activeRequestId)
            assertFalse(server.isClosed)
            assertSame(runtime, RuntimeState.runtime)
            val manager = context.getSystemService(NotificationManager::class.java)
            assertEquals("正在停止设备控制；当前操作仍需核对", manager.activeNotifications.single().notification.extras.getString(Notification.EXTRA_TEXT))

            val result = NativeActResult("active", session.id, "unknown", "INJECTION_UNCONFIRMED", timing = NativeActTiming(0, 0, 0, 0))
            session.finishAction(action.task, result)
            val query = runtime.request("/v2/act/query", JSONObject().put("sessionId", session.id).put("actionId", "active"))
            assertEquals("操作结果待核对；请在电脑处理", manager.activeNotifications.single().notification.extras.getString(Notification.EXTRA_TEXT))
            assertTrue(manager.activeNotifications.single().notification.actions.isNullOrEmpty())
            assertEquals("finished", query.getString("status"))
            assertEquals("unknown", query.getJSONObject("result").getString("effect"))
            assertEquals("INJECTION_UNCONFIRMED", query.getJSONObject("result").getString("failure"))
        } finally {
            RuntimeState.runtime = null; RuntimeState.server = null
            runtime.close(); server.close(); controller.destroy()
        }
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
