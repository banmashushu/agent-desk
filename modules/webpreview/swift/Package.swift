// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Webpreview",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Webpreview", type: .dynamic, targets: ["Webpreview"])],
    dependencies: [],
    targets: [
        .target(name: "Webpreview"),
    ],
    swiftLanguageModes: [.v5]
)
