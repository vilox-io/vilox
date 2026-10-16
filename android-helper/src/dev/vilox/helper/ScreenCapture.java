package dev.vilox.helper;

import android.accessibilityservice.AccessibilityService;
import android.graphics.Bitmap;
import android.hardware.HardwareBuffer;
import android.os.SystemClock;
import android.util.Base64;
import android.view.Display;
import java.io.ByteArrayOutputStream;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import org.json.JSONObject;

/** One bounded, lossless capture. Called only from TreeService's native lane. */
final class ScreenCapture {
    private static final AtomicReference<ScreenCapture> inFlight = new AtomicReference<>();
    private static long lastRequestAt;
    private final CountDownLatch completed = new CountDownLatch(1);
    private AccessibilityService.ScreenshotResult result;
    private int error;
    private boolean abandoned;
    private boolean callbackEnded;

    private synchronized void callbackFinished(TreeService.Operation operation) {
        if (callbackEnded) return;
        callbackEnded = true;
        inFlight.compareAndSet(this, null);
        completed.countDown();
        operation.callbackFinished();
    }

    static void awaitInterval() throws InterruptedException {
        // Android enforces an interval between screenshot requests. Admit once
        // after that interval; a failed native request is never retried here.
        long remaining = 350 - (SystemClock.uptimeMillis() - lastRequestAt);
        if (remaining > 0) Thread.sleep(remaining);
    }

    static JSONObject capture(AccessibilityService service, TreeService.Operation operation) throws Exception {
        ScreenCapture capture = new ScreenCapture();
        if (!inFlight.compareAndSet(null, capture)) throw new IllegalStateException("SCREENSHOT_BUSY");
        operation.callbackStarted();
        try {
            lastRequestAt = SystemClock.uptimeMillis();
            service.takeScreenshot(Display.DEFAULT_DISPLAY, Runnable::run, new AccessibilityService.TakeScreenshotCallback() {
                @Override public void onSuccess(AccessibilityService.ScreenshotResult value) {
                    synchronized(capture) {
                        if (capture.abandoned) value.getHardwareBuffer().close();
                        else capture.result = value;
                    }
                    capture.callbackFinished(operation);
                }
                @Override public void onFailure(int code) {
                    synchronized(capture) { capture.error = code; }
                    capture.callbackFinished(operation);
                }
            });
        } catch (Exception error) {
            synchronized(capture) {
                capture.abandoned = true;
                if (capture.result != null) { capture.result.getHardwareBuffer().close();capture.result = null; }
            }
            capture.callbackFinished(operation);throw error;
        }

        AccessibilityService.ScreenshotResult screenshot;
        try {
            if (!capture.completed.await(2000, TimeUnit.MILLISECONDS)) throw new IllegalStateException("SCREENSHOT_TIMEOUT");
            synchronized(capture) {
                screenshot = capture.result;capture.result = null;
                if (screenshot == null) throw new IllegalStateException("SCREENSHOT_NATIVE_ERROR_" + capture.error);
            }
        } finally {
            synchronized(capture) {
                capture.abandoned = true;
                if (capture.result != null) { capture.result.getHardwareBuffer().close();capture.result = null; }
            }
        }

        Bitmap hardware = null, pixels = null;
        try (HardwareBuffer buffer = screenshot.getHardwareBuffer()) {
            hardware = Bitmap.wrapHardwareBuffer(buffer, screenshot.getColorSpace());
            if (hardware == null) throw new IllegalStateException("SCREENSHOT_BUFFER_UNAVAILABLE");
            pixels = hardware.copy(Bitmap.Config.ARGB_8888, false);
            if (pixels == null) throw new IllegalStateException("SCREENSHOT_BUFFER_UNAVAILABLE");
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            if (!pixels.compress(Bitmap.CompressFormat.PNG, 100, bytes)) throw new IllegalStateException("SCREENSHOT_ENCODING_FAILED");
            if (bytes.size() > 5 * 1024 * 1024) throw new IllegalStateException("SCREENSHOT_TOO_LARGE");
            return new JSONObject().put("mimeType", "image/png")
                .put("width", pixels.getWidth()).put("height", pixels.getHeight())
                .put("capturedUptimeMs", screenshot.getTimestamp())
                .put("base64", Base64.encodeToString(bytes.toByteArray(), Base64.NO_WRAP));
        } finally {
            if (pixels != null) pixels.recycle();
            if (hardware != null) hardware.recycle();
        }
    }
}
