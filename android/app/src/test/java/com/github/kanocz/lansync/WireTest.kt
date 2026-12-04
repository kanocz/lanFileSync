package com.github.kanocz.lansync

import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test

// The fixture is shared with the Go and Swift tests.
val fixture: List<String> = File("../../cmd/lansync/testdata/ui-events.jsonl").readLines()

class WireTest {
    @Test fun fixtureDecodes() {
        assertEquals(10, fixture.size)
        val events = fixture.map { assertNotNull(it, decodeEvent(it)); decodeEvent(it)!! }
        assertEquals(
            listOf("hello", "network", "network", "syncing", "synced", "synced", "error", "error", "conflict", "ask-ssid"),
            events.map { it.event },
        )
        assertEquals("192.168.1.10:7443", events[1].server)
        assertNull(events[2].server)
        assertEquals("keepass", events[3].folder)
        assertEquals(emptyList<String>(), events[4].conflicts)
        assertEquals(listOf("db/passwords.conflict-mac-20261204-153000.kdbx"), events[5].conflicts)
        assertEquals("folder \"keepass\": connection refused", events[6].error)
        assertNull(events[6].path)
        assertEquals("отчёт 1.txt", events[7].path)
        assertEquals("db/passwords.conflict-mac-20261204-153000.kdbx", events[8].path)
    }

    @Test fun garbageIsNull() {
        for (line in listOf("not json", "", "[]", "{}", "{\"event\":5}", "{\"event\":\"\"}")) {
            assertNull(line, decodeEvent(line))
        }
    }
}
