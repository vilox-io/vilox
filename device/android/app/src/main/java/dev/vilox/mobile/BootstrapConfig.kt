package dev.vilox.mobile

import org.json.JSONArray
import org.json.JSONObject

/** Explicit configuration written by the system debug channel, reused by logical sessions. */
internal data class BootstrapConfig(
    val deviceId: String,
    val preparationId: String,
    val allowedApps: List<String>,
    val listenHost: String,
    val port: Int,
    val commandScript: String,
) {
    fun json(): JSONObject = JSONObject().put("deviceId", deviceId).put("preparationId", preparationId)
        .put("allowedApps", JSONArray(allowedApps)).put("listenHost", listenHost)
        .put("port", port).put("commandScript", commandScript)

    companion object {
        fun parse(value: JSONObject): BootstrapConfig {
            val fields = setOf("deviceId", "preparationId", "allowedApps", "listenHost", "port", "commandScript")
            require(value.keys().asSequence().toSet() == fields) { "explicit native configuration required" }
            val device = value.getString("deviceId")
            val preparation = value.getString("preparationId")
            val apps = value.getJSONArray("allowedApps").let { list -> List(list.length()) { list.getString(it) } }
            val host = value.getString("listenHost")
            val port = value.getInt("port")
            val script = value.getString("commandScript")
            require(device.isNotBlank() && Regex("[A-Za-z0-9_-]+").matches(preparation))
            require(apps.isNotEmpty() && apps.distinct().size == apps.size && apps.all {
                it == "android" || Regex("[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z0-9_]+)+").matches(it)
            }) { "explicit native App scope required" }
            require(host == "127.0.0.1" && port == 0)
            require(script == "/data/local/tmp/vilox-app-command-$preparation.sh") { "App script must belong to this preparation" }
            return BootstrapConfig(device, preparation, apps, host, port, script)
        }
    }
}
