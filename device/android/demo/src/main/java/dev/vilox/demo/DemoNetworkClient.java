package dev.vilox.demo;

import android.content.Intent;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.URI;
import org.json.JSONObject;

/** The Demo always uses its explicit App-local proxy; it never edits OS settings. */
final class DemoNetworkClient implements AutoCloseable {
    private final URI origin;
    private final Proxy proxy;
    private volatile HttpURLConnection active;
    private boolean closed;

    DemoNetworkClient(Intent intent) throws Exception {
        String api = intent.getStringExtra("VILOX_DEMO_API_ORIGIN");
        String endpoint = intent.getStringExtra("VILOX_DEMO_PROXY_URL");
        if (api == null || endpoint == null) throw new Exception("Explicit Demo backend and proxy required");
        origin = new URI(api);
        URI route = new URI(endpoint);
        if (!"http".equals(origin.getScheme()) || origin.getHost() == null || origin.getUserInfo() != null || origin.getRawQuery() != null || origin.getFragment() != null || origin.getPath() != null && !origin.getPath().isEmpty() && !origin.getPath().equals("/")) throw new Exception("Fixture HTTP origin required");
        if (!"http".equals(route.getScheme()) || route.getHost() == null || route.getPort() < 1 || route.getPort() > 65535 || route.getUserInfo() != null || route.getRawQuery() != null || route.getFragment() != null || route.getPath() != null && !route.getPath().isEmpty() && !route.getPath().equals("/")) throw new Exception("Explicit HTTP proxy required");
        proxy = new Proxy(Proxy.Type.HTTP, new InetSocketAddress(route.getHost(), route.getPort()));
    }

    JSONObject request(String method, String path, JSONObject body, String token) throws Exception {
        if (!path.startsWith("/") || path.startsWith("//")) throw new Exception("Relative fixture path required");
        HttpURLConnection connection = (HttpURLConnection) origin.resolve(path).toURL().openConnection(proxy);
        synchronized (this) {
            if (closed) { connection.disconnect(); throw new Exception("Demo page closed"); }
            active = connection;
        }
        try {
            connection.setRequestMethod(method);
            connection.setConnectTimeout(10000);
            connection.setReadTimeout(10000);
            connection.setUseCaches(false);
            connection.setInstanceFollowRedirects(false);
            connection.setRequestProperty("Accept", "application/json");
            if (!token.isEmpty()) connection.setRequestProperty("Authorization", "Bearer " + token);
            if (body != null) {
                byte[] bytes = body.toString().getBytes(java.nio.charset.StandardCharsets.UTF_8);
                connection.setDoOutput(true);
                connection.setFixedLengthStreamingMode(bytes.length);
                connection.setRequestProperty("Content-Type", "application/json");
                try (java.io.OutputStream out = connection.getOutputStream()) { out.write(bytes); }
            }
            int status = connection.getResponseCode();
            if (status < 200 || status >= 300) throw new Exception("HTTP " + status);
            try (InputStream input = connection.getInputStream()) {
                ByteArrayOutputStream bytes = new ByteArrayOutputStream();
                byte[] buffer = new byte[4096];
                int count;
                while ((count = input.read(buffer)) != -1) {
                    if (bytes.size() + count > 65536) throw new Exception("Fixture response budget exceeded");
                    bytes.write(buffer, 0, count);
                }
                return new JSONObject(bytes.toString("UTF-8"));
            }
        } finally {
            connection.disconnect();
            synchronized (this) { if (active == connection) active = null; }
        }
    }

    public synchronized void close() {
        closed = true;
        HttpURLConnection connection = active;
        if (connection != null) connection.disconnect();
    }
}
