import XCTest

final class ViloxAutomationTests: XCTestCase {
    override func record(_ issue: XCTIssue) {
        let dictionary = Thread.current.threadDictionary
        // This process is a server, not a test suite. XCTest records daemon
        // failures — a screenshot request timeout is the documented example —
        // as test issues, and a recorded issue interrupts the async test
        // method, killing the listener while the session has healthy work
        // queued behind one failed operation. No operational failure may ever
        // reach XCTest's verdict: the issue is captured as per-thread
        // operation evidence (ViloxNativeEvents converts it into that
        // operation's error) and logged with the operation's trace id when
        // one is present. Fatal startup failures still terminate the test by
        // throwing, never through this recording channel.
        let trace = dictionary["ViloxExecutionTrace"] as? String ?? ""
        NSLog("Vilox native diagnostic: event=xctest_issue_intercepted requestId=%@ detail=%@", trace, issue.compactDescription)
        dictionary[ViloxCommandIssueKey] = issue.compactDescription
    }

    @MainActor
    func testRunNativeServer() async throws {
        continueAfterFailure = true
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
