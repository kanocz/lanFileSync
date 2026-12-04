import Foundation

// The line protocol spoken with `lansync client -ui`: one JSON object
// per line. cmd/lansync/testdata/ui-events.jsonl lists every line the
// core sends; both sides test against that file.

struct FolderInfo: Decodable, Equatable {
    var name: String
    var path: String
}

/// One line from the core. Fields an event does not use are absent.
struct CoreEvent: Decodable, Equatable {
    var event: String
    var folder: String?
    var path: String?
    var error: String?
    var server: String?
    var conflicts: [String]?
    var folders: [FolderInfo]?
}

/// Returns nil for anything that is not a JSON object with an "event" name.
func decodeEvent(_ line: String) -> CoreEvent? {
    try? JSONDecoder().decode(CoreEvent.self, from: Data(line.utf8))
}

/// The line that tells the core the current Wi-Fi name, "" for none.
func ssidLine(_ ssid: String) -> String {
    // Encoding a dictionary of strings cannot fail.
    let data = try! JSONEncoder().encode(["ssid": ssid])
    return String(decoding: data, as: UTF8.self) + "\n"
}

/// The line that asks the core to run a pass now.
let syncLine = "{\"sync\":true}\n"
