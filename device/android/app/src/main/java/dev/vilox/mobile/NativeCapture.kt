package dev.vilox.mobile

import android.app.UiAutomation
import android.graphics.Rect
import android.util.Base64
import android.view.accessibility.AccessibilityNodeInfo
import java.io.ByteArrayOutputStream
import java.util.concurrent.atomic.AtomicLong
import org.json.JSONArray
import org.json.JSONObject

class NativeCapture(private val ui: UiAutomation, private val journal: Journal) {
    private val seq = AtomicLong()
    private data class Frame(val app: String, val epoch: String, val width: Int, val height: Int, val nodes: JSONArray)
    private val frames = linkedMapOf<String, Frame>()
    private fun bounds(node: AccessibilityNodeInfo) = Rect().also { node.getBoundsInScreen(it) }
    private class Budget(var nodes: Int = 0)

    private fun tree(node: AccessibilityNodeInfo?, width: Int, height: Int, capture: String,
                     path: String = "0", budget: Budget = Budget()): JSONArray {
        val result = JSONArray()
        if (node == null) return result
        budget.nodes++
        require(budget.nodes <= 10000 && path.count { it == '/' } < 64) { "capture tree exceeds budget" }
        val box = bounds(node)
        val children = JSONArray()
        for (index in 0 until node.childCount) {
            val found = tree(node.getChild(index), width, height, capture, "$path/$index", budget)
            for (child in 0 until found.length()) children.put(found.get(child))
        }
        result.put(JSONObject().put("nodeId", "$capture:$path").put("id", node.viewIdResourceName ?: "")
            .put("text", if (node.isPassword) "" else node.text?.toString() ?: "")
            .put("class", node.className?.toString() ?: "").put("package", node.packageName?.toString() ?: "")
            .put("bounds", JSONArray(listOf(box.left.coerceIn(0, width), box.top.coerceIn(0, height),
                box.right.coerceIn(0, width), box.bottom.coerceIn(0, height))))
            .put("sensitive", node.isPassword).put("enabled", node.isEnabled).put("clickable", node.isClickable)
            .put("children", children))
        return result
    }

    fun observe(): JSONObject {
        val epoch = journal.epoch()
        val root = ui.rootInActiveWindow
        val app = root?.packageName?.toString() ?: "unknown"
        val image = ui.takeScreenshot() ?: error("screenshot unavailable")
        val capture = seq.incrementAndGet().toString()
        try {
            val output = ByteArrayOutputStream()
            check(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output))
            val nodes = tree(root, image.width, image.height, capture)
            require(ui.rootInActiveWindow?.packageName?.toString() == root?.packageName?.toString() && epoch == journal.epoch()) { "application or epoch changed during capture" }
            synchronized(frames) {
                frames[capture] = Frame(app, epoch, image.width, image.height, nodes)
                while (frames.size > 16) frames.remove(frames.keys.first())
            }
            return JSONObject().put("tree", nodes).put("screenshot", Base64.encodeToString(output.toByteArray(), Base64.NO_WRAP))
                .put("appContext", app)
                .put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(image.width, image.height)))
                    .put("logicalSize", JSONArray(listOf(image.width, image.height)))
                    .put("orientation", if (image.width > image.height) "landscape" else "portrait")
                    .put("transform", JSONArray(listOf(1, 0, 0, 1, 0, 0))))
                .put("captureSeq", capture).put("providerInstance", journal.providerInstance).put("epoch", epoch)
        } finally { image.recycle() }
    }

    private fun frame(command: JSONObject): Frame {
        val given = command.optJSONObject("observation") ?: error("observation required")
        val source = synchronized(frames) { frames[given.getString("captureSeq")] } ?: error("capture expired")
        require(given.getString("providerInstance") == journal.providerInstance && given.getString("epoch") == source.epoch)
        require(given.getString("appContext") == source.app)
        val size = given.getJSONObject("viewport").getJSONArray("physicalSize")
        require(size.length() == 2 && size.getInt(0) == source.width && size.getInt(1) == source.height)
        return source
    }

    fun validate(command: JSONObject, allowed: List<String>) {
        val params = command.getJSONObject("params")
        val app = params.getString("app")
        require(app in allowed) { "App outside explicit native scope" }
        val operation = command.getString("operation")
        if (operation in listOf("launch", "terminate")) return
        val source = frame(command)
        val current = ui.rootInActiveWindow
        require(current?.packageName?.toString() == app && source.app == app) { "application changed" }
        val image = ui.takeScreenshot() ?: error("geometry unavailable")
        try { require(source.width == image.width && source.height == image.height) { "geometry changed" } }
        finally { image.recycle() }
        require(source.epoch == journal.epoch() && command.getString("epoch") == source.epoch)
        fun validPoint(x: Double, y: Double) = x.isFinite() && y.isFinite() && x >= 0 && y >= 0 && x < source.width && y < source.height
        if (params.has("x") || params.has("y")) require(validPoint(params.getDouble("x"), params.getDouble("y"))) { "coordinates outside capture" }
        if (operation in listOf("gesture", "swipe")) {
            for (key in listOf("from", "to")) {
                val point = params.getJSONArray(key)
                require(point.length() == 2 && validPoint(point.getDouble(0), point.getDouble(1))) { "gesture coordinates outside capture" }
            }
        }
    }

    private fun select(nodes: JSONArray, selector: JSONObject): List<JSONObject> {
        val found = mutableListOf<JSONObject>()
        for (index in 0 until nodes.length()) {
            val node = nodes.getJSONObject(index)
            var match = selector.length() > 0
            for (key in selector.keys()) match = match && key in listOf("nodeId", "id", "text") && node.optString(key) == selector.getString(key)
            if (match) found.add(node)
            found.addAll(select(node.getJSONArray("children"), selector))
        }
        return found
    }
    private fun sameNode(live: JSONObject, source: JSONObject): Boolean =
        listOf("id", "text", "class", "bounds", "sensitive", "enabled", "clickable").all { live.get(it).toString() == source.get(it).toString() }
    private fun matching(nodes: JSONArray, source: JSONObject): List<JSONObject> {
        val out = mutableListOf<JSONObject>()
        for (index in 0 until nodes.length()) {
            val node = nodes.getJSONObject(index)
            if (sameNode(node, source)) out.add(node)
            out.addAll(matching(node.getJSONArray("children"), source))
        }
        return out
    }
    fun point(params: JSONObject, command: JSONObject): Pair<Float, Float> {
        if (params.has("x") && params.has("y")) return params.getDouble("x").toFloat() to params.getDouble("y").toFloat()
        val source = frame(command)
        val selected = select(source.nodes, params.getJSONObject("selector"))
        require(selected.size == 1 && selected[0].getBoolean("enabled")) { "selector must resolve to one captured enabled element" }
        val live = tree(ui.rootInActiveWindow, source.width, source.height, "live")
        require(matching(live, selected[0]).size == 1) { "selected element changed since capture" }
        val box = selected[0].getJSONArray("bounds")
        require(box.getInt(2) > box.getInt(0) && box.getInt(3) > box.getInt(1)) { "selected element outside viewport" }
        return ((box.getDouble(0) + box.getDouble(2)) / 2).toFloat() to ((box.getDouble(1) + box.getDouble(3)) / 2).toFloat()
    }
}
