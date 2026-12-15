@file:OptIn(ExperimentalFoundationApi::class, ExperimentalMaterial3Api::class)

package dev.vilox.lab

import android.Manifest
import android.content.pm.PackageManager
import android.os.Build
import android.view.View
import android.view.accessibility.AccessibilityNodeInfo
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroidSize
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONObject
import java.util.Locale
import kotlin.math.abs
import kotlin.math.roundToInt
import kotlin.random.Random

fun Modifier.id(id: String): Modifier = testTag(id)

// AndroidView exposes the real View in AX instead of Compose's tagged virtual
// node. Publish the same author ID through the standard node-info property.
fun View.id(id: String) {
    accessibilityDelegate = object : View.AccessibilityDelegate() {
        override fun onInitializeAccessibilityNodeInfo(host: View, info: AccessibilityNodeInfo) {
            super.onInitializeAccessibilityNodeInfo(host, info)
            info.viewIdResourceName = id
        }
    }
}

@Composable
fun ScrollPage(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
        content = content,
    )
}

// ---- login ---------------------------------------------------------------

@Composable
fun LoginScreen() {
    val focus = LocalFocusManager.current
    var disabledTaps by remember { mutableIntStateOf(0) }
    var consent by remember { mutableStateOf(false) }
    var username by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    var nickname by remember { mutableStateOf("") }
    var punct by remember { mutableStateOf("") }
    var bio by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    var welcome by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    ScrollPage(Modifier.imePadding().id("lab-login-scroll")) {
        OutlinedTextField(username, { username = it }, Modifier.fillMaxWidth().id("lab-login-username"), label = { Text("Username") }, singleLine = true)
        OutlinedTextField(
            password, { password = it }, Modifier.fillMaxWidth().id("lab-login-password"), label = { Text("Password") }, singleLine = true,
            visualTransformation = PasswordVisualTransformation(), keyboardOptions = KeyboardOptions(keyboardType = androidx.compose.ui.text.input.KeyboardType.Password),
        )
        OutlinedTextField(nickname, { nickname = it }, Modifier.fillMaxWidth().id("lab-login-nickname"), label = { Text("Nickname") }, singleLine = true)
        Text("Nickname: $nickname", Modifier.id("lab-login-nickname-echo"))
        Text("Length: ${nickname.length}", Modifier.id("lab-login-nickname-length"))
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("Remember selection")
            Switch(consent, { consent = it }, Modifier.id("lab-form-consent"))
        }
        OutlinedTextField(punct, { punct = it }, Modifier.fillMaxWidth().id("lab-login-punct"), label = { Text("Punctuation") }, singleLine = true)
        Text("Punct: $punct", Modifier.id("lab-login-punct-echo"))
        OutlinedTextField(bio, { bio = it.take(2000) }, Modifier.fillMaxWidth().heightIn(min = 96.dp, max = 200.dp).id("lab-login-bio"), label = { Text("Bio") })
        Text("Bio: ${bio.length}/2000", Modifier.id("lab-login-bio-count"))
        Button(onClick = {
            // End editing when the form is submitted so the result stays visible
            // even when the password keyboard occupies most of the screen.
            focus.clearFocus()
            error = null; welcome = null
            val priorToken = LabAccount.token
            LabAccount.clear()
            when {
                username.isEmpty() -> error = "请输入用户名"
                password.length < 6 -> error = "密码至少 6 位"
                else -> scope.launch {
                    error = try {
                        val body = JSONObject().put("username", username).put("password", password).toString()
                        val (code, text) = Net.post("/api/login", body, priorToken)
                        when (code) {
                            200 -> { LabAccount.accept(JSONObject(text)); welcome = LabAccount.username; null }
                            401 -> "用户名或密码错误"
                            else -> "HTTP $code"
                        }
                    } catch (e: kotlinx.coroutines.CancellationException) { throw e }
                    catch (e: Exception) { "网络错误" }
                }
            }
        }, Modifier.id("lab-login-submit")) { Text("登录") }
        error?.let { Text(it, Modifier.id("lab-login-error"), color = MaterialTheme.colorScheme.error) }
        welcome?.let { Text("Welcome, $it", Modifier.id("lab-login-result")) }
        if (LabAccount.token.isNotEmpty()) {
            Button(onClick = { LabState.push("account") }, Modifier.id("lab-account-open")) { Text("My account") }
        }
        Button(onClick = { disabledTaps++ }, enabled = false, modifier = Modifier.id("lab-ui-disabled")) { Text("Disabled action") }
        Text("Disabled taps: $disabledTaps", Modifier.id("lab-ui-disabled-count"))
    }
}

