package dev.vela.demo.compose

import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.atomic.AtomicReference
import kotlin.math.max
import kotlin.math.min

internal data class FixtureRow(
    val id: String,
    val text: String,
    val generation: Int?,
    val placeholder: Boolean,
    val revision: Int,
)

internal data class PixelRect(val left: Float, val top: Float, val width: Float, val height: Float) {
    val right: Float get() = left + width
    val bottom: Float get() = top + height
}

/** Immutable JSON strings are published atomically; provider reads never enter the UI state. */
internal object TruthSnapshotStore {
    private val snapshot = AtomicReference(
        JSONObject()
            .put("protocol", "vela.compose.truth.v1")
            .put("appId", "dev.vela.demo.compose")
            .put("phase", "not-started")
            .toString(),
    )

    fun publish(immutableJson: String) {
        snapshot.set(immutableJson)
    }

    fun read(): String = snapshot.get()
}

/** Activity-local source of truth. It is only mutated from Compose callbacks on the main thread. */
internal class FixtureState(val activityInstanceId: String) {
    private val activityStartedElapsedNanos = SystemClock.elapsedRealtimeNanos()
    private val activityStartedWallMillis = System.currentTimeMillis()
    private val actualRows = LinkedHashMap<String, ActualRow>()
    private val mainHandler = Handler(Looper.getMainLooper())
    private var layoutObservationSequence = 0L
    private var viewport: PixelRect? = null
    private var replacementJob: Job? = null
    private var phase by mutableStateOf("initial-render")
    private var rows by mutableStateOf(makeReadyRows(INITIAL_IDS, epoch = 1, generation = 0, revision = 0))
    private var rowIds by mutableStateOf(INITIAL_IDS)
    private var dialogRequested by mutableStateOf(false)
    private var dialogComposed = false
    private var dialogComposedAtElapsedNanos: Long? = null
    private var dialogDisposedAtElapsedNanos: Long? = null
    private var epoch by mutableIntStateOf(1)
    private var dataRevision by mutableIntStateOf(0)
    private var generationSequence = 0
    private var scheduledGeneration = 0
    private var currentDatasetGeneration = 0
    private var committedGeneration: Int? = null
    private var committedEpoch: Int? = null
    private var committedDataRevision: Int? = null
    private var generationScheduledAtElapsedNanos = activityStartedElapsedNanos
    private var dataRevisionScheduledAtElapsedNanos = activityStartedElapsedNanos
    private var rowsAppliedAtElapsedNanos = activityStartedElapsedNanos
    private var lastCompositionApplied: CompositionObservation? = null
    private var lastFrameObservation: FrameObservation? = null
    private var lastRenderCommit: RenderCommit? = null
    private var pendingMove: MoveExpectation? = null
    private var pendingRemoveId: String? = null
    private var clickCount = 0L
    private var mutationCount = 0L
    private var lastAction = "activity-created"
    private var lastActionElapsedNanos = activityStartedElapsedNanos
    private var lastActionWallMillis = activityStartedWallMillis
    private var lastDisposedRow: DisposedRow? = null
    private val visibleIdsEver = LinkedHashSet<String>()

    val visibleEpoch: Int get() = epoch
    val visiblePhase: String get() = phase
    val visibleCommittedGeneration: Int? get() = committedGeneration
    val visibleRows: List<FixtureRow> get() = rows
    val visibleDataRevision: Int get() = dataRevision
    val shouldShowDialog: Boolean get() = dialogRequested

    init {
        publish("activity-created")
    }

    fun replace(scope: CoroutineScope) {
        checkMainThread()
        replacementJob?.cancel()
        val targetGeneration = ++generationSequence
        scheduledGeneration = targetGeneration
        generationScheduledAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
        pendingMove = null
        pendingRemoveId = null
        phase = "loading"
        recordAction("replace", countsAsClick = true, mutates = true)
        replaceRows(
            newRows = makePlaceholderRows(rowIds, epoch, revision = dataRevision + 1),
            nextPhase = "loading",
        )
        publish("replacement-loading")
        replacementJob = scope.launch {
            delay(REPLACEMENT_DELAY_MS)
            if (scheduledGeneration != targetGeneration || phase != "loading") return@launch
            currentDatasetGeneration = targetGeneration
            phase = "render-pending"
            replaceRows(
                newRows = makeReadyRows(rowIds, epoch, targetGeneration, revision = dataRevision + 1),
                nextPhase = "render-pending",
            )
            rowsAppliedAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
            publish("replacement-data-applied")
        }
    }

