package dev.vilox.mobile

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.UiAutomation
import android.graphics.Rect
import android.graphics.Region
import android.graphics.Bitmap
import android.graphics.Point
import android.os.Bundle
import android.os.SystemClock
import android.view.FrameStats
import android.view.InputEvent
import android.view.MotionEvent
import android.view.KeyEvent
import android.view.WindowContentFrameStats
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityWindowInfo
import org.json.JSONObject
import org.json.JSONArray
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
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowAccessibilityNodeInfo
import org.robolectric.shadows.ShadowAccessibilityWindowInfo
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation
import org.robolectric.shadows.ShadowSystemClock
import org.robolectric.shadows.ShadowLog
import org.robolectric.util.ReflectionHelpers
import java.time.Duration

/** No ActDriver substitute: actual capture, fresh guards, SDK actions and event sink. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], shadows = [NativeActAndroidTest.Automation::class, NativeActAndroidTest.Node::class, NativeActAndroidTest.Window::class])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Suppress("DEPRECATION")
class NativeActAndroidTest {
    private lateinit var runtime: NativeRuntime
    private lateinit var session: String
    @Before fun setup() {
        Automation.events.clear(); Automation.statsReads = 0; Automation.changeAtFinalCheck = false
        Automation.advanceEveryPresentation = false; Automation.onRefresh = {}; Automation.onStatsRead = {}
        Automation.onSurfaceSync = {}
        Automation.listener = null
        Automation.touchTimes.clear(); Automation.touchPoints.clear()
        Automation.refreshes = 0; Automation.allowRefresh = true
        Automation.blocker = null
        Automation.toggleOnUp = false; Automation.afterTouch = {}; Automation.afterDown = {}
        Automation.transformText = { it }; Automation.afterSetText = {}; Automation.setTextAccepted = true
        Automation.info = AccessibilityServiceInfo().apply { flags = AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS }
        Automation.window = AccessibilityWindowInfo.obtain().apply {
            shadowOf(this).setId(7); shadowOf(this).setType(AccessibilityWindowInfo.TYPE_APPLICATION)
            shadowOf(this).setLayer(1); shadowOf(this).setBoundsInScreen(Rect(0, 0, 10000, 10000))
            shadowOf(this).setDisplayId(0)
            shadowOf(this).setActive(true); shadowOf(this).setFocused(true)
        }
        Automation.root = AccessibilityNodeInfo.obtain().apply {
            viewIdResourceName = "submit"; packageName = "example.app"; className = "android.widget.Button"
            text = "Save"; isEnabled = true; isVisibleToUser = true; isClickable = true
            setBoundsInScreen(Rect(10, 20, 110, 80))
            shadowOf(this).setRefreshReturnValue(true); shadowOf(this).setAccessibilityWindowInfo(Automation.window)
        }
        runtime = NativeRuntime(ShadowInstrumentation.getInstrumentation().uiAutomation,
            BootstrapConfig("device", "prepare_test", listOf("example.app"), "127.0.0.1", 37191,
                "/data/local/tmp/vilox-app-command-prepare_test.sh"), RuntimeEnvironment.getApplication(), 0)
        session = runtime.request("/v2/hello", JSONObject().put("deviceId", "device"))
            .getJSONObject("session").getString("sessionId")
    }
    private fun request(action: JSONObject) = JSONObject().put("protocolVersion", "2.0.0").put("actionId", "action")
        .put("sessionId", session).put("sequence", "1").put("app", "example.app").put("timeoutMs", 1000)
        .put("target", JSONObject().put("selector", JSONObject().put("id", "submit"))).put("action", action)

    @Test fun publicWindowFixtureExposesExactReachableGeometry() {
        val executor = NativeRuntime::class.java.getDeclaredField("executor").apply { isAccessible = true }.get(runtime)
        val driver = NativeExecutor::class.java.getDeclaredField("actDriver").apply { isAccessible = true }.get(executor) as ActDriver
        driver.sample(true, Long.MAX_VALUE) {}.use { frame ->
            assertEquals(60f to 50f, frame.geometry().point(TouchRect(10, 20, 110, 80)))
        }
    }

    @Test fun actualSelectorFactsKeepResourceIdSeparateFromLabelAndDoNotInventMissingClass() {
        Automation.root.apply { viewIdResourceName = null; contentDescription = "Accessible name"; className = null }
        val executor = NativeRuntime::class.java.getDeclaredField("executor").apply { isAccessible = true }.get(runtime)
        val driver = NativeExecutor::class.java.getDeclaredField("actDriver").apply { isAccessible = true }.get(executor) as ActDriver
        driver.sample(false, Long.MAX_VALUE) {}.use { frame ->
            assertTrue(NativeSelector(frame.nodes) {}.resolve(JSONObject().put("id", "Accessible name")).isEmpty())
            assertEquals(1, NativeSelector(frame.nodes) {}.resolve(JSONObject().put("label", "Accessible name")).size)
            val unavailable = assertThrows(IllegalArgumentException::class.java) {
                NativeSelector(frame.nodes) {}.resolve(JSONObject().put("class", "android.widget.Button"))
            }
            assertEquals("selector facts unavailable", unavailable.message)
        }
        assertTrue(Automation.events.isEmpty())
    }

    @Test fun actualPointerUsesInputSurfaceBarriersAndTheExistingAtomicSink() {
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "doubleTap")))
        assertEquals(result.toString(), "applied", result.getString("effect"))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals(listOf("sync", "sync", "down", "up", "down", "up"), Automation.events)
        assertEquals(3, Automation.statsReads)
        assertTrue("Act samples must refresh native handles even when clearCache returns false", Automation.refreshes >= 3)
    }

    private fun contentChanged() {
        Automation.listener!!.onAccessibilityEvent(AccessibilityEvent.obtain(AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED))
    }

    private fun queryAction() = runtime.request("/v2/act/query", JSONObject().put("sessionId", session).put("actionId", "action"))

    @Test fun axGenerationChangeDuringTheRealRefreshIsDiagnosedBeforeAValidFrameIsPublished() {
        Automation.onRefresh = { if (Automation.refreshes == 1) contentChanged() }
        val executor = NativeRuntime::class.java.getDeclaredField("executor").apply { isAccessible = true }.get(runtime)
        val driver = NativeExecutor::class.java.getDeclaredField("actDriver").apply { isAccessible = true }.get(executor) as ActDriver
        driver.sample(false, Long.MAX_VALUE) {}.use { frame ->
            assertEquals(1L, frame.invalidatedReads)
            assertEquals(1L, frame.generation)
            assertEquals(2, Automation.refreshes)
        }
        assertTrue(ShadowLog.getLogsForTag("ViloxTiming").any {
            it.msg.contains("stage=act.capture-invalidated") && it.msg.contains("reason=ax-generation before=0 after=1")
        })
        assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun axInvalidatedFirstCaptureResolvesFreshGeometryThenInjectsExactlyOnce() {
        Automation.onRefresh = {
            if (Automation.refreshes == 1) {
                Automation.root = AccessibilityNodeInfo.obtain(Automation.root).apply {
                    setBoundsInScreen(Rect(180, 120, 280, 180))
                }
                contentChanged()
            }
        }
        val body = request(JSONObject().put("kind", "tap"))
        val result = runtime.request("/v2/act", body)
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("sync", "sync", "down", "up"), Automation.events)
        assertEquals(listOf(230f to 150f, 230f to 150f), Automation.touchPoints)
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString())
        assertEquals(2, Automation.touchPoints.size)
    }

    @Test fun continuousAxInvalidationUsesTheOriginalDeadlineWithoutAnyInput() {
        Automation.onRefresh = {
            contentChanged()
            ShadowSystemClock.advanceBy(Duration.ofMillis(20))
        }
        val started = SystemClock.uptimeMillis()
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")).put("timeoutMs", 100))
        assertEquals(result.toString(), "TIMEOUT", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertEquals(100L, SystemClock.uptimeMillis() - started)
        assertEquals(5, Automation.refreshes)
        assertEquals(1, Automation.events.size)
        assertTrue(Automation.events.all { it == "sync" })
        assertTrue(Automation.touchPoints.isEmpty())
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
    }

    @Test fun axInvalidationDuringTheSecondCaptureRebuildsGuardsForTheMovedTarget() {
        Automation.onRefresh = {
            if (Automation.refreshes == 2) {
                Automation.root = AccessibilityNodeInfo.obtain(Automation.root).apply {
                    setBoundsInScreen(Rect(180, 120, 280, 180))
                }
                contentChanged()
            }
        }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("sync", "sync", "sync", "down", "up"), Automation.events)
        assertEquals(listOf(230f to 150f, 230f to 150f), Automation.touchPoints)
    }

    @Test fun surfaceObserverEventsDoNotCauseRepeatedSynchronizationFeedback() {
        var pendingWindowEvent = false
        Automation.onSurfaceSync = { pendingWindowEvent = true }
        Automation.onRefresh = {
            if (pendingWindowEvent) {
                pendingWindowEvent = false
                contentChanged()
                ShadowSystemClock.advanceBy(Duration.ofMillis(20))
            }
        }
        val started = SystemClock.uptimeMillis()
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")).put("timeoutMs", 100))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("sync", "sync", "down", "up"), Automation.events)
        assertEquals(40L, SystemClock.uptimeMillis() - started)
        assertEquals(2, Automation.touchPoints.size)
    }

    @Test fun stoppingAnInvalidatedCaptureNeverResamplesOrInjects() {
        Automation.onRefresh = {
            contentChanged()
            runtime.request("/v2/session/stop", JSONObject().put("sessionId", session))
        }
        val body = request(JSONObject().put("kind", "tap"))
        val result = runtime.request("/v2/act", body)
        assertEquals("CANCELLED", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertEquals(1, Automation.refreshes)
        assertEquals(listOf("sync"), Automation.events)
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString())
        assertEquals(1, Automation.refreshes)
        assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun recapturedSelectorAmbiguityRejectsRatherThanUsingTheDiscardedTarget() {
        Automation.onRefresh = {
            if (Automation.refreshes == 1) {
                val first = AccessibilityNodeInfo.obtain(Automation.root)
                val second = AccessibilityNodeInfo.obtain(Automation.root)
                Automation.root = AccessibilityNodeInfo.obtain(Automation.root).apply { viewIdResourceName = "container" }
                shadowOf(Automation.root).addChild(first)
                shadowOf(Automation.root).addChild(second)
                contentChanged()
            }
        }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertEquals(result.toString(), "AMBIGUOUS", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertEquals(2, result.getJSONObject("target").getInt("matchCount"))
        assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun unknownInjectionAfterRecaptureIsRetainedAndNeverResubmitted() {
        Automation.onRefresh = { if (Automation.refreshes == 1) contentChanged() }
        Automation.afterDown = { error("injection completion unavailable") }
        val body = request(JSONObject().put("kind", "tap"))
        val result = runtime.request("/v2/act", body)
        assertEquals(result.toString(), "unknown", result.getString("effect"))
        assertEquals("INJECTION_UNCONFIRMED", result.getString("failure"))
        val touches = Automation.touchPoints.toList()
        assertEquals(1, Automation.events.count { it == "down" })
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString())
        assertEquals(touches, Automation.touchPoints)
        val next = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")).put("actionId", "next").put("sequence", "2"))
        assertEquals("SESSION_STOPPING", next.getString("failure"))
        assertEquals(touches, Automation.touchPoints)
    }

    @Test fun actualLongPressUsesTheContractDefaultAndPreservesExplicit1200Milliseconds() {
        val default = runtime.request("/v2/act", request(JSONObject().put("kind", "longPress")).put("timeoutMs", 5000))
        assertFalse(default.toString(), default.has("failure"))
        assertEquals("applied", default.getString("effect"))
        assertEquals(2, Automation.touchTimes.size)
        assertTrue(Automation.touchTimes[1] - Automation.touchTimes[0] >= 1500)
        val explicit = runtime.request("/v2/act", request(JSONObject().put("kind", "longPress").put("durationMs", 1200))
            .put("actionId", "explicit").put("sequence", "2").put("timeoutMs", 5000))
        assertFalse(explicit.toString(), explicit.has("failure"))
        assertEquals("applied", explicit.getString("effect"))
        assertEquals(4, Automation.touchTimes.size)
        val explicitHold = Automation.touchTimes[3] - Automation.touchTimes[2]
        assertTrue("Explicit 1200 must not be replaced by the 1500 default: $explicitHold", explicitHold in 1200..1499)
    }

    @Test fun actualPinchRetainsTheExisting400MillisecondDefault() {
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "pinch").put("scale", 1.2)))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(14, Automation.touchTimes.size)
        assertTrue(Automation.touchTimes.last() - Automation.touchTimes.first() >= 400)
    }

    @Test fun actualSwipeUsesItsExplicitDestinationInsteadOfADefaultDirection() {
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "swipe")
            .put("to", JSONObject().put("point", JSONArray(listOf(160, 150))))))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(60f to 50f, Automation.touchPoints.first())
        assertEquals(160f to 150f, Automation.touchPoints.last())
    }

    @Test fun actualDragResolvesBothSelectorsAndUsesTheirLiveGeometry() {
        val source = AccessibilityNodeInfo.obtain(Automation.root)
        val destination = AccessibilityNodeInfo.obtain(Automation.root).apply {
            viewIdResourceName = "destination"; setBoundsInScreen(Rect(180, 120, 280, 180))
        }
        Automation.root = AccessibilityNodeInfo.obtain().apply {
            viewIdResourceName = "screen"; packageName = "example.app"; className = "android.widget.FrameLayout"
            isEnabled = true; isVisibleToUser = true; setBoundsInScreen(Rect(0, 0, 320, 470))
            shadowOf(this).setRefreshReturnValue(true); shadowOf(this).setAccessibilityWindowInfo(Automation.window)
            shadowOf(this).addChild(source); shadowOf(this).addChild(destination)
        }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "drag").put("durationMs", 120)
            .put("to", JSONObject().put("selector", JSONObject().put("id", "destination")))).put("timeoutMs", 3000))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(60f to 50f, Automation.touchPoints.first())
        assertEquals(230f to 150f, Automation.touchPoints.last())
        assertTrue(Automation.touchTimes.last() - Automation.touchTimes.first() >= android.view.ViewConfiguration.getLongPressTimeout() + 120)
    }

    @Test fun directionalScrollAllowsItsOwnClickableContentButTapKeepsTheTargetGuard() {
        Automation.root.apply { isScrollable = true; isClickable = false; setBoundsInScreen(Rect(10, 20, 210, 420)) }
        val content = AccessibilityNodeInfo.obtain().apply {
            viewIdResourceName = "row"; packageName = "example.app"; className = "android.widget.Button"
            isEnabled = true; isVisibleToUser = true; isClickable = true; text = "Item"
            setBoundsInScreen(Rect(10, 20, 210, 420)); shadowOf(this).setRefreshReturnValue(true)
            shadowOf(this).setAccessibilityWindowInfo(Automation.window)
        }
        shadowOf(Automation.root).addChild(content)
        val selector = JSONObject().put("kind", "and").put("locators", JSONArray()
            .put(JSONObject().put("id", "submit")).put(JSONObject().put("scrollable", true)))
        val scroll = runtime.request("/v2/act", request(JSONObject().put("kind", "swipe").put("direction", "up").put("durationMs", 100))
            .put("target", JSONObject().put("selector", selector)))
        assertFalse(scroll.toString(), scroll.has("failure"))
        assertEquals("applied", scroll.getString("effect"))
        assertEquals(110f to 340f, Automation.touchPoints.first())
        assertEquals(110f to 100f, Automation.touchPoints.last())
        val count = Automation.touchPoints.size
        val tap = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")).put("actionId", "tap").put("sequence", "2"))
        assertEquals("TARGET_COVERED", tap.getString("failure"))
        assertEquals("not_applied", tap.getString("effect"))
        assertEquals(count, Automation.touchPoints.size)
    }

    @Test fun actualScrollUntilFindsTheUniqueLiveContainerAndChecksSuccessBeforeAnotherScroll() {
        Automation.root.isScrollable = true
        Automation.afterTouch = { Automation.root = AccessibilityNodeInfo.obtain(Automation.root).apply {
            viewIdResourceName = "new-result-screen"; text = "Found"; isScrollable = false
        } }
        val body = request(JSONObject().put("kind", "scrollUntil").put("direction", "up").put("maxSwipes", 1)
            .put("until", JSONObject().put("text", "Found"))).apply { remove("target") }
        val result = runtime.request("/v2/act", body)
        assertFalse(result.toString(), result.has("failure")); assertEquals("applied", result.getString("effect"))
        assertEquals(12, Automation.touchPoints.size)
        assertEquals("Found", Automation.root.text.toString())
    }

    private fun customScrollRegion(): AccessibilityNodeInfo {
        Automation.root.apply {
            isScrollable = false; isClickable = false; text = null
            className = "android.view.ViewGroup"; setBoundsInScreen(Rect(10, 20, 210, 420))
        }
        return AccessibilityNodeInfo.obtain().apply {
            viewIdResourceName = "row"; packageName = "example.app"; className = "android.widget.Button"
            isEnabled = true; isVisibleToUser = true; isClickable = true; text = "Item"
            setBoundsInScreen(Rect(10, 20, 210, 420)); shadowOf(this).setRefreshReturnValue(true)
            shadowOf(this).setAccessibilityWindowInfo(Automation.window)
            shadowOf(Automation.root).addChild(this)
        }
    }

    private fun containingScreen(vararg children: AccessibilityNodeInfo) = AccessibilityNodeInfo.obtain().apply {
        viewIdResourceName = "screen"; packageName = "example.app"; className = "android.view.ViewGroup"
        isEnabled = true; isVisibleToUser = true; setBoundsInScreen(Rect(0, 0, 1000, 1000))
        shadowOf(this).setRefreshReturnValue(true); shadowOf(this).setAccessibilityWindowInfo(Automation.window)
        children.forEach { shadowOf(this).addChild(it) }
    }

    private fun searchInRegion() = request(JSONObject().put("kind", "scrollUntil").put("direction", "up")
        .put("maxSwipes", 1).put("until", JSONObject().put("text", "Found")))

    @Test fun scrollUntilDoesNotCompleteOnAnAxVisibleTargetBehindTheKeyboard() {
        val content = customScrollRegion().apply { text = "Found"; setBoundsInScreen(Rect(20, 250, 200, 300)) }
        Automation.blocker = AccessibilityWindowInfo.obtain().apply {
            shadowOf(this).setId(8); shadowOf(this).setType(AccessibilityWindowInfo.TYPE_INPUT_METHOD)
            shadowOf(this).setLayer(2); shadowOf(this).setBoundsInScreen(Rect(0, 200, 10000, 10000)); shadowOf(this).setDisplayId(0)
        }
        Automation.afterTouch = { content.setBoundsInScreen(Rect(20, 100, 200, 150)) }
        val result = runtime.request("/v2/act", searchInRegion())
        assertFalse(result.toString(), result.has("failure")); assertEquals("applied", result.getString("effect"))
        assertEquals(12, Automation.touchPoints.size)
        assertTrue(Automation.touchPoints.all { it.second < 200 })
        assertTrue(content.isVisibleToUser)
    }

    @Test fun directionalScrollUsesTheActualReachablePartOfItsDeclaredRegion() {
        val content = customScrollRegion()
        Automation.blocker = AccessibilityWindowInfo.obtain().apply {
            shadowOf(this).setId(8); shadowOf(this).setType(AccessibilityWindowInfo.TYPE_INPUT_METHOD)
            shadowOf(this).setLayer(2); shadowOf(this).setBoundsInScreen(Rect(0, 200, 10000, 10000)); shadowOf(this).setDisplayId(0)
        }
        Automation.afterTouch = { content.text = "Found" }
        val result = runtime.request("/v2/act", searchInRegion())
        assertFalse(result.toString(), result.has("failure")); assertEquals("applied", result.getString("effect"))
        assertEquals(12, Automation.touchPoints.size)
        assertEquals(110f to 164f, Automation.touchPoints.first()); assertEquals(110f to 56f, Automation.touchPoints.last())
        assertTrue(Automation.touchPoints.all { it.first >= 10 && it.first < 210 && it.second >= 20 && it.second < 200 })
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", searchInRegion()).toString())
        assertEquals(12, Automation.touchPoints.size)
    }

    @Test fun explicitFalseScrollableRegionAllowsItsOwnClickableContent() {
        val content = customScrollRegion()
        Automation.afterTouch = { content.text = "Found" }
        val result = runtime.request("/v2/act", searchInRegion())
        assertFalse(result.toString(), result.has("failure")); assertEquals("applied", result.getString("effect"))
        assertEquals(12, Automation.touchPoints.size)
        assertEquals(110f to 340f, Automation.touchPoints.first()); assertEquals(110f to 100f, Automation.touchPoints.last())
        assertFalse(Automation.root.isScrollable)
    }

    @Test fun explicitFalseScrollableRegionAlreadyVisibleIsAReadWithoutPointerAuthority() {
        customScrollRegion().text = "Found"
        Automation.root.isEnabled = false
        val result = runtime.request("/v2/act", searchInRegion())
        assertFalse(result.toString(), result.has("failure")); assertEquals("not_applied", result.getString("effect"))
        assertEquals(0, Automation.statsReads); assertTrue(Automation.events.isEmpty())
    }

    @Test fun explicitFalseScrollableRegionDoesNotFinishOnAnOutsideMatch() {
        customScrollRegion()
        val region = Automation.root
        val outside = containingScreen().apply {
            viewIdResourceName = "outside"; text = "Found"; setBoundsInScreen(Rect(300, 20, 500, 420))
        }
        Automation.root = containingScreen(region, outside)
        val result = runtime.request("/v2/act", searchInRegion())
        assertEquals(result.toString(), "SCROLL_EXHAUSTED", result.getString("failure"))
        assertEquals("applied", result.getString("effect")); assertEquals(12, Automation.touchPoints.size)
    }

    @Test fun explicitFalseScrollableRegionKeepsTheOuterSiblingHitGuard() {
        val content = customScrollRegion()
        val region = Automation.root.apply { drawingOrder = 1 }
        val overlay = AccessibilityNodeInfo.obtain(content).apply { viewIdResourceName = "overlay"; drawingOrder = 2 }
        Automation.root = containingScreen(region, overlay)
        val result = runtime.request("/v2/act", searchInRegion())
        assertEquals(result.toString(), "TARGET_COVERED", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect")); assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun explicitFalseScrollableRegionUnknownInjectionIsRetainedWithoutReplay() {
        customScrollRegion()
        Automation.afterDown = { error("SDK acknowledgment lost") }
        val body = searchInRegion()
        val result = runtime.request("/v2/act", body)
        assertEquals("unknown", result.getString("effect")); assertEquals("INJECTION_UNCONFIRMED", result.getString("failure"))
        val touches = Automation.touchPoints.toList()
        assertEquals(1, Automation.events.count { it == "down" })
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString())
        assertEquals(touches, Automation.touchPoints)
    }

    @Test fun explicitRegionGuardDoesNotRequireAnUnavailableScrollableFactButKeepsEnabled() {
        customScrollRegion()
        val executor = NativeRuntime::class.java.getDeclaredField("executor").apply { isAccessible = true }.get(runtime)
        val driver = NativeExecutor::class.java.getDeclaredField("actDriver").apply { isAccessible = true }.get(executor) as ActDriver
        driver.sample(true, Long.MAX_VALUE) {}.use { frame ->
            val captured = frame.nodes.getJSONObject(0).put("unavailableFields", JSONArray(listOf("scrollable")))
            val target = ActTarget(frame, captured, 110f to 220f, NativeAct.bounds(captured), allowDescendantHit = true)
            driver.check(target) {}
            val completion = driver.input(dev.vilox.mobile.protocol.NativeActAction("swipe", direction = "up", durationMs = 100), target, null) {}
            assertEquals("completed", completion.status); assertEquals("applied", completion.effect)
            assertEquals(12, Automation.touchPoints.size)
            captured.put("unavailableFields", JSONArray(listOf("scrollable", "enabled")))
            assertEquals("TARGET_FACT_UNAVAILABLE", assertThrows(NativeActAbort::class.java) { driver.check(target) {} }.code)
            assertEquals(12, Automation.touchPoints.size)
        }
    }

    @Test fun actualScrollUntilDoesNotAcceptAMatchingNodeOutsideTheExplicitContainer() {
        val container = AccessibilityNodeInfo.obtain(Automation.root).apply {
            viewIdResourceName = "scroll-container"; isScrollable = true
        }
        val outside = AccessibilityNodeInfo.obtain(Automation.root).apply {
            viewIdResourceName = "found-outside"; text = "Found"
        }
        shadowOf(Automation.root).addChild(container)
        shadowOf(Automation.root).addChild(outside)
        val body = request(JSONObject().put("kind", "scrollUntil").put("direction", "up").put("maxSwipes", 0)
            .put("until", JSONObject().put("text", "Found")))
            .put("target", JSONObject().put("selector", JSONObject().put("id", "scroll-container")))
        val result = runtime.request("/v2/act", body)
        assertEquals(result.toString(), "SCROLL_EXHAUSTED", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertTrue(Automation.events.isEmpty()); assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun actualScrollUntilVisibleNeedsNoContainerAndNestedContainersRemainAmbiguous() {
        Automation.root.apply { isEnabled = false; isScrollable = false }
        val body = request(JSONObject().put("kind", "scrollUntil").put("direction", "up")
            .put("until", JSONObject().put("id", "submit"))).apply { remove("target") }
        val visible = runtime.request("/v2/act", body)
        assertFalse(visible.toString(), visible.has("failure")); assertEquals("not_applied", visible.getString("effect"))
        assertEquals(0, Automation.statsReads); assertTrue(Automation.events.isEmpty())

        Automation.root.apply { isEnabled = true; isScrollable = true }
        val nested = AccessibilityNodeInfo.obtain(Automation.root).apply { viewIdResourceName = "nested" }
        shadowOf(Automation.root).addChild(nested)
        val ambiguous = runtime.request("/v2/act", body.put("actionId", "nested").put("sequence", "2")
            .put("action", JSONObject().put("kind", "scrollUntil").put("direction", "up").put("until", JSONObject().put("id", "absent"))))
        assertEquals("AMBIGUOUS", ambiguous.getString("failure")); assertEquals("not_applied", ambiguous.getString("effect"))
        assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun actualSetCheckedChangesFalseToTrueAndReadsTheSameNativeIdentity() {
        Automation.root.apply { isCheckable = true; isChecked = false }
        Automation.toggleOnUp = true
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "setChecked").put("checked", true)))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertTrue(Automation.root.isChecked)
        assertEquals(listOf("sync", "sync", "down", "up"), Automation.events)
    }

    @Test fun actualTapCaptureUsesRealCaptureMetadataAndFinishedActionNeverInjectsAgain() {
        val body = request(JSONObject().put("kind", "tap")).put("capture", "afterScreenshot")
        val result = runtime.request("/v2/act", body)
        assertFalse(result.toString(), result.has("failure"))
        val after = result.getJSONObject("after")
        assertEquals("example.app", after.getString("appContext"))
        assertEquals("3", after.getString("captureSeq"))
        assertTrue(after.getString("screenshot").startsWith("iVBOR"))
        val count = Automation.events.size
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString())
        assertEquals(count, Automation.events.size)
        assertEquals(result.toString(), runtime.request("/v2/act/query", JSONObject().put("sessionId", session).put("actionId", "action"))
            .getJSONObject("result").toString())
    }

    @Test fun actualTreeDiffNamesItsAfterFrameAndReportsChangedNativeFacts() {
        Automation.afterTouch = { Automation.root.text = "Saved" }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")).put("capture", "afterTreeDiff"))
        assertFalse(result.toString(), result.has("failure"))
        val after = result.getJSONObject("after")
        assertEquals("3", after.getString("captureSeq")); assertEquals("example.app", after.getString("appContext"))
        assertFalse(after.getBoolean("treeDiffTruncated"))
        assertEquals("Saved", after.getJSONArray("treeDiff").getJSONObject(0).getString("text"))
    }

    @Test fun explicitAppScopeAndCurrentForegroundAreCheckedBeforeAnyInput() {
        val denied = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")).put("app", "outside.app"))
        assertEquals("APP_OUT_OF_SCOPE", denied.getString("failure")); assertEquals("not_applied", denied.getString("effect"))
        Automation.root.packageName = "other.foreground"
        val background = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")).put("actionId", "background").put("sequence", "2"))
        assertEquals("APP_NOT_FOREGROUND", background.getString("failure")); assertEquals("not_applied", background.getString("effect"))
        assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun foregroundChangeDuringAnOwnedGestureClosesContactBeforeMoreInput() {
        Automation.afterDown = { Automation.root.packageName = "other.foreground" }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "swipe").put("direction", "up")))
        assertEquals(result.toString(), "APP_NOT_FOREGROUND", result.getString("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("sync", "sync", "down", "other"), Automation.events)
        assertEquals(2, Automation.touchPoints.size)
    }

    @Test fun helloAdvertisesTheActualPortableSubset() {
        val support = runtime.request("/v2/hello", JSONObject().put("deviceId", "device")).getJSONObject("capabilities")
            .getJSONObject("act").getJSONObject("actSupport")
        assertEquals(10, support.getJSONArray("actions").length())
        assertEquals(16, support.getJSONArray("selectorFields").length())
        assertEquals("none", support.getString("regexDialect"))
        assertEquals(0, support.getJSONArray("regexFlags").length())
        assertFalse(support.getJSONArray("textMatches").toString().contains("regex"))
        assertFalse(support.getJSONArray("selectorFields").toString().contains("nodeId"))
        val expected = JSONObject(javaClass.classLoader!!.getResourceAsStream("android-act-support.json")!!.bufferedReader().use { it.readText() })
        val keys = expected.keys().asSequence().toSet()
        assertEquals(keys, support.keys().asSequence().toSet())
        for (key in keys) assertEquals("production hello capability: $key", expected.get(key).toString(), support.get(key).toString())
    }

    @Test fun olderApiActSupportExcludesPointerActions() {
        val support = nativeActSupport(29)
        assertEquals("[\"type\",\"key\"]", support.getJSONArray("actions").toString())
    }

    @Test fun actualStableTargetWorksWhileUnrelatedWindowContentKeepsPresenting() {
        Automation.advanceEveryPresentation = true
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("sync", "sync", "down", "up"), Automation.events)
        assertEquals(3, Automation.statsReads)
        assertTrue(Automation.refreshes >= 3)
    }

    @Test fun aNewPresentationAloneDoesNotInvalidateAnUnchangedLiveNativeTarget() {
        Automation.changeAtFinalCheck = true
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("sync", "sync", "down", "up"), Automation.events)
    }

    @Test fun aTargetMovingAtTheFinalLiveGuardCannotInjectOldCoordinates() {
        Automation.changeAtFinalCheck = true
        Automation.onRefresh = { node -> if (Automation.statsReads >= 3) node.setBoundsInScreen(Rect(140, 20, 240, 80)) }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertEquals(result.toString(), "not_applied", result.getString("effect"))
        assertEquals("TARGET_NOT_STABLE", result.getString("failure"))
        assertEquals(listOf("sync", "sync"), Automation.events)
        assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun aChangedInputWindowSurfaceStillRejectsTheTargetBeforeInput() {
        Automation.advanceEveryPresentation = true
        Automation.onStatsRead = {
            if (Automation.statsReads == 2) shadowOf(Automation.window).setBoundsInScreen(Rect(0, 0, 100, 100))
        }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertEquals("not_applied", result.getString("effect"))
        assertEquals("TARGET_NOT_STABLE", result.getString("failure"))
        assertEquals(listOf("sync", "sync"), Automation.events)
        assertTrue(Automation.touchPoints.isEmpty())
    }

    @Test fun aFailedNativeRefreshCannotBeReplacedByAnEqualCachedTree() {
        Automation.allowRefresh = false
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertEquals("not_applied", result.getString("effect"))
        assertEquals("TARGET_NOT_STABLE", result.getString("failure"))
        assertEquals(listOf("sync"), Automation.events)
    }

    @Test fun actualTextSetsUnicodeOnTheProvenHandleAndVerifiesWithoutPointerGeometry() {
        Automation.root.apply {
            className = "android.widget.EditText"; isEditable = true; isFocused = true
            addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SET_TEXT)
        }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "replace").put("text", "雪😀 café"))
            .put("verify", JSONObject().put("kind", "valueEquals").put("value", "雪😀 café")))
        assertEquals(result.toString(), "applied", result.getString("effect"))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals(listOf("setText:雪😀 café"), Automation.events)
        assertEquals(0, Automation.statsReads)
    }

    @Test fun actualAppendAndEmptyReplacePreserveTheirDistinctAuthorSemantics() {
        Automation.root.apply {
            className = "android.widget.EditText"; isEditable = true; isFocused = true; text = "prefix"
            addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SET_TEXT)
        }
        val append = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "append").put("text", "雪😀")))
        assertFalse(append.toString(), append.has("failure"))
        val clear = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "replace").put("text", ""))
            .put("actionId", "clear").put("sequence", "2"))
        assertFalse(clear.toString(), clear.has("failure"))
        assertEquals(listOf("setText:prefix雪😀", "setText:"), Automation.events)
    }

    private fun editableText(original: String = "") {
        Automation.root.apply {
            className = "android.widget.EditText"; isEditable = true; isFocused = true; text = original
            addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SET_TEXT)
        }
    }

    @Test fun acceptedMaxlengthAppendWithoutVerifyDoesNotInventAnExactValueAssertion() {
        val original = "汉".repeat(2000)
        editableText(original)
        Automation.transformText = { it.take(2000) }
        val body = request(JSONObject().put("kind", "type").put("mode", "append").put("text", "尾"))
        val result = runtime.request("/v2/act", body)
        assertEquals("applied", result.getString("effect")); assertFalse(result.toString(), result.has("failure"))
        assertEquals(original, Automation.root.text.toString()); assertEquals(1, Automation.events.size)
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString()); assertEquals(1, Automation.events.size)
    }

    @Test fun acceptedNormalizationWithExplicitVerifyNonePreservesTheSdkAcknowledgment() {
        editableText()
        Automation.transformText = { it.uppercase() }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "replace").put("text", "normalized"))
            .put("verify", JSONObject().put("kind", "none")))
        assertEquals("applied", result.getString("effect")); assertFalse(result.toString(), result.has("failure"))
        assertEquals(listOf("setText:NORMALIZED"), Automation.events)
    }

    @Test fun explicitValueEqualsReadsTheNormalizedValueAndKeepsAppliedWhenItTimesOut() {
        editableText()
        Automation.transformText = { it.uppercase() }
        Automation.afterSetText = { Automation.onRefresh = { ShadowSystemClock.advanceBy(Duration.ofMillis(1000)) } }
        val body = request(JSONObject().put("kind", "type").put("mode", "replace").put("text", "normalized"))
            .put("verify", JSONObject().put("kind", "valueEquals").put("value", "normalized"))
        val result = runtime.request("/v2/act", body)
        assertEquals(result.toString(), "TIMEOUT", result.getString("failure")); assertEquals("applied", result.getString("effect"))
        assertTrue(result.getJSONObject("timing").getLong("verify") >= 1000)
        assertEquals(listOf("setText:NORMALIZED"), Automation.events)
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString()); assertEquals(1, Automation.events.size)
    }

    @Test fun explicitValueEqualsCanConfirmTheActualNormalizedValue() {
        editableText()
        Automation.transformText = { it.uppercase() }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "replace").put("text", "normalized"))
            .put("verify", JSONObject().put("kind", "valueEquals").put("value", "NORMALIZED")))
        assertEquals("applied", result.getString("effect")); assertFalse(result.toString(), result.has("failure"))
        assertEquals(listOf("setText:NORMALIZED"), Automation.events)
    }

    @Test fun explicitValueEqualsKeepsAppliedWhenMaxlengthPreventsTheRequestedValue() {
        val original = "汉".repeat(2000)
        editableText(original)
        Automation.transformText = { it.take(2000) }
        Automation.afterSetText = { Automation.onRefresh = { ShadowSystemClock.advanceBy(Duration.ofMillis(1000)) } }
        val body = request(JSONObject().put("kind", "type").put("mode", "append").put("text", "尾"))
            .put("verify", JSONObject().put("kind", "valueEquals").put("value", original + "尾"))
        val result = runtime.request("/v2/act", body)
        assertEquals(result.toString(), "TIMEOUT", result.getString("failure")); assertEquals("applied", result.getString("effect"))
        assertTrue(result.getJSONObject("timing").getLong("verify") >= 1000)
        assertEquals(listOf("setText:$original"), Automation.events)
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
    }

    private fun assertUnconfirmedTextIsNotReissued() {
        val body = request(JSONObject().put("kind", "type").put("mode", "replace").put("text", "changed"))
        val result = runtime.request("/v2/act", body)
        assertEquals("unknown", result.getString("effect")); assertEquals("INJECTION_UNCONFIRMED", result.getString("failure"))
        assertEquals(listOf("setText:changed"), Automation.events)
        assertEquals(result.toString(), queryAction().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString()); assertEquals(1, Automation.events.size)
        val next = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "replace").put("text", "again"))
            .put("actionId", "next").put("sequence", "2"))
        assertEquals("SESSION_STOPPING", next.getString("failure")); assertEquals(1, Automation.events.size)
    }

    @Test fun aFalseSetTextAcknowledgmentRemainsUnknownRatherThanSuccess() {
        editableText(); Automation.setTextAccepted = false
        assertUnconfirmedTextIsNotReissued()
    }

    @Test fun aLostSetTextAcknowledgmentRemainsUnknownAndReadbackDoesNotReplay() {
        editableText(); Automation.afterSetText = { error("SDK acknowledgment lost") }
        assertUnconfirmedTextIsNotReissued()
    }

    @Test fun actualKeysModeUsesTheNativeKeyCharacterMapAndExistingKeySink() {
        Automation.root.apply { className = "android.widget.EditText"; isEditable = true; isFocused = true }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "keys").put("text", "a")))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("key:29:down", "key:29:up"), Automation.events)
    }

    @Test fun explicitProtectedValueEqualsDoesNotCompareOnlyEmptinessAfterTextInput() {
        Automation.root.apply {
            className = "android.widget.EditText"; isEditable = true; isFocused = true; isPassword = true
            addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SET_TEXT)
        }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "type").put("mode", "replace").put("text", "actual-secret"))
            .put("verify", JSONObject().put("kind", "valueEquals").put("value", "different-secret")))
        assertEquals("TARGET_FACT_UNAVAILABLE", result.getString("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("setText:actual-secret"), Automation.events)
    }

    @Test fun targetedKeyFocusesTheSameResolvedHandleBeforeDispatch() {
        Automation.root.apply { isFocusable = true; isFocused = false }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "key").put("key", "Enter")))
        assertEquals(result.toString(), "applied", result.getString("effect"))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals(listOf("focus", "key:66:down", "key:66:up"), Automation.events)
        assertEquals(0, Automation.statsReads)
    }

    @Test fun realGuardsAndValueReadRespectTheCapturedUnavailableFactMarkers() {
        Automation.root.apply { className = "android.widget.EditText"; isEditable = true; isFocused = true }
        val executor = NativeRuntime::class.java.getDeclaredField("executor").apply { isAccessible = true }.get(runtime)
        val driver = NativeExecutor::class.java.getDeclaredField("actDriver").apply { isAccessible = true }.get(executor) as ActDriver
        driver.sample(false, Long.MAX_VALUE) {}.use { frame ->
            val captured = frame.nodes.getJSONObject(0)
            val target = ActTarget(frame, captured, null, NativeAct.bounds(captured))
            for (field in listOf("text", "editable", "inputProtection", "package")) {
                captured.put("unavailableFields", JSONArray(listOf(field)))
                val guard = assertThrows(NativeActAbort::class.java) { driver.check(target) {} }
                assertEquals("TARGET_FACT_UNAVAILABLE", guard.code)
                val value = assertThrows(NativeActAbort::class.java) { driver.value(target) {} }
                assertEquals("TARGET_FACT_UNAVAILABLE", value.code)
            }
        }
        assertTrue(Automation.events.isEmpty())
    }

    @Test fun satisfiedCheckedStateOnADisabledInvisibleNodeIsAReadWithoutAPoint() {
        Automation.root.apply { isCheckable = true; isChecked = false; isEnabled = false; isVisibleToUser = false }
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "setChecked").put("checked", false)))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertFalse(result.getJSONObject("target").has("point"))
        assertTrue(Automation.events.isEmpty())
        assertEquals(0, Automation.statsReads)
    }

    @Test fun coveredSatisfiedCheckedStateIsANoOpButARequiredToggleKeepsThePointerGuard() {
        Automation.root.apply { isCheckable = true; isChecked = false }
        Automation.blocker = AccessibilityWindowInfo.obtain().apply {
            shadowOf(this).setId(8); shadowOf(this).setType(AccessibilityWindowInfo.TYPE_SYSTEM)
            shadowOf(this).setLayer(2); shadowOf(this).setBoundsInScreen(Rect(0, 0, 10000, 10000)); shadowOf(this).setDisplayId(0)
        }
        val satisfied = runtime.request("/v2/act", request(JSONObject().put("kind", "setChecked").put("checked", false)))
        assertFalse(satisfied.toString(), satisfied.has("failure"))
        assertEquals("not_applied", satisfied.getString("effect"))
        assertFalse(satisfied.getJSONObject("target").has("point"))
        assertTrue(Automation.events.isEmpty())
        assertEquals(0, Automation.statsReads)
        val toggle = runtime.request("/v2/act", request(JSONObject().put("kind", "setChecked").put("checked", true))
            .put("actionId", "toggle").put("sequence", "2"))
        assertEquals("TARGET_COVERED", toggle.getString("failure"))
        assertEquals("not_applied", toggle.getString("effect"))
        assertEquals(listOf("sync"), Automation.events)
    }

    @Implements(AccessibilityNodeInfo::class)
    class Node : ShadowAccessibilityNodeInfo() {
        @RealObject private lateinit var node: AccessibilityNodeInfo
        @Implementation override fun refresh(): Boolean { Automation.refreshes++; Automation.onRefresh(node); return Automation.allowRefresh && super.refresh() }
        @Implementation override fun performAction(action: Int, arguments: Bundle?): Boolean {
            if (action == AccessibilityNodeInfo.ACTION_FOCUS) { node.isFocused = true; Automation.events.add("focus"); return true }
            check(action == AccessibilityNodeInfo.ACTION_SET_TEXT)
            node.text = Automation.transformText(arguments!!.getCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE).toString())
            Automation.events.add("setText:${node.text}")
            Automation.afterSetText()
            return Automation.setTextAccepted
        }
    }
    @Implements(AccessibilityWindowInfo::class)
    class Window : ShadowAccessibilityWindowInfo() {
        @RealObject private lateinit var window: AccessibilityWindowInfo
        @Implementation protected fun getRegionInScreen(region: Region) {
            val bounds = Rect(); window.getBoundsInScreen(bounds); region.set(bounds)
        }
    }
    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object {
            lateinit var root: AccessibilityNodeInfo
            lateinit var window: AccessibilityWindowInfo
            lateinit var info: AccessibilityServiceInfo
            val events = mutableListOf<String>()
            val touchTimes = mutableListOf<Long>()
            val touchPoints = mutableListOf<Pair<Float, Float>>()
            var statsReads = 0
            var changeAtFinalCheck = false
            var advanceEveryPresentation = false
            var onRefresh: (AccessibilityNodeInfo) -> Unit = {}
            var onStatsRead: () -> Unit = {}
            var onSurfaceSync: () -> Unit = {}
            var listener: UiAutomation.OnAccessibilityEventListener? = null
            var refreshes = 0
            var allowRefresh = true
            var blocker: AccessibilityWindowInfo? = null
            var toggleOnUp = false
            var afterTouch: () -> Unit = {}
            var afterDown: () -> Unit = {}
            var transformText: (String) -> String = { it }
            var afterSetText: () -> Unit = {}
            var setTextAccepted = true
        }
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo = AccessibilityNodeInfo.obtain(root)
        @Implementation protected fun getWindows(): List<AccessibilityWindowInfo> = (listOf(window) + listOfNotNull(blocker)).map { AccessibilityWindowInfo.obtain(it) }
        @Implementation protected fun getServiceInfo(): AccessibilityServiceInfo = info
        @Implementation protected fun setServiceInfo(value: AccessibilityServiceInfo) {
            info = value
            if (value.flags and AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS != 0) onSurfaceSync()
        }
        @Implementation protected fun syncInputTransactions() { events.add("sync") }
        @Implementation protected fun clearCache(): Boolean = false
        @Implementation protected fun setOnAccessibilityEventListener(value: UiAutomation.OnAccessibilityEventListener?) { listener = value }
        @Implementation protected fun getWindowContentFrameStats(windowId: Int): WindowContentFrameStats {
            check(windowId == 7); statsReads++
            onStatsRead()
            val stats = ReflectionHelpers.callConstructor(WindowContentFrameStats::class.java)
            ReflectionHelpers.setField(stats, "mFramesPresentedTimeNano", longArrayOf(if (advanceEveryPresentation) 42L + statsReads else if (changeAtFinalCheck && statsReads >= 3) 43L else 42L))
            return stats
        }
        @Implementation protected override fun takeScreenshot(): Bitmap {
            val size = Point().also {
                (RuntimeEnvironment.getApplication().getSystemService(android.content.Context.WINDOW_SERVICE) as android.view.WindowManager)
                    .defaultDisplay.getRealSize(it)
            }
            return Bitmap.createBitmap(size.x, size.y, Bitmap.Config.ARGB_8888)
        }
        @Implementation protected fun injectInputEvent(event: InputEvent, sync: Boolean, waitForAnimations: Boolean): Boolean {
            check(sync && !waitForAnimations)
            check(event is MotionEvent)
            touchTimes.add(event.eventTime); touchPoints.add(event.x to event.y)
            events.add(when (event.actionMasked) { MotionEvent.ACTION_DOWN -> "down"; MotionEvent.ACTION_UP -> "up"; else -> "other" })
            if (event.actionMasked == MotionEvent.ACTION_DOWN) afterDown()
            if (event.actionMasked == MotionEvent.ACTION_UP) {
                if (toggleOnUp) root.isChecked = !root.isChecked
                afterTouch()
            }
            return true
        }
        @Implementation protected override fun injectInputEvent(event: InputEvent, sync: Boolean): Boolean {
            check(sync && event is KeyEvent)
            events.add("key:${event.keyCode}:${if (event.action == KeyEvent.ACTION_DOWN) "down" else "up"}")
            return true
        }
    }
}
