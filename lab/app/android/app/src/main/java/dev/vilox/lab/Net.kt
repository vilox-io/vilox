package dev.vilox.lab

import android.util.Base64
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import okhttp3.Call
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.InetSocketAddress
import java.net.Proxy
import java.net.Socket
import java.security.MessageDigest
import java.util.UUID
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** Lab network client. Every request carries X-Lab-Client and X-Lab-Run (spec app.requestHeaders). */
object Net {
    private val JSON = "application/json; charset=utf-8".toMediaType()
    private val GRPC = "application/grpc".toMediaType()

    // Android physical devices: the system-wide http_proxy setting does not reach
    // ordinary apps (they read the Wi-Fi access point ProxyInfo instead), so the Lab
    // client must apply the Vilox capture proxy explicitly. The address arrives as the
    // labProxy launch argument, resolved per device by vilox capture (LAN on physical
    // devices, loopback through adb reverse on emulators). Empty means direct.
    private fun captureProxy(): Proxy? {
        val address = LabConfig.proxy.trim()
        if (address.isEmpty()) return null
        val host = address.substringBeforeLast(':')
        val port = address.substringAfterLast(':', "").toIntOrNull()
            ?: throw IOException("LAB_PROXY_MALFORMED: $address")
        return Proxy(Proxy.Type.HTTP, InetSocketAddress(host, port))
    }

    // No transparent retries: backend request counts must match what the UI did.
    private val base: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .proxy(captureProxy())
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

    /** HTTP/2 cleartext with prior knowledge (the Lab backend serves h2c on the same port). */
    private val h2: OkHttpClient by lazy { base.newBuilder().protocols(listOf(Protocol.H2_PRIOR_KNOWLEDGE)).build() }

    private fun url(path: String): String {
        check(LabConfig.server.isNotEmpty()) { "LAB_PREPARATION_REQUIRED: labServer" }
        return LabConfig.server + path
    }

    suspend fun get(path: String, http2: Boolean = false, token: String = ""): Pair<Int, String> = withContext(Dispatchers.IO) {
        val client = if (http2 && LabConfig.server.startsWith("http://")) h2 else base
        val request = Request.Builder().url(url(path))
        if (token.isNotEmpty()) request.header("Authorization", "Bearer $token")
        client.newCall(request.build()).execute().use { it.code to (it.body?.string() ?: "") }
    }

    suspend fun post(path: String, json: String, token: String = ""): Pair<Int, String> = withContext(Dispatchers.IO) {
        val request = Request.Builder().url(url(path)).post(json.toRequestBody(JSON))
        if (token.isNotEmpty()) request.header("Authorization", "Bearer $token")
        base.newCall(request.build()).execute().use { it.code to (it.body?.string() ?: "") }
    }

    enum class BodyFixture(val path: String, val label: String) {
        ASCII("ascii", "Large body"), BINARY("binary", "Binary body");

        fun byteAt(offset: Long): Int = when (this) {
            ASCII -> "0123456789abcdef\n"[(offset % 17).toInt()].code
            BINARY -> (offset and 255).toInt()
        }
    }

    data class BodyFixtureResult(val summary: String, val facts: String)