    fun reset() {
        checkMainThread()
        replacementJob?.cancel()
        replacementJob = null
        epoch += 1
        val targetGeneration = ++generationSequence
        scheduledGeneration = targetGeneration
        currentDatasetGeneration = targetGeneration
        generationScheduledAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
        rowIds = INITIAL_IDS
        pendingMove = null
        pendingRemoveId = null
        dialogRequested = false
        phase = "render-pending"
        recordAction("reset", countsAsClick = true, mutates = true)
        replaceRows(
            newRows = makeReadyRows(rowIds, epoch, targetGeneration, revision = dataRevision + 1),
            nextPhase = "render-pending",
        )
        rowsAppliedAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
        publish("reset-data-applied")
    }

    fun removeTarget() {
        checkMainThread()
        val before = rowIds
        val after = before.filterNot { it == REMOVE_ROW_ID }
        val didRemove = after.size != before.size
        recordAction("remove:$REMOVE_ROW_ID", countsAsClick = true, mutates = didRemove)
        if (didRemove) {
            rowIds = after
            pendingRemoveId = REMOVE_ROW_ID
            pendingMove = null
            val nextPhase = if (phase == "loading") "loading" else "render-pending"
            phase = nextPhase
            replaceRows(
                newRows = if (nextPhase == "loading") {
                    makePlaceholderRows(after, epoch, revision = dataRevision + 1)
                } else {
                    makeReadyRows(after, epoch, currentDatasetGeneration, revision = dataRevision + 1)
                },
                nextPhase = nextPhase,
            )
        }
        publish(if (didRemove) "row-removed" else "remove-target-absent")
    }

    fun moveTarget() {
        checkMainThread()
        val before = rowIds
        val from = before.indexOf(MOVE_ROW_ID)
        if (from < 0 || before.size < 2) {
            recordAction("move:$MOVE_ROW_ID", countsAsClick = true, mutates = false)
            publish("move-target-absent")
            return
        }
        val oldTop = actualRows[MOVE_ROW_ID]?.bounds?.top
        val destination = if (from == 1) min(MOVE_DESTINATION_INDEX, before.lastIndex) else 1
        val after = before.toMutableList().apply {
            removeAt(from)
            add(destination.coerceIn(0, size), MOVE_ROW_ID)
        }
        recordAction("move:$MOVE_ROW_ID", countsAsClick = true, mutates = true)
        rowIds = after
        pendingRemoveId = null
        pendingMove = null
        val nextPhase = if (phase == "loading") "loading" else "render-pending"
        phase = nextPhase
        replaceRows(
            newRows = if (nextPhase == "loading") {
                makePlaceholderRows(after, epoch, revision = dataRevision + 1)
            } else {
                makeReadyRows(after, epoch, currentDatasetGeneration, revision = dataRevision + 1)
            },
            nextPhase = nextPhase,
        )
        pendingMove = MoveExpectation(MOVE_ROW_ID, oldTop, dataRevision)
        publish("row-moved")
    }

    fun openDialog() {
        checkMainThread()
        val changed = !dialogRequested
        recordAction("dialog-open", countsAsClick = true, mutates = changed)
        dialogRequested = true
        publish("dialog-open-requested")
    }

    fun closeDialog(fromButton: Boolean) {
        checkMainThread()
        val changed = dialogRequested || dialogComposed
        recordAction("dialog-close", countsAsClick = fromButton, mutates = changed)
        dialogRequested = false
        publish("dialog-close-requested")
    }

    fun onDialogComposed() {
        checkMainThread()
        if (!dialogComposed) {
            dialogComposed = true
            dialogComposedAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
            dialogDisposedAtElapsedNanos = null
            publish("dialog-composed")
        }
    }

    fun onDialogDisposed() {
        checkMainThread()
        if (dialogComposed) {
            dialogComposed = false
            dialogDisposedAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
            publish("dialog-disposed")
        }
    }

