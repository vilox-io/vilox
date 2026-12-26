import XCTest
import UIKit
import ImageIO
import os
import CryptoKit

// Native hit points stay local to an input's target activation anchor. A later
// read cannot move that anchor, even when the accessibility frame agrees.
private enum NativeHitPointGuard {
    enum Failure: Error { case invalid, changed }
    static func currentTheme() -> String {
        if UITraitCollection.current.userInterfaceStyle == .dark { return "dark" }
        return "light"
    }
    static func viewportFontScale() -> Double {
        Double(UIFont.preferredFont(forTextStyle: .body).pointSize) / 17.0
    }
    static func viewportLocale() -> String {
        Locale.current.identifier.isEmpty ? "default" : Locale.current.identifier
    }

    static func point(source: [Double]?, live: [Double]?, bounds: [Int], viewport: [String: Any]) throws -> CGPoint {
        guard let source, let live, source.count == 2, live.count == 2,
              source.allSatisfy({ $0.isFinite }), live.allSatisfy({ $0.isFinite }) else { throw Failure.invalid }
        guard source == live else { throw Failure.changed }
        guard bounds.count == 4, bounds[0] < bounds[2], bounds[1] < bounds[3],
              let size = viewport["physicalSize"] as? [Int], size.count == 2, size[0] > 0, size[1] > 0,
              let transform = viewport["transform"] as? [Double], transform.count == 6,
              transform.allSatisfy({ $0.isFinite }), transform[0] > 0, transform[3] > 0,
              transform[1] == 0, transform[2] == 0, transform[4] == 0, transform[5] == 0 else { throw Failure.invalid }
        let x = live[0] * transform[0], y = live[1] * transform[3]
        guard x.isFinite, y.isFinite, x >= 0, y >= 0, x < Double(size[0]), y < Double(size[1]),
              x >= Double(bounds[0]), x < Double(bounds[2]), y >= Double(bounds[1]), y < Double(bounds[3]) else { throw Failure.invalid }
        return CGPoint(x: live[0], y: live[1])
    }
}

// Input revalidates the one retained native target. Node IDs never select a
// new tree index.
private enum NativeTargetValidation {
    enum Failure: Error { case changed, rejected(String) }
    static func requiredFields(_ fields: [String]?) -> Set<String> {
        if let fields {
            return Set(fields).union(["id", "class", "package", "bounds", "inputProtection", "enabled", "clickable", "visible", "editable"])
        }
        return ["id", "text", "class", "bounds", "inputProtection", "enabled", "clickable", "visible", "checked",
                "focused", "label", "placeholder", "role", "selected", "editable"]
    }
    static func keyboardFields(_ fields: [String]?) -> Set<String> {
        let selection = fields.map(Set.init) ?? requiredFields(nil).subtracting(["clickable"])
        return selection.union(["id", "class", "package", "bounds", "inputProtection", "enabled", "visible", "editable", "focused"])
    }
    // A native scroll container carries the gesture, not a click target. Its
    // clickability is unknown in a structural read and never consumed here.
    static func scrollSurfaceFields(_ fields: Set<String>) -> Set<String> {
        return fields.union(["id", "class", "package", "bounds", "inputProtection", "enabled", "visible", "editable", "scrollable"])
    }
    static func validateTargetIdentity(node: [String: Any], against identity: NativeActTargetIdentity) throws {
        let required: Set<String> = ["id", "class", "enabled", "editable"]
        let unavailable = Set(node["unavailableFields"] as? [String] ?? [])
        guard unavailable.isDisjoint(with: required),
              let id = node["id"] as? String,
              let className = node["class"] as? String,
              let enabled = node["enabled"] as? Bool,
              let editable = node["editable"] as? Bool else {
            throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
        }
        guard id == identity.id, className == identity.`class`,
              enabled == identity.enabled, editable == identity.editable else {
            throw NativeActFailureError.code("NATIVE_ACT_TARGET_MISMATCH")
        }
    }
    static func point(source: [String: Any], live: [String: Any], sourceIdentity: String, liveIdentity: String,
                      sourcePoint: [Double]?, livePoint: [Double]?, viewport: [String: Any], fields: [String]?) throws -> CGPoint {
        guard !sourceIdentity.isEmpty, sourceIdentity == liveIdentity,
              live["enabled"] as? Bool == true,
              live["clickable"] as? Bool == true else { throw Failure.changed }
        // Batch captures materialize geometric layout visibility while the
        // targeted re-read pays the precise occlusion attribute; the two
        // channels intentionally disagree on a covered target, so visible is
        // not a stability fact here either. Reachability is already proven
        // independently and more precisely: clickable is the same live
        // snapshot's occlusion-gated hit-point read, and the activation
        // hit-test still routes the final point, surfacing a real obstruction
        // as TARGET_COVERED. Dropping visible from the equality compares
        // layout truth against layout truth through bounds instead of failing
        // a geometric batch value against an occlusion-precise re-read.
        let keys = requiredFields(fields).subtracting(["visible"])
        let unknown = Set(source["unavailableFields"] as? [String] ?? [])
            .union(live["unavailableFields"] as? [String] ?? [])
        guard unknown.isDisjoint(with: keys) else { throw Failure.changed }
        let before = source.filter { keys.contains($0.key) }, after = live.filter { keys.contains($0.key) }
        guard NSDictionary(dictionary: before).isEqual(to: after), let bounds = source["bounds"] as? [Int] else { throw Failure.changed }
        do { return try NativeHitPointGuard.point(source: sourcePoint, live: livePoint, bounds: bounds, viewport: viewport) }
        catch NativeHitPointGuard.Failure.changed { throw Failure.changed }
    }
}

/// Captures and SDK calls belong to one replaceable execution session.
final class NativeExecutor {
    private static let inputLog = Logger(subsystem: "dev.vilox.mobile.native", category: "input")
    private static func logScrollFrame(_ json: String) {
        inputLog.notice("event=scroll_until_frame data=\(json, privacy: .public)")
    }
    private static func logScrollProgress(_ json: String) {
        inputLog.notice("event=scroll_progress data=\(json, privacy: .public)")
    }
    private static func logActTiming(_ json: String) {
        inputLog.notice("event=act_phase_summary data=\(json, privacy: .public)")
    }
    private struct Capture {
        let sequence: String
        let sessionId: String
        let app: String
        let orientation: Int
        let viewport: [String: Any]
        let nodes: [[String: Any]]
        let tree: [[String: Any]]
        let treeComplete: Bool
        let targets: [Int: XCUIElement]
        let nativeIdentities: [String]
        let hitPoints: [Int: [Double]]
        let activationCandidates: [Int: [[Double]]]
        // Empty on structural observations. actionTarget returns a local copy
        // with current activation evidence; retained observations never change.
        let activationAnchors: Set<Int>
        let keyboardVisible: Bool?
        let pendingInputSurfaceRect: [Int]?
        let screenReadMs: Int?
        let screenEncodeMs: Int?
    }
    private struct Step {
        let record: Any
        var activationPoint: CGPoint? = nil
        var before: (() throws -> Void)? = nil
        var after: (kind: String, read: () throws -> Bool)? = nil
    }
    private let session: ExecutionSession
    private let deviceId: String
    private let systemApps: [String]
    private let springboardBundle = "com.apple.springboard"
    private var current: String {
        didSet { selectedApp = current }
    }
    // System-alert actions use SpringBoard only for their own capture/input.
    // The tested App remains the observation source once that alert is gone.
    fileprivate func selectApp(_ app: String) {
        if app != springboardBundle { current = app }
    }
    // Every synchronous XCTest call belongs to the active session task. Async
    // continuations re-enter their own task owner explicitly at the boundary.
    private func owned<T>(_ body: () throws -> T) rethrows -> T {
        try session.withActiveIssueOwner(body)
    }
    // The initial system-App default is not an explicit App selection. Keep only
    // this semantic identity across a same-process session replacement.
    private var selectedApp: String?
    private var sequence: UInt64 = 0
    private var captures: [Capture] = []

    init(session: ExecutionSession, config: [String: Any], restoringSelectedApp: String? = nil) throws {
        self.session = session
        deviceId = try required(config, "deviceId")
        systemApps = config["systemApps"] as? [String] ?? []
        guard !systemApps.isEmpty else { throw ViloxError.invalid("system native Apps required") }
        if let restoringSelectedApp {
            current = restoringSelectedApp
            selectedApp = restoringSelectedApp
        } else {
            current = systemApps.contains(springboardBundle) ? springboardBundle : systemApps[0]
            selectedApp = nil
        }
    }

    func capabilities() -> [String: Any] {
        // Constructing records probes the private primitives without submitting input.
        func canPrepare(_ operation: String) -> Bool {
            (try? ViloxNativeEvents.record(forOperation: operation, point: .zero, end: CGPoint(x: 1, y: 1),
                                          duration: 0.1, text: "", orientation: 1)) != nil
        }
        let touch = canPrepare("tap"), text = canPrepare("text"), swipe = canPrepare("swipe")
        let selection = canPrepare("clearText") && canPrepare("caretEnd")
        let pinch = (try? ViloxNativeEvents.pinchRecord(withStartPoints: [NSValue(cgPoint: CGPoint(x: 8, y: 10)), NSValue(cgPoint: CGPoint(x: 12, y: 10))],
            endPoints: [NSValue(cgPoint: CGPoint(x: 6, y: 10)), NSValue(cgPoint: CGPoint(x: 14, y: 10))], duration: 0.1, orientation: 1)) != nil
        let exposed = ["observe": true, "tap": touch, "longPress": canPrepare("longPress"), "doubleTap": canPrepare("doubleTap"), "type": touch && text && selection, "key": text,
                       "swipe": swipe, "gesture": swipe, "drag": canPrepare("drag"), "pinch": pinch,
                       "background": true, "launch": true, "activate": true, "terminate": true, "act": touch]
        var result: [String: Any] = [:]
        for (operation, available) in exposed {
            var capability: [String: Any] = ["operation": operation,
                "status": available ? "available" : "unsupported", "protocolVersion": "2.0.0",
                "certaintyMode": "native_rpc", "basis": available
                    ? "XCTest primitives available; calls complete through native SDK returns and callbacks"
                    : "Required XCTest input primitive unavailable"]
            if operation == "activate" { capability["basis"] = "AppManagement activation through XCTest preserves a running App and starts a stopped App; native SDK return and foreground state confirmation" }
            if operation == "key" && available { capability["supportedKeys"] = ["Enter", "Backspace"] }
            if operation == "act" && available {
                capability["basis"] = "Local portable selectors (no regex or capture-local nodeId), retained native AX identity/facts/geometry and current SDK hittability/hit point rechecked before the owned record; independent daemon routing rejects proven other targets but unavailable ownership remains unknown. Native completion is input delivery, not business success or proof against arbitrary private touch interception. Type replace/append (no keys mode), Enter/Backspace with optional editable selector target; directional swipe/scrollUntil require a selector."
                capability["actSupport"] = [
                    "actions": ["tap", "longPress", "doubleTap", "type", "key", "swipe", "drag", "pinch"].filter { exposed[$0] == true } + (touch ? ["setChecked"] : []) + (swipe ? ["scrollUntil"] : []),
                    "selectorFields": ["id", "text", "class", "typeName", "package", "role", "label", "placeholder", "hint", "enabled", "visible", "clickable", "checked", "focused", "scrollable", "selected", "editable"],
                    "selectorOperators": ["identity", "and", "or", "nth", "descendant", "filter"],
                    "textMatches": ["exact", "contains"], "regexDialect": "none", "regexFlags": [],
                    "typeModes": exposed["type"] == true ? ["replace", "append"] : [],
                    "keys": text ? ["Enter", "Backspace"] : [],
                    "verifyKinds": ["none", "valueEquals", "gone", "appears"],
                    "captureKinds": ["none", "afterScreenshot", "afterTreeDiff"]]
            }
            result[operation] = capability
        }
        return result
    }

    // While a focused editor is bringing up a docked keyboard, AX can place
    // the assistant and keyboard directly below the screen. Measure them before
    // the public tree clips their bounds. This reservation is for scrolling only.
    private static func dockedInputTransitionRect(rawNodes: [[String: Any]], keyboardVisible: Bool,
                                                  logicalWidth: Double, logicalHeight: Double,
                                                  scaleY: Double, width: Int, height: Int) -> [Int]? {
        guard !keyboardVisible, rawNodes.contains(where: {
            $0["editable"] as? Bool == true && $0["focused"] as? Bool == true
        }) else { return nil }

        func fullWidthBottom(_ node: [String: Any], startingAt top: Double) -> Double? {
            guard let bounds = node["bounds"] as? [Double], bounds.count == 4,
                  bounds[0] == 0, bounds[2] == logicalWidth,
                  bounds[1] == top, bounds[3] > top else { return nil }
            return bounds[3]
        }

        let keyboardClass = String(XCUIElement.ElementType.keyboard.rawValue)
        guard let assistant = rawNodes.first(where: { $0["id"] as? String == "SystemInputAssistantView" }),
              let seam = fullWidthBottom(assistant, startingAt: logicalHeight),
              let keyboard = rawNodes.first(where: { $0["class"] as? String == keyboardClass }),
              let bottom = fullWidthBottom(keyboard, startingAt: seam) else { return nil }
        let surfaceHeight = bottom - logicalHeight
        guard surfaceHeight > 0, surfaceHeight < logicalHeight else { return nil }
        let top = Int(floor((logicalHeight - surfaceHeight) * scaleY))
        return [0, top, width, height]
    }

    private func capture(_ app: String, projection: String, fields: Set<String>? = nil,
                         observationFields: Set<String> = [],
                         readMethod: NativeReadMethod? = nil,
                         measureInputTransition: Bool = false,
                         bindingPlan: (([[String: Any]], [[String: Any]]) throws -> IndexSet)? = nil,
                         visibilityPlan: (([[String: Any]], [[String: Any]]) throws -> [String: Any])? = nil) throws -> (Capture, Data) {
        try checkReadable()
        let sessionId = session.id
        let value: [AnyHashable: Any]
        var callbackFailure: Error?
        do {
            value = try owned {
                if let fields, let bindingPlan {
                    return try ViloxNativeEvents.actionSample(for: XCUIApplication(bundleIdentifier: app), fields: fields, bindingIndices: { input, error in
                        do {
                            try self.checkReadable()
                            guard let nodes = input["nodes"] as? [[String: Any]],
                                  let geometry = input["geometry"] as? [String: Any],
                                  let logicalWidth = geometry["width"] as? Double, let logicalHeight = geometry["height"] as? Double,
                                  let width = input["width"] as? Int, let height = input["height"] as? Int,
                                  logicalWidth > 0, logicalHeight > 0, width > 0, height > 0 else {
                                throw NativeObservationFailure.captureShapeInvalid
                            }
                            let projected = try NativeCaptureTree.project(nodes, sequence: "bindings", app: app,
                                width: width, height: height, scaleX: Double(width) / logicalWidth, scaleY: Double(height) / logicalHeight)
                            return try bindingPlan(projected.tree, projected.nodes)
                        } catch let failure {
                            callbackFailure = failure
                            error?.pointee = failure as NSError
                            return nil
                        }
                    }, visibilityPlan: { input, error in
                        do {
                            try self.checkReadable()
                            guard let visibilityPlan else { return ["scope": "app", "reason": "visibility_plan_absent"] }
                            guard let nodes = input["nodes"] as? [[String: Any]],
                                  let geometry = input["geometry"] as? [String: Any],
                                  let logicalWidth = geometry["width"] as? Double, let logicalHeight = geometry["height"] as? Double,
                                  let width = input["width"] as? Int, let height = input["height"] as? Int,
                                  logicalWidth > 0, logicalHeight > 0, width > 0, height > 0 else {
                                throw NativeObservationFailure.captureShapeInvalid
                            }
                            let projected = try NativeCaptureTree.project(nodes, sequence: "visibility-plan", app: app,
                                width: width, height: height, scaleX: Double(width) / logicalWidth, scaleY: Double(height) / logicalHeight)
                            return try visibilityPlan(projected.tree, projected.nodes)
                        } catch let failure {
                            callbackFailure = failure
                            error?.pointee = failure as NSError
                            return nil
                        }
                    }, current: { error in
                        do { try self.checkReadable(); return true }
                        catch let failure { callbackFailure = failure; error?.pointee = failure as NSError; return false }
                    })
                } else if let fields {
                    return try ViloxNativeEvents.actionSample(for: XCUIApplication(bundleIdentifier: app), fields: fields)
                } else {
                    return try ViloxNativeEvents.capture(for: XCUIApplication(bundleIdentifier: app), projection: projection, fields: observationFields)
                }
            }
        }
        catch {
            if let callbackFailure { throw callbackFailure }
            if let readMethod { NativeReadDiagnostic.record(error, method: readMethod, stage: .nativeCall) }
            let failure = error as NSError
            if failure.domain == ViloxNativeErrorDomain && failure.code == ViloxNativeErrorCode.captureChanged.rawValue {
                throw NativeObservationFailure.captureChanged
            }
            throw NativeObservationFailure.captureFailed
        }
        guard let geometry = value["geometry"] as? [String: Any],
              let foreground = geometry["foreground"] as? Bool,
              let orientation = geometry["orientation"] as? Int,
              let logicalWidth = geometry["width"] as? Double,
              let logicalHeight = geometry["height"] as? Double,
              let width = value["width"] as? Int, let height = value["height"] as? Int,
              let png = value["png"] as? Data,
              let rawNodes = value["nodes"] as? [[String: Any]],
              let targets = value["targets"] as? [Int: XCUIElement],
              targets.keys.allSatisfy({ rawNodes.indices.contains($0) }),
              let nativeIdentities = value["nativeIdentities"] as? [String], nativeIdentities.count == rawNodes.count,
              let hitPoints = value["hitPoints"] as? [Int: [Double]],
              hitPoints.keys.allSatisfy({ rawNodes.indices.contains($0) }),
              let activationCandidates = value["activationCandidates"] as? [Int: [[Double]]],
              activationCandidates.allSatisfy({ rawNodes.indices.contains($0.key) && $0.value.allSatisfy { $0.count == 2 && $0.allSatisfy(\.isFinite) } }),
              rawNodes.count <= 10000,
              let keyboardVisible = value["keyboardVisible"] as? Bool,
              sequence < UInt64.max else { throw NativeObservationFailure.captureShapeInvalid }
        guard (foreground && (projection == "combined" || projection == "tree")) || rawNodes.isEmpty else { throw NativeObservationFailure.captureShapeInvalid }
        guard logicalWidth > 0, logicalHeight > 0, width > 0, height > 0, png.count <= 32 * 1024 * 1024,
              width <= 40_000_000 / height else {
            throw NativeObservationFailure.geometryInvalid
        }
        try checkReadable()
        let scaleX = Double(width) / logicalWidth
        let scaleY = Double(height) / logicalHeight
        guard abs(scaleX - scaleY) < 0.01 else { throw NativeObservationFailure.geometryInvalid }
        let pendingInputSurfaceRect = measureInputTransition && foreground
            ? Self.dockedInputTransitionRect(rawNodes: rawNodes, keyboardVisible: keyboardVisible,
                                             logicalWidth: logicalWidth, logicalHeight: logicalHeight,
                                             scaleY: scaleY, width: width, height: height)
            : nil
        sequence += 1
        let seq = String(sequence)
        let projected = try NativeCaptureTree.project(rawNodes, sequence: seq, app: app,
                                                      width: width, height: height, scaleX: scaleX, scaleY: scaleY)
        let nodes = projected.nodes, tree = projected.tree
        let viewport: [String: Any] = ["physicalSize": [width, height],
                                      "logicalSize": [Int(logicalWidth), Int(logicalHeight)],
                                      "orientation": width > height ? "landscape" : "portrait",
                                      "transform": [scaleX, 0, 0, scaleY, 0, 0],
                                      "fontScale": NativeHitPointGuard.viewportFontScale(),
                                      "locale": NativeHitPointGuard.viewportLocale(),
                                      "theme": NativeHitPointGuard.currentTheme()]
        for (index, point) in hitPoints {
            guard let bounds = nodes[index]["bounds"] as? [Int],
                  (try? NativeHitPointGuard.point(source: point, live: point, bounds: bounds, viewport: viewport)) != nil else {
                throw NativeObservationFailure.nodeInvalid
            }
        }
        return (Capture(sequence: seq, sessionId: sessionId,
                        app: foreground ? app : "unknown",
                        orientation: orientation, viewport: viewport, nodes: nodes, tree: tree, treeComplete: foreground && projection != "pixels", targets: targets,
                        nativeIdentities: nativeIdentities, hitPoints: hitPoints, activationCandidates: activationCandidates, activationAnchors: [],
                        keyboardVisible: foreground && projection != "pixels" ? keyboardVisible : nil,
                        pendingInputSurfaceRect: pendingInputSurfaceRect,
                        screenReadMs: value["screenReadMs"] as? Int, screenEncodeMs: value["screenEncodeMs"] as? Int), png)
    }

    // Manual device control follows the real foreground surface; case reads
    // omit this scope and remain pinned to current. The probe is deliberately
    // closed-world: system surfaces declared by preparation plus the selected
    // App. It never guesses arbitrary third-party bundles.
    private func foregroundProbeApps() -> [String] {
        var apps = current == springboardBundle ? [] : [current]
        for app in systemApps where !apps.contains(app) {
            apps.append(app)
        }
        return apps
    }

    private func actualForegroundApp() throws -> String? {
        try owned {
            // A system alert owns input even when XCTest still reports the app as foreground.
            if ViloxNativeEvents.springboardAlertPresent() { return springboardBundle }
            for bundle in foregroundProbeApps() {
                let foreground = try ViloxNativeEvents.foreground(for: XCUIApplication(bundleIdentifier: bundle))
                try checkReadable()
                if foreground.boolValue { return bundle }
            }
            return nil
        }
    }

    private func observedApp(followForeground: Bool) throws -> String {
        // A system alert is a SpringBoard-owned surface. The tested App can
        // keep reporting foreground while its own tree does not contain the
        // alert, so select the actual system source for this observation.
        if followForeground { return try actualForegroundApp() ?? current }
        return owned { ViloxNativeEvents.springboardAlertPresent() } ? springboardBundle : current
    }

