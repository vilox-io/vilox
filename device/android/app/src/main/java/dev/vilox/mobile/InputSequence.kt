package dev.vilox.mobile

import dev.vilox.mobile.protocol.NativeActInputDiagnostics

internal fun nativeDiagnosticExceptionType(error: Exception): String = error.javaClass.name.take(200)
internal enum class InputFailureOrigin { DOWN_GUARD }

/** An admitted input owns every event and every closing event in its sequence. */
data class TouchPoint(val id: Int, val x: Float, val y: Float)
data class NativeEvent(val kind: String, val action: String, val code: Int = 0, val x: Float = 0f, val y: Float = 0f, val down: Long = 0, val time: Long = 0, val metaState: Int = 0, val scanCode: Int = 0, val repeatCount: Int = 0, val flags: Int = 0, val deviceId: Int = -1, val source: Int = 257, val pointers: List<TouchPoint> = emptyList(), val actionIndex: Int = 0)
interface InputSink {
    /** Read-only admission before ownership or a possible native mutation begins. */
    fun beforeInject(event: NativeEvent) {}
    fun inject(event: NativeEvent): Boolean
    /** SDK result after the owning FSM commits the actual contact state. */
    fun afterInject(event: NativeEvent, accepted: Boolean?, contactOpen: Boolean, failure: Exception?) {}
}
/** One operation's temporary event ownership; nothing is written to disk. */
internal data class InputCompletion(val status: String, val code: String, val partial: Boolean,
    val effect: String = if (partial) "unknown" else if (status == "completed") "applied" else "not_applied",
    val diagnostics: NativeActInputDiagnostics? = null, val failureOrigin: InputFailureOrigin? = null,
    val exceptionType: String? = null, val preflightCode: String? = null)

class InputSequence(private val sink: InputSink, private val checkActive: () -> Unit) {
    private var contact: NativeEvent? = null
    private val keys = linkedMapOf<Int, NativeEvent>()
    private var events = 0
    private var acceptedEvents = 0
    private var mutationsStarted = 0
    private var exceptionType: String? = null
    private var preflightCode: String? = null
    private var completionUnavailable = false
    private var rejectedMutation = false
    private var failed = false
    private var closed = false
    val contactOpen: Boolean get() = contact != null
    var cleanupConfirmed = false
        private set
    var completedTouchContacts = 0
        private set

    private fun recordFailure(error: Exception) {
        if (exceptionType == null) {
            exceptionType = nativeDiagnosticExceptionType(error)
            preflightCode = (error as? NativePreflight.Rejected)?.code?.name
        }
    }

    fun verify(read: () -> Boolean): Boolean {
        check(!closed && contact == null && keys.isEmpty()) { "readback requires closed contacts" }
        checkActive()
        val matches = try { read() } catch (stopped: ExecutionSession.Stopped) { throw stopped }
            catch (aborted: NativeActAbort) { throw aborted } catch (error: Exception) { recordFailure(error); false }
        if (!matches) failed = true
        return matches
    }

    fun perform(action: () -> Boolean): Boolean {
        check(!closed) { "sequence already closed" }
        checkActive()
        mutationsStarted++
        val accepted = try { action() } catch (error: Exception) { recordFailure(error); completionUnavailable = true; throw error }
        events++
        if (accepted) acceptedEvents++
        if (!accepted) { failed = true; rejectedMutation = true }
        return accepted
    }

    fun send(event: NativeEvent): Boolean = sendOwned(event, null)

    /** Timestamp a contact only after its read-only admission has completed. */
    internal fun sendPrepared(proposed: NativeEvent, prepare: () -> NativeEvent): Boolean = sendOwned(proposed, prepare)

    private fun sendOwned(proposed: NativeEvent, prepare: (() -> NativeEvent)?): Boolean {
        check(!closed) { "sequence already closed" }
        checkActive()
        sink.beforeInject(proposed)
        if (prepare != null) checkActive()
        val event = prepare?.invoke() ?: proposed
        if (event.kind == "touch") contact = event
        if (event.kind == "key" && event.action == "down") keys[event.code] = event
        mutationsStarted++
        val accepted = try { injectOwned(event) } catch (error: Exception) { completionUnavailable = true; throw error }
        if (!accepted) { failed = true; rejectedMutation = true }
        return accepted
    }

