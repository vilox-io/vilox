package dev.vilox.mobile

import android.os.SystemClock
import java.util.UUID
import dev.vilox.mobile.protocol.NativeExecutionReply
import dev.vilox.mobile.protocol.NativeExecutionStatus
import dev.vilox.mobile.protocol.NativeSessionStopResult

/** One live UI task. */
internal class ExecutionSession(val deviceId: String, private val now: () -> Long = SystemClock::uptimeMillis) {
    val id: String = UUID.randomUUID().toString().replace("-", "")
    class Task internal constructor(
        val requestId: String,
        val deadlineMs: Long? = null,
        private val clock: () -> Long = SystemClock::uptimeMillis,
    ) {
        fun expired(): Boolean = deadlineMs?.let { clock() >= it } == true
    }
    sealed class Admission {
        data class Accepted(val task: Task) : Admission()
        data class Rejected(val reply: NativeExecutionReply) : Admission()
    }
    class Stopped : IllegalStateException("EXECUTION_SESSION_STOPPING")
    private val lock = Any()
    private var active: Task? = null
    private var stopping = false
    private var closing = false
    private var cleanup: (() -> Unit)? = null
    private var cleanupRunning = false
    private var cleanupComplete = false

    fun begin(requestId: String, sessionId: String, deadlineMs: Long? = null): Admission = synchronized(lock) {
        fun reject(code: String) = Admission.Rejected(NativeExecutionReply(requestId, sessionId, "rejected", code))
        if (sessionId != id) return@synchronized reject("NATIVE_SESSION_CHANGED")
        if (stopping || closing) return@synchronized reject("EXECUTION_SESSION_STOPPING")
        if (active != null) return@synchronized reject("EXECUTION_SESSION_BUSY")
        Admission.Accepted(Task(requestId, deadlineMs, now).also { active = it })
    }

    fun beginRead(): Task = synchronized(lock) {
        if (stopping || closing) throw Stopped()
        check(active == null) { "EXECUTION_SESSION_BUSY" }
        Task(UUID.randomUUID().toString(), clock = now).also { active = it }
    }

    fun beginQualification(): Task = synchronized(lock) {
        if (closing) throw Stopped()
        check(active == null) { "EXECUTION_SESSION_BUSY" }
        Task(UUID.randomUUID().toString(), clock = now).also { active = it }
    }

    fun checkCurrent(task: Task) = synchronized(lock) {
        if (stopping || closing || active !== task || task.expired()) throw Stopped()
    }

    fun remainingMillis(task: Task): Long = synchronized(lock) {
        checkCurrent(task)
        (checkNotNull(task.deadlineMs) - now()).coerceAtLeast(0)
    }

    fun <T> step(task: Task, action: () -> T): T {
        checkCurrent(task)
        // Control/status never wait for the SDK lock. Stop remains 'stopping'
        // until the actual current call and its input cleanup have returned.
        return action()
    }

    fun finish(task: Task, status: String, code: String, partial: Boolean = false): NativeExecutionReply {
        var pendingCleanup: (() -> Unit)? = null
        val result = synchronized(lock) {
            require(status in listOf("completed", "failed", "rejected"))
            check(active === task) { "EXECUTION_TASK_CHANGED" }
            val expired = task.expired()
            val stoppedAfterEffect = status == "completed" && (stopping || closing)
            val expiredAfterEffect = status == "completed" && expired
            val terminalStatus = if (stoppedAfterEffect || expiredAfterEffect) "failed" else status
            val terminalCode = when {
                stoppedAfterEffect -> "EXECUTION_SESSION_STOPPING"
                expired -> "EXECUTION_TIMEOUT"
                else -> code
            }
            val terminalPartial = partial || stoppedAfterEffect || expiredAfterEffect
            active = null
            pendingCleanup = takePendingCleanupLocked()
            reply(task.requestId, terminalStatus, terminalCode).copy(partial = terminalPartial)
        }
        runCleanup(pendingCleanup)
        return result
    }

    fun release(task: Task) {
        var pendingCleanup: (() -> Unit)? = null
        synchronized(lock) {
            check(active === task) { "EXECUTION_TASK_CHANGED" }
            active = null
            pendingCleanup = takePendingCleanupLocked()
        }
        runCleanup(pendingCleanup)
    }

    fun stop(): NativeSessionStopResult = synchronized(lock) {
        stopping = true
        NativeSessionStopResult(id, stopStateLocked())
    }

    /** Stops admission and runs cleanup exactly once, after any active task releases. */
    fun close(cleanup: () -> Unit): NativeSessionStopResult {
        var pendingCleanup: (() -> Unit)? = null
        synchronized(lock) {
            closing = true
            stopping = true
            if (!cleanupComplete && !cleanupRunning && this.cleanup == null) this.cleanup = cleanup
            pendingCleanup = takePendingCleanupLocked()
        }
        runCleanup(pendingCleanup)
        return synchronized(lock) { NativeSessionStopResult(id, stopStateLocked()) }
    }

    private fun takePendingCleanupLocked(): (() -> Unit)? {
        if (active != null || cleanupRunning || cleanupComplete || (!stopping && !closing)) return null
        val pending = cleanup ?: return null
        cleanup = null
        cleanupRunning = true
        return pending
    }

    private fun runCleanup(pending: (() -> Unit)?) {
        if (pending == null) return
        try { pending.invoke() }
        finally {
            synchronized(lock) {
                cleanupRunning = false
                cleanupComplete = true
            }
        }
    }

    private fun stopStateLocked(): String =
        if (active != null || (closing && !cleanupComplete)) "stopping" else "stopped"

    fun status(): NativeExecutionStatus = synchronized(lock) {
        NativeExecutionStatus(id, when {
            active != null -> if (stopping || closing) "stopping" else "running"
            closing && !cleanupComplete -> "stopping"
            stopping || closing -> "stopped"
            else -> "idle"
        }, active?.requestId)
    }

    private fun reply(requestId: String, status: String, code: String) = NativeExecutionReply(requestId, id, status, code)
}
