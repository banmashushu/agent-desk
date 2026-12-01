// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Dictation",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Dictation", type: .dynamic, targets: ["Dictation"])],
    dependencies: [],
    targets: [
        .target(name: "Dictation"),
    ],
    swiftLanguageModes: [.v5]
)
