import Foundation

// Only these controlled stages may become a public native read failure.
// Arbitrary NSError/exception descriptions never enter the response.
enum NativeObservationFailure: String, Error {
    case sessionStopping = "NATIVE_OBSERVATION_SESSION_STOPPING"
    case captureFailed = "NATIVE_OBSERVATION_CAPTURE_FAILED"
    case captureChanged = "NATIVE_OBSERVATION_CAPTURE_CHANGED"
    case captureShapeInvalid = "NATIVE_OBSERVATION_CAPTURE_SHAPE_INVALID"
    case geometryInvalid = "NATIVE_OBSERVATION_GEOMETRY_INVALID"
    case nodeInvalid = "NATIVE_OBSERVATION_NODE_INVALID"
    case hierarchyInvalid = "NATIVE_OBSERVATION_HIERARCHY_INVALID"
    case encodingFailed = "NATIVE_OBSERVATION_ENCODING_FAILED"
}

enum NativeReadMethod: String { case observe, candidate; case appContext = "app-context" }

// Local diagnostics retain only fixed labels and the numeric NSError code.
// Even an NSError domain may contain App data, so never print an unknown one.
enum NativeReadDiagnostic {
    enum Stage: String { case nativeCall = "native-call", responseBody = "response-body", encoding }

    static func record(_ error: Error, method: NativeReadMethod, stage: Stage) {
        let failure = error as NSError
        func domainLabel(_ error: Error) -> String {
            switch (error as NSError).domain {
            case "dev.vilox.mobile.native": return "native"
            case NSCocoaErrorDomain: return "cocoa"
            case NSPOSIXErrorDomain: return "posix"
            case NSOSStatusErrorDomain: return "osstatus"
            case NSURLErrorDomain: return "url"
            default: return error is NativeObservationFailure ? "observation" : "other"
            }
        }
        let trace = Thread.current.threadDictionary["ViloxExecutionTrace"] as? String ?? ""
        if let underlying = failure.userInfo[NSUnderlyingErrorKey] as? NSError {
            NSLog("Vilox native diagnostic: event=read_failure requestId=%@ method=%@ stage=%@ domain=%@ code=%ld underlyingDomain=%@ underlyingCode=%ld",
                  trace, method.rawValue, stage.rawValue, domainLabel(error), failure.code, domainLabel(underlying), underlying.code)
        } else {
            NSLog("Vilox native diagnostic: event=read_failure requestId=%@ method=%@ stage=%@ domain=%@ code=%ld",
                  trace, method.rawValue, stage.rawValue, domainLabel(error), failure.code)
        }
    }
}

struct NativeObservationResponse {
    let status: Int
    let body: Data
    let method: NativeReadMethod

    init(status: Int, body: Data, method: NativeReadMethod) {
        self.status = status
        self.body = body
        self.method = method
    }

    static func capture(method: NativeReadMethod = .observe, _ observe: () throws -> [String: Any]) -> NativeObservationResponse {
        let value: [String: Any]
        do { value = try observe() }
        catch let failure as NativeObservationFailure {
            NativeReadDiagnostic.record(failure, method: method, stage: .responseBody)
            return failed(failure, method: method)
        }
        catch {
            NativeReadDiagnostic.record(error, method: method, stage: .responseBody)
            return failed(.captureFailed, method: method)
        }
        // Foundation raises an Objective-C exception for some invalid objects;
        // Swift's catch cannot intercept it. Reject those before serialization.
        guard JSONSerialization.isValidJSONObject(value) else { return failed(.encodingFailed, method: method) }
        do {
            return NativeObservationResponse(status: 200,
                body: try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys]),
                method: method)
        } catch {
            NativeReadDiagnostic.record(error, method: method, stage: .encoding)
            return failed(.encodingFailed, method: method)
        }
    }

    func withXCTestIssue() -> NativeObservationResponse {
        return Self.failed(.captureFailed, method: method)
    }

    private static func failed(_ failure: NativeObservationFailure, method: NativeReadMethod) -> NativeObservationResponse {
        // The enum contains only fixed ASCII codes, so this error response does
        // not need the encoder whose failure it may be reporting.
        let conflict = failure == .sessionStopping || failure == .captureChanged
        return NativeObservationResponse(status: conflict ? 409 : 500,
            body: Data("{\"code\":\"\(failure.rawValue)\",\"method\":\"\(method.rawValue)\"}".utf8),
            method: method)
    }

    var httpBytes: Data {
        let reason = status == 200 ? "OK" : status == 409 ? "Conflict" : "Internal Server Error"
        var bytes = Data("HTTP/1.1 \(status) \(reason)\r\nContent-Type: application/json\r\nContent-Length: \(body.count)\r\nConnection: close\r\n\r\n".utf8)
        bytes.append(body)
        return bytes
    }
}
