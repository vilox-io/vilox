package dev.vilox.mobile

import android.app.UiAutomation
import android.content.ContextWrapper
import android.database.sqlite.SQLiteDatabase
import android.graphics.Rect
import android.view.accessibility.AccessibilityNodeInfo
import java.io.File
import java.util.IdentityHashMap
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.annotation.RealObject
import org.robolectric.annotation.SQLiteMode
import org.robolectric.shadows.ShadowAccessibilityNodeInfo
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation

/** Real traversal/ownership code, with controlled platform handles and failures. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 32, 35], shadows = [NativeTemporaryNodesTest.Node::class, NativeTemporaryNodesTest.Automation::class])
@SQLiteMode(SQLiteMode.Mode.NATIVE)
@Suppress("DEPRECATION")
class NativeTemporaryNodesTest {
    private lateinit var directory: File
    private lateinit var journal: Journal
    private lateinit var capture: NativeCapture

    @Before fun open() {
        Node.children.clear(); Node.recycles.clear(); Node.failedText = null; Automation.root = null
        directory = kotlin.io.path.createTempDirectory("vilox-temporary-nodes-").toFile()
        val context = object : ContextWrapper(RuntimeEnvironment.getApplication()) {
            override fun getFilesDir() = directory
        }
        journal = Journal(context, "controller", "device") { "68b95eb4-f1ed-4f5a-93ea-bd340e15e0d5" }
        capture = NativeCapture(ShadowInstrumentation.getInstrumentation().uiAutomation, journal)
    }

    @After fun close() {
        Journal::class.java.getDeclaredField("db").apply { isAccessible = true }
            .let { (it.get(journal) as SQLiteDatabase).close() }
        directory.deleteRecursively()
        Node.children.clear(); Node.failedText = null; Automation.root = null
    }

    private fun node(label: String) = AccessibilityNodeInfo.obtain().apply {
        text = label; packageName = "dev.vilox.demo"; className = "android.widget.TextView"
        isEnabled = true; isVisibleToUser = true
        setBoundsInScreen(Rect(0, 0, 100, 100))
        shadowOf(this).setRefreshReturnValue(true)
    }

    @Test fun successfulTemporaryTreeReleasesEveryOwnedHandleOnce() {
        val root = node("root"); val child = node("child")
        Node.children[root] = listOf(child, child)
        val tree = capture.temporaryTree(root, 100, 100, "temporary")
        assertEquals(2, tree.getJSONObject(0).getJSONArray("children").length())
        assertEquals(1, Node.recycles[root]); assertEquals(1, Node.recycles[child])
    }

    @Test fun throwingTraversalReleasesVisitedOwnedNodesAndKeepsBorrowedFrameHandlesAlive() {
        val retained = node("retained"); val retainedChild = node("retained-child"); val temporary = node("temporary-child")
        Node.children[retained] = listOf(retainedChild, temporary)
        Node.failedText = temporary
        assertThrows(IllegalStateException::class.java) {
            capture.temporaryTree(retained, 100, 100, "temporary", listOf(retained, retainedChild))
        }
        assertNull(Node.recycles[retained]); assertNull(Node.recycles[retainedChild])
        assertEquals(1, Node.recycles[temporary])
        assertTrue(retained.refresh()); assertEquals("retained", retained.text.toString())
        assertTrue(retainedChild.refresh()); assertEquals("retained-child", retainedChild.text.toString())
    }

    @Test fun failureInOwnedRootStillReleasesTheWholeVisitedTree() {
        val root = node("root"); val child = node("child")
        Node.children[root] = listOf(child); Node.failedText = root
        assertThrows(IllegalStateException::class.java) { capture.temporaryTree(root, 100, 100, "temporary") }
        assertEquals(1, Node.recycles[root]); assertEquals(1, Node.recycles[child])
    }

    @Test fun scopedPlatformRootIsReleasedOnSuccessAndOnException() {
        val ui = ShadowInstrumentation.getInstrumentation().uiAutomation
        for (failure in listOf(false, true)) {
            val root = node("root"); Automation.root = root
            if (failure) assertThrows(IllegalStateException::class.java) {
                ui.withActiveAccessibilityRoot { check(it === root); error("read failed") }
            } else assertEquals("root", ui.withActiveAccessibilityRoot { it!!.text.toString() })
            assertEquals(1, Node.recycles[root])
        }
    }

    @Implements(AccessibilityNodeInfo::class)
    class Node : ShadowAccessibilityNodeInfo() {
        @RealObject private lateinit var actual: AccessibilityNodeInfo
        companion object {
            val children = IdentityHashMap<AccessibilityNodeInfo, List<AccessibilityNodeInfo>>()
            val recycles = IdentityHashMap<AccessibilityNodeInfo, Int>()
            var failedText: AccessibilityNodeInfo? = null
        }
        @Implementation override fun getChildCount(): Int = children[actual]?.size ?: 0
        @Implementation override fun getChild(index: Int): AccessibilityNodeInfo? = children[actual]?.get(index)
        @Implementation override fun getText(): CharSequence? {
            if (actual === failedText) error("controlled platform read failure")
            return super.getText()
        }
        @Implementation override fun recycle() {
            recycles[actual] = (recycles[actual] ?: 0) + 1
            super.recycle()
        }
    }

    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object { var root: AccessibilityNodeInfo? = null }
        @Implementation protected fun getRootInActiveWindow(): AccessibilityNodeInfo? = root
    }
}
