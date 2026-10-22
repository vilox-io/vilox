package dev.vilox.mobile

/** An admitted input owns every event and every closing event in its sequence. */
data class TouchPoint(val id: Int, val x: Float, val y: Float)
data class NativeEvent(val kind: String, val action: String, val code: Int = 0, val x: Float = 0f, val y: Float = 0f, val down: Long = 0, val time: Long = 0, val metaState: Int = 0, val scanCode: Int = 0, val repeatCount: Int = 0, val flags: Int = 0, val deviceId: Int = -1, val source: Int = 257, val pointers: List<TouchPoint> = emptyList(), val actionIndex: Int = 0)
interface InputSink { fun inject(event: NativeEvent): Boolean }
/** Proven dispatch rejection, raised only before handing an event to the SDK. */
class SequenceFenced : IllegalStateException("fence advanced before native step")
interface SequenceLedger {
    fun progress(events: Int, activeContact: Boolean)
    fun settled(success: Boolean, events: Int)
    fun fenced(events: Int) { settled(false, events) }
    fun dispatch(events: Int, activeContact: Boolean, action: () -> Boolean): Boolean {
        progress(events, activeContact)
        return action()
    }
}

/** No platform calls or persistence policy live in the executor's operation switch. */
class InputSequence(private val sink: InputSink, private val ledger: SequenceLedger) {
    private var contact: NativeEvent? = null
    private val keys = linkedMapOf<Int, NativeEvent>()
    private var events = 0
    private var uncertain = false
    private var failed = false
    private var closed = false

    /** Readback has no native mutation. Failure here cannot turn a fully
     * acknowledged, contact-free dispatch into an unknown native call. */
    fun verify(read: () -> Boolean): Boolean {
        check(!closed && contact == null && keys.isEmpty()) { "readback requires closed contacts" }
        val matches = try { read() } catch (fence: SequenceFenced) { throw fence } catch (_: Exception) { false }
        if (!matches) failed = true
        return matches
    }

    /** One completed, non-contact native operation, under the original admission. */
    fun perform(action: () -> Boolean): Boolean {
        check(!closed) { "sequence already closed" }
        val accepted = ledger.dispatch(events, contact != null) {
            try { action() } catch (error: Exception) { uncertain = true; throw error }
        }
        // Even a completed operation with a failed readback may have changed the App.
        events++
        if (!accepted) failed = true
        ledger.progress(events, contact != null)
        return accepted
    }

    fun send(event: NativeEvent): Boolean {
        check(!closed) { "sequence already closed" }
        // The original admission already owns cleanup. Progress must precede each business event.
        val accepted = ledger.dispatch(events, contact != null || event.kind == "touch" && event.action == "down") {
            if (event.kind == "touch") contact = event
            if (event.kind == "key" && event.action == "down") keys[event.code] = event
            try { sink.inject(event) } catch (error: Exception) { uncertain = true; throw error }
        }
        if (accepted) {
            events++
            if (event.kind == "touch" && event.action in listOf("up", "cancel")) contact = null
            if (event.kind == "touch" && event.action == "pointerUp")
                contact = event.copy(action = "move", pointers = event.pointers.filterIndexed { index, _ -> index != event.actionIndex }, actionIndex = 0)
            if (event.kind == "key" && event.action == "up") keys.remove(event.code)
        } else failed = true
        ledger.progress(events, contact != null)
        return accepted
    }

    /** Always attempts to close the original contacts, including when progress writes failed. */
    private fun closeContacts(): Boolean {
        var confirmed = true
        contact?.let { active ->
            try {
                if (sink.inject(active.copy(action = "cancel"))) { contact = null; events++ }
                else confirmed = false
            } catch (_: Exception) { confirmed = false }
        }
        for (key in keys.values.toList()) {
            try {
                if (sink.inject(key.copy(action = "up", repeatCount = 0))) { keys.remove(key.code); events++ }
                else confirmed = false
            } catch (_: Exception) { confirmed = false }
        }
        return confirmed && contact == null && keys.isEmpty()
    }

    fun run(body: (InputSequence) -> Boolean): Boolean {
        check(!closed)
        var returned = false
        var fenced = false
        try { returned = body(this) }
        catch (_: SequenceFenced) { fenced = true; failed = true }
        catch (_: Exception) { uncertain = true }
        finally {
            val contactsClosed = closeContacts()
            closed = true
            if (!contactsClosed) uncertain = true
        }
        // An exception can leave the original API's completion unknown even if cleanup returned.
        if (uncertain) return false
        return try {
            ledger.progress(events, false)
            if (fenced) ledger.fenced(events) else ledger.settled(returned && !failed, events)
            true
        } catch (_: Exception) { false }
    }
}