    fun onCompositionApplied(revision: Int) {
        checkMainThread()
        if (revision < (lastCompositionApplied?.revision ?: -1)) return
        lastCompositionApplied = CompositionObservation(
            revision = revision,
            elapsedNanos = SystemClock.elapsedRealtimeNanos(),
            wallMillis = System.currentTimeMillis(),
        )
        if (!tryCommitDrawnRevision(revision)) publish("composition-applied")
    }

    fun onRowComposed(row: FixtureRow) {
        checkMainThread()
        val previous = actualRows[row.id]
        if (previous != null && row.revision < previous.row.revision) return
        if (previous?.row == row && previous.composed) return
        val now = SystemClock.elapsedRealtimeNanos()
        actualRows[row.id] = ActualRow(
            row = row,
            bounds = previous?.bounds,
            layoutRevision = null,
            layoutSequence = null,
            layoutObservedElapsedNanos = null,
            drawRevision = null,
            drawLayoutRevision = null,
            drawLayoutSequence = null,
            drawObservedElapsedNanos = null,
            composed = true,
            composedObservedElapsedNanos = now,
        )
        if (!tryCommitDrawnRevision(dataRevision)) publish("row-composed")
    }

    fun onRowPositioned(row: FixtureRow, bounds: PixelRect) {
        checkMainThread()
        val previous = actualRows[row.id]
        if (previous != null && row.revision < previous.row.revision) return
        val now = SystemClock.elapsedRealtimeNanos()
        actualRows[row.id] = ActualRow(
            row = row,
            bounds = bounds,
            layoutRevision = row.revision,
            layoutSequence = ++layoutObservationSequence,
            layoutObservedElapsedNanos = now,
            drawRevision = null,
            drawLayoutRevision = null,
            drawLayoutSequence = null,
            drawObservedElapsedNanos = null,
            composed = true,
            composedObservedElapsedNanos = previous?.composedObservedElapsedNanos ?: now,
        )
        val clipped = clip(bounds, viewport)
        if (clipped != null) visibleIdsEver.add(row.id)
        if (!tryCommitDrawnRevision(dataRevision)) publish("row-positioned")
    }

    /** Queue draw evidence after drawContent; the snapshot and readiness evaluation stay on main. */
    fun onRowDrawn(row: FixtureRow) {
        val drawnAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
        mainHandler.post { recordRowDrawn(row, drawnAtElapsedNanos) }
    }

    private fun recordRowDrawn(row: FixtureRow, drawnAtElapsedNanos: Long) {
        checkMainThread()
        val previous = actualRows[row.id] ?: return
        if (!previous.composed || previous.row != row) return
        val layoutRevision = previous.layoutRevision ?: return
        val layoutSequence = previous.layoutSequence ?: return
        val layoutObservedAt = previous.layoutObservedElapsedNanos ?: return
        // A queued draw callback cannot certify geometry laid out after that draw completed.
        if (layoutObservedAt > drawnAtElapsedNanos) return
        if (previous.drawRevision == row.revision &&
            previous.drawLayoutRevision == layoutRevision &&
            previous.drawLayoutSequence == layoutSequence
        ) return
        actualRows[row.id] = previous.copy(
            drawRevision = row.revision,
            drawLayoutRevision = layoutRevision,
            drawLayoutSequence = layoutSequence,
            drawObservedElapsedNanos = drawnAtElapsedNanos,
        )
        if (!tryCommitDrawnRevision(dataRevision)) publish("row-draw-completed")
    }

    fun onRowDisposed(id: String) {
        checkMainThread()
        if (actualRows.remove(id) != null) {
            lastDisposedRow = DisposedRow(id, dataRevision, SystemClock.elapsedRealtimeNanos())
            if (!tryCommitDrawnRevision(dataRevision)) publish("row-disposed")
        }
    }

    fun onListViewportPositioned(bounds: PixelRect) {
        checkMainThread()
        viewport = bounds
        actualRows.values.forEach { record ->
            if (record.bounds != null && clip(record.bounds, bounds) != null) visibleIdsEver.add(record.row.id)
        }
        if (!tryCommitDrawnRevision(dataRevision)) publish("list-viewport-positioned")
    }

    /** Frame-clock time is descriptive only; it never proves that any row was drawn. */
    fun onPostCompositionFrame(revision: Int, frameTimeNanos: Long) {
        checkMainThread()
        if (revision != dataRevision || phase == "loading") return
        lastFrameObservation = FrameObservation(revision, frameTimeNanos, SystemClock.elapsedRealtimeNanos())
        if (!tryCommitDrawnRevision(revision)) publish("frame-clock-observed")
    }

