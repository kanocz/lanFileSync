import Foundation
import Testing
@testable import LansyncMenu

private let t0 = Date(timeIntervalSince1970: 1_800_000_000)
private let server = "192.168.1.10:7443"

private func event(_ json: String) -> CoreEvent {
    decodeEvent(json)!
}

/// A status after hello with two folders and a matching network.
private func online() -> Status {
    var s = Status()
    s.apply(event(#"{"event":"hello","folders":[{"name":"keepass","path":"/k"},{"name":"docs","path":"/d"}]}"#), now: t0)
    s.apply(event(#"{"event":"network","server":"192.168.1.10:7443"}"#), now: t0)
    return s
}

@Test func helloListsFolders() {
    var s = Status()
    #expect(s.summary == .stopped)
    s.apply(event(#"{"event":"hello","folders":[{"name":"keepass","path":"/k"}]}"#), now: t0)
    #expect(s.coreRunning)
    #expect(s.server == nil)
    #expect(s.folders == [FolderStatus(name: "keepass", path: "/k")])
    #expect(s.summary == .offline)
}

@Test func helloAfterRestartForgetsTheOldRun() {
    var s = online()
    s.apply(event(#"{"event":"error","folder":"docs","error":"boom"}"#), now: t0)
    s.coreStopped()
    s.apply(event(#"{"event":"hello","folders":[{"name":"docs","path":"/d"}]}"#), now: t0)
    #expect(s.folders == [FolderStatus(name: "docs", path: "/d")])
    #expect(s.server == nil)
}

@Test func networkSetsAndClearsServer() {
    var s = online()
    #expect(s.server == server)
    #expect(s.summary == .ok)
    s.apply(event(#"{"event":"network"}"#), now: t0)
    #expect(s.server == nil)
    #expect(s.summary == .offline)
    s.apply(event(#"{"event":"network","server":""}"#), now: t0)
    #expect(s.server == nil)
}

@Test func networkLossClearsProgress() {
    var s = online()
    s.apply(event(#"{"event":"syncing","folder":"keepass"}"#), now: t0)
    s.apply(event(#"{"event":"error","folder":"docs","error":"boom"}"#), now: t0)
    s.apply(event(#"{"event":"network"}"#), now: t0)
    #expect(s.folders.map(\.state) == [.idle, .idle])
    #expect(s.summary == .offline)
}

@Test func syncingThenSynced() {
    var s = online()
    s.apply(event(#"{"event":"syncing","folder":"keepass"}"#), now: t0)
    #expect(s.folders[0].state == .syncing)
    #expect(s.summary == .syncing)
    let later = t0.addingTimeInterval(2)
    s.apply(event(#"{"event":"synced","folder":"keepass","conflicts":["a.conflict-mac-20261204-153000.kdbx"]}"#), now: later)
    #expect(s.folders[0].state == .ok)
    #expect(s.folders[0].lastSync == later)
    #expect(s.folders[0].conflicts == ["a.conflict-mac-20261204-153000.kdbx"])
    #expect(s.folders[1].lastSync == nil)
    #expect(s.summary == .ok)
    // The next pass finds the copy gone.
    s.apply(event(#"{"event":"synced","folder":"keepass"}"#), now: later)
    #expect(s.folders[0].conflicts == [])
}

@Test func skippedFileKeepsTheWarningUntilTheNextPass() {
    var s = online()
    s.apply(event(#"{"event":"syncing","folder":"docs"}"#), now: t0)
    s.apply(event(#"{"event":"error","folder":"docs","path":"A.txt","error":"differs only by case"}"#), now: t0)
    s.apply(event(#"{"event":"synced","folder":"docs"}"#), now: t0)
    #expect(s.folders[1].state == .ok)
    #expect(s.folders[1].skipped == ["A.txt": "differs only by case"])
    #expect(s.summary == .error)
    s.apply(event(#"{"event":"syncing","folder":"docs"}"#), now: t0)
    #expect(s.folders[1].skipped == [:])
    #expect(s.summary == .syncing)
}

@Test func failedPass() {
    var s = online()
    s.apply(event(#"{"event":"syncing","folder":"docs"}"#), now: t0)
    s.apply(event(#"{"event":"error","folder":"docs","error":"connection refused"}"#), now: t0)
    #expect(s.folders[1].state == .failed("connection refused"))
    #expect(s.folders[1].lastSync == nil)
    #expect(s.summary == .error)
}

@Test func conflictIsListedOnce() {
    var s = online()
    let line = #"{"event":"conflict","folder":"keepass","path":"db.conflict-mac-20261204-153000.kdbx"}"#
    s.apply(event(line), now: t0)
    s.apply(event(line), now: t0)
    #expect(s.folders[0].conflicts == ["db.conflict-mac-20261204-153000.kdbx"])
}

@Test func unknownFolderAndEventChangeNothing() {
    var s = online()
    let before = s
    s.apply(event(#"{"event":"synced","folder":"nope"}"#), now: t0)
    s.apply(event(#"{"event":"future-thing","folder":"docs"}"#), now: t0)
    #expect(s == before)
}

@Test func summaryOrder() {
    var s = online()
    s.apply(event(#"{"event":"error","folder":"docs","error":"boom"}"#), now: t0)
    s.apply(event(#"{"event":"syncing","folder":"keepass"}"#), now: t0)
    #expect(s.summary == .error) // an error outranks progress elsewhere
    s.apply(event(#"{"event":"network"}"#), now: t0)
    #expect(s.summary == .offline)
    s.coreStopped()
    #expect(s.summary == .stopped)
    #expect(!s.coreRunning)
}
