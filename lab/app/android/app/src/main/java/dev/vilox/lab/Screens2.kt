package dev.vilox.lab

import android.annotation.SuppressLint
import android.net.Uri
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject
import java.util.Locale
import kotlin.random.Random

// ---- hybrid --------------------------------------------------------------

@SuppressLint("SetJavaScriptEnabled")
@Composable
fun HybridScreen() {
    var open by remember { mutableStateOf(false) }
    var note by remember { mutableStateOf("") }
    var taps by remember { mutableIntStateOf(0) }
    var selected by remember { mutableStateOf(false) }
    val fromWeb = LabState.hybridFromWeb
    Column(Modifier.fillMaxSize().padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (!open) {
            OutlinedTextField(note, { note = it }, Modifier.fillMaxWidth().id("lab-hybrid-note"),
                label = { Text("Native note") }, singleLine = true)
            Row(verticalAlignment = Alignment.CenterVertically) {
                Button({ taps++ }, Modifier.id("lab-hybrid-counter")) { Text("Native taps: $taps") }
                Switch(selected, { selected = it }, Modifier.id("lab-hybrid-toggle"))
            }
        }
        if (open) {
            Button(onClick = { open = false }, Modifier.id("lab-hybrid-close-web")) { Text("Close web page") }
        } else {
            Button(onClick = { open = true }, Modifier.id("lab-hybrid-open-web")) { Text("Open web page") }
        }
        Text(if (fromWeb == null) "From web: none" else "From web: $fromWeb", Modifier.id("lab-hybrid-native-result"))
        if (open) {
            val url = "file:///android_asset/hybrid.html?from=native&server=" + Uri.encode(LabConfig.server)
            AndroidView(
                factory = { ctx ->
                    // Load the provider only when this screen creates a WebView.
                    WebView.setWebContentsDebuggingEnabled(true)
                    WebView(ctx).apply {
                        id("lab-webview")
                        settings.javaScriptEnabled = true
                        settings.domStorageEnabled = true
                        @Suppress("DEPRECATION")
                        settings.allowFileAccessFromFileURLs = true
                        webViewClient = object : WebViewClient() {
                            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                                if (request.url.scheme != "viloxlab") return false
                                open = false
                                if (request.url.host == "screen" && request.url.path == "/hybrid") {
                                    LabState.hybridFromWeb = request.url.getQueryParameter("from")
                                } else handleDeepLink(request.url)
                                return true
                            }
                        }
                        loadUrl(url)
                    }
                },
                modifier = Modifier.fillMaxWidth().weight(1f),
            )
        }
    }
}

// ---- network -------------------------------------------------------------

