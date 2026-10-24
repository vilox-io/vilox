package dev.vilox.mobile

import android.app.UiAutomation
import android.content.ContextWrapper
import android.database.sqlite.SQLiteDatabase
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
import org.robolectric.annotation.SQLiteMode
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [NativeAppContextTest.Automation::class])
@SQLiteMode(SQLiteMode.Mode.NATIVE)
@Suppress("DEPRECATION")
class NativeAppContextTest {
    private lateinit var directory: File
    private lateinit var journal: Journal
    private lateinit var executor: NativeExecutor
    private lateinit var validator: SchemaValidator

    @Before fun open() {
        directory = kotlin.io.path.createTempDirectory("vilox-app-context-").toFile()
        val context = object : ContextWrapper(RuntimeEnvironment.getApplication()) {
            override fun getFilesDir() = directory
        }
        journal = Journal(context, "controller", "device") { "68b95eb4-f1ed-4f5a-93ea-bd340e15e0d5" }
        executor = NativeExecutor(ShadowInstrumentation.getInstrumentation().uiAutomation,
            journal, listOf("dev.vilox.demo"), context, 0)
        validator = SchemaValidator(context)
        Automation.root = AccessibilityNodeInfo.obtain().apply { packageName = "dev.vilox.demo" }
        shadowOf(Automation.root!!).setRefreshReturnValue(true)
        Automation.reads = 0
    }

    @After fun close() {
        Journal::class.java.getDeclaredField("db").apply { isAccessible = true }
            .let { (it.get(journal) as SQLiteDatabase).close() }
        directory.deleteRecursively()
        Automation.root = null
    }

    @Test fun foregroundReadReturnsIdentityWithoutPixelsOrJournalWrites() {
        val before = journal.proof().toString()
        val result = executor.appContext(journal.epoch())
        validator.validate("NativeAppContext", result)
        assertEquals("dev.vilox.demo", result.getString("appContext"))
        assertEquals(journal.providerInstance, result.getString("providerInstance"))
        assertEquals(journal.journalInstance, result.getString("journalInstanceId"))
        assertEquals(1, Automation.reads)
        assertEquals(before, journal.proof().toString())
    }

    @Test fun staleEpochAndBusyLaneCannotQueryAnotherOperation() {
        assertThrows(IllegalStateException::class.java) { executor.appContext("999") }
        assertEquals(0, Automation.reads)
        val busy = NativeExecutor::class.java.getDeclaredField("busy").apply { isAccessible = true }
        busy.setBoolean(executor, true)
        assertThrows(IllegalStateException::class.java) { executor.appContext(journal.epoch()) }
        assertTrue(busy.getBoolean(executor))
        assertEquals(0, Automation.reads)
    }

    @Test fun failedRefreshCannotReturnTheCachedForegroundAndReleasesTheReadLane() {
        shadowOf(Automation.root!!).setRefreshReturnValue(false)
        assertThrows(IllegalStateException::class.java) { executor.appContext(journal.epoch()) }
        Automation.root = AccessibilityNodeInfo.obtain().apply { packageName = "dev.vilox.demo" }
        shadowOf(Automation.root!!).setRefreshReturnValue(true)
        assertEquals("dev.vilox.demo", executor.appContext(journal.epoch()).getString("appContext"))
    }

    @Test fun anotherForegroundAppCannotProvideTheRequestedContext() {
        Automation.root!!.packageName = "other.app"
        assertThrows(IllegalStateException::class.java) { executor.appContext(journal.epoch()) }
    }

    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object { var root: AccessibilityNodeInfo? = null; var reads = 0 }
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo? { reads++; return root }
        @Implementation protected override fun takeScreenshot(): Bitmap? = error("App context must not capture pixels")
    }
}