    /** Commit once per data revision, only after every geometrically visible active row has current draw evidence. */
    private fun tryCommitDrawnRevision(revision: Int): Boolean {
        checkMainThread()
        if (revision != dataRevision || phase == "loading") return false
        if (committedDataRevision == revision || lastRenderCommit?.revision == revision) return false
        if (lastCompositionApplied?.revision != revision || viewport == null) return false
        if (rows.isEmpty() || rows.any { it.placeholder || it.revision != revision }) return false

        // Include stale active rows with visible old geometry: they must block readiness, not disappear
        // from the candidate set merely because their composition/layout has not caught up yet.
        val geometricallyVisible = actualRows.values.filter { record ->
            record.composed && record.bounds?.let { clip(it, viewport) != null } == true
        }
        if (geometricallyVisible.isEmpty()) return false

        val intendedById = rows.associateBy { it.id }
        if (geometricallyVisible.any { record ->
                val intended = intendedById[record.row.id]
                intended == null || record.row != intended ||
                    record.layoutRevision != revision || record.layoutSequence == null ||
                    record.layoutObservedElapsedNanos == null ||
                    record.drawRevision != revision || record.drawLayoutRevision != record.layoutRevision ||
                    record.drawLayoutSequence != record.layoutSequence ||
                    record.drawObservedElapsedNanos == null ||
                    record.drawObservedElapsedNanos < record.layoutObservedElapsedNanos
            }
        ) return false

        val movement = pendingMove
        if (movement != null && movement.revision == revision) {
            val moved = actualRows[movement.id] ?: return false
            if (moved.row != intendedById[movement.id] || moved.layoutRevision != revision) return false
            val oldTop = movement.oldTop
            if (oldTop != null && moved.bounds != null && kotlin.math.abs(moved.bounds.top - oldTop) < 1f) return false
        }
        val removedId = pendingRemoveId
        if (removedId != null && rowIds.none { it == removedId } && actualRows.containsKey(removedId)) return false

        val now = SystemClock.elapsedRealtimeNanos()
        val visibleRows = geometricallyVisible
            .sortedWith(compareBy<ActualRow> { it.bounds?.top ?: Float.MAX_VALUE }.thenBy { it.row.id })
        val visibleIds = visibleRows.map { it.row.id }
        val drawCompletedAt = visibleRows.mapNotNull { it.drawObservedElapsedNanos }.maxOrNull() ?: now
        committedGeneration = currentDatasetGeneration
        committedEpoch = epoch
        committedDataRevision = revision
        phase = "ready"
        lastRenderCommit = RenderCommit(
            epoch = epoch,
            generation = currentDatasetGeneration,
            revision = revision,
            frameTimeNanos = lastFrameObservation?.takeIf { it.revision == revision }?.frameTimeNanos,
            elapsedNanos = now,
            wallMillis = System.currentTimeMillis(),
            elapsedFromGenerationScheduleMs = (now - generationScheduledAtElapsedNanos) / 1_000_000.0,
            elapsedFromDataScheduleMs = (now - dataRevisionScheduledAtElapsedNanos) / 1_000_000.0,
            elapsedFromRowsAppliedMs = (now - rowsAppliedAtElapsedNanos) / 1_000_000.0,
            visibleRowIds = visibleIds,
            drawCompletedAtElapsedNanos = drawCompletedAt,
            visibleRowDraws = visibleRows.map { record ->
                RowDrawEvidence(
                    id = record.row.id,
                    dataRevision = record.row.revision,
                    layoutRevision = record.layoutRevision!!,
                    layoutSequence = record.layoutSequence!!,
                    drawRevision = record.drawRevision!!,
                    drawObservedElapsedNanos = record.drawObservedElapsedNanos!!,
                )
            },
        )
        pendingMove = null
        pendingRemoveId = null
        publish("render-committed")
        return true
    }

    private fun replaceRows(newRows: List<FixtureRow>, nextPhase: String) {
        dataRevision += 1
        val revision = dataRevision
        rows = newRows.map { it.copy(revision = revision) }
        phase = nextPhase
        dataRevisionScheduledAtElapsedNanos = SystemClock.elapsedRealtimeNanos()
    }

