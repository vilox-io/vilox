package dev.vilox.lab

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay

/** One input-readiness episode. Counters record the actual receiving callback. */
@Composable
fun ReadinessScreen() {
    var mode by remember { mutableStateOf("unrelated") }
    var episode by remember { mutableIntStateOf(0) }
    var phase by remember { mutableStateOf("idle") }
    var hits by remember { mutableIntStateOf(0) }
    var early by remember { mutableIntStateOf(0) }
    var blocked by remember { mutableIntStateOf(0) }
    val offset = remember { Animatable(0f) }
    val density = LocalDensity.current
    LaunchedEffect(episode, mode) {
        if (episode == 0) return@LaunchedEffect
        offset.snapTo(if (mode == "moving") 140f else 0f)
        phase = "running"
        if (mode == "moving") offset.animateTo(0f, tween(1800))
        else if (mode != "unrelated") delay(1800)
        if (mode != "unrelated") phase = "ready"
    }
    ScrollPage {
        for (value in listOf("unrelated", "moving", "delayed", "overlay")) {
            Button(onClick = { mode = value; episode = 0; phase = "idle" },
                Modifier.id("lab-ready-mode-$value")) { Text(value) }
        }
        Button(onClick = { hits = 0; early = 0; blocked = 0; phase = "arming"; episode++ },
            Modifier.id("lab-ready-arm")) { Text("Start episode") }
        Text("Phase: $phase", Modifier.id("lab-ready-phase"))
        Row {
            Box(Modifier.width(260.dp).height(64.dp)) {
                Button(onClick = { hits++; if (mode != "unrelated" && phase != "ready") early++ },
                    enabled = phase in listOf("running", "ready") && (mode != "delayed" || phase == "ready"),
                    modifier = Modifier.offset { IntOffset(with(density) { offset.value.dp.roundToPx() }, 0) }
                        .id("lab-ready-target")) { Text("Target") }
                if (mode == "overlay" && phase == "running") {
                    Box(Modifier.fillMaxSize().background(Color.Black.copy(alpha = 0.4f))
                        .id("lab-ready-blocker").pointerInput(Unit) { detectTapGestures { blocked++ } })
                }
            }
            if (mode == "unrelated" && episode > 0) CircularProgressIndicator(Modifier.id("lab-ready-spinner"))
        }
        Text("Target hits: $hits", Modifier.id("lab-ready-hits"))
        Text("Early hits: $early", Modifier.id("lab-ready-early"))
        Text("Blocker hits: $blocked", Modifier.id("lab-ready-blocker-hits"))
    }
}
