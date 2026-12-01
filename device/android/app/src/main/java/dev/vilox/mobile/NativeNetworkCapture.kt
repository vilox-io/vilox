package dev.vilox.mobile

import android.content.Context
import android.system.Os
import android.system.OsConstants
import dev.vilox.mobile.vpn.AllowedCaptureApp
import dev.vilox.mobile.vpn.VpnCaptureController
import dev.vilox.mobile.vpn.VpnCaptureEvents
import dev.vilox.mobile.vpn.VpnCapturePlan
import dev.vilox.mobile.vpn.VpnCaptureReceipt
import dev.vilox.mobile.vpn.VpnCaptureRuntime
import dev.vilox.mobile.vpn.VpnNetworkSnapshot
import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest

/** Capture resources belong to the App process/NetworkSession, never the UI session. */
internal class NativeNetworkCapture(
    private val context: Context,
    config: BootstrapConfig,
    private val controller: VpnCaptureController = VpnCaptureRuntime.controller,
    private val store: CaptureStore = CaptureStore.application(),
) {
    private val deviceId = config.deviceId
    private val preparationId = config.preparationId
    private val allowedApps = config.allowedApps.toSet()

    fun request(path: String, input: JSONObject): JSONObject {
        if (path.endsWith("/routing")) return routing(input)
        val owner = input.getJSONObject("owner")
        require(owner.getString("deviceId") == deviceId && owner.getString("preparationId") == preparationId) { "NETWORK_CAPTURE_BOOTSTRAP_CHANGED" }
        return when (path.substringAfterLast('/')) {
            "prepare" -> prepare(owner, input)
            "status" -> status(owner, input.optString("requestId").takeIf { input.has("requestId") })
            "events" -> events(owner, input)
            "consent", "start", "stop" -> mutate(path.substringAfterLast('/'), owner, input)
            else -> error("NETWORK_CAPTURE_METHOD_UNSUPPORTED")
        }
    }

    private fun routing(input: JSONObject): JSONObject {
        require(input.getString("deviceId") == deviceId && input.getString("preparationId") == preparationId) { "NETWORK_CAPTURE_BOOTSTRAP_CHANGED" }
        val plan = controller.routingPlan()
        val snapshot = if (plan == null) VpnNetworkSnapshot.current(context) else {
            val owner = JSONObject().put("deviceId", deviceId).put("preparationId", preparationId)
                .put("captureId", plan.captureId).put("generation", plan.generation)
                .put("networkSessionId", plan.networkSessionId).put("routeId", plan.routeId)
            val record = selected(owner) ?: error("NETWORK_CAPTURE_OWNER_UNKNOWN")
            check(record.live === controller && record.plan == plan) { "NETWORK_CAPTURE_OWNER_CHANGED" }
            controller.routingSnapshot(context, plan)
        }
        numericEndpoint(snapshot.dnsAddress)
        return JSONObject().put("deviceId", deviceId).put("preparationId", preparationId).put("platform", "android")
            .put("underlyingNetworkHandle", snapshot.underlyingNetworkHandle.toString()).put("dnsAddress", snapshot.dnsAddress)
            .put("permission", currentPermission())
    }

    private fun authorize(appIds: List<String>) {
        require(appIds.isNotEmpty() && appIds.distinct().size == appIds.size && appIds.all { it in allowedApps }) { "NETWORK_CAPTURE_APP_NOT_AUTHORIZED" }
    }

    private fun selected(owner: JSONObject): CaptureRecord? = store.find(owner)?.also { record ->
        authorize(record.plan.apps.map { it.packageName })
    }

    private fun prepare(owner: JSONObject, input: JSONObject): JSONObject {
        require(input.getString("platform") == "android") { "NETWORK_CAPTURE_PLATFORM_MISMATCH" }
        val appIds = input.getJSONArray("appIds").let { values -> List(values.length()) { values.getString(it) } }
        authorize(appIds)
        val requestId = input.getString("requestId")
        selected(owner)?.let { existing ->
            if (existing.requestSeen(requestId)) error("NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED")
            error("NETWORK_CAPTURE_PLAN_ALREADY_PREPARED")
        }
        val proxy = input.getString("proxyAddress").also(::numericEndpoint)
        val dns = input.getString("dnsAddress").also(::numericEndpoint)
        val captureHosts = input.optJSONArray("captureHostAddresses")?.let { values ->
            List(values.length()) { values.getString(it) }
        } ?: emptyList()
        require(captureHosts.distinct().size == captureHosts.size) { "NETWORK_CAPTURE_HOST_ROUTE_DUPLICATE" }
        captureHosts.forEach(::literalHostAddress)
        val handle = input.getString("underlyingNetworkHandle").toLongOrNull()
        require(handle != null && handle > 0) { "NETWORK_CAPTURE_NETWORK_HANDLE_INVALID" }
        val apps = appIds.sorted().map { appId ->
            @Suppress("DEPRECATION")
            AllowedCaptureApp(appId, context.packageManager.getApplicationInfo(appId, 0).uid)
        }
        val nativePlan = JSONObject().put("owner", JSONObject(owner.toString())).put("platform", "android")
            .put("actualApps", JSONArray(apps.map { JSONObject().put("appId", it.packageName).put("uid", it.uid) }))
            .put("proxyAddress", proxy).put("dnsAddress", dns).put("captureHostAddresses", JSONArray(captureHosts))
            .put("underlyingNetworkHandle", handle.toString())
        val plan = VpnCapturePlan(owner.getString("captureId"), owner.getString("generation"), owner.getString("networkSessionId"), owner.getString("routeId"),
            captureHash(canonicalCaptureJSON(nativePlan)), apps, proxy, dns, captureHosts.sorted(), handle)
        val record = store.create(owner, plan)
        try {
            record.admit(requestId, "prepare")
            record.latest = controller.prepare(context, plan, VpnCaptureEvents { _, actual -> record.event(actual) }) {
                store.remove(it)
            }
            record.live = controller
            record.complete(requestId)
        } catch (error: Throwable) {
            store.remove(record)
            throw error
        }
        return result(record, requestId)
    }

    private fun mutate(kind: String, owner: JSONObject, input: JSONObject): JSONObject {
        val record = selected(owner) ?: error("NETWORK_CAPTURE_OWNER_UNKNOWN")
        require(input.getString("planHash") == record.plan.planHash) { "NETWORK_CAPTURE_PLAN_CHANGED" }
        val requestId = input.getString("requestId")
        if (record.requestSeen(requestId)) error("NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED")
        val budget = if (kind == "stop") {
            val milliseconds = try { java.math.BigDecimal(input.get("timeoutMs").toString()).longValueExact() }
            catch (error: ArithmeticException) { throw IllegalArgumentException("NETWORK_CAPTURE_WAIT_BUDGET_INVALID", error) }
            require(milliseconds >= 0) { "NETWORK_CAPTURE_WAIT_BUDGET_INVALID" }
            require(milliseconds <= Long.MAX_VALUE / 1_000_000) { "NETWORK_CAPTURE_WAIT_DURATION_UNREPRESENTABLE" }
            milliseconds
        } else null
        record.admit(requestId, kind)
        try {
            when (kind) {
                "consent" -> {
                    controller.launchConsent(context, record.plan.captureId, record.plan.generation)
                    record.refresh(controller)
                }
                "start" -> {
                    record.latest = controller.start(context, record.plan.captureId, record.plan.generation)
                }
                "stop" -> {
                    record.latest = controller.stop(record.plan.captureId, record.plan.generation, requireNotNull(budget))
                }
            }
            record.complete(requestId)
        } catch (error: Throwable) {
            record.fail(requestId, kind, error.toString())
            throw error
        }
        return result(record, requestId)
    }

    private fun status(owner: JSONObject, requestId: String?): JSONObject {
        val record = selected(owner) ?: return closedOwnerResult(owner)
        record.refresh(controller)
        return result(record, requestId)
    }

    private fun result(record: CaptureRecord, requestId: String?): JSONObject = synchronized(record) {
        val receipt = record.latest
        val appScopeApplied = record.live === controller && receipt?.state == "active" && !receipt.tunClosed
        val output = ownerResult(record.owner).put("planHash", record.plan.planHash)
            .put("actualApps", JSONArray(record.plan.apps.map { JSONObject().put("appId", it.packageName).put("uid", it.uid) }))
            .put("proxyAddress", record.plan.proxyAddress).put("dnsAddress", record.plan.dnsAddress)
            .put("captureHostAddresses", JSONArray(record.plan.captureHostAddresses))
            .put("underlyingNetworkHandle", record.plan.underlyingNetworkHandle.toString())
            .put("state", receipt?.state ?: "closed")
            .put("permission", currentPermission(receipt?.state == "consent_denied"))
            .put("appScopeApplied", appScopeApplied)
            .put("tunClosed", receipt?.tunClosed ?: true)
            .put("producersRetired", receipt?.producersRetired ?: true)
            .put("eventHighWatermark", record.highWatermark().toString())
        val failure = listOfNotNull(receipt?.error, record.failure, requestId?.let(record::operationError)).distinct().joinToString("; ")
        if (failure.isNotEmpty()) output.put("error", failure)
        if (requestId != null) record.operation(requestId)?.let { output.put("operation", it) }
        output
    }

    private fun closedOwnerResult(owner: JSONObject): JSONObject = ownerResult(owner)
        .put("state", "closed").put("actualApps", JSONArray())
        .put("permission", currentPermission()).put("appScopeApplied", false)
        .put("tunClosed", true).put("producersRetired", true).put("eventHighWatermark", "0")

    private fun events(owner: JSONObject, input: JSONObject): JSONObject {
        val after = input.getString("after").toLongOrNull()
        require(after != null && after >= 0) { "NETWORK_CAPTURE_CURSOR_INVALID" }
        val limit = input.getInt("limit")
        val record = selected(owner)
        if (record == null) {
            require(after == 0L && limit in 1..100) { "NETWORK_CAPTURE_CURSOR_INVALID" }
            return JSONObject().put("protocolVersion", "2.0.0").put("owner", JSONObject(owner.toString()))
                .put("eventHighWatermark", "0").put("events", JSONArray()).put("nextAfter", "0")
        }
        return record.events(after, limit)
    }

    private fun ownerResult(owner: JSONObject): JSONObject = JSONObject(owner.toString()).put("protocolVersion", "2.0.0").put("platform", "android")

    private fun currentPermission(denied: Boolean = false): String = when {
        android.net.VpnService.prepare(context) == null -> "granted"
        denied -> "denied"
        else -> "required"
    }

    companion object {
        internal fun literalHostAddress(address: String) {
            require(address.isNotEmpty() && address == address.trim() && !address.startsWith('[') && !address.endsWith(']')) { "NETWORK_CAPTURE_HOST_ADDRESS_INVALID" }
            val family = if (address.contains(':')) OsConstants.AF_INET6 else OsConstants.AF_INET
            require(Os.inet_pton(family, address) != null) { "NETWORK_CAPTURE_LITERAL_HOST_REQUIRED" }
        }

        internal fun numericEndpoint(address: String) {
            val host: String
            val port: String
            if (address.startsWith('[')) {
                val closing = address.indexOf(']')
                require(closing > 1 && address.getOrNull(closing + 1) == ':') { "NETWORK_CAPTURE_ENDPOINT_INVALID" }
                host = address.substring(1, closing)
                port = address.substring(closing + 2)
                require(host.contains(':') && Os.inet_pton(OsConstants.AF_INET6, host) != null) { "NETWORK_CAPTURE_LITERAL_ENDPOINT_REQUIRED" }
            } else {
                val parts = address.split(':')
                require(parts.size == 2) { "NETWORK_CAPTURE_ENDPOINT_INVALID" }
                host = parts[0]; port = parts[1]
                require(Os.inet_pton(OsConstants.AF_INET, host) != null) { "NETWORK_CAPTURE_LITERAL_ENDPOINT_REQUIRED" }
            }
            require(port.isNotEmpty() && port.all { it in '0'..'9' } && port.toIntOrNull() in 1..65535) { "NETWORK_CAPTURE_ENDPOINT_PORT_INVALID" }
        }
    }
}

