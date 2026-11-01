import Foundation
import CoreGraphics
import CryptoKit
import os

// PRODUCTION_GUARDS

private struct Record {
    let executor: NativeExecutor
    let operation: String
    let from: [Double]?
    let to: [Double]?
}
private struct XCUIApplication { let bundleIdentifier: String }
private enum ViloxNativeEvents {
    static var textReply: [String: Any] = [:]
    static var textRequests: [String?] = []
    static func textState(for: String, application: XCUIApplication, expectedValue: String?) throws -> [String: Any] {
        textRequests.append(expectedValue); return textReply
    }
    static func keyboardFocus(for: String, application: XCUIApplication, expectedIdentity: String) throws -> NSNumber { true }
    static func record(forOperation: String, point: CGPoint, end: CGPoint, duration: Double, text: String, orientation: Int) throws -> Any { forOperation }
    static func pinchRecord(atCenter: CGPoint, radius: Double, scale: Double, duration: Double, orientation: Int) throws -> Any { "pinch" }
    static func submitRecord(_ value: Any, completion: @escaping (Bool, String) -> Void) throws {
        let record = value as! Record, executor = record.executor
        executor.dispatchedRecords.append(record)
        executor.inputs += 1
        executor.onInput?()
        if executor.throwDispatch { throw ViloxError.invalid("controlled SDK dispatch exception") }
        DispatchQueue.main.asyncAfter(deadline: .now() + executor.callbackDelay) {
            completion(executor.nativeSuccess, "controlled native callback")
        }
    }
}

// The capture/native-read/record-construction boundary is controlled. The
// entire production ActRun, portable IR, session and record submitter execute.
private final class NativeExecutor {
    private static let inputLog = Logger(subsystem: "dev.vilox.fixture", category: "act")
    struct Capture {
        var sequence = "0"
        let app: String
        let treeComplete = true
        let nodes: [[String: Any]]
        let tree: [[String: Any]]
        let nativeIdentities: [String]
        let targets: [Int: String]
        let hitPoints: [Int: [Double]]
        let viewport: [String: Any] = ["physicalSize": [100, 100], "transform": [1.0, 0, 0, 1.0, 0, 0]]
    }
    struct Step {
        let record: Any
        var before: (() throws -> Void)?
        var after: (() throws -> Void)?
    }
    let session = ExecutionSession()
    let allowed = ["dev.vilox.demo"]
    var current = "dev.vilox.demo"
    var frame: Capture
    var inputs = 0
    var reads = 0
    var nativeSuccess = true
    var throwDispatch = false
    var callbackDelay = 0.0
    var onInput: (() -> Void)?
    var liveIdentity: String?
    var captureFails = false
    var readbackFails = false
    var operations: [String] = []
    var dispatchedRecords: [Record] = []
    var targetChecks: [String] = []
    var liveIdentities: [String: String] = [:]
    var foreground = true
    init(_ frame: Capture) { self.frame = frame }
    func capture(_ app: String, projection: String) throws -> (Capture, Data, [[String: Any]]?) {
        dispatchPrecondition(condition: .onQueue(.main))
        try session.checkReadable(); reads += 1
        if projection == "pixels" && captureFails { throw ViloxError.invalid("controlled capture failure") }
        var sampled = frame; sampled.sequence = String(reads)
        return (sampled, Data("controlled PNG bytes".utf8), nil)
    }
    func validateForeground(_ frame: Capture) throws {
        if !foreground { throw NativeActFailureError.code("APP_NOT_FOREGROUND") }
    }
    func logicalPoint(_ point: [Double], _ frame: Capture) throws -> CGPoint {
        guard point.count == 2, point.allSatisfy({ $0.isFinite && $0 >= 0 && $0 < 100 }) else { throw ViloxError.invalid("point") }
        return CGPoint(x: point[0], y: point[1])
    }
    func selectedPoint(_ params: [String: Any], _ source: Capture, requestId: String, targetGuard: [String: Any]?) throws -> CGPoint {
        let id = (params["selector"] as! [String: String])["nodeId"]!
        targetChecks.append(id)
        let index = source.nodes.firstIndex { $0["nodeId"] as? String == id }!
        return try NativeTargetValidation.point(source: source.nodes[index], live: source.nodes[index],
            sourceIdentity: source.nativeIdentities[index], liveIdentity: liveIdentities[id] ?? liveIdentity ?? source.nativeIdentities[index],
            sourcePoint: source.hitPoints[index], livePoint: source.hitPoints[index], viewport: source.viewport,
            fields: targetGuard?["fields"] as? [String])
    }
    func prepare(_ operation: String, _ params: [String: Any], _ frame: Capture, requestId: String, targetGuard: [String: Any]?) throws -> [Step] {
        if params["selector"] != nil && !["swipe", "drag"].contains(operation) {
            _ = try selectedPoint(params, frame, requestId: requestId, targetGuard: targetGuard)
        }
        operations.append(operation)
        return [Step(record: Record(executor: self, operation: operation, from: params["from"] as? [Double], to: params["to"] as? [Double]), after: {
            if self.readbackFails { throw ViloxError.invalid("controlled readback failure") }
        })]
    }
    private func record(_ operation: String, point: CGPoint = .zero, text: String = "") throws -> Step {
        Step(record: Record(executor: self, operation: operation, from: nil, to: nil))
    }
    func prepareType(_ params: [String: Any], _ source: Capture) throws -> [Step] {
        let requestId = "type-fixture"
        let targetGuard: [String: Any]? = ["fields": ["id"]]
        switch "type" {
        // PRODUCTION_TYPE_PREPARATION
        default: fatalError("only production type preparation is included")
        }
    }
    // PRODUCTION_CAPABILITIES
    // PRODUCTION_PERFORM
    // PRODUCTION_ACT
    @MainActor
    func run(_ request: NativeActRequest) async -> NativeActResult {
        var delivered: NativeActResult?
        let bytes = try! JSONEncoder().encode(request)
        let task = session.beginAct(request, fingerprint: bytes) { delivered = $0 }!
        let result = await ActRun(self, request, task, started: DispatchTime.now().uptimeNanoseconds).execute()
        session.finishAct(task, result: result)
        precondition(delivered?.effect == result.effect)
        return result
    }
}