@Composable
fun NetworkScreen() {
    val scope = rememberCoroutineScope()
    var inFlight by remember { mutableIntStateOf(0) }
    val results = remember { mutableStateMapOf<String, String>() }
    var longSseJob by remember { mutableStateOf<Job?>(null) }
    var longSseFacts by remember { mutableStateOf<String?>(null) }
    var grpcFacts by remember { mutableStateOf<String?>(null) }
    var tcpEmptyFacts by remember { mutableStateOf<String?>(null) }
    var tcpPrefixFacts by remember { mutableStateOf<String?>(null) }
    val bodyFacts = remember { mutableStateMapOf<String, String>() }
    var failed by remember { mutableStateOf<String?>(null) }
    var retryOk by remember { mutableStateOf(false) }
    val flakyKey = remember { Random.nextLong().toULong().toString(16) }

    fun run(block: suspend () -> Unit) {
        scope.launch { inFlight++; try { block() } finally { inFlight-- } }
    }
    suspend fun flaky(retry: Boolean) {
        val (code, _) = try { Net.get("/api/flaky?key=$flakyKey&fails=1") } catch (e: Exception) { -1 to "" }
        if (code == 200) { failed = null; if (retry) retryOk = true } else failed = if (code < 0) "network error" else "$code"
    }

    LazyColumn(Modifier.fillMaxSize().padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        item {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Text("Server: ${LabConfig.server}", Modifier.id("lab-net-server"))
                if (inFlight > 0) CircularProgressIndicator(Modifier.size(20.dp).id("lab-net-loading"))
            }
        }
        item {
            NetRow("lab-net-rest", "REST", results["rest"], "lab-net-rest-result") {
                run {
                    results["rest"] = try {
                        val (code, body) = Net.get("/api/items?page=0&size=3")
                        if (code != 200) "REST: error $code" else {
                            val items = JSONObject(body).getJSONArray("items")
                            "REST: " + (0 until items.length()).joinToString(", ") { items.getJSONObject(it).getString("title") }
                        }
                    } catch (e: Exception) { "REST: network error" }
                }
            }
        }
        item {
            NetRow("lab-net-grpc", "gRPC", results["grpc"], "lab-net-grpc-result") {
                run {
                    grpcFacts = "gRPC wire facts: pending"
                    results["grpc"] = try {
                        val reply = Net.grpcEcho("hello")
                        grpcFacts = grpcWireFacts(reply)
                        "gRPC: " + reply.message
                    } catch (e: CancellationException) {
                        grpcFacts = "gRPC wire facts: cancelled"
                        throw e
                    } catch (e: Exception) {
                        grpcFacts = "gRPC wire facts: decode/request failed: ${e.javaClass.simpleName}: ${e.message}"
                        "gRPC: error"
                    }
                }
            }
            grpcFacts?.let { Text(it, Modifier.id("lab-net-grpc-facts")) }
        }
        item {
            NetRow("lab-net-ws", "WebSocket", results["ws"], "lab-net-ws-result") {
                run { results["ws"] = try { "WebSocket: " + Net.wsEcho("ping") } catch (e: Exception) { "WebSocket: error" } }
            }
        }
        item {
            NetRow("lab-net-sse", "SSE", results["sse"], "lab-net-sse-result") {
                run {
                    val ticks = mutableListOf<String>()
                    results["sse"] = "SSE: "
                    try {
                        Net.sse("/api/sse?count=3&intervalMs=100") { ticks += it; results["sse"] = "SSE: " + ticks.joinToString(",") }
                    } catch (e: Exception) { results["sse"] = "SSE: error" }
                }
            }
        }
        item {
            NetRow("lab-net-sse-long", "Long SSE", results["sse-long"], "lab-net-sse-long-result") {
                if (longSseJob?.isActive != true) longSseJob = scope.launch {
                    inFlight++
                    var received = 0
                    var ordered = true
                    longSseFacts = null
                    results["sse-long"] = "Long SSE: receiving, received=0"
                    try {
                        val end = Net.sse("/api/sse?count=100&intervalMs=100") { tick ->
                            received++
                            ordered = ordered && tick == "tick-$received"
                            results["sse-long"] = "Long SSE: receiving, received=$received"
                        }
                        val complete = received == 100 && ordered && end.doneObserved && end.eofObserved
                        longSseFacts = JSONObject().put("received", received).put("ordered", ordered)
                            .put("doneObserved", end.doneObserved).put("eofObserved", end.eofObserved)
                            .put("complete", complete).toString()
                        results["sse-long"] = "Long SSE: ${if (complete) "complete" else "incomplete"}, received=$received, done=${end.doneObserved}, eof=${end.eofObserved}"
                    } catch (cancelled: CancellationException) {
                        results["sse-long"] = "Long SSE: cancelled, received=$received"
                        throw cancelled
                    } catch (error: Exception) {
                        results["sse-long"] = "Long SSE: error, received=$received: ${error.message}"
                    } finally { inFlight-- }
                }
            }
            Button(onClick = { longSseJob?.cancel() }, enabled = longSseJob?.isActive == true,
                modifier = Modifier.id("lab-net-sse-long-cancel")) { Text("Cancel long SSE") }
            longSseFacts?.let { Text(it, Modifier.id("lab-net-sse-long-facts")) }
        }
        item {
            NetRow("lab-net-h2", "HTTP/2", results["h2"], "lab-net-h2-result") {
                run {
                    results["h2"] = try {
                        val (_, body) = Net.get("/api/proto", http2 = true)
                        "HTTP/2: " + JSONObject(body).getString("proto")
                    } catch (e: Exception) { "HTTP/2: error" }
                }
            }
        }
        item {
            NetRow("lab-net-slow", "Slow", results["slow"], "lab-net-slow-result") {
                run {
                    results["slow"] = try {
                        if (Net.get("/api/slow?ms=3000").first == 200) "Slow: done" else "Slow: error"
                    } catch (e: Exception) { "Slow: error" }
                }
            }
        }
        item {
            Button(onClick = { retryOk = false; run { flaky(retry = false) } }, Modifier.id("lab-net-fail")) { Text("Fail then retry") }
            failed?.let {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Text("Failed: $it", Modifier.id("lab-net-error"), color = MaterialTheme.colorScheme.error)
                    Button(onClick = { run { flaky(retry = true) } }, Modifier.id("lab-net-retry")) { Text("重试") }
                }
            }
            if (retryOk) Text("Retry: ok", Modifier.id("lab-net-retry-result"))
        }
        item {
            NetRow("lab-net-drop", "Drop", results["drop"], "lab-net-drop-result") {
                run {
                    results["drop"] = try { "Drop: unexpected ${Net.get("/api/drop").first}" } catch (e: Exception) { "Drop: network error" }
                }
            }
        }
        item {
            NetRow("lab-net-tcp-empty", "TCP empty EOF", results["tcp-empty"], "lab-net-tcp-empty-result") {
                run {
                    tcpEmptyFacts = null
                    results["tcp-empty"] = "TCP empty: pending"
                    try {
                        val result = Net.tcpProbe(Net.TcpProbeScenario.EMPTY_EOF)
                        tcpEmptyFacts = result.facts
                        results["tcp-empty"] = "TCP empty: ${result.outcome}"
                    } catch (cancelled: CancellationException) {
                        results["tcp-empty"] = "TCP empty: cancelled"
                        throw cancelled
                    } catch (error: Exception) {
                        results["tcp-empty"] = "TCP empty: ${error.javaClass.simpleName}: ${error.message}"
                    }
                }
            }
            tcpEmptyFacts?.let { Text(it, Modifier.id("lab-net-tcp-empty-facts")) }
        }
        item {
            NetRow("lab-net-tcp-prefix", "TCP partial HTTP", results["tcp-prefix"], "lab-net-tcp-prefix-result") {
                run {
                    tcpPrefixFacts = null
                    results["tcp-prefix"] = "TCP prefix: pending"
                    try {
                        val result = Net.tcpProbe(Net.TcpProbeScenario.PARTIAL_HTTP_PREFIX)
                        tcpPrefixFacts = result.facts
                        results["tcp-prefix"] = "TCP prefix: ${result.outcome}"
                    } catch (cancelled: CancellationException) {
                        results["tcp-prefix"] = "TCP prefix: cancelled"
                        throw cancelled
                    } catch (error: Exception) {
                        results["tcp-prefix"] = "TCP prefix: ${error.javaClass.simpleName}: ${error.message}"
                    }
                }
            }
            tcpPrefixFacts?.let { Text(it, Modifier.id("lab-net-tcp-prefix-facts")) }
        }
        items(Net.BodyFixture.entries) { fixture ->
            val key = "body-${fixture.path}"
            NetRow("lab-net-$key", fixture.label, results[key], "lab-net-$key-result") {
                run {
                    bodyFacts.remove(key)
                    results[key] = "${fixture.label}: pending"
                    try {
                        val result = Net.bodyFixture(fixture)
                        bodyFacts[key] = result.facts
                        results[key] = result.summary
                    } catch (cancelled: CancellationException) {
                        results[key] = "${fixture.label}: cancelled"
                        throw cancelled
                    } catch (error: Exception) {
                        results[key] = "${fixture.label}: ${error.javaClass.simpleName}: ${error.message}"
                    }
                }
            }
            bodyFacts[key]?.let { Text(it, Modifier.id("lab-net-$key-facts")) }
        }
    }
}

