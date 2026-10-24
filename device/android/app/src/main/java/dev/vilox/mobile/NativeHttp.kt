package dev.vilox.mobile

import java.io.BufferedInputStream
import java.io.ByteArrayOutputStream

internal data class NativeHttpRequest(val path: String, val body: ByteArray, val close: Boolean, val connectionBound: Boolean)

/** One bounded HTTP/1.1 frame. Buffered leftovers belong to the next request. */
internal object NativeHttp {
    fun read(input: BufferedInputStream): NativeHttpRequest? {
        var headerBytes = 0
        fun line(first: Boolean = false): String? {
            val bytes = ByteArrayOutputStream()
            while (true) {
                val next = input.read()
                if (next < 0 && first && bytes.size() == 0) return null
                check(next >= 0) { "incomplete HTTP header" }
                headerBytes++
                require(headerBytes <= 16384) { "HTTP header budget exceeded" }
                if (next == 10) {
                    val value = bytes.toByteArray()
                    require(value.isNotEmpty() && value.last() == 13.toByte()) { "HTTP CRLF required" }
                    return String(value, 0, value.size - 1, Charsets.US_ASCII)
                }
                require(next in 32..126 || next == 13) { "HTTP header encoding" }
                bytes.write(next)
            }
        }
        val first = line(true) ?: return null
        val request = first.split(' ')
        require(request.size == 3 && request[0] == "POST" && request[2] == "HTTP/1.1") { "HTTP method/version" }
        var size: Int? = null
        var close = false
        var readLifetime: String? = null
        while (true) {
            val header = requireNotNull(line())
            if (header.isEmpty()) break
            val parts = header.split(':', limit = 2)
            require(parts.size == 2 && parts[0].isNotEmpty()) { "HTTP header malformed" }
            when (parts[0].lowercase(java.util.Locale.ROOT)) {
                "content-length" -> {
                    require(size == null && Regex("[0-9]+").matches(parts[1].trim())) { "HTTP duplicate/invalid length" }
                    size = parts[1].trim().toInt()
                }
                "transfer-encoding" -> error("HTTP transfer encoding unsupported")
                "connection" -> close = close || parts[1].split(',').any { it.trim().equals("close", true) }
                "x-vilox-read-lifetime" -> {
                    require(readLifetime == null && parts[1].trim() == "connection") { "HTTP read lifetime" }
                    readLifetime = "connection"
                }
            }
        }
        val length = requireNotNull(size) { "HTTP content length required" }
        require(length in 2..(4 shl 20)) { "HTTP body budget exceeded" }
        val body = ByteArray(length)
        var offset = 0
        while (offset < length) {
            val count = input.read(body, offset, length - offset)
            check(count > 0) { "incomplete HTTP body" }
            offset += count
        }
        return NativeHttpRequest(request[1], body, close, readLifetime == "connection")
    }
}
