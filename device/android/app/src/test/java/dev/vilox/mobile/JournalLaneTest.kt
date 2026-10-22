package dev.vilox.mobile

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class JournalLaneTest {
    private val current = "6b63da26-8711-4cf2-b786-cd258b0dbbe2"
    private val previous = "bfd3f9eb-e979-43b8-bbbf-af128cf5dd0b"
    @Test fun currentUnfinishedInputKeepsTheLaneBusyAcrossFences() {
        assertTrue(journalLaneBusy(current, "in_flight", current))
        assertTrue(journalLaneBusy(current.uppercase(), "in_flight", current))
        assertFalse(journalLaneBusy(current, "native_settled_ok", current))
    }
    @Test fun historicalUnknownDoesNotOccupyANewProviderLane() {
        assertFalse(journalLaneBusy(previous, "in_flight", current))
        assertTrue(journalLaneBusy("", "in_flight", current))
        assertTrue(journalLaneBusy("unidentified-owner", "in_flight", current))
    }
}
