package dev.vela.demo.compose

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onPlaced
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import kotlinx.coroutines.launch
import java.util.UUID

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val fixture = FixtureState(UUID.randomUUID().toString())
        setContent {
            FreshnessScreen(fixture)
        }
    }
}

@Composable
private fun FreshnessScreen(fixture: FixtureState) {
    val scope = rememberCoroutineScope()
    val listState = rememberLazyListState()
    val rows = fixture.visibleRows
    val revision = fixture.visibleDataRevision

    SideEffect {
        fixture.onCompositionApplied(revision)
    }
    LaunchedEffect(revision) {
        withFrameNanos { frameTimeNanos ->
            fixture.onPostCompositionFrame(revision, frameTimeNanos)
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(Color(0xFFF4F6FA))
            .semantics { testTagsAsResourceId = true }
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        BasicText(
            text = "Compose tree freshness fixture",
            style = TextStyle(color = Color(0xFF172033), fontSize = 19.sp, fontWeight = FontWeight.Bold),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        BasicText(
            text = "Epoch ${fixture.visibleEpoch} · committed generation ${fixture.visibleCommittedGeneration ?: "pending"} · ${fixture.visiblePhase}",
            style = TextStyle(color = Color(0xFF43516A), fontSize = 12.sp),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.fillMaxWidth()) {
            ActionControl(
                label = "Reset",
                tag = "control-reset",
                modifier = Modifier.weight(1f),
            ) {
                scope.launch {
                    listState.scrollToItem(0)
                    fixture.reset()
                }
            }
            ActionControl(
                label = "Replace",
                tag = "control-replace",
                modifier = Modifier.weight(1f),
            ) {
                fixture.replace(scope)
                scope.launch { listState.scrollToItem(0) }
            }
            ActionControl(
                label = "Remove row-02",
                tag = "control-remove-row-02",
                modifier = Modifier.weight(1f),
            ) {
                scope.launch {
                    listState.scrollToItem(0)
                    fixture.removeTarget()
                }
            }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.fillMaxWidth()) {
            ActionControl(
                label = "Move row-01",
                tag = "control-move-row-01",
                modifier = Modifier.weight(1f),
            ) {
                scope.launch {
                    listState.scrollToItem(0)
                    fixture.moveTarget()
                }
            }
            ActionControl(
                label = "Open dialog",
                tag = "control-open-dialog",
                modifier = Modifier.weight(1f),
            ) {
                fixture.openDialog()
            }
            Box(modifier = Modifier.weight(1f))
        }

        LazyColumn(
            state = listState,
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f)
                .semantics { testTag = "fixture-lazy-column" }
                .onGloballyPositioned { coordinates ->
                    val position = coordinates.positionInRoot()
                    fixture.onListViewportPositioned(
                        PixelRect(
                            left = position.x,
                            top = position.y,
                            width = coordinates.size.width.toFloat(),
                            height = coordinates.size.height.toFloat(),
                        ),
                    )
                },
            contentPadding = PaddingValues(vertical = 4.dp),
            verticalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            items(items = rows, key = { it.id }) { row ->
                FixtureListRow(row, fixture)
            }
        }
    }

    if (fixture.shouldShowDialog) {
        Dialog(onDismissRequest = { fixture.closeDialog(fromButton = false) }) {
            DisposableEffect(Unit) {
                fixture.onDialogComposed()
                onDispose { fixture.onDialogDisposed() }
            }
            Column(
                modifier = Modifier
                    .widthIn(max = 340.dp)
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(18.dp))
                    .background(Color.White)
                    .padding(20.dp)
                    .semantics { testTagsAsResourceId = true },
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                BasicText(
                    text = "Freshness fixture dialog — epoch ${fixture.visibleEpoch}",
                    modifier = Modifier
                        .semantics(mergeDescendants = true) {
                            testTag = "dialog-title"
                            heading()
                        },
                    style = TextStyle(color = Color(0xFF172033), fontSize = 18.sp, fontWeight = FontWeight.Bold),
                )
                BasicText(
                    text = "This standard Compose Dialog is a separate window. The LazyColumn remains composed behind it.",
                    style = TextStyle(color = Color(0xFF43516A), fontSize = 14.sp),
                )
                ActionControl(
                    label = "Close dialog",
                    tag = "dialog-close",
                    modifier = Modifier.fillMaxWidth(),
                ) {
                    fixture.closeDialog(fromButton = true)
                }
            }
        }
    }
}

@Composable
private fun FixtureListRow(row: FixtureRow, fixture: FixtureState) {
    DisposableEffect(row.id) {
        onDispose { fixture.onRowDisposed(row.id) }
    }
    SideEffect {
        fixture.onRowComposed(row)
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 54.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(if (row.placeholder) Color(0xFFE4E8F0) else Color.White)
            .border(1.dp, Color(0xFFD9DFE9), RoundedCornerShape(10.dp))
            .onPlaced { coordinates ->
                val position = coordinates.positionInRoot()
                fixture.onRowPositioned(
                    row,
                    PixelRect(
                        left = position.x,
                        top = position.y,
                        width = coordinates.size.width.toFloat(),
                        height = coordinates.size.height.toFloat(),
                    ),
                )
            }
            .drawWithContent {
                drawContent()
                fixture.onRowDrawn(row)
            }
            .semantics(mergeDescendants = true) {
                testTag = "fixture-${row.id}"
            }
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BasicText(
            text = row.text,
            style = TextStyle(
                color = if (row.placeholder) Color(0xFF647084) else Color(0xFF1E2A3E),
                fontSize = 15.sp,
                fontWeight = if (row.placeholder) FontWeight.Normal else FontWeight.Medium,
            ),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun ActionControl(
    label: String,
    tag: String,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    Row(
        modifier = modifier
            .heightIn(min = 44.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(Color(0xFF2459A6))
            .clickable(role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) {
                testTag = tag
                role = Role.Button
            }
            .padding(horizontal = 5.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BasicText(
            text = label,
            style = TextStyle(color = Color.White, fontSize = 12.sp, fontWeight = FontWeight.SemiBold),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
