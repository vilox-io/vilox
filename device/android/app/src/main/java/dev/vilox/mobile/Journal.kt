package dev.vilox.mobile
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.security.MessageDigest
import java.time.Instant
import java.util.UUID

/** All admission and fence transitions share this short lock; never hold it over UiAutomation. */
class Journal internal constructor(context: Context, val controller: String, val deviceId: String, bootIdentity: () -> String) {
    constructor(context: Context, controller: String, deviceId: String) : this(context, controller, deviceId,
        { File("/proc/sys/kernel/random/boot_id").readText().trim() })
    private val gate=Any()
    // Only the current SDK call owns dispatchGate. The database gate stays free
    // while UiAutomation waits for its real synchronous completion.
    private val dispatchGate=Any()
    private val db: SQLiteDatabase=SQLiteDatabase.openOrCreateDatabase(File(context.filesDir,"native-journal.sqlite"),null)
    val providerInstance=UUID.randomUUID().toString()
    val journalInstance: String
    init {
        check(db.enableWriteAheadLogging()) { "WAL unavailable" }; db.execSQL("PRAGMA synchronous=FULL")
        check(db.rawQuery("PRAGMA synchronous",null).use { it.moveToFirst() && it.getInt(0)==2 }) { "FULL synchronization unavailable" }
        db.execSQL("CREATE TABLE IF NOT EXISTS meta(name TEXT PRIMARY KEY,value TEXT NOT NULL)")
        db.execSQL("CREATE TABLE IF NOT EXISTS inputs(id TEXT PRIMARY KEY,hash TEXT NOT NULL,wire TEXT NOT NULL,body TEXT NOT NULL)")
        db.execSQL("CREATE TABLE IF NOT EXISTS events(seq INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT NOT NULL,body TEXT NOT NULL)")
        require(db.rawQuery("PRAGMA integrity_check",null).use{it.moveToFirst()&&it.getString(0)=="ok"}) { "journal integrity unknown" }
        db.execSQL("INSERT OR IGNORE INTO meta VALUES('instance',?)",arrayOf(UUID.randomUUID().toString()))
        db.execSQL("INSERT OR IGNORE INTO meta VALUES('epoch','1')")
        val boot=bootIdentity()
        require(Regex("[0-9a-f-]{36}").matches(boot)) { "boot identity unavailable" }
        val oldBoot=db.rawQuery("SELECT value FROM meta WHERE name='boot'",null).use { if(it.moveToFirst())it.getString(0) else null }
        if(oldBoot!=null&&oldBoot!=boot){db.beginTransaction();try{db.execSQL("UPDATE meta SET value=? WHERE name='instance'",arrayOf(UUID.randomUUID().toString()));db.execSQL("UPDATE meta SET value=? WHERE name='boot'",arrayOf(boot));db.setTransactionSuccessful()}finally{db.endTransaction()}}
        else if(oldBoot==null){db.execSQL("INSERT INTO meta VALUES('boot',?)",arrayOf(boot))}
        journalInstance=meta("instance")
    }
    private fun meta(k:String)=db.rawQuery("SELECT value FROM meta WHERE name=?",arrayOf(k)).use{check(it.moveToFirst());it.getString(0)}
    fun epoch():String=synchronized(gate){meta("epoch")}
    private fun event(kind:String,body:JSONObject):String { db.execSQL("INSERT INTO events(kind,body) VALUES(?,?)",arrayOf(kind,body.toString()));return db.rawQuery("SELECT last_insert_rowid()",null).use{it.moveToFirst();it.getLong(0).toString()} }
    private fun receipt(c:JSONObject,outcome:String,basis:String="")=JSONObject().put("inputId",c.getString("inputId")).put("payloadHash",c.getString("payloadHash")).put("epoch",c.getString("epoch")).put("providerInstance",providerInstance).put("journalInstanceId",journalInstance).put("outcome",outcome).put("source","device_journal").put("at",Instant.now().toString()).apply{if(basis.isNotEmpty())put("terminalBasis",basis)}
    fun admit(c:JSONObject,wire:String):Pair<JSONObject,Boolean> = synchronized(gate) {
        db.rawQuery("SELECT hash,wire,body FROM inputs WHERE id=?",arrayOf(c.getString("inputId"))).use { if(it.moveToFirst()){require(it.getString(0)==c.getString("payloadHash")&&it.getString(1)==wire){"INPUT_ID_CONFLICT"};return@synchronized JSONObject(it.getString(2)) to false} }
        if(c.getString("controllerBinding")!=controller||c.getString("epoch")!=meta("epoch")||c.getString("providerInstance")!=providerInstance||c.getString("journalInstanceId")!=journalInstance)return@synchronized receipt(c,"rejected_before_effect","identity_or_epoch_rejected") to false
        val count=db.rawQuery("SELECT body FROM inputs",null).use{rows->var n=0L;while(rows.moveToNext()){if(JSONObject(rows.getString(0)).optString("journalInstanceId")==journalInstance)n++};n}
        if(count>=10000)return@synchronized receipt(c,"rejected_before_effect","journal_capacity") to false
        val active=db.rawQuery("SELECT body FROM inputs",null).use { rows -> var found=false;while(rows.moveToNext()){val record=JSONObject(rows.getString(0));if(record.optString("journalInstanceId")==journalInstance&&journalLaneBusy(record.optString("providerInstance"),record.getString("outcome"),providerInstance))found=true};found }
        if(active)return@synchronized receipt(c,"rejected_before_effect","native_lane_busy") to false
        val admitted=receipt(c,"in_flight").put("activeContact",false)
        db.beginTransaction();try { val seq=event("admitted",admitted);admitted.put("seq",seq);db.execSQL("INSERT INTO inputs VALUES(?,?,?,?)",arrayOf(c.getString("inputId"),c.getString("payloadHash"),wire,admitted.toString()));db.setTransactionSuccessful() } finally { db.endTransaction() }
        admitted to true
    }
    fun dispatch(input:JSONObject,activeContact:Boolean,events:Int,action:()->Boolean):Boolean=synchronized(dispatchGate) {
        synchronized(gate) {
            if(input.getString("epoch")!=meta("epoch"))throw SequenceFenced()
            progress(input,activeContact,events)
        }
        action()
    }
    private fun transitionRow(input:JSONObject):JSONObject {
        val row=db.rawQuery("SELECT body FROM inputs WHERE id=?",arrayOf(input.getString("inputId"))).use {
            require(it.moveToFirst()) { "input transition conflict" };JSONObject(it.getString(0))
        }
        require(row.getString("providerInstance")==providerInstance && row.getString("journalInstanceId")==journalInstance &&
            row.getString("outcome")=="in_flight" && row.getString("payloadHash")==input.getString("payloadHash") &&
            row.getString("epoch")==input.getString("epoch") && row.getString("providerInstance")==input.getString("providerInstance") &&
            row.getString("journalInstanceId")==input.getString("journalInstanceId")) { "input transition conflict" }
        return row
    }
    fun progress(input:JSONObject,activeContact:Boolean,events:Int) = synchronized(gate) {
        val current=transitionRow(input).put("activeContact",activeContact)
        db.beginTransaction();try{event("progress",JSONObject().put("inputId",input.getString("inputId")).put("events",events).put("activeContact",activeContact));db.execSQL("UPDATE inputs SET body=? WHERE id=?",arrayOf(current.toString(),input.getString("inputId")));db.setTransactionSuccessful()}finally{db.endTransaction()}
    }
    fun finish(input:JSONObject,outcome:String,basis:String,partial:Boolean=false):JSONObject=synchronized(gate) {
        require(outcome=="native_settled_ok"||outcome=="native_settled_error"||outcome=="rejected_before_effect")
        val r=transitionRow(input).put("outcome",outcome).put("terminalBasis",basis).put("activeContact",false).put("partial",partial).put("at",Instant.now().toString())
        db.beginTransaction();try{r.put("seq",event("finished",r));db.execSQL("UPDATE inputs SET body=? WHERE id=?",arrayOf(r.toString(),r.getString("inputId")));db.setTransactionSuccessful()}finally{db.endTransaction()};r
    }
    fun fence(value:String?=null):JSONObject=synchronized(dispatchGate) { synchronized(gate) { val old=meta("epoch").toULong();val next=value?.toULong() ?: (old+1u);require(next>=old && next>0u);db.beginTransaction();try {db.execSQL("UPDATE meta SET value=? WHERE name='epoch'",arrayOf(next.toString()));event("fence",JSONObject().put("epoch",next.toString()));db.setTransactionSuccessful()}finally{db.endTransaction()};proof() } }
    fun proof():JSONObject=synchronized(gate) { val entries=JSONArray();db.rawQuery("SELECT body FROM inputs ORDER BY rowid",null).use{while(it.moveToNext()){val record=JSONObject(it.getString(0));if(record.optString("journalInstanceId")==journalInstance)entries.put(record)}};val seq=db.rawQuery("SELECT COALESCE(MAX(seq),0) FROM events",null).use{it.moveToFirst();it.getLong(0).toString()};JSONObject().put("journalInstanceId",journalInstance).put("providerInstance",providerInstance).put("fenceEpoch",meta("epoch")).put("fenceSeq",seq).put("complete",true).put("atomicFence",true).put("uniquePath",true).put("entries",entries).put("checksum","").also { it.put("checksum",journalChecksum(it)) } }
    /** Read-only validation proof, under the same lock as admission/fencing. */
    fun provesNotAdmitted(command:JSONObject,validate:(String,JSONObject)->Unit):Boolean=synchronized(gate) {
        if(command.opt("controllerBinding")!=controller||command.opt("providerInstance")!=providerInstance||
            command.opt("journalInstanceId")!=journalInstance)return@synchronized false
        check(db.rawQuery("PRAGMA integrity_check",null).use { it.moveToFirst()&&it.getString(0)=="ok"&&!it.moveToNext() }) { "journal integrity unknown" }
        // Only this exceptional path audits raw historical rows before proof()
        // filters by instance. A JSON object alone is not a readable receipt.
        val admissions=mutableMapOf<String,JSONObject>()
        db.rawQuery("SELECT body FROM events WHERE kind='admitted' ORDER BY seq",null).use { rows ->
            while(rows.moveToNext()) {
                val row=JSONObject(rows.getString(0));validate("Receipt",row)
                check(row.getString("source")=="device_journal"&&row.getString("outcome")=="in_flight")
                check(admissions.put(row.getString("inputId"),row)==null) { "duplicate journal admission" }
            }
        }
        val ids=mutableSetOf<String>()
        db.rawQuery("SELECT id,hash,body FROM inputs",null).use { rows ->
            while(rows.moveToNext()) {
                val row=JSONObject(rows.getString(2));validate("Receipt",row)
                val id=rows.getString(0);val admitted=checkNotNull(admissions[id]) { "journal admission missing" }
                check(row.getString("inputId")==id&&row.getString("payloadHash")==rows.getString(1)&&row.getString("source")=="device_journal")
                for(key in listOf("inputId","payloadHash","epoch","providerInstance","journalInstanceId"))
                    check(row.getString(key).isNotEmpty()&&row.getString(key)==admitted.getString(key)) { "journal receipt identity changed" }
                ids.add(id)
            }
        }
        check(ids==admissions.keys) { "journal admission rows incomplete" }
        val complete=proof()
        validate("JournalProof",complete)
        if(!complete.getBoolean("complete")||command.opt("epoch")!=complete.getString("fenceEpoch"))return@synchronized false
        // Check every historical ID, not only rows in the current journal instance.
        !ids.contains(command.getString("inputId"))
    }
    companion object {fun sha256(b:ByteArray)=MessageDigest.getInstance("SHA-256").digest(b).joinToString(""){"%02x".format(it)}}
}
