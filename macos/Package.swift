// swift-tools-version:6.0
import PackageDescription

let package = Package(
    name: "LansyncMenu",
    platforms: [.macOS(.v14)],
    targets: [
        .executableTarget(name: "LansyncMenu"),
        .testTarget(name: "LansyncMenuTests", dependencies: ["LansyncMenu"]),
    ]
)
