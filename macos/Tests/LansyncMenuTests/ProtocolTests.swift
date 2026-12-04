import Foundation
import Testing
@testable import LansyncMenu

/// The lines the Go core is tested to produce, see cmd/lansync/ui_test.go.
func fixtureLines() throws -> [String] {
    var url = URL(fileURLWithPath: #filePath)
    for _ in 0..<4 { url.deleteLastPathComponent() } // file, LansyncMenuTests, Tests, macos
    url.append(path: "cmd/lansync/testdata/ui-events.jsonl")
    return try String(contentsOf: url, encoding: .utf8).split(separator: "\n").map(String.init)
}

@Test func decodesFixture() throws {
    let lines = try fixtureLines()
    let events = lines.map(decodeEvent)
    #expect(events.count == 10)
    #expect(!events.contains(nil))
    #expect(events.compactMap { $0?.event } == [
        "hello", "network", "network", "syncing", "synced", "synced", "error", "error", "conflict", "ask-ssid",
    ])
    #expect(events[0]?.folders == [
        FolderInfo(name: "keepass", path: "/Users/me/Sync/keepass"),
        FolderInfo(name: "docs", path: "/Users/me/Мои документы"),
    ])
    #expect(events[1]?.server == "192.168.1.10:7443")
    #expect(events[2]?.server == nil)
    #expect(events[4]?.conflicts == nil)
    #expect(events[5]?.conflicts == ["db/passwords.conflict-mac-20261204-153000.kdbx"])
    #expect(events[6]?.path == nil)
    #expect(events[6]?.error == "folder \"keepass\": connection refused")
    #expect(events[7]?.path == "отчёт 1.txt")
    #expect(events[8]?.folder == "keepass")
}

@Test func rejectsGarbage() {
    for line in ["", "not json", "{}", "[1]", "{\"event\":1}"] {
        #expect(decodeEvent(line) == nil, "\(line)")
    }
}

@Test func ssidLineEscapes() throws {
    let line = ssidLine("Cafe \"Free\" Wi-Fi\nx")
    #expect(line.hasSuffix("\n"))
    #expect(line.dropLast().contains("\n") == false) // one line, whatever the name holds
    let back = try JSONSerialization.jsonObject(with: Data(line.utf8)) as? [String: String]
    #expect(back == ["ssid": "Cafe \"Free\" Wi-Fi\nx"])
}

@Test func syncLineIsOneJSONLine() throws {
    #expect(syncLine.hasSuffix("\n"))
    let back = try JSONSerialization.jsonObject(with: Data(syncLine.utf8)) as? [String: Bool]
    #expect(back == ["sync": true])
}
