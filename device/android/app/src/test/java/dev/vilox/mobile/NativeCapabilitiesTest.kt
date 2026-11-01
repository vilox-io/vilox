package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class NativeCapabilitiesTest {
    @Test fun olderSupportedSystemsDoNotAdmitPointerOperationsWithoutExactOwnedTouchRegions() {
        for (sdk in listOf(24, 25, 26, 29)) for (operation in listOf("tap", "longPress", "doubleTap", "swipe", "gesture", "drag", "pinch")) {
            val support = nativeOperationSupport(operation, sdk)
            assertEquals("$sdk $operation", "unsupported", support.status)
            assertEquals("Android API $sdk does not expose the exact owned window touch region required for pointer input", support.basis)
        }
    }

    @Test fun api30AndNewerExposePointerOperationsWhoseGeometryCanBeValidated() {
        for (sdk in listOf(30, 35, 36)) for (operation in listOf("tap", "longPress", "doubleTap", "swipe", "gesture", "drag", "pinch")) {
            val support = nativeOperationSupport(operation, sdk)
            assertEquals("$sdk $operation", "available", support.status)
            assertEquals("UiAutomation exposes this operation; completion is returned by the current RPC", support.basis)
        }
    }

    @Test fun api29KeyAndBackgroundRetainTheirActualNonPointerCapability() {
        for (operation in listOf("key", "background", "type")) {
            val support = nativeOperationSupport(operation, 29)
            assertEquals("available", support.status)
            assertFalse(support.basis.contains("API 29"))
        }
    }
}
