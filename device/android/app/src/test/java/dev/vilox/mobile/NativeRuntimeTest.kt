package dev.vilox.mobile

import android.app.UiAutomation
import android.graphics.Bitmap
import android.view.accessibility.AccessibilityNodeInfo
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference
import org.json.JSONArray
import org.json.JSONObject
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

/** Exercises the actual native runtime contract with controlled public SDK calls. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [NativeRuntimeTest.Automation::class])
class NativeRuntimeTest {
    private lateinit var runtime: NativeRuntime
    private lateinit var validator: SchemaValidator
    private fun request(session: String) = JSONObject().put("sessionId", session)
    private fun observeRequest(session: String) = request(session).put("projection", "combined")
    private fun hello() = runtime.request("/v2/hello", JSONObject().put("deviceId", "device"))
    private fun session() = hello().getJSONObject("session").getString("sessionId")
    private fun command(id: String, session: String, sequence: String = "1") = JSONObject()
        .put("protocolVersion", "2.0.0").put("requestId", id).put("sessionId", session)
        .put("sequence", sequence).put("operation", "terminate")
        .put("params", JSONObject().put("app", "outside.scope"))

    @Before fun create() {
        Automation.entered = null; Automation.release = null; Automation.reads = 0; Automation.failRoot = false; Automation.changingRoot = false
        val context = RuntimeEnvironment.getApplication()
        runtime = NativeRuntime(ShadowInstrumentation.getInstrumentation().uiAutomation,
            BootstrapConfig("device", "prepare_test", listOf("dev.vilox.demo"), "127.0.0.1", 37191,
                "/data/local/tmp/vilox-app-command-prepare_test.sh"), context, 0)
        validator = SchemaValidator(context)
    }

    @Test fun helloReusesItsSessionAndOpeningRequiresActualStoppedOldSession() {
        val original = session()
        validator.validate("NativeHello", hello())
        val observation = hello().getJSONObject("capabilities").getJSONObject("observe")
        assertEquals("available", observation.getString("status"))
        assertEquals("native_rpc", observation.getString("certaintyMode"))
        assertEquals(original, session())
        assertThrows(IllegalStateException::class.java) { runtime.request("/v2/session/open", request(original)) }
        assertEquals("stopped", runtime.request("/v2/session/stop", request(original)).getString("state"))
        val next = runtime.request("/v2/session/open", request(original))
        validator.validate("NativeHello", next)
        assertNotEquals(original, next.getJSONObject("session").getString("sessionId"))
        val refused = runtime.request("/v2/execute", command("old", original))
        assertEquals("rejected", refused.getString("status"))
        assertEquals(original, refused.getString("sessionId"))
        assertEquals("old", refused.getString("requestId"))
        assertThrows(IllegalArgumentException::class.java) { runtime.request("/v2/session/stop", request(original)) }
    }

    @Test fun changingCaptureIsResampleableAndReleasesItsReadSlot() {
        Automation.changingRoot = true
        val id = session()
        val failure = assertThrows(NativeReadFailure::class.java) { runtime.request("/v2/observe", observeRequest(id)) }
        assertEquals("NATIVE_OBSERVATION_CAPTURE_CHANGED", failure.code)
        assertEquals("idle", runtime.request("/v2/session/status", request(id)).getString("state"))
        Automation.changingRoot = false
        assertEquals("dev.vilox.demo", runtime.request("/v2/app-context", request(id)).getString("appContext"))
    }

    @Test fun candidateRequiresExplicitFieldsBeforeAnySdkRead() {
        val id = session()
        val before = Automation.reads
        for (body in listOf(request(id), request(id).put("fields", "text"))) {
            assertThrows(IllegalArgumentException::class.java) { runtime.request("/v2/candidate", body) }
        }
        assertEquals(before, Automation.reads)
        for (fields in listOf(listOf("id", "text"), listOf("id", "visible"))) {
            validator.validate("NativeCandidateRequest", request(id).put("fields", JSONArray(fields)))
        }
        assertEquals("idle", runtime.request("/v2/session/status", request(id)).getString("state"))
    }

    @Test fun oldProtocolAndExtraIdentityFieldsAreRejectedBeforeSdkAdmission() {
        val session = session()
        for (invalid in listOf(command("bad", session).put("protocolVersion", "1.0.0"),
            command("bad", session).put("controllerBinding", "old"), command("bad", session).put("sequence", "01"))) {
            assertThrows(IllegalArgumentException::class.java) { runtime.request("/v2/execute", invalid) }
        }
        val valid = runtime.request("/v2/execute", command("valid", session))
        assertEquals("rejected", valid.getString("status")) // outside App scope, not replay/sequence rejection
        assertEquals("App_command_preflight_failed", valid.getString("code"))
        assertEquals("EXECUTION_SEQUENCE_CONSUMED", runtime.request("/v2/execute", command("again", session)).getString("code"))
    }

    @Test fun selectorGuardAndExclusivePinchTargetAreValidatedBeforeSdkAdmission() {
        val session = session()
        fun tap() = command("target", session).put("operation", "tap")
            .put("params", JSONObject().put("app", "dev.vilox.demo")
                .put("selector", JSONObject().put("nodeId", "1:0")))
            .put("observation", JSONObject().put("captureSeq", "1").put("sessionId", session)
                .put("appContext", "dev.vilox.demo").put("viewport", JSONObject()))
        val snapshot = tap().put("targetGuard", JSONObject().put("kind", "snapshot"))
        validator.validate("NativeCommand", snapshot)
        validator.validate("NativeCommand", tap().put("targetGuard", JSONObject().put("kind", "selector")
            .put("fields", JSONArray(listOf("id", "text")))))
        val invalid = listOf(
            tap(),
            tap().put("targetGuard", JSONObject().put("kind", "selector")),
            tap().put("targetGuard", JSONObject().put("kind", "snapshot").put("fields", JSONArray())),
            tap().put("targetGuard", JSONObject().put("kind", "selector").put("fields", JSONArray(listOf("id", "id")))),
            tap().put("targetGuard", JSONObject().put("kind", "other")),
            JSONObject(snapshot.toString()).put("operation", "pinch").put("params", JSONObject()
                .put("app", "dev.vilox.demo").put("scale", 2).put("center", JSONArray(listOf(10, 10)))
                .put("selector", JSONObject().put("nodeId", "1:0")))
        )
        val reads = Automation.reads
        for (value in invalid) {
            assertThrows(IllegalArgumentException::class.java) { runtime.request("/v2/execute", value) }
            assertEquals("idle", runtime.request("/v2/session/status", request(session)).getString("state"))
        }
        assertEquals(reads, Automation.reads)
        // Bad envelopes must not consume the first input sequence.
        assertEquals("App_command_preflight_failed", runtime.request("/v2/execute", command("valid", session)).getString("code"))
    }

    @Test fun readsAndInputsShareOneSlotAndStopDoesNotWaitForTheSdk() {
        val session = session()
        val entered = CountDownLatch(1); val release = CountDownLatch(1)
        Automation.entered = entered; Automation.release = release
        val outcome = AtomicReference<Throwable>()
        val reader = Thread {
            try { runtime.request("/v2/app-context", request(session)) }
            catch (error: Throwable) { outcome.set(error) }
        }
        reader.start()
        try {
            assertTrue(entered.await(5, TimeUnit.SECONDS))
            assertEquals("running", runtime.request("/v2/session/status", request(session)).getString("state"))
            assertEquals("EXECUTION_SESSION_BUSY", runtime.request("/v2/execute", command("busy", session)).getString("code"))
            val busyRead = assertThrows(NativeReadFailure::class.java) { runtime.request("/v2/app-context", request(session)) }
            assertEquals("NATIVE_OBSERVATION_BUSY", busyRead.code)
            assertEquals("stopping", runtime.request("/v2/session/stop", request(session)).getString("state"))
            assertTrue(reader.isAlive)
            assertThrows(IllegalStateException::class.java) { runtime.request("/v2/session/open", request(session)) }
        } finally { release.countDown(); reader.join(10000) }
        assertFalse(reader.isAlive)
        assertEquals("NATIVE_OBSERVATION_SESSION_STOPPING", (outcome.get() as NativeReadFailure).code)
        assertEquals("stopped", runtime.request("/v2/session/status", request(session)).getString("state"))
        assertEquals(1, Automation.reads)
    }

    @Test fun noLegacyNativeRoutesRemain() {
        for (route in listOf("/v1/hello", "/v1/input", "/v1/result", "/v1/journal", "/v1/fence", "/v1/acknowledge"))
            assertThrows(IllegalArgumentException::class.java) { runtime.request(route, JSONObject()) }
    }

    @Test fun persistentHttpFramesKeepRequestBoundariesAndRejectConsumedRequests() {
        val session = session()
        val server = java.net.ServerSocket(0, 1, java.net.InetAddress.getByName("127.0.0.1"))
        val failure = AtomicReference<Throwable>()
        val serving = Thread {
            try { server.accept().use { ViloxInstrumentation().serve(it, runtime) } }
            catch (error: Throwable) { failure.set(error) }
        }
        serving.start()
        try {
            java.net.Socket("127.0.0.1", server.localPort).use { client ->
                client.soTimeout = 5000
                fun frame(path: String, body: JSONObject, close: Boolean = false): ByteArray {
                    val bytes = body.toString().toByteArray(Charsets.UTF_8)
                    return ("POST $path HTTP/1.1\r\nContent-Length: ${bytes.size}\r\nConnection: ${if (close) "close" else "keep-alive"}\r\n\r\n").toByteArray() + bytes
                }
                val wire = frame("/v2/execute", command("one", session)) +
                    frame("/v2/execute", command("duplicate", session)) + frame("/v2/session/status", request(session), true)
                client.getOutputStream().apply { write(wire, 0, 7); flush(); write(wire, 7, wire.size - 7); flush() }
                val input = java.io.BufferedInputStream(client.getInputStream())
                fun line(): String {
                    val bytes = java.io.ByteArrayOutputStream()
                    while (true) { val c = input.read(); check(c >= 0); if (c == 10) break; bytes.write(c) }
                    return bytes.toString("UTF-8").trimEnd('\r')
                }
                for (index in 0..2) {
                    assertEquals("HTTP/1.1 200 OK", line())
                    var length = 0
                    while (true) { val header = line(); if (header.isEmpty()) break
                        if (header.startsWith("Content-Length:")) length = header.substringAfter(':').trim().toInt() }
                    val bytes = ByteArray(length); var offset = 0
                    while (offset < length) { val count = input.read(bytes, offset, length - offset); check(count > 0); offset += count }
                    val body = JSONObject(String(bytes, Charsets.UTF_8))
                    when (index) {
                        0 -> assertEquals("App_command_preflight_failed", body.getString("code"))
                        1 -> assertEquals("EXECUTION_SEQUENCE_CONSUMED", body.getString("code"))
                        2 -> assertEquals("idle", body.getString("state"))
                    }
                }
                assertEquals(-1, input.read())
            }
        } finally { server.close(); serving.join(5000) }
        assertFalse(serving.isAlive)
        failure.get()?.let { throw AssertionError("native HTTP server failed", it) }
    }

    @Test fun readHttpErrorsDistinguishSessionConflictFromActualCaptureFailure() {
        fun exchange(sessionId: String): Pair<String, JSONObject> {
            val server = java.net.ServerSocket(0, 1, java.net.InetAddress.getByName("127.0.0.1"))
            val serving = Thread { server.accept().use { ViloxInstrumentation().serve(it, runtime) } }.apply { start() }
            try {
                java.net.Socket("127.0.0.1", server.localPort).use { client ->
                    client.soTimeout = 5000
                    val bytes = observeRequest(sessionId).toString().toByteArray()
                    client.getOutputStream().apply {
                        write("POST /v2/observe HTTP/1.1\r\nContent-Length: ${bytes.size}\r\nConnection: close\r\n\r\n".toByteArray())
                        write(bytes); flush()
                    }
                    val response = client.getInputStream().bufferedReader().readText()
                    return response.substringBefore("\r\n") to JSONObject(response.substringAfter("\r\n\r\n"))
                }
            } finally { server.close(); serving.join(5000) }
        }
        val changed = exchange("old-session")
        assertEquals("HTTP/1.1 409 Conflict", changed.first)
        assertEquals("NATIVE_OBSERVATION_SESSION_CHANGED", changed.second.getString("code"))
        validator.validate("NativeReadError", changed.second)
        Automation.failRoot = true
        val failed = exchange(session())
        assertEquals("HTTP/1.1 500 Internal Server Error", failed.first)
        assertEquals("NATIVE_OBSERVATION_CAPTURE_FAILED", failed.second.getString("code"))
        validator.validate("NativeReadError", failed.second)
    }

    @Test fun halfClosedHttpReadStillReturnsItsActualSdkResult() {
        val server = java.net.ServerSocket(0, 1, java.net.InetAddress.getByName("127.0.0.1"))
        val failure = AtomicReference<Throwable>()
        val serving = Thread {
            try { server.accept().use { ViloxInstrumentation().serve(it, runtime) } }
            catch (error: Throwable) { failure.set(error) }
        }.apply { start() }
        try {
            java.net.Socket("127.0.0.1", server.localPort).use { client ->
                client.soTimeout = 5000
                val body = request(session()).toString().toByteArray()
                client.getOutputStream().apply {
                    write("POST /v2/app-context HTTP/1.1\r\nContent-Length: ${body.size}\r\nConnection: close\r\n\r\n".toByteArray())
                    write(body); flush()
                }
                client.shutdownOutput()
                val reply = client.getInputStream().bufferedReader().readText()
                assertEquals("HTTP/1.1 200 OK", reply.substringBefore("\r\n"))
                val context = JSONObject(reply.substringAfter("\r\n\r\n"))
                assertEquals("dev.vilox.demo", context.getString("appContext"))
                validator.validate("NativeAppContext", context)
            }
        } finally { server.close(); serving.join(5000) }
        assertFalse(serving.isAlive)
        failure.get()?.let { throw AssertionError("native HTTP server failed", it) }
    }

    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object { var entered: CountDownLatch? = null; var release: CountDownLatch? = null; var reads = 0; var failRoot = false; var changingRoot = false }
        @Suppress("DEPRECATION")
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo {
            if (failRoot) error("controlled SDK failure")
            if (changingRoot) throw StableCapture.Unavailable()
            reads++; entered?.countDown(); check(release?.await(5, TimeUnit.SECONDS) != false)
            return AccessibilityNodeInfo.obtain().apply {
                packageName = "dev.vilox.demo"; shadowOf(this).setRefreshReturnValue(true)
            }
        }
        @Implementation protected fun executeShellCommand(command: String): android.os.ParcelFileDescriptor {
            check(command == "dumpsys -t 1 window " + if (android.os.Build.VERSION.SDK_INT >= 29) "displays" else "windows")
            if (failRoot) error("controlled metadata source failure")
            reads++; entered?.countDown(); check(release?.await(5, TimeUnit.SECONDS) != false)
            return focusDescriptor(focusDump())
        }
        @Implementation protected override fun takeScreenshot(): Bitmap = error("App context cannot capture pixels")
    }
}