    private fun recordAction(action: String, countsAsClick: Boolean, mutates: Boolean) {
        val now = SystemClock.elapsedRealtimeNanos()
        if (countsAsClick) clickCount += 1
        if (mutates) mutationCount += 1
        lastAction = action
        lastActionElapsedNanos = now
        lastActionWallMillis = System.currentTimeMillis()
    }

    private fun publish(reason: String) {
        checkMainThread()
        TruthSnapshotStore.publish(buildSnapshot(reason).toString())
    }

    private fun buildSnapshot(reason: String): JSONObject {
        val now = SystemClock.elapsedRealtimeNanos()
        val actual = actualRows.values
            .filter { it.composed }
            .sortedWith(compareBy<ActualRow> { it.bounds?.top ?: Float.MAX_VALUE }.thenBy { it.row.id })
        val visible = actual.filter { record -> record.bounds?.let { clip(it, viewport) != null } == true }
        val intendedJson = JSONArray().apply {
            rows.forEachIndexed { index, row ->
                put(
                    JSONObject()
                        .put("index", index)
                        .put("id", row.id)
                        .put("text", row.text)
                        .put("generation", row.generation ?: JSONObject.NULL)
                        .put("placeholder", row.placeholder)
                        .put("dataRevision", row.revision),
                )
            }
        }
        val snapshot = JSONObject()
            .put("protocol", "vela.compose.truth.v1")
            .put("appId", "dev.vela.demo.compose")
            .put("activityInstanceId", activityInstanceId)
            .put("activityStartedWallClockEpochMillis", activityStartedWallMillis)
            .put("activityStartedElapsedRealtimeNanos", activityStartedElapsedNanos)
            .put("epoch", epoch)
            .put("generationSequence", generationSequence)
            .put("scheduledGeneration", scheduledGeneration)
            .put("intendedGeneration", currentDatasetGeneration)
            .put("committedGeneration", committedGeneration ?: JSONObject.NULL)
            .put("committedEpoch", committedEpoch ?: JSONObject.NULL)
            .put("dataRevision", dataRevision)
            .put("committedDataRevision", committedDataRevision ?: JSONObject.NULL)
            .put("phase", phase)
            .put("lastPublishReason", reason)
            .put("snapshotPublishedElapsedRealtimeNanos", now)
            .put("coordinateSpace", "compose-root-local-pixels; origin is the top-left of the Activity's Compose root")
            .put(
                "visibilityDefinition",
                "geometricallyVisible is positive-area intersection with the LazyColumn viewport only; it does not infer accessibility visibility or account for Dialog/system-window occlusion",
            )
            .put(
                "drawEvidenceDefinition",
                "row drawWithContent callback completed after drawContent; proves Compose draw callback completion only, not pixels presented by SurfaceFlinger",
            )
            .put("intendedRows", intendedJson)
            .put("listViewport", rectJson(viewport))
            .put("actualComposedRows", JSONArray().apply { actual.forEach { put(actualRowJson(it)) } })
            .put("visibleRows", JSONArray().apply { visible.forEach { put(actualRowJson(it)) } })
            .put(
                "dialog",
                JSONObject()
                    .put("requested", dialogRequested)
                    .put("composed", dialogComposed)
                    .put("open", dialogComposed)
                    .put("title", if (dialogComposed) "Freshness fixture dialog — epoch $epoch" else JSONObject.NULL)
                    .put("composedAtElapsedRealtimeNanos", dialogComposedAtElapsedNanos ?: JSONObject.NULL)
                    .put("disposedAtElapsedRealtimeNanos", dialogDisposedAtElapsedNanos ?: JSONObject.NULL),
            )
            .put(
                "interaction",
                JSONObject()
                    .put("clickCount", clickCount)
                    .put("mutationCount", mutationCount)
                    .put("lastAction", lastAction)
                    .put("lastActionElapsedRealtimeNanos", lastActionElapsedNanos)
                    .put("lastActionWallClockEpochMillis", lastActionWallMillis)
                    .put("visibleRowIdsEver", JSONArray(visibleIdsEver.toList())),
            )
            .put("lastCompositionApplied", compositionJson(lastCompositionApplied))
            .put("lastFrameClockObservation", frameObservationJson(lastFrameObservation))
            .put("lastRenderCommit", renderCommitJson(lastRenderCommit))
            .put(
                "timing",
                JSONObject()
                    .put("generationScheduledAtElapsedRealtimeNanos", generationScheduledAtElapsedNanos)
                    .put("dataRevisionScheduledAtElapsedRealtimeNanos", dataRevisionScheduledAtElapsedNanos)
                    .put("rowsAppliedAtElapsedRealtimeNanos", rowsAppliedAtElapsedNanos)
                    .put("latestElapsedRealtimeNanos", now),
            )
        lastDisposedRow?.let {
            snapshot.put(
                "lastDisposedRow",
                JSONObject()
                    .put("id", it.id)
                    .put("observedDataRevision", it.revision)
                    .put("elapsedRealtimeNanos", it.elapsedNanos),
            )
        }
        return snapshot
    }

