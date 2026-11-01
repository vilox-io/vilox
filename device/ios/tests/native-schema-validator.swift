import Foundation

@main
struct NativeSchemaValidatorChecks {
    static func main() throws {
        let validator = try SchemaValidator(url: URL(fileURLWithPath: CommandLine.arguments[1]))
        var checks = 0
        func check(_ condition: @autoclosure () -> Bool, _ message: String) {
            precondition(condition(), message)
            checks += 1
        }
        func parsed(_ value: [String: Any]) throws -> [String: Any] {
            try jsonObject(jsonBytes(value))
        }
        func valid(_ name: String, _ value: [String: Any]) throws {
            try validator.validate(name, parsed(value))
            checks += 1
        }
        func invalid(_ name: String, _ value: [String: Any], _ reason: String? = nil) throws {
            do {
                try validator.validate(name, parsed(value))
                preconditionFailure("invalid \(name) accepted")
            } catch ViloxError.invalid(let actual) {
                check(reason == nil || actual == reason, "\(name): expected \(reason ?? "failure"), got \(actual)")
            }
        }
        func tree(_ levels: Int, leaf change: ([String: Any]) -> [String: Any] = { $0 }) -> [String: Any] {
            var node = change(["nodeId": "leaf", "text": "完整叶子🙂e\u{0301}", "enabled": true,
                               "bounds": [0, 0, 10, 10], "inputProtection": "public",
                               "children": [[String: Any]]()])
            for level in 1..<levels {
                node = ["nodeId": "node-\(level)", "text": "", "enabled": true,
                        "bounds": [0, 0, 10, 10], "children": [node]]
            }
            return node
        }
        func candidate(_ node: [String: Any]) -> [String: Any] {
            ["captureSeq": "1", "appContext": "fixture.app", "viewport": ["physicalSize": [10, 10]],
             "tree": [node], "treeStructure": "hierarchical", "treeComplete": true,
             "keyboardVisible": false, "sessionId": "fixture-session"]
        }
        func capture(_ node: [String: Any]) -> [String: Any] {
            ["method": "ios-xctest-bookends-v1", "source": ["sessionId": "fixture-session"], "peerTree": [node]]
        }
        func leaf(_ root: [String: Any], levels: Int) -> [String: Any] {
            var node = root
            for _ in 1..<levels { node = (node["children"] as! [[String: Any]])[0] }
            return node
        }

        // The real capture producer accepts depth 0...99. Schema traversal is
        // not another payload budget; 21 levels already broke the old checker.
        for levels in [1, 20, 21, 30, 60, 100] {
            let node = tree(levels)
            try valid("UINode", node)
            try valid("NativeCandidate", candidate(node))
            try valid("NativeCaptureEvidence", capture(node))
            let response = NativeObservationResponse.capture(method: .candidate) {
                let value = try parsed(candidate(node))
                try validator.validate("NativeCandidate", value)
                return value
            }
            check(response.status == 200, "valid deep candidate became an HTTP error")
            let wire = try jsonObject(response.body)
            let last = leaf((wire["tree"] as! [[String: Any]])[0], levels: levels)
            check(last["text"] as? String == "完整叶子🙂e\u{0301}", "candidate serialization lost the deepest leaf")
        }

        // Observe has no full-output schema validation call in NativeServer.
        // Its real response encoder must still preserve the complete tree and
        // schema-checked capture evidence, rather than treating depth as failure.
        let observed = tree(100)
        let observation = NativeObservationResponse.capture(method: .observe) {
            let evidence = try parsed(capture(observed))
            try validator.validate("NativeCaptureEvidence", evidence)
            return ["tree": [observed], "treeComplete": true, "treeStructure": "hierarchical", "capture": evidence]
        }
        check(observation.status == 200, "deep observe response rejected")
        let observationWire = try jsonObject(observation.body)
        let peer = (observationWire["capture"] as! [String: Any])["peerTree"] as! [[String: Any]]
        check(leaf(peer[0], levels: 100)["nodeId"] as? String == "leaf", "observe peer tree was truncated")
        check(String(decoding: observation.httpBytes, as: UTF8.self).hasPrefix("HTTP/1.1 200 OK\r\n"), "native response wrapper changed")

        let badLeaves: [(String, ([String: Any]) -> [String: Any])] = [
            ("required field", { value in var v = value; v.removeValue(forKey: "enabled"); return v }),
            ("string", { value in var v = value; v["text"] = 42; return v }),
            ("boolean", { value in var v = value; v["enabled"] = 1; return v }),
            ("enum", { value in var v = value; v["inputProtection"] = "invented"; return v }),
            ("unknown field", { value in var v = value; v["rogue"] = true; return v }),
            ("minimum", { value in var v = value; v["bounds"] = [0, -1, 10, 10]; return v }),
            ("integer", { value in var v = value; v["bounds"] = [0, 0, 10.5, 10]; return v }),
            ("array", { value in var v = value; v["children"] = "not children"; return v }),
            ("duplicate item", { value in var v = value; v["unavailableFields"] = ["role", "role"]; return v })
        ]
        for (reason, change) in badLeaves {
            let node = tree(100, leaf: change)
            try invalid("UINode", node, reason)
            try invalid("NativeCandidate", candidate(node), reason)
            try invalid("NativeCaptureEvidence", capture(node), reason)
        }
        let invalidResponse = NativeObservationResponse.capture(method: .candidate) {
            let value = candidate(tree(100, leaf: badLeaves[1].1))
            try validator.validate("NativeCandidate", value)
            return value
        }
        check(invalidResponse.status == 500, "invalid deep leaf escaped response validation")
        let failure = try jsonObject(invalidResponse.body)
        check(failure["code"] as? String == "NATIVE_OBSERVATION_CAPTURE_FAILED", "controlled public error changed")
        check(Set(failure.keys) == ["code", "method"], "schema error details leaked into response")

        // Recursive selector variants exercise references, oneOf, anyOf and
        // allOf/if through the actual native request schemas.
        func selector(_ levels: Int, base: [String: Any] = ["id": "target"]) -> [String: Any] {
            var result = base
            for level in 0..<levels {
                switch level % 4 {
                case 0: result = ["kind": "descendant", "ancestor": ["id": "parent"], "locator": result]
                case 1: result = ["kind": "nth", "locator": result, "index": 0]
                case 2: result = ["kind": "filter", "locator": result, "hasText": "target"]
                default: result = ["kind": "and", "locators": [["id": "sibling"], result]]
                }
            }
            return result
        }
        func request(_ selected: [String: Any]) -> [String: Any] {
            ["protocolVersion": "2.0.0", "actionId": "action", "sessionId": "session", "sequence": "1", "app": "fixture.app",
             "action": ["kind": "tap"], "target": ["selector": selected], "timeoutMs": 1000,
             "verify": ["kind": "appears", "selector": selected]]
        }
        for depth in [1, 20, 64, 100] {
            let selected = selector(depth)
            try valid("Selector", selected)
            try valid("NativeActRequest", request(selected))
            try invalid("Selector", selector(depth, base: ["id": 42]), "protocol variant")
            try invalid("NativeActRequest", request(selector(depth, base: ["id": 42])), "protocol variant")
        }
        try invalid("NativeActTarget", ["selector": ["id": "target"], "point": [1, 2]], "protocol variant")
        try invalid("NativeActAction", ["kind": "tap", "text": "unexpected"], "protocol variant")
        try invalid("NativeActVerify", ["kind": "valueEquals"], "required field")
        try invalid("NativeActVerify", ["kind": "appears"], "required field")
        try invalid("NativeTargetGuard", ["kind": "selector"], "required field")
        try valid("NativeTargetGuard", ["kind": "snapshot"])
        try invalid("NativeTargetGuard", ["kind": "snapshot", "fields": ["id"]], "protocol excluded value")
        try invalid("NativeActAfter", ["treeDiffTruncated": true], "required field")
        try invalid("NativeActAfter", ["screenshot": "bytes"], "required field")
        try valid("NativeActAfter", ["screenshot": "bytes", "captureSeq": "1", "appContext": "fixture.app"])
        try valid("NativeObservationRequest", ["sessionId": "session", "projection": "tree"])
        try invalid("NativeObservationRequest", ["sessionId": "session", "projection": "invented"], "enum")
        try valid("NativeCaptureEvidence", ["method": "tree-only-v1", "source": ["sessionId": "session"]])
        try invalid("NativeCaptureEvidence", ["method": "tree-only-v1", "source": ["sessionId": "session"], "peerTree": [tree(1)]], "protocol variant")
        try invalid("NativeCaptureEvidence", ["method": "ios-xctest-bookends-v1", "source": ["sessionId": "session"]], "protocol variant")

        // The outer reply schemas still enforce required, enum, bool and
        // additionalProperties while their nested Act results are traversed.
        let act: [String: Any] = ["actionId": "action", "sessionId": "session", "effect": "applied",
                                  "timing": ["resolve": 1, "wait": 0, "act": 1, "verify": 0]]
        try valid("NativeExecutionReply", ["requestId": "request", "sessionId": "session", "status": "completed", "act": act])
        try valid("NativeActQueryResult", ["actionId": "action", "status": "finished", "result": act])
        try invalid("NativeActQueryResult", ["actionId": "action", "status": "finished"], "protocol variant")
        try invalid("NativeActQueryResult", ["actionId": "action", "status": "unknown", "result": act], "protocol variant")
        try invalid("NativeExecutionReply", ["requestId": "request", "sessionId": "session", "status": "invented"], "enum")
        try invalid("NativeExecutionReply", ["requestId": "request", "sessionId": "session", "status": "completed", "partial": 1], "boolean")
        try invalid("NativeCandidate", candidate(tree(1)).merging(["rogue": true]) { _, new in new }, "unknown field")

        let derived = try SchemaValidator(url: URL(fileURLWithPath: CommandLine.arguments[2]))
        try derived.validate("Expansion256", parsed(candidate(tree(1))))
        checks += 1
        try derived.validate("OverlapAny", ["left": true, "right": true])
        checks += 1
        try derived.validate("OverlapOne", ["left": true])
        checks += 1
        for object in [["left": true, "right": true], [:]] {
            do {
                try derived.validate("OverlapOne", object)
                preconditionFailure("oneOf must reject both multiple matches and zero matches")
            } catch ViloxError.invalid(let reason) { check(reason == "protocol variant", "oneOf branch count error changed") }
        }
        print("Native schema validator: \(checks) checks passed (packaged native schema plus 5 derived evaluator checks); 100-level candidate/observe trees, recursive selectors, native wrappers and invalid deepest leaves; no XCTest/device execution")
    }
}
