// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Computeruse",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Computeruse", type: .dynamic, targets: ["Computeruse"])],
    dependencies: [],
    targets: [
        .target(name: "Computeruse"),
    ],
    swiftLanguageModes: [.v5]
)
