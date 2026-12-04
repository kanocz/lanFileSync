import SwiftUI

@main
struct LansyncMenuApp: App {
    var body: some Scene {
        MenuBarExtra("lansync", systemImage: "arrow.triangle.2.circlepath") {
            Button("Quit") { NSApp.terminate(nil) }
        }
    }
}