// ---- list ----------------------------------------------------------------

@Composable
fun ListScreen() {
    var loaded by remember { mutableIntStateOf(100) }
    var refreshes by remember { mutableIntStateOf(0) }
    var refreshing by remember { mutableStateOf(false) }
    var selected by remember { mutableStateOf("none") }
    LaunchedEffect(refreshing) { if (refreshing) { delay(300); refreshing = false } }
    Column(Modifier.fillMaxSize()) {
        // Keep the fixed status above the list's expanded edge touch bounds,
        // including Compose's accessibility occlusion calculation.
        Row(
            Modifier.fillMaxWidth().zIndex(1f).background(MaterialTheme.colorScheme.surface).padding(horizontal = 16.dp),
            horizontalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Text("Refreshes: $refreshes", Modifier.id("lab-list-refresh-count"))
            Text("Selected: $selected", Modifier.id("lab-list-selected"))
        }
        PullToRefreshBox(refreshing, onRefresh = { refreshing = true; loaded = 100; refreshes++ }, Modifier.fillMaxSize()) {
            LazyColumn(Modifier.fillMaxSize().id("lab-list")) {
                item("carousel") {
                    LazyRow(Modifier.fillMaxWidth().height(96.dp).id("lab-carousel"), contentPadding = PaddingValues(8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        items(30) { n ->
                            Box(Modifier.size(120.dp, 80.dp).background(Color(0xFFE0E7FF)).id("lab-card-$n"), contentAlignment = Alignment.Center) { Text("Card $n") }
                        }
                    }
                }
                item("independent") {
                    Button(onClick = { LabState.push("panes") }, Modifier.id("lab-list-panes-open")) { Text("Independent lists") }
                }
                items(loaded, key = { it }) { n ->
                    TextButton(onClick = { selected = "$n" }, Modifier.fillMaxWidth().height(48.dp).id("lab-row-$n")) { Text("Row $n") }
                }
                item("footer") {
                    if (loaded < 1000) LaunchedEffect(loaded) { delay(300); loaded = (loaded + 100).coerceAtMost(1000) }
                    Text(if (loaded >= 1000) "End of list" else "Loaded $loaded/1000", Modifier.fillMaxWidth().padding(16.dp).id("lab-list-footer"))
                }
            }
        }
    }
}

@Composable
fun IndependentListsScreen() {
    Row(Modifier.fillMaxSize(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        for (side in listOf("left", "right")) {
            LazyColumn(Modifier.weight(1f).fillMaxHeight().id("lab-pane-$side")) {
                items(21) { index ->
                    Text("Repeated row $index", Modifier.fillMaxWidth().height(56.dp).padding(8.dp))
                }
            }
        }
    }
}

// ---- animations ----------------------------------------------------------

@Composable
fun AnimScreen() {
    val density = LocalDensity.current
    val offset = remember { Animatable(300f) }
    val alpha = remember { Animatable(0f) }
    var taps by rememberSaveable { mutableIntStateOf(0) }
    var detail by rememberSaveable { mutableStateOf(false) }
    var confirmed by rememberSaveable { mutableIntStateOf(0) }
    LaunchedEffect(Unit) {
        launch { alpha.animateTo(1f, tween(1200)) }
        offset.animateTo(0f, tween(1200))
    }
    Box(Modifier.fillMaxSize()) {
    ScrollPage {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(16.dp)) {
            Button(
                onClick = { taps++ },
                Modifier.offset { IntOffset(with(density) { offset.value.dp.roundToPx() }, 0) }.graphicsLayer { this.alpha = alpha.value }.id("lab-anim-enter"),
            ) { Text("Tap me") }
            CircularProgressIndicator(Modifier.id("lab-anim-spinner"))
        }
        Text("Taps: $taps", Modifier.id("lab-anim-count"))
        Button(onClick = { detail = true }, Modifier.id("lab-anim-push")) { Text("Open detail") }
        Text("Confirmed: $confirmed", Modifier.id("lab-anim-detail-result"))
        AnimatedVisibility(detail, enter = slideInHorizontally(tween(600)) { it }, exit = slideOutHorizontally(tween(600)) { it }) {
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.padding(16.dp)) {
                    Text("Detail")
                    Button(onClick = { confirmed++; detail = false }, Modifier.id("lab-anim-detail-confirm")) { Text("Confirm") }
                }
            }
        }
        Button({ LabState.rotation.open() }, Modifier.id("lab-rotation-open")) { Text("Rotation fixture") }
        Button({ LabState.push("readiness") }, Modifier.id("lab-anim-readiness-open")) { Text("Target readiness") }
    }
    if (LabState.rotation.presented) RotationFixtureScreen(LabState.rotation)
    }
}

