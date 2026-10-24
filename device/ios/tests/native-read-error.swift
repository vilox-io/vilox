import Foundation

@main
struct NativeReadErrorChecks {
    static func main() throws {
        let schema = try JSONSerialization.jsonObject(with: Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))) as! [String: Any]
        let definitions = schema["$defs"] as! [String: Any]
        let definition = definitions["NativeReadError"] as! [String: Any]
        let properties = definition["properties"] as! [String: Any]
        let code = properties["code"] as! [String: Any]
        let canonical = Set(code["enum"] as! [String])
        var checks = 0
        func check(_ condition: @autoclosure () -> Bool, _ message: String) {
            precondition(condition(), message)
            checks += 1
        }
        for failure in NativeObservationFailure.allCases {
            check(canonical.contains(failure.rawValue), "noncanonical native failure")
            var calls = 0
            let response = NativeObservationResponse.capture {
                calls += 1
                throw failure
            }
            let body = try JSONSerialization.jsonObject(with: response.body) as! [String: Any]
            check(calls == 1, "read retried")
            let conflict = [.busy, .sessionChanged, .sessionStopping, .captureChanged].contains(failure)
            let status = conflict ? 409 : 500
            check(response.status == status, "failed read lost its controlled HTTP status")
            check(Set(body.keys) == ["code", "method"], "unexpected error field")
            check(body["method"] as? String == "observe", "wrong method")
            check(body["code"] as? String == failure.rawValue, "wrong controlled code")
            let bytes = response.httpBytes
            let separator = bytes.range(of: Data("\r\n\r\n".utf8))!
            let header = String(data: bytes[..<separator.lowerBound], encoding: .utf8)!
            check(header.contains("HTTP/1.1 \(status) \(conflict ? "Conflict" : "Internal Server Error")"), "wrong HTTP status")
            check(header.contains("Content-Length: \(response.body.count)"), "wrong body length")
            check(bytes[separator.upperBound...] == response.body, "body changed in HTTP framing")
            let candidate = NativeObservationResponse.capture(method: .candidate) { throw failure }
            let candidateBody = try JSONSerialization.jsonObject(with: candidate.body) as! [String: Any]
            check(candidate.status == status && candidateBody["method"] as? String == "candidate", "candidate error lost its method")
            check(candidateBody["code"] as? String == failure.rawValue, "candidate error changed meaning")
            let context = NativeObservationResponse.capture(method: .appContext) { throw failure }
            let contextBody = try JSONSerialization.jsonObject(with: context.body) as! [String: Any]
            check(context.status == status && contextBody["method"] as? String == "app-context", "App context lost typed error/status")
        }
        let secret = "must-never-escape-native-exception"
        let arbitrary = NativeObservationResponse.capture {
            throw NSError(domain: secret, code: 55, userInfo: [NSLocalizedDescriptionKey: secret])
        }
        let arbitraryBody = String(data: arbitrary.body, encoding: .utf8)!
        check(!arbitraryBody.contains(secret), "raw native error escaped")
        check(arbitraryBody.contains(NativeObservationFailure.captureFailed.rawValue), "untyped failure not conservative")
        let encoding = NativeObservationResponse.capture { ["notJSON": Date()] }
        check(encoding.status == 500, "encoding failure returned success")
        check(String(data: encoding.body, encoding: .utf8)!.contains(NativeObservationFailure.encodingFailed.rawValue), "encoding failure misclassified")
        let value: [String: Any] = ["treeStructure": "hierarchical", "tree": [], "captureSeq": "1", "screenshot": "cG5n"]
        var successCalls = 0
        let success = NativeObservationResponse.capture { successCalls += 1; return value }
        check(successCalls == 1, "successful read retried")
        check(success.status == 200, "successful read failed")
        let original = try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys])
        check(success.body == original, "successful payload encoding changed")
        check(success.httpBytes.starts(with: Data("HTTP/1.1 200 OK\r\n".utf8)), "success framing changed")
        print("Native read error Swift checks passed: \(checks)")
    }
}
