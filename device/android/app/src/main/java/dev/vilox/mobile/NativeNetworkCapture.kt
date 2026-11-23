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
import java.io.File
import java.io.FileOutputStream
import java.io.RandomAccessFile
import android.util.AtomicFile
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.atomic.AtomicBoolean

/** Capture resources belong to the App process/NetworkSession, never the UI session. */
internal class NativeNetworkCapture(
    private val context: Context,
    config: BootstrapConfig,
    private val controller: VpnCaptureController = VpnCaptureRuntime.controller,
    private val store: CaptureStore = CaptureStore.application(context),
) {
    private val deviceId = config.deviceId
    private val preparationId = config.preparationId
    private val allowedApps = config.allowedApps.toSet()

    fun request(path: String, input: JSONObject, current: () -> Unit = {}): JSONObject {
        if (path.endsWith("/routing")) return routing(input)
        val owner = input.getJSONObject("owner")
        require(owner.getString("deviceId") == deviceId && owner.getString("preparationId") == preparationId) { "NETWORK_CAPTURE_BOOTSTRAP_CHANGED" }
        return when (path.substringAfterLast('/')) {
            "prepare" -> prepare(owner, input)
            "status" -> {
                status(owner, input.optString("requestId").takeIf { input.has("requestId") }, input.optBoolean("waitForSettlement"), current)
            }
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
        selected(owner)?.let { existing ->
            val requestId = input.getString("requestId")
            try {
                existing.admit(requestId, "prepare")
                error("NETWORK_CAPTURE_PLAN_ALREADY_PREPARED")
            } catch (error: Throwable) { failed(existing, requestId, error, stopOnJournalFailure = true) }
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
        plan.validateApps(context)
        plan.network(context, rejectOtherVpn = true)
        val record = store.create(owner, plan)
        val requestId = input.getString("requestId")
        try {
            record.admit(requestId, "prepare")
            controller.prepare(context, plan, VpnCaptureEvents { _, actual -> record.event(actual) })
            record.live = controller
            record.refresh()
            record.completed(requestId)
        } catch (error: Throwable) {
            // Prepare itself cannot establish a TUN or dispatch an Android producer.
            if (record.live == null) record.latest = VpnCaptureReceipt(plan.captureId, plan.generation, plan.networkSessionId, plan.routeId, plan.planHash,
                "failed", plan.apps, plan.underlyingNetworkHandle, true, true, error.toString())
            failed(record, requestId, error, stopOnJournalFailure = true)
        }
        return result(record, input.getString("requestId"))
    }

    private fun mutate(kind: String, owner: JSONObject, input: JSONObject): JSONObject {
        val record = selected(owner) ?: error("NETWORK_CAPTURE_OWNER_UNKNOWN")
        require(input.getString("planHash") == record.plan.planHash) { "NETWORK_CAPTURE_PLAN_CHANGED" }
        val native = record.live ?: error("NETWORK_CAPTURE_PRODUCERS_UNRESOLVED")
        val requestId = input.getString("requestId")
        val budget = if (kind == "stop") {
            val milliseconds = try { java.math.BigDecimal(input.get("timeoutMs").toString()).longValueExact() }
            catch (error: ArithmeticException) { throw IllegalArgumentException("NETWORK_CAPTURE_WAIT_BUDGET_INVALID", error) }
            require(milliseconds >= 0) { "NETWORK_CAPTURE_WAIT_BUDGET_INVALID" }
            require(milliseconds <= Long.MAX_VALUE / 1_000_000) { "NETWORK_CAPTURE_WAIT_DURATION_UNREPRESENTABLE" }
            milliseconds
        } else null
        try {
            record.admit(requestId, kind)
            when (kind) {
                "consent" -> {
                    native.launchConsent(context, record.plan.captureId, record.plan.generation)
                    record.refresh()
                }
                "start" -> { native.start(context, record.plan.captureId, record.plan.generation); record.refresh() }
                "stop" -> { native.stop(record.plan.captureId, record.plan.generation, requireNotNull(budget)); record.refresh() }
            }
            record.completed(requestId)
        } catch (error: Throwable) {
            failed(record, requestId, error, stopOnJournalFailure = kind != "stop")
        }
        return result(record, requestId)
    }

    private fun failed(record: CaptureRecord, requestId: String, error: Throwable, stopOnJournalFailure: Boolean): Nothing {
        if (record.failure == null && record.operation(requestId)?.getString("state") == "running") {
            try { record.failed(requestId, error.toString()) } catch (journal: Throwable) { error.addSuppressed(journal) }
        }
        if (record.failure != null && stopOnJournalFailure) record.retireFailedJournal()
        throw error
    }

    private fun status(owner: JSONObject, requestId: String?, wait: Boolean, current: () -> Unit): JSONObject {
        var stage = "lookup"
        try {
            val record = selected(owner)
            if (record == null) return ownerResult(owner).put("state", "unknown").put("actualApps", JSONArray())
                .put("appScopeApplied", false).put("permission", currentPermission()).put("tunClosed", false).put("producersRetired", false).put("eventHighWatermark", "0")
            if (wait && record.live != null) {
                stage = "operation_wait"
                val operation = record.awaitOperation(requireNotNull(requestId), current)
                val retired = record.latest?.let { it.tunClosed && it.producersRetired } == true
                if (operation?.getString("state") == "completed" && record.failure == null && !retired) {
                    stage = "lifecycle_wait"
                    record.live?.awaitSettlement(record.plan.captureId, record.plan.generation, operation.getString("kind"), current)
                }
            }
            stage = "refresh"
            current()
            record.refresh()
            stage = "result"
            return result(record, requestId)
        } catch (error: Exception) {
            android.util.Log.w("ViloxNative", "network_capture_status_failed stage=$stage category=${networkCaptureFailureCategory(error)}")
            throw error
        }
    }

    private fun result(record: CaptureRecord, requestId: String?): JSONObject = synchronized(record) {
        val receipt = record.latest
        // The controller sets tunClosed=false only after Builder has allowed
        // every validated App and establish() returned a real TUN. An active
        // live controller proves that TUN is still owned; saved or unresolved
        // receipts cannot assert that the OS currently applies the App scope.
        val appScopeApplied = record.live != null && receipt?.state == "active" && !receipt.tunClosed
        val output = ownerResult(record.owner).put("planHash", record.plan.planHash)
            .put("actualApps", JSONArray(record.plan.apps.map { JSONObject().put("appId", it.packageName).put("uid", it.uid) }))
            .put("proxyAddress", record.plan.proxyAddress).put("dnsAddress", record.plan.dnsAddress)
            .put("captureHostAddresses", JSONArray(record.plan.captureHostAddresses))
            .put("underlyingNetworkHandle", record.plan.underlyingNetworkHandle.toString())
            .put("state", receipt?.state ?: "unresolved").put("permission", currentPermission(record.live != null && receipt?.state == "consent_denied"))
            .put("appScopeApplied", appScopeApplied)
            .put("tunClosed", receipt?.tunClosed ?: false).put("producersRetired", receipt?.producersRetired ?: false)
            .put("eventHighWatermark", record.highWatermark().toString())
        val failure = listOfNotNull(receipt?.error, record.failure, requestId?.let(record::operationError), if (receipt == null) "NETWORK_CAPTURE_PREPARATION_UNCONFIRMED" else null).distinct().joinToString("; ")
        if (failure.isNotEmpty()) output.put("error", failure)
        if (requestId != null) record.operation(requestId)?.let { output.put("operation", it) }
        output
    }

    private fun events(owner: JSONObject, input: JSONObject): JSONObject {
        val record = selected(owner) ?: error("NETWORK_CAPTURE_OWNER_UNKNOWN")
        val after = input.getString("after").toLongOrNull()
        require(after != null && after >= 0) { "NETWORK_CAPTURE_CURSOR_INVALID" }
        return record.events(after, input.getInt("limit"))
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

/** App-private append+sync journal with a disk cursor index; no history-sized memory list. */
internal class CaptureRecord(val owner: JSONObject, val plan: VpnCapturePlan, private val directory: File) {
    private class Operation(var value: JSONObject) {
        val settled = CountDownLatch(if (value.getString("state") == "running") 1 else 0)
    }
    private val operations = linkedMapOf<String, Operation>()
    @Volatile var live: VpnCaptureController? = null
    @Volatile var latest: VpnCaptureReceipt? = null
    @Volatile var failure: String? = null
        set(value) = synchronized(this) {
            field = value
            if (value != null) operations.values.forEach { it.settled.countDown() }
        }
    private val operationErrors = mutableMapOf<String, String>()
    private val payload = File(directory, "events.jsonl")
    private val index = File(directory, "events.index")
    private var committed = 0L
    private val failureStopRequested = AtomicBoolean(false)

    init {
        require(directory.mkdirs() || directory.isDirectory) { "NETWORK_CAPTURE_JOURNAL_UNAVAILABLE" }
        committed = if (index.exists()) index.length() / 16 else 0
        if (index.exists() && index.length() % 16 != 0L) failure = "NETWORK_CAPTURE_JOURNAL_PARTIAL_INDEX"
        val ledger = File(directory, "operations.jsonl")
        if (ledger.exists()) RandomAccessFile(ledger, "r").use { input ->
            while (input.filePointer < input.length()) {
                val raw = input.readLine()
                val end = input.filePointer
                input.seek(end - 1)
                val complete = input.readByte().toInt() == 10
                if (!complete) { failure = "NETWORK_CAPTURE_OPERATION_PARTIAL_FRAME"; break }
                val operation = JSONObject(String(raw.toByteArray(Charsets.ISO_8859_1), Charsets.UTF_8))
                val requestId = operation.getString("requestId")
                operations[requestId] = Operation(operation)
                if (operation.has("error")) operationErrors[requestId] = operation.getString("error")
            }
        }
        // A previous process's live resources have no current retirement proof.
        val savedState = AtomicFile(File(directory, "state.json"))
        if (File(directory, "state.json").exists() || File(directory, "state.json.bak").exists()) {
            val value = JSONObject(savedState.openRead().bufferedReader().use { it.readText() })
            val closed = value.getBoolean("tunClosed") && value.getBoolean("producersRetired")
            latest = VpnCaptureReceipt(plan.captureId, plan.generation, plan.networkSessionId, plan.routeId, plan.planHash,
                if (closed) value.getString("state") else "unresolved", plan.apps, plan.underlyingNetworkHandle,
                closed, closed, if (closed) value.optString("error").takeIf { it.isNotEmpty() } else "NETWORK_CAPTURE_PROCESS_LIFETIME_CHANGED")
        }
    }
    private fun append(file: String, value: JSONObject) {
        FileOutputStream(File(directory, file), true).use { output ->
            output.write((value.toString() + "\n").toByteArray(Charsets.UTF_8)); output.fd.sync()
        }
    }
    @Synchronized fun admit(requestId: String, kind: String) {
        check(failure == null) { "NETWORK_CAPTURE_JOURNAL_FAILED: $failure" }
        check(!operations.containsKey(requestId)) { "NETWORK_CAPTURE_REQUEST_ALREADY_ADMITTED" }
        val operation = JSONObject().put("requestId", requestId).put("kind", kind).put("state", "running")
        operations[requestId] = Operation(operation)
        try { append("operations.jsonl", operation) } catch (error: Exception) {
            failure = "NETWORK_CAPTURE_JOURNAL_FAILED: $error"
            throw error
        }
    }
    @Synchronized fun completed(requestId: String) = finish(requestId, "completed", null)
    @Synchronized fun failed(requestId: String, error: String) = finish(requestId, "failed", error)
    private fun finish(requestId: String, state: String, error: String?) {
        check(failure == null) { "NETWORK_CAPTURE_JOURNAL_FAILED: $failure" }
        val admitted = requireNotNull(operations[requestId])
        val operation = JSONObject(admitted.value.toString()).put("state", state)
        val durable = JSONObject(operation.toString())
        if (error != null) durable.put("error", error)
        try { append("operations.jsonl", durable) } catch (failed: Exception) {
            failure = "NETWORK_CAPTURE_JOURNAL_FAILED: $failed"
            throw failed
        }
        admitted.value = operation
        if (error != null) operationErrors[requestId] = error
        admitted.settled.countDown()
    }
    @Synchronized fun operationError(requestId: String): String? = operationErrors[requestId]
    @Synchronized fun operation(requestId: String): JSONObject? = operations[requestId]?.value?.let {
        JSONObject().put("requestId", it.getString("requestId")).put("kind", it.getString("kind")).put("state", it.getString("state"))
    }
    fun awaitOperation(requestId: String, current: () -> Unit): JSONObject? {
        val admitted = synchronized(this) { operations[requestId] } ?: return null
        current()
        // No record lock is held while the original mutation appends and
        // syncs its completion. Interruption abandons only this observation.
        admitted.settled.await()
        current()
        return operation(requestId)
    }
    @Synchronized fun update(receipt: VpnCaptureReceipt) {
        val value = JSONObject().put("state", receipt.state).put("tunClosed", receipt.tunClosed).put("producersRetired", receipt.producersRetired)
        receipt.error?.let { value.put("error", it) }
        val prior = latest
        latest = receipt
        if (prior != receipt) {
            check(event(JSONObject().put("kind", "capture_state").put("facts", value).toString())) { "NETWORK_CAPTURE_JOURNAL_FAILED" }
            try { atomicCaptureJSON(File(directory, "state.json"), value) } catch (error: Exception) {
                failure = "NETWORK_CAPTURE_JOURNAL_FAILED: $error"
                throw error
            }
        }
    }
    // Serialize sampling with publication so an old status cannot overwrite a newer retirement.
    @Synchronized fun refresh() {
        val native = live ?: return
        val actual = try { native.status(plan.captureId, plan.generation) } catch (error: IllegalStateException) {
            if (error.message == "VPN_CAPTURE_OWNER_MISMATCH" && latest?.producersRetired == true && latest?.tunClosed == true) return
            throw error
        }
        if (actual.planHash != plan.planHash) {
            check(latest?.producersRetired == true && latest?.tunClosed == true) { "NETWORK_CAPTURE_OWNER_CHANGED" }
            return
        }
        if (failure != null) { latest = actual; return }
        try { update(actual) } catch (error: Exception) {
            if (failure == null) throw error
            retireFailedJournal()
        }
    }
    fun retireFailedJournal() {
        val native = live ?: return
        if (!failureStopRequested.compareAndSet(false, true)) return
        try { latest = native.stop(plan.captureId, plan.generation, 0) }
        catch (error: Throwable) {
            failure = listOfNotNull(failure, "NETWORK_CAPTURE_RETIREMENT_UNRESOLVED: $error").joinToString("; ")
            latest = latest?.copy(state = "unresolved", producersRetired = false)
        }
    }
    @Synchronized fun event(actual: String): Boolean = try {
        check(failure == null) { "NETWORK_CAPTURE_JOURNAL_FAILED" }
        val next = Math.addExact(committed, 1L)
        val frame = JSONObject().put("sequence", next.toString()).put("eventJson", actual).put("sha256", captureHash(actual))
        val raw = (frame.toString() + "\n").toByteArray(Charsets.UTF_8)
        RandomAccessFile(payload, "rw").use { output ->
            val offset = output.length(); output.seek(offset); output.write(raw); output.fd.sync()
            RandomAccessFile(index, "rw").use { offsets ->
                check(offsets.length() == Math.multiplyExact(committed, 16L)) { "NETWORK_CAPTURE_JOURNAL_INDEX_CHANGED" }
                offsets.seek(offsets.length()); offsets.writeLong(offset); offsets.writeLong(raw.size.toLong()); offsets.fd.sync()
            }
        }
        committed = next
        true
    } catch (error: Exception) { failure = "NETWORK_CAPTURE_JOURNAL_FAILED: $error"; false }
    @Synchronized fun highWatermark(): Long = committed
    @Synchronized fun events(after: Long, limit: Int): JSONObject {
        require(limit in 1..100 && after <= committed) { "NETWORK_CAPTURE_CURSOR_INVALID" }
        val high = committed
        val entries = JSONArray()
        val result = JSONObject().put("protocolVersion", "2.0.0").put("owner", JSONObject(owner.toString()))
            .put("eventHighWatermark", high.toString()).put("events", entries).put("nextAfter", after.toString())
        if (after == high) return result
        RandomAccessFile(index, "r").use { offsets -> RandomAccessFile(payload, "r").use { data ->
            offsets.seek(Math.multiplyExact(after, 16L))
            var sequence = after
            while (sequence < high && entries.length() < limit) {
                val offset = offsets.readLong(); val length = offsets.readLong()
                require(length in 1..(8L * 1024 * 1024)) { "NETWORK_CAPTURE_EVENT_TOO_LARGE" }
                val raw = ByteArray(length.toInt()); data.seek(offset); data.readFully(raw)
                val frame = JSONObject(String(raw, Charsets.UTF_8))
                sequence++
                check(frame.getString("sequence") == sequence.toString() && captureHash(frame.getString("eventJson")) == frame.getString("sha256")) { "NETWORK_CAPTURE_JOURNAL_CORRUPT" }
                entries.put(frame); result.put("nextAfter", sequence.toString())
                // Existing providers/transport.go response budget, including JSON escaping.
                if (result.toString().toByteArray(Charsets.UTF_8).size > 8 * 1024 * 1024) {
                    entries.remove(entries.length() - 1)
                    if (entries.length() == 0) error("NETWORK_CAPTURE_EVENT_TOO_LARGE")
                    result.put("nextAfter", entries.getJSONObject(entries.length() - 1).getString("sequence")); break
                }
            }
        } }
        return result
    }
}

private fun atomicCaptureJSON(file: File, value: JSONObject) {
    val atomic = AtomicFile(file)
    val output = atomic.startWrite()
    try {
        output.write(value.toString().toByteArray(Charsets.UTF_8)); atomic.finishWrite(output)
    }
    catch (error: Exception) { atomic.failWrite(output); throw error }
    val fd = Os.open(requireNotNull(file.parentFile).path, OsConstants.O_RDONLY, 0)
    try { Os.fsync(fd) } finally { Os.close(fd) }
}

internal class CaptureStore(private val directory: File) {
    private val records = linkedMapOf<String, CaptureRecord>()
    private fun key(owner: JSONObject): String = captureHash(canonicalCaptureJSON(JSONObject()
        .put("captureId", owner.getString("captureId")).put("generation", owner.getString("generation"))))
    @Synchronized fun find(owner: JSONObject): CaptureRecord? {
        val key = key(owner)
        records[key]?.let {
            check(canonicalCaptureJSON(it.owner) == canonicalCaptureJSON(owner)) { "NETWORK_CAPTURE_OWNER_CHANGED" }
            return it
        }
        val folder = File(directory, key)
        val file = File(folder, "record.json")
        if (!file.exists() && !File(folder, "record.json.bak").exists()) return null
        val value = JSONObject(AtomicFile(file).openRead().bufferedReader().use { it.readText() })
        check(canonicalCaptureJSON(value.getJSONObject("owner")) == canonicalCaptureJSON(owner)) { "NETWORK_CAPTURE_OWNER_CHANGED" }
        val p = value.getJSONObject("plan")
        val apps = p.getJSONArray("apps").let { values -> List(values.length()) { i -> values.getJSONObject(i).let { AllowedCaptureApp(it.getString("packageName"), it.getInt("uid")) } } }
        val captureHosts = p.optJSONArray("captureHostAddresses")?.let { values -> List(values.length()) { values.getString(it) } } ?: emptyList()
        val plan = VpnCapturePlan(owner.getString("captureId"), owner.getString("generation"), owner.getString("networkSessionId"), owner.getString("routeId"), p.getString("planHash"),
            apps, p.getString("proxyAddress"), p.getString("dnsAddress"), captureHosts, p.getString("underlyingNetworkHandle").toLong())
        return CaptureRecord(JSONObject(owner.toString()), plan, folder).also { records[key] = it }
    }
    @Synchronized fun create(owner: JSONObject, plan: VpnCapturePlan): CaptureRecord {
        val key = key(owner)
        check(find(owner) == null) { "NETWORK_CAPTURE_PLAN_ALREADY_PREPARED" }
        records.values.forEach { it.refresh() }
        val folder = File(directory, key)
        val record = CaptureRecord(JSONObject(owner.toString()), plan.frozen(), folder)
        val persisted = JSONObject().put("owner", JSONObject(owner.toString())).put("plan", JSONObject()
            .put("planHash", plan.planHash).put("apps", JSONArray(plan.apps.map { JSONObject().put("packageName", it.packageName).put("uid", it.uid) }))
            .put("proxyAddress", plan.proxyAddress).put("dnsAddress", plan.dnsAddress).put("captureHostAddresses", JSONArray(plan.captureHostAddresses))
            .put("underlyingNetworkHandle", plan.underlyingNetworkHandle.toString()))
        atomicCaptureJSON(File(folder, "record.json"), persisted)
        records[key] = record
        return record
    }
    companion object {
        private val stores = mutableMapOf<String, CaptureStore>()
        @Synchronized fun application(context: Context): CaptureStore {
            val directory = File(context.applicationContext.filesDir, "network-capture")
            return stores.getOrPut(directory.absolutePath) { CaptureStore(directory) }
        }
    }
}
