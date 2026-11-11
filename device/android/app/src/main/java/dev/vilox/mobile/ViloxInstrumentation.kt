package dev.vilox.mobile

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.Instrumentation
import android.os.Bundle
import java.io.BufferedInputStream
import java.io.File
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.SynchronousQueue
import java.util.concurrent.ThreadPoolExecutor
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import org.json.JSONObject

class ViloxInstrumentation : Instrumentation() {
    private val lifecycle = Any()
    @Volatile private var destroyed = false
    private val connections = ConcurrentHashMap.newKeySet<Socket>()
    private val controls = ThreadPoolExecutor(0, 16, 60, TimeUnit.SECONDS, SynchronousQueue())
    private var userId: Int? = null

    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        userId = requireNotNull(arguments?.getString("androidUserId")?.toIntOrNull()) { "explicit Android user required" }
            .also { require(it >= 0) }
        start()
    }

    override fun onStart() {
        val context = targetContext
        var preparationId = ""
        var native: NativeRuntime? = null
        var service: java.io.Closeable? = null
        var listener: ServerSocket? = null
        synchronized(lifecycle) { if (destroyed) return; RuntimeState.message = "测试程序正在启动" }
        try {
            val config = BootstrapConfig.parse(JSONObject(File(context.filesDir, "bootstrap.json").readText()))
            preparationId = config.preparationId
            RuntimeDiagnostics.record(context, "foreground_service", preparationId)
            service = RuntimeService.start(context)
            if (destroyed) return
            uiAutomation.serviceInfo = uiAutomation.serviceInfo.apply {
                flags = flags or AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            }
            native = NativeRuntime(uiAutomation, config, context, requireNotNull(userId))
            RuntimeDiagnostics.record(context, "listen", preparationId)
            listener = ServerSocket(config.port, 8, InetAddress.getByName(config.listenHost))
            synchronized(lifecycle) {
                if (destroyed) return
                RuntimeState.runtime = native
                RuntimeState.server = listener
                RuntimeState.message = "设备程序已启动，执行详情请在电脑查看"
            }
            RuntimeService.refreshNotification(context)
            RuntimeDiagnostics.record(context, "listening", preparationId, listenPort = listener.localPort)
            while (!listener.isClosed) {
                val connection = listener.accept()
                connections.add(connection)
                try { controls.execute { try { serve(connection, native) } finally { connections.remove(connection) } } }
                catch (_: java.util.concurrent.RejectedExecutionException) { connections.remove(connection); connection.close() }
            }
        } catch (error: Exception) {
            synchronized(lifecycle) {
                if (!destroyed) {
                    RuntimeDiagnostics.failed(context, preparationId, error)
                    RuntimeState.message = "设备程序不可用；请在电脑查看诊断"
                }
            }
        } finally {
            listener?.close()
            synchronized(lifecycle) { RuntimeState.server = null; RuntimeState.runtime = null }
            native?.close()
            service?.close()
        }
    }

    internal fun serve(socket: Socket, runtime: NativeRuntime) = socket.use { connection ->
        val input = BufferedInputStream(connection.inputStream)
        try {
            while (!destroyed) {
                connection.soTimeout = 30000
                val frame = NativeHttp.read(input) ?: return@use
                val payload = JSONObject(frame.body.toString(Charsets.UTF_8))
                val read = frame.path in setOf("/v2/observe", "/v2/candidate", "/v2/app-context")
                val captureWait = frame.path == "/v2/network-capture/status" && payload.optBoolean("waitForSettlement")
                val ownedConnection = read || captureWait || frame.path == "/v2/act"
                val close = frame.close || ownedConnection
                connection.soTimeout = 0
                // A read has one response per socket. Detect peer EOF while the
                // UI read runs; abandonment cannot free its UI slot early.
                val abandoned = AtomicBoolean()
                val cancellation = Any()
                var observationFinished = false
                val observer = Thread.currentThread()
                val watcher = if (ownedConnection) Thread({
                    try {
                        val extra = input.read()
                        // FIN is a legal HTTP half-close unless this caller
                        // explicitly bound its read to the connection lifetime.
                        if (extra >= 0 || frame.connectionBound) synchronized(cancellation) {
                            abandoned.set(true)
                            if (captureWait && !observationFinished) observer.interrupt()
                        }
                    } catch (_: Exception) { synchronized(cancellation) {
                        abandoned.set(true)
                        if (captureWait && !observationFinished) observer.interrupt()
                    } }
                }, "Vilox read cancellation").apply { isDaemon = true; start() } else null
                try {
                    val result = runtime.request(frame.path, payload) { if (abandoned.get()) throw ReadAbandoned() }
                    respond(connection, result, close = close)
                } catch (_: NativeQualificationFailure) {
                    respond(connection, JSONObject().put("code", "NATIVE_SDK_CHANNEL_UNAVAILABLE")
                        .put("method", frame.path.removePrefix("/v2/")), 500, true)
                    return@use
                } catch (error: NativeReadFailure) {
                    val status = when (error.code) {
                        "NATIVE_OBSERVATION_BUSY", "NATIVE_OBSERVATION_SESSION_CHANGED",
                        "NATIVE_OBSERVATION_SESSION_STOPPING", "NATIVE_OBSERVATION_CAPTURE_CHANGED" -> 409
                        "NATIVE_OBSERVATION_REQUEST_INVALID" -> 400
                        else -> 500
                    }
                    respond(connection, JSONObject().put("code", error.code).put("method", frame.path.substringAfterLast('/')), status, true)
                    return@use
                } catch (_: NativeActionRunning) {
                    respond(connection, JSONObject().put("code", "NATIVE_ACTION_RUNNING").put("method", "act"), 409, true)
                    return@use
                } catch (_: Exception) {
                    respond(connection, JSONObject().put("code", "NATIVE_REQUEST_INVALID").put("method", frame.path.substringAfterLast('/')), 400, true)
                    return@use
                } finally {
                    if (watcher != null) {
                        synchronized(cancellation) {
                            observationFinished = true
                            // The watcher interrupts only this status observer,
                            // never the original capture producer or mutation.
                            if (captureWait) Thread.interrupted()
                        }
                        connection.close()
                        watcher.join(1000)
                    }
                }
                if (close) return@use
            }
        } catch (_: Exception) { /* Transport loss never fabricates an SDK completion or replays a request. */ }
    }

    private fun respond(connection: Socket, value: JSONObject, status: Int = 200, close: Boolean) {
        val body = value.toString().toByteArray(Charsets.UTF_8)
        val reason = when (status) { 200 -> "OK"; 409 -> "Conflict"; 500 -> "Internal Server Error"; else -> "Bad Request" }
        connection.outputStream.write("HTTP/1.1 $status $reason\r\nContent-Type: application/json\r\nContent-Length: ${body.size}\r\nConnection: ${if (close) "close" else "keep-alive"}\r\n\r\n".toByteArray(Charsets.US_ASCII))
        connection.outputStream.write(body)
        connection.outputStream.flush()
    }

    override fun onDestroy() {
        synchronized(lifecycle) {
            destroyed = true
            RuntimeState.runtime?.stopLocal()
            RuntimeState.server?.close()
            RuntimeState.message = "设备程序正在停止；执行结果请在电脑查看"
        }
        connections.forEach { it.close() }
        controls.shutdown()
        super.onDestroy()
    }
}