internal fun networkCaptureFailureCategory(error: Exception): String = when (error) {
    is ReadAbandoned -> "connection_abandoned"
    is InterruptedException -> "interrupted"
    is org.json.JSONException -> "json"
    is SecurityException -> "security"
    is IllegalArgumentException -> "argument"
    is IllegalStateException -> "state"
    else -> "other"
}

internal fun captureHash(text: String): String = MessageDigest.getInstance("SHA-256").digest(text.toByteArray(Charsets.UTF_8)).joinToString("") { "%02x".format(it) }

private fun canonicalCaptureJSON(value: Any): String = when (value) {
    is JSONObject -> value.keys().asSequence().toList().sorted().joinToString(",", "{", "}") { JSONObject.quote(it) + ":" + canonicalCaptureJSON(value.get(it)) }
    is JSONArray -> (0 until value.length()).joinToString(",", "[", "]") { canonicalCaptureJSON(value.get(it)) }
    is String -> JSONObject.quote(value)
    is Number -> java.math.BigDecimal(value.toString()).stripTrailingZeros().toPlainString()
    else -> value.toString()
}

/** One process-local capture. App restart starts from an empty map. */
internal class CaptureRecord(val owner: JSONObject, val plan: VpnCapturePlan) {
    private class Operation(val kind: String) {
        var state = "running"
        var error: String? = null
    }
    private class EventFrame(val sequence: Long, val eventJson: String, val sha256: String)
    private val operations = linkedMapOf<String, Operation>()
    private val eventLog = ArrayList<EventFrame>()
    @Volatile var live: VpnCaptureController? = null
    @Volatile var latest: VpnCaptureReceipt? = null
    @Volatile var failure: String? = null