private fun grpcWireFacts(reply: Net.EchoReply): String = buildString {
    fun optional(value: String?): String = if (value == null) "absent" else "present " + JSONObject.quote(value)
    fun child(value: Net.EchoPatchChild): String =
        "label=${optional(value.label)}, retained=${JSONObject.quote(value.retained)}, stable=${JSONObject.quote(value.stable)}"
    appendLine("gRPC wire facts: count=${reply.count}")
    appendLine("explicit_empty=${optional(reply.explicitEmpty)}")
    appendLine(when (val selection = reply.selection) {
        null -> "selection=absent"
        is Net.EchoSelection.Alternate -> "selection=alternate ${JSONObject.quote(selection.value)}"
        is Net.EchoSelection.Selected -> "selection=selected {${child(selection.value)}}"
    })
    append(if (reply.child == null) "child=absent" else "child=present {${child(reply.child)}}")
}

@Composable
private fun NetRow(buttonId: String, label: String, result: String?, resultId: String, onClick: () -> Unit) {
    Column {
        Button(onClick = onClick, Modifier.id(buttonId)) { Text(label) }
        result?.let { Text(it, Modifier.id(resultId)) }
    }
}

// ---- lifecycle -----------------------------------------------------------

@Composable
fun LifecycleScreen() {
    val context = LocalContext.current
    ScrollPage {
        Text("Cold starts: ${LabState.coldStarts}", Modifier.id("lab-life-cold"))
        Text("Resumes: ${LabState.resumes}", Modifier.id("lab-life-resumes"))
        Text("Deep link: ${LabState.deepLink ?: "none"}", Modifier.id("lab-life-deeplink"))
        Text("Process: ${LabState.processId}", Modifier.id("lab-life-process"))
        Text("Crash source: ${LabState.crashSource}", Modifier.id("lab-life-crash-source"))
        Button(onClick = {
            check(context.getSharedPreferences("lab", android.content.Context.MODE_PRIVATE).edit()
                .putString("crashSource", LabState.processId).commit()) { "LAB_CRASH_MARKER_WRITE_FAILED" }
            throw IllegalStateException("Vilox Lab crash button")
        }, Modifier.id("lab-life-crash")) { Text("崩溃") }
    }
}

