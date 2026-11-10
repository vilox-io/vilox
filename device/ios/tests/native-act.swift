import Foundation
import CoreGraphics
import CryptoKit
import os

// PRODUCTION_GUARDS
// PRODUCTION_PROJECTION

private struct Record {
    let executor: NativeExecutor
    let operation: String
    let from: [Double]?
    let to: [Double]?
    var text = ""
}
private struct XCUIApplication { let bundleIdentifier: String }
private enum XCUIElement { enum ElementType: UInt { case keyboard = 19, scrollView = 46, table = 26, collectionView = 32 } }
private enum ViloxNativeEvents {
    static var targetReply: [String: Any] = [:]
    static func targetState(for: String, application: XCUIApplication, fields: Set<String>) throws -> [String: Any] { targetReply }
    static var textReply: [String: Any] = [:]
    static var textRequests: [String?] = []
    static var textRead: ((String?) throws -> [String: Any])?
    static func textState(for: String, application: XCUIApplication, expectedValue: String?, latestValue: Bool) throws -> [String: Any] {
        textRequests.append(expectedValue)
        return try textRead?(expectedValue) ?? textReply
    }
    static var focusRead: ((String, String) throws -> NSNumber)?
    static func keyboardFocus(for target: String, application: XCUIApplication, expectedIdentity: String) throws -> NSNumber {
        try focusRead!(target, expectedIdentity)
    }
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
    static var scrollFrameLogs: [[String: Any]] = []
    private static func logScrollFrame(_ json: String) {
        // Only the platform log sink is doubled; the production formatter and predicate execute.
        scrollFrameLogs.append(try! JSONSerialization.jsonObject(with: Data(json.utf8)) as! [String: Any])
    }
    struct Capture {
        var sequence = "0"
        var sessionId = "fixture-session"
        let app: String
        var orientation = 1
        var viewport: [String: Any] = ["physicalSize": [100, 100], "transform": [1.0, 0, 0, 1.0, 0, 0]]
        var nodes: [[String: Any]]
        var tree: [[String: Any]]
        var treeComplete = true
        let targets: [Int: String]
        let nativeIdentities: [String]
        var hitPoints: [Int: [Double]]
        var keyboardVisible: Bool? = false
        var png = Data()
    }
    struct Step {
        let record: Any
        var activationPoint: CGPoint? = nil
        var before: (() throws -> Void)?
        var after: (() throws -> Void)?
    }
    let session = ExecutionSession()
    let allowed = ["dev.vilox.demo"]
    var current = "dev.vilox.demo"
    var frame: Capture
    var inputs = 0
    var reads = 0
    var capturedFields: [Set<String>?] = []
    var admittedTargets: [Int] = []
    var nativeSuccess = true
    var throwDispatch = false
    var callbackDelay = 0.0
    var onInput: (() -> Void)?
    var liveIdentity: String?
    var nativeTargetOverride: [String: Any] = [:]
    var onTargetRead: ((Int) -> [String: Any])?
    var captureFails = false
    var readbackFails = false
    var operations: [String] = []
    var dispatchedRecords: [Record] = []
    var targetChecks: [String] = []
    var liveIdentities: [String: String] = [:]
    var foreground = true
    var geometryStable = true
    var foregroundReads = 0
    var focusReads = 0
    var onFocusRead: ((Int) -> Void)?
    init(_ frame: Capture) { self.frame = frame }
    func capture(_ app: String, projection: String, fields: Set<String>? = nil) throws -> (Capture, Data, [[String: Any]]?) {
        dispatchPrecondition(condition: .onQueue(.main))
        try session.checkReadable(); reads += 1
        if projection == "pixels" && captureFails { throw ViloxError.invalid("controlled capture failure") }
        capturedFields.append(fields)
        var sampled = frame; sampled.sequence = String(reads)
        if let fields, !fields.contains("clickable") {
            sampled.nodes = sampled.nodes.map { node in
                var result = node; result.removeValue(forKey: "clickable")
                result["unavailableFields"] = (node["unavailableFields"] as? [String] ?? []) + ["clickable"]
                return result
            }
            sampled.hitPoints = [:]
        }
        return (sampled, Data("controlled PNG bytes".utf8), nil)
    }
    // Real target admission below runs against controlled SDK facts, not a
    // replacement implementation of identity/field/hit-point validation.
    func actionTarget(_ source: Capture, index: Int, fields: [String]?, requiresHitPoint: Bool = true) throws -> Capture {
        admittedTargets.append(index)
        var raw = frame.nodes[index]
        for (key, value) in onTargetRead?(index) ?? nativeTargetOverride { raw[key] = value }
        raw["childIndices"] = []; raw["bounds"] = (raw["bounds"] as! [Int]).map(Double.init)
        ViloxNativeEvents.targetReply = ["node": raw, "nativeIdentity": liveIdentities[source.nodes[index]["nodeId"] as! String] ?? liveIdentity ?? source.nativeIdentities[index],
            "hitPoint": frame.hitPoints[index] as Any]
        return try hydratedActionTarget(source, index: index, fields: fields, requiresHitPoint: requiresHitPoint)
    }
    // PRODUCTION_HYDRATION
    func validateForeground(_ frame: Capture) throws {
        foregroundReads += 1
        if !foreground { throw NativeActFailureError.code("APP_NOT_FOREGROUND") }
        if !geometryStable { throw NativeActFailureError.code("TARGET_NOT_STABLE") }
    }
    func logicalPoint(_ point: [Double], _ frame: Capture) throws -> CGPoint {
        guard point.count == 2, point.allSatisfy({ $0.isFinite && $0 >= 0 && $0 < 100 }) else { throw ViloxError.invalid("point") }
        return CGPoint(x: point[0], y: point[1])
    }
    func selectedPoint(_ params: [String: Any], _ source: Capture, requestId: String, targetGuard: [String: Any]?, activation: Bool = false) throws -> CGPoint {
        let id = (params["selector"] as! [String: String])["nodeId"]!
        targetChecks.append(id)
        let index = source.nodes.firstIndex { $0["nodeId"] as? String == id }!
        return try NativeTargetValidation.point(source: source.nodes[index], live: source.nodes[index],
            sourceIdentity: source.nativeIdentities[index], liveIdentity: liveIdentities[id] ?? liveIdentity ?? source.nativeIdentities[index],
            sourcePoint: source.hitPoints[index], livePoint: source.hitPoints[index], viewport: source.viewport,
            fields: targetGuard?["fields"] as? [String])
    }
    func prepare(_ operation: String, _ params: [String: Any], _ frame: Capture, requestId: String, targetGuard: [String: Any]?) throws -> [Step] {
        if operation == "type" { operations.append(operation); return try prepareType(params, frame, targetGuard: targetGuard) }
        if params["selector"] != nil && !["swipe", "drag"].contains(operation) {
            _ = try selectedPoint(params, frame, requestId: requestId, targetGuard: targetGuard)
        }
        operations.append(operation)
        return [Step(record: Record(executor: self, operation: operation, from: params["from"] as? [Double], to: params["to"] as? [Double]), after: {
            if self.readbackFails { throw ViloxError.invalid("controlled readback failure") }
        })]
    }
    private func record(_ operation: String, point: CGPoint = .zero, text: String = "") throws -> Step {
        Step(record: Record(executor: self, operation: operation, from: nil, to: nil, text: text))
    }
    func prepareType(_ params: [String: Any], _ source: Capture, targetGuard: [String: Any]? = ["kind": "selector", "fields": ["id"]]) throws -> [Step] {
        let requestId = "type-fixture"
        ViloxNativeEvents.focusRead = { target, identity in
            self.focusReads += 1; self.onFocusRead?(self.focusReads)
            guard self.foreground, let index = self.frame.targets.first(where: { $0.value == target })?.key,
                  self.frame.nodes[index]["editable"] as? Bool == true, self.frame.nodes[index]["enabled"] as? Bool == true,
                  (self.liveIdentities[self.frame.nodes[index]["nodeId"] as! String] ?? self.liveIdentity ?? self.frame.nativeIdentities[index]) == identity,
                  let focused = self.frame.nodes[index]["focused"] as? Bool else {
                throw ViloxError.invalid("controlled native focus target unavailable")
            }
            return NSNumber(value: focused)
        }
        // PRODUCTION_KEYBOARD_PREPARATION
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
     "bounds": [10, 10, 90, 90], "enabled": true, "visible": true, "clickable": true, "focused": false, "editable": false, "children": children]
}
private func frame(_ nodes: [[String: Any]], identities: [String]? = nil, inputBindings: Bool = true, points: [Int: [Double]]? = nil) -> NativeExecutor.Capture {
    var flat: [[String: Any]] = []
    func visit(_ children: [[String: Any]]) {
        for child in children { flat.append(child); visit(child["children"] as! [[String: Any]]) }
    }
    visit(nodes)
    return NativeExecutor.Capture(app: "dev.vilox.demo", nodes: flat, tree: nodes,
        targets: inputBindings ? Dictionary(uniqueKeysWithValues: flat.indices.map { ($0, "native-target-\($0)") }) : [:],
        nativeIdentities: identities ?? flat.map { $0["id"] as! String },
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
        let selective = NativeExecutor(frame([node("target"), node("unrelated-editor")]))
        selective.nativeTargetOverride["text"] = "changed unrelated to ID-only selection"
        let selectiveResult = await selective.run(request(selective))
        let selectiveFields = selective.capturedFields[0]!
        check(selectiveResult.effect == "applied" && selectiveResult.failure == nil && selective.inputs == 1 &&
              selective.admittedTargets == [0] && !selectiveFields.contains("text") &&
              !selectiveFields.contains("checked") && !selectiveFields.contains("placeholder") && !selectiveFields.contains("clickable"),
              "ID-only Act reads selector facts and admits only selected native target; unused value changes do not block")
        let clicked = NativeExecutor(frame([node("target")]))
        var clickQuery = request(clicked); clickQuery.target?.selector = .object(["id": .string("target"), "clickable": .bool(true)])
        let clickedResult = await clicked.run(clickQuery)
        check(clickedResult.effect == "applied" && clicked.capturedFields[0]!.contains("clickable"),
              "explicit clickability predicate requests native hit facts instead of treating missing facts as false")
        let semanticChanged = NativeExecutor(frame([node("target")]))
        semanticChanged.nativeTargetOverride["text"] = "different"
        var semanticInput = request(semanticChanged, timeout: 20)
        semanticInput.target?.selector = .object(["id": .string("target"), "text": .string("Caption")])
        let semanticResult = await semanticChanged.run(semanticInput)
        check(semanticResult.effect == "not_applied" && semanticResult.failure == "TIMEOUT" && semanticChanged.inputs == 0 &&
              semanticChanged.capturedFields[0]!.contains("text"),
              "consumed semantic fact changing between local selection and native target admission rejects input")
        var checkedNode = node("target"); checkedNode["checked"] = true; checkedNode["visible"] = false; checkedNode["clickable"] = false
        let checkedNoop = NativeExecutor(frame([checkedNode], inputBindings: false))
        var noopInput = request(checkedNoop, "setChecked"); noopInput.action.checked = true
        let checkedResult = await checkedNoop.run(noopInput)
        check(checkedResult.effect == "not_applied" && checkedResult.failure == nil && checkedNoop.admittedTargets.isEmpty &&
              checkedNoop.inputs == 0 && checkedNoop.capturedFields.allSatisfy { $0?.contains("checked") == true },
              "satisfied setChecked consumes checked fact without native hit-point read or dispatch")
        let unavailableAppearance = NativeExecutor(frame([node("target")]))
        var appearanceInput = request(unavailableAppearance)
        appearanceInput.verify = NativeActVerify(kind: "appears", selector: .object(["id": .string("appeared")]))
        unavailableAppearance.onInput = {
            var appeared = node("appeared"); appeared.removeValue(forKey: "visible"); appeared["unavailableFields"] = ["visible"]
            unavailableAppearance.frame = frame([node("target"), appeared])
        }
        let unavailableResult = await unavailableAppearance.run(appearanceInput)
        check(unavailableResult.effect == "applied" && unavailableResult.failure == "TARGET_FACT_UNAVAILABLE" && unavailableAppearance.inputs == 1,
              "appears cannot convert a matched target's unknown visibility into an ordinary false wait")
        let twoTargets = NativeExecutor(frame([node("target"), node("destination"), node("untouched")]))
        var twoTargetInput = request(twoTargets, "drag"); twoTargetInput.action.to = NativeActTarget(selector: .object(["id": .string("destination")]))
        let twoResult = await twoTargets.run(twoTargetInput)
        check(twoResult.effect == "applied" && twoTargets.admittedTargets == [0, 1],
              "selector-to-selector drag admits exactly its two bound endpoints")
        for mode in ["public-missing", "public-complete", "protected", "replace"] {
            var target = node("target"); target["editable"] = true; target["focused"] = true
            let typed = NativeExecutor(frame([target]))
            ViloxNativeEvents.textRequests = []
            ViloxNativeEvents.textReply = ["secure": mode == "protected", "empty": false]
            if mode == "public-complete" { ViloxNativeEvents.textReply["value"] = "full prefix 👨‍👩‍👧‍👦\n" }
            let params: [String: Any] = ["selector": ["nodeId": "target"], "text": "suffix", "replace": mode == "replace"]
            do {
                let steps = try typed.prepareType(params, typed.frame)
                check(mode != "public-missing" && steps.count == 2 && typed.inputs == 0, "type preflight retains owned native steps without input")
                check(steps.last!.after == nil && ViloxNativeEvents.textRequests.count == (mode == "replace" ? 0 : 1),
                      "text record completion does not impose an unrequested final value read")
            } catch let error as NativeActFailureError {
                check(mode == "public-missing" && error.code == "TARGET_FACT_UNAVAILABLE" && typed.inputs == 0, "missing public prefix cannot default to empty")
            }
        }

        for scenario in ["truncate-append", "normalize-replace", "clear-only-normalizes", "protected-empty", "explicit-none", "explicit-equals", "explicit-mismatch", "explicit-protected", "clear-before-text-fails", "text-callback-unconfirmed"] {
            var target = node("target"); target["editable"] = true; target["focused"] = true
            let secure = scenario == "protected-empty" || scenario == "explicit-protected"
            target["inputProtection"] = secure ? "protected" : "public"
            var value = scenario == "truncate-append" ? String(repeating: "汉", count: 2000) : "prefix"
            target["text"] = value
            let typed = NativeExecutor(frame([target]))
            let replacement = scenario != "truncate-append" && scenario != "protected-empty"
            let text = scenario == "truncate-append" ? "尾" : scenario == "clear-only-normalizes" ? "" : "mixed Case"
            let normalized = scenario == "truncate-append" ? value : secure ? "" : scenario == "clear-only-normalizes" ? "default" : "MIXED CASE"
            ViloxNativeEvents.textRequests = []
            ViloxNativeEvents.textRead = { expected in
                if let expected, value != expected { throw ViloxError.invalid("controlled App value differs from unrequested equality") }
                var state: [String: Any] = ["secure": secure, "empty": value.isEmpty]
                if !secure { state["value"] = value }
                return state
            }
            typed.onInput = {
                let record = typed.dispatchedRecords.last!
                if record.operation == "clearText" { value = scenario == "clear-before-text-fails" ? "unchanged" : text.isEmpty ? normalized : "" }
                if record.operation == "text" { value = normalized }
                if scenario == "text-callback-unconfirmed" && record.operation == "text" { typed.nativeSuccess = false }
                target["text"] = value; typed.frame = frame([target])
            }
            var input = request(typed, "type", timeout: 40)
            input.action.text = text; input.action.mode = replacement ? "replace" : "append"
            if scenario == "explicit-none" { input.verify = NativeActVerify(kind: "none") }
            if scenario == "explicit-equals" { input.verify = NativeActVerify(kind: "valueEquals", value: normalized) }
            if scenario == "explicit-mismatch" || scenario == "explicit-protected" { input.verify = NativeActVerify(kind: "valueEquals", value: text) }
            let result = await typed.run(input)
            let expectedFailure = scenario == "explicit-mismatch" ? "TIMEOUT" : scenario == "explicit-protected" ? "TARGET_FACT_UNAVAILABLE" : scenario == "clear-before-text-fails" ? "VERIFY_FAILED" : scenario == "text-callback-unconfirmed" ? "INJECTION_UNCONFIRMED" : nil
            check(result.effect == (scenario == "text-callback-unconfirmed" ? "unknown" : "applied") && result.failure == expectedFailure &&
                  typed.dispatchedRecords.map(\.operation) == (text.isEmpty || scenario == "clear-before-text-fails" ? ["clearText"] : [replacement ? "clearText" : "caretEnd", "text"]),
                  "App normalization belongs to explicit verification, not the input acknowledgement: \(scenario)")
            check(ViloxNativeEvents.textRequests.count == (text.isEmpty ? 0 : 1) &&
                  (text.isEmpty || ViloxNativeEvents.textRequests.first! == (replacement ? "" : nil)),
                  "only consumed original value or intermediate clear is read: \(scenario)")
            if !text.isEmpty && scenario != "clear-before-text-fails" { check(typed.dispatchedRecords.last!.text == text, "original authored text reaches the owned native record unchanged") }
            if scenario == "text-callback-unconfirmed" { check(typed.session.status().state == "restart_required", "unconfirmed text callback cannot reopen admission") }
            ViloxNativeEvents.textRead = nil
        }

        for action in ["tap", "longPress", "doubleTap", "type", "key", "swipe", "drag", "pinch", "setChecked", "scrollUntil"] {
            var target = node("target"); target["editable"] = true; target["inputProtection"] = "public"; target["checked"] = false
            if action == "type" { target["focused"] = true }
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
            check(result.effect == "applied" && result.failure == nil && executor.inputs == (action == "type" ? 2 : 1), "action uses its owned native records: \(action)")
        }
        for scenario in ["callback-failure", "dispatch-failure", "stop", "timeout"] {
            let executor = NativeExecutor(frame([node("target")]))
            var input = request(executor, "doubleTap")
            var effect = "applied", failure = "CANCELLED"
            switch scenario {
            case "callback-failure": executor.nativeSuccess = false; effect = "unknown"; failure = "INJECTION_UNCONFIRMED"
            case "dispatch-failure": executor.throwDispatch = true; effect = "unknown"; failure = "INJECTION_UNCONFIRMED"
            case "stop": executor.onInput = { _ = executor.session.stop() }
            default: input.timeoutMs = 100; executor.callbackDelay = 0.15; failure = "TIMEOUT"
            }
            let result = await executor.run(input)
            check(executor.operations == ["doubleTap"] && executor.inputs == 1 && result.effect == effect && result.failure == failure,
                  "double tap retains one record and truthful terminal effect: \(scenario)")
            if effect == "unknown" {
                check(executor.session.status().state == "restart_required", "uncertain double tap prevents subsequent input")
            }
        }
        for visible in [true, false] {
            for mode in ["replace", "append"] {
                var target = node("target"); target["editable"] = true; target["focused"] = true
                target["visible"] = visible; target["clickable"] = false; target["inputProtection"] = "public"
                let executor = NativeExecutor(frame([target], points: [:]))
                ViloxNativeEvents.textRequests = []; ViloxNativeEvents.textReply = ["value": "prefix", "secure": false, "empty": false]
                var input = request(executor, "type"); input.action.text = "你好 Vilox"; input.action.mode = mode
                let result = await executor.run(input)
                check(result.effect == "applied" && result.failure == nil && result.target?.point == nil && executor.inputs == 2 &&
                      executor.dispatchedRecords.map(\.operation) == [mode == "replace" ? "clearText" : "caretEnd", "text"] && executor.targetChecks.isEmpty,
                      "focused editor receives keyboard input without a pointer target even when covered: \(visible) \(mode)")
                check(ViloxNativeEvents.textRequests.count == 1 && ViloxNativeEvents.textRequests[0] == (mode == "replace" ? "" : nil) &&
                      executor.capturedFields.first!!.contains("focused"), "typing keeps original-value or intermediate-clear proof and native focus without final text equality")
            }
        }
        for scenario in ["unfocused-covered", "unknown-focus", "missing-binding", "identity-change", "selector-change", "lost-focus", "background"] {
            var target = node("target"); target["editable"] = true; target["focused"] = true
            target["clickable"] = false; target["inputProtection"] = "public"
            if scenario == "unfocused-covered" { target["focused"] = false }
            if scenario == "unknown-focus" { target.removeValue(forKey: "focused"); target["unavailableFields"] = ["focused"] }
            let executor = NativeExecutor(frame([target], inputBindings: scenario != "missing-binding", points: [:]))
            var input = request(executor, "type", timeout: 100); input.action.text = "secret"; input.action.mode = "replace"
            var expectedFailure = "TARGET_FACT_UNAVAILABLE"
            if ["unfocused-covered", "lost-focus"].contains(scenario) { expectedFailure = "TIMEOUT" }
            if scenario == "identity-change" { executor.liveIdentity = "replacement-native-editor" }
            if scenario == "selector-change" {
                input.target?.selector = .object(["label": .string("Caption")])
                executor.nativeTargetOverride["label"] = "changed"; expectedFailure = "TIMEOUT"
            }
            if scenario == "lost-focus" {
                executor.onFocusRead = { _ in target["focused"] = false; executor.frame = frame([target], points: [:]) }
            }
            if scenario == "background" { executor.onFocusRead = { _ in executor.foreground = false } }
            let result = await executor.run(input)
            check(result.effect == "not_applied" && result.failure == expectedFailure && executor.inputs == 0,
                  "keyboard admission cannot guess focus, binding, selector identity or foreground: \(scenario) got \(result.failure ?? "nil")")
        }
        var focusable = node("target"); focusable["editable"] = true; focusable["inputProtection"] = "public"
        let focusing = NativeExecutor(frame([focusable]))
        focusing.onInput = { if focusing.inputs == 1 { focusable["focused"] = true; focusing.frame = frame([focusable]) } }
        var focusInput = request(focusing, "type"); focusInput.action.text = "text"; focusInput.action.mode = "replace"
        let focusedResult = await focusing.run(focusInput)
        check(focusedResult.failure == nil && focusing.dispatchedRecords.map(\.operation) == ["tap", "clearText", "text"] && focusing.targetChecks == ["target"],
              "an unfocused editor still needs a guarded physical tap and proven focus before typing")
        var transferring = node("target"); transferring["editable"] = true; transferring["focused"] = true
        transferring["inputProtection"] = "public"
        let transferred = NativeExecutor(frame([transferring]))
        transferred.onInput = { transferring["focused"] = false; transferred.frame = frame([transferring]) }
        var transferInput = request(transferred, "type"); transferInput.action.text = "do not send"; transferInput.action.mode = "replace"
        let transferredResult = await transferred.run(transferInput)
        check(transferredResult.effect == "applied" && transferredResult.failure == "INJECTION_FAILED" && transferred.dispatchedRecords.map(\.operation) == ["clearText"],
              "focus transferred after clearing cannot send text to another editor or hide the already applied clear")
        for scenario in ["app-exits-after-tap", "other-app-after-tap", "geometry-after-tap", "background-before-tap", "geometry-before-tap", "geometry-between-records", "cancel-after-tap", "lost-tap-callback"] {
            var target = node("target"); target["editable"] = true; target["focused"] = true; target["inputProtection"] = "public"
            let executor = NativeExecutor(frame([target]))
            var input = request(executor, scenario == "geometry-between-records" ? "type" : "tap")
            if scenario == "geometry-between-records" { input.action.text = "next"; input.action.mode = "replace" }
            if scenario == "background-before-tap" { executor.foreground = false }
            if scenario == "geometry-before-tap" { executor.geometryStable = false }
            if scenario == "lost-tap-callback" { executor.nativeSuccess = false }
            executor.onInput = {
                if scenario == "app-exits-after-tap" || scenario == "other-app-after-tap" { executor.foreground = false }
                if scenario == "geometry-after-tap" || scenario == "geometry-between-records" { executor.geometryStable = false }
                if scenario == "cancel-after-tap" { _ = executor.session.stop() }
            }
            let result = await executor.run(input)
            let before = scenario == "background-before-tap" || scenario == "geometry-before-tap"
            let failure = scenario == "background-before-tap" ? "APP_NOT_FOREGROUND" : scenario == "geometry-before-tap" || scenario == "geometry-between-records" ? "TARGET_NOT_STABLE" : scenario == "cancel-after-tap" ? "CANCELLED" : scenario == "lost-tap-callback" ? "INJECTION_UNCONFIRMED" : nil
            check(result.effect == (before ? "not_applied" : scenario == "lost-tap-callback" ? "unknown" : "applied") && result.failure == failure && executor.inputs == (before ? 0 : 1),
                  "record completion has no unrequested foreground/geometry postcondition: \(scenario)")
            check(executor.foregroundReads == (scenario == "geometry-between-records" ? 2 : 1),
                  "only each actual dispatch admission reads foreground geometry: \(scenario)")
            if scenario == "geometry-between-records" { check(executor.dispatchedRecords.map(\.operation) == ["clearText"], "next text record stays undispatched after the geometry guard changes") }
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
        // The declared surface can extend behind the keyboard. Its native
        // hit point proves a reachable part, not the entire uncut AX rectangle.
        var keyboard = node("keyboard"); keyboard["class"] = "19"; keyboard["bounds"] = [0, 60, 100, 100]
        var keyboardArrival = node("arrived"); keyboardArrival["bounds"] = [20, 65, 80, 80]
        var keyboardSurface = node("target", children: [keyboardArrival])
        let keyboardScroll = NativeExecutor(frame([keyboardSurface, keyboard], points: [0: [50, 30]]))
        keyboardScroll.frame.keyboardVisible = true
        var keyboardInput = request(keyboardScroll, "scrollUntil"); keyboardInput.action.direction = "up"
        keyboardInput.action.maxSwipes = 1; keyboardInput.action.until = .object(["id": .string("arrived")])
        keyboardScroll.onInput = {
            keyboardArrival["bounds"] = [20, 20, 80, 35]; keyboardSurface["children"] = [keyboardArrival]
            keyboardScroll.frame = frame([keyboardSurface, keyboard], points: [0: [50, 30]])
            keyboardScroll.frame.keyboardVisible = true
        }
        let keyboardResult = await keyboardScroll.run(keyboardInput)
        check(keyboardResult.failure == nil && keyboardResult.effect == "applied" && keyboardScroll.inputs == 1 &&
              keyboardScroll.dispatchedRecords[0].from == [50, 50] && keyboardScroll.dispatchedRecords[0].to == [50, 20],
              "scrollUntil clips the same-frame keyboard before completion and before choosing gesture endpoints")
        let keyboardLogs = NativeExecutor.scrollFrameLogs.filter { $0["actionId"] as? String == keyboardInput.actionId }
        let coveredFrame = keyboardLogs.first { $0["phase"] as? String == "predicate" }!
        let reachedFrame = keyboardLogs.last { $0["phase"] as? String == "predicate" }!
        let terminalFrame = keyboardLogs.last!
        check(coveredFrame["nativeVisible"] as? Bool == true && coveredFrame["decision"] as? String == "continue" &&
              coveredFrame["ancestorClip"] as? [Int] == [20, 65, 80, 80] && coveredFrame["effectiveRect"] is NSNull &&
              coveredFrame["keyboardKnown"] as? Bool == true && coveredFrame["keyboardVisible"] as? Bool == true &&
              coveredFrame["keyboardRects"] as? [[Int]] == [[0, 60, 100, 100]],
              "predicate log contains the original same-frame keyboard coverage, not later UI state")
        check(reachedFrame["decision"] as? String == "satisfied" && reachedFrame["effectiveRect"] as? [Int] == [20, 20, 80, 35] &&
              reachedFrame["captureSeq"] as? String == "2" && reachedFrame["untilMatchCount"] as? Int == 1 &&
              reachedFrame["inputCount"] as? Int == 1 && reachedFrame["inputCountBasis"] as? String == "completed_native_records" &&
              keyboardScroll.reads == 2 && keyboardScroll.inputs == 1,
              "logger uses the consumed decision frame with no new capture or native record")
        check(terminalFrame["phase"] as? String == "terminal" && terminalFrame["captureSeq"] as? String == reachedFrame["captureSeq"] as? String &&
              terminalFrame["sequence"] as? String == keyboardInput.sequence && terminalFrame["sessionId"] as? String == keyboardInput.sessionId,
              "terminal log keeps original action/session/sequence and the exact predicate frame")
        let encodedFrameLog = String(decoding: try! JSONSerialization.data(withJSONObject: keyboardLogs), as: UTF8.self)
        check(!encodedFrameLog.contains("arrived") && !encodedFrameLog.contains("Caption") && !encodedFrameLog.contains("dev.vilox.demo") &&
              !encodedFrameLog.contains("target"), "scroll summary never logs selector, text, App or native identity")
        for scenario in ["ancestor-clip", "ambiguous-region", "unknown-bounds", "missing-keyboard", "keyboard-covered", "point-region"] {
            var arrived = node("arrived"); arrived["bounds"] = [20, 20, 80, 35]
            var region = node("target", children: [arrived])
            if scenario == "ancestor-clip" { region["bounds"] = [10, 50, 90, 90] }
            if scenario == "unknown-bounds" {
                arrived["unavailableFields"] = ["bounds"]; region["children"] = [arrived]
            }
            var nodes = [region]
            if scenario == "ambiguous-region" { var duplicate = node("target"); duplicate["nodeId"] = "other-region"; nodes.append(duplicate) }
            if scenario == "keyboard-covered" { var keyboard = node("keyboard"); keyboard["class"] = "19"; keyboard["bounds"] = [0, 0, 100, 100]; nodes.append(keyboard) }
            let denied = NativeExecutor(frame(nodes))
            denied.frame.keyboardVisible = scenario == "missing-keyboard" || scenario == "keyboard-covered"
            var input = request(denied, "scrollUntil", timeout: 20)
            input.action.direction = "up"; input.action.maxSwipes = 0; input.action.until = .object(["id": .string("arrived")])
            if scenario == "point-region" { input.target = NativeActTarget(point: [50, 50]) }
            let result = await denied.run(input)
            let failure = scenario == "ambiguous-region" ? "AMBIGUOUS" :
                scenario == "unknown-bounds" || scenario == "missing-keyboard" ? "TARGET_FACT_UNAVAILABLE" :
                scenario == "point-region" ? "TARGET_REQUIRED" : "SCROLL_EXHAUSTED"
            check(result.failure == failure && result.effect == "not_applied" && denied.inputs == 0,
                  "scroll termination cannot bypass exact scope and known visible region: \(scenario) got \(result.failure ?? "nil")")
            let summary = NativeExecutor.scrollFrameLogs.last { $0["actionId"] as? String == input.actionId }!
            check(summary["inputCount"] as? Int == 0 && summary["failure"] as? String == result.failure &&
                  summary["decision"] as? String != "satisfied", "logging preserves failed scope/visibility/keyboard verdict: \(scenario)")
        }
        var floatingKeyboard = node("keyboard"); floatingKeyboard["class"] = "19"; floatingKeyboard["bounds"] = [40, 30, 60, 100]
        let floating = NativeExecutor(frame([node("target"), floatingKeyboard], points: [0: [20, 50]]))
        floating.frame.keyboardVisible = true
        var floatingInput = request(floating, "swipe"); floatingInput.action.direction = "up"
        let floatingResult = await floating.run(floatingInput)
        check(floatingResult.failure == nil && floating.inputs == 1 && floating.dispatchedRecords[0].from == [25, 78] && floating.dispatchedRecords[0].to == [25, 42],
              "a split visible region keeps the rectangle containing the proven native hit point")
        let uncertainScroll = NativeExecutor(frame([node("target")]))
        uncertainScroll.nativeSuccess = false
        var uncertainInput = request(uncertainScroll, "scrollUntil")
        uncertainInput.action.direction = "up"; uncertainInput.action.maxSwipes = 2
        uncertainInput.action.until = .object(["id": .string("missing")])
        let uncertainResult = await uncertainScroll.run(uncertainInput)
        var queried: NativeActQueryResult?
        try uncertainScroll.session.queryAct(sessionId: uncertainScroll.session.id, actionId: uncertainInput.actionId, waitMs: 0) { queried = $0 }
        check(uncertainResult.effect == "unknown" && uncertainResult.failure == "INJECTION_UNCONFIRMED" &&
              uncertainScroll.inputs == 1 && uncertainScroll.session.status().state == "restart_required" &&
              queried?.result?.effect == "unknown", "an unclosed scroll input stops the search and remains queryable without a second swipe")
        let unknownLogs = NativeExecutor.scrollFrameLogs.filter { $0["actionId"] as? String == uncertainInput.actionId }
        let unknownTerminal = unknownLogs.last!
        check(unknownTerminal["effect"] as? String == "unknown" && unknownTerminal["decision"] as? String == "continue" &&
              unknownTerminal["inputCount"] as? Int == 0 && unknownTerminal["inputBatchCount"] as? Int == 1 &&
              unknownTerminal["captureSeq"] as? String == unknownLogs.last(where: { $0["phase"] as? String == "predicate" })?["captureSeq"] as? String,
              "unknown terminal preserves the last original decision and distinguishes an attempted batch from a completed SDK input")
        var explicitSurface = node("target"); explicitSurface["scrollable"] = false
        let outside = NativeExecutor(frame([explicitSurface, node("arrived")]))
        var scopedScroll = request(outside, "scrollUntil")
        scopedScroll.action.direction = "up"; scopedScroll.action.maxSwipes = 0
        scopedScroll.action.until = .object(["id": .string("arrived")])
        let outsideResult = await outside.run(scopedScroll)
        check(outsideResult.failure == "SCROLL_EXHAUSTED" && outsideResult.effect == "not_applied" && outside.inputs == 0,
              "explicit scroll container cannot complete from visible until outside its subtree")
        for scenario in ["false", "missing", "already-visible", "outside", "covered", "identity-change"] {
            var arrived = node("arrived"); arrived["visible"] = scenario == "already-visible"
            var surface = node("target", children: [arrived]); surface["scrollable"] = false
            if scenario == "missing" { surface.removeValue(forKey: "scrollable"); surface["unavailableFields"] = ["scrollable"] }
            if scenario == "already-visible" { surface["enabled"] = false; surface["visible"] = false }
            if scenario == "covered" { surface["clickable"] = false }
            let scroll = NativeExecutor(frame([surface], inputBindings: scenario != "already-visible", points: scenario == "covered" ? [:] : nil))
            var input = request(scroll, "scrollUntil", timeout: 40)
            input.action.direction = "up"; input.action.maxSwipes = 1; input.action.until = .object(["id": .string("arrived")])
            if scenario == "identity-change" { scroll.liveIdentity = "replacement-region" }
            scroll.onInput = {
                if scenario == "outside" {
                    var outside = node("arrived"); outside["nodeId"] = "outside-arrived"
                    scroll.frame = frame([surface, outside])
                }
                else { arrived["visible"] = true; surface["children"] = [arrived]; scroll.frame = frame([surface]) }
            }
            let result = await scroll.run(input)
            let denied = scenario == "covered" || scenario == "identity-change"
            let expectedFailure = denied ? "TIMEOUT" : scenario == "outside" ? "SCROLL_EXHAUSTED" : nil
            check(result.effect == (denied || scenario == "already-visible" ? "not_applied" : "applied") &&
                  result.failure == expectedFailure && scroll.inputs == (denied || scenario == "already-visible" ? 0 : 1),
                  "explicit gesture region does not require AX scrollable and retains no-op/scope/native admission: \(scenario) got \(result.effect) \(result.failure ?? "nil") inputs=\(scroll.inputs)")
            check(!scroll.capturedFields.first!!.contains("scrollable"), "explicit region does not request an unconsumed scrollability fact")
        }
        for scenario in ["transient-target", "until-during-target-wait"] {
            var surface = node("surface"); surface["scrollable"] = true; surface["class"] = "46"
            let continued = NativeExecutor(frame([surface]))
            var scrollInput = request(continued, "scrollUntil"); scrollInput.target = nil
            scrollInput.action.direction = "up"; scrollInput.action.maxSwipes = 2
            scrollInput.action.until = .object(["id": .string("arrived")])
            var invalidated = false
            continued.onInput = {
                if continued.inputs == 2 { surface["children"] = [node("arrived")]; continued.frame = frame([surface]) }
            }
            continued.onTargetRead = { _ in
                if continued.inputs == 1 && !invalidated {
                    invalidated = true
                    if scenario == "until-during-target-wait" { continued.frame = frame([node("arrived")]) }
                    return ["bounds": [11, 10, 90, 90]]
                }
                return [:]
            }
            let continuedResult = await continued.run(scrollInput)
            check(continuedResult.effect == "applied" && continuedResult.failure == nil && invalidated &&
                  continued.inputs == (scenario == "transient-target" ? 2 : 1),
                  "scrollUntil rechecks transient target state within original deadline, without replaying prior swipe: \(scenario)")
        }
        for scenario in ["already-visible", "unique", "ambiguous", "unknown", "offscreen", "surface-disappears"] {
            var surface = node("surface"); surface["scrollable"] = true; surface["class"] = "46"
            var arrived = node("arrived"); arrived["scrollable"] = false
            let scroll = NativeExecutor(frame([surface]))
            var input = request(scroll, "scrollUntil", timeout: 1000); input.target = nil
            input.action.direction = "up"; input.action.maxSwipes = 1; input.action.until = .object(["id": .string("arrived")])
            var expectedEffect = "applied", expectedFailure: String? = nil, expectedInputs = 1
            switch scenario {
            case "already-visible": scroll.frame = frame([arrived]); expectedEffect = "not_applied"; expectedInputs = 0
            case "ambiguous": var second = node("second"); second["scrollable"] = true; second["class"] = "46"; scroll.frame = frame([surface, second]); expectedEffect = "not_applied"; expectedFailure = "AMBIGUOUS"; expectedInputs = 0
            case "unknown": var unknown = node("unknown"); unknown.removeValue(forKey: "class"); scroll.frame = frame([surface, unknown]); expectedEffect = "not_applied"; expectedFailure = "TARGET_FACT_UNAVAILABLE"; expectedInputs = 0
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
            check(backgroundResult.failure == (changedAfterInput ? nil : "APP_NOT_FOREGROUND") && backgroundResult.effect == (changedAfterInput ? "applied" : "not_applied") && backgrounded.inputs == (changedAfterInput ? 1 : 0), "foreground admits dispatch; the acknowledged record may change the foreground App")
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