    @Synchronized fun requestSeen(requestId: String): Boolean = operations.containsKey(requestId)
    @Synchronized fun admit(requestId: String, kind: String) {
        check(!operations.containsKey(requestId)) { "NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED" }
        operations[requestId] = Operation(kind)
    }
    @Synchronized fun complete(requestId: String) {
        requireNotNull(operations[requestId]).state = "completed"
    }
    @Synchronized fun fail(requestId: String, kind: String, error: String) {
        val operation = operations[requestId] ?: Operation(kind).also { operations[requestId] = it }
        operation.state = "failed"
        operation.error = error
    }
    @Synchronized fun operation(requestId: String): JSONObject? = operations[requestId]?.let {
        JSONObject().put("requestId", requestId).put("kind", it.kind).put("state", it.state)
    }
    @Synchronized fun operationError(requestId: String): String? = operations[requestId]?.error
    fun refresh(controller: VpnCaptureController) {
        live = controller
        latest = try { controller.status(plan.captureId, plan.generation) } catch (_: IllegalStateException) { latest }
    }
    @Synchronized fun event(actual: String): Boolean {
        if (failure != null) return false
        if (eventLog.size >= MAX_EVENTS) {
            failure = "NETWORK_CAPTURE_EVENT_BUFFER_FULL"
            return false
        }
        val sequence = eventLog.size + 1L
        eventLog.add(EventFrame(sequence, actual, captureHash(actual)))
        return true
    }
    @Synchronized fun highWatermark(): Long = eventLog.size.toLong()
    @Synchronized fun events(after: Long, limit: Int): JSONObject {
        val high = eventLog.size.toLong()
        require(limit in 1..100 && after <= high) { "NETWORK_CAPTURE_CURSOR_INVALID" }
        val entries = JSONArray()
        val result = JSONObject().put("protocolVersion", "2.0.0").put("owner", JSONObject(owner.toString()))
            .put("eventHighWatermark", high.toString()).put("events", entries).put("nextAfter", after.toString())
        var sequence = after
        while (sequence < high && entries.length() < limit) {
            val frame = eventLog[sequence.toInt()]
            sequence++
            entries.put(JSONObject().put("sequence", frame.sequence.toString())
                .put("eventJson", frame.eventJson).put("sha256", frame.sha256))
            result.put("nextAfter", sequence.toString())
            // Existing providers/transport.go response budget, including JSON escaping.
            if (result.toString().toByteArray(Charsets.UTF_8).size > 8 * 1024 * 1024) {
                entries.remove(entries.length() - 1)
                if (entries.length() == 0) error("NETWORK_CAPTURE_EVENT_TOO_LARGE")
                result.put("nextAfter", entries.getJSONObject(entries.length() - 1).getString("sequence"))
                break
            }
        }
        return result
    }

