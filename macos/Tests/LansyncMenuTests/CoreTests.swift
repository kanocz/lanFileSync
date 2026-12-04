import Foundation
import Testing
@testable import LansyncMenu

@MainActor
private final class Seen {
    var lines: [String] = []
    var exit: Int32?
}

@MainActor
private func waitUntil(_ seconds: Double = 2, _ done: () -> Bool) async -> Bool {
    let end = Date().addingTimeInterval(seconds)
    while Date() < end {
        if done() { return true }
        try? await Task.sleep(for: .milliseconds(20))
    }
    return done()
}

@MainActor
private func makeCore(_ path: String, _ args: [String] = [], _ seen: Seen) throws -> Core {
    let log = FileManager.default.temporaryDirectory.appending(path: "lansync-test-\(UUID()).log")
    return Core(
        executable: URL(fileURLWithPath: path), arguments: args,
        log: try prepareLog(log, limit: 1 << 20),
        onLine: { seen.lines.append($0) },
        onExit: { seen.exit = $0 })
}

@Test func backoffSequence() {
    var b = Backoff()
    #expect((0..<6).map { _ in b.next() } == [5, 10, 20, 40, 60, 60])
    b.reset()
    #expect(b.next() == 5)
}

@Test func prepareLogTruncates() throws {
    let dir = FileManager.default.temporaryDirectory.appending(path: "lansync-test-\(UUID())")
    defer { try? FileManager.default.removeItem(at: dir) }

    let big = dir.appending(path: "sub/big.log") // the directory is created too
    try FileManager.default.createDirectory(at: big.deletingLastPathComponent(), withIntermediateDirectories: true)
    try Data(repeating: 65, count: 20).write(to: big)
    try prepareLog(big, limit: 10).write(contentsOf: Data("x".utf8))
    #expect(try String(contentsOf: big, encoding: .utf8) == "x")

    let small = dir.appending(path: "small.log")
    try Data("hello".utf8).write(to: small)
    try prepareLog(small, limit: 10).write(contentsOf: Data("!".utf8))
    #expect(try String(contentsOf: small, encoding: .utf8) == "hello!")

    let fresh = dir.appending(path: "new/fresh.log")
    try prepareLog(fresh, limit: 10).write(contentsOf: Data("a".utf8))
    #expect(try String(contentsOf: fresh, encoding: .utf8) == "a")
}

// Children spawned at the same moment inherit each other's pipe ends, so
// one test's `sleep 30` would hold another test's stdin open. One at a time.
@Suite(.serialized) struct CoreProcessTests {
    @MainActor @Test func echoesLines() async throws {
        let seen = Seen()
        let core = try makeCore("/bin/cat", [], seen)
        try core.start()
        #expect(core.isRunning)
        core.send("a\nb\n")
        // One line cut in the middle of a two-byte character, as a pipe may deliver it.
        let line = Array("отчёт 1.txt\n".utf8)
        core.send(Data(line[..<3]))
        try await Task.sleep(for: .milliseconds(50))
        core.send(Data(line[3...]))
        #expect(await waitUntil { seen.lines.count == 3 })
        #expect(seen.lines == ["a", "b", "отчёт 1.txt"])
        core.stop()
        #expect(await waitUntil { seen.exit != nil })
    }

    @MainActor @Test func reportsExit() async throws {
        let seen = Seen()
        let core = try makeCore("/usr/bin/false", [], seen)
        try core.start()
        #expect(await waitUntil { seen.exit != nil })
        #expect(seen.exit == 1)
        #expect(!core.isRunning)
        core.send("ignored\n") // nothing to write to any more
    }

    @MainActor @Test func deliversLastLinesBeforeExit() async throws {
        let seen = Seen()
        let core = try makeCore("/bin/sh", ["-c", "echo one; echo two; exit 3"], seen)
        var linesAtExit = -1
        let watcher = Task { @MainActor in
            _ = await waitUntil { seen.exit != nil }
            linesAtExit = seen.lines.count
        }
        try core.start()
        await watcher.value
        #expect(seen.exit == 3)
        #expect(linesAtExit == 2)
        #expect(!core.isRunning) // also keeps the core alive until here; a released Core reports nothing
    }

    @MainActor @Test func stopClosesStdin() async throws {
        let seen = Seen()
        let core = try makeCore("/bin/cat", [], seen)
        try core.start()
        core.stop()
        #expect(await waitUntil(1) { seen.exit != nil }) // well before the 2 s kill
        #expect(seen.exit == 0)
    }

