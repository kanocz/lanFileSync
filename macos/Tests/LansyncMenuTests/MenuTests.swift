import CoreLocation
import Foundation
import Testing
@testable import LansyncMenu

private func status(_ lines: String...) -> Status {
    var s = Status()
    for l in lines { s.apply(decodeEvent(l)!, now: Date(timeIntervalSince1970: 0)) }
    return s
}

private let hello = #"{"event":"hello","folders":[{"name":"docs","path":"/d"}]}"#
private let net = #"{"event":"network","server":"192.168.1.10:7443"}"#

@Test func headlines() {
    #expect(headline(Status()) == "Sync process stopped")
    #expect(headline(status(hello)) == "No matching network")
    #expect(headline(status(hello, net)) == "Synced · 192.168.1.10:7443")
    #expect(headline(status(hello, net, #"{"event":"syncing","folder":"docs"}"#)) == "Syncing… · 192.168.1.10:7443")
    #expect(headline(status(hello, net, #"{"event":"error","folder":"docs","error":"x"}"#)) == "Error · 192.168.1.10:7443")
}

@Test func symbolsDiffer() {
    let all: [Summary] = [.stopped, .offline, .error, .syncing, .ok]
    let names = all.map(symbol)
    #expect(Set(names).count == 5)
    #expect(!names.contains(""))
}

@Test func timeTexts() {
    #expect(timeText(nil) == "never")
    #expect(timeText(Date()).wholeMatch(of: /\d\d:\d\d:\d\d/) != nil)
}

@Test func folderLinesShowTimeFailureAndSkippedFiles() {
    var f = FolderStatus(name: "docs", path: "/d")
    #expect(folderLines(f) == ["docs · never"])

    f.state = .failed("connection refused")
    #expect(folderLines(f) == ["docs · failed: connection refused"])

    f.state = .ok
    f.lastSync = Date()
    f.skipped = ["b.txt": "blocked", "A.txt": "differs only by case"]
    let lines = folderLines(f)
    #expect(lines.count == 3)
    #expect(lines[0].hasPrefix("docs · "))
    #expect(Array(lines[1...]) == ["    A.txt: differs only by case", "    b.txt: blocked"])

    // A folder full of unsyncable names must not fill the screen.
    f.skipped = Dictionary(uniqueKeysWithValues: (1...9).map { ("f\($0)", "x") })
    #expect(folderLines(f).count == 1 + 5 + 1)
    #expect(folderLines(f).last == "    … 4 more")
}

// The menu must explain a missing Wi-Fi name in every state but "allowed",
// including the one where the question has not been answered yet.
@Test func nameUnavailableUnlessLocationIsAllowed() {
    #expect(Wifi.nameUnavailable(.notDetermined))
    #expect(Wifi.nameUnavailable(.denied))
    #expect(Wifi.nameUnavailable(.restricted))
    #expect(!Wifi.nameUnavailable(.authorizedAlways))
}