private var checks = 0
private func check(_ condition: Bool, _ reason: String) {
    precondition(condition, reason); checks += 1
}
private func node(_ id: String, text: String = "Caption", children: [[String: Any]] = []) -> [String: Any] {
    ["nodeId": id, "id": id, "text": text, "label": text, "class": "48", "role": "button", "package": "dev.vilox.demo",
     "bounds": [10, 10, 90, 90], "enabled": true, "visible": true, "clickable": true, "editable": false, "children": children]
}
private func frame(_ nodes: [[String: Any]], identities: [String]? = nil, inputBindings: Bool = true, points: [Int: [Double]]? = nil) -> NativeExecutor.Capture {
    var flat: [[String: Any]] = []
    func visit(_ children: [[String: Any]]) {
        for child in children { flat.append(child); visit(child["children"] as! [[String: Any]]) }
    }
    visit(nodes)
    return NativeExecutor.Capture(app: "dev.vilox.demo", nodes: flat, tree: nodes,
        nativeIdentities: identities ?? flat.map { $0["id"] as! String },
        targets: inputBindings ? Dictionary(uniqueKeysWithValues: flat.indices.map { ($0, "native-target") }) : [:],
        hitPoints: inputBindings ? points ?? Dictionary(uniqueKeysWithValues: flat.indices.map { ($0, [50.0, 50.0]) }) : [:])
}
private func request(_ executor: NativeExecutor, _ action: String = "tap", timeout: Int64 = 1000) -> NativeActRequest {
    NativeActRequest(protocolVersion: "2.0.0", actionId: UUID().uuidString, sessionId: executor.session.id,
        sequence: "1", app: "dev.vilox.demo", target: NativeActTarget(selector: .object(["id": .string("target")])),
        action: NativeActAction(kind: action), timeoutMs: timeout)
}

