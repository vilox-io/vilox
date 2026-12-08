package dev.vilox.lab

import android.app.Activity
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.MotionEvent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.input.pointer.motionEventSpy
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.text.style.TextOverflow
import org.json.JSONArray
import org.json.JSONObject
import java.lang.ref.WeakReference

/** Process state deliberately outlives Activity recreation caused by requestedOrientation. */
class LabRotationState {
    var presented by mutableStateOf(false); private set
    var targetCount by mutableIntStateOf(0); private set
    var neighborCount by mutableIntStateOf(0); private set
    var status by mutableStateOf("{}"); private set
    var journal by mutableStateOf("[]"); private set
    var requestEpoch by mutableIntStateOf(0); private set
    var touchMode by mutableStateOf(false); private set
    private var touchArmed = false
    private var touchSerial = 0
    private var activeTouch = 0
    private var activeTouchTarget = false
    private var activeNativePointerId = -1
    private var activity = WeakReference<Activity>(null)
    private val handler = Handler(Looper.getMainLooper())
    private var episode = 0
    private var phase = "inactive"
    private var requested = "portrait"
    private var actual = "unknown"
    private var width = 0; private var height = 0
    private var layoutEpoch = 0
    private var autoUntil = 0L
    private var closeWhenReady = false
    private val events = ArrayDeque<JSONObject>()
    private var next: Runnable? = null
    private var end: Runnable? = null

