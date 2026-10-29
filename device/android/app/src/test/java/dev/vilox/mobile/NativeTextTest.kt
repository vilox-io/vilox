package dev.vilox.mobile

import android.app.UiAutomation
import android.graphics.Bitmap
import android.graphics.Rect
import android.os.Bundle
import android.view.InputEvent
import android.view.accessibility.AccessibilityNodeInfo
import java.util.concurrent.atomic.AtomicInteger
import org.json.JSONArray
import org.json.JSONObject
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
import org.robolectric.annotation.RealObject
import org.robolectric.shadows.ShadowAccessibilityNodeInfo
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation

/** Text assignment must keep its captured native handle while the IME changes geometry. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [NativeTextTest.Node::class, NativeTextTest.Automation::class])
@Suppress("DEPRECATION")
class NativeTextTest {
    private lateinit var session: ExecutionSession
    private lateinit var executor: NativeExecutor
    private lateinit var capture: NativeCapture
    private lateinit var target: AccessibilityNodeInfo
    private var sequence = 0

    @Before fun open() {
        Node.mutations.set(0)
        Node.focuses.set(0)
        Node.acceptFocus = true
        Node.reportFocus = true
        session = ExecutionSession("device")
        executor = NativeExecutor(ShadowInstrumentation.getInstrumentation().uiAutomation, session,
            listOf("dev.vilox.demo"), RuntimeEnvironment.getApplication(), 0,
            "/data/local/tmp/vilox-app-command-prepare_test.sh")
        capture = NativeExecutor::class.java.getDeclaredField("capture").apply { isAccessible = true }.get(executor) as NativeCapture
        target = AccessibilityNodeInfo.obtain().apply {
            viewIdResourceName = "password"; packageName = "dev.vilox.demo"; className = "android.widget.EditText"
            isEditable = true; isEnabled = true; isVisibleToUser = true; isFocused = false
            addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SET_TEXT)
            text = ""; setBoundsInScreen(Rect(0, 0, 80, 40))
            shadowOf(this).setRefreshReturnValue(true)
        }
        Automation.root = target
    }

    @After fun close() { executor.close(); Automation.root = null }

    private fun type(text: String, replace: Boolean = true, changeGeometryAfterCapture: Boolean = false): String {
        val id = (++sequence).toString()
        val nodeId = "$id:0"
        val nodes = capture.temporaryTree(target, 100, 200, id, listOf(target))
        if (changeGeometryAfterCapture) {
            target.setBoundsInScreen(Rect(5, 80, 95, 130)); target.isFocused = true
        }
        val frameType = NativeCapture::class.java.declaredClasses.single { it.simpleName == "Frame" }
        val frame = frameType.declaredConstructors.single().apply { isAccessible = true }.newInstance(
            "dev.vilox.demo", session.id, 100, 200, 0, emptyList<CaptureWindow>(), nodes,
            mapOf(nodeId to target), byteArrayOf())
        @Suppress("UNCHECKED_CAST")
        val frames = NativeCapture::class.java.getDeclaredField("frames").apply { isAccessible = true }.get(capture) as MutableMap<String, Any>
        frames[id] = frame
        val command = JSONObject().put("protocolVersion", "2.0.0").put("requestId", "text-$id")
            .put("sessionId", session.id).put("sequence", id).put("operation", "type")
            .put("targetGuard", JSONObject().put("kind", "snapshot"))
            .put("params", JSONObject().put("app", "dev.vilox.demo").put("selector", JSONObject().put("nodeId", nodeId))
                .put("text", text).put("replace", replace))
            .put("observation", JSONObject().put("captureSeq", id).put("sessionId", session.id)
                .put("appContext", "dev.vilox.demo").put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(100, 200)))))
        val task = (session.begin("text-$id", session.id, id) as ExecutionSession.Admission.Accepted).task
        return executor.execute(command, task).status
    }

    @Test fun unicodeEmptyAppendAndLongValuesUseTheActualTextActionWithoutPointerOrScreenshot() {
        for (value in listOf("雪😀 café", "", "0123456789".repeat(64) + "-end")) {
            assertEquals("completed", type(value, changeGeometryAfterCapture = true))
            assertEquals(value, target.text.toString())
        }
        assertEquals("completed", type("追加", replace = false))
        assertTrue(target.text.toString().endsWith("-end追加"))
        assertEquals(4, Node.mutations.get())
    }

    @Test fun protectedReplaceDoesNotGuessAHiddenOriginalValueAndProtectedAppendIsRejected() {
        target.isPassword = true
        assertEquals("completed", type("fixture-only"))
        assertEquals("fixture-only", target.text.toString())
        assertEquals("rejected", type("unsafe-append", replace = false))
        assertEquals(1, Node.mutations.get())
    }

    @Test fun textMovesKeyboardFocusToItsCapturedEditorWithoutPointerInput() {
        assertFalse(target.isFocused)
        assertEquals("completed", type("first"))
        assertTrue(target.isFocused)
        assertEquals(1, Node.focuses.get())
        assertEquals("completed", type("second"))
        assertEquals(1, Node.focuses.get())
        assertEquals("second", target.text.toString())
    }

    @Test fun refusedOrUnconfirmedFocusNeverWritesText() {
        Node.acceptFocus = false
        assertEquals("failed", type("must-not-write"))
        assertEquals(0, Node.mutations.get())
        Node.acceptFocus = true
        Node.reportFocus = false
        assertEquals("failed", type("must-not-write"))
        assertEquals(0, Node.mutations.get())
        assertEquals("", target.text.toString())
    }

    @Implements(AccessibilityNodeInfo::class)
    class Node : ShadowAccessibilityNodeInfo() {
        @RealObject private lateinit var actual: AccessibilityNodeInfo
        companion object {
            val mutations = AtomicInteger()
            val focuses = AtomicInteger()
            var acceptFocus = true
            var reportFocus = true
        }
        @Implementation override fun performAction(action: Int, arguments: Bundle?): Boolean {
            if (action == AccessibilityNodeInfo.ACTION_FOCUS) {
                focuses.incrementAndGet()
                if (acceptFocus && reportFocus) actual.isFocused = true
                return acceptFocus
            }
            assertEquals(AccessibilityNodeInfo.ACTION_SET_TEXT, action)
            mutations.incrementAndGet()
            actual.text = arguments!!.getCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE)
            return true
        }
    }
    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object { var root: AccessibilityNodeInfo? = null }
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo? = root
        @Implementation protected fun executeShellCommand(command: String): android.os.ParcelFileDescriptor =
            focusDescriptor(focusDump(root?.packageName?.toString() ?: "unknown.app"))
        @Implementation protected override fun takeScreenshot(): Bitmap = error("semantic text cannot require screenshot geometry")
        @Implementation protected override fun injectInputEvent(event: InputEvent, sync: Boolean): Boolean = error("semantic text cannot tap coordinates")
    }
}
