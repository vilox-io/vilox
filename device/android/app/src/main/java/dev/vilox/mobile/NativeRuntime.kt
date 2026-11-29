package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Context
import android.util.Base64
import dev.vilox.mobile.protocol.PROTOCOL_VERSION
import dev.vilox.mobile.protocol.NativeActRequest
import dev.vilox.mobile.protocol.NativeActResult
import dev.vilox.mobile.protocol.NativeActTiming
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import org.json.JSONObject
import java.security.KeyStore
import java.security.MessageDigest
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate

/** The current execution session owns the single UI slot, including observation reads. */
internal class NativeRuntime(
    ui: UiAutomation,
    private val config: BootstrapConfig,
    private val context: Context,
    userId: Int,
) {
    private val lifecycle = Any()
    private val validator = SchemaValidator(context)
    private val networkCapture = NativeNetworkCapture(context, config)
    private val createExecutor = { session: ExecutionSession ->
        NativeExecutor(ui, session, config.allowedApps, context, userId, config.commandScript)
    }
    @Volatile private var session = ExecutionSession(config.deviceId)
    private var executor = createExecutor(session)

    fun stopLocal(): JSONObject = synchronized(lifecycle) { encoded(session.stop()) }
    fun localSessionState(): String = synchronized(lifecycle) { session.status().state }

    private inline fun <reified T> encoded(value: T): JSONObject = JSONObject(Json.encodeToString(value))

    private fun hello(): JSONObject = JSONObject().put("protocolVersion", PROTOCOL_VERSION)
        .put("deviceId", config.deviceId).put("platform", "android")
        .put("session", encoded(session.status())).put("capabilities", executor.capabilities())

    private fun captureTrust(payload: JSONObject): JSONObject {
        validator.validate("NativeCaptureTrustRequest", payload)
        require(payload.getString("deviceId") == config.deviceId &&
            payload.getString("preparationId") == config.preparationId) { "NETWORK_CAPTURE_TRUST_BINDING_CHANGED" }
        val expected = payload.getString("caSha256")
        val expectedDigest = expected.chunked(2).map { it.toInt(16).toByte() }.toByteArray()
        val certificateFactory = CertificateFactory.getInstance("X.509")
        val rootDER = Base64.decode(payload.getString("caDer"), Base64.DEFAULT)
        val digest = MessageDigest.getInstance("SHA-256")
        require(MessageDigest.isEqual(digest.digest(rootDER), expectedDigest)) {
            "NETWORK_CAPTURE_TRUST_REQUEST_INVALID"
        }
        val leafDER = Base64.decode(payload.getString("leafDer"), Base64.DEFAULT)
        val leaf = certificateFactory.generateCertificate(leafDER.inputStream()) as X509Certificate
        val trustedRoots = KeyStore.getInstance("AndroidCAStore").apply { load(null) }
        // Match the actual trust store certificate bytes to the admitted root.
        // Certificate aliases are provider metadata, not the CA identity.
        val trusted = trustedRoots.aliases().asSequence().any { alias ->
            val installedRoot = trustedRoots.getCertificate(alias) as? X509Certificate ?: return@any false
            if (!MessageDigest.isEqual(digest.digest(installedRoot.encoded), expectedDigest)) return@any false
            runCatching {
                installedRoot.checkValidity()
                leaf.checkValidity()
                leaf.verify(installedRoot.publicKey)
            }.isSuccess
        }
        return JSONObject().put("deviceId", config.deviceId).put("preparationId", config.preparationId)
            .put("caSha256", expected).put("trustVerified", trusted)
            .also { validator.validate("NativeCaptureTrustResult", it) }
    }

    private fun verifySdk(expectedSessionId: String? = null) {
        val (current, native, task) = synchronized(lifecycle) {
            if (expectedSessionId != null) require(expectedSessionId == session.id) { "EXECUTION_SESSION_CHANGED" }
            Triple(session, executor, session.beginQualification())
        }
        try { native.verifySdk() }
        catch (error: Exception) {
            // The HTTP executor may outlive the instrumentation's SDK Binder.
            // Keep its original session/results readable, but forbid admission.
            current.requireRestart()
            android.util.Log.e("ViloxNative", "SDK qualification failed: preparationId=" +
                config.preparationId + " sessionId=" + current.id, error)
            throw NativeQualificationFailure()
        } finally { current.finishRead(task) }
    }

    fun request(path: String, payload: JSONObject, readCurrent: () -> Unit): JSONObject {
        val started = System.nanoTime()
        try {
        when (path) {
            "/v2/network-capture/trust" -> return captureTrust(payload)
            "/v2/hello" -> {
                validator.validate("NativeHelloRequest", payload)
                require(payload.getString("deviceId") == config.deviceId) { "EXECUTION_DEVICE_CHANGED" }
                if (payload.optBoolean("verifySDK")) verifySdk()
                return synchronized(lifecycle) { hello().also { validator.validate("NativeHello", it) } }
            }
            "/v2/session/status", "/v2/session/stop", "/v2/session/open" -> {
                validator.validate("NativeSessionRequest", payload)
                if (path == "/v2/session/open") {
                    synchronized(lifecycle) {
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
                            check(session.status().state == "stopped") { "EXECUTION_SESSION_NOT_STOPPED" }
                            try { executor.close() }
                            catch (error: Exception) { session.requireRestart(); throw error }
                            val replacement = ExecutionSession(config.deviceId)
                            val replacementExecutor = try { createExecutor(replacement) }
                            catch (error: Exception) { session.requireRestart(); throw error }
                            executor = replacementExecutor
                            session = replacement
                            hello()
                        }
                    }
                }
            }
            "/v2/network-capture/routing", "/v2/network-capture/prepare", "/v2/network-capture/consent", "/v2/network-capture/start",
            "/v2/network-capture/status", "/v2/network-capture/stop", "/v2/network-capture/events" -> {
                val requestSchema = when (path.substringAfterLast('/')) {
                    "routing" -> "NativeNetworkCaptureRoutingRequest"
                    "prepare" -> "NativeNetworkCapturePrepareRequest"
                    "status" -> "NativeNetworkCaptureStatusRequest"
                    "stop" -> "NativeNetworkCaptureStopRequest"
                    "events" -> "NativeNetworkCaptureEventsRequest"
                    else -> "NativeNetworkCaptureMutationRequest"
                }
                val method = path.substringAfterLast('/')
                var stage = "request_validation"
                try {
                    validator.validate(requestSchema, payload)
                    stage = "dispatch"
                    val result = networkCapture.request(path, payload, readCurrent)
                    stage = "response_validation"
                    val resultSchema = when (path.substringAfterLast('/')) {
                        "routing" -> "NativeNetworkCaptureRoutingResult"
                        "events" -> "NativeNetworkCaptureEventsResult"
                        else -> "NativeNetworkCaptureResult"
                    }
                    validator.validate(resultSchema, result)
                    return result
                } catch (error: Exception) {
                    android.util.Log.w("ViloxNative", "network_capture_failed method=$method stage=$stage category=${networkCaptureFailureCategory(error)}")
                    throw error
                }
            }
            "/v2/execute" -> {
                validator.validate("NativeCommand", payload)
                validator.validate("input:" + payload.getString("operation"), payload.getJSONObject("params"))
                val timeoutMs = payload.getLong("timeoutMs")
                val startedMs = started / 1_000_000
                val deadlineMs = if (timeoutMs > Long.MAX_VALUE - startedMs) Long.MAX_VALUE else startedMs + timeoutMs
                val (native, admission) = synchronized(lifecycle) {
                    Pair(executor, session.begin(payload.getString("requestId"),
                        payload.getString("sessionId"), payload.getString("sequence"), deadlineMs))
                }
                return when (admission) {
                    is ExecutionSession.Admission.Rejected -> encoded(admission.reply)
                    is ExecutionSession.Admission.Accepted -> encoded(native.execute(payload, admission.task))
                }.also { validator.validate("NativeExecutionReply", it) }
            }
            "/v2/act" -> {
                validator.validate("NativeActRequest", payload)
                val request = Json.decodeFromString<NativeActRequest>(payload.toString())
                val (current, native, admission) = synchronized(lifecycle) {
                    Triple(session, executor, session.beginAction(request.actionId, request.sessionId,
                        request.sequence, canonical(payload)))
                }
                val result = when (admission) {
                    is ExecutionSession.ActionAdmission.Existing -> admission.result ?: throw NativeActionRunning()
                    is ExecutionSession.ActionAdmission.Rejected -> NativeActResult(request.actionId, request.sessionId,
                        "not_applied", admission.code, timing = NativeActTiming(0, 0, 0, 0))
                    is ExecutionSession.ActionAdmission.Accepted -> {
                        val completed = try { native.act(request, admission.task, readCurrent) }
                        catch (error: Exception) {
                            android.util.Log.e("ViloxNative", "Act outcome unavailable actionId=${request.actionId}", error)
                            NativeActResult(request.actionId, request.sessionId, "unknown", "INJECTION_UNCONFIRMED",
                                timing = NativeActTiming(0, 0, 0, 0))
                        }
                        current.finishAction(admission.task, completed)
                        completed
                    }
                }
                return encoded(result).also { validator.validate("NativeActResult", it) }
            }
            "/v2/act/query" -> {
                validator.validate("NativeActQuery", payload)
                val current = synchronized(lifecycle) { session }
                return encoded(current.queryAction(payload.getString("sessionId"), payload.getString("actionId"),
                    payload.optLong("waitMs", 0), readCurrent)).also { validator.validate("NativeActQueryResult", it) }
            }
            "/v2/observe", "/v2/candidate", "/v2/app-context" -> {
                validator.validate(when (path) {
                    "/v2/observe" -> "NativeObservationRequest"
                    "/v2/candidate" -> "NativeCandidateRequest"
                    else -> "NativeSessionRequest"
                }, payload)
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
                    if (path == "/v2/candidate") validator.validate("NativeCandidate", result)
                    if (path == "/v2/app-context") validator.validate("NativeAppContext", result)
                    return result
                } catch (error: NativeReadFailure) { throw error }
                catch (_: ExecutionSession.Stopped) { throw NativeReadFailure("NATIVE_OBSERVATION_SESSION_STOPPING") }
                catch (_: ReadAbandoned) { throw NativeReadFailure("NATIVE_OBSERVATION_TRANSPORT_FAILED") }
                catch (error: StableCapture.Changed) {
                    android.util.Log.w("ViloxNative", "native capture changed: $path ${error.message}")
                    throw NativeReadFailure("NATIVE_OBSERVATION_CAPTURE_CHANGED")
                }
                catch (error: StableCapture.Unavailable) {
                    android.util.Log.w("ViloxNative", "native capture unavailable: $path ${error.cause?.message ?: error.message}")
                    // Budget/SDK unavailability is not proof of a changed
                    // capture and must not trigger changed-capture resampling.
                    throw NativeReadFailure("NATIVE_OBSERVATION_CAPTURE_FAILED")
                }
                catch (error: Exception) {
                    android.util.Log.e("ViloxNative", "native read failed: $path", error)
                    throw NativeReadFailure("NATIVE_OBSERVATION_CAPTURE_FAILED")
                } finally { current.finishRead(task) }
            }
            else -> throw IllegalArgumentException("NATIVE_METHOD_UNSUPPORTED")
        }
        } finally {
            android.util.Log.i("ViloxTiming", "stage=runtime." + path.substringAfterLast('/') +
                " sessionId=" + session.id + " duration_ns=" + (System.nanoTime() - started))
            if (!path.startsWith("/v2/network-capture/") && RuntimeState.runtime === this && (path == "/v2/session/open" || localSessionState() in setOf("stopping", "stopped", "restart_required"))) {
                // Notification delivery cannot change the already-recorded
                // native outcome or prevent its original result being read.
                try { RuntimeService.refreshNotification(context) }
                catch (error: Exception) { android.util.Log.e("ViloxNotification", "Unable to publish current control state", error) }
            }
        }
    }

    private fun canonical(value: Any): String = when (value) {
        is JSONObject -> value.keys().asSequence().toList().sorted().joinToString(",", "{", "}") {
            JSONObject.quote(it) + ":" + canonical(value.get(it))
        }
        is org.json.JSONArray -> (0 until value.length()).joinToString(",", "[", "]") { canonical(value.get(it)) }
        is String -> JSONObject.quote(value)
        is Number -> java.math.BigDecimal(value.toString()).stripTrailingZeros().toPlainString()
        else -> value.toString()
    }

    /** Closing a running SDK call is never presented as completed cleanup. */
    fun close() = synchronized(lifecycle) {
        if (session.stop().state == "stopped") executor.close()
    }
}

internal class NativeReadFailure(val code: String) : IllegalStateException(code)
internal class NativeQualificationFailure : IllegalStateException("NATIVE_SDK_CHANNEL_UNAVAILABLE")
internal class ReadAbandoned : IllegalStateException("NATIVE_READ_ABANDONED")
internal class NativeActionRunning : IllegalStateException("NATIVE_ACTION_RUNNING")