@main
private struct NativeActChecks {
    @MainActor
    static func main() async throws {
        // The authority corpus stays in contracts/testdata; execute the real
        // NativeSelector against that file rather than maintaining iOS goldens.
        precondition(CommandLine.arguments.count == 2, "shared selector corpus path required")
        let corpusData = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))
        let corpus = try JSONSerialization.jsonObject(with: corpusData) as! [String: Any]
        let corpusTree = corpus["tree"] as! [[String: Any]]
        let corpusCases = corpus["cases"] as! [[String: Any]]
        for item in corpusCases {
            let name = item["name"] as! String
            let unavailable = item["unavailable"] as? Bool == true
            do {
                let actual = try NativeSelector(tree: corpusTree, current: {}).resolve(item["selector"] as! [String: Any])
                    .map { $0["nodeId"] as! String }
                check(!unavailable && actual == item["matches"] as? [String], "shared selector case \(name): unexpected matches \(actual)")
            } catch let error as NativeActFailureError {
                check(unavailable && error.code == "TARGET_FACT_UNAVAILABLE", "shared selector case \(name): unexpected failure \(error.code)")
            }
        }
        print("Shared portable selector corpus: \(corpusCases.count) production NativeSelector cases passed")

        // Portable logical/relational IR, strict unknown facts and literal text.
        let tree = [node("parent", children: [node("child", text: "a\u{301}"), node("second", text: "value")])]
        func selected(_ selector: [String: Any]) throws -> [String] {
            try NativeSelector(tree: tree, current: {}).resolve(selector).map { $0["id"] as! String }
        }
        check(try selected(["kind": "descendant", "ancestor": ["id": "parent"], "locator": ["id": "child"]]) == ["child"], "descendant scope")
        check(try selected(["kind": "nth", "locator": ["role": "button"], "index": -1]) == ["second"], "negative nth uses tree order")
        check(try selected(["kind": "filter", "locator": ["id": "parent"], "has": ["id": "second"]]) == ["parent"], "has uses descendants")
        check(try selected(["kind": "filter", "locator": ["id": "parent"], "hasText": "value"]) == ["parent"], "hasText uses subtree")
        check(try selected(["kind": "or", "locators": [["id": "child"], ["id": "second"]]]) == ["child", "second"], "or preserves tree order")
        check(try selected(["kind": "and", "locators": [["id": "child"], ["text": ["mode": "contains", "value": "a\u{301}"]]]]) == ["child"], "contains literal")
        check(try selected(["text": "á"]).isEmpty, "portable literals do not normalize Unicode")
        check(try selected(["id": "child", "text": "a\u{301}"]) == ["child"], "literal exact")
        for selector: [String: Any] in [["nodeId": "child"], ["text": ["mode": "regex", "pattern": ".*"]], ["hint": "missing"]] {
            do { _ = try selected(selector); preconditionFailure("unsupported or unknown selector accepted") }
            catch let error as NativeActFailureError { check(["INVALID_REQUEST", "TARGET_FACT_UNAVAILABLE"].contains(error.code), "typed selector failure") }
        }
        var missing = node("child"); missing["unavailableFields"] = ["text"]
        do { _ = try NativeSelector(tree: [missing], current: {}).resolve(["id": "child", "text": "Caption"]); preconditionFailure("unknown text chose a target") }
        catch let error as NativeActFailureError { check(error.code == "TARGET_FACT_UNAVAILABLE", "unknown facts remain unknown") }
        for protection in ["protected", "unknown"] {
            var protected = node("secure"); protected["inputProtection"] = protection; protected["text"] = "••••"
            for selector: [String: Any] in [["id": "secure", "text": "••••"], ["kind": "filter", "locator": ["id": "secure"], "hasNotText": "raw secret"]] {
                do { _ = try NativeSelector(tree: [protected], current: {}).resolve(selector); preconditionFailure("unreadable text used as a semantic fact") }
                catch let error as NativeActFailureError { check(error.code == "TARGET_FACT_UNAVAILABLE", "protected/unknown input text stays unavailable") }
            }
        }
        let capability = NativeExecutor(frame([node("target")])).capabilities()["act"] as! [String: Any]
        let support = try JSONDecoder().decode(NativeActSupport.self, from: jsonBytes(capability["actSupport"]!))
        check(support.regexDialect == "none" && support.textMatches == ["exact", "contains"] &&
              support.typeModes == ["replace", "append"] && support.keys == ["Enter", "Backspace"] &&
              support.selectorFields.contains("scrollable") && support.actions.contains("scrollUntil"), "actual act capability declares its strict support")
        for mode in ["public-missing", "public-complete", "protected", "replace"] {
            let typed = NativeExecutor(frame([node("target")]))
            ViloxNativeEvents.textRequests = []
            ViloxNativeEvents.textReply = ["secure": mode == "protected", "empty": false]
            if mode == "public-complete" { ViloxNativeEvents.textReply["value"] = "full prefix 👨‍👩‍👧‍👦\n" }
            let params: [String: Any] = ["selector": ["nodeId": "target"], "text": "suffix", "replace": mode == "replace"]
            do {
                let steps = try typed.prepareType(params, typed.frame)
                check(mode != "public-missing" && steps.count == 2 && typed.inputs == 0, "type preflight retains owned native steps without input")
                try steps.last!.after?()
                let expected = mode == "protected" ? nil : mode == "replace" ? "suffix" : "full prefix 👨‍👩‍👧‍👦\nsuffix"
                check(ViloxNativeEvents.textRequests.last! == expected, "public complete equality and protected unreadability remain distinct")
            } catch let error as NativeActFailureError {
                check(mode == "public-missing" && error.code == "TARGET_FACT_UNAVAILABLE" && typed.inputs == 0, "missing public prefix cannot default to empty")
            }
        }

        for action in ["tap", "longPress", "doubleTap", "type", "key", "swipe", "drag", "pinch", "setChecked", "scrollUntil"] {
            var target = node("target"); target["editable"] = true; target["inputProtection"] = "public"; target["checked"] = false
            let executor = NativeExecutor(frame([target]))
            var input = request(executor, action)
            if action == "type" { input.action.text = "typed"; input.action.mode = "replace" }
            if action == "key" { input.target = nil; input.action.key = "Enter" }
            if action == "swipe" || action == "scrollUntil" { input.action.direction = "up" }
            if action == "drag" { input.action.to = NativeActTarget(point: [70, 70]) }
            if action == "pinch" { input.action.scale = 2 }
            if action == "setChecked" {
                input.action.checked = true
                executor.onInput = { target["checked"] = true; executor.frame = frame([target]) }
            }
            if action == "scrollUntil" {
                target["scrollable"] = true; executor.frame = frame([target])
                input.action.until = .object(["id": .string("arrived")]); input.action.maxSwipes = 1
                executor.onInput = { target["children"] = [node("arrived")]; executor.frame = frame([target]) }
            }
            let result = await executor.run(input)
            check(result.effect == "applied" && result.failure == nil && executor.inputs == 1, "action uses one owned native record: \(action)")
        }
        for sourceSelector in [true, false] {
            for destinationSelector in [true, false] {
                let executor = NativeExecutor(frame([node("target"), node("destination")], points: [0: [25, 35], 1: [75, 65]]))
                var input = request(executor, "swipe")
                if !sourceSelector { input.target = NativeActTarget(point: [22, 33]) }
                input.action.to = destinationSelector ? NativeActTarget(selector: .object(["id": .string("destination")])) : NativeActTarget(point: [82, 12])
                let result = await executor.run(input)
                let expectedFrom = sourceSelector ? [25.0, 35] : [22.0, 33]
                let expectedTo = destinationSelector ? [75.0, 65] : [82.0, 12]
                let expectedGuards = (sourceSelector ? ["target"] : []) + (destinationSelector ? ["destination"] : [])
                check(result.effect == "applied" && result.failure == nil && executor.inputs == 1 && executor.reads == 1 &&
                      executor.dispatchedRecords.count == 1 && executor.dispatchedRecords[0].operation == "swipe" &&
                      executor.dispatchedRecords[0].from == expectedFrom && executor.dispatchedRecords[0].to == expectedTo &&
                      executor.targetChecks == expectedGuards,
                      "swipe.to dispatch preserves same-frame guarded endpoints: sourceSelector=\(sourceSelector) destinationSelector=\(destinationSelector)")
            }
        }
        let changedDestination = NativeExecutor(frame([node("target"), node("destination")]))
        changedDestination.liveIdentities["destination"] = "replacement"
        var changedSwipe = request(changedDestination, "swipe", timeout: 20)
        changedSwipe.action.to = NativeActTarget(selector: .object(["id": .string("destination")]))
        let changedSwipeResult = await changedDestination.run(changedSwipe)
        check(changedSwipeResult.failure == "TIMEOUT" && changedSwipeResult.effect == "not_applied" &&
              changedDestination.inputs == 0 && changedDestination.dispatchedRecords.isEmpty && changedDestination.operations.isEmpty,
              "swipe.to rejects changed destination before record construction or dispatch")
        let missingDirection = NativeExecutor(frame([node("target")]))
        let missingDirectionResult = await missingDirection.run(request(missingDirection, "swipe"))
        check(missingDirectionResult.failure == "INVALID_REQUEST" && missingDirection.inputs == 0,
              "swipe without direction or destination cannot default to upward input")
        var explicitSurface = node("target"); explicitSurface["scrollable"] = true
        let outside = NativeExecutor(frame([explicitSurface, node("arrived")]))
        var scopedScroll = request(outside, "scrollUntil")
        scopedScroll.action.direction = "up"; scopedScroll.action.maxSwipes = 0
        scopedScroll.action.until = .object(["id": .string("arrived")])
        let outsideResult = await outside.run(scopedScroll)
        check(outsideResult.failure == "SCROLL_EXHAUSTED" && outsideResult.effect == "not_applied" && outside.inputs == 0,
              "explicit scroll container cannot complete from visible until outside its subtree")
        for scenario in ["already-visible", "unique", "ambiguous", "unknown", "offscreen", "surface-disappears"] {
            var surface = node("surface"); surface["scrollable"] = true
            var arrived = node("arrived"); arrived["scrollable"] = false
            let scroll = NativeExecutor(frame([surface]))
            var input = request(scroll, "scrollUntil", timeout: 1000); input.target = nil
            input.action.direction = "up"; input.action.maxSwipes = 1; input.action.until = .object(["id": .string("arrived")])
            var expectedEffect = "applied", expectedFailure: String? = nil, expectedInputs = 1
            switch scenario {
            case "already-visible": scroll.frame = frame([arrived]); expectedEffect = "not_applied"; expectedInputs = 0
            case "ambiguous": var second = node("second"); second["scrollable"] = true; scroll.frame = frame([surface, second]); expectedEffect = "not_applied"; expectedFailure = "AMBIGUOUS"; expectedInputs = 0
            case "unknown": scroll.frame = frame([surface, node("unknown")]); expectedEffect = "not_applied"; expectedFailure = "TARGET_FACT_UNAVAILABLE"; expectedInputs = 0
            case "offscreen": arrived["visible"] = false; scroll.frame = frame([surface, arrived])
            default: break
            }
            scroll.onInput = { arrived["visible"] = true; scroll.frame = frame(scenario == "surface-disappears" ? [arrived] : [surface, arrived]) }
            let result = await scroll.run(input)
            check(result.effect == expectedEffect && result.failure == expectedFailure && scroll.inputs == expectedInputs,
                  "scrollUntil inferred container preserves unique/unknown/no-op semantics: \(scenario)")
        }
        for scenario in ["ambiguous", "unknown", "regex", "nodeId", "keys", "identity-change", "missing", "verify", "verify-timeout", "protected-value", "gone", "gone-remount", "appears", "screenshot", "capture", "callback-failure", "dispatch-failure", "stop", "timeout", "already-checked", "checked-no-input-binding", "checked-needs-input", "scroll-limit"] {
            var target = node("target"); target["editable"] = true; target["checked"] = false; target["inputProtection"] = "public"; target["scrollable"] = true
            let executor = NativeExecutor(frame([target]))
            var input = request(executor, timeout: 20)
            var expected = "applied", failure: String? = nil, inputs = 1
            switch scenario {
            case "ambiguous": executor.frame = frame([target, target]); expected = "not_applied"; failure = "AMBIGUOUS"; inputs = 0
            case "unknown": input.target?.selector = .object(["hint": .string("missing")]); expected = "not_applied"; failure = "TARGET_FACT_UNAVAILABLE"; inputs = 0
            case "regex": input.target?.selector = .object(["text": .object(["mode": .string("regex"), "pattern": .string(".*")])]); expected = "not_applied"; failure = "INVALID_REQUEST"; inputs = 0
            case "nodeId": input.target?.selector = .object(["nodeId": .string("target")]); expected = "not_applied"; failure = "INVALID_REQUEST"; inputs = 0
            case "keys": input.action = NativeActAction(kind: "type", text: "x", mode: "keys"); expected = "not_applied"; failure = "TEXT_ACTION_UNSUPPORTED"; inputs = 0
            case "identity-change": executor.liveIdentity = "replacement"; expected = "not_applied"; failure = "TIMEOUT"; inputs = 0
            case "missing": executor.frame = frame([]); expected = "not_applied"; failure = "TIMEOUT"; inputs = 0
            case "verify": input.verify = NativeActVerify(kind: "valueEquals", value: "after"); executor.onInput = { target["text"] = "after"; executor.frame = frame([target]) }
            case "verify-timeout": input.verify = NativeActVerify(kind: "valueEquals", value: "never"); failure = "TIMEOUT"
            case "protected-value": target["inputProtection"] = "protected"; target["text"] = "••••"; executor.frame = frame([target]); input.verify = NativeActVerify(kind: "valueEquals", value: "a different nonempty secret"); failure = "TARGET_FACT_UNAVAILABLE"
            case "gone": input.verify = NativeActVerify(kind: "gone"); executor.onInput = { executor.frame = frame([]) }
            case "gone-remount": input.verify = NativeActVerify(kind: "gone"); executor.onInput = { executor.frame = frame([target], identities: ["remounted-native-identity"]) }; failure = "TIMEOUT"
            case "appears": input.verify = NativeActVerify(kind: "appears", selector: .object(["id": .string("arrived")])); executor.onInput = { executor.frame = frame([target, node("arrived")]) }
            case "screenshot": input.capture = "afterScreenshot"
            case "capture": input.capture = "afterScreenshot"; executor.captureFails = true; failure = "CAPTURE_FAILED"
            case "callback-failure": executor.nativeSuccess = false; expected = "unknown"; failure = "INJECTION_UNCONFIRMED"
            case "dispatch-failure": executor.throwDispatch = true; expected = "unknown"; failure = "INJECTION_UNCONFIRMED"
            case "stop": executor.onInput = { _ = executor.session.stop() }; failure = "CANCELLED"
            case "timeout": input.timeoutMs = 100; executor.callbackDelay = 0.15; failure = "TIMEOUT"
            case "already-checked": input.action = NativeActAction(kind: "setChecked", checked: false); expected = "not_applied"; inputs = 0
            case "checked-no-input-binding", "checked-needs-input":
                target["enabled"] = false; target["visible"] = false; target["clickable"] = false
                executor.frame = frame([target], inputBindings: false)
                input.action = NativeActAction(kind: "setChecked", checked: scenario == "checked-needs-input")
                expected = "not_applied"; inputs = 0
                if scenario == "checked-needs-input" { failure = "TARGET_FACT_UNAVAILABLE" }
            case "scroll-limit": input.action = NativeActAction(kind: "scrollUntil", direction: "up", until: .object(["id": .string("absent")]), maxSwipes: 0); expected = "not_applied"; failure = "SCROLL_EXHAUSTED"; inputs = 0
            default: fatalError()
            }
            let result = await executor.run(input)
            check(result.effect == expected && result.failure == failure && executor.inputs == inputs,
                  "effect/receipt semantics: \(scenario) got \(result.effect) \(result.failure ?? "nil") inputs=\(executor.inputs)")
            if expected == "unknown" { check(executor.session.status().state == "restart_required", "uncertain SDK input closes admission") }
            if scenario == "screenshot" { check(result.after?.screenshot == Data("controlled PNG bytes".utf8).base64EncodedString() && result.after?.captureSeq == "2" && result.after?.appContext == "dev.vilox.demo", "screenshot uses actual capture bytes and source metadata") }
            if scenario == "checked-no-input-binding" { check(result.target?.point == nil && executor.operations.isEmpty, "satisfied checked state neither invents a point nor prepares input") }
        }
        let capture = NativeExecutor(frame([node("target")]))
        var input = request(capture); input.capture = "afterTreeDiff"
        capture.onInput = { capture.frame = frame([node("target", text: "updated")]) }
        let result = await capture.run(input)
        check(result.after?.treeDiff?.count == 1 && result.after?.treeDiff?[0].change == "changed" && result.after?.captureSeq == "2" && result.after?.appContext == "dev.vilox.demo" && result.after?.treeDiffTruncated == false, "diff uses stable native identity and actual source metadata")
        let capped = NativeExecutor(frame([node("target")]))
        var capInput = request(capped); capInput.capture = "afterTreeDiff"
        capped.onInput = { capped.frame = frame([node("target")] + (0..<501).map { node("added-\($0)") }) }
        let cappedResult = await capped.run(capInput)
        check(cappedResult.after?.treeDiff?.count == 500 && cappedResult.after?.treeDiffTruncated == true && cappedResult.effect == "applied", "diff bound explicitly discloses truncation")
        for changedAfterInput in [false, true] {
            let backgrounded = NativeExecutor(frame([node("target")]))
            if changedAfterInput { backgrounded.onInput = { backgrounded.foreground = false } }
            else { backgrounded.foreground = false }
            let backgroundResult = await backgrounded.run(request(backgrounded))
            check(backgroundResult.failure == "APP_NOT_FOREGROUND" && backgroundResult.effect == (changedAfterInput ? "applied" : "not_applied") && backgrounded.inputs == (changedAfterInput ? 1 : 0), "foreground changes preserve actual input effect")
        }
        let aliases = NativeExecutor(frame([node("target"), node("aliasA"), node("aliasB")], identities: ["target", "alias", "alias"]))
        var aliasInput = request(aliases); aliasInput.capture = "afterTreeDiff"
        let aliasResult = await aliases.run(aliasInput)
        check(aliasResult.failure == nil && aliasResult.after?.treeDiff?.isEmpty == true, "diff preserves distinct structural AX aliases")
        var checkedTarget = node("target"); checkedTarget["checked"] = true; checkedTarget["clickable"] = false
        let readonlyAliases = NativeExecutor(frame([checkedTarget, node("alias")], identities: ["shared-native", "shared-native"], inputBindings: false))
        var checkedInput = request(readonlyAliases, "setChecked"); checkedInput.action.checked = true
        let readonlyResult = await readonlyAliases.run(checkedInput)
        check(readonlyResult.failure == nil && readonlyResult.effect == "not_applied" && readonlyAliases.inputs == 0, "checked confirmation uses unique portable match without requiring native input identity uniqueness")
        print("iOS NativeAct: \(checks) production IR/ActRun/record-submitter/session fixture checks; no XCTest/device execution")
    }
}
