import Foundation
import Dispatch

// Only the SDK boundary and projection are substituted. The actual candidate
// and HTTP response catch bodies below come from production sources.
let ViloxNativeErrorDomain = "dev.vilox.mobile.native"
enum ViloxNativeErrorCode: Int { case captureChanged = 2 }
final class XCUIApplication {
    init(bundleIdentifier: String) {}
}
enum ViloxNativeEvents {
    static var error: Error?
    static var calls = 0
    static func candidate(for app: XCUIApplication, fields: Set<String>) throws -> [AnyHashable: Any] {
        calls += 1
        if let error { throw error }
        return ["geometry": ["foreground": true, "width": 390.0, "height": 844.0],
                "width": 1170, "height": 2532, "nodes": [[String: Any]]()]
    }
}
enum NativeCaptureTree {
    struct Projection { let tree: [[String: Any]] }
    static func project(_ nodes: [[String: Any]], sequence: String, app: String,
                        width: Int, height: Int, scaleX: Double, scaleY: Double) throws -> Projection {
        Projection(tree: nodes)
    }
}
final class ExecutorFixture {
    struct Session { let id = "session" }
    let session = Session()
    let current = "SECRET-App-value"
    var sequence: UInt64 = 0
    func checkReadable() throws {}
    // PRODUCTION_CANDIDATE
}

@main
struct NativeReadDiagnosticChecks {
    static func main() throws {
        var checks = 0
        func check(_ value: @autoclosure () -> Bool) {
            precondition(value())
            checks += 1
        }
        let fixture = ExecutorFixture()
        let secret = "SECRET-error-domain-description-object"
        func error(_ domain: String, _ code: Int) -> NSError {
            NSError(domain: domain, code: code, userInfo: [NSLocalizedDescriptionKey: secret,
                NSUnderlyingErrorKey: NSError(domain: secret, code: 999), "AXObject": secret])
        }
        func failed(_ response: NativeObservationResponse, status: Int, method: NativeReadMethod,
                    code: NativeObservationFailure = .captureFailed) throws {
            check(response.status == status)
            let body = try JSONSerialization.jsonObject(with: response.body) as! [String: Any]
            check(Set(body.keys) == ["code", "method"])
            check(body["method"] as? String == method.rawValue)
            check(body["code"] as? String == code.rawValue)
            check(!String(decoding: response.body, as: UTF8.self).contains(secret))
        }
        for (trace, domain, code, status, failure) in [
            ("native-error", ViloxNativeErrorDomain, 1, 500, NativeObservationFailure.captureFailed),
            ("capture-changed", ViloxNativeErrorDomain, 2, 409, NativeObservationFailure.captureChanged),
            ("unknown-native", secret, 913, 500, NativeObservationFailure.captureFailed)
        ] {
            Thread.current.threadDictionary["ViloxExecutionTrace"] = trace
            ViloxNativeEvents.error = error(domain, code)
            let before = ViloxNativeEvents.calls
            let result = NativeObservationResponse.capture(method: .candidate) { try fixture.candidate(fields: []) }
            try failed(result, status: status, method: .candidate, code: failure)
            check(ViloxNativeEvents.calls == before + 1)
            check(fixture.sequence == 0)
        }
        ViloxNativeEvents.error = nil
        Thread.current.threadDictionary["ViloxExecutionTrace"] = "post-candidate"
        let before = ViloxNativeEvents.calls
        let postCandidate = NativeObservationResponse.capture(method: .candidate) {
            _ = try fixture.candidate(fields: [])
            // Same boundary as the production server's schema validator.
            throw error(secret, 73)
        }
        try failed(postCandidate, status: 500, method: .candidate)
        check(ViloxNativeEvents.calls == before + 1)
        check(fixture.sequence == 1)
        for (trace, domain, code, method) in [
            ("cocoa", NSCocoaErrorDomain, 257, NativeReadMethod.observe),
            ("posix", NSPOSIXErrorDomain, 1, NativeReadMethod.appContext),
            ("osstatus", NSOSStatusErrorDomain, -60007, NativeReadMethod.observe),
            ("url", NSURLErrorDomain, -1001, NativeReadMethod.observe)
        ] {
            Thread.current.threadDictionary["ViloxExecutionTrace"] = trace
            try failed(NativeObservationResponse.capture(method: method) { throw error(domain, code) },
                       status: 500, method: method)
        }
        Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace")
        try failed(NativeObservationResponse.capture(method: .candidate) { throw error(secret, 74) },
                   status: 500, method: .candidate)
        check(Thread.current.threadDictionary["ViloxExecutionTrace"] == nil)
        Thread.current.threadDictionary["ViloxExecutionTrace"] = "successful-read"
        let success = NativeObservationResponse.capture(method: .candidate) { try fixture.candidate(fields: []) }
        check(success.status == 200)
        check(fixture.sequence == 2)
        Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace")
        print("Production read diagnostics Swift checks passed: \(checks)")
    }
}
