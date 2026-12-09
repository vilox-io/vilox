@file:OptIn(ExperimentalComposeUiApi::class)

package dev.vilox.lab

import android.content.Intent
import android.net.Uri
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlin.random.Random

/** Launch arguments (spec.yaml app.launchArguments), delivered as string intent extras. */
object LabConfig {
    var server = ""
    var renderDelay = "random"
    var run = ""
    var serverInstance = ""
    var proxy = ""

    fun delayMs(): Long = when (renderDelay) {
        "off" -> 0L
        "random" -> Random.nextLong(0, 2001)
        else -> renderDelay.toLongOrNull()?.coerceIn(0, 10_000) ?: Random.nextLong(0, 2001)
    }
}

/** One navigation entry. A fresh id per push resets all remembered screen state. */
data class Entry(val route: String, val id: Long, val startupOnEntry: Boolean = false)

object LabState {
    private var nextId = 0L
    val stack = mutableStateListOf<Entry>()
    var coldStarts by mutableIntStateOf(0)
    var resumes by mutableIntStateOf(0)
    var deepLink by mutableStateOf<String?>(null)
    var hybridFromWeb by mutableStateOf<String?>(null)
    val processId = "${android.os.Process.myPid()}:${java.util.UUID.randomUUID()}"
    var crashSource = "none"
    var processCounted = false
    val rotation = LabRotationState()

    fun push(route: String, startupOnEntry: Boolean = false) { stack.add(Entry(route, nextId++, startupOnEntry)) }
    fun pop() { if (stack.lastOrNull()?.route == "anim") rotation.leave(); if (stack.isNotEmpty()) stack.removeAt(stack.lastIndex) }
    fun replaceWith(route: String?, startupOnEntry: Boolean = false) { if (stack.lastOrNull()?.route == "anim") rotation.leave(); stack.clear(); if (route != null) push(route, startupOnEntry) }
}

/** Screen id -> title, in home-page order. */
val SCREENS = linkedMapOf(
    "login" to "Login & Forms", "list" to "Long List", "anim" to "Animations", "overlay" to "Overlays",
    "dup" to "Duplicates", "gesture" to "Gestures", "keyboard" to "Keyboard", "hybrid" to "Hybrid",
    "network" to "Network", "lifecycle" to "Lifecycle", "delay" to "Random Delay", "shop" to "Shop",
    "render" to "Rendering", "components" to "Components", "media" to "Media", "startup" to "Startup",
)

fun titleOf(route: String): String = SCREENS[route] ?: when {
    route.startsWith("detail/") -> "Product"
    route == "cart" -> "Cart"
    route == "orders" -> "Orders"
    route == "account" -> "My account"
    route == "profile" -> "Profile"
    route == "search" -> "Search"
    route == "panes" -> "Independent lists"
    route == "readiness" -> "Target readiness"
    else -> route
}

/** viloxlab://screen/{screen}[?from=...] opens that screen on top of home. */
fun handleDeepLink(uri: Uri) {
    LabState.deepLink = uri.toString()
    if (uri.scheme != "viloxlab" || uri.host != "screen") return
    val screen = uri.pathSegments.firstOrNull()
    val from = uri.getQueryParameter("from")
    if (screen == "hybrid" && from != null) LabState.hybridFromWeb = from
    LabState.replaceWith(screen?.takeIf { it in SCREENS })
}