// ---- overlays ------------------------------------------------------------

@Composable
fun OverlayScreen() {
    val context = LocalContext.current
    var dialog by remember { mutableStateOf(false) }
    var dialogResult by remember { mutableStateOf("none") }
    var sheet by remember { mutableStateOf(false) }
    var sheetResult by remember { mutableStateOf("none") }
    var toast by remember { mutableIntStateOf(0) }
    var mask by remember { mutableStateOf(true) }
    var maskedTaps by remember { mutableIntStateOf(0) }
    var temporaryMask by remember { mutableStateOf(false) }
    var temporaryTaps by remember { mutableIntStateOf(0) }
    var permission by remember { mutableStateOf("unknown") }
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { permission = if (it) "granted" else "denied" }
    LaunchedEffect(toast) { if (toast > 0) { delay(2000); toast = 0 } }
    LaunchedEffect(temporaryMask) {
        if (temporaryMask) {
            delay(3000)
            temporaryMask = false
        }
    }
    Box(Modifier.fillMaxSize()) {
        ScrollPage(Modifier.id("lab-overlay-scroll")) {
            Button(onClick = { dialog = true }, Modifier.id("lab-overlay-open-dialog")) { Text("Open dialog") }
            Text("Dialog: $dialogResult", Modifier.id("lab-overlay-dialog-result"))
            Button(onClick = { sheet = true }, Modifier.id("lab-overlay-open-sheet")) { Text("Open sheet") }
            Text("Sheet: $sheetResult", Modifier.id("lab-overlay-sheet-result"))
            Button(onClick = { toast++ }, Modifier.id("lab-overlay-show-toast")) { Text("Show toast") }
            Box {
                Button(onClick = { maskedTaps++ }, Modifier.id("lab-overlay-masked")) { Text("Masked action") }
                if (mask) {
                    // Translucent layer that swallows every tap aimed at the button below.
                    Box(Modifier.matchParentSize().zIndex(1f).background(Color.Black.copy(alpha = 0.4f)).pointerInput(Unit) { detectTapGestures { } }.id("lab-overlay-mask"))
                }
            }
            Text("Masked taps: $maskedTaps", Modifier.id("lab-overlay-masked-count"))
            Button(onClick = { mask = false }, Modifier.id("lab-overlay-unmask")) { Text("Remove mask") }
            Button(onClick = {
                if (Build.VERSION.SDK_INT < 33) permission = "granted"
                else if (context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) permission = "granted"
                else launcher.launch(Manifest.permission.POST_NOTIFICATIONS)
            }, Modifier.id("lab-overlay-permission")) { Text("Request permission") }
            Text("Permission: $permission", Modifier.id("lab-overlay-permission-result"))
            Box {
                Button(onClick = { temporaryTaps++ }, Modifier.id("lab-overlay-temporary-target")) { Text("Temporary action") }
                if (temporaryMask) {
                    Box(
                        Modifier.matchParentSize().zIndex(1f).background(Color.Black.copy(alpha = 0.4f))
                            .pointerInput(Unit) { detectTapGestures { } }.id("lab-overlay-temporary-mask")
                    )
                }
            }
            Button(onClick = { temporaryMask = true }, Modifier.id("lab-overlay-temporary-show")) { Text("Show temporary mask") }
            Text("Temporary taps: $temporaryTaps", Modifier.id("lab-overlay-temporary-count"))
        }
        if (toast > 0) {
            Text(
                "已保存",
                Modifier.align(Alignment.BottomCenter).padding(32.dp).background(Color(0xDD333333)).padding(horizontal = 16.dp, vertical = 8.dp).id("lab-toast"),
                color = Color.White,
            )
        }
    }
    if (dialog) {
        AlertDialog(
            onDismissRequest = { dialog = false; dialogResult = "cancelled" },
            modifier = ResourceIds.id("lab-dialog"),
            text = { Text("确认删除？") },
            confirmButton = { TextButton(onClick = { dialog = false; dialogResult = "confirmed" }, Modifier.id("lab-dialog-confirm")) { Text("确定") } },
            dismissButton = { TextButton(onClick = { dialog = false; dialogResult = "cancelled" }, Modifier.id("lab-dialog-cancel")) { Text("取消") } },
        )
    }
    if (sheet) {
        ModalBottomSheet(onDismissRequest = { sheet = false }, modifier = ResourceIds.id("lab-sheet")) {
            for (n in 0..2) {
                TextButton(onClick = { sheetResult = "Option $n"; sheet = false }, Modifier.fillMaxWidth().id("lab-sheet-option-$n")) { Text("Option $n") }
            }
            Spacer(Modifier.height(32.dp))
        }
    }
}

