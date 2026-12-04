package com.github.kanocz.lansync

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SyncerRulesTest {
    @Test fun cancelsWhenAddressChanges() {
        assertTrue(shouldCancel("192.168.1.10:7443", ""))
        assertTrue(shouldCancel("192.168.1.10:7443", "10.8.0.1:7443"))
        assertFalse(shouldCancel("192.168.1.10:7443", "192.168.1.10:7443"))
    }

    @Test fun busyIsNotAnError() {
        assertEquals(Outcome.BUSY, outcome(ran = false, error = null))
        assertEquals(Outcome.DONE, outcome(ran = true, error = null))
        assertEquals(Outcome.FAILED, outcome(ran = true, error = "folder \"docs\": connection refused"))
        assertEquals(Outcome.FAILED, outcome(ran = false, error = "key: got 2 bytes, want 32"))
    }
}