    private fun now() = SystemClock.elapsedRealtime()
    private fun record(event: String, error: String? = null, native: MotionEvent? = null) {
        val row = JSONObject().put("event", event).put("processId", LabState.processId).put("episode", episode).put("uptimeMs", now())
            .put("clock", "android.elapsedRealtime.ms").put("touchSequence", activeTouch).put("touchTarget", activeTouchTarget)
            .put("touchMode", touchMode).put("touchArmed", touchArmed)
            .put("requested", requested).put("actual", actual).put("widthPx", width).put("heightPx", height)
            .put("layoutEpoch", layoutEpoch).put("target", targetCount).put("neighbor", neighborCount)
        if (native != null) row.put("nativeEventUptimeMs", native.eventTime).put("nativeEventClock", "android.uptimeMillis.ms")
            .put("nativeAction", native.actionMasked).put("nativePointerId", native.getPointerId(native.actionIndex))
            .put("nativeX", native.rawX).put("nativeY", native.rawY).put("nativeCoordinateSpace", "screen_px")
        if (error != null) row.put("error", error)
        events.addLast(row); while (events.size > 32) events.removeFirst()
        journal = JSONArray(events.toList()).toString()
        status = JSONObject().put("processId", LabState.processId).put("episode", episode).put("phase", phase)
            .put("touchMode", touchMode).put("touchArmed", touchArmed).put("touchSequence", activeTouch)
            .put("requested", requested).put("actual", actual).put("widthPx", width).put("heightPx", height)
            .put("layoutEpoch", layoutEpoch).put("autoUntilUptimeMs", autoUntil).put("error", error ?: JSONObject.NULL).toString()
    }
    fun attach(owner: Activity) { activity = WeakReference(owner); if (presented) record("activity_attached") }
    fun detach(owner: Activity) { if (activity.get() === owner) activity.clear() }
    private fun stopAuto() {
        next?.let(handler::removeCallbacks); end?.let(handler::removeCallbacks)
        next = null; end = null; autoUntil = 0
    }
    fun open() { presented = true; phase = "observing"; record("opened") }
    fun invalidate() { presented = true; stopAuto(); phase = "invalid"; record("process_state_lost") }
    fun arm(direction: String, alternating: Boolean = false) {
        stopAuto(); touchMode = false; touchArmed = false; episode++; closeWhenReady = false
        if (alternating) {
            autoUntil = now() + 8000
            val token = episode
            end = Runnable { if (episode == token) { stopAuto(); if (phase == "ready" || phase == "alternating") phase = "complete"; record("alternate_finished") } }.also { handler.postDelayed(it, 8000) }
        }
        request(direction)
    }
    fun armTouch() {
        if (activeTouch != 0 || phase != "ready" || actual != requested) { record("touch_arm_rejected", "No stable layout or previous touch unresolved"); return }
        stopAuto(); episode++; closeWhenReady = false; touchMode = true; touchArmed = true
        record("touch_armed") // No orientation request and no actionability deadline change.
    }
    fun touch(target: Boolean, event: MotionEvent) {
        if (!touchMode || event.actionMasked == MotionEvent.ACTION_MOVE) return
        if (event.actionMasked == MotionEvent.ACTION_DOWN) {
            if (activeTouch != 0) { record("touch_overlap_unresolved", native = event); return }
            activeTouch = ++touchSerial; activeTouchTarget = target; activeNativePointerId = event.getPointerId(event.actionIndex)
            record(if (target) "target_touch_down" else "neighbor_touch_down", native = event)
            if (target && touchArmed && event.pointerCount == 1) {
                touchArmed = false
                request(if (actual == "portrait") "landscape" else "portrait")
            }
        } else if (event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL) {
            if (activeTouch == 0 || activeTouchTarget != target || activeNativePointerId != event.getPointerId(event.actionIndex)) {
                record("touch_terminal_unmatched", native = event); return
            }
            record(if (event.actionMasked == MotionEvent.ACTION_UP) "touch_up" else "touch_cancel", native = event)
            activeTouch = 0
        } else { touchArmed = false; record("touch_additional_pointer", native = event) }
    }
    fun touchObserverDetached(target: Boolean) {
        if (touchMode && activeTouch != 0 && activeTouchTarget == target) record("touch_observer_detached_unknown")
    }
    private fun request(direction: String) {
        requested = direction; phase = "rotating"; requestEpoch++; record("orientation_requested")
        val owner = activity.get()
        if (owner == null) { stopAuto(); phase = "invalid"; record("request_failed", "No owning Activity"); return }
        try {
            owner.requestedOrientation = if (direction == "landscape") ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE else ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
            owner.window.decorView.requestLayout()
        } catch (e: Exception) { stopAuto(); phase = "invalid"; record("request_failed", e.toString()) }
    }
    // Called by the fixture's actual Compose layout, after its target/neighbor positions are laid out.
    fun layout(token: Int, landscape: Boolean, rootWidth: Int, rootHeight: Int) {
        if (token != requestEpoch) return
        val owner = activity.get() ?: return
        val decor = owner.window.decorView
        if (rootWidth <= 0 || rootHeight <= 0 || decor.width <= 0 || decor.height <= 0) return
        val observed = if (landscape) "landscape" else "portrait"
        if ((decor.width > decor.height) != landscape) return
        if (phase != "rotating" && phase != "observing" && actual == observed && width == decor.width && height == decor.height) return
        val orientationChanged = actual != observed
        actual = observed; width = decor.width; height = decor.height; layoutEpoch++
        if (orientationChanged) record("orientation_observed")
        if (phase == "invalid") { record("layout_after_invalid"); return }
        if (phase == "rotating" && actual != requested) { record("layout_pending"); return }
        val wasRotating = phase == "rotating"
        phase = if (autoUntil > 0) "alternating" else "ready"
        record("layout_confirmed")
        if (closeWhenReady && actual == "portrait") { presented = false; closeWhenReady = false; phase = "inactive"; record("closed"); return }
        if (wasRotating && autoUntil > now()) {
            val token = episode
            next = Runnable { if (episode == token && autoUntil > now()) request(if (actual == "portrait") "landscape" else "portrait") }
                .also { handler.postDelayed(it, 250) }
        }
    }
    fun tap(target: Boolean) { stopAuto(); if (target) targetCount++ else neighborCount++; if (phase == "alternating") phase = "complete"; record(if (target) "target_tapped" else "neighbor_tapped") }
    fun reset(close: Boolean = false) { stopAuto(); touchArmed = false; touchMode = false; activeTouch = 0; episode++; if (!close) { targetCount = 0; neighborCount = 0 }; closeWhenReady = close; record(if (close) "close_requested" else "reset"); request("portrait") }
    fun leave() { if (!presented) return; stopAuto(); closeWhenReady = false; request("portrait"); presented = false; phase = "inactive"; record("route_left") }
}