// ---- random delay --------------------------------------------------------

@Composable
fun DelayScreen() {
    var reloads by remember { mutableIntStateOf(1) }
    var loaded by remember { mutableStateOf(false) }
    LaunchedEffect(reloads) { loaded = false; delay(Random.nextLong(0, 2001)); loaded = true }
    ScrollPage {
        Button(onClick = { reloads++ }, Modifier.id("lab-delay-reload")) { Text("Reload") }
        if (loaded) Text("Loaded #$reloads", Modifier.id("lab-delay-content"))
        else CircularProgressIndicator(Modifier.id("lab-delay-pending"))
    }
}

// ---- shop ----------------------------------------------------------------

data class Product(val id: String, val name: String, val priceCents: Int)

fun price(cents: Int): String = String.format(Locale.ROOT, "¥%d.%02d", cents / 100, cents % 100)

object Shop {
    val products = mutableStateListOf<Product>()
    /** productId -> qty, insertion ordered. */
    val cart = mutableStateMapOf<String, Int>()
    var lastOrder by mutableStateOf<String?>(null)
    fun product(id: String) = products.firstOrNull { it.id == id }
    val count: Int get() = cart.values.sum()
}

@Composable
fun CartBar() {
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("Cart: ${Shop.count}", Modifier.id("lab-cart-badge"))
        Spacer(Modifier.weight(1f))
        OutlinedButton(onClick = { LabState.push("cart") }, Modifier.id("lab-cart-open")) { Text("购物车") }
        OutlinedButton(onClick = { LabState.push("orders") }, Modifier.id("lab-orders-open")) { Text("我的订单") }
    }
}

