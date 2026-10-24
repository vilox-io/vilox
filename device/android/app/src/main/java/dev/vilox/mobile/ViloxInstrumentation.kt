package dev.vilox.mobile
import android.app.Instrumentation
import android.app.UiAutomation
import android.content.Context
import android.content.Intent
import android.os.Bundle
import org.json.JSONObject
import java.io.BufferedInputStream
import java.io.File
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.Executors

class ViloxInstrumentation:Instrumentation() {
    private val lifecycle=Any()
    @Volatile private var destroyed=false
    private val controls=java.util.concurrent.ThreadPoolExecutor(0,16,60,java.util.concurrent.TimeUnit.SECONDS,java.util.concurrent.SynchronousQueue())
    private val readSlots=java.util.concurrent.Semaphore(2)
    private val nativeLane=Executors.newSingleThreadExecutor()
    private var userId:Int?=null
    override fun onCreate(arguments:Bundle?){
        super.onCreate(arguments)
        userId=requireNotNull(arguments?.getString("androidUserId")?.toIntOrNull()){ "explicit Android user required" }.also{require(it>=0)}
        start()
    }
    override fun onStart(){
        val ctx=targetContext
        var bootstrapHash=""
        var runtime:java.io.Closeable?=null
        synchronized(lifecycle){if(destroyed)return;RuntimeState.message="测试程序正在启动"}
        try {
            val raw=File(ctx.filesDir,"bootstrap.json").readBytes();bootstrapHash=Journal.sha256(raw)
            RuntimeDiagnostics.record(ctx,"journal_open",bootstrapHash)
            val config=JSONObject(raw.toString(Charsets.UTF_8))
            RuntimeDiagnostics.record(ctx,"foreground_service",bootstrapHash)
            runtime=RuntimeService.start(ctx)
            if(destroyed)return
            val journal=Journal(ctx,config.getString("controllerBinding"),config.getString("deviceId"))
            RuntimeDiagnostics.record(ctx,"executor_ready",bootstrapHash)
            uiAutomation.serviceInfo = uiAutomation.serviceInfo.apply { flags = flags or android.accessibilityservice.AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS }
            val executor=NativeExecutor(uiAutomation,journal,List(config.getJSONArray("allowedApps").length()){config.getJSONArray("allowedApps").getString(it)},ctx,requireNotNull(userId));val validator=SchemaValidator(ctx)
            require(config.getString("listenHost")=="127.0.0.1")
            RuntimeDiagnostics.record(ctx,"listen",bootstrapHash)
            val listener=ServerSocket(config.getInt("port"),8,java.net.InetAddress.getByName("127.0.0.1"))
            RuntimeDiagnostics.record(ctx,"listening",bootstrapHash)
            synchronized(lifecycle){if(destroyed){listener.close();return};RuntimeState.journal=journal;RuntimeState.server=listener;RuntimeState.message="设备程序已启动，执行详情请在电脑查看"}
            while(!listener.isClosed){val socket=listener.accept() as Socket;try{controls.execute{serve(socket,journal,executor,validator)}}catch(_:java.util.concurrent.RejectedExecutionException){socket.close()}}
        }catch(error:Exception){synchronized(lifecycle){if(!destroyed){RuntimeDiagnostics.failed(ctx,bootstrapHash,error);RuntimeState.message="设备程序不可用；请在电脑查看诊断"}}}
        finally{
            synchronized(lifecycle){RuntimeState.server?.close();RuntimeState.server=null;RuntimeState.journal=null}
            runtime?.close()
        }
    }
    private fun serve(socket:Socket,journal:Journal,executor:NativeExecutor,validator:SchemaValidator){socket.use{connection->
        try{connection.soTimeout=10000;val input=BufferedInputStream(connection.inputStream)
            fun line():String{val out=StringBuilder();while(true){val c=input.read();check(c>=0);if(c==10)break;if(c!=13)out.append(c.toChar());require(out.length<=8192)};return out.toString()}
            val request=line().split(' ');require(request.size==3&&request[0]=="POST");var size=0;var chunked=false;while(true){val header=line();if(header.isEmpty())break;val parts=header.split(':',limit=2);require(parts.size==2);if(parts[0].equals("Content-Length",true))size=parts[1].trim().toInt();if(parts[0].equals("Transfer-Encoding",true))chunked=true};require(!chunked&&size in 2..(4 shl 20));val bytes=ByteArray(size);var received=0;while(received<size){val n=input.read(bytes,received,size-received);check(n>0);received+=n};val payload=JSONObject(bytes.toString(Charsets.UTF_8));connection.soTimeout=0
            val result=when(request[1]){
                "/v1/hello"->{require(payload.getString("deviceId")==journal.deviceId);JSONObject().put("protocolVersion","1.0.0").put("schemaHash",NativeIdentity.schemaHash).put("sourceHash",NativeIdentity.sourceHash).put("device",JSONObject().put("deviceId",journal.deviceId).put("platformIdentityRef","bootstrap-bound").put("platform","android").put("kind","unknown").put("model",android.os.Build.MODEL).put("osVersion",android.os.Build.VERSION.RELEASE).put("controllerBinding",journal.controller).put("providerInstance",journal.providerInstance).put("journalInstanceId",journal.journalInstance).put("epoch",journal.epoch()).put("fenced",false).put("readiness",JSONObject()).put("capabilities",executor.capabilities()))}
                "/v1/app-context"->{
                    validator.validate("NativeAppContextParams",payload)
                    require(payload.getString("controllerBinding")==journal.controller)
                    executor.appContext(payload.getString("epoch")).also{validator.validate("NativeAppContext",it)}
                }
                "/v1/observe", "/v1/candidate"->{
                    require(payload.getString("controllerBinding")==journal.controller)
                    val method=if(request[1]=="/v1/candidate")"candidate" else "observe"
                    if(!readSlots.tryAcquire()){
                        respond(connection,JSONObject().put("code","NATIVE_OBSERVATION_BUSY").put("method",method),500)
                        return@use
                    }
                    try {
                        if(payload.getString("epoch")!=journal.epoch())error("epoch changed")
                        if(method=="candidate")executor.candidate().also{validator.validate("NativeCandidate",it)} else executor.observe()
                    } catch(error:Exception) {
                        val code=if(error is StableCapture.Changed)"NATIVE_OBSERVATION_CAPTURE_CHANGED" else "NATIVE_OBSERVATION_CAPTURE_FAILED"
                        if(error !is StableCapture.Changed)android.util.Log.e("ViloxNative","$method capture failed",error)
                        respond(connection,JSONObject().put("code",code).put("method",method),500)
                        return@use
                    } finally { readSlots.release() }
                }
                "/v1/input"->{
                    try {
                        validator.validate("NativeCommand",payload)
                        validator.validate("input:"+payload.getString("operation"),payload.getJSONObject("params"))
                    } catch(_:Exception) {
                        // Admission/dispatch are deliberately outside this catch.
                        val refusal=inputRejection(payload,journal,validator)
                        respond(connection,refusal?:JSONObject().put("code","NATIVE_REQUEST_INVALID").put("method","input"),400)
                        return@use
                    }
                    val (receipt,execute)=journal.admit(payload,Journal.sha256(bytes))
                    if(!execute)receipt else nativeLane.submit<JSONObject>{try{executor.execute(payload,receipt)}catch(_:Exception){JSONObject(receipt.toString()).put("outcome","unknown")}}.get()
                }
                "/v1/fence"->{require(payload.getString("controllerBinding")==journal.controller);journal.fence(payload.getString("epoch"))}
                "/v1/journal"->{require(payload.getString("controllerBinding")==journal.controller);journal.proof()}
                else->error("unknown native method")}
            respond(connection,result)
        }catch(_:Exception){/* A socket error never marks an admitted native operation finished. */}
    }}
    private fun inputRejection(command:JSONObject,journal:Journal,validator:SchemaValidator):JSONObject? {
        val id=command.opt("inputId") as? String?:return null
        val hash=command.opt("payloadHash") as? String?:return null
        val operation=command.opt("operation") as? String?:return null
        if(command.opt("protocolVersion")!="1.0.0"||id.isEmpty()||id.codePointCount(0,id.length)>200||
            !Regex("[0-9a-f]{64}").matches(hash)||operation.isEmpty())return null
        return try {
            if(!journal.provesNotAdmitted(command,validator::validate))return null
            JSONObject().put("code","NATIVE_INPUT_NOT_ADMITTED").put("method","input").put("inputId",id)
                .put("payloadHash",hash).put("operation",operation).put("controllerBinding",journal.controller)
                .put("epoch",command.getString("epoch")).put("providerInstance",journal.providerInstance)
                .put("journalInstanceId",journal.journalInstance).also { validator.validate("NativeInputRejection",it) }
        } catch(_:Exception) { null }
    }
    private fun respond(connection:Socket,value:JSONObject,status:Int=200) {
        val body=value.toString().toByteArray(Charsets.UTF_8)
        val reason=if(status==200)"OK" else "Bad Request"
        connection.outputStream.write("HTTP/1.1 $status $reason\r\nContent-Type: application/json\r\nContent-Length: ${body.size}\r\nConnection: close\r\n\r\n".toByteArray(Charsets.UTF_8))
        connection.outputStream.write(body);connection.outputStream.flush()
    }
    override fun onDestroy(){synchronized(lifecycle){destroyed=true;RuntimeState.server?.close();RuntimeState.server=null;RuntimeState.journal=null;RuntimeState.message="设备程序已停止；操作结果请在电脑核对"};controls.shutdownNow();nativeLane.shutdown();super.onDestroy()}
}