@Composable
fun RotationFixtureScreen(state: LabRotationState) {
    val landscape = LocalConfiguration.current.orientation == Configuration.ORIENTATION_LANDSCAPE
    val token = state.requestEpoch
    Box(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.surface).padding(8.dp)) {
        if (landscape) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                key(if (state.touchMode) -1 else token) { RotationTargetPanel(state, landscape, token) }
                RotationControls(state, landscape, Modifier.weight(1f))
            }
        } else {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                key(if (state.touchMode) -1 else token) { RotationTargetPanel(state, landscape, token) }
                RotationControls(state, landscape, Modifier.fillMaxWidth())
            }
        }
    }
}

@Composable
@OptIn(ExperimentalComposeUiApi::class)
private fun RotationTargetPanel(state: LabRotationState, landscape: Boolean, token: Int) {
    DisposableEffect(state) { onDispose { state.touchObserverDetached(true); state.touchObserverDetached(false) } }
    Column(Modifier.width(300.dp).onGloballyPositioned {
        state.layout(token, landscape, it.size.width, it.size.height)
    }, verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Box(Modifier.width(300.dp).height(160.dp).id("lab-rotation-zone")) {
            Button({ state.tap(true) }, Modifier.offset(x = if (landscape) 160.dp else 0.dp).width(140.dp).height(144.dp).id("lab-rotation-target").motionEventSpy { state.touch(true, it) }) { Text("Target") }
            Button({ state.tap(false) }, Modifier.offset(x = if (landscape) 0.dp else 160.dp).width(140.dp).height(144.dp).id("lab-rotation-neighbor").motionEventSpy { state.touch(false, it) }) { Text("Neighbor") }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Target taps: ${state.targetCount}", Modifier.id("lab-rotation-target-count"), fontSize = 12.sp, maxLines = 1)
            Text("Neighbor taps: ${state.neighborCount}", Modifier.id("lab-rotation-neighbor-count"), fontSize = 12.sp, maxLines = 1)
        }
        // Ellipsis affects paint only. Compose semantics retains the entire original JSON text.
        Text(state.status, Modifier.fillMaxWidth().id("lab-rotation-status"), fontSize = 10.sp, lineHeight = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
        Text(state.journal, Modifier.fillMaxWidth().id("lab-rotation-journal"), fontSize = 10.sp, lineHeight = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
private fun RotationControls(state: LabRotationState, landscape: Boolean, modifier: Modifier) {
    Column(modifier, verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            Button({ state.arm("landscape") }, Modifier.weight(1f).id("lab-rotation-arm-landscape"), contentPadding = PaddingValues(8.dp)) { Text("Rotate landscape", fontSize = 12.sp, maxLines = 1) }
            Button({ state.arm("portrait") }, Modifier.weight(1f).id("lab-rotation-arm-portrait"), contentPadding = PaddingValues(8.dp)) { Text("Rotate portrait", fontSize = 12.sp, maxLines = 1) }
        }
        Button({ state.arm(if (landscape) "portrait" else "landscape", true) }, Modifier.fillMaxWidth().id("lab-rotation-alternate")) { Text("Alternate for 8s", fontSize = 12.sp) }
        Button({ state.armTouch() }, Modifier.fillMaxWidth().id("lab-rotation-touch-arm")) { Text("Rotate on target DOWN", fontSize = 12.sp) }
        Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            Button({ state.reset() }, Modifier.weight(1f).id("lab-rotation-reset"), contentPadding = PaddingValues(8.dp)) { Text("Reset portrait", fontSize = 12.sp, maxLines = 1) }
            Button({ state.reset(true) }, Modifier.weight(1f).id("lab-rotation-close"), contentPadding = PaddingValues(8.dp)) { Text("Close rotation fixture", fontSize = 12.sp, maxLines = 1) }
        }
    }
}
