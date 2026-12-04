import Foundation

/// The pause before the core is started again: 5 s, doubling up to 60 s.
struct Backoff {
    private var delay: TimeInterval = 5

    mutating func next() -> TimeInterval {
        defer { delay = min(delay * 2, 60) }
        return delay
    }

    mutating func reset() {
        delay = 5
    }
}

/// Opens the log for appending, creating it and its directory if needed.
func prepareLog(_ url: URL, limit: Int) throws -> FileHandle {
    let fm = FileManager.default
    try fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
    let size = (try? fm.attributesOfItem(atPath: url.path)[.size] as? Int) ?? nil
    // ponytail: the log is emptied once it passes the limit, checked only
    // at launch. Rotate into lansync.log.1 if the lost history is missed.
    if size == nil || size! > limit {
        try Data().write(to: url)
    }
    let handle = try FileHandle(forWritingTo: url)
    try handle.seekToEnd()
    return handle
}

/// Runs the Go core as a child process: its stdout arrives line by line,
/// its stderr goes to the log, and its stdin takes commands.
///
/// Run one child at a time. Two children started at the same moment
/// inherit each other's pipe ends, and then closing stdin no longer
/// reaches the first one until the second exits.
@MainActor
final class Core {
    private let executable: URL
    private let arguments: [String]
    private let log: FileHandle
    private let onLine: @MainActor (String) -> Void
    private let onExit: @MainActor (Int32) -> Void

    private var process: Process?
    private var stdin: FileHandle?

    init(
        executable: URL, arguments: [String], log: FileHandle,
        onLine: @escaping @MainActor (String) -> Void,
        onExit: @escaping @MainActor (Int32) -> Void
    ) {
        self.executable = executable
        self.arguments = arguments
        self.log = log
        self.onLine = onLine
        self.onExit = onExit
    }

    var isRunning: Bool { process != nil }

    func start() throws {
        // A write to a core that just died must fail with an error, not
        // kill the app.
        signal(SIGPIPE, SIG_IGN)

        let p = Process()
        let input = Pipe(), output = Pipe()
        p.executableURL = executable
        p.arguments = arguments
        p.standardInput = input
        p.standardOutput = output
        p.standardError = log
        try p.run()
        process = p
        stdin = input.fileHandleForWriting

        let reader = output.fileHandleForReading
        Task.detached { [weak self] in
            // The sequence ends when the core closes stdout, which it does
            // by exiting. Lines are delivered before the exit is reported.
            do {
                for try await line in reader.bytes.lines {
                    await self?.onLine(line)
                }
            } catch {}
            // ponytail: blocks one pool thread until the child is gone. A
            // child that closed stdout and kept running would hold it;
            // the Go core never does.
            p.waitUntilExit()
            await self?.exited(p)
        }
    }

    private func exited(_ p: Process) {
        guard process === p else { return }
        process = nil
        try? stdin?.close()
        stdin = nil
        onExit(p.terminationStatus)
    }

    func send(_ line: String) {
        send(Data(line.utf8))
    }

    func send(_ data: Data) {
        // Fails when the core has stopped reading; its exit is reported separately.
        try? stdin?.write(contentsOf: data)
    }

    /// Closes stdin, which makes the core exit, and kills it if it is
    /// still there 2 s later.
    func stop() {
        guard let p = process else { return }
        try? stdin?.close()
        stdin = nil
        Task {
            try? await Task.sleep(for: .seconds(2))
            if p.isRunning { p.terminate() }
        }
    }
}

/// Keeps one core running: starts it, starts it again after an exit with
/// a growing pause, and replaces it at once on request.
@MainActor
final class Supervisor {
    private let executable: URL?
    private let arguments: [String]
    private let log: FileHandle
    private let pause: @Sendable (TimeInterval) async -> Void
    private let onLine: @MainActor (String) -> Void
    private let onStart: @MainActor () -> Void
    private let onStop: @MainActor () -> Void

    private var core: Core?
    private var backoff = Backoff()
    private var waiting: Task<Void, Never>? // the pause before the next start
    private var restartAtOnce = false // a reload is waiting for the old core to exit
    private var stopped = false

    /// `executable` is nil when the bundle holds no core; that is retried
    /// like any other failed start. `pause` exists so tests need not wait.
    init(
        executable: URL?, arguments: [String], log: FileHandle,
        pause: @escaping @Sendable (TimeInterval) async -> Void = { try? await Task.sleep(for: .seconds($0)) },
        onLine: @escaping @MainActor (String) -> Void,
        onStart: @escaping @MainActor () -> Void,
        onStop: @escaping @MainActor () -> Void
    ) {
        self.executable = executable
        self.arguments = arguments
        self.log = log
        self.pause = pause
        self.onLine = onLine
        self.onStart = onStart
        self.onStop = onStop
    }

    var isRunning: Bool { core != nil }

    /// Starts the core now, unless one is running.
    func start() {
        stopped = false
        backoff.reset()
        launch()
    }

    // Never two cores: launch does nothing while one is alive.
    private func launch() {
        waiting?.cancel()
        waiting = nil
        guard core == nil, !stopped else { return }
        guard let executable else {
            retryLater()
            return
        }
        let c = Core(
            executable: executable, arguments: arguments, log: log,
            onLine: onLine,
            onExit: { [weak self] _ in self?.exited() })
        do {
            try c.start()
        } catch {
            retryLater()
            return
        }
        core = c
        onStart()
    }

    private func retryLater() {
        let delay = backoff.next()
        let pause = pause
        waiting = Task { [weak self] in
            await pause(delay)
            if !Task.isCancelled { self?.launch() }
        }
    }

    private func exited() {
        core = nil
        onStop()
        if stopped { return }
        if restartAtOnce {
            restartAtOnce = false
            backoff.reset()
            launch()
        } else {
            retryLater()
        }
    }

    func send(_ line: String) {
        core?.send(line)
    }

    /// The core accepted its config: the next exit is a new story and
    /// starts from the shortest pause.
    func accepted() {
        backoff.reset()
    }

    /// Replaces the running core, or starts one now if none is running.
    /// The core reads its config once, at start.
    func reload() {
        if let core {
            restartAtOnce = true
            core.stop()
        } else {
            backoff.reset()
            launch()
        }
    }

    func stop() {
        stopped = true
        waiting?.cancel()
        waiting = nil
        core?.stop()
    }
}
