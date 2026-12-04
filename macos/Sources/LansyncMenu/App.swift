import ServiceManagement
import SwiftUI
import UserNotifications

// MARK: - Menu texts

func headline(_ s: Status) -> String {
    let server = s.server ?? ""
    switch s.summary {
    case .stopped: return "Sync process stopped"
    case .offline: return "No matching network"
    case .error: return "Error · \(server)"
    case .syncing: return "Syncing… · \(server)"
    case .ok: return "Synced · \(server)"
    }
}

/// The SF Symbol shown in the menu bar.
func symbol(_ s: Summary) -> String {
    switch s {
    case .stopped: return "xmark.octagon"
    case .offline: return "wifi.slash"
    case .error: return "exclamationmark.triangle"
    case .syncing: return "arrow.triangle.2.circlepath"
    case .ok: return "checkmark.circle"
    }
}

func timeText(_ d: Date?) -> String {
    guard let d else { return "never" }
    let f = DateFormatter()
    f.dateFormat = "HH:mm:ss"
    return f.string(from: d)
}

/// One folder in the menu: its line, then the files the last pass skipped.
func folderLines(_ f: FolderStatus) -> [String] {
    var first = "\(f.name) · \(timeText(f.lastSync))"
    if case .failed(let reason) = f.state {
        first = "\(f.name) · failed: \(reason)"
    }
    let shown = 5
    let skipped = f.skipped.sorted { $0.key < $1.key }
    var lines = [first] + skipped.prefix(shown).map { "    \($0.key): \($0.value)" }
    if skipped.count > shown {
        lines.append("    … \(skipped.count - shown) more")
    }
    return lines
}

// MARK: - Model

/// Owns the core's supervisor and the Wi-Fi watcher, and turns the
/// core's events into the status the menu shows.
@MainActor
final class AppModel: ObservableObject {
    @Published private(set) var status = Status()
    @Published private(set) var nameUnavailable = false // Location not allowed: no Wi-Fi name
    @Published private(set) var launchAtLogin = SMAppService.mainApp.status == .enabled

    static let configURL = FileManager.default.homeDirectoryForCurrentUser
        .appending(path: ".config/lansync/client.json")
    static let logURL = FileManager.default.homeDirectoryForCurrentUser
        .appending(path: "Library/Logs/lansync.log")

    private let wifi = Wifi()
    private var supervisor: Supervisor?

    func start() {
        // A log that cannot be opened must not keep the core from running.
        let log = (try? prepareLog(Self.logURL, limit: 1 << 20)) ?? FileHandle.nullDevice
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { _, _ in }
        let sup = Supervisor(
            executable: Bundle.main.url(forAuxiliaryExecutable: "lansync"),
            arguments: ["client", "-c", Self.configURL.path, "-ui"], log: log,
            onLine: { [weak self] in self?.received($0) },
            // The core opens no connection until it has the name.
            onStart: { [weak self] in self?.sendName() },
            onStop: { [weak self] in self?.status.coreStopped() })
        supervisor = sup
        wifi.onChange = { [weak self] in self?.sendName() }
        wifi.start()
        sup.start()
    }

    /// Reads the Wi-Fi name and hands it to the core, "" when there is
    /// none or macOS withholds it.
    private func sendName() {
        nameUnavailable = wifi.unavailable
        supervisor?.send(ssidLine(wifi.current()))
    }

    private func received(_ line: String) {
        guard let e = decodeEvent(line) else { return }
        status.apply(e, now: Date())
        switch e.event {
        case "hello":
            supervisor?.accepted()
        case "ask-ssid":
            // The core saw the network change and wants the name confirmed.
            sendName()
        case "conflict":
            notifyConflict(folder: e.folder ?? "", path: e.path ?? "")
        default:
            break
        }
    }

    private func notifyConflict(folder: String, path: String) {
        let content = UNMutableNotificationContent()
        content.title = "lansync: conflict"
        content.body = "\(folder)/\(path)"
        UNUserNotificationCenter.current().add(
            UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil))
    }

    // MARK: Menu actions

    func syncNow() {
        guard let supervisor else { return }
        if supervisor.isRunning {
            supervisor.send(syncLine)
        } else {
            supervisor.start()
        }
    }

    func reloadConfig() {
        supervisor?.reload()
    }

    func openConfig() {
        let fm = FileManager.default
        let url = Self.configURL
        if !fm.fileExists(atPath: url.path), let example = Bundle.main.url(forResource: "client", withExtension: "json") {
            // The file will hold the shared key: owner only, from the start.
            try? fm.createDirectory(
                at: url.deletingLastPathComponent(), withIntermediateDirectories: true,
                attributes: [.posixPermissions: 0o700])
            if let data = try? Data(contentsOf: example) {
                fm.createFile(atPath: url.path, contents: data, attributes: [.posixPermissions: 0o600])
            }
        }
        NSWorkspace.shared.open(url)
    }

    func openLog() {
        NSWorkspace.shared.open(Self.logURL)
    }

    func openLocationSettings() {
        if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_LocationServices") {
            NSWorkspace.shared.open(url)
        }
    }

    func show(folder: FolderStatus, conflict: String) {
        let url = URL(fileURLWithPath: folder.path).appending(path: conflict)
        NSWorkspace.shared.activateFileViewerSelecting([url])
    }

    func setLaunchAtLogin(_ on: Bool) {
        do {
            if on {
                try SMAppService.mainApp.register()
            } else {
                try SMAppService.mainApp.unregister()
            }
        } catch {
            NSLog("lansync: launch at login: \(error)")
        }
        launchAtLogin = SMAppService.mainApp.status == .enabled
    }

    func quit() {
        supervisor?.stop() // the core would also exit on its own once our end of the pipe closes
        NSApp.terminate(nil)
    }
}

// MARK: - Views

struct MenuContent: View {
    @ObservedObject var model: AppModel

    var body: some View {
        Text(headline(model.status))
        if model.nameUnavailable {
            Button("Wi-Fi name unavailable: allow Location…") { model.openLocationSettings() }
        }
        ForEach(model.status.folders, id: \.name) { folder in
            ForEach(folderLines(folder), id: \.self) { Text($0) }
        }

        let withCopies = model.status.folders.filter { !$0.conflicts.isEmpty }
        if !withCopies.isEmpty {
            Divider()
            Text("Conflicts (\(withCopies.map(\.conflicts.count).reduce(0, +)))")
            ForEach(withCopies, id: \.name) { folder in
                ForEach(folder.conflicts, id: \.self) { copy in
                    Button("\(folder.name)/\(copy)") { model.show(folder: folder, conflict: copy) }
                }
            }
        }

        Divider()
        Button("Sync Now") { model.syncNow() }
        Button("Open Config") { model.openConfig() }
        Button("Reload Config") { model.reloadConfig() }
        Button("Open Log") { model.openLog() }
        Toggle("Launch at Login", isOn: Binding(
            get: { model.launchAtLogin },
            set: { model.setLaunchAtLogin($0) }))
        Divider()
        Button("Quit") { model.quit() }
    }
}

struct MenuIcon: View {
    @ObservedObject var model: AppModel

    var body: some View {
        Image(systemName: symbol(model.status.summary))
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    let model = AppModel()

    // Sync starts with the app, not when the menu is first opened.
    func applicationDidFinishLaunching(_ notification: Notification) {
        model.start()
    }
}

@main
struct LansyncMenuApp: App {
    @NSApplicationDelegateAdaptor private var delegate: AppDelegate

    var body: some Scene {
        MenuBarExtra {
            MenuContent(model: delegate.model)
        } label: {
            MenuIcon(model: delegate.model)
        }
    }
}
