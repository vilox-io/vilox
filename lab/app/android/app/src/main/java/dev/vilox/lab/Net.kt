package dev.vilox.lab

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import java.io.ByteArrayOutputStream
import java.io.IOException
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** Lab network client. Every request carries X-Lab-Client and X-Lab-Run (spec app.requestHeaders). */
object Net {
    private val JSON = "application/json; charset=utf-8".toMediaType()
    private val GRPC = "application/grpc".toMediaType()

    // No transparent retries: backend request counts must match what the UI did.
    private val base: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .retryOnConnectionFailure(false)
            .addInterceptor { chain ->
                chain.proceed(
                    chain.request().newBuilder()
                        .header("X-Lab-Client", "android")
                        .header("X-Lab-Run", LabConfig.run)
                        .header("X-Lab-Server-Instance", LabConfig.serverInstance)
                        .build()
                )
            }
            .build()
    }

    /** HTTP/2 cleartext with prior knowledge (lab/server serves h2c on the same port). */
    private val h2: OkHttpClient by lazy { base.newBuilder().protocols(listOf(Protocol.H2_PRIOR_KNOWLEDGE)).build() }

    private fun url(path: String): String {
        check(LabConfig.server.isNotEmpty()) { "LAB_PREPARATION_REQUIRED: labServer" }
        return LabConfig.server + path
    }

    suspend fun get(path: String, http2: Boolean = false): Pair<Int, String> = withContext(Dispatchers.IO) {
        val client = if (http2 && LabConfig.server.startsWith("http://")) h2 else base
        client.newCall(Request.Builder().url(url(path)).build()).execute().use { it.code to (it.body?.string() ?: "") }
    }

    suspend fun post(path: String, json: String): Pair<Int, String> = withContext(Dispatchers.IO) {
        val request = Request.Builder().url(url(path)).post(json.toRequestBody(JSON)).build()
        base.newCall(request).execute().use { it.code to (it.body?.string() ?: "") }
    }

    /** Unary /vilox.lab.v1.Lab/Echo, hand-framed: EchoRequest{string message = 1}. */
    suspend fun grpcEcho(message: String): String = withContext(Dispatchers.IO) {
        val text = message.toByteArray()
        val msg = ByteArrayOutputStream().apply { write(0x0A); writeVarint(text.size); write(text) }.toByteArray()
        val frame = ByteArray(5 + msg.size)
        frame[1] = (msg.size ushr 24).toByte(); frame[2] = (msg.size ushr 16).toByte()
        frame[3] = (msg.size ushr 8).toByte(); frame[4] = msg.size.toByte()
        msg.copyInto(frame, 5)
        val request = Request.Builder().url(url("/vilox.lab.v1.Lab/Echo"))
            .header("TE", "trailers")
            .post(frame.toRequestBody(GRPC))
            .build()
        (if (LabConfig.server.startsWith("http://")) h2 else base).newCall(request).execute().use { res ->
            if (res.code != 200 || res.protocol != Protocol.HTTP_2) throw IOException("gRPC requires successful HTTP/2")
            val bytes = res.body?.bytes() ?: ByteArray(0)
            val status = res.trailers()["grpc-status"] ?: res.header("grpc-status")
            if (status != "0") throw IOException("grpc-status $status")
            if (bytes.size < 5) throw IOException("empty gRPC reply")
            val size = java.nio.ByteBuffer.wrap(bytes, 1, 4).int
            if (bytes[0].toInt() != 0 || size != bytes.size - 5) throw IOException("invalid gRPC response frame")
            decodeStringField1(bytes.copyOfRange(5, bytes.size))
        }
    }

    /** Connects to /api/ws, sends one text message and returns the first reply. */
    suspend fun wsEcho(text: String): String = suspendCancellableCoroutine { cont ->
        val socket = base.newWebSocket(Request.Builder().url(url("/api/ws")).build(), object : WebSocketListener() {
            override fun onOpen(webSocket: WebSocket, response: Response) { webSocket.send(text) }
            override fun onMessage(webSocket: WebSocket, text: String) {
                if (cont.isActive) cont.resume(text)
                webSocket.close(1000, null)
            }
            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                if (cont.isActive) cont.resumeWithException(t)
            }
        })
        cont.invokeOnCancellation { socket.cancel() }
    }

    /** Streams an SSE response; onTick runs on the main thread for every `event: tick`. */
    suspend fun sse(path: String, onTick: (String) -> Unit) = withContext(Dispatchers.IO) {
        base.newCall(Request.Builder().url(url(path)).build()).execute().use { res ->
            if (!res.isSuccessful) throw IOException("HTTP ${res.code}")
            val source = res.body?.source() ?: throw IOException("empty body")
            var event = "message"
            while (true) {
                val line = source.readUtf8Line() ?: break
                when {
                    line.startsWith("event: ") -> event = line.removePrefix("event: ")
                    line.startsWith("data: ") && event == "tick" -> {
                        val data = line.removePrefix("data: ")
                        withContext(Dispatchers.Main) { onTick(data) }
                    }
                    line.isEmpty() -> event = "message"
                }
            }
        }
    }

    private fun ByteArrayOutputStream.writeVarint(value: Int) {
        var v = value
        while (v >= 0x80) { write((v and 0x7F) or 0x80); v = v ushr 7 }
        write(v)
    }

    private fun decodeStringField1(b: ByteArray): String {
        var i = 0
        var out = ""
        fun varint(): Long {
            var shift = 0; var result = 0L
            while (true) {
                if (i >= b.size) throw IOException("truncated varint")
                val c = b[i++].toInt() and 0xFF
                result = result or ((c and 0x7F).toLong() shl shift)
                if (c < 0x80) return result
                shift += 7
            }
        }
        while (i < b.size) {
            val tag = varint()
            when ((tag and 7).toInt()) {
                0 -> varint()
                1 -> i += 8
                5 -> i += 4
                2 -> {
                    val len = varint().toInt()
                    if (i + len > b.size) throw IOException("truncated field")
                    if (tag ushr 3 == 1L) out = String(b, i, len)
                    i += len
                }
                else -> throw IOException("unsupported wire type")
            }
        }
        return out
    }
}
