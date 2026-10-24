package dev.vilox.mobile

import android.net.Uri
import java.io.File
import org.json.JSONArray
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35])
class BootstrapConfigTest {
    private lateinit var provider: BootstrapProvider
    private lateinit var file: File
    private fun config() = JSONObject().put("deviceId", "device").put("preparationId", "prepare_test")
        .put("allowedApps", JSONArray(listOf("dev.vilox.demo"))).put("listenHost", "127.0.0.1")
        .put("port", 37191).put("commandScript", "/data/local/tmp/vilox-app-command-prepare_test.sh")
    @Before fun open() {
        provider = Robolectric.buildContentProvider(BootstrapProvider::class.java).create().get()
        file = File(RuntimeEnvironment.getApplication().filesDir, "bootstrap.json")
    }
    @After fun close() { file.delete(); provider.shutdown() }

    @Test fun explicitScriptAndAppScopeAreRequiredWithoutOldIdentityFallbacks() {
        assertEquals(config().toString(), BootstrapConfig.parse(config()).json().toString())
        val invalid = listOf(config().put("commandScript", "/tmp/unowned.sh"), config().put("controllerBinding", "old"),
            config().put("allowedApps", JSONArray()), config().put("listenHost", "0.0.0.0"), config().apply { remove("preparationId") })
        for (value in invalid) assertThrows(IllegalArgumentException::class.java) { BootstrapConfig.parse(value) }
    }

    @Test fun configurationReadsActualPublishedFieldsAndHasNoCommitHashEndpoint() {
        file.writeText(config().toString())
        provider.query(Uri.parse("content://dev.vilox.mobile.bootstrap/configuration"), null, null, null, null).use { cursor ->
            assertTrue(cursor.moveToFirst())
            for (field in listOf("deviceId", "preparationId", "allowedApps", "listenHost", "port", "commandScript"))
                assertEquals(config().get(field).toString(), cursor.getString(cursor.getColumnIndexOrThrow(field)))
            assertEquals(-1, cursor.getColumnIndex("hash"))
        }
        assertThrows(IllegalArgumentException::class.java) {
            provider.query(Uri.parse("content://dev.vilox.mobile.bootstrap/commit"), null, null, null, null)
        }
    }
}
