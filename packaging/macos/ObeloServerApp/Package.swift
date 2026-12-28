// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "ObeloServerApp",
    platforms: [
        .macOS(.v13),
    ],
    products: [
        .library(
            name: "ObeloServerCore",
            targets: ["ObeloServerCore"]
        ),
        .executable(
            name: "ObeloServerApp",
            targets: ["ObeloServerApp"]
        ),
    ],
    targets: [
        .target(
            name: "ObeloServerCore",
            dependencies: []
        ),
        .executableTarget(
            name: "ObeloServerApp",
            dependencies: ["ObeloServerCore"]
        ),
        .testTarget(
            name: "ObeloServerCoreTests",
            dependencies: ["ObeloServerCore"]
        ),
    ]
)
