package dev.vilox.mobile

import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class NativeSelectorTest {
    @Test fun sharedNativeSelectorCorpusUsesTheSameAuthoritativeVectors() {
        val corpus = javaClass.classLoader!!.getResourceAsStream("native-selector-cases.json")
            .let { requireNotNull(it) { "shared selector corpus was not packaged" } }
            .bufferedReader().use { JSONObject(it.readText()) }
        val cases = corpus.getJSONArray("cases")
        for (i in 0 until cases.length()) {
            val case = cases.getJSONObject(i)
            val name = case.getString("name")
            val selector = case.getJSONObject("selector")
            NativeSelector.validatePortable(selector)
            val resolve = { NativeSelector(corpus.getJSONArray("tree")) {}.resolve(selector).map { it.getString("nodeId") } }
            if (case.optBoolean("unavailable")) {
                val error = assertThrows(name, IllegalArgumentException::class.java) { resolve() }
                assertEquals(name, "selector facts unavailable", error.message)
            } else {
                val expected = case.getJSONArray("matches").let { matches -> (0 until matches.length()).map { matches.getString(it) } }
                assertEquals(name, expected, resolve())
            }
        }
    }
    private fun node(ref: String, id: String, text: String, children: JSONArray = JSONArray()) = JSONObject()
        .put("nodeId", ref).put("id", id).put("text", text).put("enabled", true).put("children", children)
    private val tree = JSONArray().put(node("act:0", "list", "Products", JSONArray()
        .put(node("act:0/0", "row", "First", JSONArray().put(node("act:0/0/0", "price", "$10"))))
        .put(node("act:0/1", "row", "Second", JSONArray().put(node("act:0/1/0", "price", "$20"))))))
    private fun resolve(json: String) = NativeSelector(tree) {}.resolve(JSONObject(json)).map { it.getString("nodeId") }
    private fun resolve(tree: JSONArray, json: String) = NativeSelector(tree) {}.resolve(JSONObject(json)).map { it.getString("nodeId") }
    private fun unknown(tree: JSONArray, json: String) {
        val failure = assertThrows(IllegalArgumentException::class.java) { resolve(tree, json) }
        assertEquals("selector facts unavailable", failure.message)
    }

    @Test fun exactAndContainsIdentityHaveDifferentSemantics() {
        assertEquals(listOf("act:0/0"), resolve("""{"id":"row","text":"First"}"""))
        assertTrue(resolve("""{"text":"Fir"}""").isEmpty())
        assertEquals(listOf("act:0/0"), resolve("""{"text":{"mode":"contains","value":"Fir"}}"""))
    }
    @Test fun booleanAndOrPreserveTreeOrderWithoutDuplicatingMatches() {
        assertEquals(listOf("act:0/0", "act:0/1"), resolve("""{"kind":"or","locators":[{"id":"row"},{"text":"First"}]}"""))
        assertEquals(listOf("act:0/1"), resolve("""{"kind":"and","locators":[{"id":"row"},{"text":"Second"}]}"""))
    }
    @Test fun descendantFilterScopedHasAndNegativeNthUseActualChildren() {
        assertEquals(listOf("act:0/1/0"), resolve("""{"kind":"descendant","ancestor":{"text":"Second"},"locator":{"id":"price"}}"""))
        assertEquals(listOf("act:0/0"), resolve("""{"kind":"filter","locator":{"id":"row"},"hasText":"First $10","has":{"id":"price"},"hasNot":{"text":"$20"}}"""))
        assertEquals(listOf("act:0/1"), resolve("""{"kind":"nth","locator":{"id":"row"},"index":-1}"""))
        assertTrue(resolve("""{"kind":"nth","locator":{"id":"row"},"index":5}""").isEmpty())
    }
    @Test fun missingFactsAndUnsupportedPortableSyntaxAreNotManufacturedAsNonMatches() {
        assertThrows(IllegalArgumentException::class.java) { resolve("""{"checked":false}""") }
        for (selector in listOf("""{"nodeId":"act:0"}""", """{"text":{"mode":"regex","pattern":"a+"}}""")) {
            assertThrows(IllegalArgumentException::class.java) { NativeSelector.validatePortable(JSONObject(selector)) }
        }
    }
    @Test fun unavailableLeafFactsOverrideExportedPlaceholderValues() {
        val tree = JSONArray().put(node("act:0", "row", "First").put("enabled", false)
            .put("unavailableFields", JSONArray(listOf("text", "enabled"))))
        unknown(tree, """{"text":"First"}""")
        unknown(tree, """{"text":"Different"}""")
        unknown(tree, """{"enabled":false}""")
        unknown(tree, """{"enabled":true}""")
    }
    @Test fun knownNoDominatesUnknownAndKnownYesDominatesUnknownInBooleanComposition() {
        val tree = JSONArray().put(node("act:0", "row", "First").put("unavailableFields", JSONArray(listOf("text"))))
        assertTrue(resolve(tree, """{"id":"absent","text":"First"}""").isEmpty())
        assertTrue(resolve(tree, """{"kind":"and","locators":[{"text":"First"},{"id":"absent"}]}""").isEmpty())
        assertTrue(resolve(tree, """{"kind":"and","locators":[{"id":"absent"},{"text":"First"}]}""").isEmpty())
        assertEquals(listOf("act:0"), resolve(tree, """{"kind":"or","locators":[{"text":"First"},{"id":"row"}]}"""))
    }
    @Test fun unknownSubtreeTextStaysUnknownForBothPositiveAndNegativeTextFilters() {
        val child = node("act:0/0", "price", "").put("unavailableFields", JSONArray(listOf("text")))
        val tree = JSONArray().put(node("act:0", "card", "Title", JSONArray().put(child)))
        unknown(tree, """{"kind":"filter","locator":{"id":"card"},"hasText":"Title"}""")
        unknown(tree, """{"kind":"filter","locator":{"id":"card"},"hasNotText":"missing"}""")
        unknown(tree, """{"kind":"filter","locator":{"id":"card"},"hasNotText":"Title"}""")
        assertTrue(resolve(tree, """{"kind":"filter","locator":{"id":"card"},"has":{"id":"absent"},"hasText":"Title"}""").isEmpty())
        assertTrue(resolve(tree, """{"kind":"filter","locator":{"id":"card"},"hasNot":{"id":"price"},"hasNotText":"missing"}""").isEmpty())
    }
    @Test fun hasNotCannotTurnAnUnknownChildFactIntoCertainAbsence() {
        val child = node("act:0/0", "toggle", "").put("checked", false).put("unavailableFields", JSONArray(listOf("checked")))
        val tree = JSONArray().put(node("act:0", "card", "Title", JSONArray().put(child)))
        unknown(tree, """{"kind":"filter","locator":{"id":"card"},"hasNot":{"checked":true}}""")
        unknown(tree, """{"kind":"filter","locator":{"id":"card"},"hasNot":{"checked":false}}""")
        unknown(tree, """{"kind":"nth","locator":{"kind":"filter","locator":{"id":"card"},"hasNot":{"checked":true}},"index":0}""")
    }
    @Test fun nthCannotSelectFromAMatchSetContainingUnknownFacts() {
        val tree = JSONArray().put(node("act:0", "row", "Known").put("checked", false))
            .put(node("act:1", "row", "Unknown").put("checked", false).put("unavailableFields", JSONArray(listOf("checked"))))
        unknown(tree, """{"kind":"nth","locator":{"id":"row","checked":false},"index":0}""")
        unknown(tree, """{"kind":"nth","locator":{"id":"row","checked":false},"index":-1}""")
    }
    @Test fun availableFalseIsAKnownFactInLeavesNegativeExistenceAndNth() {
        val child = node("act:0/0", "toggle", "").put("checked", false)
        val tree = JSONArray().put(node("act:0", "card", "Title", JSONArray().put(child)))
        assertEquals(listOf("act:0/0"), resolve(tree, """{"id":"toggle","checked":false}"""))
        assertEquals(listOf("act:0"), resolve(tree, """{"kind":"filter","locator":{"id":"card"},"hasNot":{"checked":true}}"""))
        assertEquals(listOf("act:0/0"), resolve(tree, """{"kind":"nth","locator":{"id":"toggle","checked":false},"index":0}"""))
    }
}
