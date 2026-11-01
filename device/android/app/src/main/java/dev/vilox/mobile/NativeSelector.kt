package dev.vilox.mobile

import org.json.JSONArray
import org.json.JSONObject

/** An exported placeholder never overrides the producer's explicit unknown fact. */
internal object NativeNodeFacts {
    val targetFields = listOf("id", "class", "package", "role", "text", "label", "placeholder", "hint", "bounds", "enabled", "visible", "clickable", "editable", "inputProtection", "checked", "selected", "focused", "scrollable")

    fun unavailable(node: JSONObject, fields: Collection<String>): Boolean {
        val unavailable = node.optJSONArray("unavailableFields") ?: return false
        return (0 until unavailable.length()).any { unavailable.getString(it) in fields }
    }
    fun value(node: JSONObject, field: String): Any? = if (unavailable(node, listOf(field))) null
        else node.opt(field).takeUnless { it == JSONObject.NULL }
}

/** Portable IR over one complete native tree; hierarchy always comes from children. */
internal class NativeSelector(tree: JSONArray, private val current: () -> Unit) {
    companion object {
        fun validatePortable(selector: JSONObject) {
            var expressions = 0
            fun walk(value: JSONObject, depth: Int) {
                require(depth <= 8 && ++expressions <= 64) { "selector expression budget" }
                require(!value.has("nodeId")) { "capture-local selector is not portable" }
                for (key in listOf("text", "label", "placeholder", "hint", "hasText", "hasNotText")) {
                    require(value.optJSONObject(key)?.optString("mode") != "regex") { "selector requires shared RE2" }
                }
                for (key in listOf("locator", "ancestor", "has", "hasNot")) value.optJSONObject(key)?.let { walk(it, depth + 1) }
                value.optJSONArray("locators")?.let { for (i in 0 until it.length()) walk(it.getJSONObject(i), depth + 1) }
            }
            walk(selector, 1)
        }
    }
    private data class Node(val value: JSONObject, val parent: Int)
    private val nodes = mutableListOf<Node>()
    private var work = 0
    private var textBytes = 0L
    init {
        fun flatten(tree: JSONArray, parent: Int) {
            for (i in 0 until tree.length()) {
                val node = tree.getJSONObject(i)
                val index = nodes.size
                nodes.add(Node(node, parent))
                flatten(node.getJSONArray("children"), index)
            }
        }
        flatten(tree, -1)
    }
    private fun tick() { current(); require(++work <= 1_000_000) { "selector evaluation budget" } }
    private fun descendants(parent: Int, domain: List<Int>) = domain.filter { index ->
        var p = nodes[index].parent
        while (p >= 0 && p != parent) { tick(); p = nodes[p].parent }
        p == parent
    }
    private fun text(value: String, matcher: Any, contains: Boolean = false): Boolean {
        textBytes += value.toByteArray(Charsets.UTF_8).size
        require(textBytes <= 67_108_864) { "selector text evaluation budget" }
        return when (matcher) {
        is String -> if (contains) value.contains(matcher) else value == matcher
        is JSONObject -> when (matcher.getString("mode")) {
            "contains" -> value.contains(matcher.getString("value"))
            // Java Pattern does not implement the shared RE2 contract or an
            // interruptible deadline. Reject before effects rather than diverge.
            else -> throw IllegalArgumentException("Android Act regex requires a shared RE2 implementation")
        }
        else -> throw IllegalArgumentException("text matcher required")
        }
    }
    fun resolve(selector: JSONObject): List<JSONObject> {
        val matches = evaluate(selector, nodes.indices.toList(), 1)
        require(matches.values.none { it == null }) { "selector facts unavailable" }
        return nodes.indices.filter { matches[it] == true }.map { nodes[it].value }
    }
    private fun and(left: Boolean?, right: Boolean?): Boolean? = when {
        left == false || right == false -> false
        left == null || right == null -> null
        else -> true
    }
    private fun or(left: Boolean?, right: Boolean?): Boolean? = when {
        left == true || right == true -> true
        left == null || right == null -> null
        else -> false
    }
    private fun evaluate(selector: JSONObject, domain: List<Int>, depth: Int): Map<Int, Boolean?> {
        tick(); require(depth <= 8) { "selector depth budget" }
        return when (selector.optString("kind")) {
            "and", "or" -> {
                val conjunction = selector.getString("kind") == "and"
                val locators = selector.getJSONArray("locators")
                var result: Map<Int, Boolean?> = domain.associateWith { conjunction }
                for (i in 0 until locators.length()) {
                    val branch = evaluate(locators.getJSONObject(i), domain, depth + 1)
                    result = domain.associateWith { tick(); if (conjunction) and(result[it], branch[it]) else or(result[it], branch[it]) }
                }
                result
            }
            "nth" -> {
                val base = evaluate(selector.getJSONObject("locator"), domain, depth + 1)
                if (base.values.any { it == null }) domain.associateWith { if (base[it] == false) false else null }
                else {
                    val indices = domain.filter { base[it] == true }
                    val requested = selector.getInt("index")
                    val index = if (requested < 0) indices.size + requested else requested
                    val selected = indices.getOrNull(index)
                    domain.associateWith { it == selected }
                }
            }
            "descendant" -> {
                val ancestors = evaluate(selector.getJSONObject("ancestor"), domain, depth + 1)
                val base = evaluate(selector.getJSONObject("locator"), domain, depth + 1)
                domain.associateWith { index ->
                    var p = nodes[index].parent
                    var ancestor: Boolean? = false
                    while (p >= 0) { tick(); ancestor = or(ancestor, ancestors[p] ?: if (p in domain) null else false); p = nodes[p].parent }
                    and(base[index], ancestor)
                }
            }
            "filter" -> {
                val base = evaluate(selector.getJSONObject("locator"), domain, depth + 1)
                domain.associateWith { index ->
                    var result = base[index]
                    if (result != false) {
                        val children = descendants(index, domain)
                        for (key in listOf("has", "hasNot")) if (selector.has(key)) {
                            val matches = evaluate(selector.getJSONObject(key), children, depth + 1)
                            val exists = matches.values.fold<Boolean?, Boolean?>(false, ::or)
                            result = and(result, if (key == "hasNot") exists?.not() else exists)
                        }
                        if (selector.has("hasText") || selector.has("hasNotText")) {
                            val parts = (listOf(index) + children).map { tick(); NativeNodeFacts.value(nodes[it].value, "text") as? String }
                            val combined = if (parts.any { it == null }) null else {
                                val known = parts.filterNotNull()
                                require(known.sumOf { it.toByteArray(Charsets.UTF_8).size.toLong() + 1 } <= 67_108_864 - textBytes) { "selector text evaluation budget" }
                                known.joinToString(" ")
                            }
                            for (key in listOf("hasText", "hasNotText")) if (selector.has(key)) {
                                val matches = combined?.let { text(it, selector.get(key), true) }
                                result = and(result, if (key == "hasNotText") matches?.not() else matches)
                            }
                        }
                    }
                    result
                }
            }
            "" -> domain.associateWith { index ->
                val node = nodes[index].value
                var result: Boolean? = true
                for (key in selector.keys()) {
                    tick()
                    require(key != "nodeId") { "capture-local selectors are not portable" }
                    val expected = selector.get(key)
                    val value = NativeNodeFacts.value(node, key)
                    val match = if (expected is Boolean) (value as? Boolean)?.let { it == expected }
                        else (value as? String)?.let { text(it, expected) }
                    result = and(result, match)
                }
                result
            }
            else -> throw IllegalArgumentException("selector kind unsupported")
        }
    }
}
