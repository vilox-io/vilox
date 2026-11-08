@file:OptIn(ExperimentalMaterial3Api::class)

package dev.vilox.lab

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Paint
import android.view.View
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException
import kotlin.math.min

// ---- custom native rendering ---------------------------------------------

/** The canvas is one native accessibility node; its shapes have no child Views. */
private class DrawingSurface(context: Context) : View(context) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG)
    var taps: Int = 0
        set(value) {
            if (field != value) { field = value; invalidate() }
        }

    init {
        isClickable = true
        isFocusable = true
        contentDescription = "Custom drawing surface"
    }

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        canvas.drawColor(android.graphics.Color.rgb(15, 23, 42))
        val radius = min(width, height) * 0.28f
        paint.style = Paint.Style.FILL
        paint.color = if (taps % 2 == 0) android.graphics.Color.rgb(56, 189, 248) else android.graphics.Color.rgb(251, 146, 60)
        canvas.drawCircle(width / 2f, height / 2f, radius, paint)
        paint.style = Paint.Style.STROKE
        paint.strokeWidth = resources.displayMetrics.density * 3
        paint.color = android.graphics.Color.WHITE
        canvas.drawCircle(width / 2f, height / 2f, radius + resources.displayMetrics.density * 10, paint)
        paint.style = Paint.Style.FILL
        paint.textAlign = Paint.Align.CENTER
        paint.textSize = resources.displayMetrics.scaledDensity * 20
        canvas.drawText("Tap $taps", width / 2f, height / 2f - (paint.ascent() + paint.descent()) / 2, paint)
    }
}

@Composable
fun RenderingScreen() {
    var taps by remember { mutableIntStateOf(0) }
    ScrollPage(Modifier.id("lab-render-scroll")) {
        Text("A native View draws this surface directly with Canvas.")
        AndroidView(
            factory = { context -> DrawingSurface(context).apply { id("lab-render-surface"); setOnClickListener { taps++ } } },
            update = { it.taps = taps },
            modifier = Modifier.fillMaxWidth().height(220.dp),
        )
        Text("Custom taps: $taps", Modifier.id("lab-render-taps"))
        Button(onClick = { taps = 0 }, Modifier.id("lab-render-reset")) { Text("Reset") }
    }
}

// ---- compound components -------------------------------------------------

@Composable
fun ComponentsScreen() {
    var tab by remember { mutableIntStateOf(0) }
    val pager = rememberPagerState(pageCount = { 3 })
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    var poster by remember { mutableStateOf<Bitmap?>(null) }
    var posterFailed by remember { mutableStateOf(false) }
    val items = remember { mutableStateListOf(0, 1, 2) }
    var loading by remember { mutableStateOf(false) }
    var sheetOpen by remember { mutableStateOf(false) }
    var sheetResult by remember { mutableStateOf("none") }
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    LaunchedEffect(context) {
        try {
            poster = withContext(Dispatchers.IO) {
                context.assets.open("lab-poster.png").use { BitmapFactory.decodeStream(it) }
            }
            posterFailed = poster == null
        } catch (_: IOException) { posterFailed = true }
    }
    ScrollPage(Modifier.id("lab-components-scroll")) {
        TabRow(selectedTabIndex = tab) {
            repeat(2) { n ->
                Tab(selected = tab == n, onClick = { tab = n }, modifier = Modifier.id("lab-components-tab-$n"), text = { Text("Tab $n") })
            }
        }
        Text("Tab: $tab", Modifier.id("lab-components-tab-result"))
        Text("Tab $tab content")
        HorizontalPager(state = pager, modifier = Modifier.fillMaxWidth().height(136.dp).id("lab-banner")) { page ->
            Box(Modifier.fillMaxSize()) {
                poster?.let {
                    Image(it.asImageBitmap(), contentDescription = null, modifier = Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
                }
                val tint = listOf(Color(0x442563EB), Color(0x445933C6), Color(0x44059669))[page]
                Box(Modifier.fillMaxSize().background(tint))
                Text("Banner $page", Modifier.align(Alignment.BottomStart).fillMaxWidth().background(Color(0xCC0F172A)).padding(12.dp), color = Color.White)
                if (posterFailed) Text("Banner image error", Modifier.align(Alignment.Center), color = Color.White)
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Button(onClick = { scope.launch { pager.animateScrollToPage((pager.currentPage + 1) % 3) } }, Modifier.id("lab-banner-next")) { Text("Next banner") }
            Text("Banner: ${pager.currentPage}", Modifier.id("lab-banner-result"))
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Button(onClick = {
                loading = true
                scope.launch {
                    // This delay is the content request performed by the scene.
                    delay(350)
                    val start = items.size
                    items.addAll(start until start + 3)
                    loading = false
                }
            }, enabled = !loading, modifier = Modifier.id("lab-components-load")) { Text(if (loading) "Loading…" else "Load items") }
            Text("Items: ${items.size}", Modifier.id("lab-components-items"))
        }
        Button(onClick = { sheetOpen = true }, Modifier.id("lab-components-open-sheet")) { Text("Open sheet") }
        Text("Sheet: $sheetResult", Modifier.id("lab-components-sheet-result"))
        Column(Modifier.fillMaxWidth().id("lab-components-list")) {
            for (item in items) key(item) {
                Text("Item $item", Modifier.fillMaxWidth().padding(vertical = 6.dp).id("lab-components-item-$item"))
            }
        }
    }
    if (sheetOpen) {
        ModalBottomSheet(
            onDismissRequest = { sheetOpen = false },
            sheetState = sheetState,
            modifier = ResourceIds.id("lab-components-sheet"),
        ) {
            repeat(3) { n ->
                TextButton(onClick = {
                    sheetResult = "Option $n"
                    scope.launch { sheetState.hide(); sheetOpen = false }
                }, Modifier.fillMaxWidth().id("lab-components-sheet-option-$n")) { Text("Option $n") }
            }
            Spacer(Modifier.height(20.dp))
        }
    }
}

// ---- in-app startup flow -------------------------------------------------

@Composable
fun StartupScreen(startAutomatically: Boolean = false) {
    var phase by remember { mutableStateOf(if (startAutomatically) "showing" else "ready") }
    LaunchedEffect(phase) {
        if (phase == "showing") { delay(2_000); phase = "completed" }
    }
    ScrollPage {
        Text("This is an in-app startup screen.")
        Button(onClick = { phase = "showing" }, Modifier.id("lab-startup-start")) { Text("Start startup") }
        if (phase != "showing") Text("Startup: $phase", Modifier.id("lab-startup-state"))
        Text("Startup content", Modifier.id("lab-startup-content"))
    }
    if (phase == "showing") {
        Dialog(
            onDismissRequest = {},
            properties = DialogProperties(usePlatformDefaultWidth = false, dismissOnBackPress = false, dismissOnClickOutside = false),
        ) {
            Surface(Modifier.fillMaxSize().then(ResourceIds).id("lab-startup-overlay"), color = Color(0xFF0F172A), contentColor = Color.White) {
                Column(
                    Modifier.fillMaxSize().padding(24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(16.dp, Alignment.CenterVertically),
                ) {
                    Text("Vilox Lab", style = MaterialTheme.typography.headlineLarge)
                    Text("In-app startup screen")
                    Text("Startup: showing", Modifier.id("lab-startup-state"))
                    Button(onClick = { phase = "skipped" }, Modifier.id("lab-startup-skip")) { Text("Skip") }
                }
            }
        }
    }
}