    /** Ordinary App HTTP, consumed to EOF without retaining the response body. */
    suspend fun bodyFixture(fixture: BodyFixture): BodyFixtureResult = withContext(Dispatchers.IO) {
        val expectedBytes = 3L * 1024 * 1024
        val target = url("/api/body/${fixture.path}")
        base.newCall(Request.Builder().url(target).build()).execute().use { response ->
            val body = response.body ?: throw IOException("missing body")
            val hash = MessageDigest.getInstance("SHA-256")
            var received = 0L
            var firstMismatch: Long? = null
            val buffer = ByteArray(16 * 1024)
            body.byteStream().use { input ->
                while (true) {
                    currentCoroutineContext().ensureActive()
                    val count = input.read(buffer)
                    if (count < 0) break
                    hash.update(buffer, 0, count)
                    for (i in 0 until count) {
                        if (firstMismatch == null && (buffer[i].toInt() and 255) != fixture.byteAt(received + i)) {
                            firstMismatch = received + i
                        }
                    }
                    received += count
                }
            }
            val sha256 = hash.digest().joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') }
            val contentLength = body.contentLength()
            val headerHash = response.header("X-Lab-Body-SHA256")
            val headerPattern = response.header("X-Lab-Body-Pattern")
            val fixtureLength = response.header("X-Lab-Body-Length")?.toLongOrNull()
            val transferEncoding = response.header("Transfer-Encoding")
            val transportMatches = response.protocol == Protocol.HTTP_1_1 && when (fixture) {
                BodyFixture.ASCII -> contentLength == expectedBytes && transferEncoding == null
                BodyFixture.BINARY -> contentLength == -1L && transferEncoding.equals("chunked", ignoreCase = true)
            }
            val complete = response.code == 200 && received == expectedBytes && fixtureLength == expectedBytes && transportMatches &&
                firstMismatch == null && headerPattern == fixture.path && headerHash == sha256
            val facts = JSONObject()
                .put("pattern", fixture.path).put("url", target).put("status", response.code)
                .put("expectedBytes", expectedBytes).put("receivedBytes", received).put("contentLength", contentLength)
                .put("contentLengthHeader", response.header("Content-Length") ?: JSONObject.NULL)
                .put("transferEncoding", transferEncoding ?: JSONObject.NULL).put("protocol", response.protocol.toString())
                .put("fixtureLength", fixtureLength ?: JSONObject.NULL)
                .put("sha256", sha256).put("headerSha256", headerHash).put("headerPattern", headerPattern)
                .put("firstMismatch", firstMismatch ?: JSONObject.NULL).put("eofObserved", true).put("complete", complete)
            BodyFixtureResult(
                if (complete) "${fixture.label}: $received bytes, SHA-256 $sha256" else "${fixture.label}: mismatch",
                facts.toString(),
            )
        }
    }

    enum class TcpProbeScenario(val id: String) {
        EMPTY_EOF("empty_eof"), PARTIAL_HTTP_PREFIX("partial_http_prefix"),
    }

    data class TcpProbeResult(val outcome: String, val facts: String)

