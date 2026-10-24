package dev.vilox.mobile

import android.app.UiAutomation
import android.content.ContextWrapper
import android.database.sqlite.SQLiteDatabase
import android.graphics.Bitmap
import android.view.InputEvent
import android.view.KeyEvent
import android.view.accessibility.AccessibilityNodeInfo
import java.io.File
import java.util.UUID
import org.json.JSONArray
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.annotation.SQLiteMode
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation

/** A controlled captured frame feeds the actual executor, input sequence and journal. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [NativeKeyTest.Automation::class])
@SQLiteMode(SQLiteMode.Mode.NATIVE)
class NativeKeyTest {
    private lateinit var directory: File
    private lateinit var journal: Journal
    private lateinit var executor: NativeExecutor
    private val app = "dev.vilox.demo"

    @Before fun open() {
        Automation.keys.clear()
        directory = kotlin.io.path.createTempDirectory("vilox-key-dispatch-").toFile()
        val context = object : ContextWrapper(RuntimeEnvironment.getApplication()) {
            override fun getFilesDir() = directory
        }
        journal = Journal(context, "controller", "device") { "68b95eb4-f1ed-4f5a-93ea-bd340e15e0d5" }
        executor = NativeExecutor(ShadowInstrumentation.getInstrumentation().uiAutomation, journal, listOf(app), context, 0)
        val capture = NativeExecutor::class.java.getDeclaredField("capture").apply { isAccessible = true }.get(executor)
        val frameType = NativeCapture::class.java.declaredClasses.single { it.simpleName == "Frame" }
        val frame = frameType.declaredConstructors.single().apply { isAccessible = true }.newInstance(
            app, journal.epoch(), 100, 200, 0, emptyList<CaptureWindow>(), JSONArray(),
            emptyMap<String, AccessibilityNodeInfo>(), byteArrayOf())
        @Suppress("UNCHECKED_CAST")
        val frames = NativeCapture::class.java.getDeclaredField("frames").apply { isAccessible = true }.get(capture) as MutableMap<String, Any>
        frames["1"] = frame
    }

    @After fun close() {
        Journal::class.java.getDeclaredField("db").apply { isAccessible = true }
            .let { (it.get(journal) as SQLiteDatabase).close() }
        directory.deleteRecursively()
    }

    @Test fun escapeAndBackSubmitDistinctNativeDownUpPairsAndSettleNormally() {
        for ((key, expected) in listOf("Escape" to KeyEvent.KEYCODE_ESCAPE, "Back" to KeyEvent.KEYCODE_BACK)) {
            Automation.keys.clear()
            val command = JSONObject().put("protocolVersion", "1.0.0").put("inputId", UUID.randomUUID().toString())
                .put("payloadHash", "a".repeat(64)).put("controllerBinding", journal.controller)
                .put("providerInstance", journal.providerInstance).put("journalInstanceId", journal.journalInstance)
                .put("epoch", journal.epoch()).put("operation", "key")
                .put("params", JSONObject().put("app", app).put("key", key))
                .put("observation", JSONObject().put("captureSeq", "1").put("epoch", journal.epoch())
                    .put("providerInstance", journal.providerInstance).put("appContext", app)
                    .put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(100, 200)))))
            val (admitted, execute) = journal.admit(command, command.toString())
            assertTrue(execute)
            val receipt = executor.execute(command, admitted)
            assertEquals("native_settled_ok", receipt.getString("outcome"))
            assertFalse(receipt.getBoolean("activeContact"))
            assertEquals(listOf(KeyEvent.ACTION_DOWN to expected, KeyEvent.ACTION_UP to expected), Automation.keys)
        }
    }

    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object { val keys = mutableListOf<Pair<Int, Int>>() }
        @Suppress("DEPRECATION")
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo =
            AccessibilityNodeInfo.obtain().apply { packageName = "dev.vilox.demo" }
        @Implementation protected override fun takeScreenshot(): Bitmap = Bitmap.createBitmap(100, 200, Bitmap.Config.ARGB_8888)
        @Implementation protected override fun injectInputEvent(event: InputEvent, sync: Boolean): Boolean {
            check(sync && event is KeyEvent)
            keys.add(event.action to event.keyCode)
            return true
        }
    }
}
