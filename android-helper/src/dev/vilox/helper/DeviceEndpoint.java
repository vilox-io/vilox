package dev.vilox.helper;

import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.os.Process;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.ScheduledThreadPoolExecutor;
import java.util.concurrent.SynchronousQueue;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import org.json.JSONObject;

/** UID-restricted, length-framed endpoint owned by one AccessibilityService instance. */
final class DeviceEndpoint implements AutoCloseable {
    interface RequestHandler { JSONObject handle(JSONObject request) throws Exception; }
    private static final int MAX_REQUEST_BYTES = 512 * 1024;
    private static final int MAX_RESPONSE_BYTES = 8 * 1024 * 1024;

    private final String socketName;
    private final RequestHandler handler;
    private final Runnable unexpectedClose;
    private final Set<LocalSocket> clients = ConcurrentHashMap.newKeySet();
    private volatile boolean running;
    private volatile boolean listening;
    private volatile LocalServerSocket server;
    private volatile Thread acceptThread;
    private volatile ThreadPoolExecutor clientPool;
    private volatile ScheduledExecutorService watchdog;

    DeviceEndpoint(String socketName, RequestHandler handler, Runnable unexpectedClose) {
        this.socketName = socketName;
        this.handler = handler;
        this.unexpectedClose = unexpectedClose;
    }

    boolean isListening() { return running && listening; }

    synchronized void start() {
        if (running) return;
        running = true;
        clientPool = new ThreadPoolExecutor(2, 2, 30, TimeUnit.SECONDS, new SynchronousQueue<>(), runnable -> {
            Thread thread = new Thread(runnable, "vilox-endpoint-client");
            thread.setDaemon(true);
            return thread;
        });
        ScheduledThreadPoolExecutor deadlines = new ScheduledThreadPoolExecutor(1, runnable -> {
            Thread thread = new Thread(runnable, "vilox-endpoint-watchdog");thread.setDaemon(true);return thread;
        });
        deadlines.setRemoveOnCancelPolicy(true);watchdog=deadlines;
        final ThreadPoolExecutor pool = clientPool;final ScheduledExecutorService timer=watchdog;
        acceptThread = new Thread(() -> accept(pool,timer), "vilox-endpoint-accept");
        acceptThread.setDaemon(true);
        acceptThread.start();
    }

    private void accept(ThreadPoolExecutor pool,ScheduledExecutorService timer) {
        LocalServerSocket local = null;
        boolean failed = false;
        try {
            local = new LocalServerSocket(socketName);
            if (!running) return;
            server = local;
            listening = true;
            while (running) {
                LocalSocket client = local.accept();
                if (!running) { client.close(); break; }
                clients.add(client);
                try { pool.execute(() -> exchange(client,timer)); }
                catch (RejectedExecutionException error) { clients.remove(client);try { client.close(); } catch (Exception ignored) {} }
            }
        } catch (Exception error) { failed = running; }
        finally {
            listening = false;
            try { if (local != null) local.close(); } catch (Exception ignored) {}
            if (server == local) server = null;
            pool.shutdownNow();
            for (LocalSocket client : clients) try { client.close(); } catch (Exception ignored) {}
            clients.clear();
            timer.shutdownNow();
            if (failed && running) unexpectedClose.run();
        }
    }

    private void exchange(LocalSocket client,ScheduledExecutorService timer) {
        ScheduledFuture<?> deadline;
        try{deadline=timer.schedule(() -> { try { client.close(); } catch (Exception ignored) {} },6200,TimeUnit.MILLISECONDS);}
        catch(RejectedExecutionException error){clients.remove(client);try{client.close();}catch(Exception ignored){}return;}
        try {
            int uid = client.getPeerCredentials().getUid();
            if (uid != 0 && uid != 2000 && uid != Process.myUid()) return;
            client.setSoTimeout(6500);
            DataInputStream input = new DataInputStream(client.getInputStream());
            int length = input.readInt();
            if (length < 2 || length > MAX_REQUEST_BYTES) throw new IllegalArgumentException("REQUEST_SIZE_INVALID");
            byte[] requestBytes = new byte[length]; input.readFully(requestBytes);
            JSONObject request = new JSONObject(new String(requestBytes, StandardCharsets.UTF_8));
            JSONObject reply = handler.handle(request);
            byte[] response = reply.toString().getBytes(StandardCharsets.UTF_8);
            if (response.length > MAX_RESPONSE_BYTES) response = new JSONObject()
                .put("protocol", 1).put("requestId", request.optString("requestId"))
                .put("ok", false).put("error", "RESPONSE_TOO_LARGE").toString().getBytes(StandardCharsets.UTF_8);
            DataOutputStream output = new DataOutputStream(client.getOutputStream());
            output.writeInt(response.length); output.write(response); output.flush();
        } catch (Exception ignored) {
            // Transport failures carry no UI or request data into logs.
        } finally {
            deadline.cancel(false);
            clients.remove(client);
            try { client.close(); } catch (Exception ignored) {}
        }
    }

    @Override public synchronized void close() {
        if (!running && acceptThread == null) return;
        running = false; listening = false;
        for (LocalSocket client : clients) try { client.close(); } catch (Exception ignored) {}
        clients.clear();
        // A same-process connection wakes the blocking accept before the server FD closes.
        if (server != null) try (LocalSocket wake = new LocalSocket()) {
            wake.connect(new LocalSocketAddress(socketName, LocalSocketAddress.Namespace.ABSTRACT));
        } catch (Exception ignored) {}
        try { if (server != null) server.close(); } catch (Exception ignored) {}
        if (clientPool != null) clientPool.shutdownNow();
        if (watchdog != null) watchdog.shutdownNow();
        Thread thread = acceptThread;
        if (thread != null && thread != Thread.currentThread()) try { thread.join(1000); }
        catch (InterruptedException error) { Thread.currentThread().interrupt(); }
        if (thread != null && thread != Thread.currentThread() && thread.isAlive())
            throw new IllegalStateException("ENDPOINT_CLOSE_UNCONFIRMED");
        server = null; acceptThread = null; clientPool = null;watchdog = null;
    }
}
