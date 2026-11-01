import XCTest

final class ViloxAutomationTests: XCTestCase {
    @MainActor
    func testRunNativeServer() async throws {
        continueAfterFailure = false
        NSLog("Vilox native Runner sourceHash=%@ schemaHash=%@", NativeIdentity.sourceHash, NativeIdentity.schemaHash)
        let environment = ProcessInfo.processInfo.environment
        guard let encoded = environment["VILOX_CONNECTION_BASE64"],
              let bytes = Data(base64Encoded: encoded) else {
            throw XCTSkip("Explicit device connection settings are required")
        }
        let config = try jsonObject(bytes)
        let bundle = Bundle(for: ViloxAutomationTests.self)
        guard let schema = bundle.url(forResource: "schema", withExtension: "json") else {
            throw ViloxError.invalid("compiled schema missing")
        }
        let server = try NativeServer(config: config, schema: schema)
        defer { server.stop() }
        _ = try server.start()
        await server.waitUntilStopped()
    }
}