// ---- duplicates ----------------------------------------------------------

fun randomHex(): String = String.format(Locale.ROOT, "%08x", Random.nextInt())

@Composable
fun DupScreen() {
    val rows = remember { mutableStateListOf(*(0..9).toList().toTypedArray()) }
    var ids by remember { mutableStateOf((0..9).associateWith { randomHex() }) }
    var result by remember { mutableStateOf("Deleted: none") }
    ScrollPage {
        Button(onClick = { ids = (0..9).associateWith { randomHex() } }, Modifier.id("lab-dup-shuffle")) { Text("Shuffle ids") }
        Text(result, Modifier.id("lab-dup-result"))
        Text("Remaining: ${rows.size}", Modifier.id("lab-dup-count"))
        for (n in rows.toList()) {
            key(n) {
                Row(Modifier.fillMaxWidth().id("lab-dup-row-$n"), verticalAlignment = Alignment.CenterVertically) {
                    Text("Item $n", Modifier.weight(1f))
                    OutlinedButton(onClick = { rows.remove(n); result = "Deleted: Item $n" }, Modifier.id("lab-dup-delete-${ids.getValue(n)}")) { Text("删除") }
                }
            }
        }
    }
}

// ---- gestures ------------------------------------------------------------

@Composable
fun GestureScreen() {
    val order = remember { mutableStateListOf("A", "B", "C", "D", "E") }
    var dragging by remember { mutableStateOf<String?>(null) }
    var dragOffset by remember { mutableFloatStateOf(0f) }
    var scale by remember { mutableFloatStateOf(1f) }
    var menu by remember { mutableStateOf(false) }
    var menuResult by remember { mutableStateOf("none") }
    var doubles by remember { mutableIntStateOf(0) }
    var singles by remember { mutableIntStateOf(0) }
    val reorderRowHeight = 48.dp
    val rowPx = with(LocalDensity.current) { reorderRowHeight.toPx() }
    ScrollPage {
        Text("Order: ${order.joinToString(",")}", Modifier.id("lab-reorder-order"))
        Column {
            for (letter in order.toList()) {
                key(letter) {
                    val active = dragging == letter
                    Box(
                        Modifier.fillMaxWidth().height(reorderRowHeight)
                            .zIndex(if (active) 1f else 0f)
                            .offset { IntOffset(0, if (active) dragOffset.roundToInt() else 0) }
                            .background(if (active) Color(0xFFC7D2FE) else Color(0xFFF1F5F9))
                            .pointerInput(letter) {
                                detectVerticalDragGestures(
                                    onDragStart = { dragging = letter; dragOffset = 0f },
                                    onDragEnd = {
                                        val from = order.indexOf(letter)
                                        val to = (from + (dragOffset / rowPx).roundToInt()).coerceIn(0, order.lastIndex)
                                        if (from != to) order.add(to, order.removeAt(from))
                                        dragging = null; dragOffset = 0f
                                    },
                                    onDragCancel = { dragging = null; dragOffset = 0f },
                                ) { change, amount -> change.consume(); dragOffset += amount }
                            }
                            .id("lab-reorder-$letter"),
                        contentAlignment = Alignment.CenterStart,
                    ) { Text(letter, Modifier.padding(start = 16.dp)) }
                }
            }
        }
        Box(
            Modifier.fillMaxWidth().height(200.dp).background(Color(0xFFFFF7ED))
                .pointerInput(Unit) {
                    awaitEachGesture {
                        awaitFirstDown(requireUnconsumed = false)
                        var zoom = 1f
                        var transforming = false
                        do {
                            val event = awaitPointerEvent()
                            if (event.changes.any { it.isConsumed }) break
                            val change = event.calculateZoom()
                            zoom *= change
                            if (!transforming) {
                                val motion = abs(1 - zoom) * event.calculateCentroidSize(useCurrent = false)
                                transforming = motion > viewConfiguration.touchSlop
                            }
                            if (transforming) {
                                // Slop decides when this gesture owns input. Once it
                                // does, include its initial span change in the result.
                                scale = (scale * zoom).coerceIn(0.5f, 4f)
                                zoom = 1f
                                event.changes.forEach { if (it.position != it.previousPosition) it.consume() }
                            }
                        } while (event.changes.any { it.pressed })
                    }
                }
                .id("lab-gesture-image"),
            contentAlignment = Alignment.Center,
        ) {
            Box(Modifier.size(80.dp).graphicsLayer { scaleX = scale; scaleY = scale }.background(Color(0xFFF97316)))
        }
        Text(String.format(Locale.ROOT, "Scale: %.1f", scale), Modifier.id("lab-gesture-scale"))
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Box(Modifier.weight(1f)) {
                Surface(
                    Modifier.fillMaxWidth().combinedClickable(onClick = {}, onLongClick = { menu = true }).id("lab-gesture-press"),
                    color = MaterialTheme.colorScheme.primaryContainer,
                ) {
                    Text(
                        "Long press me",
                        Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 12.dp),
                        textAlign = TextAlign.Center,
                    )
                }
                DropdownMenu(menu, onDismissRequest = { menu = false }, modifier = ResourceIds) {
                    DropdownMenuItem(text = { Text("复制") }, onClick = { menuResult = "复制"; menu = false }, modifier = Modifier.id("lab-menu-copy"))
                    DropdownMenuItem(text = { Text("分享") }, onClick = { menuResult = "分享"; menu = false }, modifier = Modifier.id("lab-menu-share"))
                }
            }
            Surface(
                Modifier.weight(1f).combinedClickable(onClick = { singles++ }, onDoubleClick = { doubles++ }).id("lab-gesture-double"),
                color = MaterialTheme.colorScheme.secondaryContainer,
            ) {
                Text(
                    "Double tap me",
                    Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 12.dp),
                    textAlign = TextAlign.Center,
                )
            }
        }
        Text("Menu: $menuResult", Modifier.id("lab-gesture-menu-result"))
        Text("Double taps: $doubles", Modifier.id("lab-gesture-double-count"))
        Text("Single taps: $singles", Modifier.id("lab-gesture-single-count"))
    }
}

// ---- keyboard ------------------------------------------------------------

@Composable
fun KeyboardScreen() {
    var text by remember { mutableStateOf("") }
    var sent by remember { mutableStateOf("none") }
    var focused by remember { mutableStateOf(false) }
    val focus = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    // No imePadding on purpose: the keyboard covers lab-kb-input.
    Box(Modifier.fillMaxSize()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Button(onClick = { focus.clearFocus(); keyboard?.hide() }, Modifier.id("lab-kb-hide")) { Text("Hide keyboard") }
            Text("Focused: ${if (focused) "yes" else "no"}", Modifier.id("lab-kb-focused"))
            Text(if (sent == "none") "Sent: none" else "Sent: $sent", Modifier.id("lab-kb-result"))
        }
        OutlinedTextField(
            text, { text = it },
            Modifier.align(Alignment.BottomCenter).fillMaxWidth().padding(16.dp).onFocusChanged { focused = it.isFocused }.id("lab-kb-input"),
            label = { Text("Message") }, singleLine = true,
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
            keyboardActions = KeyboardActions(onSend = { sent = text; text = "" }),
        )
    }
}
