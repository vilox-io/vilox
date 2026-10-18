package dev.vilox.helper;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicInteger;
import org.json.JSONObject;

/** One user-requested HTTP probe. Cancellation never changes the device proxy or CA. */
final class ProxyProbe implements AutoCloseable {
    interface Listener {void completed(boolean passed,String message);}
    private final ExecutorService executor=Executors.newSingleThreadExecutor(work->new Thread(work,"vilox-proxy-probe"));
    private final AtomicInteger generation=new AtomicInteger();
    private volatile HttpURLConnection active;
    private Future<?> pending;
    synchronized void start(String raw,Listener listener){
        cancel();int selected=generation.get();
        pending=executor.submit(()->{
            HttpURLConnection connection=null;boolean passed=false;String message;
            try{
                String[] parts=raw.split(":",-1);if(parts.length!=2||!parts[0].matches("[A-Za-z0-9.-]{1,253}"))throw new IllegalArgumentException();
                int port=Integer.parseInt(parts[1]);if(port<1||port>65535)throw new IllegalArgumentException();
                connection=(HttpURLConnection)new URL("http://vilox-proxy.test/__vilox__/probe").openConnection(new Proxy(Proxy.Type.HTTP,new InetSocketAddress(parts[0],port)));
                active=connection;if(selected!=generation.get())return;
                connection.setConnectTimeout(4000);connection.setReadTimeout(4000);connection.setInstanceFollowRedirects(false);
                if(connection.getResponseCode()!=200)throw new IllegalStateException();
                ByteArrayOutputStream bytes=new ByteArrayOutputStream();try(InputStream input=connection.getInputStream()){byte[] buffer=new byte[1024];int n;while((n=input.read(buffer))!=-1){bytes.write(buffer,0,n);if(bytes.size()>4096)throw new IllegalStateException();}}
                if(!new JSONObject(bytes.toString(StandardCharsets.UTF_8.name())).optBoolean("viloxProxy"))throw new IllegalStateException();
                passed=true;message="HTTP 通路已验证。目标 App 的 HTTPS 信任和 Mock 命中仍需分别检查。";
            }catch(Exception error){message="HTTP 代理未通过检查。请核对电脑地址、端口和当前网络。";}
            finally{if(connection!=null)connection.disconnect();if(active==connection)active=null;}
            if(selected==generation.get())listener.completed(passed,message);
        });
    }
    synchronized void cancel(){generation.incrementAndGet();if(pending!=null)pending.cancel(true);HttpURLConnection connection=active;if(connection!=null)connection.disconnect();}
    @Override public synchronized void close(){cancel();executor.shutdownNow();}
}
