import Foundation

enum FolderState: Equatable {
    case idle // no pass yet on this network
    case syncing
    case ok
    case failed(String) // the last pass did not finish; the core retries
}

struct FolderStatus: Equatable {
    var name: String
    var path: String
    var state: FolderState = .idle
    var lastSync: Date?
    var conflicts: [String] = [] // conflict copies in the folder, relative paths
    var skipped: [String: String] = [:] // path → reason, files the current pass could not sync
}

/// What the menu bar icon shows.
enum Summary: Equatable {
    case stopped // the core is not running
    case offline // no network rule matches
    case error
    case syncing
    case ok
}

/// Everything the menu shows, built only from the core's events.
struct Status: Equatable {
    var coreRunning = false
    var server: String? // nil while no network rule matches
    var folders: [FolderStatus] = []

    mutating func apply(_ e: CoreEvent, now: Date) {
        switch e.event {
        case "hello":
            self = Status(
                coreRunning: true,
                folders: (e.folders ?? []).map { FolderStatus(name: $0.name, path: $0.path) })
            return
        case "network":
            server = e.server.flatMap { $0.isEmpty ? nil : $0 }
            // Passes in flight were cut off; failures belong to the old network.
            for i in folders.indices where folders[i].state != .ok {
                folders[i].state = .idle
            }
            return
        default:
            break
        }

        guard let i = folders.firstIndex(where: { $0.name == e.folder }) else { return }
        switch e.event {
        case "syncing":
            folders[i].state = .syncing
            folders[i].skipped = [:]
        case "synced":
            folders[i].state = .ok
            folders[i].lastSync = now
            folders[i].conflicts = e.conflicts ?? []
        case "error":
            if let path = e.path {
                folders[i].skipped[path] = e.error ?? ""
            } else {
                folders[i].state = .failed(e.error ?? "")
            }
        case "conflict":
            if let path = e.path, !folders[i].conflicts.contains(path) {
                folders[i].conflicts.append(path)
            }
        default:
            break
        }
    }

    mutating func coreStopped() {
        coreRunning = false
    }

    var summary: Summary {
        if !coreRunning { return .stopped }
        if server == nil { return .offline }
        if folders.contains(where: { $0.isFailed || !$0.skipped.isEmpty }) { return .error }
        if folders.contains(where: { $0.state == .syncing }) { return .syncing }
        return .ok
    }
}

extension FolderStatus {
    var isFailed: Bool {
        if case .failed = state { return true }
        return false
    }
}
