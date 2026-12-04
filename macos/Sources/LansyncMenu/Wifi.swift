import CoreLocation
import CoreWLAN

/// Reads the name of the connected Wi-Fi network and reports its changes.
///
/// macOS gives the name only to an app the user has allowed to use
/// Location Services. Without that the name is "", and `wifi` rules in
/// the config do not match.
@MainActor
final class Wifi: NSObject, CWEventDelegate, CLLocationManagerDelegate {
    /// Called with the current name whenever it, or the permission to
    /// read it, may have changed.
    var onChange: (String) -> Void = { _ in }

    private let location = CLLocationManager()
    private let client = CWWiFiClient.shared()

    /// True when the user or a policy refused Location Services.
    var denied: Bool {
        let s = location.authorizationStatus
        return s == .denied || s == .restricted
    }

    func start() {
        location.delegate = self // also triggers locationManagerDidChangeAuthorization
        location.requestWhenInUseAuthorization()
        client.delegate = self
        // Leaving a network is reported as a link change, joining one as
        // an SSID change.
        try? client.startMonitoringEvent(with: .ssidDidChange)
        try? client.startMonitoringEvent(with: .linkDidChange)
    }

    func current() -> String {
        client.interface()?.ssid() ?? ""
    }

    private nonisolated func changed() {
        Task { @MainActor in self.onChange(self.current()) }
    }

    nonisolated func ssidDidChangeForWiFiInterface(withName interfaceName: String) { changed() }
    nonisolated func linkDidChangeForWiFiInterface(withName interfaceName: String) { changed() }
    nonisolated func locationManagerDidChangeAuthorization(_ manager: CLLocationManager) { changed() }
}