    // This read proves only App context. It neither creates a UI observation
    // nor supplies capture-local targets that could authorize native input.
    func appContext(followForeground: Bool = false) throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        try checkReadable()
        let app: String
        if followForeground {
            app = try actualForegroundApp() ?? "unknown"
        } else {
            let foreground = try owned {
                try ViloxNativeEvents.foreground(for: XCUIApplication(bundleIdentifier: current))
            }
            try checkReadable()
            app = foreground.boolValue ? current : "unknown"
        }
        return ["deviceId": deviceId, "sessionId": session.id,
                "appContext": app]
    }

    private func checkReadable() throws {
        do { try session.checkReadable() }
        catch { throw NativeObservationFailure.sessionStopping }
        if session.activeHasIssue() { throw NativeObservationFailure.captureFailed }
    }

    func close() -> String? {
        dispatchPrecondition(condition: .onQueue(.main))
        precondition(session.status().state == "stopped")
        captures.removeAll()
        return selectedApp
    }

    func candidate(fields: [String], selectors: [[String: Any]], followForeground: Bool = false, current readCurrent: @escaping () throws -> Void) throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        let checkCurrent = { try self.checkReadable(); try readCurrent() }
        try checkCurrent()
        let sessionId = session.id
        let app = try observedApp(followForeground: followForeground)
        let includeVisibility = fields.contains("visible") || fields.contains("keyboardVisible")
        var dependencies = Set<String>()
        let plans = selectors.map(NativeSelector.readPlan)
        for plan in plans { dependencies.formUnion(plan.nativeFields) }
        // The targeted plan resolves potential matches before reading their
        // visibility, including selectors with an explicit visibility filter.
        let targeted = !selectors.isEmpty && includeVisibility &&
            !plans.contains(where: { $0.requiresHostEvaluation }) &&
            Set(fields).isDisjoint(with: ["text", "keyboardVisible", "clickable"]) &&
            !dependencies.contains("clickable")
        var callbackFailure: Error?
        let value: [AnyHashable: Any]
        do {
            if targeted {
                value = try ViloxNativeEvents.candidate(for: XCUIApplication(bundleIdentifier: app), fields: Set(fields), matchingIndices: { input, error in
                    do {
                        try checkCurrent()
                        guard let nodes = input["nodes"] as? [[String: Any]],
                              let geometry = input["geometry"] as? [String: Any],
                              let logicalWidth = geometry["width"] as? Double, let logicalHeight = geometry["height"] as? Double,
                              let width = input["width"] as? Int, let height = input["height"] as? Int,
                              logicalWidth > 0, logicalHeight > 0, width > 0, height > 0 else {
                            throw NativeObservationFailure.captureShapeInvalid
                        }
                        let projected = try NativeCaptureTree.project(nodes, sequence: "plan", app: app,
                            width: width, height: height, scaleX: Double(width) / logicalWidth, scaleY: Double(height) / logicalHeight)
                        let indices = Dictionary(uniqueKeysWithValues: projected.nodes.enumerated().map { ($0.element["nodeId"] as! String, $0.offset) })
                        return try selectors.map { selector in
                            let evaluator = try NativeSelector(tree: projected.tree, current: checkCurrent)
                            var result = IndexSet()
                            var certain = IndexSet()
                            for match in try evaluator.potentialMatches(selector) {
                                guard let id = match.node["nodeId"] as? String, let index = indices[id] else {
                                    throw NativeObservationFailure.nodeInvalid
                                }
                                result.insert(index)
                                if match.certain { certain.insert(index) }
                            }
                            return ["matches": result, "certain": certain]
                        }
                    } catch let failure {
                        callbackFailure = failure
                        error?.pointee = failure as NSError
                        return nil
                    }
                }, current: { error in
                    do { try checkCurrent(); return true }
                    catch let failure {
                        callbackFailure = failure
                        error?.pointee = failure as NSError
                        return false
                    }
                })
            } else {
                value = try ViloxNativeEvents.candidate(for: XCUIApplication(bundleIdentifier: app), fields: Set(fields))
            }
        }
        catch {
            if let callbackFailure {
                NativeReadDiagnostic.record(callbackFailure, method: .candidate, stage: .nativeCall)
                throw callbackFailure
            }
            NativeReadDiagnostic.record(error, method: .candidate, stage: .nativeCall)
            let failure = error as NSError
            if failure.domain == ViloxNativeErrorDomain && failure.code == ViloxNativeErrorCode.captureChanged.rawValue {
                throw NativeObservationFailure.captureChanged
            }
            throw NativeObservationFailure.captureFailed
        }
        guard let geometry = value["geometry"] as? [String: Any],
              let foreground = geometry["foreground"] as? Bool,
              let logicalWidth = geometry["width"] as? Double, let logicalHeight = geometry["height"] as? Double,
              let width = value["width"] as? Int, let height = value["height"] as? Int,
              let nodes = value["nodes"] as? [[String: Any]],
              logicalWidth > 0, logicalHeight > 0, width > 0, height > 0, width <= 40_000_000 / height,
              sequence < UInt64.max else { throw NativeObservationFailure.captureShapeInvalid }
        let scaleX = Double(width) / logicalWidth, scaleY = Double(height) / logicalHeight
        guard abs(scaleX - scaleY) < 0.01 else { throw NativeObservationFailure.geometryInvalid }
        sequence += 1
        let projected = try NativeCaptureTree.project(nodes, sequence: String(sequence), app: app,
            width: width, height: height, scaleX: scaleX, scaleY: scaleY)
        try checkCurrent()
        var result: [String: Any] = ["sessionId": sessionId,
            "captureSeq": String(sequence),
            "appContext": foreground ? app : "unknown", "treeStructure": "hierarchical", "treeComplete": foreground,
            "tree": projected.tree, "viewport": ["physicalSize": [width, height],
                "logicalSize": [Int(logicalWidth), Int(logicalHeight)],
                "orientation": width > height ? "landscape" : "portrait", "transform": [scaleX, 0, 0, scaleY, 0, 0],
                "fontScale": NativeHitPointGuard.viewportFontScale(),
                "locale": NativeHitPointGuard.viewportLocale(),
                "theme": NativeHitPointGuard.currentTheme()]]
        if includeVisibility {
            // A targeted visibility read does not inventory unrelated keyboards.
            // Full V still supplies its additional known inventory as before.
            if let keyboard = value["keyboardVisible"] as? Bool {
                if foreground { result["keyboardVisible"] = keyboard }
            } else if !targeted || fields.contains("keyboardVisible") {
                throw NativeObservationFailure.captureShapeInvalid
            }
        } else if value["keyboardVisible"] != nil { throw NativeObservationFailure.captureShapeInvalid }
        return result
    }

    func observe(projection: String, fields: Set<String> = [], followForeground: Bool = false) throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        try checkReadable()
        let observed = try observedApp(followForeground: followForeground)
        let (frame, png) = try capture(observed, projection: projection, observationFields: fields, readMethod: .observe)
        captures.append(frame)
        if captures.count > 8 { captures.removeFirst() }
        var observation: [String: Any] = ["projection": projection,
            "appContext": frame.app, "viewport": frame.viewport,
            "captureSeq": frame.sequence, "sessionId": frame.sessionId]
        if projection != "pixels" {
            observation["treeStructure"] = "hierarchical"
            observation["treeComplete"] = frame.treeComplete
            observation["tree"] = frame.tree
            if let keyboardVisible = frame.keyboardVisible { observation["keyboardVisible"] = keyboardVisible }
        }
        if projection != "tree" {
            observation["screenshot"] = png.base64EncodedString()
            observation["screenReadMs"] = frame.screenReadMs
            observation["screenEncodeMs"] = frame.screenEncodeMs
        }
        return observation
    }

    private func logicalPoint(_ values: [Double], _ frame: Capture) throws -> CGPoint {
        guard values.count == 2, let size = frame.viewport["physicalSize"] as? [Int],
              let transform = frame.viewport["transform"] as? [Double],
              values.allSatisfy({ $0.isFinite }), values[0] >= 0, values[1] >= 0,
              values[0] < Double(size[0]), values[1] < Double(size[1]) else {
            throw ViloxError.invalid("coordinates outside capture")
        }
        return CGPoint(x: values[0] / transform[0], y: values[1] / transform[3])
    }

    private func checkForegroundGeometry(_ geometry: [AnyHashable: Any], frame: Capture) throws {
        guard geometry["foreground"] as? Bool == true else { throw NativeActFailureError.code("APP_NOT_FOREGROUND") }
        guard let logical = frame.viewport["logicalSize"] as? [Int],
              geometry["orientation"] as? Int == frame.orientation,
              geometry["width"] as? Double == Double(logical[0]),
              geometry["height"] as? Double == Double(logical[1]) else { throw NativeActFailureError.code("TARGET_NOT_STABLE") }
    }

    private func validateForeground(_ frame: Capture) throws {
        let geometry: [AnyHashable: Any]
        do { geometry = try owned { try ViloxNativeEvents.geometry(for: XCUIApplication(bundleIdentifier: frame.app)) } }
        catch { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
        try checkForegroundGeometry(geometry, frame: frame)
    }

    private func readTargetState(_ target: XCUIElement, app: String, fields: Set<String>) throws -> [AnyHashable: Any] {
        do {
            return try owned {
                try ViloxNativeEvents.targetState(for: target, application: XCUIApplication(bundleIdentifier: app), fields: fields)
            }
        } catch {
            let failure = error as NSError
            if failure.domain == ViloxNativeErrorDomain && failure.code == ViloxNativeErrorCode.captureChanged.rawValue {
                throw NativeTargetValidation.Failure.changed
            }
            throw error
        }
    }

    private func isNativeScrollSurface(_ source: Capture, index: Int) -> Bool {
        let node = source.nodes[index]
        return node["scrollable"] as? Bool == true &&
            [XCUIElement.ElementType.scrollView, .table, .collectionView]
                .map({ String($0.rawValue) }).contains(node["class"] as? String ?? "")
    }

    // Visibility/clickability describe AX activation, not whether a scroll
    // region's visible descendants can receive a drag. Preserve those facts,
    // but prove this retained region and all selector-consumed facts separately.
    private func scrollSurfaceFields(_ source: Capture, index: Int, fields: [String]) throws -> Set<String> {
        guard source.sessionId == session.id, isNativeScrollSurface(source, index: index),
              source.targets[index] != nil,
              let size = source.viewport["physicalSize"] as? [Int], size.count == 2,
              let transform = source.viewport["transform"] as? [Double], transform.count == 6 else {
            throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
        }
        return NativeTargetValidation.scrollSurfaceFields(Set(fields))
    }

    // This compares only the fresh native facts supplied by the current
    // synchronous admission. It neither fetches nor retains another snapshot.
    private func checkedScrollSurfaceFrame(_ value: [AnyHashable: Any], source: Capture, index: Int,
                                           required: Set<String>) throws -> CGRect {
        guard let raw = value["node"] as? [String: Any],
              value["nativeIdentity"] as? String == source.nativeIdentities[index] else {
            throw NativeTargetValidation.Failure.changed
        }
        guard let nativeFrame = value["nativeFrame"] as? [Double], nativeFrame.count == 4,
              nativeFrame.allSatisfy(\.isFinite), nativeFrame[2] >= 0, nativeFrame[3] >= 0 else {
            throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
        }
        // scrollSurfaceFields validated these dimensions for this admission.
        let size = source.viewport["physicalSize"] as! [Int]
        let transform = source.viewport["transform"] as! [Double]
        var live = try NativeCaptureTree.project([raw], sequence: source.sequence, app: source.app,
            width: size[0], height: size[1], scaleX: transform[0], scaleY: transform[3]).nodes[0]
        let before = source.nodes[index]
        // Batch captures materialize geometric layout visibility while this
        // targeted re-read pays the precise occlusion attribute; the two
        // channels intentionally disagree on a covered target, so visible is
        // not a stability fact. A native scroll container can even be
        // non-visible as an AX element while its cells remain draggable, and
        // gesture reach is proven separately by the daemon hit-test below.
        // Keep the capture's own visible value so this frame stays internally
        // consistent; a real layout departure still fails on bounds.
        let selection = required.subtracting(["visible"])
        live["visible"] = before["visible"]
        let unknown = Set(before["unavailableFields"] as? [String] ?? []).union(live["unavailableFields"] as? [String] ?? [])
        guard unknown.isDisjoint(with: selection) else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
        guard NSDictionary(dictionary: before.filter { selection.contains($0.key) }).isEqual(to: live.filter { selection.contains($0.key) }) else {
            throw NativeTargetValidation.Failure.changed
        }
        guard live["enabled"] as? Bool == true else { throw NativeActFailureError.code("TARGET_NOT_ENABLED") }
        // Keep the same native snapshot's origin/size. Reconstructing a size
        // from serialized min/max bounds can change its floating-point value.
        return CGRect(x: nativeFrame[0], y: nativeFrame[1], width: nativeFrame[2], height: nativeFrame[3])
    }

    private func scrollSurfaceFrame(_ source: Capture, index: Int, fields: [String]) throws -> CGRect {
        let required = try scrollSurfaceFields(source, index: index, fields: fields)
        let value = try readTargetState(source.targets[index]!, app: source.app, fields: required)
        return try checkedScrollSurfaceFrame(value, source: source, index: index, required: required)
    }

    private func validateScrollStart(_ source: Capture, index: Int, fields: [String], point: [Double], requestId: String) throws {
        let previousTrace = Thread.current.threadDictionary["ViloxExecutionTrace"]
        Thread.current.threadDictionary["ViloxExecutionTrace"] = requestId
        defer {
            if let previousTrace { Thread.current.threadDictionary["ViloxExecutionTrace"] = previousTrace }
            else { Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace") }
        }
        let required = try scrollSurfaceFields(source, index: index, fields: fields)
        try validateForeground(source)
        let start = try logicalPoint(point, source)
        var admittedGeometry: [AnyHashable: Any]?
        let scrollOwned: Bool
        var callbackFailure: Error?
        do {
            scrollOwned = try owned {
                try ViloxNativeEvents.scrollHitTest(for: source.targets[index]!,
                    application: XCUIApplication(bundleIdentifier: source.app), point: start,
                    expectedIdentity: source.nativeIdentities[index], fields: required, validateState: { value, error in
                        do {
                            _ = try self.checkedScrollSurfaceFrame(value, source: source, index: index, required: required)
                            // scrollHitTest proves its initial and post-hit geometry
                            // dictionaries equal before admitting this region. Reuse
                            // that same synchronous result for the capture-frame
                            // comparison; the independent beforeDispatch query below
                            // remains unchanged.
                            admittedGeometry = value["geometry"] as? [AnyHashable: Any]
                            return true
                        } catch let failure {
                            callbackFailure = failure
                            error?.pointee = failure as NSError
                            return false
                        }
                    }).boolValue
            }
        } catch {
            if let callbackFailure { throw callbackFailure }
            let failure = error as NSError
            if failure.domain == ViloxNativeErrorDomain && failure.code == ViloxNativeErrorCode.captureChanged.rawValue {
                throw NativeTargetValidation.Failure.changed
            }
            throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
        }
        guard scrollOwned else { throw NativeActFailureError.code("TARGET_COVERED") }
        guard let admittedGeometry else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
        try checkForegroundGeometry(admittedGeometry, frame: source)
    }

    private func selectedPoint(_ params: [String: Any], _ selection: Capture, requestId: String, targetGuard: [String: Any]?, activation: Bool = false) throws -> CGPoint {
        if let x = params["x"] as? Double, let y = params["y"] as? Double {
            return try logicalPoint([x, y], selection)
        }
        guard let targetGuard, let kind = targetGuard["kind"] as? String else { throw ViloxError.invalid("target guard required") }
        let targetFields: [String]?
        switch kind {
        case "snapshot": targetFields = nil
        case "selector":
            guard let fields = targetGuard["fields"] as? [String] else { throw ViloxError.invalid("selector fields required") }
            targetFields = fields
        default: throw ViloxError.invalid("target guard kind required")
        }
        guard let selector = params["selector"] as? [String: String], selector.count == 1,
              selector["nodeId"]?.isEmpty == false else {
            throw ViloxError.invalid("selector required")
        }
        let matches = selection.nodes.filter { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }
        guard matches.count == 1, matches[0]["enabled"] as? Bool == true,
              matches[0]["visible"] as? Bool == true else { throw ViloxError.invalid("selector must match one hittable element") }
        guard let nodeID = matches[0]["nodeId"] as? String,
              let index = selection.nodes.firstIndex(where: { $0["nodeId"] as? String == nodeID }),
              let target = selection.targets[index] else {
            throw ViloxError.invalid("captured accessibility identity has no unique native binding")
        }
        // Selection belongs to the original observation. Activation belongs to
        // this input: validate all consumed original facts and the exact AX
        // binding before establishing a point, then independently re-read it.
        // Modern Act may already have established this same local anchor.
        let source: Capture
        if selection.activationAnchors.contains(index) { source = selection }
        else { source = try actionTarget(selection, index: index, requestId: requestId, fields: targetFields) }
        let node = source.nodes[index]
        guard node["clickable"] as? Bool == true else { throw ViloxError.invalid("selector must match one hittable element") }
        let value = try readTargetState(target, app: source.app, fields: NativeTargetValidation.requiredFields(targetFields))
        guard let raw = value["node"] as? [String: Any],
              let identity = value["nativeIdentity"] as? String,
              let size = source.viewport["physicalSize"] as? [Int], size.count == 2,
              let transform = source.viewport["transform"] as? [Double], transform.count == 6 else {
            throw ViloxError.invalid("captured native target state unavailable")
        }
        let live = try NativeCaptureTree.project([raw], sequence: source.sequence, app: source.app,
                                                width: size[0], height: size[1], scaleX: transform[0], scaleY: transform[3]).nodes[0]
        let geometry = try owned {
            try ViloxNativeEvents.geometry(for: XCUIApplication(bundleIdentifier: source.app))
        }
        guard let logical = source.viewport["logicalSize"] as? [Int], logical.count == 2,
              geometry["foreground"] as? Bool == true, geometry["orientation"] as? Int == source.orientation,
              geometry["width"] as? Double == Double(logical[0]), geometry["height"] as? Double == Double(logical[1]),
              source.sessionId == session.id else { throw ViloxError.invalid("application_or_geometry_changed") }
        var point = try NativeTargetValidation.point(source: node, live: live,
                                                sourceIdentity: source.nativeIdentities[index], liveIdentity: identity,
                                                sourcePoint: source.hitPoints[index], livePoint: value["hitPoint"] as? [Double],
                                                viewport: source.viewport, fields: targetFields)
        if activation {
            let previousTrace = Thread.current.threadDictionary["ViloxExecutionTrace"]
            Thread.current.threadDictionary["ViloxExecutionTrace"] = requestId
            defer {
                if let previousTrace { Thread.current.threadDictionary["ViloxExecutionTrace"] = previousTrace }
                else { Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace") }
            }
            enum Routing { case target, other, unknown }
            func routing(_ candidate: CGPoint) throws -> Routing {
                do {
                    return try owned {
                        try ViloxNativeEvents.targetHitTest(for: target, application: XCUIApplication(bundleIdentifier: source.app),
                            point: candidate, expectedIdentity: identity).boolValue
                    } ? .target : .other
                } catch {
                    let failure = error as NSError
                    if failure.domain == ViloxNativeErrorDomain && failure.code == ViloxNativeErrorCode.captureChanged.rawValue {
                        throw NativeTargetValidation.Failure.changed
                    }
                    // The SDK already supplied this retained target's current
                    // hittable point. A private daemon result that cannot be
                    // related to the AX tree is not evidence of an obstruction.
                    Self.inputLog.notice("event=activation_routing input=\(requestId, privacy: .public) outcome=unknown")
                    return .unknown
                }
            }
            if try routing(point) == .other {
                // Only a proven other target calls for another SDK-proposed
                // point. Neither an unknown result nor a new coordinate can
                // disprove that obstruction. Keep the exact frozen candidates.
                let before = source.activationCandidates[index]
                let after = value["activationCandidates"] as? [[Double]]
                if before != nil || after != nil {
                    guard let before, let after else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                    guard before == after else { throw NativeTargetValidation.Failure.changed }
                    guard let bounds = node["bounds"] as? [Int] else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                    let primary = [Double(point.x), Double(point.y)]
                    var admitted = false
                    for (candidateIndex, candidate) in before.enumerated() where candidate != primary {
                        let candidatePoint: CGPoint
                        do {
                            candidatePoint = try NativeHitPointGuard.point(source: candidate, live: after[candidateIndex],
                                bounds: bounds, viewport: source.viewport)
                        } catch NativeHitPointGuard.Failure.changed { throw NativeTargetValidation.Failure.changed }
                        catch { continue }
                        if try routing(candidatePoint) == .target {
                            point = candidatePoint
                            admitted = true
                            Self.inputLog.notice("event=activation_point_selected input=\(requestId, privacy: .public) source=suggestedHitpoints index=\(candidateIndex) logical_point=(\(point.x),\(point.y))")
                            break
                        }
                    }
                    guard admitted else { throw NativeActFailureError.code("TARGET_COVERED") }
                } else {
                    throw NativeActFailureError.code("TARGET_COVERED")
                }
            }
            // Candidate checks can fault AX through another native read. Keep
            // the original capture's foreground/geometry contract at dispatch.
            try validateForeground(source)
        }
        // Fixed geometric facts only: never log AX objects, labels or values.
        let nativeType = Int(node["class"] as? String ?? "") ?? 0
        let diagnosticBounds = (node["bounds"] as? [Int] ?? []).map(String.init).joined(separator: ",")
        let diagnosticTransform = (source.viewport["transform"] as? [Double] ?? []).map { String($0) }.joined(separator: ",")
        Self.inputLog.notice("event=selector_resolved input=\(requestId, privacy: .public) source=\(source.sequence, privacy: .public) type=\(nativeType) logical_point=(\(point.x),\(point.y)) bounds=\(diagnosticBounds, privacy: .public) transform=\(diagnosticTransform, privacy: .public)")
        return point
    }

    // Bind action facts to the one occurrence chosen from the fresh selector
    // tree. Clickability is unknown in that tree until this native target read.
    private func actionTarget(_ source: Capture, index: Int, requestId: String, fields: [String]?, requiresHitPoint: Bool = true) throws -> Capture {
        let previousTrace = Thread.current.threadDictionary["ViloxExecutionTrace"]
        Thread.current.threadDictionary["ViloxExecutionTrace"] = requestId
        defer {
            if let previousTrace { Thread.current.threadDictionary["ViloxExecutionTrace"] = previousTrace }
            else { Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace") }
        }
        guard let target = source.targets[index],
              let size = source.viewport["physicalSize"] as? [Int], size.count == 2,
              let transform = source.viewport["transform"] as? [Double], transform.count == 6 else {
            throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
        }
        let required = requiresHitPoint ? NativeTargetValidation.requiredFields(fields) : NativeTargetValidation.keyboardFields(fields)
        let value = try readTargetState(target, app: source.app, fields: required)
        guard let raw = value["node"] as? [String: Any], let identity = value["nativeIdentity"] as? String,
              identity == source.nativeIdentities[index] else { throw NativeTargetValidation.Failure.changed }
        var live = try NativeCaptureTree.project([raw], sequence: source.sequence, app: source.app,
            width: size[0], height: size[1], scaleX: transform[0], scaleY: transform[3]).nodes[0]
        let before = source.nodes[index]
        var selection = required
        // Batch captures materialize geometric layout visibility while the
        // targeted re-read pays the precise occlusion attribute; the two
        // channels intentionally disagree on a covered target, so visible is
        // not a stability fact. Input admission proves unoccluded reach
        // through the hit-point channel independently of the attribute, and
        // keyboard input never consumes occlusion. Scroll admission's scoped
        // equality already excludes visible for the same reason. Keep the
        // capture's own visible value so this frame stays internally
        // consistent; a real layout departure still fails on bounds.
        selection.remove("visible")
        live["visible"] = before["visible"]
        // A structural read did not claim clickability. Establish that fact
        // here, but preserve it when the original selector actually consumed
        // a known value (or this input already established an anchor).
        if requiresHitPoint && before["clickable"] == nil &&
            (before["unavailableFields"] as? [String] ?? []).contains("clickable") {
            selection.remove("clickable")
        }
        let unavailable = Set(before["unavailableFields"] as? [String] ?? []).union(live["unavailableFields"] as? [String] ?? [])
        guard unavailable.isDisjoint(with: selection) else {
            if !requiresHitPoint { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            throw NativeTargetValidation.Failure.changed
        }
        guard NSDictionary(dictionary: before.filter { selection.contains($0.key) }).isEqual(to: live.filter { selection.contains($0.key) }) else {
            throw NativeTargetValidation.Failure.changed
        }
        live["nodeId"] = before["nodeId"]
        let point = value["hitPoint"] as? [Double]
        if let point {
            guard let bounds = live["bounds"] as? [Int],
                  (try? NativeHitPointGuard.point(source: point, live: point, bounds: bounds, viewport: source.viewport)) != nil else {
                throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
            }
        }
        // An explicit clickability read may already have frozen a native
        // point. Establishing the input anchor cannot move that known point.
        if requiresHitPoint, let capturedPoint = source.hitPoints[index] {
            guard let bounds = before["bounds"] as? [Int] else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            do {
                _ = try NativeHitPointGuard.point(source: capturedPoint, live: point, bounds: bounds, viewport: source.viewport)
            } catch NativeHitPointGuard.Failure.changed { throw NativeTargetValidation.Failure.changed }
            catch { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
        }
        var nodes = source.nodes, hitPoints = source.hitPoints, activationCandidates = source.activationCandidates
        nodes[index] = live
        hitPoints[index] = point
        if requiresHitPoint, let capturedCandidates = source.activationCandidates[index] {
            activationCandidates[index] = capturedCandidates
        } else if let candidates = value["activationCandidates"] as? [[Double]],
           candidates.allSatisfy({ $0.count == 2 && $0.allSatisfy(\.isFinite) }) {
            activationCandidates[index] = candidates
        } else {
            activationCandidates.removeValue(forKey: index)
        }
        func replacing(_ tree: [[String: Any]]) -> [[String: Any]] {
            tree.map { node in
                var result = node["nodeId"] as? String == live["nodeId"] as? String ? live : node
                result["children"] = replacing(node["children"] as? [[String: Any]] ?? [])
                return result
            }
        }
        let anchors = requiresHitPoint ? source.activationAnchors.union([index]) : source.activationAnchors
        if requiresHitPoint {
            Self.inputLog.notice("event=target_activation_anchor requestId=\(requestId, privacy: .public) observation_seq=\(source.sequence, privacy: .public) index=\(index) source=retained_ax_target")
        }
        return Capture(sequence: source.sequence, sessionId: source.sessionId, app: source.app, orientation: source.orientation,
            viewport: source.viewport, nodes: nodes, tree: replacing(source.tree), treeComplete: source.treeComplete,
            targets: source.targets, nativeIdentities: source.nativeIdentities, hitPoints: hitPoints, activationCandidates: activationCandidates, activationAnchors: anchors,
            keyboardVisible: source.keyboardVisible, pendingInputSurfaceRect: source.pendingInputSurfaceRect,
            screenReadMs: source.screenReadMs, screenEncodeMs: source.screenEncodeMs)
    }

    // Unbound key follows Android's live-focus contract: no captured selector,
    // coordinate or frame remains an input authority. The event is delivered to
    // the current keyboard target and the standard focused readback still
    // confirms that the same live editor received it.
    private func prepareUnboundKey(_ params: [String: Any], orientation: Int) throws -> [Step] {
        guard params["selector"] == nil, params["x"] == nil, params["y"] == nil else {
            throw NativeActFailureError.code("INVALID_REQUEST")
        }
        let text: String
        switch params["key"] as? String {
        case "Enter": text = "\n"
        case "Backspace": text = XCUIKeyboardKey.delete.rawValue
        default: throw ViloxError.invalid("key unsupported")
        }
        return [Step(record: try owned {
            try ViloxNativeEvents.record(forOperation: "text", point: .zero, end: .zero,
                                         duration: 0.025, text: text, orientation: orientation)
        })]
    }
    private func prepare(_ operation: String, _ params: [String: Any], _ source: Capture, requestId: String, targetGuard: [String: Any]?) throws -> [Step] {
        func eventPoints(_ points: [CGPoint]) throws -> [CGPoint] {
            try owned {
                try ViloxNativeEvents.eventSynthesisPoints(for: XCUIApplication(bundleIdentifier: source.app),
                    points: points.map { NSValue(cgPoint: $0) }, orientation: source.orientation).map { $0.cgPointValue }
            }
        }
        func record(_ kind: String, point: CGPoint = .zero, end: CGPoint = .zero,
                    duration: Double = 0.025, text: String = "") throws -> Step {
            let points: [CGPoint]
            if ["text", "caretEnd", "clearText"].contains(kind) { points = [point, end] }
            else { points = try eventPoints([point, end]) }
            return Step(record: try owned {
                try ViloxNativeEvents.record(forOperation: kind, point: points[0], end: points[1],
                                             duration: duration, text: text, orientation: source.orientation)
            })
        }
        func activationGuard(_ point: CGPoint) -> (() throws -> Void) {
            {
                let current = try self.selectedPoint(params, source, requestId: requestId, targetGuard: targetGuard, activation: true)
                guard current == point else { throw NativeTargetValidation.Failure.changed }
            }
        }
        // Text records use the keyboard destination, not the pointer target.
        // Both typing and targeted keys must retain and confirm that same editor.
        func keyboardTarget(_ index: Int) throws -> (steps: [Step], focused: () throws -> Void) {
            guard source.nodes[index]["editable"] as? Bool == true else { throw NativeActFailureError.code("TARGET_NOT_EDITABLE") }
            guard let target = source.targets[index] else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            let app = XCUIApplication(bundleIdentifier: source.app), identity = source.nativeIdentities[index]
            func hasFocus() throws -> Bool {
                try owned {
                    try ViloxNativeEvents.keyboardFocus(for: target, application: app, expectedIdentity: identity).boolValue
                }
            }
            func focused() throws {
                guard try hasFocus() else { throw ViloxError.invalid("captured target lost native keyboard focus") }
            }
            if try hasFocus() {
                let snapshotGuard = targetGuard?["kind"] as? String == "snapshot"
                let fields = targetGuard?["fields"] as? [String]
                guard snapshotGuard || (targetGuard?["kind"] as? String == "selector" && fields != nil) else {
                    throw ViloxError.invalid("keyboard target guard required")
                }
                _ = try actionTarget(source, index: index, requestId: requestId,
                    fields: snapshotGuard ? nil : fields, requiresHitPoint: false)
                return ([], focused)
            }
            let point = try selectedPoint(params, source, requestId: requestId, targetGuard: targetGuard, activation: true)
            var tap = try record("tap", point: point)
            tap.activationPoint = point
            tap.before = activationGuard(point)
            tap.after = (kind: "keyboard_focus", read: hasFocus)
            return ([tap], focused)
        }
        switch operation {
        case "tap", "longPress", "doubleTap":
            let point = try selectedPoint(params, source, requestId: requestId, targetGuard: targetGuard, activation: true)
            let duration = operation == "longPress" ? (params["durationMs"] as? Double ?? 1500) / 1000 : 0.025
            var tap = try record(operation, point: point, duration: duration)
            tap.activationPoint = point
            if params["selector"] != nil { tap.before = activationGuard(point) }
            return [tap]
        case "type":
            guard let text = params["text"] as? String else { throw ViloxError.invalid("resolved text required") }
            guard let selector = params["selector"] as? [String: String],
                  let index = source.nodes.firstIndex(where: { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }) else {
                throw ViloxError.invalid("captured editable target required")
            }
            guard let target = source.targets[index] else { throw ViloxError.invalid("captured editable binding is ambiguous") }
            let app = XCUIApplication(bundleIdentifier: source.app)
            let identity = source.nativeIdentities[index]
            func textState(expectedValue: String? = nil, latestValue: Bool = false) throws -> [AnyHashable: Any] {
                let value = try owned {
                    try ViloxNativeEvents.textState(for: target, application: app, expectedValue: expectedValue, latestValue: latestValue)
                }
                guard value["nativeIdentity"] as? String == identity else { throw NativeTargetValidation.Failure.changed }
                return value
            }
            let replace = params["replace"] as? Bool ?? false
            let state = try textState()
            let originalValue = state["value"] as? String
            guard let originalEmpty = state["empty"] as? Bool,
                  let secure = state["secure"] as? Bool,
                  let deletionUnits = state["deletionUnits"] as? Int, deletionUnits >= 0,
                  (deletionUnits == 0) == originalEmpty, originalValue != nil || secure else {
                throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
            }
            let keyboard = try keyboardTarget(index)
            let focused = keyboard.focused
            var steps = keyboard.steps
            if replace {
                if !originalEmpty {
                    // Refocusing an existing editor can place its caret in
                    // the middle. Delete from the document end; a completed
                    // key sequence alone still cannot prove the value empty.
                    var caret = try record("caretEnd")
                    caret.before = focused
                    steps.append(caret)
                    // One fixed deletion sequence from complete, untrimmed
                    // native value units. Secure masking is not plaintext:
                    // empty readback remains mandatory before replacement.
                    let deletion = String(repeating: XCUIKeyboardKey.delete.rawValue, count: deletionUnits)
                    var clear = try record("clearText", text: deletion)
                    clear.before = {
                        try focused()
                        let current = try textState(expectedValue: originalValue)
                        guard current["deletionUnits"] as? Int == deletionUnits,
                              current["empty"] as? Bool == originalEmpty,
                              current["secure"] as? Bool == secure else { throw NativeTargetValidation.Failure.changed }
                    }
                    clear.after = (kind: "empty_value", read: {
                        // A completed deletion may still be propagating. Read
                        // the latest complete value of this retained editor;
                        // nonempty is pending, not a preflight stability error.
                        try textState(latestValue: true)["empty"] as? Bool == true
                    })
                    steps.append(clear)
                }
            } else {
                var caret = try record("caretEnd")
                caret.before = focused
                steps.append(caret)
            }
            if !text.isEmpty {
                var type = try record("text", text: text)
                type.before = {
                    try focused()
                    if replace { _ = try textState(expectedValue: "") }
                }
                if let originalValue, !secure {
                    // XCTest can acknowledge typing while AX still exposes a prefix.
                    // A field may also transform or limit the text. Let the caller
                    // read the actual value once the prefix stops advancing.
                    let submitted = (replace ? "" : originalValue) + text
                    var previous: String?
                    type.after = (kind: "text_commit", read: {
                        guard let current = try textState(latestValue: true)["value"] as? String else {
                            throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
                        }
                        if current == submitted || !submitted.hasPrefix(current) || current == previous {
                            return true
                        }
                        previous = current
                        return false
                    })
                }
                steps.append(type)
            }
            return steps
        case "key":
            let text: String
            switch params["key"] as? String {
            case "Enter": text = "\n"
            case "Backspace": text = XCUIKeyboardKey.delete.rawValue
            default: throw ViloxError.invalid("key unsupported")
            }
            var key = try record("text", text: text)
            guard let selector = params["selector"] as? [String: String] else { return [key] }
            guard let index = source.nodes.firstIndex(where: { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }) else {
                throw NativeActFailureError.code("TARGET_NOT_FOUND")
            }
            let keyboard = try keyboardTarget(index)
            key.before = keyboard.focused
            return keyboard.steps + [key]
        case "swipe", "gesture", "drag":
            guard let from = params["from"] as? [Double], let to = params["to"] as? [Double] else {
                throw ViloxError.invalid("gesture malformed")
            }
            let duration = (params["durationMs"] as? Double ?? 300) / 1000
            guard duration >= 0.05, duration <= 10 else { throw ViloxError.invalid("gesture duration outside budget") }
            return [try record(operation == "drag" ? "drag" : "swipe", point: logicalPoint(from, source), end: logicalPoint(to, source), duration: duration)]
        case "pinch":
            guard let scale = params["scale"] as? Double,
                  let size = source.viewport["physicalSize"] as? [Int],
                  let transform = source.viewport["transform"] as? [Double], scale.isFinite, (0.2...5).contains(scale) else {
                throw ViloxError.invalid("pinch malformed")
            }
            var bounds = [0.0, 0.0, Double(size[0]), Double(size[1])]
            let center: [Double]
            if let selector = params["selector"] as? [String: String] {
                _ = try selectedPoint(params, source, requestId: requestId, targetGuard: targetGuard)
                guard let node = source.nodes.first(where: { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }),
                      let box = node["bounds"] as? [Int], box.count == 4 else { throw ViloxError.invalid("pinch target bounds unavailable") }
                bounds = box.map(Double.init)
                center = [(bounds[0] + bounds[2]) / 2, (bounds[1] + bounds[3]) / 2]
            } else if let coordinates = params["center"] as? [Double] { center = coordinates }
            else { throw ViloxError.invalid("pinch target or center required") }
            let point = try logicalPoint(center, source)
            let radius = min(center[0] - bounds[0] - 1, bounds[2] - center[0] - 1) / max(1, scale)
            let duration = (params["durationMs"] as? Double ?? 400) / 1000
            guard radius >= 2, (0.1...2).contains(duration) else { throw ViloxError.invalid("pinch span or duration outside budget") }
            let logicalRadius = radius / transform[0]
            let starts = [CGPoint(x: point.x - logicalRadius, y: point.y), CGPoint(x: point.x + logicalRadius, y: point.y)]
            let ends = [CGPoint(x: point.x - logicalRadius * scale, y: point.y), CGPoint(x: point.x + logicalRadius * scale, y: point.y)]
            let converted = try eventPoints(starts + ends)
            return [Step(record: try owned {
                try ViloxNativeEvents.pinchRecord(withStartPoints: Array(converted.prefix(2)).map { NSValue(cgPoint: $0) },
                    endPoints: Array(converted.suffix(2)).map { NSValue(cgPoint: $0) }, duration: duration, orientation: source.orientation)
            })]
        default: throw ViloxError.invalid("operation unsupported")
        }
    }

    private func checkCommand(_ task: ExecutionSession.Task) throws {
        if session.hasIssue(task) { throw NativeActFailureError.code("NATIVE_XCTEST_ISSUE") }
        do { try session.checkActive(task) }
        catch is ExecutionSession.DeadlineExpired { throw NativeActFailureError.code("TIMEOUT") }
        catch { throw NativeActFailureError.code("NATIVE_SESSION_STOPPING") }
    }

    private func remainingCommandTimeout(_ deadline: UInt64) throws -> TimeInterval {
        let now = DispatchTime.now().uptimeNanoseconds
        guard now < deadline else { throw NativeActFailureError.code("TIMEOUT") }
        return Double(deadline - now) / 1_000_000_000
    }

    private func probeNetwork(_ params: [String: Any], task: ExecutionSession.Task, deadline: UInt64,
                              completion: @escaping (NativeExecutionReply) -> Void) {
        func finish(status: String, code: String? = nil, probe: NativeNetworkProbeResult? = nil) {
            guard var reply = session.finish(task, status: status, code: code) else { return }
            reply.networkProbe = probe
            completion(reply)
        }
        guard let rawURL = params["url"] as? String,
              let url = URL(string: rawURL),
              let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https",
              url.host != nil else {
            finish(status: "rejected", code: "NATIVE_NETWORK_PROBE_REQUEST_INVALID")
            return
        }
        let timeout = min(5, (try? remainingCommandTimeout(deadline)) ?? 0)
        guard timeout > 0 else {
            finish(status: "rejected", code: "TIMEOUT")
            return
        }
        do { try checkCommand(task) }
        catch let error as NativeActFailureError {
            finish(status: "rejected", code: error.code)
            return
        } catch {
            finish(status: "rejected", code: "NATIVE_SESSION_STOPPING")
            return
        }
        let configuration = URLSessionConfiguration.ephemeral
        configuration.requestCachePolicy = .reloadIgnoringLocalAndRemoteCacheData
        configuration.urlCache = nil
        configuration.httpCookieStorage = nil
        configuration.httpShouldUsePipelining = false
        configuration.timeoutIntervalForRequest = timeout
        configuration.timeoutIntervalForResource = timeout
        let probeSession = URLSession(configuration: configuration)
        var finished = false
        let finishProbe: (NativeNetworkProbeResult, String, String?) -> Void = { result, status, code in
            DispatchQueue.main.async {
                self.session.withIssueOwner(task) {
                    guard !finished else { return }
                    finished = true
                    probeSession.invalidateAndCancel()
                    finish(status: status, code: code, probe: result)
                }
            }
        }
        var request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalAndRemoteCacheData, timeoutInterval: timeout)
        request.httpMethod = "GET"
        request.setValue("close", forHTTPHeaderField: "Connection")
        probeSession.dataTask(with: request) { data, response, error in
            if let error = error as NSError? {
                finishProbe(NativeNetworkProbeResult(statusCode: nil, bodyBytes: nil,
                    error: "\(error.domain) \(error.code)", contentType: nil), "failed", "NATIVE_NETWORK_PROBE_FAILED")
                return
            }
            guard let response = response as? HTTPURLResponse else {
                finishProbe(NativeNetworkProbeResult(statusCode: nil, bodyBytes: nil,
                    error: "response unavailable", contentType: nil), "failed", "NATIVE_NETWORK_PROBE_FAILED")
                return
            }
            finishProbe(NativeNetworkProbeResult(statusCode: Int64(response.statusCode),
                bodyBytes: Int64(data?.count ?? 0), error: nil,
                contentType: response.value(forHTTPHeaderField: "Content-Type")), "completed", nil)
        }.resume()
    }

    func execute(_ command: [String: Any], task: ExecutionSession.Task,
                 completion: @escaping (NativeExecutionReply) -> Void) {
        dispatchPrecondition(condition: .onQueue(.main))
        session.withIssueOwner(task) {
            executeOwned(command, task: task, completion: completion)
        }
    }

    private func executeOwned(_ command: [String: Any], task: ExecutionSession.Task,
                              completion: @escaping (NativeExecutionReply) -> Void) {
        let requestId = task.requestId ?? ""
        func terminal(_ status: String, _ code: String? = nil, partial: Bool = false,
                      issueCode: String = "NATIVE_XCTEST_ISSUE") {
            if let reply = session.finish(task, status: status, code: code, partial: partial,
                                          issueCode: issueCode) { completion(reply) }
        }
        do { try checkCommand(task) }
        catch let error as NativeActFailureError { terminal("rejected", error.code); return }
        catch { terminal("rejected", "NATIVE_SESSION_STOPPING"); return }
        guard let deadline = task.deadline,
              let operation = command["operation"] as? String, let params = command["params"] as? [String: Any] else {
            terminal("rejected", "NATIVE_APP_OUTSIDE_SCOPE"); return
        }
        if operation == "probeNetwork" {
            probeNetwork(params, task: task, deadline: deadline, completion: completion)
            return
        }
        guard let target = params["app"] as? String, !target.isEmpty else {
            terminal("rejected", "NATIVE_APP_OUTSIDE_SCOPE"); return
        }
        let app = XCUIApplication(bundleIdentifier: target)
        if operation == "launch" || operation == "activate" || operation == "terminate" {
            let issueCode = operation == "launch" ? "NATIVE_APP_LAUNCH_FAILED" : "NATIVE_LIFECYCLE_FAILED"
            var completedEffect = false
            do {
                if let arguments = params["arguments"] as? [String: String] { app.launchEnvironment = arguments }
                try checkCommand(task)
            } catch let error as NativeActFailureError {
                terminal("rejected", error.code, issueCode: issueCode); return
            }
            catch { terminal("rejected", "NATIVE_SESSION_STOPPING", issueCode: issueCode); return }
            do {
                let lifecycleOperation = operation == "activate" ? "activateApp" : operation
                let lifecycle = try owned {
                    try ViloxNativeEvents.lifecycle(lifecycleOperation, application: app,
                        timeout: remainingCommandTimeout(deadline))
                }
                let dispatched = lifecycle["dispatched"] as? Bool == true
                if dispatched {
                    completedEffect = true; session.recordCompletedEffect(task)
                    if operation == "launch" || operation == "activate" { current = target }
                }
                if lifecycle["issue"] as? Bool == true {
                    if dispatched || completedEffect || session.wasDispatched(task) {
                        terminal("failed", issueCode, partial: true, issueCode: issueCode)
                    } else {
                        terminal("rejected", issueCode, issueCode: issueCode)
                    }
                    return
                }
                try checkCommand(task)
                guard lifecycle["dispatched"] as? Bool == true else {
                    terminal("rejected", "NATIVE_LIFECYCLE_REJECTED", issueCode: issueCode); return
                }
                let confirmed = lifecycle["confirmed"] as? Bool == true
                terminal(confirmed ? "completed" : "failed", confirmed ? nil : "NATIVE_LIFECYCLE_STATE_FAILED",
                         partial: !confirmed, issueCode: issueCode)
            } catch let error as NativeActFailureError {
                let dispatched = completedEffect || session.wasDispatched(task)
                terminal(dispatched ? "failed" : "rejected", error.code, partial: dispatched, issueCode: issueCode)
            } catch {
                let dispatched = completedEffect || session.wasDispatched(task)
                terminal(dispatched ? "failed" : "rejected", "NATIVE_LIFECYCLE_FAILED",
                         partial: dispatched, issueCode: issueCode)
            }
            return
        }
        let steps: [Step]
        do {
            let geometry = try owned { try ViloxNativeEvents.geometry(for: app) }
            try checkCommand(task)
            guard geometry["foreground"] as? Bool == true else {
                terminal("rejected", "NATIVE_APP_OR_GEOMETRY_CHANGED"); return
            }
            // Key input has no selector or coordinate authority: deliver it to
            // the live focused target without binding a captured frame. This
            // matches Android NativeCapture.key and the live-focus Harmony path.
            let unboundKey = operation == "key" && params["selector"] == nil && command["observation"] == nil
            var source: Capture?
            if !unboundKey {
                guard let observation = command["observation"] as? [String: Any],
                      let seq = observation["captureSeq"] as? String,
                      let captured = captures.first(where: { $0.sequence == seq }),
                      captured.sessionId == session.id, captured.app == target,
                      observation["appContext"] as? String == captured.app,
                      observation["sessionId"] as? String == captured.sessionId,
                      try jsonBytes(observation["viewport"] ?? [:]) == jsonBytes(captured.viewport) else {
                    terminal("rejected", "NATIVE_CAPTURE_SESSION_CHANGED"); return
                }
                guard let logical = captured.viewport["logicalSize"] as? [Int], logical.count == 2,
                      geometry["orientation"] as? Int == captured.orientation,
                      geometry["width"] as? Double == Double(logical[0]),
                      geometry["height"] as? Double == Double(logical[1]) else {
                    terminal("rejected", "NATIVE_APP_OR_GEOMETRY_CHANGED"); return
                }
                source = captured
            }
            if operation == "background" {
                guard source != nil else { terminal("rejected", "NATIVE_CAPTURE_SESSION_CHANGED"); return }
                if let duration = params["durationMs"] as? Double,
                   !duration.isFinite || duration < 0 || duration > 10000 || duration.rounded() != duration {
                    terminal("rejected", "NATIVE_BACKGROUND_DURATION_INVALID"); return
                }
                background(app, params: params, task: task, deadline: deadline, completion: completion)
                return
            }
            if unboundKey {
                guard let orientation = geometry["orientation"] as? Int, (1...4).contains(orientation) else {
                    terminal("rejected", "NATIVE_APP_OR_GEOMETRY_CHANGED"); return
                }
                // A key record's coordinates are not dispatched. Its orientation
                // must still describe the live App geometry it targets.
                steps = try prepareUnboundKey(params, orientation: orientation)
            } else {
                guard let source else { terminal("rejected", "NATIVE_CAPTURE_SESSION_CHANGED"); return }
                steps = try prepare(operation, params, source, requestId: requestId, targetGuard: command["targetGuard"] as? [String: Any])
            }
        } catch let error as NativeActFailureError where ["TIMEOUT", "NATIVE_SESSION_STOPPING", "NATIVE_XCTEST_ISSUE"].contains(error.code) {
            terminal("rejected", error.code); return
        } catch NativeTargetValidation.Failure.changed {
            terminal("rejected", "NATIVE_TARGET_CHANGED"); return
        } catch { terminal("rejected", "NATIVE_PREFLIGHT_REJECTED"); return }
        perform(steps, task: task, check: { try self.checkCommand(task) }) { status, code, completed, _ in
            // Partial means some records completed but the whole action did not.
            // A fully completed action is settled even though every record ran.
            terminal(status, code, partial: status != "completed" && completed > 0)
        }
    }

    // Direct commands and Act share record submission, callback ownership,
    // focus/readback steps and stop admission. Neither owns a second SDK lane.
    private func perform(_ steps: [Step], task: ExecutionSession.Task,
                         check: @escaping () throws -> Void,
                         beforeDispatch: (() throws -> Void)? = nil,
                         measured: ((String, UInt64, UInt64, Bool?) -> Void)? = nil,
                         completion: @escaping (String, String?, Int, NativeTargetValidation.Failure?) -> Void) {
        session.withIssueOwner(task) {
            performOwned(steps, task: task, check: check, beforeDispatch: beforeDispatch,
                         measured: measured, completion: completion)
        }
    }

    private func performOwned(_ steps: [Step], task: ExecutionSession.Task,
                              check: @escaping () throws -> Void,
                              beforeDispatch: (() throws -> Void)? = nil,
                              measured: ((String, UInt64, UInt64, Bool?) -> Void)? = nil,
                              completion: @escaping (String, String?, Int, NativeTargetValidation.Failure?) -> Void) {
        let requestId = task.requestId ?? ""
        var completed = 0
        var finished = false
        func finish(_ status: String, _ code: String? = nil, targetFailure: NativeTargetValidation.Failure? = nil) {
            guard !finished else { return }
            finished = true
            completion(status, code, completed, targetFailure)
        }
        func next() {
            guard !finished else { return }
            guard completed < steps.count else { finish("completed"); return }
            let step = steps[completed]
            let stepIndex = completed
            do {
                let started = DispatchTime.now().uptimeNanoseconds
                defer { measured?("input_guard", started, DispatchTime.now().uptimeNanoseconds, nil) }
                do { try check() }
                catch let error as NativeActFailureError { finish(completed == 0 ? "rejected" : "failed", error.code); return }
                catch { finish(completed == 0 ? "rejected" : "failed", "NATIVE_SESSION_STOPPING"); return }
                do { try step.before?() }
                catch let failure as NativeTargetValidation.Failure {
                    // Only this pre-submit guard can return a typed rejection.
                    // SDK submission/callback errors never authorize re-admission.
                    let code: String
                    switch failure {
                    case .changed: code = "NATIVE_TARGET_CHANGED"
                    case .rejected(let reason): code = reason
                    }
                    finish(completed == 0 ? "rejected" : "failed", code, targetFailure: failure); return
                }
                catch { finish(completed == 0 ? "rejected" : "failed", "NATIVE_TARGET_PRECONDITION_CHANGED"); return }
                do { try check(); try beforeDispatch?(); try check() }
                catch let error as NativeActFailureError { finish(completed == 0 ? "rejected" : "failed", error.code); return }
                catch { finish(completed == 0 ? "rejected" : "failed", "NATIVE_SESSION_STOPPING"); return }
            }
            guard session.markDispatched(task) else {
                finish(completed == 0 ? "rejected" : "failed", "NATIVE_XCTEST_ISSUE")
                return
            }
            Self.inputLog.notice("event=record_submit request=\(requestId, privacy: .public) step=\(stepIndex)")
            let submittedAt = DispatchTime.now().uptimeNanoseconds
            do {
                try ViloxNativeEvents.submitRecord(step.record, completion: { success, _ in
                    let acknowledgedAt = DispatchTime.now().uptimeNanoseconds
                    DispatchQueue.main.async {
                        self.session.withIssueOwner(task) {
                            let handledAt = DispatchTime.now().uptimeNanoseconds
                            Self.inputLog.notice("event=record_complete request=\(requestId, privacy: .public) step=\(stepIndex) success=\(success)")
                            guard !finished else { return }
                            measured?("input_to_ack", submittedAt, acknowledgedAt, success)
                            measured?("input_handoff", acknowledgedAt, handledAt, nil)
                            guard success else { finish("failed", "NATIVE_EVENT_COMPLETION_FAILED"); return }
                            completed += 1
                            self.session.recordCompletedEffect(task)
                            // SDK acknowledgement closes this record. Application-wide
                            // animation idle is neither input delivery nor business
                            // success. Required editor readback below, the next
                            // record's guards and Act verification own those facts.
                            var pending = false
                            func readback() {
                                guard !finished else { return }
                                do {
                                    let started = DispatchTime.now().uptimeNanoseconds
                                    defer { measured?("input_readback", started, DispatchTime.now().uptimeNanoseconds, nil) }
                                    do { try check() }
                                    catch let error as NativeActFailureError { finish("failed", error.code); return }
                                    catch { finish("failed", "NATIVE_SESSION_STOPPING"); return }
                                    do {
                                        if let condition = step.after {
                                            if try !condition.read() {
                                                if !pending {
                                                    Self.inputLog.notice("event=text_condition requestId=\(requestId, privacy: .public) step=\(stepIndex) condition=\(condition.kind, privacy: .public) outcome=pending")
                                                    pending = true
                                                }
                                                // Yield the SDK lane to process App focus/value
                                                // transitions. Only reread the same native target;
                                                // the input record is never submitted again.
                                                DispatchQueue.main.async {
                                                    self.session.withIssueOwner(task) { readback() }
                                                }
                                                return
                                            }
                                            Self.inputLog.notice("event=text_condition requestId=\(requestId, privacy: .public) step=\(stepIndex) condition=\(condition.kind, privacy: .public) outcome=confirmed")
                                        }
                                    } catch {
                                        if let condition = step.after {
                                            Self.inputLog.notice("event=text_condition requestId=\(requestId, privacy: .public) step=\(stepIndex) condition=\(condition.kind, privacy: .public) outcome=unavailable")
                                        }
                                        finish("failed", "NATIVE_READBACK_FAILED"); return
                                    }
                                }
                                next()
                            }
                            readback()
                        }
                    }
                })
                measured?("input_dispatch", submittedAt, DispatchTime.now().uptimeNanoseconds, true)
            } catch {
                measured?("input_dispatch", submittedAt, DispatchTime.now().uptimeNanoseconds, false)
                finish("failed", "NATIVE_EVENT_DISPATCH_FAILED")
            }
        }
        next()
    }

    private func background(_ app: XCUIApplication, params: [String: Any], task: ExecutionSession.Task, deadline: UInt64,
                            completion: @escaping (NativeExecutionReply) -> Void) {
        var finished = false
        func terminal(_ status: String, _ code: String? = nil, partial: Bool = false,
                      issueCode: String = "NATIVE_BACKGROUND_FAILED") {
            guard !finished else { return }
            finished = true
            if let reply = session.finish(task, status: status, code: code, partial: partial,
                                          issueCode: issueCode) { completion(reply) }
        }
        do { try checkCommand(task) }
        catch let error as NativeActFailureError { terminal("rejected", error.code); return }
        catch { terminal("rejected", "NATIVE_SESSION_STOPPING"); return }
        var completedEffect = false
        do {
            let lifecycle = try owned {
                try ViloxNativeEvents.lifecycle("background", application: app,
                    timeout: remainingCommandTimeout(deadline))
            }
            let dispatched = lifecycle["dispatched"] as? Bool == true
            if dispatched {
                completedEffect = true; session.recordCompletedEffect(task)
            }
            if lifecycle["issue"] as? Bool == true {
                if dispatched || completedEffect || session.wasDispatched(task) {
                    terminal("failed", "NATIVE_BACKGROUND_FAILED", partial: true,
                             issueCode: "NATIVE_BACKGROUND_FAILED")
                } else {
                    terminal("rejected", "NATIVE_BACKGROUND_FAILED",
                             issueCode: "NATIVE_BACKGROUND_FAILED")
                }
                return
            }
            try checkCommand(task)
            guard lifecycle["dispatched"] as? Bool == true else {
                terminal("rejected", "NATIVE_BACKGROUND_NOT_DISPATCHED", issueCode: "NATIVE_BACKGROUND_FAILED"); return
            }
            let confirmTimeout = try remainingCommandTimeout(deadline)
            let confirmed = owned {
                ViloxNativeEvents.confirmBackground(for: app, timeout: confirmTimeout)
            }
            try checkCommand(task)
            guard confirmed else {
                terminal("failed", "NATIVE_BACKGROUND_STATE_FAILED", partial: true,
                         issueCode: "NATIVE_BACKGROUND_FAILED"); return
            }
        } catch let error as NativeActFailureError {
            let dispatched = completedEffect || session.wasDispatched(task)
            terminal(dispatched ? "failed" : "rejected", error.code, partial: dispatched,
                     issueCode: "NATIVE_BACKGROUND_FAILED"); return
        } catch {
            let dispatched = completedEffect || session.wasDispatched(task)
            terminal(dispatched ? "failed" : "rejected", "NATIVE_BACKGROUND_FAILED",
                     partial: dispatched, issueCode: "NATIVE_BACKGROUND_FAILED"); return
        }
        guard let duration = params["durationMs"] as? Double else { terminal("completed"); return }
        let resume = DispatchWorkItem {
            self.session.withIssueOwner(task) {
                self.session.onStop(task, nil)
                guard !finished else { return }
                do { try self.checkCommand(task) }
                catch let error as NativeActFailureError {
                    terminal("failed", error.code, partial: true, issueCode: "NATIVE_ACTIVATION_FAILED"); return
                }
                catch {
                    terminal("failed", "NATIVE_SESSION_STOPPING", partial: true, issueCode: "NATIVE_ACTIVATION_FAILED"); return
                }
                do {
                    let lifecycle = try ViloxNativeEvents.lifecycle("activate", application: app,
                        timeout: self.remainingCommandTimeout(deadline))
                    if lifecycle["dispatched"] as? Bool == true { self.session.recordCompletedEffect(task) }
                    if lifecycle["issue"] as? Bool == true {
                        terminal("failed", "NATIVE_ACTIVATION_FAILED", partial: true,
                                 issueCode: "NATIVE_ACTIVATION_FAILED"); return
                    }
                    try self.checkCommand(task)
                    guard lifecycle["dispatched"] as? Bool == true else {
                        terminal("failed", "NATIVE_BACKGROUND_PROCESS_UNAVAILABLE", partial: true,
                                 issueCode: "NATIVE_ACTIVATION_FAILED"); return
                    }
                    guard lifecycle["confirmed"] as? Bool == true else {
                        terminal("failed", "NATIVE_FOREGROUND_STATE_FAILED", partial: true,
                                 issueCode: "NATIVE_ACTIVATION_FAILED"); return
                    }
                    terminal("completed", issueCode: "NATIVE_ACTIVATION_FAILED")
                } catch let error as NativeActFailureError {
                    terminal("failed", error.code, partial: true, issueCode: "NATIVE_ACTIVATION_FAILED")
                } catch {
                    terminal("failed", "NATIVE_ACTIVATION_FAILED", partial: true, issueCode: "NATIVE_ACTIVATION_FAILED")
                }
            }
        }
        session.onStop(task) {
            // Home has already returned and this task is only waiting. There
            // is no outstanding SDK callback to fake or touch to abandon.
            resume.cancel()
            DispatchQueue.main.async {
                self.session.withIssueOwner(task) {
                    terminal("failed", "NATIVE_SESSION_STOPPING", partial: true)
                }
            }
        }
        let requestedResume = DispatchTime.now() + duration / 1000
        // An earlier deadline wakes only to reject; it never admits a shorter
        // authored background duration or sends a late activation.
        let resumeAt = task.deadline.map { DispatchTime(uptimeNanoseconds: min($0, requestedResume.uptimeNanoseconds)) } ?? requestedResume
        DispatchQueue.main.asyncAfter(deadline: resumeAt, execute: resume)
    }
}

// Act resolves against the same Capture used by direct input. The retained
// native bindings, target guard and record submitter remain the only input path.
extension NativeExecutor {
    @MainActor
    private final class ActRun {
        // Android NativeAct.kt targetStabilityWindowMs = 100L defines one
        // observable quiet interval; this is not an added action timeout.
        private static let targetStabilityWindowMs: UInt64 = 100_000_000
        // A single live guard only proves facts at one instant. Moving targets
        // need the same device-side admission as Android: two fresh frames in
        // this action's original deadline must expose the same target frame.
        private struct Target {
            let index: Int?
            let bounds: [Int]
            let point: [Double]?
            let node: [String: Any]?
            func inputPoint() throws -> [Double] {
                guard let point else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                return point
            }
        }
        let executor: NativeExecutor
        let request: NativeActRequest
        let task: ExecutionSession.Task
        let deadline: UInt64
        var result: NativeActResult
        private var stage = "resolve"
        private var stageStarted = DispatchTime.now().uptimeNanoseconds
        private var scrollInputBatches = 0
        private var scrollInputsCompleted = 0
        private var lastScrollFrame: [String: Any]?
        private struct ScrollProgress {
            let scope: Data
            let facts: Set<Data>
            let diagnostic: [String: Any]
        }
        private var admittedScrollProgress: ScrollProgress?
        private var scrollProjectionRejection = "not_projected"
        private var scrollProjectionCapture = ""
        private static let scrollProgressDiagnostics = ProcessInfo.processInfo.environment["VILOX_EXECUTION_TIMINGS"] == "1"
        private static let scrollContentFields: Set<String> = ["text", "label", "placeholder", "checked", "selected", "focused"]
        private static func intersects(_ first: [Int], _ second: [Int]) -> Bool {
            max(first[0], second[0]) < min(first[2], second[2]) &&
                max(first[1], second[1]) < min(first[3], second[3])
        }
        private var needsInputTransition: Bool {
            guard request.action.direction == "up" else { return false }
            if request.action.kind == "swipe" { return request.action.to == nil }
            return request.action.kind == "scrollUntil" && request.action.maxSwipes != 0 && scrollInputsCompleted == 0
        }
        private func upwardInputTransitionRect(_ frame: Capture) -> [Int]? {
            // A focused field can keep an offscreen keyboard indefinitely.
            // After a completed swipe, use the fresh frame's actual occlusion.
            guard needsInputTransition else { return nil }
            return frame.pendingInputSurfaceRect
        }
        private struct Measurement {
            var durationNs: UInt64 = 0
            var count = 0
        }
        private var measurements: [String: Measurement] = [:]
        private var measurementPhase: String?
        private var measurementStarted: UInt64 = 0
        private var firstMeasuredCapture: String?
        private var lastMeasuredCapture: String?
        private var measuredCaptures = 0
        private var dispatchReturns = 0
        private var dispatchThrows = 0
        private var nativeAckSuccesses = 0
        // Last stability verdict from the target-local pixel probe. The action
        // deadline remains the only bound; a timeout keeps this reason readable.
        private var lastStabilityRejection: String?
        // Only fixed plan tags and bounded numeric aggregates are retained.
        // This action owns the dictionary across successful and failed samples.
        private let scrollReadPlans = NSMutableDictionary()

        // Synchronous/nested scopes charge only their own time. SDK input
        // spans below retain their actual callback boundaries separately.
        private func beginMeasurement(_ name: String) -> String? {
            let now = DispatchTime.now().uptimeNanoseconds
            if let measurementPhase {
                measurements[measurementPhase, default: Measurement()].durationNs += now - measurementStarted
            }
            let previous = measurementPhase
            measurementPhase = name; measurementStarted = now
            measurements[name, default: Measurement()].count += 1
            return previous
        }
        private func endMeasurement(_ previous: String?) {
            let now = DispatchTime.now().uptimeNanoseconds
            if let measurementPhase {
                measurements[measurementPhase, default: Measurement()].durationNs += now - measurementStarted
            }
            measurementPhase = previous; measurementStarted = now
        }
        private func recordMeasurement(_ name: String, _ started: UInt64, _ ended: UInt64, _ outcome: Bool?) {
            measurements[name, default: Measurement()].durationNs += ended - started
            measurements[name, default: Measurement()].count += 1
            if name == "input_dispatch" {
                if outcome == true { dispatchReturns += 1 } else { dispatchThrows += 1 }
            } else if name == "input_to_ack", outcome == true { nativeAckSuccesses += 1 }
        }
        private func measuredCapture(_ frame: Capture) {
            if firstMeasuredCapture == nil { firstMeasuredCapture = frame.sequence }
            lastMeasuredCapture = frame.sequence; measuredCaptures += 1
        }
        private func yieldForSampling() async {
            let previous = beginMeasurement("scheduler_wait")
            defer { endMeasurement(previous) }
            await Task.yield()
        }
        // The second sample must be separated from the first by the Android
        // stability window. The action deadline remains the only bound.
        private func awaitStabilityWindow(since started: UInt64) async throws {
            let previous = beginMeasurement("scheduler_wait")
            defer { endMeasurement(previous) }
            let until = started + Self.targetStabilityWindowMs
            while DispatchTime.now().uptimeNanoseconds < until {
                try check()
                await Task.yield()
            }
        }
        // XCTest's quiescence monitor is the platform signal that an App's
        // presentation has settled, including an animation that has been armed
        // but has not yet produced a frame. It is bounded by the action's
        // original deadline. This is only the admission barrier for pointer
        // input; keyboard/type input has no pointer coordinate to stabilize.
        private func waitForInputPresentation() throws {
            let previous = beginMeasurement("presentation_wait")
            defer { endMeasurement(previous) }
            try check()
            let pointerKinds: Set<String> = ["tap", "longPress", "doubleTap", "swipe", "drag", "pinch", "setChecked", "scrollUntil"]
            guard pointerKinds.contains(request.action.kind) else { return }
            let app = XCUIApplication(bundleIdentifier: request.app)
            let foreground = try executor.session.withIssueOwner(task) {
                try ViloxNativeEvents.foreground(for: app).boolValue
            }
            guard foreground else {
                throw NativeActFailureError.code("APP_NOT_FOREGROUND")
            }
            try check()
            let now = DispatchTime.now().uptimeNanoseconds
            guard now < deadline else { throw NativeActFailureError.code("TIMEOUT") }
            let remaining = Double(deadline - now) / 1_000_000_000
            _ = try executor.session.withIssueOwner(task) {
                try ViloxNativeEvents.waitForQuiescence(for: app, timeout: remaining)
            }
            try check()
        }
        private func emitMeasurements(started: UInt64) {
            var summary: [String: Any] = ["actionId": request.actionId, "sessionId": request.sessionId,
                "sequence": request.sequence, "action": request.action.kind,
                "firstCaptureSeq": firstMeasuredCapture.map { $0 as Any } ?? NSNull(),
                "captureSeq": lastMeasuredCapture.map { $0 as Any } ?? NSNull(), "captureReturnedCount": measuredCaptures,
                "durationNs": DispatchTime.now().uptimeNanoseconds - started,
                "phases": measurements.mapValues { ["durationNs": $0.durationNs, "count": UInt64($0.count)] },
                "dispatchReturnedCount": dispatchReturns, "dispatchThrewCount": dispatchThrows,
                "nativeAckReceivedCount": measurements["input_to_ack"]?.count ?? 0,
                "nativeAckSuccessCount": nativeAckSuccesses, "effect": result.effect,
                "failure": result.failure.map { $0 as Any } ?? NSNull()]
            if request.action.kind == "scrollUntil" { summary["scrollReadPlans"] = scrollReadPlans }
            let data = try! JSONSerialization.data(withJSONObject: summary, options: [.sortedKeys])
            NativeExecutor.logActTiming(String(decoding: data, as: UTF8.self))
        }

        private func emitScrollFrame(_ summary: [String: Any]) {
            // Only fixed tags, input identity and numeric/boolean frame facts enter this object.
            let data = try! JSONSerialization.data(withJSONObject: summary, options: [.sortedKeys])
            NativeExecutor.logScrollFrame(String(decoding: data, as: UTF8.self))
        }

        // MARK: Target-local pixel motion probe
        // iOS accessibility frames read the UIView model layer, which jumps to
        // the animation's end value as soon as an animator starts. Two AX
        // samples therefore look stable while the rendered pixels still move,
        // and XCTest hit-testing uses the same model layer, so a tap on the end
        // position fires the handler early. XCTest's animation monitor may
        // report idle while such an animator runs, so the only honest
        // target-local evidence is the pixels: crop the target core at the
        // first sample and find its best match inside the
        // target rect plus margin at the second sample. Content changes inside a
        // stationary target (video cover, inner spinner) leave the best match at
        // the stationary offset; only real translation moves it.

        private struct CropGeometry {
            let rect: CGRect        // actual, clamped screenshot pixel rect
            let pointsPerPixelX: Double
            let pointsPerPixelY: Double
        }

        private struct PixelCrop {
            let pixels: [UInt8]
            let width: Int
            let height: Int
            let pointsPerCell: Double
            let pointsPerCellY: Double
        }

        private static let pixelProbeMaxDimension = 96

        // Actual crop rect in this screenshot's own pixel grid for the capture
        // bounds expanded by margin logical points. Bounds are physical units of
        // the capture viewport; divide by the transform to get logical points,
        // then multiply by this screenshot's points-per-pixel ratio.
        private static func cropGeometry(_ cgSize: CGSize, frame: Capture,
                                         boundsPhysical: [Int], marginPoints: Double) -> CropGeometry? {
            guard boundsPhysical.count == 4, boundsPhysical[2] > boundsPhysical[0], boundsPhysical[3] > boundsPhysical[1],
                  let logical = frame.viewport["logicalSize"] as? [Int], logical.count == 2, logical[0] > 0, logical[1] > 0,
                  let transform = frame.viewport["transform"] as? [Double], transform.count == 6,
                  transform[0] > 0, transform[3] > 0, cgSize.width > 0, cgSize.height > 0 else { return nil }
            let pointsPerPixelX = Double(logical[0]) / Double(cgSize.width)
            let pointsPerPixelY = Double(logical[1]) / Double(cgSize.height)
            let x0 = Double(boundsPhysical[0]) / transform[0] - marginPoints
            let y0 = Double(boundsPhysical[1]) / transform[3] - marginPoints
            let x1 = Double(boundsPhysical[2]) / transform[0] + marginPoints
            let y1 = Double(boundsPhysical[3]) / transform[3] + marginPoints
            let px0 = max(0, x0 / pointsPerPixelX)
            let py0 = max(0, y0 / pointsPerPixelY)
            let px1 = min(Double(cgSize.width), x1 / pointsPerPixelX)
            let py1 = min(Double(cgSize.height), y1 / pointsPerPixelY)
            guard px1 - px0 >= 6, py1 - py0 >= 6 else { return nil }
            return CropGeometry(rect: CGRect(x: px0, y: py0, width: px1 - px0, height: py1 - py0),
                                pointsPerPixelX: pointsPerPixelX, pointsPerPixelY: pointsPerPixelY)
        }

        // Crop one screenshot region at full resolution into grayscale. The
        // rect is in screenshot pixel coordinates, y-down as UIKit frames are.
        private static func rawGrayscale(_ image: CGImage, rect: CGRect) -> (pixels: [UInt8], width: Int, height: Int, originX: Int, originY: Int)? {
            let x = Int(max(0, rect.minX.rounded(.down)))
            let y = Int(max(0, rect.minY.rounded(.down)))
            let w = Int(min(Double(image.width), rect.maxX.rounded(.up))) - x
            let h = Int(min(Double(image.height), rect.maxY.rounded(.up))) - y
            guard w >= 6, h >= 6, let cropped = image.cropping(to: CGRect(x: x, y: y, width: w, height: h)) else { return nil }
            var pixels = [UInt8](repeating: 0, count: w * h)
            let drawn: Bool = pixels.withUnsafeMutableBytes { buffer in
                guard let base = buffer.baseAddress,
                      let context = CGContext(data: base, width: w, height: h,
                                              bitsPerComponent: 8, bytesPerRow: w,
                                              space: CGColorSpaceCreateDeviceGray(),
                                              bitmapInfo: CGImageAlphaInfo.none.rawValue) else { return false }
                context.interpolationQuality = .none
                context.draw(cropped, in: CGRect(x: 0, y: 0, width: w, height: h))
                return true
            }
            guard drawn else { return nil }
            return (pixels, w, h, x, y)
        }

        // Box-filter downsample by an integer factor shared by both probe
        // bitmaps, so template and search grids stay aligned.
        private static func downsample(_ raw: (pixels: [UInt8], width: Int, height: Int), factor: Int,
                                       pointsPerPixelX: Double, pointsPerPixelY: Double) -> PixelCrop? {
            guard factor >= 1 else { return nil }
            let width = raw.width / factor, height = raw.height / factor
            guard width >= 3, height >= 3, width <= 512, height <= 512 else { return nil }
            var out = [UInt8](repeating: 0, count: width * height)
            for oy in 0..<height {
                for ox in 0..<width {
                    var sum = 0
                    for dy in 0..<factor {
                        let row = (oy * factor + dy) * raw.width
                        for dx in 0..<factor { sum += Int(raw.pixels[row + ox * factor + dx]) }
                    }
                    out[oy * width + ox] = UInt8(sum / (factor * factor))
                }
            }
            return PixelCrop(pixels: out, width: width, height: height,
                             pointsPerCell: pointsPerPixelX * Double(factor),
                             pointsPerCellY: pointsPerPixelY * Double(factor))
        }

        // Normalized cross-correlation of the target-core template inside the
        // target-plus-margin search window. expectedX/expectedY are the actual
        // cell offset of the template rect's origin inside the search rect, so
        // the stationary position is derived from the real crops rather than an
        // assumed margin. Returns the displacement in logical points.
        private static func motionDisplacement(template: PixelCrop, search: PixelCrop,
                                               expectedX: Double, expectedY: Double) -> Double? {
            let tw = template.width, th = template.height
            let sw = search.width, sh = search.height
            guard tw >= 4, th >= 4, sw > tw, sh > th else { return nil }
            let count = tw * th
            var meanT = 0.0
            for v in template.pixels { meanT += Double(v) }
            meanT /= Double(count)
            var varT = 0.0
            for v in template.pixels { let d = Double(v) - meanT; varT += d * d }
            // A flat region (solid colour) carries no positional signal and
            // must never be turned into a false motion claim.
            guard varT > Double(count) * 4 else { return nil }
            var scores = [Double](repeating: -2.0, count: (sw - tw + 1) * (sh - th + 1))
            let scoreW = sw - tw + 1
            var bestScore = -2.0, bestX = 0, bestY = 0
            for oy in 0...(sh - th) {
                for ox in 0...(sw - tw) {
                    var meanS = 0.0
                    for ty in 0..<th {
                        let row = (oy + ty) * sw + ox
                        for tx in 0..<tw { meanS += Double(search.pixels[row + tx]) }
                    }
                    meanS /= Double(count)
                    var covariance = 0.0, varianceS = 0.0
                    for ty in 0..<th {
                        let rowS = (oy + ty) * sw + ox
                        let rowT = ty * tw
                        for tx in 0..<tw {
                            let ds = Double(search.pixels[rowS + tx]) - meanS
                            let dt = Double(template.pixels[rowT + tx]) - meanT
                            covariance += ds * dt
                            varianceS += ds * ds
                        }
                    }
                    guard varianceS > Double(count) * 4 else { continue }
                    let score = covariance / sqrt(varianceS * varT)
                    scores[oy * scoreW + ox] = score
                    if score > bestScore { bestScore = score; bestX = ox; bestY = oy }
                }
            }
            // A weak best match means the template is not actually present in
            // the window (occluded, fully redrawn or transient), so position is
            // unproven and the probe stays silent rather than guessing.
            guard bestScore > 0.45 else { return nil }
            // Parabolic sub-cell refinement on the score surface, so the probe
            // resolves well below one downsampled cell.
            func refine(_ a: Double, _ b: Double, _ c: Double) -> Double {
                let denominator = a - 2 * b + c
                guard abs(denominator) > 1e-9 else { return 0 }
                return max(-0.5, min(0.5, 0.5 * (a - c) / denominator))
            }
            var subX = 0.0, subY = 0.0
            if bestX > 0, bestX + 1 < scoreW {
                subX = refine(scores[bestY * scoreW + bestX - 1], scores[bestY * scoreW + bestX],
                              scores[bestY * scoreW + bestX + 1])
            }
            if bestY > 0, bestY + 1 < (sh - th + 1) {
                subY = refine(scores[(bestY - 1) * scoreW + bestX], scores[bestY * scoreW + bestX],
                              scores[(bestY + 1) * scoreW + bestX])
            }
            let dx = (Double(bestX) + subX - expectedX) * search.pointsPerCell
            let dy = (Double(bestY) + subY - expectedY) * search.pointsPerCellY
            return max(abs(dx), abs(dy))
        }

        private enum PixelVerdict: String {
            case stationary   // painted at the AX frame; safe to admit
            case moving       // rendered target translated away from the AX frame
            case unrendered   // flat AX core is background, not a painted control
            case unproven     // no usable pixel evidence
        }

        // .moving: pixels prove rendered motion at the AX frame (a translated
        //          texture, or a flat core the AX frame does not actually show).
        // .stationary: pixels show the rendered target stationary at the AX frame.
        // .unrendered: the AX core is flat background, so the model layer has
        //          moved ahead of the render; the caller must resample.
        // .unproven: pixel evidence is unavailable; motion remains unproven.
        // A flat target core carries no texture, so template matching cannot
        // locate it. That is exactly the case where the AX frame has already
        // jumped to the animation endpoint while the rendered control is still
        // outside it: the core sampled as the template is blank background, so
        // the probe has no position to match. Compare that core with the 4pt
        // band immediately around the AX frame in the same screenshot: a solid
        // control painted there differs from its surroundings, while background
        // at a model-only endpoint does not.
        private func pixelMotion(frame: Capture, target: Target,
                                 firstShot: CGImage, afterShot: CGImage, trackingMotion: Bool) -> PixelVerdict {
            let bounds = target.bounds
            guard bounds.count == 4,
                  let transform = frame.viewport["transform"] as? [Double], transform.count == 6,
                  transform[0] > 0, transform[3] > 0 else { return .unproven }
            let widthLogical = Double(bounds[2] - bounds[0]) / transform[0]
            let heightLogical = Double(bounds[3] - bounds[1]) / transform[3]
            guard widthLogical >= 4, heightLogical >= 4 else { return .unproven }
            // A moving hit point can travel beyond the ordinary search margin
            // between screenshots. Keep the wider search inside one control.
            let margin = min(widthLogical, heightLogical) / (trackingMotion ? 2 : 4)
            guard margin >= 1.5 else { return .unproven }
            guard let templateGeo = Self.cropGeometry(CGSize(width: firstShot.width, height: firstShot.height),
                                                      frame: frame, boundsPhysical: bounds, marginPoints: 0),
                  let searchGeo = Self.cropGeometry(CGSize(width: afterShot.width, height: afterShot.height),
                                                    frame: frame, boundsPhysical: bounds, marginPoints: margin),
                  let rawSearch = Self.rawGrayscale(afterShot, rect: searchGeo.rect) else { return .unproven }
            // One shared downscale factor keeps both grids identical. The
            // search crop's actual pixel origin defines the sampling phase;
            // the template crop must snap to that same phase or a stationary
            // target reads as a false half-cell displacement. Template and
            // search come from separate screenshots with identical geometry,
            // so the phase relationship is purely a matter of crop origins.
            let factor = max(1, Int((Double(max(rawSearch.width, rawSearch.height)) / Double(Self.pixelProbeMaxDimension)).rounded(.up)))
            let snappedX = Double(rawSearch.originX) + ((templateGeo.rect.minX - Double(rawSearch.originX)) / Double(factor)).rounded() * Double(factor)
            let snappedY = Double(rawSearch.originY) + ((templateGeo.rect.minY - Double(rawSearch.originY)) / Double(factor)).rounded() * Double(factor)
            let templateRect = CGRect(x: snappedX, y: snappedY, width: templateGeo.rect.width, height: templateGeo.rect.height)
            guard let rawTemplate = Self.rawGrayscale(firstShot, rect: templateRect) else { return .unproven }
            // The snap can shift the template crop by up to half a cell; that
            // edge fraction of one wide control is not a content change, while
            // the stationary match position now lands exactly on an integer
            // cell. Re-prove coverage: a clamped template crop no longer
            // represents the target core.
            guard rawTemplate.originX == Int(snappedX), rawTemplate.originY == Int(snappedY),
                  Double(rawTemplate.width) >= templateGeo.rect.width - 1,
                  Double(rawTemplate.height) >= templateGeo.rect.height - 1 else { return .unproven }
            guard let template = Self.downsample((pixels: rawTemplate.pixels, width: rawTemplate.width, height: rawTemplate.height), factor: factor,
                                                 pointsPerPixelX: templateGeo.pointsPerPixelX,
                                                 pointsPerPixelY: templateGeo.pointsPerPixelY),
                  let search = Self.downsample((pixels: rawSearch.pixels, width: rawSearch.width, height: rawSearch.height), factor: factor,
                                               pointsPerPixelX: searchGeo.pointsPerPixelX,
                                               pointsPerPixelY: searchGeo.pointsPerPixelY) else { return .unproven }
            // Stationary position of the template origin inside the search
            // crop, in cells. Derived from the actual (clamped) rects and their
            // own screenshot grids; no assumed margin.
            let expectedX = Double(rawTemplate.originX - rawSearch.originX) / Double(factor)
            let expectedY = Double(rawTemplate.originY - rawSearch.originY) / Double(factor)
            if let displacement = Self.motionDisplacement(template: template, search: search,
                                                          expectedX: expectedX, expectedY: expectedY) {
                return displacement > 1.0 ? .moving : .stationary
            }
            // A textured core that could not be matched is an in-place content
            // change, not a position claim; only a flat core needs this check.
            guard Self.isFlat(template) else { return .unproven }
            guard let painted = Self.paintedFlatCore((pixels: rawTemplate.pixels, width: rawTemplate.width, height: rawTemplate.height),
                                                     rect: templateRect, image: firstShot,
                                                     pointsPerPixelX: templateGeo.pointsPerPixelX,
                                                     pointsPerPixelY: templateGeo.pointsPerPixelY) else { return .unproven }
            return painted ? .stationary : .unrendered
        }

        // A flat core has no positional signal; the same threshold
        // motionDisplacement uses for its template variance.
        private static func isFlat(_ crop: PixelCrop) -> Bool {
            let count = crop.width * crop.height
            guard count > 0 else { return true }
            var mean = 0.0
            for value in crop.pixels { mean += Double(value) }
            mean /= Double(count)
            var variance = 0.0
            for value in crop.pixels { let delta = Double(value) - mean; variance += delta * delta }
            return variance <= Double(count) * 4
        }

        // True when a flat AX core is a surface painted at the AX frame; false
        // when it is background and the model layer has moved ahead of the
        // render. Each side of the 4pt band is sampled independently. A control
        // approaching from one side differs from at most that one side, while a
        // painted control may share its color with one touching neighbour, so
        // all but one sampled side must differ from the core.
        //
        // motionDisplacement treats a core as flat while varT <= count*4, i.e.
        // an RMS deviation of at most 2 gray levels. A mean separation must
        // clear twice that floor (4 gray levels) to be a distinct surface;
        // smaller differences stay background variation.
        private static func paintedFlatCore(_ core: (pixels: [UInt8], width: Int, height: Int),
                                            rect: CGRect, image: CGImage,
                                            pointsPerPixelX: Double, pointsPerPixelY: Double) -> Bool? {
            guard !core.pixels.isEmpty else { return nil }
            func mean(_ pixels: [UInt8]) -> Double {
                var sum = 0.0
                for value in pixels { sum += Double(value) }
                return sum / Double(pixels.count)
            }
            let coreMean = mean(core.pixels)
            let x0 = Int(max(0, rect.minX.rounded(.down))), y0 = Int(max(0, rect.minY.rounded(.down)))
            let x1 = x0 + core.width, y1 = y0 + core.height
            let bandX = max(6, Int((4.0 / pointsPerPixelX).rounded(.up)))
            let bandY = max(6, Int((4.0 / pointsPerPixelY).rounded(.up)))
            let sides = [
                CGRect(x: x0 - bandX, y: y0, width: bandX, height: y1 - y0),
                CGRect(x: x1, y: y0, width: bandX, height: y1 - y0),
                CGRect(x: x0, y: y0 - bandY, width: x1 - x0, height: bandY),
                CGRect(x: x0, y: y1, width: x1 - x0, height: bandY),
            ]
            var compared = 0, distinct = 0
            for side in sides {
                guard let band = Self.rawGrayscale(image, rect: side) else { continue }
                compared += 1
                if abs(mean(band.pixels) - coreMean) > 4.0 { distinct += 1 }
            }
            guard compared > 0 else { return nil }
            return distinct >= max(1, compared - 1)
        }

        init(_ executor: NativeExecutor, _ request: NativeActRequest, _ task: ExecutionSession.Task, started: UInt64) {

            self.executor = executor; self.request = request; self.task = task
            let budget = UInt64(clamping: request.timeoutMs).multipliedReportingOverflow(by: 1_000_000)
            let end = started.addingReportingOverflow(budget.partialValue)
            deadline = budget.overflow || end.overflow ? UInt64.max : end.partialValue
            result = NativeActResult(actionId: request.actionId, sessionId: request.sessionId, effect: "not_applied",
                                     timing: NativeActTiming(resolve: 0, wait: 0, act: 0, verify: 0))
            stageStarted = started
        }
        private func check() throws {
            if executor.session.hasIssue(task) {
                throw NativeActFailureError.code("INJECTION_UNCONFIRMED")
            }
            do { try executor.session.checkActive(task) }
            catch { throw NativeActFailureError.code("CANCELLED") }
            guard DispatchTime.now().uptimeNanoseconds < deadline else { throw NativeActFailureError.code("TIMEOUT") }
        }
        private func phase(_ next: String) {
            let now = DispatchTime.now().uptimeNanoseconds
            let elapsed = Int64(clamping: (now - stageStarted) / 1_000_000)
            switch stage {
            case "resolve": result.timing.resolve += elapsed
            case "wait": result.timing.wait += elapsed
            case "act": result.timing.act += elapsed
            default: result.timing.verify += elapsed
            }
            stage = next; stageStarted = now
        }
        private func object(_ selector: Selector) throws -> [String: Any] { try jsonObject(JSONEncoder().encode(selector)) }
        private func selectors() throws -> [[String: Any]] {
            try [request.target?.selector, request.action.to?.selector, request.action.until, request.verify?.selector]
                .compactMap { try $0.map(object) }
        }
        private func fields(_ selector: Selector?) throws -> [String] {
            guard let selector else { return [] }
            let names: Set<String> = ["id", "text", "class", "typeName", "package", "role", "label", "placeholder", "hint", "enabled", "visible", "clickable", "checked", "focused", "scrollable", "selected", "editable"]
            var result = Set<String>()
            func visit(_ value: Any) {
                if let object = value as? [String: Any] {
                    result.formUnion(object.keys.filter { names.contains($0) })
                    for (key, child) in object { if key == "hasText" || key == "hasNotText" { result.insert("text") }; visit(child) }
                } else if let array = value as? [Any] { for child in array { visit(child) } }
            }
            visit(try object(selector))
            if request.action.kind == "setChecked" { result.insert("checked") }
            if request.action.kind == "scrollUntil" && request.target == nil { result.insert("scrollable") }
            return Array(result)
        }
        private func sample() throws -> Capture {
            let previous = beginMeasurement("sample")
            defer { endMeasurement(previous) }
            try check()
            let previousTrace = Thread.current.threadDictionary["ViloxExecutionTrace"]
            let previousReadPlans = Thread.current.threadDictionary["ViloxScrollReadPlans"]
            Thread.current.threadDictionary["ViloxExecutionTrace"] = request.actionId
            if request.action.kind == "scrollUntil" {
                // Native acquisition is synchronous. Bind only this sample;
                // an asynchronous input wait cannot leak counters to a peer read.
                Thread.current.threadDictionary["ViloxScrollReadPlans"] = scrollReadPlans
            }
            defer {
                if let previousTrace { Thread.current.threadDictionary["ViloxExecutionTrace"] = previousTrace }
                else { Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace") }
                if let previousReadPlans { Thread.current.threadDictionary["ViloxScrollReadPlans"] = previousReadPlans }
                else { Thread.current.threadDictionary.removeObject(forKey: "ViloxScrollReadPlans") }
            }
            let frame: Capture
            do {
                var requested = NativeTargetValidation.requiredFields([]).subtracting(["clickable"])
                for selector in [request.target?.selector, request.action.to?.selector, request.action.until, request.verify?.selector] {
                    requested.formUnion(try fields(selector))
                }
                if request.capture == "afterTreeDiff" {
                    let expensive: Set<String> = requested.contains("clickable") ? ["clickable"] : []
                    frame = try executor.capture(request.app, projection: "tree", observationFields: expensive,
                                                 measureInputTransition: needsInputTransition).0
                } else {
                    if request.verify?.kind == "valueEquals" { requested.insert("text") }
                    if request.action.kind == "type" || request.action.kind == "key" && request.target?.selector != nil { requested.insert("focused") }
                    if request.action.kind == "scrollUntil" { requested.formUnion(Self.scrollContentFields) }
                    if needsInputTransition { requested.insert("focused") }
                    let bindingPlan: (([[String: Any]], [[String: Any]]) throws -> IndexSet)? = { tree, nodes in
                        try self.actionBindingIndices(tree, nodes: nodes)
                    }
                    let visibilityPlan: (([[String: Any]], [[String: Any]]) throws -> [String: Any])? = request.action.kind == "scrollUntil" ? { tree, nodes in
                        try self.scrollVisibilityPlan(tree, nodes: nodes)
                    } : nil
                    frame = try executor.capture(request.app, projection: "tree", fields: requested,
                        measureInputTransition: needsInputTransition, bindingPlan: bindingPlan, visibilityPlan: visibilityPlan).0
                }
            }
            catch { try check(); throw error }
            measuredCapture(frame)
            try check()
            guard frame.app == request.app, frame.treeComplete else { throw NativeActFailureError.code("APP_NOT_FOREGROUND") }
            return frame
        }
        // A changed read rejects that candidate, not the authored action.
        // Reacquire only before admission under this action's original deadline;
        // SDK unavailability and all post-dispatch outcomes retain their errors.
        private func admissionSample() async throws -> Capture {
            while true {
                do { return try sample() }
                catch NativeObservationFailure.captureChanged {
                    try check()
                    await yieldForSampling()
                }
            }
        }
        private func matches(_ frame: Capture, _ selector: Selector) throws -> [Int] {
            try matches(frame.tree, nodes: frame.nodes, selector)
        }
        private func matches(_ tree: [[String: Any]], nodes: [[String: Any]], _ selector: Selector) throws -> [Int] {
            let previous = beginMeasurement("predicate")
            defer { endMeasurement(previous) }
            let found = try NativeSelector(tree: tree, current: check).resolve(object(selector))
            let ids = Set(found.compactMap { $0["nodeId"] as? String })
            return nodes.indices.filter { ids.contains(nodes[$0]["nodeId"] as? String ?? "") }
        }
        private func emptyNativeList(_ frame: Capture, _ target: Target?) throws -> Bool {
            guard let index = target?.index,
                  [XCUIElement.ElementType.table, .collectionView].map({ String($0.rawValue) })
                    .contains(frame.nodes[index]["class"] as? String ?? "") else { return false }
            let id = frame.nodes[index]["nodeId"] as! String
            func findEmpty(_ nodes: [[String: Any]]) throws -> Bool {
                for node in nodes {
                    try check()
                    let children = node["children"] as! [[String: Any]]
                    if node["nodeId"] as! String == id {
                        // Native list decoration can exist before its data rows.
                        // Count actual SDK cells in this complete captured subtree;
                        // wrapper children alone cannot admit the first gesture.
                        var classes: [String: Int] = [:]
                        var cellCount = 0
                        func inventory(_ descendants: [[String: Any]]) throws {
                            for child in descendants {
                                try check()
                                let type = child["class"] as! String
                                classes[type, default: 0] += 1
                                if type == String(XCUIElement.ElementType.cell.rawValue) { cellCount += 1 }
                                try inventory(child["children"] as! [[String: Any]])
                            }
                        }
                        try inventory(children)
                        if Self.scrollProgressDiagnostics {
                            let summary: [String: Any] = ["event": "scroll_list_admission",
                                "actionId": request.actionId, "sessionId": request.sessionId,
                                "sequence": request.sequence, "captureSeq": frame.sequence,
                                "containerClass": node["class"]!, "containerBounds": node["bounds"]!,
                                "descendantClasses": classes, "cellCount": cellCount,
                                "inputCount": scrollInputsCompleted,
                                "decision": cellCount == 0 ? "observe_empty_native_list" : "admit_nonempty_native_list"]
                            let data = try jsonBytes(summary)
                            NativeExecutor.inputLog.notice("event=scroll_list_admission data=\(String(decoding: data, as: UTF8.self), privacy: .public)")
                        }
                        return cellCount == 0
                    }
                    if try findEmpty(children) { return true }
                }
                return false
            }
            return try findEmpty(frame.tree)
        }
        private func implicitScrollRegion(_ frame: Capture, until: Selector) throws -> Int {
            try implicitScrollRegion(frame.tree, nodes: frame.nodes, until: until)
        }
        private func implicitScrollRegion(_ tree: [[String: Any]], nodes: [[String: Any]], until: Selector) throws -> Int {
            // SDK classes are complete structural facts. Generic views retain
            // unknown scrollability and require an explicit authored region.
            let classes = [XCUIElement.ElementType.scrollView, .table, .collectionView].map { String($0.rawValue) }
            let containers: Selector = .object(["kind": .string("or"),
                "locators": .array(classes.map { .object(["class": .string($0)]) })])
            let inventory = try matches(tree, nodes: nodes, containers)
            let scroll = Set(inventory)
            let indices = Dictionary(uniqueKeysWithValues: nodes.indices.map { (nodes[$0]["nodeId"] as! String, $0) })
            var parents = Array(repeating: -1, count: nodes.count)
            func visit(_ nodes: [[String: Any]], parent: Int) throws {
                for node in nodes {
                    try check()
                    let index = indices[node["nodeId"] as! String]!
                    parents[index] = parent
                    try visit(node["children"] as! [[String: Any]], parent: index)
                }
            }
            try visit(tree, parent: -1)
            func nearestAncestor(_ index: Int) throws -> Int? {
                var parent = parents[index]
                while parent >= 0 {
                    try check()
                    if scroll.contains(parent) { return parent }
                    parent = parents[parent]
                }
                return nil
            }
            func below(_ index: Int, _ ancestor: Int) throws -> Bool {
                var parent = parents[index]
                while parent >= 0 {
                    try check()
                    if parent == ancestor { return true }
                    parent = parents[parent]
                }
                return false
            }
            func outermost(_ domain: [Int]) throws -> [Int] {
                let selected = Set(domain)
                return try domain.filter { index in
                    var parent = parents[index]
                    while parent >= 0 {
                        try check()
                        if selected.contains(parent) { return false }
                        parent = parents[parent]
                    }
                    return true
                }
            }
            let regions: [Int]
            if case .object(let expression) = until, expression["kind"] == .string("descendant"), let scope = expression["ancestor"] {
                // Explicit scope wins over a target materialized inside both
                // an inner and an outer container.
                let anchors = try matches(tree, nodes: nodes, scope)
                guard anchors.count == 1 else { throw NativeActFailureError.code(anchors.isEmpty ? "TARGET_NOT_FOUND" : "AMBIGUOUS") }
                let anchor = anchors[0]
                if scroll.contains(anchor) { regions = [anchor] }
                else {
                    let children = try inventory.filter { try below($0, anchor) }
                    if children.isEmpty { regions = try nearestAncestor(anchor).map { [$0] } ?? [] }
                    else { regions = try outermost(children) }
                }
            } else {
                let found = try matches(tree, nodes: nodes, until)
                guard found.count <= 1 else { throw NativeActFailureError.code("AMBIGUOUS") }
                if let target = found.first { regions = try nearestAncestor(target).map { [$0] } ?? [] }
                else { regions = try outermost(inventory) }
            }
            guard regions.count == 1 else { throw NativeActFailureError.code(regions.isEmpty ? "TARGET_REQUIRED" : "AMBIGUOUS") }
            return regions[0]
        }
        private func scrollVisibilityPlan(_ tree: [[String: Any]], nodes: [[String: Any]]) throws -> [String: Any] {
            // Resolve every selector over the complete global standard tree.
            // Visibility-dependent selection needs the complete V plan instead.
            for selector in try selectors() {
                let plan = NativeSelector.readPlan(selector)
                if plan.requiresHostEvaluation { return ["scope": "app", "reason": "selector_host_evaluation"] }
                if !plan.nativeFields.isDisjoint(with: ["visible", "clickable"]) {
                    return ["scope": "app", "reason": "selector_visibility_dependency"]
                }
            }
            let bindings = try scrollBindingIndices(tree, nodes: nodes)
            guard bindings.count == 1, let region = bindings.first, request.action.until != nil else {
                return ["scope": "app", "reason": "region_unresolved"]
            }
            var predicates = IndexSet()
            do {
                for selector in [request.target?.selector, request.action.to?.selector, request.action.until, request.verify?.selector].compactMap({ $0 }) {
                    predicates.formUnion(IndexSet(try matches(tree, nodes: nodes, selector)))
                }
            } catch let failure as NativeActFailureError where failure.code == "TARGET_FACT_UNAVAILABLE" {
                // The standard domain cannot decide this selector. Choose its
                // complete acquisition before requesting any scoped V source.
                return ["scope": "app", "reason": "predicate_unavailable"]
            }
            // Until and optional verification may resolve outside the gesture
            // region. Their complete ancestor visibility must be in this read.
            return ["scope": "scroll", "region": region, "predicateMatches": predicates]
        }
        private func scrollBindingIndices(_ tree: [[String: Any]], nodes: [[String: Any]]) throws -> IndexSet {
            let selected: Result<Int, NativeActFailureError>
            do {
                if let selector = request.target?.selector {
                    let found = try matches(tree, nodes: nodes, selector)
                    guard found.count == 1 else {
                        throw NativeActFailureError.code(found.isEmpty ? "TARGET_NOT_FOUND" : "AMBIGUOUS")
                    }
                    selected = .success(found[0])
                } else {
                    guard let until = request.action.until else { throw NativeActFailureError.code("INVALID_REQUEST") }
                    selected = .success(try implicitScrollRegion(tree, nodes: nodes, until: until))
                }
            } catch let failure as NativeActFailureError where ["TARGET_NOT_FOUND", "AMBIGUOUS", "TARGET_REQUIRED", "TARGET_FACT_UNAVAILABLE"].contains(failure.code) {
                // A satisfied until predicate needs no gesture region. Preserve
                // region selection for admission on these same frozen facts
                // only if input is needed; an unknown region gains no binding.
                selected = .failure(failure)
            }
            switch selected {
            case .success(let index): return IndexSet(integer: index)
            case .failure(let failure):
                NativeExecutor.inputLog.notice("event=scroll_binding_plan requestId=\(self.request.actionId, privacy: .public) decision=unbound reason=\(failure.code, privacy: .public)")
                return IndexSet()
            }
        }
        private func actionBindingIndices(_ tree: [[String: Any]], nodes: [[String: Any]]) throws -> IndexSet {
            if request.action.kind == "scrollUntil" { return try scrollBindingIndices(tree, nodes: nodes) }
            // Bind all possible occurrences, including uncertain matches. The final
            // resolver still checks uniqueness and actionability on this frame.
            let predicates = try selectors()
            if predicates.isEmpty || predicates.contains(where: { NativeSelector.readPlan($0).requiresHostEvaluation }) {
                return IndexSet(integersIn: nodes.indices)
            }
            let evaluator = try NativeSelector(tree: tree, current: check)
            var candidates = Set<String>()
            for predicate in predicates {
                for match in try evaluator.potentialMatches(predicate) {
                    guard let id = match.node["nodeId"] as? String else { throw NativeObservationFailure.nodeInvalid }
                    candidates.insert(id)
                }
            }
            return IndexSet(nodes.indices.filter { candidates.contains(nodes[$0]["nodeId"] as? String ?? "") })
        }
        private func untilVisible(_ frame: Capture, _ selector: Selector) throws -> Bool {
            let previous = beginMeasurement("predicate")
            defer { endMeasurement(previous) }
            var summary: [String: Any] = ["event": "scroll_until_frame", "phase": "predicate",
                "actionId": request.actionId, "sessionId": request.sessionId, "sequence": request.sequence,
                "captureSeq": frame.sequence, "timeMs": DispatchTime.now().uptimeNanoseconds / 1_000_000,
                "viewport": frame.viewport["physicalSize"] ?? NSNull(), "decision": "error",
                "regionMatchCount": NSNull(), "untilMatchCount": NSNull(), "nativeVisible": NSNull(),
                "ancestorClip": NSNull(), "effectiveRect": NSNull(), "clipEvaluated": false,
                "keyboardKnown": frame.keyboardVisible != nil, "keyboardVisible": frame.keyboardVisible.map { $0 as Any } ?? NSNull(),
                "keyboardRects": NSNull(), "inputBatchCount": scrollInputBatches, "inputCount": scrollInputsCompleted,
                "inputCountBasis": "completed_native_records"]
            if let visible = frame.keyboardVisible {
                if !visible { summary["keyboardRects"] = [[Int]]() }
                else {
                    let keyboards = frame.nodes.filter(Self.isVisibleInputSurface)
                    let rectangles = keyboards.compactMap { node -> [Int]? in
                        guard Set(node["unavailableFields"] as? [String] ?? []).isDisjoint(with: ["visible", "bounds"]),
                              let bounds = node["bounds"] as? [Int], bounds.count == 4 else { return nil }
                        return bounds
                    }
                    if !keyboards.isEmpty && rectangles.count == keyboards.count { summary["keyboardRects"] = rectangles }
                }
            }
            defer { lastScrollFrame = summary; emitScrollFrame(summary) }
            if request.target != nil && request.target?.selector == nil { throw NativeActFailureError.code("TARGET_REQUIRED") }
            let scoped: Selector
            if let container = request.target?.selector {
                scoped = .object(["kind": .string("descendant"), "ancestor": container, "locator": selector])
            } else { scoped = selector }
            if let container = request.target?.selector {
                let regions = try matches(frame, container)
                summary["regionMatchCount"] = regions.count
                guard regions.count <= 1 else { throw NativeActFailureError.code("AMBIGUOUS") }
                if regions.isEmpty { summary["decision"] = "continue"; return false }
            }
            let found = try matches(frame, scoped)
            summary["untilMatchCount"] = found.count
            guard found.count <= 1 else { throw NativeActFailureError.code("AMBIGUOUS") }
            guard let index = found.first else { summary["decision"] = "continue"; return false }
            guard let visible = frame.nodes[index]["visible"] as? Bool,
                  !(frame.nodes[index]["unavailableFields"] as? [String] ?? []).contains("visible") else {
                throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
            }
            summary["nativeVisible"] = visible
            summary["clipEvaluated"] = true
            do {
                let effective = try clipped(frame, index, requireEnabled: false, includeKeyboard: false,
                                            diagnostic: { summary["ancestorClip"] = $0 })
                summary["effectiveRect"] = effective
                guard visible else { summary["decision"] = "continue"; return false }
                guard !occludedByInputSystem(frame, effective) else {
                    summary["decision"] = "continue"; return false
                }
                if let pending = upwardInputTransitionRect(frame), Self.intersects(effective, pending) {
                    summary["inputTransitionRect"] = pending
                    summary["decision"] = "continue"; return false
                }
                summary["decision"] = "satisfied"; return true
            }
            catch let error as NativeActFailureError where error.code == "TARGET_NOT_VISIBLE" {
                summary["decision"] = "continue"
                summary["clipRejected"] = true
                return false
            }
        }
        // A search predicate can lie below the visible scroll region while the
        // input system covers its native frame. The keyboard's rectangular
        // content includes the assistant bar, which is not a descendant of the
        // keyboard element itself. Keep scroll visibility in the scroll
        // coordinate system and compare against that real input surface.
        private static func isVisibleInputSurface(_ node: [String: Any]) -> Bool {
            guard node["visible"] as? Bool == true else { return false }
            return node["class"] as? String == String(XCUIElement.ElementType.keyboard.rawValue) ||
                node["id"] as? String == "SystemInputAssistantView"
        }

        private func occludedByInputSystem(_ frame: Capture, _ effective: [Int]) -> Bool {
            frame.nodes.contains { node in
                guard Self.isVisibleInputSurface(node),
                      let bounds = node["bounds"] as? [Int], bounds.count == 4,
                      Set(node["unavailableFields"] as? [String] ?? []).isDisjoint(with: ["visible", "bounds"]) else { return false }
                return Self.intersects(effective, bounds)
            }
        }
        private func reference(_ frame: Capture, _ index: Int) -> String {
            reference(frame, index, path: paths(frame)[frame.nodes[index]["nodeId"] as! String]!)
        }
        private func scrollProgress(_ frame: Capture, _ target: Target?) throws -> ScrollProgress? {
            scrollProjectionCapture = frame.sequence
            scrollProjectionRejection = "available"
            func unavailable(_ reason: String) -> ScrollProgress? { scrollProjectionRejection = reason; return nil }
            guard let selected = target?.index else { return unavailable("region_binding_unavailable") }
            guard let size = frame.viewport["physicalSize"] as? [Int] else { return unavailable("viewport_unavailable") }
            guard let keyboardVisible = frame.keyboardVisible else { return unavailable("keyboard_state_unavailable") }
            guard frame.targets[selected] != nil else { return unavailable("region_binding_unavailable") }
            let indices = Dictionary(uniqueKeysWithValues: frame.nodes.indices.map { (frame.nodes[$0]["nodeId"] as! String, $0) })
            let selectedID = frame.nodes[selected]["nodeId"] as! String
            var ancestry: [[String: Any]] = []
            func find(_ nodes: [[String: Any]]) throws -> Bool {
                for node in nodes {
                    try check()
                    ancestry.append(node)
                    if node["nodeId"] as? String == selectedID { return true }
                    if try find(node["children"] as! [[String: Any]]) { return true }
                    ancestry.removeLast()
                }
                return false
            }
            guard try find(frame.tree) else { return unavailable("region_ancestry_unavailable") }
            func bounds(_ node: [String: Any]) -> [Int]? {
                guard !(node["unavailableFields"] as? [String] ?? []).contains("bounds"),
                      let box = node["bounds"] as? [Int], box.count == 4 else { return nil }
                return box
            }
            func intersect(_ first: [Int], _ second: [Int]) -> [Int] {
                [max(first[0], second[0]), max(first[1], second[1]), min(first[2], second[2]), min(first[3], second[3])]
            }
            func valid(_ box: [Int]) -> Bool { box[0] < box[2] && box[1] < box[3] }
            var clip = [0, 0, size[0], size[1]], owners: [[String: Any]] = []
            for node in ancestry {
                try check()
                guard let box = bounds(node), let visible = node["visible"] as? Bool,
                      let enabled = node["enabled"] as? Bool,
                      Set(node["unavailableFields"] as? [String] ?? []).isDisjoint(with: ["visible", "enabled"]) else { return unavailable("owner_facts_unavailable") }
                clip = intersect(clip, box)
                guard valid(clip) else { return unavailable("owner_clip_empty") }
                let index = indices[node["nodeId"] as! String]!
                owners.append(["identity": frame.nativeIdentities[index], "bounds": box, "visible": visible, "enabled": enabled])
            }
            let ancestorIDs = Set(ancestry.map { $0["nodeId"] as! String })
            var keyboardRects: [[Int]] = []
            if keyboardVisible {
                let keyboards = frame.nodes.filter(Self.isVisibleInputSurface)
                guard !keyboards.isEmpty else { return unavailable("keyboard_nodes_unavailable") }
                for keyboard in keyboards where !ancestorIDs.contains(keyboard["nodeId"] as! String) {
                    guard let box = bounds(keyboard),
                          !(keyboard["unavailableFields"] as? [String] ?? []).contains("visible") else { return unavailable("keyboard_geometry_unavailable") }
                    keyboardRects.append(box)
                }
                keyboardRects.sort { $0.lexicographicallyPrecedes($1) }
            }
            let scope = try jsonBytes([frame.sessionId, frame.app, frame.orientation, frame.viewport,
                owners, clip, keyboardVisible, keyboardRects] as [Any])
            let fields: Set<String> = ["id", "class", "package", "text", "label", "placeholder", "hint", "role", "enabled",
                "clickable", "checked", "selected", "focused", "scrollable", "editable", "inputProtection"]
            var facts = Set<Data>()
            var identities = Set<Data>(), geometries = Set<Data>(), content = Set<Data>()
            func collect(_ node: [String: Any], _ parent: [Int]) throws -> Bool {
                try check()
                guard let box = bounds(node), let visible = node["visible"] as? Bool,
                      !(node["unavailableFields"] as? [String] ?? []).contains("visible") else {
                    scrollProjectionRejection = "descendant_geometry_or_visibility_unavailable"; return false
                }
                let clipped = intersect(parent, box)
                if !valid(clipped) { return true }
                if visible {
                    var visibleRects = [clipped]
                    for cut in keyboardRects {
                        visibleRects = visibleRects.flatMap { region -> [[Int]] in
                            let overlap = intersect(region, cut)
                            if !valid(overlap) { return [region] }
                            return [[region[0], region[1], region[2], overlap[1]], [region[0], overlap[3], region[2], region[3]],
                                [region[0], overlap[1], overlap[0], overlap[3]], [overlap[2], overlap[1], region[2], overlap[3]]].filter(valid)
                        }
                    }
                    if !visibleRects.isEmpty {
                        let unknown = Set(node["unavailableFields"] as? [String] ?? [])
                        let values = node.filter { fields.contains($0.key) && !unknown.contains($0.key) }
                        let index = indices[node["nodeId"] as! String]!
                        let rectangles = visibleRects.sorted { $0.lexicographicallyPrecedes($1) }
                        facts.insert(try jsonBytes(["identity": frame.nativeIdentities[index],
                            "bounds": rectangles, "fields": values]))
                        if Self.scrollProgressDiagnostics {
                            identities.insert(Data(frame.nativeIdentities[index].utf8))
                            geometries.insert(try jsonBytes(rectangles))
                            content.insert(try jsonBytes(["bounds": rectangles, "fields": values]))
                        }
                    }
                }
                for child in node["children"] as! [[String: Any]] {
                    if try !collect(child, clipped) { return false }
                }
                return true
            }
            guard let root = ancestry.last else { return unavailable("region_ancestry_unavailable") }
            guard try collect(root, clip) else { return nil }
            guard !facts.isEmpty else { return unavailable("visible_facts_empty") }
            var diagnostic: [String: Any] = [:]
            if Self.scrollProgressDiagnostics {
                diagnostic = ["scopeHash": progressHash(scope), "factHash": progressSetHash(facts),
                    "ownerIdentityHash": progressHash(try jsonBytes(owners.map { $0["identity"]! })),
                    "rootIdentityHash": progressHash(Data((owners.first!["identity"] as! String).utf8)),
                    "regionIdentityHash": progressHash(Data((owners.last!["identity"] as! String).utf8)),
                    "ownerGeometryHash": progressHash(try jsonBytes(owners.map { $0.filter { $0.key != "identity" } })),
                    "contextHash": progressHash(try jsonBytes([frame.sessionId, frame.app, frame.orientation, frame.viewport] as [Any])),
                    "regionClipHash": progressHash(try jsonBytes(clip)),
                    "keyboardHash": progressHash(try jsonBytes([keyboardVisible, keyboardRects] as [Any])),
                    "identityHash": progressSetHash(identities), "geometryHash": progressSetHash(geometries),
                    "contentHash": progressSetHash(content), "factCount": facts.count, "ownerCount": owners.count]
            }
            return ScrollProgress(scope: scope, facts: facts, diagnostic: diagnostic)
        }
        private func progressHash(_ data: Data) -> String {
            SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
        }
        private func progressSetHash(_ values: Set<Data>) -> String {
            progressHash(Data(values.map(progressHash).sorted().joined().utf8))
        }
        private func logScrollProgress(_ round: Int64, _ before: ScrollProgress?, _ current: ScrollProgress?,
                                       previousRejection: String, noNewFacts: Int, newFactCount: Int?,
                                       seenBefore: Int, seenAfter: Int) {
            guard Self.scrollProgressDiagnostics else { return }
            let comparable = before != nil && current != nil && before!.scope == current!.scope
            let previousFrameAdded = before.flatMap { old in current.map { $0.facts.subtracting(old.facts).count } }
            let reason = current == nil ? scrollProjectionRejection : before == nil ? "previous_projection_unavailable" :
                !comparable ? "scope_changed" : newFactCount == 0 ? "no_new_facts" : "new_observed_facts"
            let summary: [String: Any] = ["event": "scroll_progress", "actionId": request.actionId,
                "sessionId": request.sessionId, "sequence": request.sequence, "round": round,
                "captureSeq": scrollProjectionCapture, "inputBatchCount": scrollInputBatches, "inputCount": scrollInputsCompleted,
                "comparable": comparable, "reason": reason, "previousProjection": previousRejection,
                "progressBasis": "action_scope_seen_facts", "seenFactCountBefore": seenBefore, "seenFactCountAfter": seenAfter,
                "newFactCount": newFactCount.map { $0 as Any } ?? NSNull(), "stableCount": noNewFacts,
                "previousFrameNewFactCount": previousFrameAdded.map { $0 as Any } ?? NSNull(),
                "previous": before?.diagnostic ?? [:], "current": current?.diagnostic ?? [:]]
            let bytes = try! JSONSerialization.data(withJSONObject: summary, options: [.sortedKeys])
            NativeExecutor.logScrollProgress(String(decoding: bytes, as: UTF8.self))
        }
        private func reference(_ frame: Capture, _ index: Int, path: String) -> String {
            executor.session.id + ":" + SHA256.hash(data: Data(frame.nativeIdentities[index].utf8)).map { String(format: "%02x", $0) }.joined() + ":" + path
        }
        private func paths(_ frame: Capture) -> [String: String] {
            var result: [String: String] = [:]
            func visit(_ nodes: [[String: Any]], _ prefix: String) {
                for (index, node) in nodes.enumerated() {
                    let path = prefix + String(index)
                    result[node["nodeId"] as! String] = path
                    visit(node["children"] as! [[String: Any]], path + ".")
                }
            }
            visit(frame.tree, "")
            return result
        }
        private func info(_ frame: Capture, _ target: Target) -> NativeActTargetInfo {
            let previous = beginMeasurement("target_guard")
            defer { endMeasurement(previous) }
            return NativeActTargetInfo(bounds: target.bounds.map(Int64.init), matchCount: target.index == nil ? 0 : 1,
                                nodeRef: target.index.map { reference(frame, $0) }, point: target.point)
        }
        private func nodePath(_ frame: Capture, _ index: Int) throws -> [[String: Any]] {
            let id = frame.nodes[index]["nodeId"] as? String
            var path: [[String: Any]] = []
            func find(_ nodes: [[String: Any]], _ parents: [[String: Any]]) -> Bool {
                for node in nodes {
                    let current = parents + [node]
                    if node["nodeId"] as? String == id { path = current; return true }
                    if find(node["children"] as? [[String: Any]] ?? [], current) { return true }
                }
                return false
            }
            guard find(frame.tree, []) else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            return path
        }

        private func clipped(_ frame: Capture, _ index: Int, requireEnabled: Bool = true, includeKeyboard: Bool = true,
                             point: [Double]? = nil, path resolvedPath: [[String: Any]]? = nil,
                             diagnostic: (([Int]) -> Void)? = nil) throws -> [Int] {
            func subtract(_ region: [Int], cut: [Int]) -> [[Int]] {
                let overlap = [max(region[0], cut[0]), max(region[1], cut[1]), min(region[2], cut[2]), min(region[3], cut[3])]
                if overlap[0] >= overlap[2] || overlap[1] >= overlap[3] { return [region] }
                return [[region[0], region[1], region[2], overlap[1]], [region[0], overlap[3], region[2], region[3]],
                        [region[0], overlap[1], overlap[0], overlap[3]], [overlap[2], overlap[1], region[2], overlap[3]]]
                    .filter { $0[0] < $0[2] && $0[1] < $0[3] }
            }
            guard let size = frame.viewport["physicalSize"] as? [Int] else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            let path = try resolvedPath ?? nodePath(frame, index)
            var box = [0, 0, size[0], size[1]]
            for node in path {
                try check()
                if requireEnabled && node["enabled"] as? Bool != true { throw NativeActFailureError.code("TARGET_NOT_ENABLED") }
                guard let bounds = node["bounds"] as? [Int], bounds.count == 4,
                      !(node["unavailableFields"] as? [String] ?? []).contains("bounds") else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                box = [max(box[0], bounds[0]), max(box[1], bounds[1]), min(box[2], bounds[2]), min(box[3], bounds[3])]
            }
            diagnostic?(box)
            guard box[0] < box[2], box[1] < box[3] else { throw NativeActFailureError.code("TARGET_NOT_VISIBLE") }
            var regions = [box]
            if includeKeyboard && frame.keyboardVisible == true {
                // AX frames can extend behind the keyboard. A container hit
                // point proves one reachable location, not that whole frame.
                let keyboards = frame.nodes.filter(Self.isVisibleInputSurface)
                guard !keyboards.isEmpty else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                for keyboard in keyboards where !path.contains(where: { $0["nodeId"] as? String == keyboard["nodeId"] as? String }) {
                    guard let cut = keyboard["bounds"] as? [Int], cut.count == 4,
                          Set(keyboard["unavailableFields"] as? [String] ?? []).isDisjoint(with: ["visible", "bounds"]) else {
                        throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
                    }
                    regions = regions.flatMap { subtract($0, cut: cut) }
                }
            }
            if includeKeyboard, let pending = upwardInputTransitionRect(frame) {
                regions = regions.flatMap { subtract($0, cut: pending) }
            }
            guard !regions.isEmpty else { throw NativeActFailureError.code("TARGET_NOT_VISIBLE") }
            if let point {
                guard let region = regions.first(where: { point[0] >= Double($0[0]) && point[0] < Double($0[2]) && point[1] >= Double($0[1]) && point[1] < Double($0[3]) }) else {
                    throw NativeActFailureError.code("TARGET_COVERED")
                }
                return region
            }
            return regions.max { ($0[2] - $0[0]) * ($0[3] - $0[1]) < ($1[2] - $1[0]) * ($1[3] - $1[1]) }!
        }
        private func resolve(_ frame: inout Capture, _ spec: NativeActTarget, requiresInput: Bool = true,
                             identity: NativeActTargetIdentity? = nil) throws -> Target {
            let previous = beginMeasurement("target_guard")
            defer { endMeasurement(previous) }
            if let point = spec.point {
                _ = try executor.logicalPoint(point, frame)
                return Target(index: nil, bounds: [Int(floor(point[0])), Int(floor(point[1])), Int(floor(point[0])) + 1, Int(floor(point[1])) + 1], point: point, node: nil)
            }
            guard let selector = spec.selector else { throw NativeActFailureError.code("TARGET_REQUIRED") }
            let found = try matches(frame, selector)
            guard found.count == 1 else {
                result.target = NativeActTargetInfo(bounds: [0, 0, 0, 0], matchCount: Int64(found.count))
                if found.count > 1 {
                    result.candidates = found.prefix(16).map { index in
                        let node = frame.nodes[index]
                        return NativeActCandidate(bounds: (node["bounds"] as? [Int] ?? [0, 0, 0, 0]).map(Int64.init),
                            id: node["id"] as? String, text: node["text"] as? String, label: node["label"] as? String,
                            class: node["class"] as? String, nodeRef: reference(frame, index))
                    }
                }
                throw NativeActFailureError.code(found.isEmpty ? "TARGET_NOT_FOUND" : "AMBIGUOUS")
            }
            return try resolve(&frame, index: found[0], fields: fields(selector), requiresInput: requiresInput, identity: identity)
        }
        // Both authored selectors and inferred scroll regions admit one
        // occurrence in this exact frame through the same native guards.
        private func resolve(_ frame: inout Capture, index: Int, fields selectionFields: [String], requiresInput: Bool,
                             identity: NativeActTargetIdentity? = nil) throws -> Target {
            if let identity {
                try NativeTargetValidation.validateTargetIdentity(node: frame.nodes[index], against: identity)
            }
            if requiresInput && ["type", "key"].contains(request.action.kind) {
                let node = frame.nodes[index]
                guard let focused = node["focused"] as? Bool,
                      !(node["unavailableFields"] as? [String] ?? []).contains("focused") else {
                    throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
                }
                if focused {
                    guard node["editable"] as? Bool == true else { throw NativeActFailureError.code("TARGET_NOT_EDITABLE") }
                    guard node["enabled"] as? Bool == true else { throw NativeActFailureError.code("TARGET_NOT_ENABLED") }
                    guard frame.targets[index] != nil, let bounds = node["bounds"] as? [Int], bounds.count == 4 else {
                        throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
                    }
                    // Keyboard preparation proves native focus and consumed
                    // selector facts on this same AX binding before any input.
                    return Target(index: index, bounds: bounds, point: nil, node: node)
                }
            }
            let scrollSurface = (request.action.kind == "scrollUntil" || request.action.kind == "swipe" && request.action.direction != nil && request.action.to == nil) &&
                executor.isNativeScrollSurface(frame, index: index)
            if requiresInput && scrollSurface {
                // Scroll search constructs from this complete Capture. Its
                // current batch rechecks all target facts next to submission;
                // an earlier remote read here supplied no retained result.
                if request.action.kind != "scrollUntil" {
                    _ = try executor.scrollSurfaceFrame(frame, index: index, fields: selectionFields)
                }
            } else if requiresInput {
                do {
                    frame = try executor.actionTarget(frame, index: index, requestId: request.actionId, fields: selectionFields)
                } catch NativeTargetValidation.Failure.changed {
                    if identity != nil {
                        throw NativeActFailureError.code("NATIVE_ACT_TARGET_MISMATCH")
                    }
                    throw NativeTargetValidation.Failure.changed
                }
            }
            if let identity {
                try NativeTargetValidation.validateTargetIdentity(node: frame.nodes[index], against: identity)
            }
            let node = frame.nodes[index]
            result.target = NativeActTargetInfo(bounds: (node["bounds"] as? [Int] ?? [0, 0, 0, 0]).map(Int64.init), matchCount: 1, nodeRef: reference(frame, index))
            guard let bounds = node["bounds"] as? [Int], bounds.count == 4 else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            // A satisfied setChecked is a read, so it needs no input point,
            // native input binding, visibility, or enabled-state admission.
            if !requiresInput || scrollSurface { return Target(index: index, bounds: bounds, point: nil, node: node) }
            guard node["visible"] as? Bool != nil, node["clickable"] as? Bool != nil,
                  frame.targets[index] != nil else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            guard node["visible"] as? Bool == true else { throw NativeActFailureError.code("TARGET_NOT_VISIBLE") }
            guard node["enabled"] as? Bool == true else { throw NativeActFailureError.code("TARGET_NOT_ENABLED") }
            guard node["clickable"] as? Bool == true, let point = frame.hitPoints[index],
                  let transform = frame.viewport["transform"] as? [Double] else { throw NativeActFailureError.code("TARGET_COVERED") }
            return Target(index: index, bounds: bounds, point: [point[0] * transform[0], point[1] * transform[3]], node: node)
        }
        private func guardTarget(_ frame: Capture, _ target: Target, _ selector: Selector?) throws {
            let previous = beginMeasurement("target_guard")
            defer { endMeasurement(previous) }
            guard let index = target.index else { _ = try executor.logicalPoint(target.inputPoint(), frame); return }
            let params: [String: Any] = ["selector": ["nodeId": frame.nodes[index]["nodeId"]!]]
            _ = try executor.selectedPoint(params, frame, requestId: request.actionId,
                    targetGuard: ["kind": "selector", "fields": try fields(selector)])
        }
        // An inner editor can own a drag even when the outer scroll view is
        // the selected target. Use the widest gap on the starting half.
        private func verticalScrollStart(_ region: [String: Any], x: Double, start: Double,
                                         low: Double, high: Double) throws -> Double {
            var editors: [(top: Double, bottom: Double)] = []
            func visit(_ parent: [String: Any]) throws {
                for node in parent["children"] as? [[String: Any]] ?? [] {
                    try check()
                    if node["visible"] as? Bool == true, node["editable"] as? Bool == true,
                       let rect = node["bounds"] as? [Int], rect.count == 4,
                       Double(rect[0]) <= x, x < Double(rect[2]),
                       Double(rect[1]) < high, Double(rect[3]) > low {
                        editors.append((Double(rect[1]), Double(rect[3])))
                    }
                    try visit(node)
                }
            }
            try visit(region)
            guard editors.contains(where: { $0.top <= start && start < $0.bottom }) else { return start }
            var cursor = low, widest = 0.0, origin = start
            func consider(_ limit: Double) {
                if limit - cursor > widest {
                    widest = limit - cursor
                    origin = cursor + widest / 2
                }
            }
            for rect in editors.sorted(by: { $0.top < $1.top }) {
                consider(rect.top)
                cursor = max(cursor, rect.bottom)
            }
            consider(high)
            return origin
        }

        private func prepare(_ frame: inout Capture, _ target: inout Target?) throws -> [Step] {
            let previous = beginMeasurement("target_guard")
            defer { endMeasurement(previous) }
            let kind = request.action.kind
            var params: [String: Any] = ["app": request.app]
            if let target {
                if let index = target.index { params["selector"] = ["nodeId": frame.nodes[index]["nodeId"]!] }
                else { let point = try target.inputPoint(); params["x"] = point[0]; params["y"] = point[1] }
            }
            if let duration = request.action.durationMs { params["durationMs"] = Double(duration) }
            switch kind {
            case "tap", "longPress", "doubleTap", "setChecked": break
            case "type":
                guard let target, let index = target.index, frame.nodes[index]["editable"] as? Bool == true else { throw NativeActFailureError.code("TARGET_NOT_EDITABLE") }
                guard request.action.mode != "keys" else { throw NativeActFailureError.code("TEXT_ACTION_UNSUPPORTED") }
                params["text"] = request.action.text ?? ""; params["replace"] = request.action.mode == "replace"
            case "key":
                guard ["Enter", "Backspace"].contains(request.action.key ?? "") else { throw NativeActFailureError.code("TEXT_ACTION_UNSUPPORTED") }
                params["key"] = request.action.key
            case "swipe" where request.action.to != nil, "drag":
                guard let target, let spec = request.action.to else { throw NativeActFailureError.code("TARGET_REQUIRED") }
                let destination = try resolve(&frame, spec)
                try guardTarget(frame, target, request.target?.selector)
                try guardTarget(frame, destination, spec.selector)
                params["from"] = try target.inputPoint(); params["to"] = try destination.inputPoint()
            case "swipe", "scrollUntil":
                guard let direction = request.action.direction else { throw NativeActFailureError.code("INVALID_REQUEST") }
                guard let target, target.index != nil else { throw NativeActFailureError.code("TARGET_REQUIRED") }
                if kind == "scrollUntil" && request.target == nil {
                    guard let scrollable = frame.nodes[target.index!]["scrollable"] as? Bool,
                          !(frame.nodes[target.index!]["unavailableFields"] as? [String] ?? []).contains("scrollable") else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                    guard scrollable else { throw NativeActFailureError.code("TARGET_REQUIRED") }
                }
                let scrollSurface = executor.isNativeScrollSurface(frame, index: target.index!)
                if !scrollSurface { try guardTarget(frame, target, request.target?.selector) }
                if scrollSurface && frame.keyboardVisible == nil { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                let point: [Double]?
                if scrollSurface { point = nil } else { point = try target.inputPoint() }
                let path = try nodePath(frame, target.index!)
                let b = try clipped(frame, target.index!, point: point, path: path).map(Double.init)
                let x = (b[0] + b[2]) / 2, y = (b[1] + b[3]) / 2
                let left = b[0] + (b[2] - b[0]) / 5, right = b[2] - (b[2] - b[0]) / 5
                let top = b[1] + (b[3] - b[1]) / 5, bottom = b[3] - (b[3] - b[1]) / 5
                if direction == "up" || direction == "down" {
                    let down = direction == "down"
                    var start = down ? top : bottom
                    if scrollSurface, let region = path.last {
                        start = try verticalScrollStart(region, x: x, start: start,
                                                        low: down ? b[1] : y, high: down ? y : b[3])
                    }
                    params["from"] = [x, start]
                    params["to"] = [x, down ? bottom : top]
                } else {
                    params["from"] = [direction == "left" ? right : left, y]
                    params["to"] = [direction == "left" ? left : right, y]
                }
            case "pinch":
                guard let target else { throw NativeActFailureError.code("TARGET_REQUIRED") }
                if let index = target.index, try clipped(frame, index) != target.bounds { throw NativeActFailureError.code("TARGET_COVERED") }
                params["center"] = try target.inputPoint(); params["scale"] = request.action.scale
            default: throw NativeActFailureError.code("INVALID_REQUEST")
            }
            do {
                var prepared = try executor.prepare(kind == "setChecked" ? "tap" : kind == "scrollUntil" ? "swipe" : kind,
                    params, frame, requestId: request.actionId,
                    targetGuard: ["kind": "selector", "fields": try fields(request.target?.selector)])
                if (kind == "scrollUntil" || kind == "swipe" && request.action.direction != nil && request.action.to == nil),
                   let index = target?.index, executor.isNativeScrollSurface(frame, index: index),
                   let from = params["from"] as? [Double] {
                    let selectedFrame = frame, selectedFields = try fields(request.target?.selector)
                    if kind != "scrollUntil" {
                        try executor.validateScrollStart(selectedFrame, index: index, fields: selectedFields, point: from, requestId: request.actionId)
                    }
                    if let selected = target { target = Target(index: index, bounds: selected.bounds, point: from, node: selected.node) }
                    // Scroll search constructs its record from frozen facts, then
                    // performs the full fresh admission once, next to submission.
                    prepared[0].before = {
                        do {
                            try self.executor.validateScrollStart(selectedFrame, index: index, fields: selectedFields,
                                point: from, requestId: self.request.actionId)
                        } catch let failure as NativeTargetValidation.Failure {
                            throw failure
                        } catch let failure as NativeActFailureError where kind == "scrollUntil" {
                            throw NativeTargetValidation.Failure.rejected(failure.code)
                        } catch where kind == "scrollUntil" {
                            // An unavailable native query is still an unknown
                            // pre-submit fact, not a failed input delivery.
                            throw NativeTargetValidation.Failure.rejected("TARGET_FACT_UNAVAILABLE")
                        }
                    }
                }
                if let point = prepared.first?.activationPoint, let selected = target, selected.index != nil,
                   let transform = frame.viewport["transform"] as? [Double] {
                    // Evidence reports the point in the record that will be
                    // submitted, while Capture retains its original SDK facts.
                    target = Target(index: selected.index, bounds: selected.bounds,
                        point: [Double(point.x) * transform[0], Double(point.y) * transform[3]], node: selected.node)
                }
                return prepared
            } catch NativeTargetValidation.Failure.changed {
                throw NativeActFailureError.code(request.targetIdentity == nil ? "TARGET_NOT_STABLE" : "NATIVE_ACT_TARGET_MISMATCH")
            }
            catch let error as NativeActFailureError { throw error }
            catch { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
        }
        private func validateTargetIdentity(_ frame: Capture, target: Target?,
                                            _ identity: NativeActTargetIdentity) throws {
            guard let target, let index = target.index,
                  frame.nodes.indices.contains(index), frame.nativeIdentities.indices.contains(index),
                  let element = frame.targets[index],
                  let size = frame.viewport["physicalSize"] as? [Int], size.count == 2,
                  let transform = frame.viewport["transform"] as? [Double], transform.count == 6 else {
                throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
            }
            let fields = NativeTargetValidation.keyboardFields([])
            let value: [AnyHashable: Any]
            do {
                value = try executor.readTargetState(element, app: frame.app, fields: fields)
            } catch NativeTargetValidation.Failure.changed {
                throw NativeActFailureError.code("NATIVE_ACT_TARGET_MISMATCH")
            } catch {
                throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
            }
            guard let liveIdentity = value["nativeIdentity"] as? String,
                  let raw = value["node"] as? [String: Any] else {
                throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
            }
            guard liveIdentity == frame.nativeIdentities[index] else {
                throw NativeActFailureError.code("NATIVE_ACT_TARGET_MISMATCH")
            }
            let live: [String: Any]
            do {
                live = try NativeCaptureTree.project([raw], sequence: frame.sequence, app: frame.app,
                    width: size[0], height: size[1], scaleX: transform[0], scaleY: transform[3]).nodes[0]
            } catch {
                throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
            }
            try NativeTargetValidation.validateTargetIdentity(node: live, against: identity)
        }
        private func inject(_ steps: [Step], frame: Capture, target: Target?) async throws {
            try check()
            if request.action.kind == "scrollUntil" { scrollInputBatches += 1 }
            let completion: (String, String?, Int, NativeTargetValidation.Failure?) = await withCheckedContinuation { continuation in
                // A completed native record may itself dismiss or crash its
                // App. Geometry admits each next record, not the callback of
                // the record which already completed. Session/deadline checks
                // still run after every native acknowledgement.
                executor.perform(steps, task: task, check: { try self.check() },
                                 beforeDispatch: {
                                     try self.executor.validateForeground(frame)
                                     if let identity = self.request.targetIdentity {
                                         try self.validateTargetIdentity(frame, target: target, identity)
                                     }
                                 },
                                 measured: self.recordMeasurement) { status, code, completed, targetFailure in
                    continuation.resume(returning: (status, code, completed, targetFailure))
                }
            }
            if request.action.kind == "scrollUntil" { scrollInputsCompleted += completion.2 }
            if completion.0 != "completed", completion.2 == 0,
               ["NATIVE_EVENT_COMPLETION_FAILED", "NATIVE_EVENT_DISPATCH_FAILED"].contains(completion.1 ?? "") {
                result.effect = "applied"
            }
            if completion.2 > 0 { result.effect = "applied" }
            if let targetFailure = completion.3 {
                // A fresh admission may replace only an unsubmitted batch.
                // Earlier completed records in this action remain applied;
                // a partly completed multistep batch must never be repeated.
                guard completion.0 == "rejected", completion.2 == 0 else {
                    throw NativeActFailureError.code("TARGET_NOT_STABLE")
                }
                throw targetFailure
            }
            guard completion.0 == "completed" else {
                let code = completion.1 ?? ""
                if code == "NATIVE_XCTEST_ISSUE" {
                    throw NativeActFailureError.code("INJECTION_UNCONFIRMED")
                }
                if ["TIMEOUT", "CANCELLED", "APP_NOT_FOREGROUND", "TARGET_NOT_STABLE", "TARGET_FACT_UNAVAILABLE",
                    "NATIVE_ACT_TARGET_MISMATCH"].contains(code) { throw NativeActFailureError.code(code) }
                if ["NATIVE_EVENT_COMPLETION_FAILED", "NATIVE_EVENT_DISPATCH_FAILED"].contains(code) {
                    throw NativeActFailureError.code(code)
                }
                throw NativeActFailureError.code(code == "NATIVE_READBACK_FAILED" ? "VERIFY_FAILED" : "INJECTION_FAILED")
            }
            try check()
        }
        private func sameTarget(_ frame: Capture, _ original: Capture, _ target: Target?) throws -> Int? {
            guard let index = target?.index else { return nil }
            let identity = original.nativeIdentities[index]
            let found = frame.nativeIdentities.indices.filter { frame.nativeIdentities[$0] == identity }
            guard found.count <= 1 else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            return found.first
        }
        private func stableFactsEqual(_ before: [String: Any], _ after: [String: Any], _ fields: Set<String>) -> Bool {
            // Comparison is limited to the facts named in fields. A fact
            // unavailable on both frames is absent from both filtered
            // dictionaries and carries no motion signal; a fact proven on one
            // frame and missing on the other changes the dictionary and fails
            // here. Input admission separately proves that every fact the
            // action actually consumes is known before dispatch.
            return NSDictionary(dictionary: before.filter { fields.contains($0.key) })
                .isEqual(to: after.filter { fields.contains($0.key) })
        }
        // Equality is intentionally limited to facts the input path consumes.
        // The hit-point anchor is established by actionTarget in this same
        // frame; changing geometry invalidates that anchor before submission.
        private func equivalent(_ first: Target?, frame firstFrame: Capture,
                                _ second: Target?, frame secondFrame: Capture, fields consumedFields: Set<String>) throws -> Bool {
            guard first?.index != nil || second?.index != nil else { return true }
            guard let first, let second, let firstIndex = first.index, let secondIndex = second.index else { return false }
            guard firstFrame.nativeIdentities[firstIndex] == secondFrame.nativeIdentities[secondIndex] else { return false }
            guard first.bounds == second.bounds, first.point == second.point else { return false }
            guard let before = first.node, let after = second.node else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            return stableFactsEqual(before, after, consumedFields)
        }
        // Resolve and prepare one candidate in its own fresh frame, then take
        // another frame and resolve the same native target again. Only the
        // second fully stable pair reaches record preparation; no injection is
        // submitted from a single moving observation.
        private func stableCandidate(_ initial: Capture, _ actionTarget: NativeActTarget?) async throws -> (frame: Capture, target: Target?) {
            var frame = initial
            // A standalone swipe has no target predicate to re-evaluate. While
            // the focused keyboard is docked just below the screen, the outer
            // view may still have zero scroll range. Observe the inset change
            // before admission. A hardware keyboard can keep that frame, so
            // bound this phase inside the original action deadline.
            if request.action.kind == "swipe", upwardInputTransitionRect(frame) != nil {
                let started = DispatchTime.now().uptimeNanoseconds
                while upwardInputTransitionRect(frame) != nil,
                      DispatchTime.now().uptimeNanoseconds - started < 2_000_000_000 {
                    try await awaitStabilityWindow(since: DispatchTime.now().uptimeNanoseconds)
                    frame = try await admissionSample()
                }
                let elapsedMs = (DispatchTime.now().uptimeNanoseconds - started) / 1_000_000
                NativeExecutor.inputLog.notice("event=scroll_input_transition elapsedMs=\(elapsedMs) keyboardVisible=\(frame.keyboardVisible == true)")
            }
            var trackingMotion = false
            // A pointer action bound to a real selector can be fired by a UIView
            // animation whose AX frame already reads the endpoint. Other actions
            // (keyboard, scroll carrier) have no such click-anchor gap.
            let pixelAction = actionTarget?.selector != nil &&
                ["tap", "longPress", "doubleTap", "setChecked"].contains(request.action.kind)
            // During a navigation transition AX can expose the outgoing page
            // clipped at the screen edge alongside the incoming page. Confirm
            // that observation over the normal stability window. Never choose
            // one of the duplicates or dispatch from a single unique sample.
            if pixelAction, let selector = actionTarget?.selector {
                let initialMatches = try matches(frame, selector)
                if initialMatches.count > 1 && initialMatches.contains(where: { index in
                    guard let bounds = frame.nodes[index]["bounds"] as? [Int], bounds.count == 4 else { return false }
                    return bounds[0] == bounds[2] || bounds[1] == bounds[3]
                }) {
                    try await awaitStabilityWindow(since: DispatchTime.now().uptimeNanoseconds)
                    frame = try await admissionSample()
                }
            }
            while true {
                let beforeFrame = frame
                var resolvedFrame = beforeFrame
                let first: Target?
                if request.action.kind == "scrollUntil" && request.target == nil {
                    guard let until = request.action.until else { throw NativeActFailureError.code("INVALID_REQUEST") }
                    let region = try implicitScrollRegion(resolvedFrame, until: until)
                    first = try resolve(&resolvedFrame, index: region, fields: ["class", "scrollable"], requiresInput: false)
                } else {
                    first = try actionTarget.map { try resolve(&resolvedFrame, $0, requiresInput: true, identity: request.targetIdentity) }
                }
                if request.action.kind == "setChecked", let index = first?.index,
                   let checked = resolvedFrame.nodes[index]["checked"] as? Bool,
                   !(resolvedFrame.nodes[index]["unavailableFields"] as? [String] ?? []).contains("checked"),
                   checked == request.action.checked {
                    return (resolvedFrame, first)
                }
                try check()
                // Capture the visual target once here, before the stability
                // window. On devices whose AX layer tracks the model layer,
                // this pair of screenshots is the only evidence that the
                // rendered pixels moved while AX frames stayed at the endpoint.
                // Pixel evidence is mandatory for these actions, so an
                // unavailable screenshot is the operation's own failure, never
                // silent evidence skipping or a XCTest-level test issue.
                let firstShot: CGImage?
                if pixelAction {
                    let screenshot = try executor.session.withIssueOwner(task) {
                        try ViloxNativeEvents.mainScreenScreenshot()
                    }
                    guard let pixels = ViloxNativeEvents.displayImage(screenshot.image,
                        orientation: resolvedFrame.orientation).cgImage else {
                        throw ViloxError.invalid("XCTest screenshot pixel buffer unavailable")
                    }
                    firstShot = pixels
                } else {
                    firstShot = nil
                }
                let firstSampledAt = DispatchTime.now().uptimeNanoseconds
                try await awaitStabilityWindow(since: firstSampledAt)
                try check()
                let nextFrame = try await admissionSample()
                var resolvedNext = nextFrame
                let second: Target?
                if request.action.kind == "scrollUntil" && request.target == nil {
                    guard let until = request.action.until else { throw NativeActFailureError.code("INVALID_REQUEST") }
                    let region = try implicitScrollRegion(resolvedNext, until: until)
                    second = try resolve(&resolvedNext, index: region, fields: ["class", "scrollable"], requiresInput: false)
                } else {
                    second = try actionTarget.map { try resolve(&resolvedNext, $0, requiresInput: true, identity: request.targetIdentity) }
                }
                if request.action.kind == "setChecked", let index = second?.index,
                   let checked = resolvedNext.nodes[index]["checked"] as? Bool,
                   !(resolvedNext.nodes[index]["unavailableFields"] as? [String] ?? []).contains("checked"),
                   checked == request.action.checked {
                    return (resolvedNext, second)
                }
                // Stability compares exactly the facts the input admission of
                // this action consumes. Keyboard input proves focus/geometry
                // and never hit-tests its editor, so clickability is neither
                // established nor consumed on that path.
                let selectorFields = try fields(request.target?.selector)
                let selectorFieldSet = Set(selectorFields)
                let explicitlyClickable = request.target?.selector != nil &&
                    selectorFieldSet.contains("clickable")
                let scrollSurface = !explicitlyClickable && (request.action.kind == "scrollUntil" || request.action.kind == "swipe" &&
                    request.action.direction != nil && request.action.to == nil &&
                    first?.index.map { executor.isNativeScrollSurface(resolvedFrame, index: $0) } == true &&
                    second?.index.map { executor.isNativeScrollSurface(resolvedNext, index: $0) } == true)
                let consumed = ["type", "key"].contains(request.action.kind)
                    ? NativeTargetValidation.keyboardFields(selectorFields)
                    : scrollSurface ? NativeTargetValidation.scrollSurfaceFields(selectorFieldSet)
                    : NativeTargetValidation.requiredFields(selectorFields)
                let eqvResult = try equivalent(first, frame: resolvedFrame, second, frame: resolvedNext, fields: consumed)
                if let f = first, let s = second {
                    NativeExecutor.inputLog.notice("event=stability_pair requestId=\(self.request.actionId, privacy: .public) eq=\(eqvResult) fpoint=\(String(describing: f.point), privacy: .public) spoint=\(String(describing: s.point), privacy: .public) fb=\(f.bounds) sb=\(s.bounds) fid_eq=\(f.index != nil && s.index != nil && resolvedFrame.nativeIdentities[f.index!] == resolvedNext.nativeIdentities[s.index!])")
                }
                if eqvResult {
                    // Model-layer AX frames are blind to an in-flight UIView
                    // animation, whose model frame already reads the endpoint.
                    // Decide from target-local pixel displacement instead of
                    // global animation state; XCTest's monitor can report idle
                    // while such an animator is still running.
                    lastStabilityRejection = nil
                    if pixelAction, let target = second, target.index != nil {
                        // The screenshot channel itself failed or produced no
                        // usable pixels: the operation cannot prove visual
                        // stability, so it fails instead of silently skipping
                        // the evidence it depends on.
                        let screenshot = try executor.session.withIssueOwner(task) {
                            try ViloxNativeEvents.mainScreenScreenshot()
                        }
                        guard let firstShot, let afterShot = ViloxNativeEvents.displayImage(
                            screenshot.image, orientation: resolvedNext.orientation).cgImage else {
                            throw ViloxError.invalid("XCTest screenshot pixel buffer unavailable")
                        }
                        let verdict = pixelMotion(frame: resolvedNext, target: target,
                                                  firstShot: firstShot, afterShot: afterShot, trackingMotion: trackingMotion)
                        NativeExecutor.inputLog.notice("event=target_motion requestId=\(self.request.actionId, privacy: .public) verdict=\(verdict.rawValue, privacy: .public) tracking=\(trackingMotion)")
                        switch verdict {
                        case .stationary:
                            break
                        case .unproven:
                            // Equal AX anchors alone cannot end observed movement.
                            if trackingMotion {
                                lastStabilityRejection = "TARGET_NOT_STABLE"
                                frame = try await admissionSample()
                                continue
                            }
                        case .moving:
                            trackingMotion = true
                            // The AX pair is stale because the model layer
                            // already holds the endpoint; resample under the
                            // same act deadline and rebuild the pair.
                            frame = try await admissionSample()
                            continue
                        case .unrendered:
                            // Keep the reason readable if the deadline expires
                            // before the control is painted at its AX frame.
                            lastStabilityRejection = "TARGET_NOT_RENDERED_AT_AX_FRAME"
                            frame = try await admissionSample()
                            continue
                        }
                    } else if trackingMotion {
                        throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
                    }
                    return (resolvedNext, second)
                }
                // The AX pair itself is unstable; that is a different reason
                // from a rendered target missing at its AX frame.
                lastStabilityRejection = nil
                var mismatches: [String] = []
                if first?.index == nil || second?.index == nil { mismatches.append("nil_index") }
                else if let first, let second, let firstIndex = first.index, let secondIndex = second.index {
                    if resolvedFrame.nativeIdentities[firstIndex] != resolvedNext.nativeIdentities[secondIndex] {
                        mismatches.append("identity")
                        trackingMotion = false
                    } else if pixelAction && (first.bounds != second.bounds || first.point != second.point) {
                        trackingMotion = true
                    }
                    if first.bounds != second.bounds { mismatches.append("bounds") }
                    if first.point != second.point { mismatches.append("point:\(String(describing: first.point))->\(String(describing: second.point))") }
                    if let before = first.node, let after = second.node {
                        for key in consumed {
                            let a = before[key], b = after[key]
                            if a == nil && b == nil { continue }
                            guard let a, let b else { mismatches.append("\(key):onesided"); continue }
                            if !NSDictionary(dictionary: ["v": a]).isEqual(to: ["v": b]) { mismatches.append("\(key):\(a)->\(b)") }
                        }
                    } else { mismatches.append("node_missing") }
                }
                NativeExecutor.inputLog.notice("event=stability_reject requestId=\(self.request.actionId, privacy: .public) fields=\(mismatches.joined(separator: ";"), privacy: .public)")
                frame = resolvedNext
            }
        }
        private func verify(_ original: Capture, _ target: Target?) async throws {
            let kind = request.verify?.kind ?? "none", checked = request.action.kind == "setChecked"
            guard kind != "none" || checked else { return }
            let previous = beginMeasurement("verification")
            defer { endMeasurement(previous) }
            while true {
                let frame = try sample()
                let index = kind == "valueEquals" ? try sameTarget(frame, original, target) : nil
                var verified = true
                if checked {
                    guard let selector = request.target?.selector else { throw NativeActFailureError.code("TARGET_REQUIRED") }
                    let found = try matches(frame, selector)
                    guard found.count == 1, let index = found.first, let value = frame.nodes[index]["checked"] as? Bool,
                          !(frame.nodes[index]["unavailableFields"] as? [String] ?? []).contains("checked") else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                    verified = value == request.action.checked
                }
                switch kind {
                case "valueEquals":
                    guard let index, let value = frame.nodes[index]["text"] as? String,
                          !(frame.nodes[index]["unavailableFields"] as? [String] ?? []).contains("text"),
                          frame.nodes[index]["inputProtection"] as? String == "public" else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                    verified = verified && value.utf16.elementsEqual((request.verify?.value ?? "").utf16)
                case "gone":
                    guard let selector = request.target?.selector else { throw NativeActFailureError.code("INVALID_REQUEST") }
                    let found = try matches(frame, selector)
                    let visibility = try found.map { index -> Bool in
                        guard let visible = frame.nodes[index]["visible"] as? Bool,
                              !(frame.nodes[index]["unavailableFields"] as? [String] ?? []).contains("visible") else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                        return visible
                    }
                    verified = verified && !visibility.contains(true)
                case "appears":
                    guard let selector = request.verify?.selector else { throw NativeActFailureError.code("INVALID_REQUEST") }
                    let found = try matches(frame, selector)
                    guard found.count <= 1 else { throw NativeActFailureError.code("AMBIGUOUS") }
                    if let index = found.first {
                        guard let visible = frame.nodes[index]["visible"] as? Bool,
                              !(frame.nodes[index]["unavailableFields"] as? [String] ?? []).contains("visible") else {
                            throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
                        }
                        verified = verified && visible
                    } else { verified = false }
                case "none": break
                default: throw NativeActFailureError.code("INVALID_REQUEST")
                }
                if verified { return }
                try check(); await yieldForSampling()
            }
        }
        private func captureAfter(_ original: Capture) throws {
            guard let mode = request.capture, mode != "none" else { return }
            let previous = beginMeasurement("evidence")
            defer { endMeasurement(previous) }
            try check()
            if mode == "afterScreenshot" {
                do {
                    let (frame, png) = try executor.capture(request.app, projection: "pixels")
                    measuredCapture(frame)
                    guard frame.app == request.app else { throw NativeActFailureError.code("CAPTURE_FAILED") }
                    result.after = NativeActAfter(screenshot: png.base64EncodedString(), captureSeq: frame.sequence, appContext: frame.app)
                } catch { try check(); throw NativeActFailureError.code("CAPTURE_FAILED") }
            } else {
                let frame = try sample()
                let before = try identityMap(original), after = try identityMap(frame)
                var entries: [NativeActDiffEntry] = []
                for (ref, index) in before where after[ref] == nil { _ = index; entries.append(NativeActDiffEntry(change: "removed", nodeRef: ref)) }
                for (ref, index) in after {
                    let node = frame.nodes[index]
                    let keys: Set<String> = ["id", "class", "text", "label", "placeholder", "bounds", "enabled", "visible", "checked", "focused", "selected", "editable", "unavailableFields"]
                    let facts = node.filter { keys.contains($0.key) }
                    if let prior = before[ref], try jsonBytes(original.nodes[prior].filter { keys.contains($0.key) }) == jsonBytes(facts) { continue }
                    entries.append(NativeActDiffEntry(change: before[ref] == nil ? "added" : "changed", nodeRef: ref,
                        class: node["class"] as? String, id: node["id"] as? String, text: node["text"] as? String,
                        bounds: (node["bounds"] as? [Int])?.map(Int64.init)))
                }
                result.after = NativeActAfter(treeDiff: Array(entries.sorted { $0.nodeRef < $1.nodeRef }.prefix(500)),
                    captureSeq: frame.sequence, appContext: frame.app, treeDiffTruncated: entries.count > 500)
            }
            try check()
        }
        private func identityMap(_ frame: Capture) throws -> [String: Int] {
            var result: [String: Int] = [:]
            let paths = paths(frame)
            for index in frame.nodes.indices {
                try check()
                // Native AX aliases are separate structural occurrences. The
                // path disambiguates their diff refs; input still requires the
                // independently proven unique native binding in Capture.targets.
                let ref = reference(frame, index, path: paths[frame.nodes[index]["nodeId"] as! String]!)
                guard result[ref] == nil else { throw NativeActFailureError.code("CAPTURE_FAILED") }
                result[ref] = index
            }
            return result
        }
        private func admit(_ initial: Capture, _ actionTarget: NativeActTarget?) async throws -> (Capture, Target?, [Step]) {
            var frame = initial, target: Target?
            var prepared: [Step]
            while true {
                if request.action.kind == "scrollUntil", let until = request.action.until, try untilVisible(frame, until) {
                    return (frame, nil, [])
                }
                do {
                    let stable = try await stableCandidate(frame, actionTarget)
                    frame = stable.frame
                    target = stable.target
                    if let target { result.target = info(frame, target) }
                    // A native list can appear before its asynchronous rows.
                    // A frame without native cells cannot admit a traversal:
                    // rows may arrive during dispatch and the first swipe can
                    // skip the unobserved target. Observe under the same deadline;
                    // custom gesture regions retain their authored semantics.
                    if request.action.kind == "scrollUntil", scrollInputsCompleted == 0,
                       try emptyNativeList(frame, target) {
                        throw NativeActFailureError.code("TARGET_NOT_STABLE")
                    }
                    prepared = try prepare(&frame, &target)
                    if request.action.kind == "scrollUntil" { admittedScrollProgress = try scrollProgress(frame, target) }
                    if let target { result.target = info(frame, target) }
                    return (frame, target, prepared)
                } catch let error as NativeActFailureError {
                    // Stability admission samples moving targets. A mid-motion
                    // hit-test or a transient binding loss cannot produce the
                    // input facts for one frame, which is the same transient
                    // condition as coverage: both resolve on a static frame.
                    guard ["TARGET_NOT_FOUND", "TARGET_NOT_VISIBLE", "TARGET_NOT_ENABLED", "TARGET_COVERED", "TARGET_NOT_STABLE", "TARGET_FACT_UNAVAILABLE"].contains(error.code) else { throw error }
                    NativeExecutor.inputLog.notice("event=admit_reject requestId=\(self.request.actionId, privacy: .public) code=\(error.code, privacy: .public)")
                    try check(); await yieldForSampling(); frame = try await admissionSample()
                } catch NativeTargetValidation.Failure.changed {
                    NativeExecutor.inputLog.notice("event=admit_reject requestId=\(self.request.actionId, privacy: .public) code=changed")
                    try check(); await yieldForSampling(); frame = try await admissionSample()
                }
            }
        }
        func execute() async -> NativeActResult {
            let measuredStarted = DispatchTime.now().uptimeNanoseconds
            defer {
                if var terminal = lastScrollFrame {
                    terminal["phase"] = "terminal"; terminal["inputBatchCount"] = scrollInputBatches
                    terminal["inputCount"] = scrollInputsCompleted; terminal["effect"] = result.effect
                    terminal["failure"] = result.failure.map { $0 as Any } ?? NSNull()
                    emitScrollFrame(terminal)
                }
                emitMeasurements(started: measuredStarted)
            }
            do {
                try check()
                guard !request.app.isEmpty else { throw NativeActFailureError.code("INVALID_REQUEST") }
                for selector in try selectors() { try NativeSelector.validate(selector) }
                guard !["gone", "valueEquals"].contains(request.verify?.kind ?? "") || request.target?.selector != nil else { throw NativeActFailureError.code("INVALID_REQUEST") }
                if !["key", "scrollUntil"].contains(request.action.kind) && request.target == nil { throw NativeActFailureError.code("TARGET_REQUIRED") }
                if request.action.kind == "key", request.target != nil, request.target?.selector == nil { throw NativeActFailureError.code("TARGET_REQUIRED") }
                if request.action.kind == "type" && request.action.mode == "keys" { throw NativeActFailureError.code("TEXT_ACTION_UNSUPPORTED") }
                executor.selectApp(request.app)
                // Only predicate-driven actions and tree diffs consume a pre-wait
                // frame. For ordinary input the first useful sample is after
                // presentation settles, before the usual stability checks.
                let needsInitialFrame = request.action.kind == "scrollUntil" ||
                    request.action.kind == "setChecked" || request.capture == "afterTreeDiff"
                if !needsInitialFrame { try waitForInputPresentation() }
                var frame = try await admissionSample(), target: Target?
                let original = frame
                phase("wait")
                let actionTarget = request.target
                if request.action.kind == "scrollUntil" {
                    guard let until = request.action.until else { throw NativeActFailureError.code("INVALID_REQUEST") }
                    let satisfied = try untilVisible(frame, until)
                    if !satisfied {
                        // A zero-swipe search consumes only the current predicate.
                        // It must not wait for a gesture region it will never use.
                        if request.action.maxSwipes == 0 { throw NativeActFailureError.code("SCROLL_EXHAUSTED") }
                    }
                    if satisfied {
                        phase("verify")
                        try await verify(frame, nil)
                        try captureAfter(original)
                        try check(); phase("done"); return result
                    }
                }
                var prepared: [Step]
                if request.action.kind == "setChecked" {
                    // Ensuring an existing checked state is a read. Only an
                    // unsatisfied predicate consumes pointer authority; that
                    // input admission must resolve the actual hittable target
                    // (the nested Switch part), not reuse a read-only row.
                    try check()
                    let current = try actionTarget.map {
                        try resolve(&frame, $0, requiresInput: false, identity: request.targetIdentity)
                    }
                    if let index = current?.index, let checked = frame.nodes[index]["checked"] as? Bool,
                       !(frame.nodes[index]["unavailableFields"] as? [String] ?? []).contains("checked"),
                       checked == request.action.checked {
                        target = current
                        prepared = []
                    } else {
                        try waitForInputPresentation()
                        frame = try await admissionSample()
                        (frame, target, prepared) = try await admit(frame, actionTarget)
                    }
                } else {
                    if needsInitialFrame {
                        if request.action.kind != "scrollUntil" { try waitForInputPresentation() }
                        frame = try await admissionSample()
                    }
                    (frame, target, prepared) = try await admit(frame, actionTarget)
                }
                var selectedFrame = frame, selectedTarget = target
                phase("act")
                if request.action.kind == "scrollUntil" {
                    guard let until = request.action.until else { throw NativeActFailureError.code("INVALID_REQUEST") }
                    var swipes: Int64 = 0
                    var previousProgress: ScrollProgress?
                    var previousProjectionRejection = "not_projected"
                    var seenScope: Data?
                    var seenFacts = Set<Data>()
                    var noNewFacts = 0
                    while true {
                        if try untilVisible(frame, until) {
                            if swipes == 0 { break }
                            phase("wait")
                            frame = try await admissionSample()
                            if try untilVisible(frame, until) { break }
                            if let max = request.action.maxSwipes, swipes >= max { throw NativeActFailureError.code("SCROLL_EXHAUSTED") }
                            (frame, target, prepared) = try await admit(frame, actionTarget)
                            phase("act")
                            continue
                        }
                        if let max = request.action.maxSwipes, swipes >= max { throw NativeActFailureError.code("SCROLL_EXHAUSTED") }
                        // Admission retains facts from its actual fresh AX read,
                        // before target-only refinement. Each next iteration is
                        // reached only after one confirmed completed swipe,
                        // a fresh native read and target admission for the next.
                        let progress = admittedScrollProgress
                        let seenBefore = seenFacts.count
                        var nextSeenScope = seenScope, nextSeenFacts = seenFacts
                        var nextNoNewFacts = noNewFacts
                        var newFactCount: Int?
                        if let progress {
                            if seenScope == progress.scope {
                                // A previously observed state returning is not
                                // new search coverage. Retain exact value facts
                                // only for this action and unchanged native scope.
                                newFactCount = progress.facts.subtracting(seenFacts).count
                                nextNoNewFacts = swipes > 0 && newFactCount == 0 ? noNewFacts + 1 : 0
                                nextSeenFacts.formUnion(progress.facts)
                            } else {
                                nextSeenScope = progress.scope; nextSeenFacts = progress.facts
                                nextNoNewFacts = 0
                            }
                        } else {
                            nextSeenScope = nil; nextSeenFacts.removeAll()
                            nextNoNewFacts = 0
                        }
                        if swipes > 0 {
                            logScrollProgress(swipes, previousProgress, progress, previousRejection: previousProjectionRejection,
                                noNewFacts: nextNoNewFacts, newFactCount: newFactCount, seenBefore: seenBefore, seenAfter: nextSeenFacts.count)
                        }
                        // Keep the original pre-dispatch exhaustion decision,
                        // but commit progress only for a completed swipe below.
                        if nextNoNewFacts >= 2 {
                            throw NativeActFailureError.code("SCROLL_NO_PROGRESS")
                        }
                        do { try await inject(prepared, frame: frame, target: target) }
                        catch let failure as NativeTargetValidation.Failure {
                            if case .rejected(let code) = failure,
                               !["TARGET_NOT_FOUND", "TARGET_NOT_VISIBLE", "TARGET_NOT_ENABLED", "TARGET_COVERED", "TARGET_NOT_STABLE"].contains(code) {
                                throw NativeActFailureError.code(code)
                            }
                            // No record in this batch was submitted. Re-read
                            // under this same task/deadline, without counting a
                            // swipe or replaying any earlier completed record.
                            phase("wait")
                            try check(); await yieldForSampling()
                            frame = try await admissionSample()
                            (frame, target, prepared) = try await admit(frame, actionTarget)
                            phase("act")
                            continue
                        }
                        seenScope = nextSeenScope; seenFacts = nextSeenFacts; noNewFacts = nextNoNewFacts
                        previousProgress = progress
                        previousProjectionRejection = scrollProjectionRejection
                        swipes += 1
                        frame = try await admissionSample()
                        if try untilVisible(frame, until) { continue }
                        // The last permitted swipe already completed. Do not
                        // turn exhaustion into a wait for another input target.
                        if let max = request.action.maxSwipes, swipes >= max { throw NativeActFailureError.code("SCROLL_EXHAUSTED") }
                        phase("wait")
                        (frame, target, prepared) = try await admit(frame, actionTarget)
                        phase("act")
                    }
                } else {
                    while !prepared.isEmpty {
                        do {
                            try await inject(prepared, frame: frame, target: target)
                            break
                        } catch NativeTargetValidation.Failure.changed {
                            // inject propagates this only when the current
                            // batch submitted no record. Re-admit the same
                            // action; a submitted input is never replayed.
                            phase("wait")
                            try check(); await yieldForSampling()
                            frame = try await admissionSample()
                            (frame, target, prepared) = try await admit(frame, actionTarget)
                            selectedFrame = frame; selectedTarget = target
                            phase("act")
                        }
                    }
                }
                phase("verify")
                try await verify(selectedFrame, selectedTarget)
                try captureAfter(original)
                try check()
            } catch let error as NativeActFailureError {
                result.failure = error.code == "TIMEOUT" && result.effect == "not_applied"
                    ? (lastStabilityRejection ?? error.code) : error.code
            }
            catch NativeTargetValidation.Failure.changed { result.failure = "TARGET_NOT_STABLE" }
            catch { result.failure = "TARGET_FACT_UNAVAILABLE" }
            phase("done")
            return result
        }
    }

    func act(_ request: NativeActRequest, task: ExecutionSession.Task, started: UInt64) {
        dispatchPrecondition(condition: .onQueue(.main))
        Task { @MainActor in
            var scoped = request
            if request.followForeground == true {
                do {
                    guard let foreground = try actualForegroundApp() else {
                        var result = NativeActResult(actionId: request.actionId, sessionId: request.sessionId,
                            effect: "not_applied", failure: "APP_NOT_FOREGROUND",
                            timing: NativeActTiming(resolve: 0, wait: 0, act: 0, verify: 0))
                        result.failure = "APP_NOT_FOREGROUND"
                        session.finishAct(task, result: result)
                        return
                    }
                    scoped.app = foreground
                } catch {
                    var result = NativeActResult(actionId: request.actionId, sessionId: request.sessionId,
                        effect: "not_applied", failure: "TARGET_FACT_UNAVAILABLE",
                        timing: NativeActTiming(resolve: 0, wait: 0, act: 0, verify: 0))
                    result.failure = "TARGET_FACT_UNAVAILABLE"
                    session.finishAct(task, result: result)
                    return
                }
            }
            let result = await ActRun(self, scoped, task, started: started).execute()
            session.finishAct(task, result: result)
        }
    }
}

// The observation and its peer tree use this pure projection of frozen raw
// nodes. No snapshot/AX getter or native target binding belongs in this
// conversion.
private enum NativeCaptureTree {
    struct Projection {
        let nodes: [[String: Any]]
        let tree: [[String: Any]]
    }
    static func project(_ rawNodes: [[String: Any]], sequence: String, app: String,
                        width: Int, height: Int, scaleX: Double, scaleY: Double) throws -> Projection {
        guard rawNodes.count <= 10000 else { throw NativeObservationFailure.captureShapeInvalid }
        var nodes: [[String: Any]] = []
        var children: [[Int]] = []
        for (index, raw) in rawNodes.enumerated() {
            guard let bounds = raw["bounds"] as? [Double], bounds.count == 4,
                  let childIndices = raw["childIndices"] as? [Int] else { throw NativeObservationFailure.nodeInvalid }
            let scaled = [floor(bounds[0] * scaleX), floor(bounds[1] * scaleY), ceil(bounds[2] * scaleX), ceil(bounds[3] * scaleY)]
            guard scaled.allSatisfy({ $0.isFinite }) else { throw NativeObservationFailure.geometryInvalid }
            var node = raw
            node.removeValue(forKey: "childIndices")
            node["bounds"] = [Int(max(0, min(Double(width), scaled[0]))),
                              Int(max(0, min(Double(height), scaled[1]))),
                              Int(max(0, min(Double(width), scaled[2]))),
                              Int(max(0, min(Double(height), scaled[3])))]
            node["nodeId"] = sequence + ":" + String(index)
            node["package"] = app
            node["children"] = []
            nodes.append(node)
            children.append(childIndices)
        }
        var visited = Set<Int>()
        func branch(_ index: Int, depth: Int) throws -> [String: Any] {
            guard nodes.indices.contains(index), depth < 100, visited.insert(index).inserted else {
                throw NativeObservationFailure.hierarchyInvalid
            }
            var node = nodes[index]
            node["children"] = try children[index].map { try branch($0, depth: depth + 1) }
            return node
        }
        let tree = nodes.isEmpty ? [] : [try branch(0, depth: 0)]
        guard visited.count == nodes.count else { throw NativeObservationFailure.hierarchyInvalid }
        return Projection(nodes: nodes, tree: tree)
    }
}
