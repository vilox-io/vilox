package dev.vilox.mobile

import android.app.UiAutomation
import android.content.ContextWrapper
import android.graphics.Bitmap
import android.view.accessibility.AccessibilityNodeInfo
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [NativeAppContextTest.Automation::class])
@Suppress("DEPRECATION")
class NativeAppContextTest {
    private lateinit var directory: File
    private lateinit var session: ExecutionSession
    private lateinit var executor: NativeExecutor
    private lateinit var validator: SchemaValidator

    @Before fun open() {
        directory = kotlin.io.path.createTempDirectory("vilox-app-context-").toFile()
        val context = object : ContextWrapper(RuntimeEnvironment.getApplication()) {
            override fun getFilesDir() = directory
        }
        session = ExecutionSession("device")
        executor = NativeExecutor(ShadowInstrumentation.getInstrumentation().uiAutomation,
            session, listOf("dev.vilox.demo"), context, 0, "/data/local/tmp/vilox-app-command-prepare_test.sh")
        validator = SchemaValidator(context)
        Automation.root = AccessibilityNodeInfo.obtain().apply { packageName = "dev.vilox.demo" }
        shadowOf(Automation.root!!).setRefreshReturnValue(true)
        Automation.reads = 0
    }

    @After fun close() {
        executor.close()
        directory.deleteRecursively()
        Automation.root = null
    }

    @Test fun foregroundReadReturnsCurrentSessionWithoutCapturingPixels() {
        val result = executor.appContext(session.id)
        validator.validate("NativeAppContext", result)
        assertEquals("dev.vilox.demo", result.getString("appContext"))
        assertEquals(session.id, result.getString("sessionId"))
        assertEquals(1, Automation.reads)
    }

    @Test fun staleSessionCannotQueryAnotherSession() {
        assertThrows(IllegalArgumentException::class.java) { executor.appContext("other-session") }
        assertEquals(0, Automation.reads)
    }

    @Test fun failedRefreshCannotReturnTheCachedForeground() {
        shadowOf(Automation.root!!).setRefreshReturnValue(false)
        assertThrows(IllegalStateException::class.java) { executor.appContext(session.id) }
        Automation.root = AccessibilityNodeInfo.obtain().apply { packageName = "dev.vilox.demo" }
        shadowOf(Automation.root!!).setRefreshReturnValue(true)
        assertEquals("dev.vilox.demo", executor.appContext(session.id).getString("appContext"))
    }

    @Test fun anotherForegroundAppCannotProvideTheRequestedContext() {
        Automation.root!!.packageName = "other.app"
        assertThrows(IllegalStateException::class.java) { executor.appContext(session.id) }
    }

    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object { var root: AccessibilityNodeInfo? = null; var reads = 0 }
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo? { reads++; return root }
        @Implementation protected override fun takeScreenshot(): Bitmap? = error("App context must not capture pixels")
    }
}
