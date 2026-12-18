package dev.vilox.mobile

import dev.vilox.mobile.protocol.NativeActAction
import dev.vilox.mobile.protocol.NativeActInputDiagnostics
import dev.vilox.mobile.protocol.NativeActRequest
import dev.vilox.mobile.protocol.NativeActTarget
import kotlinx.serialization.json.Json
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class NativeActTest {
    private class FakeDriver(
        private val boundsFor: (Int) -> IntArray,
        private val input: (Int, ActTarget?) -> InputCompletion,
    ) : ActDriver {
        var clock = 0L
        var samples = 0
        var inputCalls = 0
        var appliedInputs = 0
        val inputBounds = mutableListOf<TouchRect?>()

        override fun sample(pointer: Boolean, deadline: Long, current: () -> Unit): ActFrame {
            current()
            clock += 40
            val index = samples++
            val bounds = boundsFor(index)
            val node = JSONObject()
                .put("nodeId", "act:0")
                .put("id", "login-submit")
                .put("class", "android.view.View")
                .put("enabled", true)
                .put("visible", true)
                .put("bounds", JSONArray(bounds.toList()))
                .put("children", JSONArray())
            return ActFrame(
                app = "com.example.app",
                width = 1080,
                height = 2400,
                windowId = 106,
                nodes = JSONArray(listOf(node)),
                identities = mapOf("act:0" to "target-identity"),
                presentation = 1000L + index,
                generation = index.toLong(),
                geometry = {
                    TouchGeometry(106, listOf(CaptureWindow(
                        106, 1, 1, null, emptyList(), listOf(0, 0, 1080, 2400),
                        true, true, false, null, 0, listOf(TouchRect(0, 0, 1080, 2400)), true,
                    )), 1080, 2400)
                },
                closeFrame = {},
                captureSeq = "capture-$index",
                rotation = 0,
            )
        }

        override fun check(target: ActTarget, current: () -> Unit) = current()

        override fun input(action: NativeActAction, target: ActTarget?, destination: ActTarget?, current: () -> Unit): InputCompletion {
            current()
            clock += 10
            val index = inputCalls++
            inputBounds.add(target?.bounds)
            val completion = input(index, target)
            if (completion.status == "completed") appliedInputs++
            return completion
        }

        override fun value(target: ActTarget, current: () -> Unit): Pair<String, Boolean>? = null
        override fun generation(): Long = samples.toLong()
        override fun awaitChange(generation: Long, deadline: Long, current: () -> Unit) {
            current()
            clock += 60
        }
        override fun screenshot(current: () -> Unit): ActScreenshot = error("screenshot not used")
    }

    private fun tapRequest(timeoutMs: Long = 1_000L) = NativeActRequest(
        protocolVersion = "2.0.0",
        actionId = "action-1",
        sessionId = "session-1",
        sequence = "207",
        app = "com.example.app",
        target = NativeActTarget(selector = Json.parseToJsonElement("""{"id":"login-submit"}""")),
        action = NativeActAction(kind = "tap"),
        timeoutMs = timeoutMs,
    )

    private fun completion(
        code: String = "TARGET_NOT_STABLE",
        status: String = "failed",
        effect: String = "not_applied",
        partial: Boolean = false,
        diagnostics: NativeActInputDiagnostics? = NativeActInputDiagnostics(
            mutationsStarted = 0,
            acceptedEvents = 0,
            contactOpen = false,
            keysOpen = false,
            completedTouchContacts = 0,
            cleanupConfirmed = true,
            status = status,
            code = code,
            effect = effect,
        ),
    ) = InputCompletion(
        status = status,
        code = code,
        partial = partial,
        effect = effect,
        diagnostics = diagnostics,
        failureOrigin = InputFailureOrigin.DOWN_GUARD,
        exceptionType = "dev.vilox.mobile.NativeActAbort",
    )

    @Test
    fun zeroDispatchLiveGuardRejectionReadmitsAndTapsOnce() {
        val oldBounds = intArrayOf(42, 275, 1038, 401)
        val movedBounds = intArrayOf(42, 222, 1038, 348)
        val driver = FakeDriver(
            boundsFor = { index -> if (index < 4) oldBounds else movedBounds },
            input = { index, _ ->
                if (index == 0) completion() else completion(status = "completed", effect = "applied")
            },
        )

        val result = NativeAct(driver, now = { driver.clock }).run(tapRequest(), current = {})

        assertNull(result.failure)
        assertEquals("applied", result.effect)
        assertEquals(2, driver.inputCalls)
        assertEquals(1, driver.appliedInputs)
        assertEquals(
            listOf(TouchRect(42, 275, 1038, 401), TouchRect(42, 222, 1038, 348)),
            driver.inputBounds,
        )
        assertEquals(listOf(42L, 222L, 1038L, 348L), result.target?.bounds)
    }

    @Test
    fun movingTargetExhaustsOriginalDeadlineWithoutSecondInput() {
        val driver = FakeDriver(
            boundsFor = { index ->
                if (index < 4) intArrayOf(42, 275, 1038, 401)
                else intArrayOf(42, 275 - index, 1038, 401 - index)
            },
            input = { _, _ -> completion() },
        )

        val result = NativeAct(driver, now = { driver.clock }).run(tapRequest(timeoutMs = 800L), current = {})

        assertEquals("TARGET_NOT_STABLE", result.failure)
        assertEquals("not_applied", result.effect)
        assertEquals(1, driver.inputCalls)
        assertEquals(0, driver.appliedInputs)
        assertTrue(driver.clock >= 800L && driver.clock < 900L)
    }

    @Test
    fun dispatchedOrUnconfirmedInputIsNeverRetried() {
        val cases = listOf(
            completion(effect = "applied", diagnostics = NativeActInputDiagnostics(
                1, 1, false, false, 0, true, "failed", "TARGET_NOT_STABLE", "applied")),
            completion(effect = "applied", diagnostics = NativeActInputDiagnostics(
                1, 1, true, false, 0, true, "failed", "TARGET_NOT_STABLE", "applied")),
            completion(diagnostics = NativeActInputDiagnostics(
                0, 1, false, false, 0, true, "failed", "TARGET_NOT_STABLE", "not_applied")),
            completion(diagnostics = NativeActInputDiagnostics(
                0, 0, false, true, 0, true, "failed", "TARGET_NOT_STABLE", "not_applied")),
            completion(diagnostics = NativeActInputDiagnostics(
                0, 0, false, false, 0, false, "failed", "TARGET_NOT_STABLE", "not_applied")),
            completion(partial = true),
            completion(diagnostics = null),
            completion(effect = "unknown", diagnostics = NativeActInputDiagnostics(
                0, 0, false, false, 0, true, "failed", "TARGET_NOT_STABLE", "unknown")),
        )
        val oldBounds = intArrayOf(42, 275, 1038, 401)
        for (rejected in cases) {
            val driver = FakeDriver(
                boundsFor = { oldBounds },
                input = { index, _ ->
                    if (index == 0) rejected else completion(status = "completed", effect = "applied")
                },
            )

            val result = NativeAct(driver, now = { driver.clock }).run(tapRequest(), current = {})

            assertEquals("TARGET_NOT_STABLE", result.failure)
            assertEquals(1, driver.inputCalls)
            assertEquals(0, driver.appliedInputs)
        }
    }

    @Test
    fun unknownEffectFromInterruptedInputMapsToInjectionUnconfirmed() {
        val oldBounds = intArrayOf(42, 275, 1038, 401)
        val driver = FakeDriver(
            boundsFor = { oldBounds },
            input = { _, _ ->
                completion(
                    status = "interrupted",
                    code = "SDK_COMPLETION_UNAVAILABLE",
                    effect = "unknown",
                    partial = true,
                    diagnostics = NativeActInputDiagnostics(
                        mutationsStarted = 1,
                        acceptedEvents = 0,
                        contactOpen = false,
                        keysOpen = false,
                        completedTouchContacts = 0,
                        cleanupConfirmed = false,
                        status = "interrupted",
                        code = "SDK_COMPLETION_UNAVAILABLE",
                        effect = "unknown",
                    ),
                )
            },
        )

        val result = NativeAct(driver, now = { driver.clock }).run(tapRequest(), current = {})

        assertEquals("unknown", result.effect)
        assertEquals("INJECTION_UNCONFIRMED", result.failure)
    }

    @Test
    fun deadlineCrossedDuringFinalInjectionKeepsAppliedEffectAndTimesOut() {
        val oldBounds = intArrayOf(42, 275, 1038, 401)
        lateinit var driver: FakeDriver
        driver = FakeDriver(
            boundsFor = { oldBounds },
            input = { index, _ ->
                if (index == 0) {
                    driver.clock = 1_001L
                    completion(status = "completed", effect = "applied")
                } else completion(status = "completed", effect = "applied")
            },
        )

        val result = NativeAct(driver, now = { driver.clock }).run(tapRequest(timeoutMs = 1_000L), current = {})

        assertEquals("applied", result.effect)
        assertEquals("TIMEOUT", result.failure)
        assertEquals(1, driver.inputCalls)
    }

    @Test
    fun stopDuringFinalInjectionKeepsAppliedEffectAndCancels() {
        val oldBounds = intArrayOf(42, 275, 1038, 401)
        var stopping = false
        val driver = FakeDriver(
            boundsFor = { oldBounds },
            input = { index, _ ->
                if (index == 0) {
                    stopping = true
                    completion(status = "completed", effect = "applied")
                } else completion(status = "completed", effect = "applied")
            },
        )
        val current = { if (stopping) throw ExecutionSession.Stopped() }

        val result = NativeAct(driver, now = { driver.clock }).run(tapRequest(), current = current)

        assertEquals("applied", result.effect)
        assertEquals("CANCELLED", result.failure)
        assertEquals(1, driver.inputCalls)
    }

    @Test
    fun suppliedTaskDeadlineOverridesRequestTimeout() {
        val oldBounds = intArrayOf(42, 275, 1038, 401)
        val driver = FakeDriver(
            boundsFor = { oldBounds },
            input = { _, _ -> completion(status = "completed", effect = "applied") },
        )

        val result = NativeAct(driver, now = { driver.clock }).run(
            tapRequest(timeoutMs = 60_000L), current = {}, requestDeadline = 150L)

        assertEquals("TIMEOUT", result.failure)
        assertEquals("not_applied", result.effect)
        assertEquals(0, driver.inputCalls)
    }
}
