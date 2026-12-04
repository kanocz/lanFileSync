import CoreLocation
import CoreWLAN

/// Reads the name of the connected Wi-Fi network and reports its changes.
///
/// macOS gives the name only to an app the user has allowed to use
/// Location Services. Without that the name is "", and `wifi` rules in
/// the config do not match.
@MainActor
final class Wifi: NSObject, CWEventDelegate, CLLocationManagerDelegate {
    /// Called whenever the name, or the permission to read it, may have
    /// changed. The receiver reads `current()`.
    var onChange: () -> Void = {}

    private let location = CLLocationManager()
    private let client = CWWiFiClient.shared()

    /// macOS hands out the name only in the one state where the user has
    /// allowed Location Services; not before the question is answered.
    nonisolated static func nameUnavailable(_ s: CLAuthorizationStatus) -> Bool {
        s != .authorizedAlways
    }

    var unavailable: Bool { Self.nameUnavailable(location.authorizationStatus) }

    func start() {
        location.delegate = self // also triggers locationManagerDidChangeAuthorization
        location.requestWhenInUseAuthorization()
        client.delegate = self
        // These notifications make a change of name reach the core fast.
        // Correctness does not rest on them: after every network change
        // the kernel reports, the core asks for the name again.
        do {
            try client.startMonitoringEvent(with: .ssidDidChange)
            try client.startMonitoringEvent(with: .linkDidChange)
        } catch {
            NSLog("lansync: Wi-Fi notifications unavailable: \(error)")
        }
    }

    func current() -> String {
        client.interface()?.ssid() ?? ""
    }

    private nonisolated func changed() {
        Task { @MainActor in self.onChange() }
    }

    nonisolated func ssidDidChangeForWiFiInterface(withName interfaceName: String) { changed() }
    nonisolated func linkDidChangeForWiFiInterface(withName interfaceName: String) { changed() }
    // The Wi-Fi daemon restarted or dropped us: what we last read may be stale.
    nonisolated func clientConnectionInterrupted() { changed() }
    nonisolated func clientConnectionInvalidated() { changed() }
    nonisolated func locationManagerDidChangeAuthorization(_ manager: CLLocationManager) { changed() }
}
