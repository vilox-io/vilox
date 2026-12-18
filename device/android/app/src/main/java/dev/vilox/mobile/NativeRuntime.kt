package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Context
import android.os.SystemClock
import dev.vilox.mobile.protocol.PROTOCOL_VERSION
import dev.vilox.mobile.protocol.NativeActRequest
import dev.vilox.mobile.protocol.NativeActResult
import dev.vilox.mobile.protocol.NativeActTiming
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import org.json.JSONObject

/** The current execution session owns the single UI slot, including observation reads. */
internal class NativeRuntime(
    ui: UiAutomation,
    private val config: BootstrapConfig,
    private val context: Context,
    userId: Int,
) {
    private val lifecycle = Any()
    private val createExecutor = { session: ExecutionSession ->
        NativeExecutor(ui, session, config.systemApps, context, userId, config.commandScript)
    }
    @Volatile private var session = ExecutionSession(config.deviceId)
    private var executor = createExecutor(session)
    private var closing = false

    fun stopSession() { synchronized(lifecycle) { session.stop() } }

    private inline fun <reified T> encoded(value: T): JSONObject = JSONObject(Json.encodeToString(value))

    private fun deadlineAt(receivedAtMs: Long, timeoutMs: Long): Long =
        if (timeoutMs > Long.MAX_VALUE - receivedAtMs) Long.MAX_VALUE else receivedAtMs + timeoutMs

    private fun hello(): JSONObject = JSONObject().put("protocolVersion", PROTOCOL_VERSION)
        .put("deviceId", config.deviceId).put("platform", "android")
        .put("session", encoded(session.status())).put("capabilities", executor.capabilities())

    private fun verifySdk(expectedSessionId: String? = null) {
        val (current, native, task) = synchronized(lifecycle) {
            check(!closing) { "EXECUTION_SESSION_STOPPING" }
            if (expectedSessionId != null) require(expectedSessionId == session.id) { "EXECUTION_SESSION_CHANGED" }
            Triple(session, executor, session.beginQualification())
        }
        try { native.verifySdk() }
        catch (error: Exception) {
            android.util.Log.e("ViloxNative", "SDK qualification failed: preparationId=" +
                config.preparationId + " sessionId=" + current.id, error)
            throw NativeQualificationFailure()
        } finally { current.release(task) }
    }

    fun request(path: String, payload: JSONObject, readCurrent: () -> Unit = {}): JSONObject {
        val started = System.nanoTime()
        val receivedAtMs = SystemClock.uptimeMillis()
        try {
        when (path) {
            "/v2/hello" -> {
                require(payload.getString("deviceId") == config.deviceId) { "EXECUTION_DEVICE_CHANGED" }
                if (payload.optBoolean("verifySDK")) verifySdk()
                return synchronized(lifecycle) { hello() }
            }
            "/v2/session/status", "/v2/session/stop", "/v2/session/open" -> {
                if (path == "/v2/session/open") {
                    synchronized(lifecycle) {
                        check(!closing) { "EXECUTION_SESSION_STOPPING" }
                        require(payload.getString("sessionId") == session.id) { "EXECUTION_SESSION_CHANGED" }
                        check(session.status().state == "stopped") { "EXECUTION_SESSION_NOT_STOPPED" }
                    }
                    verifySdk(payload.getString("sessionId"))
                }
                return synchronized(lifecycle) {
                    require(payload.getString("sessionId") == session.id) { "EXECUTION_SESSION_CHANGED" }
                    when (path) {
                        "/v2/session/status" -> encoded(session.status())
                        "/v2/session/stop" -> encoded(session.stop())
                        else -> {
                            check(!closing) { "EXECUTION_SESSION_STOPPING" }
                            check(session.status().state == "stopped") { "EXECUTION_SESSION_NOT_STOPPED" }
                            executor.close()
                            val replacement = ExecutionSession(config.deviceId)
                            val replacementExecutor = createExecutor(replacement)
                            executor = replacementExecutor
                            session = replacement
                            hello()
                        }
                    }
                }
            }
            "/v2/execute" -> {
                val timeoutMs = payload.getLong("timeoutMs")
                val deadlineMs = deadlineAt(receivedAtMs, timeoutMs)
                val (native, admission) = synchronized(lifecycle) {
                    Pair(executor, session.begin(payload.getString("requestId"),
                        payload.getString("sessionId"), deadlineMs))
                }
                return when (admission) {
                    is ExecutionSession.Admission.Rejected -> encoded(admission.reply)
                    is ExecutionSession.Admission.Accepted -> encoded(native.execute(payload, admission.task))
                }
            }
            "/v2/act" -> {
                val request = Json.decodeFromString<NativeActRequest>(payload.toString())
                val deadlineMs = deadlineAt(receivedAtMs, request.timeoutMs)
                val (current, native, admission) = synchronized(lifecycle) {
                    Triple(session, executor, session.begin(request.actionId, request.sessionId, deadlineMs))
                }
                val result = when (admission) {
                    is ExecutionSession.Admission.Rejected -> NativeActResult(request.actionId, request.sessionId,
                        "not_applied", when (admission.reply.code) {
                            "NATIVE_SESSION_CHANGED" -> "SESSION_CHANGED"
                            "EXECUTION_SESSION_STOPPING" -> "SESSION_STOPPING"
                            else -> "SESSION_BUSY"
                        }, timing = NativeActTiming(0, 0, 0, 0))
                    is ExecutionSession.Admission.Accepted -> {
                        val completed = try { native.act(request, admission.task, readCurrent) }
                        catch (error: Exception) {
                            android.util.Log.e("ViloxNative", "Act outcome unavailable actionId=${request.actionId}", error)
                            NativeActResult(request.actionId, request.sessionId, "unknown", "INJECTION_UNCONFIRMED",
                                timing = NativeActTiming(0, 0, 0, 0))
                        } finally {
                            current.release(admission.task)
                        }
                        completed
                    }
                }
                return encoded(result)
            }
            "/v2/observe", "/v2/candidate", "/v2/app-context" -> {
                val (current, native, task) = synchronized(lifecycle) {
                    if (payload.getString("sessionId") != session.id) throw NativeReadFailure("NATIVE_OBSERVATION_SESSION_CHANGED")
                    Triple(session, executor, try { session.beginRead() }
                        catch (_: ExecutionSession.Stopped) { throw NativeReadFailure("NATIVE_OBSERVATION_SESSION_STOPPING") }
                        catch (_: IllegalStateException) { throw NativeReadFailure("NATIVE_OBSERVATION_BUSY") })
                }
                val checkRead = { current.checkCurrent(task); readCurrent() }
                try {
                    checkRead()
                    val result = when (path) {
                        "/v2/observe" -> native.observe(payload.getString("projection"), checkRead)
                        "/v2/candidate" -> native.candidate(checkRead, payload.getJSONArray("fields").let { fields ->
                            (0 until fields.length()).map { fields.getString(it) }.toSet()
                        })
                        else -> native.appContext(current.id, checkRead)
                    }
                    checkRead()
                    return result
                } catch (error: NativeReadFailure) { throw error }
                catch (_: ExecutionSession.Stopped) { throw NativeReadFailure("NATIVE_OBSERVATION_SESSION_STOPPING") }
                catch (_: ReadAbandoned) { throw NativeReadFailure("NATIVE_OBSERVATION_TRANSPORT_FAILED") }
                catch (error: CaptureChanged) {
                    android.util.Log.w("ViloxNative", "native capture changed: $path ${error.message}")
                    throw NativeReadFailure("NATIVE_OBSERVATION_CAPTURE_CHANGED")
                }
                catch (error: CaptureUnavailable) {
                    android.util.Log.w("ViloxNative", "native capture unavailable: $path ${error.cause?.message ?: error.message}")
                    // Budget/SDK unavailability is not proof of a changed
                    // capture and must not trigger changed-capture resampling.
                    throw NativeReadFailure("NATIVE_OBSERVATION_CAPTURE_FAILED")
                }
                catch (error: Exception) {
                    android.util.Log.e("ViloxNative", "native read failed: $path", error)
                    throw NativeReadFailure("NATIVE_OBSERVATION_CAPTURE_FAILED")
                } finally { current.release(task) }
            }
            else -> throw IllegalArgumentException("NATIVE_METHOD_UNSUPPORTED")
        }
        } finally {
            android.util.Log.i("ViloxTiming", "stage=runtime." + path.substringAfterLast('/') +
                " sessionId=" + session.id + " duration_ns=" + (System.nanoTime() - started))
        }
    }

    /** Closing stops admission and runs executor cleanup once the active task releases. */
    fun close() {
        synchronized(lifecycle) {
            if (!closing) {
                closing = true
                val current = executor
                session.close { current.close() }
            }
        }
    }
}

internal class NativeReadFailure(val code: String) : IllegalStateException(code)
internal class NativeQualificationFailure : IllegalStateException("NATIVE_SDK_CHANNEL_UNAVAILABLE")
internal class ReadAbandoned : IllegalStateException("NATIVE_READ_ABANDONED")
