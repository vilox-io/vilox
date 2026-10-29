package dev.vilox.mobile

import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.Choreographer
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

/** A display-frame boundary, independent of accessibility event quietness. */
internal class DisplayFrame {
    private val main = Handler(Looper.getMainLooper())

    fun await(timeoutMillis: Long, current: () -> Unit) {
        check(Looper.myLooper() != main.looper) { "capture must run outside the UI thread" }
        val deadline = SystemClock.uptimeMillis() + timeoutMillis
        val after = System.nanoTime()
        val closed = AtomicBoolean()
        val completed = CountDownLatch(1)
        val callback = object : Choreographer.FrameCallback {
            override fun doFrame(frameTimeNanos: Long) {
                if (closed.get()) return
                if (frameTimeNanos > after) completed.countDown()
                else Choreographer.getInstance().postFrameCallback(this)
            }
        }
        check(main.post { if (!closed.get()) Choreographer.getInstance().postFrameCallback(callback) }) {
            "display frame source unavailable"
        }
        try {
            while (true) {
                current()
                val remaining = deadline - SystemClock.uptimeMillis()
                if (remaining <= 0) throw StableCapture.Unavailable(StableCapture.Changed("display frame unavailable"))
                if (completed.await(minOf(remaining, 25), TimeUnit.MILLISECONDS)) {
                    current()
                    return
                }
            }
        } finally {
            closed.set(true)
            main.post { Choreographer.getInstance().removeFrameCallback(callback) }
        }
    }
}