    /** App-side progress only: native capture must independently prove what it read. */
    suspend fun tcpProbe(scenario: TcpProbeScenario): TcpProbeResult = withContext(Dispatchers.IO) {
        val endpoint = LabConfig.server.toHttpUrl()
        require(endpoint.scheme == "http") { "TCP_PROBE_HTTP_FIXTURE_REQUIRED" }
        val operationId = UUID.randomUUID().toString()
        val run = LabConfig.run
        val payload = when (scenario) {
            TcpProbeScenario.EMPTY_EOF -> byteArrayOf()
            // The final empty line is deliberately absent. The native HTTP
            // inspector must read the bytes and then encounter the client's FIN.
            TcpProbeScenario.PARTIAL_HTTP_PREFIX -> (
                "GET /api/incomplete-headers HTTP/1.1\r\n" +
                    "Host: ${endpoint.toUri().rawAuthority}\r\n" +
                    "X-Lab-Run: $run\r\n" +
                    "X-Lab-TCP-Operation: $operationId\r\n"
                ).toByteArray(Charsets.US_ASCII)
        }
        val facts = JSONObject().put("scenario", scenario.id).put("operationId", operationId)
            .put("run", run).put("targetHost", endpoint.host).put("targetPort", endpoint.port)
            .put("payloadBytes", payload.size).put("payloadBase64", Base64.encodeToString(payload, Base64.NO_WRAP))
            .put("connected", false).put("writeCalls", 0).put("writeCompleted", false)
            .put("outputShutdownCompleted", false).put("firstPeerRead", JSONObject.NULL)
            .put("closeCompleted", false).put("error", JSONObject.NULL)
        val socket = Socket()
        var stage = "connect"
        var failure: String? = null
        var firstPeerRead: Int? = null
        var closed = false
        try {
            socket.connect(InetSocketAddress(endpoint.host, endpoint.port), 10_000)
            socket.soTimeout = 10_000
            facts.put("connected", true).put("localAddress", socket.localAddress.hostAddress)
                .put("localPort", socket.localPort).put("remoteAddress", socket.inetAddress.hostAddress)
                .put("remotePort", socket.port)
            stage = "write"
            if (payload.isNotEmpty()) {
                facts.put("writeCalls", 1)
                socket.getOutputStream().write(payload)
            }
            facts.put("writeCompleted", true)
            stage = "shutdown_output"
            // Half-close sends FIN in stream order. Waiting for the peer's
            // terminal read avoids treating close() alone as an EOF receipt.
            socket.shutdownOutput()
            facts.put("outputShutdownCompleted", true)
            stage = "read"
            firstPeerRead = socket.getInputStream().read()
            facts.put("firstPeerRead", firstPeerRead)
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (error: Exception) {
            failure = "$stage: ${error.javaClass.simpleName}: ${error.message.orEmpty()}"
        } finally {
            try {
                socket.close()
                closed = true
            } catch (error: Exception) {
                val closeFailure = "close: ${error.javaClass.simpleName}: ${error.message.orEmpty()}"
                failure = listOfNotNull(failure, closeFailure).joinToString("; ")
            }
        }
        facts.put("closeCompleted", closed).put("error", failure ?: JSONObject.NULL)
        val outcome = when {
            failure != null || !closed -> "failed"
            firstPeerRead == -1 -> "peer EOF"
            else -> "peer data"
        }
        TcpProbeResult(outcome, facts.toString())
    }

    /** Unary /vilox.lab.v1.Lab/Echo, hand-framed: EchoRequest{string message = 1}. */
    suspend fun grpcEcho(message: String): EchoReply = withContext(Dispatchers.IO) {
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
            // OkHttp preserves the prior-knowledge mode in cleartext HTTP/2 responses.
            if (res.code != 200 || res.protocol !in setOf(Protocol.HTTP_2, Protocol.H2_PRIOR_KNOWLEDGE)) {
                throw IOException("gRPC requires successful HTTP/2: status=${res.code}, protocol=${res.protocol}")
            }
            val bytes = res.body?.bytes() ?: ByteArray(0)
            val status = res.trailers()["grpc-status"] ?: res.header("grpc-status")
            if (status != "0") throw IOException("grpc-status $status")
            if (bytes.size < 5) throw IOException("empty gRPC reply")
            val size = java.nio.ByteBuffer.wrap(bytes, 1, 4).int
            if (bytes[0].toInt() != 0 || size != bytes.size - 5) throw IOException("invalid gRPC response frame")
            decodeEchoReply(bytes.copyOfRange(5, bytes.size))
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

    /** The continuation owns both the blocking read and its transport cancellation. */
    private suspend fun <T> consumeCall(call: Call, consume: suspend (Response) -> T): T =
        suspendCancellableCoroutine { continuation ->
            val worker = CoroutineScope(continuation.context).launch(Dispatchers.IO) {
                try {
                    val result = call.execute().use { consume(it) }
                    if (continuation.isActive) continuation.resume(result)
                } catch (error: Exception) {
                    if (continuation.isActive) continuation.resumeWithException(error)
                }
            }
            continuation.invokeOnCancellation { call.cancel(); worker.cancel() }
        }

    data class SseResult(val doneObserved: Boolean, val eofObserved: Boolean)

    /** Streams an SSE response; onTick runs on the main thread for every `event: tick`. */
    suspend fun sse(path: String, onTick: (String) -> Unit): SseResult =
        consumeCall(base.newCall(Request.Builder().url(url(path)).build())) { res ->
            if (!res.isSuccessful) throw IOException("HTTP ${res.code}")
            val source = res.body?.source() ?: throw IOException("empty body")
            var event = "message"
            var done = false
            while (true) {
                currentCoroutineContext().ensureActive()
                val line = source.readUtf8Line() ?: break
                when {
                    line.startsWith("event: ") -> event = line.removePrefix("event: ")
                    line.startsWith("data: ") && event == "tick" -> {
                        val data = line.removePrefix("data: ")
                        withContext(Dispatchers.Main) { onTick(data) }
                    }
                    line == "data: done" && event == "done" -> done = true
                    line.isEmpty() -> event = "message"
                }
            }
            SseResult(done, true)
        }

    private fun ByteArrayOutputStream.writeVarint(value: Int) {
        var v = value
        while (v >= 0x80) { write((v and 0x7F) or 0x80); v = v ushr 7 }
        write(v)
    }

    // Mirrors proto/lab.proto. Nullable fields carry wire presence, including empty strings.
    data class EchoPatchChild(val label: String? = null, val retained: String = "", val stable: String = "")
    sealed interface EchoSelection {
        data class Selected(val value: EchoPatchChild) : EchoSelection
        data class Alternate(val value: String) : EchoSelection
    }
    data class EchoReply(
        val message: String = "",
        val count: Long = 0,
        val explicitEmpty: String? = null,
        val selection: EchoSelection? = null,
        val child: EchoPatchChild? = null,
    )

    private fun decodeEchoReply(bytes: ByteArray): EchoReply {
        val reader = ProtoReader(bytes)
        var reply = EchoReply()
        while (reader.hasNext()) {
            val tag = reader.tag()
            reply = when (tag.field) {
                1 -> reply.copy(message = reader.string(tag))
                2 -> reply.copy(count = reader.int64(tag))
                3 -> reply.copy(explicitEmpty = reader.string(tag))
                4 -> {
                    // Repeated singular message occurrences merge; changing oneof member replaces it.
                    val previous = (reply.selection as? EchoSelection.Selected)?.value ?: EchoPatchChild()
                    reply.copy(selection = EchoSelection.Selected(decodeChild(reader.message(tag), previous)))
                }
                5 -> reply.copy(selection = EchoSelection.Alternate(reader.string(tag)))
                6 -> reply.copy(child = decodeChild(reader.message(tag), reply.child ?: EchoPatchChild()))
                else -> { reader.skip(tag); reply }
            }
        }
        return reply
    }

    private fun decodeChild(bytes: ByteArray, previous: EchoPatchChild): EchoPatchChild {
        val reader = ProtoReader(bytes)
        var child = previous
        while (reader.hasNext()) {
            val tag = reader.tag()
            child = when (tag.field) {
                1 -> child.copy(label = reader.string(tag))
                2 -> child.copy(retained = reader.string(tag))
                3 -> child.copy(stable = reader.string(tag))
                else -> { reader.skip(tag); child }
            }
        }
        return child
    }

    private class ProtoReader(private val bytes: ByteArray) {
        data class Tag(val field: Int, val wire: Int)
        private var offset = 0
        fun hasNext(): Boolean = offset < bytes.size
        fun tag(): Tag {
            val value = varint()
            val field = value ushr 3
            if (field == 0L || field > 0x1FFFFFFF) throw IOException("invalid protobuf field tag")
            return Tag(field.toInt(), (value and 7).toInt())
        }
        fun int64(tag: Tag): Long { requireWire(tag, 0); return varint() }
        fun string(tag: Tag): String = message(tag).decodeToString(throwOnInvalidSequence = true)
        fun message(tag: Tag): ByteArray {
            requireWire(tag, 2)
            val size = varint()
            if (size < 0 || size > (bytes.size - offset).toLong()) throw IOException("truncated protobuf field ${tag.field}")
            val end = offset + size.toInt()
            return bytes.copyOfRange(offset, end).also { offset = end }
        }
        fun skip(tag: Tag) {
            when (tag.wire) {
                0 -> varint()
                1 -> advance(8)
                2 -> message(tag)
                5 -> advance(4)
                else -> throw IOException("unsupported protobuf wire type ${tag.wire}")
            }
        }
        private fun requireWire(tag: Tag, wire: Int) {
            if (tag.wire != wire) throw IOException("invalid wire type for protobuf field ${tag.field}")
        }
        private fun advance(size: Int) {
            if (size > bytes.size - offset) throw IOException("truncated protobuf fixed field")
            offset += size
        }
        private fun varint(): Long {
            var value = 0L
            for (index in 0..9) {
                if (!hasNext()) throw IOException("truncated protobuf varint")
                val byte = bytes[offset++].toInt() and 0xFF
                if (index == 9 && byte > 1) throw IOException("protobuf varint overflow")
                value = value or ((byte and 0x7F).toLong() shl (index * 7))
                if (byte < 0x80) return value
            }
            throw IOException("protobuf varint overflow")
        }
    }
}