    private fun injectOwned(event: NativeEvent): Boolean {
        var accepted: Boolean? = null
        var failure: Exception? = null
        try {
            val result = sink.inject(event)
            accepted = result
            if (result) {
                events++
                acceptedEvents++
                if (event.kind == "touch" && event.action in listOf("up", "cancel")) {
                    contact = null
                    if (event.action == "up") completedTouchContacts++
                }
                if (event.kind == "touch" && event.action == "pointerUp")
                    contact = event.copy(action = "move", pointers = event.pointers.filterIndexed { index, _ -> index != event.actionIndex }, actionIndex = 0)
                if (event.kind == "key" && event.action == "up") keys.remove(event.code)
            }
            return result
        } catch (error: Exception) { recordFailure(error); failure = error; throw error }
        finally { sink.afterInject(event, accepted, contactOpen, failure) }
    }

    // Cancellation must still close the contacts and keys from this operation.
    // These closing events deliberately do not ask to admit another SDK step.
    private fun closeContacts(): Boolean {
        var confirmed = true
        contact?.let { active ->
            try {
                if (!injectOwned(active.copy(action = "cancel", time = 0))) confirmed = false
            } catch (error: Exception) { recordFailure(error); confirmed = false }
        }
        for (key in keys.values.toList()) {
            try {
                if (!injectOwned(key.copy(action = "up", repeatCount = 0))) confirmed = false
            } catch (error: Exception) { recordFailure(error); confirmed = false }
        }
        return confirmed && contact == null && keys.isEmpty()
    }

    internal fun run(body: (InputSequence) -> Boolean): InputCompletion {
        check(!closed)
        var returned = false
        var stopped = false
        var aborted: String? = null
        try { returned = body(this) }
        catch (error: ExecutionSession.Stopped) { recordFailure(error); stopped = true }
        catch (error: NativeActAbort) { recordFailure(error); aborted = error.code }
        catch (error: Exception) { recordFailure(error); completionUnavailable = true }
        finally {
            cleanupConfirmed = closeContacts()
            closed = true
        }
        val status = when {
            completionUnavailable || !cleanupConfirmed -> "interrupted"
            stopped && mutationsStarted == 0 -> "rejected"
            stopped || aborted != null || !returned || failed -> "failed"
            else -> "completed"
        }
        val code = when {
            completionUnavailable -> "SDK_COMPLETION_UNAVAILABLE"
            stopped -> "EXECUTION_SESSION_STOPPING"
            aborted != null -> aborted!!
            // An unconfirmed closing event keeps the effect unknown, but
            // must not replace the reason the admitted sequence stopped.
            !cleanupConfirmed -> "SDK_COMPLETION_UNAVAILABLE"
            status == "completed" -> "SDK_COMPLETED"
            else -> "SDK_OR_READBACK_FAILED"
        }
        val effect = when {
            mutationsStarted == 0 -> "not_applied"
            completionUnavailable || !cleanupConfirmed || rejectedMutation -> "unknown"
            // A changed coordinate system after DOWN leaves receiver/effect
            // unknown even when every emitted SDK event completed normally.
            aborted in setOf("INPUT_GEOMETRY_CHANGED", "INPUT_GEOMETRY_UNAVAILABLE") -> "unknown"
            events > 0 -> "applied"
            else -> "unknown"
        }
        val diagnostics = NativeActInputDiagnostics(mutationsStarted.toLong(), acceptedEvents.toLong(),
            contactOpen, keys.isNotEmpty(), completedTouchContacts.toLong(), cleanupConfirmed, status, code, effect)
        return InputCompletion(status, code, status != "completed" && mutationsStarted > 0, effect,
            diagnostics = diagnostics, exceptionType = exceptionType, preflightCode = preflightCode)
    }
}