    private fun actualRowJson(record: ActualRow): JSONObject {
        val bounds = record.bounds
        val clipped = clip(bounds, viewport)
        val area = if (bounds == null) 0.0 else bounds.width.toDouble() * bounds.height.toDouble()
        val clippedArea = if (clipped == null) 0.0 else clipped.width.toDouble() * clipped.height.toDouble()
        return JSONObject()
            .put("id", record.row.id)
            .put("text", record.row.text)
            .put("generation", record.row.generation ?: JSONObject.NULL)
            .put("placeholder", record.row.placeholder)
            .put("dataRevision", record.row.revision)
            .put("composed", record.composed)
            .put("layoutRevision", record.layoutRevision ?: JSONObject.NULL)
            .put("boundsInComposeRootPx", rectJson(bounds))
            .put("clippedBoundsInListViewportPx", rectJson(clipped))
            .put("geometricallyVisibleWithinListViewport", clipped != null)
            .put("visibleFractionWithinListViewport", if (area > 0) clippedArea / area else 0.0)
            .put("compositionObservedElapsedRealtimeNanos", record.composedObservedElapsedNanos)
            .put("layoutSequence", record.layoutSequence ?: JSONObject.NULL)
            .put("layoutObservedElapsedRealtimeNanos", record.layoutObservedElapsedNanos ?: JSONObject.NULL)
            .put("drawRevision", record.drawRevision ?: JSONObject.NULL)
            .put("drawLayoutRevision", record.drawLayoutRevision ?: JSONObject.NULL)
            .put("drawLayoutSequence", record.drawLayoutSequence ?: JSONObject.NULL)
            .put("drawObservedElapsedRealtimeNanos", record.drawObservedElapsedNanos ?: JSONObject.NULL)
    }

    private fun rectJson(rect: PixelRect?): Any = if (rect == null) {
        JSONObject.NULL
    } else {
        JSONObject()
            .put("x", rect.left.toDouble())
            .put("y", rect.top.toDouble())
            .put("width", rect.width.toDouble())
            .put("height", rect.height.toDouble())
            .put("right", rect.right.toDouble())
            .put("bottom", rect.bottom.toDouble())
    }

    private fun compositionJson(observation: CompositionObservation?): Any =
        if (observation == null) JSONObject.NULL else JSONObject()
            .put("dataRevision", observation.revision)
            .put("elapsedRealtimeNanos", observation.elapsedNanos)
            .put("wallClockEpochMillis", observation.wallMillis)

    private fun frameObservationJson(observation: FrameObservation?): Any =
        if (observation == null) JSONObject.NULL else JSONObject()
            .put("dataRevision", observation.revision)
            .put("frameTimeNanos", observation.frameTimeNanos)
            .put("observedElapsedRealtimeNanos", observation.observedElapsedNanos)