class MainActivity : ComponentActivity() {
    private var stopped = false

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        readConfig(intent)
        if (!LabState.processCounted) {
            LabState.processCounted = true
            val prefs = getSharedPreferences("lab", MODE_PRIVATE)
            LabState.crashSource = prefs.getString("crashSource", "none") ?: "none"
            val n = prefs.getInt("coldStarts", 0) + 1
            prefs.edit().putInt("coldStarts", n).apply()
            LabState.coldStarts = n
        }
        if (savedInstanceState == null) applyLaunchNavigation(intent)
        if (savedInstanceState?.getBoolean("labRotationPresented") == true &&
            (savedInstanceState.getString("labRotationProcess") != LabState.processId || LabState.stack.lastOrNull()?.route != "anim")) {
            LabState.replaceWith("anim")
            LabState.rotation.invalidate()
        }
        LabState.rotation.attach(this)
        setContent { LabApp() }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putBoolean("labRotationPresented", LabState.rotation.presented)
        outState.putString("labRotationProcess", LabState.processId)
        super.onSaveInstanceState(outState)
    }

    override fun onDestroy() {
        LabState.rotation.detach(this)
        super.onDestroy()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        readConfig(intent)
        applyLaunchNavigation(intent)
    }

    override fun onStart() {
        super.onStart()
        if (stopped) { stopped = false; LabState.resumes++ }
    }

    override fun onStop() {
        super.onStop()
        stopped = true
    }

    private fun readConfig(i: Intent?) {
        i?.getStringExtra("labServer")?.let { LabConfig.server = it.trimEnd('/') }
        i?.getStringExtra("labServerInstance")?.let { LabConfig.serverInstance = it }
        i?.getStringExtra("labRenderDelay")?.let { LabConfig.renderDelay = it }
        i?.getStringExtra("labRun")?.let { LabConfig.run = it }
        i?.getStringExtra("labProxy")?.let { LabConfig.proxy = it }
    }

    private fun applyLaunchNavigation(i: Intent?) {
        val launch = i ?: return
        when (launch.getStringExtra("labStartup")) {
            "on" -> LabState.replaceWith("startup", startupOnEntry = true)
            "off" -> {
                LabState.replaceWith(null)
                launch.data?.let(::handleDeepLink)
            }
            else -> launch.data?.let(::handleDeepLink)
        }
    }
}

/** Applied to every window root (activity, dialogs, sheets, menus) so testTag == resource-id. */
val ResourceIds = Modifier.semantics { testTagsAsResourceId = true }

@Composable
fun LabApp() {
    MaterialTheme {
        Surface(Modifier.fillMaxSize().then(ResourceIds)) {
            Box(Modifier.systemBarsPadding()) {
                val top = LabState.stack.lastOrNull()
                BackHandler(enabled = top != null) { LabState.pop() }
                if (top == null) Home() else key(top.id) { ScreenHost(top) }
            }
        }
    }
}

@Composable
fun Home() {
    Column(
        Modifier.fillMaxSize().testTag("lab-home").verticalScroll(rememberScrollState()).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text("Vilox Lab", style = MaterialTheme.typography.headlineMedium)
        for ((id, title) in SCREENS) {
            Button(onClick = { LabState.push(id) }, Modifier.fillMaxWidth().testTag("lab-nav-$id")) { Text(title) }
        }
    }
}

/** Chrome shared by every screen, plus the random render delay (spec labRenderDelay). */
@Composable
fun ScreenHost(entry: Entry) {
    val delayMs = remember { if (entry.startupOnEntry) 0L else LabConfig.delayMs() }
    var ready by remember { mutableStateOf(delayMs == 0L) }
    LaunchedEffect(Unit) { if (!ready) { delay(delayMs); ready = true } }
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().padding(8.dp), verticalAlignment = Alignment.CenterVertically) {
            Button(onClick = { LabState.pop() }, Modifier.testTag("lab-back")) { Text("Back") }
            Spacer(Modifier.width(12.dp))
            Text(titleOf(entry.route), Modifier.testTag("lab-screen-title"), style = MaterialTheme.typography.titleLarge)
        }
        Box(Modifier.fillMaxSize()) {
            if (!ready) CircularProgressIndicator(Modifier.align(Alignment.Center).testTag("lab-screen-loading"))
            else ScreenContent(entry.route, entry.startupOnEntry)
        }
    }
}

@Composable
fun ScreenContent(route: String, startupOnEntry: Boolean = false) {
    when {
        route == "login" -> LoginScreen()
        route in setOf("account", "profile", "search") -> AccountScreen(route)
        route == "list" -> ListScreen()
        route == "panes" -> IndependentListsScreen()
        route == "anim" -> AnimScreen()
        route == "readiness" -> ReadinessScreen()
        route == "overlay" -> OverlayScreen()
        route == "dup" -> DupScreen()
        route == "gesture" -> GestureScreen()
        route == "keyboard" -> KeyboardScreen()
        route == "hybrid" -> HybridScreen()
        route == "network" -> NetworkScreen()
        route == "lifecycle" -> LifecycleScreen()
        route == "delay" -> DelayScreen()
        route == "shop" -> ShopScreen()
        route == "render" -> RenderingScreen()
        route == "components" -> ComponentsScreen()
        route == "media" -> MediaScreen()
        route == "startup" -> StartupScreen(startAutomatically = startupOnEntry)
        route.startsWith("detail/") -> DetailScreen(route.removePrefix("detail/"))
        route == "cart" -> CartScreen()
        route == "orders" -> OrdersScreen()
        else -> Text("Unknown screen: $route")
    }
}
