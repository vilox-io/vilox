// swift-tools-version: 6.1
import PackageDescription

let package = Package(
    name: "LabNetworking",
    platforms: [.iOS(.v16), .macOS(.v13)],
    products: [.library(name: "LabNetworking", targets: ["LabNetworking"])],
    dependencies: [
        .package(url: "https://github.com/apple/swift-nio-http2.git", exact: "1.46.0"),
        .package(url: "https://github.com/apple/swift-nio-transport-services.git", exact: "1.28.0"),
        // The base products are already shared transitive dependencies of both
        // transports; declaring them makes our imports explicit and pinned.
        .package(url: "https://github.com/apple/swift-nio.git", exact: "2.104.0"),
    ],
    targets: [
        .target(name: "LabNetworking", dependencies: [
            .product(name: "NIOHTTP2", package: "swift-nio-http2"),
            .product(name: "NIOTransportServices", package: "swift-nio-transport-services"),
            .product(name: "NIOCore", package: "swift-nio"),
            .product(name: "NIOHTTP1", package: "swift-nio"),
            .product(name: "NIOTLS", package: "swift-nio"),
        ]),
        .testTarget(name: "LabNetworkingTests", dependencies: ["LabNetworking"]),
    ],
    swiftLanguageModes: [.v5]
)