    private companion object { const val MAX_EVENTS = 20_000 }
}

internal class CaptureStore {
    private val records = linkedMapOf<String, CaptureRecord>()
    private fun key(owner: JSONObject): String = captureHash(canonicalCaptureJSON(JSONObject()
        .put("captureId", owner.getString("captureId")).put("generation", owner.getString("generation"))))
    @Synchronized fun find(owner: JSONObject): CaptureRecord? {
        val key = key(owner)
        return records[key]?.also {
            check(canonicalCaptureJSON(it.owner) == canonicalCaptureJSON(owner)) { "NETWORK_CAPTURE_OWNER_CHANGED" }
        }
    }
    @Synchronized fun create(owner: JSONObject, plan: VpnCapturePlan): CaptureRecord {
        check(find(owner) == null) { "NETWORK_CAPTURE_PLAN_ALREADY_PREPARED" }
        val record = CaptureRecord(JSONObject(owner.toString()), plan.frozen())
        records[key(owner)] = record
        return record
    }
    @Synchronized fun remove(record: CaptureRecord) {
        records.entries.removeIf { it.value === record }
    }
    @Synchronized fun remove(plan: VpnCapturePlan) {
        records.values.removeIf { it.plan.captureId == plan.captureId && it.plan.generation == plan.generation }
    }
    companion object {
        private val application = CaptureStore()
        fun application(): CaptureStore = application
    }
}