@Composable
fun ShopScreen() {
    var error by remember { mutableStateOf<String?>(null) }
    var ready by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        error = try {
            val (code, body) = Net.get("/api/products")
            if (code != 200) "Failed: $code" else {
                val arr = JSONObject(body).getJSONArray("products")
                Shop.products.clear()
                for (i in 0 until arr.length()) arr.getJSONObject(i).let { Shop.products += Product(it.getString("id"), it.getString("name"), it.getInt("priceCents")) }
                null
            }
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (e: Exception) { "Failed: network error" }
        ready = error == null
    }
    Column(Modifier.fillMaxSize()) {
        CartBar()
        if (ready) Text("Products ready", Modifier.id("lab-shop-ready"))
        error?.let { Text(it, Modifier.padding(16.dp), color = MaterialTheme.colorScheme.error) }
        LazyColumn(Modifier.fillMaxSize().id("lab-shop-list")) {
            items(Shop.products, key = { it.id }) { p ->
                TextButton(onClick = { LabState.push("detail/${p.id}") }, Modifier.fillMaxWidth().id("lab-product-${p.id}")) { Text("${p.name} · ${price(p.priceCents)}") }
            }
        }
    }
}

@Composable
fun DetailScreen(id: String) {
    val p = Shop.product(id)
    Column(Modifier.fillMaxSize()) {
        CartBar()
        if (p == null) Text("No such product", Modifier.padding(16.dp)) else ScrollPage {
            Text(p.name, Modifier.id("lab-detail-title"), style = MaterialTheme.typography.headlineSmall)
            Text(price(p.priceCents), Modifier.id("lab-detail-price"))
            Button(onClick = { Shop.cart[p.id] = (Shop.cart[p.id] ?: 0) + 1 }, Modifier.id("lab-detail-add")) { Text("加入购物车") }
        }
    }
}

@Composable
fun CartScreen() {
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    val total = Shop.cart.entries.sumOf { (id, qty) -> (Shop.product(id)?.priceCents ?: 0) * qty }
    ScrollPage {
        for ((id, qty) in Shop.cart.entries.toList()) {
            Text("${Shop.product(id)?.name ?: id} × $qty", Modifier.id("lab-cart-item-$id"))
        }
        Text("Total: ${price(total)}", Modifier.id("lab-cart-total"))
        Button(enabled = Shop.cart.isNotEmpty(), onClick = {
            scope.launch {
                error = null
                val items = JSONArray()
                Shop.cart.forEach { (id, qty) -> items.put(JSONObject().put("productId", id).put("qty", qty)) }
                try {
                    val (code, body) = Net.post("/api/orders", JSONObject().put("items", items).toString())
                    if (code == 201) { Shop.lastOrder = JSONObject(body).getString("id"); Shop.cart.clear() } else error = "Failed: $code"
                } catch (e: Exception) { error = "Failed: network error" }
            }
        }, modifier = Modifier.id("lab-cart-checkout")) { Text("下单") }
        Shop.lastOrder?.let { Text("Order $it placed", Modifier.id("lab-order-success")) }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
    }
}

@Composable
fun OrdersScreen() {
    val orders = remember { mutableStateListOf<Pair<String, Int>>() }
    var error by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(Unit) {
        error = try {
            val (code, body) = Net.get("/api/orders")
            if (code != 200) "Failed: $code" else {
                val arr = JSONObject(body).getJSONArray("orders")
                for (i in 0 until arr.length()) arr.getJSONObject(i).let { orders += it.getString("id") to it.getInt("totalCents") }
                null
            }
        } catch (e: Exception) { "Failed: network error" }
    }
    ScrollPage {
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        for ((id, cents) in orders) Text("$id · ${price(cents)}", Modifier.id("lab-order-$id"))
    }
}