    @MainActor @Test func stopKillsAProcessThatIgnoresEOF() async throws {
        let seen = Seen()
        let core = try makeCore("/bin/sleep", ["30"], seen)
        try core.start()
        core.stop()
        #expect(await waitUntil(4) { seen.exit != nil })
    }

    @MainActor @Test func writeToAClosedPipeIsSurvived() async throws {
        let seen = Seen()
        // Alive, but no longer reading: the write fails with EPIPE.
        let core = try makeCore("/bin/sh", ["-c", "exec 0<&-; sleep 1"], seen)
        try core.start()
        try await Task.sleep(for: .milliseconds(200))
        core.send("x\n")
        core.send("y\n")
        #expect(await waitUntil { seen.exit != nil })
    }

    @MainActor @Test func missingExecutableThrows() throws {
        let core = try makeCore("/nonexistent/lansync", [], Seen())
        #expect(throws: (any Error).self) { try core.start() }
        #expect(!core.isRunning)
    }

    // MARK: Supervisor

    @MainActor
    private final class Run {
        var starts = 0
        var stops = 0
        var pauses: [TimeInterval] = []
    }

    /// A supervisor whose pauses are recorded and last `real` seconds.
    @MainActor
    private func makeSupervisor(_ path: String?, _ run: Run, pause real: Double = 0.01) throws -> Supervisor {
        let log = FileManager.default.temporaryDirectory.appending(path: "lansync-test-\(UUID()).log")
        return Supervisor(
            executable: path.map { URL(fileURLWithPath: $0) }, arguments: [],
            log: try prepareLog(log, limit: 1 << 20),
            pause: { asked in
                await MainActor.run { run.pauses.append(asked) }
                try? await Task.sleep(for: .seconds(real))
            },
            onLine: { _ in },
            onStart: { run.starts += 1 },
            onStop: { run.stops += 1 })
    }

    @MainActor @Test func restartsWithGrowingPause() async throws {
        let run = Run()
        let sup = try makeSupervisor("/usr/bin/false", run)
        sup.start()
        #expect(await waitUntil(5) { run.pauses.count >= 3 })
        sup.stop()
        #expect(Array(run.pauses.prefix(3)) == [5, 10, 20])
        #expect(run.starts >= 3)
        #expect(run.stops >= 3)
        // Stopped means stopped: no restart is pending.
        let starts = run.starts
        try await Task.sleep(for: .milliseconds(200))
        #expect(run.starts == starts)
    }

    @MainActor @Test func missingExecutableIsRetried() async throws {
        let run = Run()
        let sup = try makeSupervisor(nil, run)
        sup.start()
        #expect(await waitUntil { run.pauses.count >= 2 })
        sup.stop()
        #expect(Array(run.pauses.prefix(2)) == [5, 10])
        #expect(run.starts == 0)
    }

    @MainActor @Test func acceptedResetsThePause() async throws {
        let run = Run()
        let sup = try makeSupervisor("/usr/bin/false", run, pause: 0.2)
        sup.start()
        #expect(await waitUntil(5) { run.pauses.count == 2 })
        sup.accepted() // what a hello line does
        #expect(await waitUntil(5) { run.pauses.count == 3 })
        sup.stop()
        #expect(run.pauses == [5, 10, 5])
    }

    @MainActor @Test func reloadRestartsAtOnce() async throws {
        let run = Run()
        let sup = try makeSupervisor("/bin/cat", run)
        sup.start()
        #expect(await waitUntil { run.starts == 1 })
        #expect(sup.isRunning)
        sup.reload()
        #expect(await waitUntil(1) { run.starts == 2 })
        #expect(run.pauses == []) // no waiting between the old core and the new one
        #expect(run.stops == 1)
        sup.stop()
        #expect(await waitUntil { !sup.isRunning })
    }

    @MainActor @Test func reloadWhileWaitingStartsNow() async throws {
        let run = Run()
        let sup = try makeSupervisor("/usr/bin/false", run, pause: 30)
        sup.start()
        #expect(await waitUntil { run.pauses.count == 1 }) // now waiting 30 s
        sup.reload()
        #expect(await waitUntil(1) { run.starts == 2 })
        sup.stop()
    }
}
