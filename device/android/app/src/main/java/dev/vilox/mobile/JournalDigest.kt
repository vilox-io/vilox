package dev.vilox.mobile
import org.json.JSONObject

fun journalChecksum(proof: JSONObject): String {
    val wire=StringBuilder()
    fun field(value:String) { wire.append(value.toByteArray(Charsets.UTF_8).size).append(':').append(value) }
    field("vilox-journal-v1")
    for(key in listOf("journalInstanceId","providerInstance","fenceEpoch","fenceSeq")) field(proof.optString(key))
    for(key in listOf("complete","atomicFence","uniquePath")) field(proof.optBoolean(key).toString())
    val rows=proof.getJSONArray("entries")
    val entries=(0 until rows.length()).map { rows.getJSONObject(it) }.sortedBy { it.getString("inputId") }
    field(entries.size.toString())
    for(entry in entries) {
        for(key in listOf("inputId","payloadHash","epoch","providerInstance","journalInstanceId","seq","outcome","source","terminalBasis")) field(entry.optString(key))
        field(entry.optBoolean("partial").toString());field(entry.optBoolean("activeContact").toString());field(entry.optString("at"))
    }
    return Journal.sha256(wire.toString().toByteArray(Charsets.UTF_8))
}
