import dev.vilox.mobile.vpn.NativeTunnel;
import java.io.IOException;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.net.SocketTimeoutException;
import java.time.Instant;
import java.util.Arrays;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

public final class VpnTunnelSmoke {
    static { System.loadLibrary("vilox_vpn_smoke_io"); }
    static native int[] packets();
    static native boolean send(int fd, byte[] bytes);
    static native byte[] receive(int fd, int timeoutMs);
    static native boolean connected(int fd);
    static native void closeFd(int fd);

    static void require(boolean value, String reason) { if (!value) throw new AssertionError(reason); }
    private static final Pattern ROOT_KIND = Pattern.compile("^\\{\"kind\":\"([^\"]+)\"(?:,|})");
    private static final Pattern ROOT_AT = Pattern.compile(",\"at\":\"([^\"]+)\"}$");
    private static final AtomicReference<String> eventWireFailure = new AtomicReference<>();

    static String eventKind(String raw) {
        try {
            // The real Go struct encoder emits kind first and at last, both on the root.
            Matcher kind = ROOT_KIND.matcher(raw);
            Matcher at = ROOT_AT.matcher(raw);
            require(kind.find(), "JNI event lacks root.kind: " + raw);
            require(at.find(), "JNI event lacks root.at: " + raw);
            require(!raw.contains("\"event\":") && !raw.contains("\"sequence\":"), "JNI event retained the old envelope/sequence: " + raw);
            Instant.parse(at.group(1));
            return kind.group(1);
        } catch (RuntimeException | AssertionError failure) {
            // JNI correctly turns thrown callbacks into rejection; retain the assertion for main.
            eventWireFailure.compareAndSet(null, failure.toString());
            throw failure;
        }
    }

    static void shortValue(byte[] raw, int offset, int value) { raw[offset] = (byte)(value >> 8); raw[offset+1] = (byte)value; }
    static byte[] udp(int port, byte[] body) {
        byte[] raw = new byte[28 + body.length];
        raw[0] = 0x45; shortValue(raw, 2, raw.length); raw[8] = 64; raw[9] = 17;
        raw[12] = 10; raw[15] = 2; raw[16] = (byte)198; raw[17] = 18; raw[19] = 2;
        shortValue(raw, 20, 31234); shortValue(raw, 22, port); shortValue(raw, 24, 8 + body.length);
        int checksum = 0;
        for (int i=0;i<20;i+=2) checksum += ((raw[i]&255)<<8)|(raw[i+1]&255);
        while ((checksum >>> 16) != 0) checksum = (checksum&65535)+(checksum>>>16);
        shortValue(raw, 10, (~checksum)&65535);
        System.arraycopy(body, 0, raw, 28, body.length);
        return raw;
    }

    static String configuration(int dnsPort) { return "{\"proxyAddress\":\"127.0.0.1:1\",\"dnsAddress\":\"127.0.0.1:"+dnsPort+"\"}"; }

    static void invalidConfigurationAdoptsAndClosesFD() throws Exception {
        int[] pair = packets();
        try {
            NativeTunnel.start(pair[0], "{\"proxyAddress\":\"hostname.invalid:80\",\"dnsAddress\":\"127.0.0.1:53\"}", new NativeTunnel.Callbacks() {
                public boolean protect(int fd) { throw new AssertionError("invalid endpoint reached protect"); }
                public boolean onEvent(String event) { throw new AssertionError("invalid endpoint emitted traffic"); }
            });
            throw new AssertionError("invalid endpoint started");
        } catch (NativeTunnel.StartFailure expected) {
            require(expected.fdClosed, "failure did not confirm adopted FD closure");
            require(!send(pair[1], new byte[]{1}), "adopted FD survived start failure");
        } finally { closeFd(pair[1]); }
    }

