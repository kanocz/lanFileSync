package com.github.kanocz.lansync

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

private const val COPY = "db/passwords.conflict-mac-20261204-153000.kdbx"

private fun ev(event: String, folder: String? = null, path: String? = null, error: String? = null,
               server: String? = null, conflicts: List<String> = emptyList()) =
    CoreEvent(event, folder, path, error, server, conflicts)

private fun Status.all(vararg events: CoreEvent, now: Long = 1000) =
    events.fold(this) { s, e -> s.apply(e, now) }

private val home = Status().withFolders(listOf("keepass", "docs")).apply(ev("network", server = "192.168.1.10:7443"), 0)

class StatusTest {
    @Test fun syncedSetsTimeAndConflicts() {
        val s = home.all(ev("syncing", "keepass"), ev("synced", "keepass", conflicts = listOf(COPY)), now = 42)
        val f = s.folders.single { it.name == "keepass" }
        assertEquals(FolderState.OK, f.state)
        assertEquals(42L, f.lastSync)
        assertEquals(listOf(COPY), f.conflicts)
        assertEquals(Summary.OK, summary(s, configured = true, fileAccess = true))
        assertEquals("Synced · 192.168.1.10:7443", headline(s, Summary.OK))
    }

    @Test fun syncingShows() {
        val s = home.all(ev("syncing", "docs"))
        assertEquals(Summary.SYNCING, summary(s, true, true))
        assertEquals("Syncing… · 192.168.1.10:7443", headline(s, Summary.SYNCING))
    }

    @Test fun networkWithoutServerIsOffline() {
        val s = home.all(ev("syncing", "keepass"), ev("network"))
        assertNull(s.server)
        assertEquals(FolderState.IDLE, s.folders[0].state)
        assertEquals(Summary.OFFLINE, summary(s, true, true))
        assertEquals("No matching network", headline(s, Summary.OFFLINE))
    }

    @Test fun networkKeepsFinishedFolders() {
        val s = home.all(ev("syncing", "keepass"), ev("synced", "keepass"), ev("network", server = "10.8.0.1:7443"))
        assertEquals(FolderState.OK, s.folders[0].state)
    }

    @Test fun folderErrorIsError() {
        val s = home.all(ev("syncing", "keepass"), ev("error", "keepass", error = "connection refused"))
        val f = s.folders[0]
        assertEquals(FolderState.FAILED, f.state)
        assertEquals("connection refused", f.error)
        assertEquals(Summary.ERROR, summary(s, true, true))
        assertEquals("Error · 192.168.1.10:7443", headline(s, Summary.ERROR))
    }

    @Test fun skippedFileKeepsFolderGoing() {
        val s = home.all(
            ev("syncing", "docs"),
            ev("error", "docs", path = "отчёт 1.txt", error = "this name cannot be synced"),
            ev("synced", "docs"),
        )
        val f = s.folders.single { it.name == "docs" }
        assertEquals(FolderState.OK, f.state)
        assertEquals(listOf("отчёт 1.txt"), f.skipped)
        assertEquals(Summary.ERROR, summary(s, true, true))
        // The next pass starts with a clean list.
        assertEquals(emptyList<String>(), s.all(ev("syncing", "docs")).folders.single { it.name == "docs" }.skipped)
    }

    @Test fun conflictIsListedOnce() {
        val s = home.all(ev("conflict", "keepass", path = COPY), ev("conflict", "keepass", path = COPY))
        assertEquals(listOf(COPY), s.folders[0].conflicts)
    }

    @Test fun problemIsAnErrorUntilTheNextPass() {
        val s = home.copy(problem = "No file access")
        assertEquals(Summary.ERROR, summary(s, true, true))
        assertEquals("No file access", headline(s, Summary.ERROR))
        assertNull(s.all(ev("network", server = "192.168.1.10:7443")).problem)
    }

    @Test fun loadedStatusIsNeverSyncing() {
        val s = home.all(ev("syncing", "keepass"), ev("syncing", "docs"), ev("synced", "docs", conflicts = listOf(COPY)), now = 7)
        val back = Status.fromJson(s.toJson())
        assertEquals(FolderState.IDLE, back.folders[0].state)
        assertEquals(s.folders[1], back.folders[1])
        assertEquals(s.server, back.server)
        assertEquals(Status(), Status.fromJson("garbage"))
        assertEquals(Status(), Status.fromJson(""))
    }

    @Test fun aPassThatEndedEarlyLeavesNothingSyncing() {
        val s = home.all(ev("synced", "docs"), ev("syncing", "keepass")).settled()
        assertEquals(listOf(FolderState.IDLE, FolderState.OK), s.folders.map { it.state })
        assertEquals(Summary.OK, summary(s, true, true))
    }

    @Test fun withFoldersKeepsHistory() {
        val s = home.all(ev("synced", "keepass"), now = 9).withFolders(listOf("photos", "keepass"))
        assertEquals(listOf("photos", "keepass"), s.folders.map { it.name })
        assertEquals(9L, s.folders[1].lastSync)
        assertNull(s.folders[0].lastSync)
    }

    @Test fun headlines() {
        assertEquals(Summary.NOT_CONFIGURED, summary(Status(), configured = false, fileAccess = false))
        assertEquals("Not configured", headline(Status(), Summary.NOT_CONFIGURED))
        assertEquals(Summary.NO_ACCESS, summary(home, configured = true, fileAccess = false))
        assertEquals("No file access", headline(home, Summary.NO_ACCESS))
    }

    @Test fun eventsOfTheFixtureApply() {
        val s = fixture.mapNotNull(::decodeEvent).fold(Status().withFolders(listOf("keepass", "docs"))) { s, e -> s.apply(e, 5) }
        assertEquals(listOf(COPY), s.folders[0].conflicts)
        assertEquals(listOf("отчёт 1.txt"), s.folders[1].skipped)
    }
}
