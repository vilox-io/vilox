package dev.vilox.mobile

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.UiAutomation
import android.os.Build
import android.view.InputEvent
import android.view.KeyEvent
import android.view.MotionEvent
import java.lang.reflect.InvocationTargetException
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

/** Exercise the actual admission and event sink across the supported pointer API range. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [30, 31, 32, 35], shadows = [NativePointerAdmissionTest.Automation::class])
class NativePointerAdmissionTest {
    private lateinit var executor: NativeExecutor
    private lateinit var capture: NativeCapture
    private lateinit var sink: InputSink

    @Before fun open() {
        Automation.events.clear()
        Automation.info = AccessibilityServiceInfo().apply { flags = FLAGS }
        Automation.failAfterDisable = false
        Automation.failSync = false
        executor = NativeExecutor(ShadowInstrumentation.getInstrumentation().uiAutomation,
            ExecutionSession("device"), listOf("example.app"), RuntimeEnvironment.getApplication(),
            0, "/data/local/tmp/vilox-app-command-prepare_test.sh")
        capture = NativeExecutor::class.java.getDeclaredField("capture").apply { isAccessible = true }
            .get(executor) as NativeCapture
        sink = NativeExecutor::class.java.getDeclaredField("sink").apply { isAccessible = true }
            .get(executor) as InputSink
    }

    @After fun close() { if (::executor.isInitialized) executor.close() }

    private fun pointer(action: Int): String = if (Build.VERSION.SDK_INT >= 31)
        "pointer:$action:true:false" else "pointer:$action:true"

    private fun synchronize(current: () -> Unit = {}) {
        val method = NativeCapture::class.java.getDeclaredMethod("syncInputSurface", String::class.java,
            Long::class.javaPrimitiveType, kotlin.jvm.functions.Function0::class.java).apply { isAccessible = true }
        try { method.invoke(capture, "frame", Long.MAX_VALUE, current) }
        catch (error: InvocationTargetException) { throw error.targetException }
    }

    @Test fun freshWindowMatricesAreRequestedAfterTheInputBarrierAndAllFlagsAreRestored() {
        synchronize()
        assertEquals(listOf("sync", "flags:${FLAGS and WINDOWS.inv()}", "flags:$FLAGS"), Automation.events)
        assertEquals(FLAGS, Automation.info.flags)
    }

    @Test fun aFailedServiceUpdateStillRestoresWindowTrackingBeforePropagatingFailure() {
        Automation.failAfterDisable = true
        assertThrows(IllegalStateException::class.java) { synchronize() }
        assertEquals(listOf("sync", "flags:${FLAGS and WINDOWS.inv()}", "flags:$FLAGS"), Automation.events)
        assertEquals(FLAGS, Automation.info.flags)
    }

    @Test fun aFailedBarrierCannotRefreshOrDispatchAndCancellationCannotLeaveTrackingDisabled() {
        Automation.failSync = true
        assertThrows(IllegalStateException::class.java) { synchronize() }
        assertEquals(listOf("sync"), Automation.events)
        Automation.events.clear()
        Automation.failSync = false
        var calls = 0
        assertThrows(ExecutionSession.Stopped::class.java) {
            synchronize { if (++calls == 2) throw ExecutionSession.Stopped() }
        }
        assertEquals(FLAGS, Automation.info.flags)
        assertEquals(listOf("sync", "flags:${FLAGS and WINDOWS.inv()}", "flags:$FLAGS"), Automation.events)
    }

    @Test fun pointersKeepSynchronousDispatchWithoutAnotherAnimationWaitAndKeysKeepTheirOwnContract() {
        val outcome = InputSequence(sink) {}.run { sequence ->
            sequence.send(NativeEvent("touch", "down", x = 20f, y = 40f, down = 1)) &&
                sequence.send(NativeEvent("touch", "up", x = 20f, y = 40f, down = 1))
        }
        assertEquals("completed", outcome.status)
        assertEquals(listOf(pointer(MotionEvent.ACTION_DOWN), pointer(MotionEvent.ACTION_UP)), Automation.events)
        Automation.events.clear()
        assertTrue(sink.inject(NativeEvent("key", "down", code = KeyEvent.KEYCODE_BACK)))
        assertEquals(listOf("key:${KeyEvent.KEYCODE_BACK}:true"), Automation.events)
    }

    @Test fun interruptedPointerSequencesCloseTheContactUsingTheSameDispatchContract() {
        var steps = 0
        val outcome = InputSequence(sink) { if (++steps == 2) throw ExecutionSession.Stopped() }.run { sequence ->
            sequence.send(NativeEvent("touch", "down", x = 20f, y = 40f, down = 1)) &&
                sequence.send(NativeEvent("touch", "up", x = 20f, y = 40f, down = 1))
        }
        assertEquals("failed", outcome.status)
        assertEquals(listOf(pointer(MotionEvent.ACTION_DOWN), pointer(MotionEvent.ACTION_CANCEL)), Automation.events)
    }

    companion object {
        private const val WINDOWS = AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
        private const val FLAGS = WINDOWS or AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
    }

    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object {
            val events = mutableListOf<String>()
            lateinit var info: AccessibilityServiceInfo
            var failAfterDisable = false
            var failSync = false
        }
        @Implementation protected fun syncInputTransactions() {
            events.add("sync")
            if (failSync) error("controlled input barrier failure")
        }
        @Implementation protected fun getServiceInfo(): AccessibilityServiceInfo = info
        @Implementation protected fun setServiceInfo(value: AccessibilityServiceInfo) {
            events.add("flags:${value.flags}")
            info = value
            if (failAfterDisable && value.flags and WINDOWS == 0) error("controlled service update failure")
        }
        @Implementation protected fun injectInputEvent(event: InputEvent, sync: Boolean, waitForAnimations: Boolean): Boolean {
            check(event is MotionEvent)
            events.add("pointer:${event.actionMasked}:$sync:$waitForAnimations")
            return true
        }
        @Implementation protected override fun injectInputEvent(event: InputEvent, sync: Boolean): Boolean {
            when (event) {
                is KeyEvent -> events.add("key:${event.keyCode}:$sync")
                is MotionEvent -> {
                    check(Build.VERSION.SDK_INT == 30)
                    events.add("pointer:${event.actionMasked}:$sync")
                }
                else -> error("unexpected input event")
            }
            return true
        }
    }
}
