import Foundation

// Only these controlled stages may become a public native read failure.
// Arbitrary NSError/exception descriptions never enter the response.
enum NativeObservationFailure: String, Error, CaseIterable {
    case busy = "NATIVE_OBSERVATION_BUSY"
    case epochUnavailable = "NATIVE_OBSERVATION_EPOCH_UNAVAILABLE"
    case captureFailed = "NATIVE_OBSERVATION_CAPTURE_FAILED"
    case captureChanged = "NATIVE_OBSERVATION_CAPTURE_CHANGED"
    case captureShapeInvalid = "NATIVE_OBSERVATION_CAPTURE_SHAPE_INVALID"
    case geometryInvalid = "NATIVE_OBSERVATION_GEOMETRY_INVALID"
    case nodeInvalid = "NATIVE_OBSERVATION_NODE_INVALID"
    case hierarchyInvalid = "NATIVE_OBSERVATION_HIERARCHY_INVALID"
    case encodingFailed = "NATIVE_OBSERVATION_ENCODING_FAILED"
}

struct NativeObservationResponse {
    let status: Int
    let body: Data

    static func capture(_ observe: () throws -> [String: Any]) -> NativeObservationResponse {
        let value: [String: Any]
        do { value = try observe() }
        catch let failure as NativeObservationFailure { return failed(failure) }
        catch { return failed(.captureFailed) }
        // Foundation raises an Objective-C exception for some invalid objects;
        // Swift's catch cannot intercept it. Reject those before serialization.
        guard JSONSerialization.isValidJSONObject(value) else { return failed(.encodingFailed) }
        do {
            return NativeObservationResponse(status: 200,
                body: try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys]))
        } catch { return failed(.encodingFailed) }
    }

    private static func failed(_ failure: NativeObservationFailure) -> NativeObservationResponse {
        // The enum contains only fixed ASCII codes, so this error response does
        // not need the encoder whose failure it may be reporting.
        NativeObservationResponse(status: 500,
            body: Data("{\"code\":\"\(failure.rawValue)\",\"method\":\"observe\"}".utf8))
    }

    var httpBytes: Data {
        let reason = status == 200 ? "OK" : "Internal Server Error"
        var bytes = Data("HTTP/1.1 \(status) \(reason)\r\nContent-Type: application/json\r\nContent-Length: \(body.count)\r\nConnection: close\r\n\r\n".utf8)
        bytes.append(body)
        return bytes
    }
}
