package dev.vilox.mobile
import android.app.Instrumentation
import android.app.UiAutomation
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.util.Base64
import org.json.JSONObject
import java.io.BufferedInputStream
import java.io.File
import java.security.KeyStore
import java.util.concurrent.Executors
import javax.net.ssl.KeyManagerFactory
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket
import javax.net.ssl.TrustManagerFactory

object RuntimeState {
    @Volatile var journal:Journal?=null
    @Volatile var message="测试程序未启动"
    @Volatile var deviceId=""
    @Volatile var server:SSLServerSocket?=null
    fun stopLocal():Boolean {return try{val active=journal ?: run{message="设备程序未启动；停止须由电脑处理";return false};active.fence();message="停止中，等待原生操作确认；新输入已拦截";true}catch(_:Exception){message="本地围栏持久化失败；须由电脑隔离与核对";false}}
}
class ViloxInstrumentation:Instrumentation() {
    private val controls=java.util.concurrent.ThreadPoolExecutor(0,16,60,java.util.concurrent.TimeUnit.SECONDS,java.util.concurrent.SynchronousQueue())
    private val readSlots=java.util.concurrent.Semaphore(2)
    private val nativeLane=Executors.newSingleThreadExecutor()
    override fun onCreate(arguments:Bundle?){super.onCreate(arguments);start()}
    override fun onStart(){
        val ctx=targetContext
        var bootstrapHash=""
        try {
            val raw=File(ctx.filesDir,"bootstrap.json").readBytes();bootstrapHash=Journal.sha256(raw)
            RuntimeDiagnostics.record(ctx,"journal_open",bootstrapHash)
            val config=JSONObject(raw.toString(Charsets.UTF_8))
            val journal=Journal(ctx,config.getString("controllerBinding"),config.getString("deviceId"))
            RuntimeState.journal=journal;RuntimeState.deviceId=journal.deviceId
            RuntimeDiagnostics.record(ctx,"executor_ready",bootstrapHash)
            val executor=NativeExecutor(uiAutomation,journal,List(config.getJSONArray("allowedApps").length()){config.getJSONArray("allowedApps").getString(it)});val validator=SchemaValidator(ctx)
            RuntimeDiagnostics.record(ctx,"tls_identity",bootstrapHash)
            val ks=KeyStore.getInstance("PKCS12").apply{load(Base64.decode(config.getString("serverPKCS12"),Base64.DEFAULT).inputStream(),config.getString("password").toCharArray())}
            val km=KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply{init(ks,config.getString("password").toCharArray())}
            val trust=KeyStore.getInstance(KeyStore.getDefaultType()).apply{load(null);setCertificateEntry("host",java.security.cert.CertificateFactory.getInstance("X.509").generateCertificate(config.getString("caPEM").byteInputStream()))}
            val tm=TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply{init(trust)}
            val tls=SSLContext.getInstance("TLSv1.3").apply{init(km.keyManagers,tm.trustManagers,null)}
            RuntimeDiagnostics.record(ctx,"tls_listen",bootstrapHash)
            val listener=(tls.serverSocketFactory.createServerSocket(config.getInt("port"),8,java.net.InetAddress.getByName("127.0.0.1")) as SSLServerSocket).apply{needClientAuth=true;enabledProtocols=arrayOf("TLSv1.3")}
            RuntimeDiagnostics.record(ctx,"listening",bootstrapHash)
            RuntimeState.server=listener;RuntimeState.message="测试程序已启动；能力待电脑验证"
            while(!listener.isClosed){val socket=listener.accept() as SSLSocket;try{controls.execute{serve(socket,journal,executor,validator)}}catch(_:java.util.concurrent.RejectedExecutionException){socket.close()}}
        }catch(error:Exception){RuntimeDiagnostics.failed(ctx,bootstrapHash,error);RuntimeState.message="测试程序不可用；请在电脑检查安装、TLS 准备与原生日志"}
    }
    private fun serve(socket:SSLSocket,journal:Journal,executor:NativeExecutor,validator:SchemaValidator){socket.use{connection->
        try{connection.soTimeout=10000;connection.startHandshake();val input=BufferedInputStream(connection.inputStream)
            fun line():String{val out=StringBuilder();while(true){val c=input.read();check(c>=0);if(c==10)break;if(c!=13)out.append(c.toChar());require(out.length<=8192)};return out.toString()}
            val request=line().split(' ');require(request.size==3&&request[0]=="POST");var size=0;var chunked=false;while(true){val header=line();if(header.isEmpty())break;val parts=header.split(':',limit=2);require(parts.size==2);if(parts[0].equals("Content-Length",true))size=parts[1].trim().toInt();if(parts[0].equals("Transfer-Encoding",true))chunked=true};require(!chunked&&size in 2..(4 shl 20));val bytes=ByteArray(size);var received=0;while(received<size){val n=input.read(bytes,received,size-received);check(n>0);received+=n};val payload=JSONObject(bytes.toString(Charsets.UTF_8));connection.soTimeout=0
            val result=when(request[1]){
                "/v1/hello"->{require(payload.getString("deviceId")==journal.deviceId);JSONObject().put("protocolVersion","1.0.0").put("schemaHash",NativeIdentity.schemaHash).put("sourceHash",NativeIdentity.sourceHash).put("device",JSONObject().put("deviceId",journal.deviceId).put("platformIdentityRef","bootstrap-bound").put("platform","android").put("model",android.os.Build.MODEL).put("osVersion",android.os.Build.VERSION.RELEASE).put("controllerBinding",journal.controller).put("providerInstance",journal.providerInstance).put("journalInstanceId",journal.journalInstance).put("epoch",journal.epoch()).put("fenced",false).put("readiness",JSONObject()).put("capabilities",JSONObject()))}
                "/v1/observe"->{require(payload.getString("controllerBinding")==journal.controller);if(!readSlots.tryAcquire()){connection.outputStream.write("HTTP/1.1 503 Busy\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".toByteArray());return@use};try{executor.observe()}finally{readSlots.release()}}
                "/v1/input"->{validator.validate("NativeCommand",payload);validator.validate("input:"+payload.getString("operation"),payload.getJSONObject("params"));val (receipt,execute)=journal.admit(payload,Journal.sha256(bytes));if(!execute)receipt else nativeLane.submit<JSONObject>{try{executor.execute(payload,receipt)}catch(_:Exception){JSONObject(receipt.toString()).put("outcome","unknown")}}.get()}
                "/v1/fence"->{require(payload.getString("controllerBinding")==journal.controller);RuntimeState.message="停止中，等待原生结算";journal.fence(payload.getString("epoch"))}
                "/v1/journal"->{require(payload.getString("controllerBinding")==journal.controller);journal.proof()}
                else->error("unknown native method")}
            val out=result.toString().toByteArray();connection.outputStream.write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ${out.size}\r\nConnection: close\r\n\r\n".toByteArray());connection.outputStream.write(out);connection.outputStream.flush()
        }catch(_:Exception){/* A socket error never marks an admitted native operation finished. */}
    }}
    override fun onDestroy(){RuntimeState.server?.close();RuntimeState.server=null;RuntimeState.journal=null;RuntimeState.message="测试程序已停止；请在电脑核对执行结果";controls.shutdownNow();nativeLane.shutdown();super.onDestroy()}
}
