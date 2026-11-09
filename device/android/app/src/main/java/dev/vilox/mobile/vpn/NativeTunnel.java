package dev.vilox.mobile.vpn;

import java.io.IOException;

/** The FD is adopted on entry to start, including errors. Handles release only after retirement. */
public final class NativeTunnel {
    private NativeTunnel() {}
    static { System.loadLibrary("vilox_vpntunnel"); }
    public static void ensureLoaded() {}
    public interface Callbacks {
        boolean protect(int socketFd);
        byte[] resolveDns(byte[] originalQuery) throws IOException;
        void cancelDns();
        boolean onEvent(String actualEventJson);
    }
    public static final class StartFailure extends IOException {
        public final boolean fdClosed;
        public StartFailure(String message, boolean fdClosed) { super(message); this.fdClosed = fdClosed; }
    }
    public static native long start(int tunFd, String configurationJson, Callbacks callbacks) throws IOException;
    public static native void stop(long handle) throws IOException;
    /** -1 waits for actual retirement; 0 queries now; positive values are caller budgets. */
    public static native String waitForRetirement(long handle, long timeoutMs) throws IOException;
    public static native void release(long handle) throws IOException;
}
