package dev.vilox.mobile

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.UiAutomation
import android.graphics.Rect
import android.graphics.Region
import android.graphics.Bitmap
import android.graphics.Point
import android.os.Bundle
import android.view.FrameStats
import android.view.InputEvent
import android.view.MotionEvent
import android.view.KeyEvent
import android.view.WindowContentFrameStats
import android.view.accessibility.AccessibilityNodeInfo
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
import org.robolectric.util.ReflectionHelpers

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
        Automation.touchTimes.clear(); Automation.touchPoints.clear()
        Automation.refreshes = 0; Automation.allowRefresh = true
        Automation.blocker = null
        Automation.toggleOnUp = false; Automation.afterTouch = {}; Automation.afterDown = {}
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

    @Test fun aNewPresentationAtFinalGuardCannotInjectOldCoordinates() {
        Automation.changeAtFinalCheck = true
        val result = runtime.request("/v2/act", request(JSONObject().put("kind", "tap")))
        assertEquals(result.toString(), "not_applied", result.getString("effect"))
        assertEquals("TARGET_NOT_STABLE", result.getString("failure"))
        assertEquals(listOf("sync", "sync"), Automation.events)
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
        @Implementation override fun refresh(): Boolean { Automation.refreshes++; return Automation.allowRefresh && super.refresh() }
        @Implementation override fun performAction(action: Int, arguments: Bundle?): Boolean {
            if (action == AccessibilityNodeInfo.ACTION_FOCUS) { node.isFocused = true; Automation.events.add("focus"); return true }
            check(action == AccessibilityNodeInfo.ACTION_SET_TEXT)
            node.text = arguments!!.getCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE)
            Automation.events.add("setText:${node.text}")
            return true
        }
    }
    @Implements(AccessibilityWindowInfo::class)
    class Window : ShadowAccessibilityWindowInfo() {
        @Implementation protected fun getRegionInScreen(region: Region) { region.set(0, 0, 10000, 10000) }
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
            var refreshes = 0
            var allowRefresh = true
            var blocker: AccessibilityWindowInfo? = null
            var toggleOnUp = false
            var afterTouch: () -> Unit = {}
            var afterDown: () -> Unit = {}
        }
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo = AccessibilityNodeInfo.obtain(root)
        @Implementation protected fun getWindows(): List<AccessibilityWindowInfo> = (listOf(window) + listOfNotNull(blocker)).map { AccessibilityWindowInfo.obtain(it) }
        @Implementation protected fun getServiceInfo(): AccessibilityServiceInfo = info
        @Implementation protected fun setServiceInfo(value: AccessibilityServiceInfo) { info = value }
        @Implementation protected fun syncInputTransactions() { events.add("sync") }
        @Implementation protected fun clearCache(): Boolean = false
        @Implementation protected fun getWindowContentFrameStats(windowId: Int): WindowContentFrameStats {
            check(windowId == 7); statsReads++
            val stats = ReflectionHelpers.callConstructor(WindowContentFrameStats::class.java)
            ReflectionHelpers.setField(stats, "mFramesPresentedTimeNano", longArrayOf(if (changeAtFinalCheck && statsReads >= 3) 43 else 42))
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
