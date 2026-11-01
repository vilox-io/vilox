package dev.vilox.mobile

import dev.vilox.mobile.protocol.*
import kotlinx.serialization.json.Json
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implements
import org.robolectric.annotation.Implementation
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation
import org.robolectric.shadows.ShadowLog
import android.app.UiAutomation
import android.view.accessibility.AccessibilityNodeInfo
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

/** Exercises the real Act resolver/state machine, session admission and RPC schemas. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], shadows = [NativeActTest.Automation::class])
class NativeActTest {
    private lateinit var driver: Driver
    private lateinit var runtime: NativeRuntime
    private lateinit var session: String
    @Before fun setup() {
        driver = Driver()
        runtime = NativeRuntime(ShadowInstrumentation.getInstrumentation().uiAutomation,
            BootstrapConfig("device", "prepare_test", listOf("example.app"), "127.0.0.1", 37191,
                "/data/local/tmp/vilox-app-command-prepare_test.sh"), RuntimeEnvironment.getApplication(), 0)
        val executor = NativeRuntime::class.java.getDeclaredField("executor").apply { isAccessible = true }.get(runtime)
        NativeExecutor::class.java.getDeclaredField("actDriver").apply { isAccessible = true }.set(executor, driver)
        session = runtime.request("/v2/hello", JSONObject().put("deviceId", "device"))
            .getJSONObject("session").getString("sessionId")
    }
    private fun request(id: String = "action", sequence: String = "1") = JSONObject()
        .put("protocolVersion", "2.0.0").put("sessionId", session).put("sequence", sequence).put("actionId", id)
        .put("app", "example.app").put("timeoutMs", 1000)
        .put("target", JSONObject().put("selector", JSONObject().put("id", "submit")))
        .put("action", JSONObject().put("kind", "tap"))
    private fun query(id: String = "action", wait: Long = 0) = runtime.request("/v2/act/query", JSONObject()
        .put("sessionId", session).put("actionId", id).put("waitMs", wait))

    @Test fun staticPresentedSceneUsesFreshSamplesAndFinishedIdNeverInjectsAgain() {
        val body = request()
        val first = runtime.request("/v2/act", body)
        assertEquals("applied", first.getString("effect"))
        assertFalse(first.has("failure"))
        assertEquals(2, driver.samples)
        assertEquals(0, driver.waits)
        assertEquals(listOf("down", "up"), driver.events)
        assertEquals(first.toString(), runtime.request("/v2/act", JSONObject(body.toString())).toString())
        assertEquals(first.toString(), query().getJSONObject("result").toString())
        assertEquals(2, driver.events.size)
        assertEquals("finished", query().getString("status"))
        val conflicting = runtime.request("/v2/act", request().put("action", JSONObject().put("kind", "doubleTap")))
        assertEquals("INVALID_REQUEST", conflicting.getString("failure"))
        assertEquals(first.toString(), query().getJSONObject("result").toString())
        assertEquals(2, driver.events.size)
    }

    @Test fun multipleMatchesAreReturnedWithoutChoosingOneOrInjecting() {
        driver.tree = JSONArray().put(node("act:0")).put(node("act:1"))
        val result = runtime.request("/v2/act", request())
        assertEquals("AMBIGUOUS", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertEquals(2, result.getJSONObject("target").getInt("matchCount"))
        assertEquals(2, result.getJSONArray("candidates").length())
        assertTrue(driver.events.isEmpty())
    }

    @Test fun invalidationBetweenTargetSamplesRestartsTheFreshPairWithoutWaitingForAnotherEvent() {
        driver.onSample = {
            if (driver.samples == 2) {
                driver.tree.getJSONObject(0).put("bounds", JSONArray(listOf(180, 120, 280, 180)))
                driver.invalidatedReads = 1
            } else {
                driver.invalidatedReads = 0
            }
        }
        val result = NativeAct(driver) { driver.clock }.run(tapRequest()) {}
        assertNull(result.failure)
        assertEquals("applied", result.effect)
        assertEquals(listOf(230.0, 150.0), result.target!!.point)
        assertEquals(3, driver.samples)
        assertEquals(0, driver.waits)
        assertEquals(listOf("down", "up"), driver.events)
    }

    @Test fun candidateEvidenceUsesTheProtocolLimitWithoutHidingTheActualMatchCount() {
        driver.tree = JSONArray().apply { for (i in 0 until 20) put(node("act:$i")) }
        val result = runtime.request("/v2/act", request())
        assertEquals("AMBIGUOUS", result.getString("failure"))
        assertEquals(20, result.getJSONObject("target").getInt("matchCount"))
        assertEquals(16, result.getJSONArray("candidates").length())
        assertTrue(driver.events.isEmpty())
    }

    @Test fun existingCheckedStateAndZeroSwipeSearchNeedNoPointerAuthority() {
        driver.presentation = null
        driver.tree.getJSONObject(0).put("checked", true)
        val checked = runtime.request("/v2/act", request().put("action", JSONObject().put("kind", "setChecked").put("checked", true)))
        assertFalse(checked.toString(), checked.has("failure"))
        assertEquals("not_applied", checked.getString("effect"))
        val scroll = runtime.request("/v2/act", request("search", "2").put("action", JSONObject()
            .put("kind", "scrollUntil").put("direction", "down").put("maxSwipes", 0)
            .put("until", JSONObject().put("id", "absent"))))
        assertEquals("SCROLL_EXHAUSTED", scroll.getString("failure"))
        assertEquals("not_applied", scroll.getString("effect"))
        assertTrue(driver.events.isEmpty())
    }

    @Test fun satisfiedCheckedStateIgnoresUnavailableGeometryAndDisabledInvisibleState() {
        driver.tree.getJSONObject(0).put("checked", false).put("enabled", false).put("visible", false)
            .put("unavailableFields", JSONArray(listOf("bounds", "enabled", "visible")))
        driver.beforeInput = { error("A satisfied checked state must not enter the physical guard") }
        val result = runtime.request("/v2/act", request().put("action", JSONObject().put("kind", "setChecked").put("checked", false)))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertFalse("Unknown geometry cannot manufacture target metadata", result.has("target"))
        assertTrue(driver.events.isEmpty())
    }

    @Test fun deadlineOnlyScrollHasNoImplicit256SwipeLimit() {
        driver.tree.getJSONObject(0).put("scrollable", true)
        var swipes = 0
        driver.afterInput = { if (++swipes == 300) driver.tree.getJSONObject(0).put("children", JSONArray().put(node("act:0/0", "found"))) }
        val request = NativeActRequest("2.0.0", "scroll", "session", "1", "example.app",
            NativeActTarget(Json.parseToJsonElement("{\"id\":\"submit\"}")), NativeActAction("scrollUntil",
                direction = "down", until = Json.parseToJsonElement("{\"id\":\"found\"}")), 100_000)
        val result = NativeAct(driver) { driver.clock }.run(request) {}
        assertNull(result.failure)
        assertEquals("applied", result.effect)
        assertEquals(300, swipes)
    }

    @Test fun implicitScrollContainerRequiresExactlyOneKnownScrollableAndNeverUsesRootAsFallback() {
        val action = JSONObject().put("kind", "scrollUntil").put("direction", "up").put("maxSwipes", 1)
            .put("until", JSONObject().put("id", "found"))
        driver.tree.getJSONObject(0).put("scrollable", true)
        driver.afterInput = { driver.tree.put(node("act:1", "found").put("scrollable", false)) }
        val auto = request().put("action", action).apply { remove("target") }
        val success = runtime.request("/v2/act", auto)
        assertFalse(success.toString(), success.has("failure")); assertEquals("applied", success.getString("effect"))
        assertEquals(listOf("down", "up"), driver.events)

        driver.tree = JSONArray().put(node("act:0", "first").put("scrollable", true))
            .put(node("act:1", "second").put("scrollable", true))
        val ambiguous = runtime.request("/v2/act", auto.put("actionId", "ambiguous").put("sequence", "2"))
        assertEquals("AMBIGUOUS", ambiguous.getString("failure")); assertEquals("not_applied", ambiguous.getString("effect"))
        assertEquals(2, driver.events.size)

        driver.tree = JSONArray().put(node("act:0").put("scrollable", true).put("unavailableFields", JSONArray(listOf("scrollable"))))
        val unknown = runtime.request("/v2/act", auto.put("actionId", "unknown").put("sequence", "3"))
        assertEquals("TARGET_FACT_UNAVAILABLE", unknown.getString("failure")); assertEquals("not_applied", unknown.getString("effect"))
        assertEquals(2, driver.events.size)
    }

    @Test fun implicitScrollAlreadyVisibleAndZeroLimitNeedNoContainerOrPointerFacts() {
        driver.presentation = null
        driver.tree.getJSONObject(0).put("enabled", false).put("unavailableFields", JSONArray(listOf("scrollable")))
        driver.beforeInput = { error("read-only search must not require a physical target") }
        val action = JSONObject().put("kind", "scrollUntil").put("direction", "up").put("until", JSONObject().put("id", "submit"))
        val body = request().put("action", action).apply { remove("target") }
        val visible = runtime.request("/v2/act", body)
        assertFalse(visible.toString(), visible.has("failure")); assertEquals("not_applied", visible.getString("effect"))
        val exhausted = runtime.request("/v2/act", body.put("actionId", "exhausted").put("sequence", "2")
            .put("action", action.put("maxSwipes", 0).put("until", JSONObject().put("id", "absent"))))
        assertEquals("SCROLL_EXHAUSTED", exhausted.getString("failure")); assertEquals("not_applied", exhausted.getString("effect"))
        assertTrue(driver.events.isEmpty())
    }

    @Test fun scrollVisibilityRequiresAnActualClippedRectangleAndUniqueDeclaredRegion() {
        val action = JSONObject().put("kind", "scrollUntil").put("direction", "up").put("maxSwipes", 0)
            .put("until", JSONObject().put("id", "found"))
        val cases = listOf("clipped" to "SCROLL_EXHAUSTED", "unknown-bounds" to "TARGET_FACT_UNAVAILABLE", "ambiguous-region" to "AMBIGUOUS")
        for ((index, pair) in cases.withIndex()) {
            val (scenario, failure) = pair
            val found = node("act:0/0", "found").put("bounds", JSONArray(listOf(20, 100, 80, 160)))
            val parent = node("act:0").put("bounds", JSONArray(listOf(10, 20, 100, 80))).put("children", JSONArray().put(found))
            if (scenario == "unknown-bounds") found.put("unavailableFields", JSONArray(listOf("bounds")))
            driver.tree = JSONArray().put(parent)
            if (scenario == "ambiguous-region") driver.tree.put(node("act:1"))
            val result = runtime.request("/v2/act", request("visibility-$index", (index + 1).toString()).put("action", action))
            assertEquals(result.toString(), failure, result.getString("failure"))
            assertEquals("not_applied", result.getString("effect")); assertTrue(driver.events.isEmpty())
        }
    }

    @Test fun explicitScrollRegionDoesNotInferAnUnavailableScrollableFact() {
        for ((index, unavailable) in listOf(false, true).withIndex()) {
            driver.tree = JSONArray().put(node("act:0"))
            if (unavailable) driver.tree.getJSONObject(0).put("scrollable", false)
                .put("unavailableFields", JSONArray(listOf("scrollable")))
            else driver.tree.getJSONObject(0).remove("scrollable")
            driver.afterInput = { driver.tree.getJSONObject(0).put("children", JSONArray().put(node("act:0/0", "found"))) }
            val body = request("region-$index", (index + 1).toString()).put("action", JSONObject().put("kind", "scrollUntil").put("direction", "up")
                .put("maxSwipes", 1).put("until", JSONObject().put("id", "found")))
            val result = runtime.request("/v2/act", body)
            assertFalse(result.toString(), result.has("failure")); assertEquals("applied", result.getString("effect"))
            assertEquals((index + 1) * 2, driver.events.size)
            assertNotEquals(true, NativeNodeFacts.value(driver.tree.getJSONObject(0), "scrollable"))
        }
    }

    @Test fun treeDiffTruncationIsExplicitAndNamesTheActualAfterSample() {
        driver.afterInput = {
            val children = JSONArray()
            repeat(600) { children.put(node("act:0/$it", "added-$it")) }
            driver.tree.getJSONObject(0).put("children", children)
        }
        val result = runtime.request("/v2/act", request().put("capture", "afterTreeDiff"))
        assertFalse(result.toString(), result.has("failure"))
        assertEquals("applied", result.getString("effect"))
        val after = result.getJSONObject("after")
        assertEquals(500, after.getJSONArray("treeDiff").length())
        assertTrue(after.getBoolean("treeDiffTruncated"))
        assertEquals("3", after.getString("captureSeq"))
        assertEquals("example.app", after.getString("appContext"))
        assertEquals(result.toString(), query().getJSONObject("result").toString())
    }

    @Test fun uncertainScrollStopsBeforeAnotherSwipeAndDuplicateQueriesKeepTheOriginalReceipt() {
        driver.failInjection = true
        val body = request().put("action", JSONObject().put("kind", "scrollUntil").put("direction", "up")
            .put("maxSwipes", 2).put("until", JSONObject().put("id", "missing")))
        val result = runtime.request("/v2/act", body)
        assertEquals("unknown", result.getString("effect")); assertEquals("INJECTION_UNCONFIRMED", result.getString("failure"))
        assertEquals(listOf("down", "cancel"), driver.events)
        assertEquals(result.toString(), query().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString())
        assertEquals(listOf("down", "cancel"), driver.events)
    }

    @Test fun uncertainInjectionIsRecordedAndPreventsFurtherAdmissionOrReplay() {
        driver.failInjection = true
        val result = runtime.request("/v2/act", request())
        assertEquals("unknown", result.getString("effect"))
        assertEquals("INJECTION_UNCONFIRMED", result.getString("failure"))
        assertEquals(result.toString(), query().getJSONObject("result").toString())
        assertEquals(result.toString(), runtime.request("/v2/act", request()).toString())
        val next = runtime.request("/v2/act", request("next", "2"))
        assertEquals("SESSION_STOPPING", next.getString("failure"))
        assertEquals(listOf("down", "cancel"), driver.events)
    }

    @Test fun aFalseSdkInjectionReplyCannotBeClaimedAsAPreEffectRejection() {
        driver.rejectInjection = true
        val result = runtime.request("/v2/act", request())
        assertEquals("unknown", result.getString("effect"))
        assertEquals("INJECTION_UNCONFIRMED", result.getString("failure"))
        assertEquals(listOf("down", "cancel"), driver.events)
    }

    @Test fun finalTargetChangeRejectsBeforeEveryEventAndRemainsQueryable() {
        driver.beforeInput = { throw NativeActAbort("TARGET_NOT_STABLE") }
        val result = runtime.request("/v2/act", request())
        assertEquals("TARGET_NOT_STABLE", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertTrue(driver.events.isEmpty())
        assertEquals(result.toString(), query().getJSONObject("result").toString())
    }

    @Test fun unavailableActionabilityFactsCannotAuthorizeAnInput() {
        for ((index, field) in listOf("visible", "enabled", "bounds").withIndex()) {
            driver.tree.getJSONObject(0).put("unavailableFields", JSONArray(listOf(field)))
            val result = runtime.request("/v2/act", request("unknown-$field", (index + 1).toString()))
            assertEquals("TARGET_FACT_UNAVAILABLE", result.getString("failure"))
            assertEquals("not_applied", result.getString("effect"))
        }
        assertTrue(driver.events.isEmpty())
    }

    @Test fun unavailableCheckedStateCannotBeAcceptedAsAlreadySatisfied() {
        driver.tree.getJSONObject(0).put("checked", false).put("unavailableFields", JSONArray(listOf("checked")))
        val result = runtime.request("/v2/act", request().put("action", JSONObject().put("kind", "setChecked").put("checked", false)))
        assertEquals("TARGET_FACT_UNAVAILABLE", result.getString("failure"))
        assertEquals("not_applied", result.getString("effect"))
        assertTrue(driver.events.isEmpty())
    }

    @Test fun unavailableVerificationVisibilityCannotProveGoneOrAppears() {
        for ((index, kind) in listOf("gone", "appears").withIndex()) {
            driver.tree.getJSONObject(0).remove("unavailableFields")
            driver.tree.getJSONObject(0).put("visible", true)
            driver.afterInput = { driver.tree.getJSONObject(0).put("visible", kind == "appears").put("unavailableFields", JSONArray(listOf("visible"))) }
            val verify = JSONObject().put("kind", kind)
            if (kind == "appears") verify.put("selector", JSONObject().put("id", "submit"))
            val result = runtime.request("/v2/act", request("verify-$kind", (index + 1).toString()).put("verify", verify))
            assertEquals("TARGET_FACT_UNAVAILABLE", result.getString("failure"))
            assertEquals("applied", result.getString("effect"))
        }
    }

    @Test fun sessionCancellationAfterDownClosesContactAndPreservesAppliedEffect() {
        driver.afterDown = { runtime.request("/v2/session/stop", JSONObject().put("sessionId", session)) }
        val result = runtime.request("/v2/act", request())
        assertEquals("CANCELLED", result.getString("failure"))
        assertEquals("applied", result.getString("effect"))
        assertEquals(listOf("down", "cancel"), driver.events)
        assertEquals("finished", query().getString("status"))
        assertEquals("stopped", runtime.request("/v2/session/status", JSONObject().put("sessionId", session)).getString("state"))
    }

    @Test fun runningQueryDoesNotNeedTheUiSlotAndDuplicateCannotReplay() {
        val entered = CountDownLatch(1); val release = CountDownLatch(1)
        driver.beforeInput = { entered.countDown(); check(release.await(5, TimeUnit.SECONDS)) }
        val result = AtomicReference<JSONObject>()
        val worker = Thread { result.set(runtime.request("/v2/act", request())) }.apply { start() }
        try {
            assertTrue(entered.await(5, TimeUnit.SECONDS))
            assertEquals("running", query().getString("status"))
            assertThrows(NativeActionRunning::class.java) { runtime.request("/v2/act", request()) }
            assertEquals("unknown", query("missing").getString("status"))
            assertTrue(driver.events.isEmpty())
        } finally { release.countDown(); worker.join(5000) }
        assertFalse(worker.isAlive)
        assertEquals("applied", result.get().getString("effect"))
        assertEquals("finished", query(wait = 10).getString("status"))
        assertEquals(2, driver.events.size)
    }

    @Test fun captureAndVerifyFailuresNeverEraseAnAppliedInput() {
        driver.failScreenshot = true
        val capture = runtime.request("/v2/act", request().put("capture", "afterScreenshot"))
        assertEquals("CAPTURE_FAILED", capture.getString("failure"))
        assertEquals("applied", capture.getString("effect"))
        val request = NativeActRequest("2.0.0", "verify", "session", "1", "example.app",
            NativeActTarget(Json.parseToJsonElement("{\"id\":\"submit\"}")), NativeActAction("tap"), 10,
            NativeActVerify("valueEquals", "expected"))
        val result = NativeAct(driver) { driver.clock }.run(request) {}
        assertEquals("TIMEOUT", result.failure)
        assertEquals("applied", result.effect)
        assertTrue(result.timing.verify > 0)
    }

    @Test fun protectedNonemptyValuesCannotSatisfyExplicitValueEquals() {
        driver.protectedValue = true
        val result = runtime.request("/v2/act", request().put("verify", JSONObject().put("kind", "valueEquals").put("value", "different-secret")))
        assertEquals("TARGET_FACT_UNAVAILABLE", result.getString("failure"))
        assertEquals("applied", result.getString("effect"))
    }

    @Test fun unsupportedSelectorIsRejectedBeforeInputEvenWhenOnlyUsedForVerification() {
        val body = request().put("verify", JSONObject().put("kind", "appears")
            .put("selector", JSONObject().put("text", JSONObject().put("mode", "regex").put("pattern", "a+"))))
        val result = runtime.request("/v2/act", body)
        assertEquals("INVALID_REQUEST", result.getString("failure"))
        assertTrue(driver.events.isEmpty())
        assertEquals(0, driver.samples)
    }

    @Test fun absentPresentationOrReplacedNativeIdentityCannotBeProvedByEqualAxValues() {
        val request = NativeActRequest("2.0.0", "identity", "session", "1", "example.app",
            NativeActTarget(Json.parseToJsonElement("{\"id\":\"submit\"}")), NativeActAction("tap"), 10)
        for (missingPresentation in listOf(true, false)) {
            driver = Driver().apply { presentation = if (missingPresentation) null else 42; changingIdentity = !missingPresentation }
            val result = NativeAct(driver) { driver.clock }.run(request) {}
            assertEquals("TIMEOUT", result.failure)
            assertEquals("not_applied", result.effect)
            assertTrue(result.timing.wait > 0)
            assertTrue(driver.events.isEmpty())
        }
    }

    @Test fun unrelatedChildAnimationDoesNotRequireTheWholeWindowToStopDrawing() {
        driver.tree.getJSONObject(0).put("children", JSONArray().put(node("act:0/0", "spinner")))
        driver.onSample = {
            driver.presentation = 42L + driver.samples
            driver.tree.getJSONObject(0).getJSONArray("children").getJSONObject(0).put("text", "frame ${driver.samples}")
        }
        val result = NativeAct(driver) { driver.clock }.run(tapRequest()) {}
        assertNull(result.failure)
        assertEquals("applied", result.effect)
        assertEquals(2, driver.samples)
        assertEquals(listOf("down", "up"), driver.events)
    }

    @Test fun advancingWindowFramesDoNotAdmitAMovingOrChangingTarget() {
        for (field in listOf("bounds", "text")) {
            driver = Driver()
            driver.onSample = {
                driver.presentation = 42L + driver.samples
                driver.tree.getJSONObject(0).put(field, if (field == "bounds") JSONArray(listOf(driver.samples, 20, 100, 80)) else "value ${driver.samples}")
            }
            val result = NativeAct(driver) { driver.clock }.run(tapRequest()) {}
            assertEquals(field, "TIMEOUT", result.failure)
            assertEquals("not_applied", result.effect)
            assertTrue(driver.events.isEmpty())
        }
    }

    @Test fun aChangingDescendantStillInvalidatesASelectorThatDependsOnItsText() {
        driver.tree.getJSONObject(0).put("children", JSONArray().put(node("act:0/0", "status").put("text", "Ready")))
        driver.onSample = {
            driver.presentation = 42L + driver.samples
            if (driver.samples > 1) driver.tree.getJSONObject(0).getJSONArray("children").getJSONObject(0).put("text", "Busy")
        }
        val selector = Json.parseToJsonElement("""{"kind":"filter","locator":{"id":"submit"},"hasText":"Ready"}""")
        val result = NativeAct(driver) { driver.clock }.run(tapRequest().copy(target = NativeActTarget(selector))) {}
        assertEquals("TIMEOUT", result.failure)
        assertEquals("not_applied", result.effect)
        assertTrue(driver.events.isEmpty())
    }

    @Test fun aPointAndAPointDestinationKeepTheirPresentationGuard() {
        for (destination in listOf(false, true)) {
            driver = Driver().apply { onSample = { presentation = 42L + samples } }
            val point = NativeActTarget(point = listOf(60.0, 50.0))
            val request = tapRequest().let {
                if (destination) it.copy(action = NativeActAction("drag", to = point)) else it.copy(target = point)
            }
            val result = NativeAct(driver) { driver.clock }.run(request) {}
            assertEquals("TIMEOUT", result.failure)
            assertEquals("not_applied", result.effect)
            assertTrue(driver.events.isEmpty())
        }
    }

    @Test fun anAbsentNativeIdentityCannotBeInventedByEqualTargetFacts() {
        driver.identitiesAvailable = false
        val result = NativeAct(driver) { driver.clock }.run(tapRequest()) {}
        assertEquals("TARGET_FACT_UNAVAILABLE", result.failure)
        assertEquals("not_applied", result.effect)
        assertTrue(driver.events.isEmpty())
    }

    private fun scrollFrameLogs() = ShadowLog.getLogsForTag("ViloxTiming").filter { it.msg.startsWith("{") }.map { JSONObject(it.msg) }
        .filter { it.optString("event") == "scroll_until_frame" }

    @Test fun scrollFrameLogConsumesTheExactDecisionSampleWithoutAnotherCaptureOrInput() {
        ShadowLog.clear()
        val arrived = node("act:0/0", "private-until-selector", "private-text").put("visible", false)
        driver.tree.getJSONObject(0).put("children", JSONArray().put(arrived))
        driver.afterInput = { arrived.put("visible", true) }
        val body = request().put("action", JSONObject().put("kind", "scrollUntil").put("direction", "up")
            .put("maxSwipes", 1).put("until", JSONObject().put("id", "private-until-selector")))
        val result = runtime.request("/v2/act", body)
        assertFalse(result.toString(), result.has("failure"))
        assertEquals(4, driver.samples); assertEquals(listOf("down", "up"), driver.events)
        val logs = scrollFrameLogs()
        val satisfied = logs.last { it.getString("phase") == "predicate" }
        assertEquals("satisfied", satisfied.getString("decision")); assertEquals("4", satisfied.getString("captureSeq"))
        assertEquals(1, satisfied.getInt("untilMatchCount")); assertTrue(satisfied.getBoolean("nativeVisible"))
        assertEquals("[10,20,110,80]", satisfied.getJSONArray("ancestorClip").toString())
        assertEquals(satisfied.get("ancestorClip").toString(), satisfied.get("effectiveRect").toString())
        assertFalse(satisfied.getBoolean("keyboardKnown")); assertTrue(satisfied.isNull("keyboardRects"))
        assertEquals(1, satisfied.getInt("inputCount")); assertEquals(1, satisfied.getInt("inputAttemptCount"))
        assertEquals("completed_swipe_calls", satisfied.getString("inputCountBasis"))
        val terminal = logs.last(); assertEquals("terminal", terminal.getString("phase"))
        assertEquals(satisfied.getString("captureSeq"), terminal.getString("captureSeq"))
        assertEquals("action", terminal.getString("actionId")); assertEquals(session, terminal.getString("sessionId"))
        assertEquals("1", terminal.getString("sequence"))
        assertFalse(logs.joinToString().contains("private-")); assertFalse(logs.joinToString().contains("example.app"))
    }

    @Test fun invisibleAndUnavailableScrollFactsKeepTheirOriginalFailureAndNoInput() {
        for (unavailable in listOf(false, true)) {
            ShadowLog.clear()
            val arrived = node("act:0/0", "arrived").put("visible", false)
            if (unavailable) arrived.put("unavailableFields", JSONArray(listOf("visible")))
            driver.tree.getJSONObject(0).put("children", JSONArray().put(arrived))
            val body = request("visibility-$unavailable", if (unavailable) "2" else "1").put("action", JSONObject()
                .put("kind", "scrollUntil").put("direction", "up").put("maxSwipes", 0).put("until", JSONObject().put("id", "arrived")))
            val result = runtime.request("/v2/act", body)
            assertEquals(if (unavailable) "TARGET_FACT_UNAVAILABLE" else "SCROLL_EXHAUSTED", result.getString("failure"))
            assertTrue(driver.events.isEmpty())
            val predicate = scrollFrameLogs().first()
            assertEquals(1, predicate.getInt("untilMatchCount"))
            assertEquals(if (unavailable) "error" else "continue", predicate.getString("decision"))
            if (unavailable) assertTrue(predicate.isNull("nativeVisible")) else assertFalse(predicate.getBoolean("nativeVisible"))
            assertFalse(predicate.getBoolean("clipEvaluated")); assertTrue(predicate.isNull("ancestorClip"))
        }
    }

    @Test fun ambiguousScrollLogRecordsTheCountWithoutLeakingCandidatesOrSelectingOne() {
        ShadowLog.clear()
        driver.tree.getJSONObject(0).put("children", JSONArray().put(node("a", "arrived", "private-a")).put(node("b", "arrived", "private-b")))
        val result = runtime.request("/v2/act", request().put("action", JSONObject().put("kind", "scrollUntil").put("direction", "up")
            .put("until", JSONObject().put("id", "arrived"))))
        assertEquals("AMBIGUOUS", result.getString("failure")); assertEquals(1, driver.samples); assertTrue(driver.events.isEmpty())
        assertEquals(2, scrollFrameLogs().first().getInt("untilMatchCount"))
        assertEquals("error", scrollFrameLogs().first().getString("decision"))
        assertFalse(scrollFrameLogs().joinToString().contains("private-"))
    }

    @Test fun unknownScrollTerminalLogReusesTheOriginalFrameAndCannotCauseASecondInjection() {
        ShadowLog.clear(); driver.failInjection = true
        val body = request().put("action", JSONObject().put("kind", "scrollUntil").put("direction", "up")
            .put("maxSwipes", 2).put("until", JSONObject().put("id", "absent")))
        val result = runtime.request("/v2/act", body)
        assertEquals("unknown", result.getString("effect")); assertEquals("INJECTION_UNCONFIRMED", result.getString("failure"))
        val logs = scrollFrameLogs()
        val terminal = logs.last()
        val predicate = logs.last { it.getString("phase") == "predicate" }
        assertEquals(predicate.getString("captureSeq"), terminal.getString("captureSeq"))
        assertEquals("continue", terminal.getString("decision")); assertEquals("unknown", terminal.getString("effect"))
        assertEquals(1, terminal.getInt("inputAttemptCount")); assertEquals(0, terminal.getInt("inputCount"))
        val count = logs.size
        assertEquals(result.toString(), runtime.request("/v2/act", body).toString())
        assertEquals(result.toString(), query().getJSONObject("result").toString())
        assertEquals(count, scrollFrameLogs().size); assertEquals(1, driver.events.count { it == "down" })
    }

    private fun tapRequest() = NativeActRequest("2.0.0", "identity", "session", "1", "example.app",
        NativeActTarget(Json.parseToJsonElement("{\"id\":\"submit\"}")), NativeActAction("tap"), 10)

    private class Driver : ActDriver {
        var clock = 1L
        var tree = JSONArray().put(node("act:0"))
        var samples = 0
        var waits = 0
        var invalidatedReads = 0L
        var presentation: Long? = 42
        var changingIdentity = false
        var identitiesAvailable = true
        var onSample: () -> Unit = {}
        var beforeInput: () -> Unit = {}
        var afterDown: () -> Unit = {}
        var failScreenshot = false
        var failInjection = false
        var rejectInjection = false
        var afterInput: () -> Unit = {}
        var protectedValue = false
        val events = mutableListOf<String>()
        override fun sample(pointer: Boolean, deadline: Long, current: () -> Unit): ActFrame {
            current(); samples++; clock++
            onSample()
            val screen = TouchRect(0, 0, 320, 640)
            val window = CaptureWindow(7, 1, 1, null, emptyList(), screen.toArray().toList(), true, true,
                false, "app", 0, listOf(screen), true)
            return ActFrame("example.app", 320, 640, 7, JSONArray(tree.toString()),
                if (identitiesAvailable) NativeAct.flatten(tree).associate { it.getString("nodeId") to if (changingIdentity) Any() else "native-${it.getString("nodeId")}" } else emptyMap(),
                presentation, samples.toLong(), { TouchGeometry(7, listOf(window), 320, 640) }, {}, samples.toString(), invalidatedReads)
        }
        override fun check(target: ActTarget, current: () -> Unit) { current(); beforeInput(); current() }
        override fun input(action: NativeActAction, target: ActTarget?, destination: ActTarget?, current: () -> Unit): InputCompletion =
            InputSequence(object : InputSink {
                override fun inject(event: NativeEvent): Boolean {
                    events.add(event.action)
                    if (event.action == "down" && failInjection) error("input completion unavailable")
                    if (event.action == "down" && rejectInjection) return false
                    if (event.action == "down") afterDown()
                    if (event.action == "up") afterInput()
                    return true
                }
            }, current).run { sequence ->
                sequence.send(NativeEvent("touch", "down")) && sequence.send(NativeEvent("touch", "up"))
            }
        override fun value(target: ActTarget, current: () -> Unit): Pair<String, Boolean>? { current(); return "actual" to protectedValue }
        override fun awaitChange(generation: Long, deadline: Long, current: () -> Unit) { waits++; clock = deadline; current() }
        override fun screenshot(current: () -> Unit): ActScreenshot {
            current(); if (failScreenshot) error("capture failed")
            return ActScreenshot("png", (++samples).toString(), "example.app")
        }
    }
    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        @Suppress("DEPRECATION")
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo = AccessibilityNodeInfo.obtain().apply { packageName = "example.app" }
    }
    companion object {
        private fun node(ref: String, id: String = "submit", text: String = "Save", children: JSONArray = JSONArray()) = JSONObject()
            .put("nodeId", ref).put("id", id).put("text", text).put("class", "android.widget.Button")
            .put("package", "example.app").put("label", text).put("bounds", JSONArray(listOf(10, 20, 110, 80)))
            .put("enabled", true).put("visible", true).put("clickable", true).put("children", children)
    }
}
