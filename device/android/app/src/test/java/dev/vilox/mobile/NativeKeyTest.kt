package dev.vilox.mobile

import android.app.UiAutomation
import android.content.ContextWrapper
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
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation

/** A controlled captured frame feeds the actual executor and in-memory execution session. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [NativeKeyTest.Automation::class])
class NativeKeyTest {
    private lateinit var directory: File
    private lateinit var session: ExecutionSession
    private lateinit var executor: NativeExecutor
    private val app = "dev.vilox.demo"

    @Before fun open() {
        Automation.keys.clear()
        directory = kotlin.io.path.createTempDirectory("vilox-key-dispatch-").toFile()
        val context = object : ContextWrapper(RuntimeEnvironment.getApplication()) {
            override fun getFilesDir() = directory
        }
        session = ExecutionSession("device")
        executor = NativeExecutor(ShadowInstrumentation.getInstrumentation().uiAutomation, session, listOf(app), context, 0, "/data/local/tmp/vilox-app-command-prepare_test.sh")
        val capture = NativeExecutor::class.java.getDeclaredField("capture").apply { isAccessible = true }.get(executor)
        val frameType = NativeCapture::class.java.declaredClasses.single { it.simpleName == "Frame" }
        val frame = frameType.declaredConstructors.single().apply { isAccessible = true }.newInstance(
            app, session.id, 100, 200, 0, emptyList<CaptureWindow>(), JSONArray(),
            emptyMap<String, AccessibilityNodeInfo>(), byteArrayOf())
        @Suppress("UNCHECKED_CAST")
        val frames = NativeCapture::class.java.getDeclaredField("frames").apply { isAccessible = true }.get(capture) as MutableMap<String, Any>
        frames["1"] = frame
    }

    @After fun close() {
        executor.close()
        directory.deleteRecursively()
    }

    @Test fun escapeAndBackSubmitDistinctNativeDownUpPairsAndSettleNormally() {
        var sequence=0
        for ((key, expected) in listOf("Escape" to KeyEvent.KEYCODE_ESCAPE, "Back" to KeyEvent.KEYCODE_BACK)) {
            Automation.keys.clear()
            val requestId = UUID.randomUUID().toString()
            val command = JSONObject().put("protocolVersion", "2.0.0").put("requestId", requestId)
                .put("sequence", (++sequence).toString()).put("sessionId", session.id).put("operation", "key")
                .put("params", JSONObject().put("app", app).put("key", key))
                .put("observation", JSONObject().put("captureSeq", "1").put("sessionId", session.id)
                    .put("appContext", app).put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(100, 200)))))
            val admitted = session.begin(requestId, session.id, sequence.toString()) as ExecutionSession.Admission.Accepted
            val reply = executor.execute(command, admitted.task)
            assertEquals("completed", reply.status)
            assertEquals("idle", session.status().state)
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