    private fun renderCommitJson(commit: RenderCommit?): Any =
        if (commit == null) JSONObject.NULL else JSONObject()
            .put("epoch", commit.epoch)
            .put("generation", commit.generation)
            .put("dataRevision", commit.revision)
            .put("frameTimeNanos", commit.frameTimeNanos ?: JSONObject.NULL)
            .put("observedElapsedRealtimeNanos", commit.elapsedNanos)
            .put("wallClockEpochMillis", commit.wallMillis)
            .put("elapsedFromGenerationScheduleMillis", commit.elapsedFromGenerationScheduleMs)
            .put("elapsedFromDataScheduleMillis", commit.elapsedFromDataScheduleMs)
            .put("elapsedFromRowsAppliedMillis", commit.elapsedFromRowsAppliedMs)
            .put("visibleRowIds", JSONArray(commit.visibleRowIds))
            .put("drawEvidenceType", "completed-compose-drawWithContent-callbacks")
            .put("drawCompletedAtElapsedRealtimeNanos", commit.drawCompletedAtElapsedNanos)
            .put("visibleRowDraws", JSONArray().apply {
                commit.visibleRowDraws.forEach { evidence ->
                    put(
                        JSONObject()
                            .put("id", evidence.id)
                            .put("dataRevision", evidence.dataRevision)
                            .put("layoutRevision", evidence.layoutRevision)
                            .put("layoutSequence", evidence.layoutSequence)
                            .put("drawRevision", evidence.drawRevision)
                            .put("drawObservedElapsedRealtimeNanos", evidence.drawObservedElapsedNanos),
                    )
                }
            })

    private fun clip(rect: PixelRect?, clip: PixelRect?): PixelRect? {
        if (rect == null || clip == null) return null
        val left = max(rect.left, clip.left)
        val top = max(rect.top, clip.top)
        val right = min(rect.right, clip.right)
        val bottom = min(rect.bottom, clip.bottom)
        if (right <= left || bottom <= top) return null
        return PixelRect(left, top, right - left, bottom - top)
    }

    private fun checkMainThread() {
        check(Looper.myLooper() == Looper.getMainLooper()) { "Fixture state updates must stay on the main thread" }
    }

    private data class ActualRow(
        val row: FixtureRow,
        val bounds: PixelRect?,
        val layoutRevision: Int?,
        val layoutSequence: Long?,
        val layoutObservedElapsedNanos: Long?,
        val drawRevision: Int?,
        val drawLayoutRevision: Int?,
        val drawLayoutSequence: Long?,
        val drawObservedElapsedNanos: Long?,
        val composed: Boolean,
        val composedObservedElapsedNanos: Long,
    )

    private data class CompositionObservation(val revision: Int, val elapsedNanos: Long, val wallMillis: Long)
    private data class FrameObservation(val revision: Int, val frameTimeNanos: Long, val observedElapsedNanos: Long)
    private data class RowDrawEvidence(
        val id: String,
        val dataRevision: Int,
        val layoutRevision: Int,
        val layoutSequence: Long,
        val drawRevision: Int,
        val drawObservedElapsedNanos: Long,
    )
    private data class RenderCommit(
        val epoch: Int,
        val generation: Int,
        val revision: Int,
        val frameTimeNanos: Long?,
        val elapsedNanos: Long,
        val wallMillis: Long,
        val elapsedFromGenerationScheduleMs: Double,
        val elapsedFromDataScheduleMs: Double,
        val elapsedFromRowsAppliedMs: Double,
        val visibleRowIds: List<String>,
        val drawCompletedAtElapsedNanos: Long,
        val visibleRowDraws: List<RowDrawEvidence>,
    )
    private data class MoveExpectation(val id: String, val oldTop: Float?, val revision: Int)
    private data class DisposedRow(val id: String, val revision: Int, val elapsedNanos: Long)

    companion object {
        const val REPLACEMENT_DELAY_MS = 80L
        const val REMOVE_ROW_ID = "row-02"
        const val MOVE_ROW_ID = "row-01"
        const val MOVE_DESTINATION_INDEX = 5
        private const val ROW_COUNT = 18
        private val INITIAL_IDS = (0 until ROW_COUNT).map { "row-%02d".format(it) }

        private fun makeReadyRows(ids: List<String>, epoch: Int, generation: Int, revision: Int) =
            ids.map { id ->
                FixtureRow(
                    id = id,
                    text = "Epoch $epoch · Gen $generation · $id",
                    generation = generation,
                    placeholder = false,
                    revision = revision,
                )
            }

        private fun makePlaceholderRows(ids: List<String>, epoch: Int, revision: Int) =
            ids.map { id ->
                FixtureRow(
                    id = id,
                    text = "Loading · epoch $epoch · $id",
                    generation = null,
                    placeholder = true,
                    revision = revision,
                )
            }
    }
}