    static void dnsAndBlocked443UseActualNativeCallbacks() throws Exception {
        int[] pair = packets();
        AtomicInteger protects = new AtomicInteger();
        AtomicInteger dnsEvents = new AtomicInteger();
        CountDownLatch blocked = new CountDownLatch(1);
        AtomicReference<String> callbackFailure = new AtomicReference<>();
        try (DatagramSocket server = new DatagramSocket(0, InetAddress.getByName("127.0.0.1"))) {
            byte[] query = {0,42,1,0,0,0,0,0,0,0,0,0};
            server.setSoTimeout(3000);
            Thread response = new Thread(() -> {
                try {
                    byte[] buffer = new byte[65535];
                    DatagramPacket request = new DatagramPacket(buffer, buffer.length);
                    server.receive(request);
                    require(Arrays.equals(Arrays.copyOf(buffer, request.getLength()), query), "DNS wire changed");
                    buffer[2] = (byte)0x81;
                    server.send(new DatagramPacket(buffer, request.getLength(), request.getSocketAddress()));
                } catch (Throwable failure) { callbackFailure.set(failure.toString()); }
            });
            response.start();
            long handle = NativeTunnel.start(pair[0], configuration(server.getLocalPort()), new NativeTunnel.Callbacks() {
                public boolean protect(int fd) {
                    if (connected(fd)) callbackFailure.set("protect called after connect");
                    protects.incrementAndGet();
                    return true;
                }
                public boolean onEvent(String event) {
                    String kind = eventKind(event);
                    if (kind.equals("udp_dns_opened")) dnsEvents.incrementAndGet();
                    if (kind.equals("udp443_blocked")) {
                        if (!event.contains("198.18.0.2:443")) callbackFailure.set("blocked event lost original destination");
                        blocked.countDown();
                    }
                    return true;
                }
            });
            require(send(pair[1], udp(53, query)), "DNS TUN write failed");
            byte[] answer = receive(pair[1], 3000);
            require(answer != null && answer.length == 40 && (answer[30]&255) == 0x81, "actual netstack DNS reply missing; event wire failure: " + eventWireFailure.get());
            response.join(3000);
            require(!response.isAlive() && callbackFailure.get() == null, "DNS/callback failed: " + callbackFailure.get());
            require(protects.get() == 1, "DNS socket was not protected once before connect");
            require(dnsEvents.get() == 1, "real DNS event lacks its root kind");
            require(send(pair[1], udp(443, new byte[]{(byte)0xc0,0,0,0,1})), "UDP443 write failed");
            require(blocked.await(3, TimeUnit.SECONDS), "real UDP443 did not publish a blocked fact");
            require(protects.get() == 1, "blocked UDP443 dispatched an upstream socket");
            require(NativeTunnel.waitForRetirement(handle, 0).contains("\"retired\":false"), "live producers claimed retired");
            try { NativeTunnel.release(handle); throw new AssertionError("live JNI callback owner released"); }
            catch (IOException expected) { require(expected.getMessage().contains("PRODUCERS_NOT_RETIRED"), expected.toString()); }
            NativeTunnel.stop(handle);
            String retirement = NativeTunnel.waitForRetirement(handle, 3000);
            require(retirement.contains("\"retired\":true") && !retirement.contains("retirementError"), retirement);
            NativeTunnel.release(handle);
            require(!send(pair[1], new byte[]{1}), "FD survived confirmed retirement");
            require(callbackFailure.get() == null, callbackFailure.get());
        } finally { closeFd(pair[1]); }
    }

    static void rejectedProtectDispatchesNothing() throws Exception {
        int[] pair = packets();
        CountDownLatch protectedAttempt = new CountDownLatch(1);
        AtomicInteger attempts = new AtomicInteger();
        try (DatagramSocket server = new DatagramSocket(0, InetAddress.getByName("127.0.0.1"))) {
            long handle = NativeTunnel.start(pair[0], configuration(server.getLocalPort()), new NativeTunnel.Callbacks() {
                public boolean protect(int fd) { require(!connected(fd), "rejected protect ran after connect"); attempts.incrementAndGet(); protectedAttempt.countDown(); return false; }
                public boolean onEvent(String event) { eventKind(event); return true; }
            });
            require(send(pair[1], udp(53, new byte[]{0,1,2,3})), "TUN write failed");
            require(protectedAttempt.await(3, TimeUnit.SECONDS), "protect not called");
            server.setSoTimeout(200);
            try { server.receive(new DatagramPacket(new byte[32], 32)); throw new AssertionError("rejected socket dispatched DNS"); }
            catch (SocketTimeoutException expected) {}
            NativeTunnel.stop(handle);
            String retirement = NativeTunnel.waitForRetirement(handle, 3000);
            require(retirement.contains("\"retired\":true") && retirement.contains("VPN_SOCKET_PROTECT_REJECTED"), retirement);
            require(!retirement.contains("retirementError") && attempts.get() == 1, "protect failure retried or hid closure failure");
            NativeTunnel.release(handle);
            require(!send(pair[1], new byte[]{1}), "rejected capture retained the TUN FD");
        } finally { closeFd(pair[1]); }
    }

    static void rejectedEventStopsAndRetiresWithoutExplicitStop() throws Exception {
        int[] pair = packets();
        long handle = NativeTunnel.start(pair[0], configuration(53), new NativeTunnel.Callbacks() {
            public boolean protect(int fd) { throw new AssertionError("blocked UDP443 opened a socket"); }
            public boolean onEvent(String event) { eventKind(event); return false; }
        });
        try {
            require(send(pair[1], udp(443, new byte[]{1,2,3})), "TUN write failed");
            String retirement = NativeTunnel.waitForRetirement(handle, 3000);
            require(retirement.contains("\"retired\":true") && retirement.contains("VPN_EVENT_PUBLICATION_REJECTED"), retirement);
            require(!retirement.contains("retirementError"), retirement);
            NativeTunnel.release(handle);
            require(!send(pair[1], new byte[]{1}), "failed event publication retained TUN");
        } finally { closeFd(pair[1]); }
    }

    public static void main(String[] args) throws Exception {
        invalidConfigurationAdoptsAndClosesFD();
        dnsAndBlocked443UseActualNativeCallbacks();
        rejectedProtectDispatchesNothing();
        rejectedEventStopsAndRetiresWithoutExplicitStop();
        require(eventWireFailure.get() == null, "actual JNI event wire assertion failed: " + eventWireFailure.get());
        System.out.println("JNI native FD/protect/DNS/UDP443/StopWait and root-kind/at event wire: PASS");
    }
}
