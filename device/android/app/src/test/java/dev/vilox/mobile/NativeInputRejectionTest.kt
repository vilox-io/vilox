package dev.vilox.mobile

import android.content.ContextWrapper
import android.database.sqlite.SQLiteDatabase
import androidx.test.platform.app.InstrumentationRegistry
import org.json.JSONArray
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.annotation.SQLiteMode
import java.io.File
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.UUID
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/** Production TCP handler, validator and SQLite journal; no device/input execution. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35])
@SQLiteMode(SQLiteMode.Mode.NATIVE)
class NativeInputRejectionTest {
    private lateinit var directory: File
    private lateinit var context: ContextWrapper
    private lateinit var journal: Journal
    private lateinit var instrumentation: ViloxInstrumentation
    private lateinit var executor: NativeExecutor
    private lateinit var validator: SchemaValidator
    private val boot = "68b95eb4-f1ed-4f5a-93ea-bd340e15e0d5"

    @Before fun open() {
        directory = kotlin.io.path.createTempDirectory("vilox-native-refusal-").toFile()
        context = object : ContextWrapper(RuntimeEnvironment.getApplication()) {
            override fun getFilesDir() = directory
        }
        journal = Journal(context, "controller", "device") { boot }
        validator = SchemaValidator(context)
        instrumentation = ViloxInstrumentation()
        executor = NativeExecutor(InstrumentationRegistry.getInstrumentation().uiAutomation,
            journal, listOf("dev.vilox.demo"), context, 0)
    }

    @After fun close() {
        instrumentation.onDestroy()
        database().close()
        directory.deleteRecursively()
    }

    private fun database(): SQLiteDatabase = Journal::class.java.getDeclaredField("db").let {
        it.isAccessible = true; it.get(journal) as SQLiteDatabase
    }

    private fun command() = JSONObject().put("protocolVersion", "1.0.0")
        .put("inputId", UUID.randomUUID().toString()).put("payloadHash", "a".repeat(64))
        .put("controllerBinding", journal.controller).put("providerInstance", journal.providerInstance)
        .put("journalInstanceId", journal.journalInstance).put("epoch", journal.epoch())
        .put("operation", "tap")
        .put("params", JSONObject().put("app", "dev.vilox.demo").put("selector", JSONObject().put("nodeId", "1:0")))
        .put("observation", JSONObject().put("captureSeq", "1").put("epoch", journal.epoch())
            .put("providerInstance", journal.providerInstance).put("appContext", "dev.vilox.demo")
            .put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(100, 200)))
                .put("logicalSize", JSONArray(listOf(100, 200))).put("transform", JSONArray(listOf(1, 0, 0, 1, 0, 0)))
                .put("orientation", "portrait")))

    private fun invalid() = command().also { it.getJSONObject("params").put("unknown", true) }

    private fun request(command: JSONObject, path: String = "/v1/input"): Pair<String, JSONObject?> {
        val method = ViloxInstrumentation::class.java.getDeclaredMethod("serve", Socket::class.java,
            Journal::class.java, NativeExecutor::class.java, SchemaValidator::class.java).apply { isAccessible = true }
        val controls = Executors.newSingleThreadExecutor()
        try {
            ServerSocket(0, 1, InetAddress.getByName("127.0.0.1")).use { listener ->
                val served = controls.submit { listener.accept().use { method.invoke(instrumentation, it, journal, executor, validator) } }
                val wire = Socket("127.0.0.1", listener.localPort).use { client ->
                    client.soTimeout = 10000 // Test deadlock guard, not an action budget.
                    val body = command.toString().toByteArray(Charsets.UTF_8)
                    client.getOutputStream().write("POST $path HTTP/1.1\r\nContent-Length: ${body.size}\r\n\r\n".toByteArray() + body)
                    client.getOutputStream().flush()
                    client.getInputStream().readBytes().toString(Charsets.UTF_8)
                }
                served.get(10, TimeUnit.SECONDS)
                if (wire.isEmpty()) return wire to null
                val parts = wire.split("\r\n\r\n", limit = 2)
                assertEquals(2, parts.size)
                val length = parts[0].lineSequence().first { it.startsWith("Content-Length:") }.substringAfter(':').trim().toInt()
                assertEquals(length, parts[1].toByteArray(Charsets.UTF_8).size)
                return parts[0] to JSONObject(parts[1])
            }
        } finally { controls.shutdownNow() }
    }

    @Test fun newInvalidInputReturnsProofWithoutReceiptOrJournalMutation() {
        val command = invalid()
        val before = journal.proof().toString()
        val (head, rejection) = request(command)
        assertTrue(head.startsWith("HTTP/1.1 400 Bad Request"))
        val value = rejection!!
        validator.validate("NativeInputRejection", value)
        for (key in listOf("inputId", "payloadHash", "epoch", "controllerBinding", "providerInstance", "journalInstanceId", "operation"))
            assertEquals(command.getString(key), value.getString(key))
        assertEquals("NATIVE_INPUT_NOT_ADMITTED", value.getString("code"))
        assertFalse(value.has("source")); assertFalse(value.has("outcome")); assertFalse(value.has("seq"))
        assertEquals(before, journal.proof().toString())
    }

    @Test fun preparationEpochAlignmentIsNotDisplayedAsALocalStop() {
        val previous = RuntimeState.message
        val ready = "设备程序已启动，执行详情请在电脑查看"
        try {
            RuntimeState.message = ready
            for (epoch in listOf(journal.epoch(), "2")) {
                val (head, proof) = request(JSONObject().put("controllerBinding", journal.controller).put("epoch", epoch), "/v1/fence")
                assertTrue(head.startsWith("HTTP/1.1 200 OK"))
                assertEquals(epoch, proof!!.getString("fenceEpoch"))
                assertEquals(ready, RuntimeState.message)
            }
        } finally { RuntimeState.message = previous }
    }

    @Test fun identityMismatchNeverClaimsNoAdmission() {
        for (key in listOf("controllerBinding", "providerInstance", "journalInstanceId", "epoch")) {
            val (head, value) = request(invalid().put(key, "wrong"))
            assertTrue(head.startsWith("HTTP/1.1 400 Bad Request"))
            assertEquals("NATIVE_REQUEST_INVALID", value!!.getString("code"))
            assertEquals(2, value.length())
        }
        assertEquals(0, journal.proof().getJSONArray("entries").length())
    }

    @Test fun previousIdAndUnreadableJournalDoNotCreateARefusalProof() {
        val existing = command()
        val (admitted, execute) = journal.admit(existing, "original-wire")
        assertTrue(execute)
        val prior = invalid().put("inputId", existing.getString("inputId"))
        assertEquals("NATIVE_REQUEST_INVALID", request(prior).second!!.getString("code"))
        assertEquals("in_flight", journal.proof().getJSONArray("entries").getJSONObject(0).getString("outcome"))
        database().execSQL("UPDATE inputs SET body='{' WHERE id=?", arrayOf(admitted.getString("inputId")))
        assertEquals("NATIVE_REQUEST_INVALID", request(invalid()).second!!.getString("code"))
    }

    @Test fun validJsonWithMissingOrConflictingReceiptIdentityIsNotComplete() {
        val original = command()
        val (receipt, admitted) = journal.admit(original, "original-wire")
        assertTrue(admitted)
        val mutations = listOf(JSONObject(), JSONObject(receipt.toString()).apply { remove("journalInstanceId") },
            JSONObject(receipt.toString()).put("journalInstanceId", UUID.randomUUID().toString()),
            JSONObject(receipt.toString()).put("providerInstance", UUID.randomUUID().toString()),
            JSONObject(receipt.toString()).put("inputId", "other-id"),
            JSONObject(receipt.toString()).put("payloadHash", "b".repeat(64)))
        for (body in mutations) {
            database().execSQL("UPDATE inputs SET body=? WHERE id=?", arrayOf(body.toString(), original.getString("inputId")))
            assertEquals(body.toString(), "NATIVE_REQUEST_INVALID", request(invalid()).second!!.getString("code"))
        }
        database().execSQL("UPDATE inputs SET body=? WHERE id=?", arrayOf(receipt.toString(), original.getString("inputId")))
        assertEquals("NATIVE_INPUT_NOT_ADMITTED", request(invalid()).second!!.getString("code"))
    }

    @Test fun historicalIdAcrossBootChangeIsStillNotNew() {
        val existing = command()
        journal.admit(existing, "original-wire")
        database().close()
        journal = Journal(context, "controller", "device") { "6fa86e7e-7264-4c2c-843b-3496c13056c2" }
        executor = NativeExecutor(InstrumentationRegistry.getInstrumentation().uiAutomation,
            journal, listOf("dev.vilox.demo"), context, 0)
        assertEquals(0, journal.proof().getJSONArray("entries").length())
        assertEquals("NATIVE_REQUEST_INVALID", request(invalid().put("inputId", existing.getString("inputId"))).second!!.getString("code"))
        assertEquals("NATIVE_INPUT_NOT_ADMITTED", request(invalid()).second!!.getString("code"))
    }

    @Test fun missingOrCorruptOriginalAdmissionPreventsCompletenessProof() {
        journal.admit(command(), "original-wire")
        database().execSQL("UPDATE events SET body='{}' WHERE kind='admitted'")
        assertEquals("NATIVE_REQUEST_INVALID", request(invalid()).second!!.getString("code"))
        database().execSQL("DELETE FROM events WHERE kind='admitted'")
        assertEquals("NATIVE_REQUEST_INVALID", request(invalid()).second!!.getString("code"))
    }

    @Test fun admissionFailureClosesWithoutNoAdmissionClaim() {
        database().execSQL("DROP TABLE events")
        val (head, value) = request(command())
        assertEquals("", head); assertNull(value)
    }

    @Test fun admittedExecutionFailureRemainsUnknownInTheJournal() {
        database().execSQL("CREATE TRIGGER deny_finish BEFORE UPDATE ON inputs BEGIN SELECT RAISE(FAIL,'test completion write failure'); END")
        val (head, value) = request(command())
        assertTrue(head.startsWith("HTTP/1.1 200 OK"))
        assertEquals("unknown", value!!.getString("outcome"))
        assertEquals("device_journal", value.getString("source"))
        assertEquals("in_flight", journal.proof().getJSONArray("entries").getJSONObject(0).getString("outcome"))
        assertFalse(value.has("code"))
    }

    @Test fun productionConstructorDoesNotFallbackWhenThePlatformBootFileIsMissing() {
        val path = File("/proc/sys/kernel/random/boot_id")
        if (!path.exists()) {
            try { Journal(context, "controller", "device"); fail("missing real boot identity accepted") }
            catch (_: java.io.IOException) { /* The production path remains mandatory. */ }
        } else {
            val production = Journal(context, "controller", "device")
            val field = Journal::class.java.getDeclaredField("db").apply { isAccessible = true }
            val actual = field.get(production) as SQLiteDatabase
            try {
                actual.rawQuery("SELECT value FROM meta WHERE name='boot'", null).use {
                    assertTrue(it.moveToFirst()); assertEquals(path.readText().trim(), it.getString(0))
                }
            } finally { actual.close() }
        }
    }
}
