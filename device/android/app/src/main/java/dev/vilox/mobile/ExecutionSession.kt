package dev.vilox.mobile

import java.util.UUID
import dev.vilox.mobile.protocol.NativeExecutionReply
import dev.vilox.mobile.protocol.NativeExecutionStatus
import dev.vilox.mobile.protocol.NativeSessionStopResult

/** One live UI task. */
internal class ExecutionSession(val deviceId: String) {
    val id: String = UUID.randomUUID().toString().replace("-", "")
    class Task internal constructor(val requestId: String, val deadlineMs: Long? = null) {
        fun expired(): Boolean = deadlineMs?.let { System.nanoTime() / 1_000_000 >= it } == true
    }
    sealed class Admission {
        data class Accepted(val task: Task) : Admission()
        data class Rejected(val reply: NativeExecutionReply) : Admission()
    }
    class Stopped : IllegalStateException("EXECUTION_SESSION_STOPPING")
    private val lock = Any()
    private var active: Task? = null
    private var stopping = false

    fun begin(requestId: String, sessionId: String, deadlineMs: Long? = null): Admission = synchronized(lock) {
        fun reject(code: String) = Admission.Rejected(NativeExecutionReply(requestId, sessionId, "rejected", code))
        if (sessionId != id) return@synchronized reject("NATIVE_SESSION_CHANGED")
        if (stopping) return@synchronized reject("EXECUTION_SESSION_STOPPING")
        if (active != null) return@synchronized reject("EXECUTION_SESSION_BUSY")
        Admission.Accepted(Task(requestId, deadlineMs).also { active = it })
    }

    fun beginRead(): Task = synchronized(lock) {
        if (stopping) throw Stopped()
        check(active == null) { "EXECUTION_SESSION_BUSY" }
        Task(UUID.randomUUID().toString()).also { active = it }
    }

    fun beginQualification(): Task = synchronized(lock) {
        check(active == null) { "EXECUTION_SESSION_BUSY" }
        Task(UUID.randomUUID().toString()).also { active = it }
    }

    fun checkCurrent(task: Task) = synchronized(lock) {
        if (stopping || active !== task || task.expired()) throw Stopped()
    }

    fun remainingMillis(task: Task): Long = synchronized(lock) {
        checkCurrent(task)
        (checkNotNull(task.deadlineMs) - System.nanoTime() / 1_000_000).coerceAtLeast(0)
    }

    fun <T> step(task: Task, action: () -> T): T {
        checkCurrent(task)
        // Control/status never wait for the SDK lock. Stop remains 'stopping'
        // until the actual current call and its input cleanup have returned.
        return action()
    }

    fun finish(task: Task, status: String, code: String, partial: Boolean = false): NativeExecutionReply = synchronized(lock) {
        require(status in listOf("completed", "failed", "rejected"))
        check(active === task) { "EXECUTION_TASK_CHANGED" }
        val expired = task.expired()
        val terminalStatus = if (expired && status == "completed") "failed" else status
        val terminalCode = if (expired) "EXECUTION_TIMEOUT" else code
        active = null
        reply(task.requestId, terminalStatus, terminalCode).copy(partial = partial || expired && status == "completed")
    }

    fun release(task: Task) = synchronized(lock) {
        check(active === task) { "EXECUTION_TASK_CHANGED" }
        active = null
    }

    fun stop(): NativeSessionStopResult = synchronized(lock) {
        stopping = true
        NativeSessionStopResult(id, when {
            active != null -> "stopping"
            else -> "stopped"
        })
    }

    fun status(): NativeExecutionStatus = synchronized(lock) {
        NativeExecutionStatus(id, when {
            stopping && active == null -> "stopped"
            stopping -> "stopping"
            active != null -> "running"
            else -> "idle"
        }, active?.requestId)
    }

    private fun reply(requestId: String, status: String, code: String) = NativeExecutionReply(requestId, id, status, code)
}
