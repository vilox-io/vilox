import XCTest
import UIKit
import ImageIO
import os

// Physical pixel regions use exclusive right/bottom edges, without tolerance.
private enum NativeVisualGuard {
    enum Failure: Error { case invalid, changed }
    static func bounds(_ value: Any, width: Int, height: Int, x: Double, y: Double) throws -> [Int] {
        guard let object = value as? [String: Any], object.count == 1,
              let numbers = object["bounds"] as? [NSNumber], numbers.count == 4,
              numbers.allSatisfy({ CFGetTypeID($0) != CFBooleanGetTypeID() && $0.doubleValue.isFinite && $0.doubleValue >= 0 && $0.doubleValue <= Double(Int32.max) && $0.doubleValue.rounded() == $0.doubleValue }) else { throw Failure.invalid }
        let edges = numbers.map { $0.intValue }
        guard edges[0] < edges[2], edges[1] < edges[3], edges[2] <= width, edges[3] <= height,
              x.isFinite, y.isFinite, x >= Double(edges[0]), x < Double(edges[2]), y >= Double(edges[1]), y < Double(edges[3]) else { throw Failure.invalid }
        return edges
    }
    private static func pixels(_ png: Data, width: Int, height: Int, bounds: [Int]) throws -> Data {
        let columns = bounds[2] - bounds[0], rows = bounds[3] - bounds[1]
        // Two region buffers consume at most 32 MiB; source PNGs are bounded
        // separately. Unsupported regions reject before any input is sent.
        guard columns > 0, rows > 0, columns <= 16384, rows <= 16384, columns <= (4 * 1024 * 1024) / rows,
              let source = CGImageSourceCreateWithData(png as CFData, nil),
              let image = CGImageSourceCreateImageAtIndex(source, 0, nil), image.width == width, image.height == height,
              let cropped = image.cropping(to: CGRect(x: bounds[0], y: bounds[1], width: columns, height: rows)) else { throw Failure.invalid }
        var data = Data(count: columns * rows * 4)
        let rendered = data.withUnsafeMutableBytes { storage -> Bool in
            guard let context = CGContext(data: storage.baseAddress, width: columns, height: rows, bitsPerComponent: 8, bytesPerRow: columns * 4,
                                          space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue) else { return false }
            context.setBlendMode(.copy)
            context.draw(cropped, in: CGRect(x: 0, y: 0, width: columns, height: rows))
            return true
        }
        guard rendered else { throw Failure.invalid }
        return data
    }
    static func unchanged(_ source: Data, _ live: Data, width: Int, height: Int, bounds: [Int]) throws -> Bool {
        return try pixels(source, width: width, height: height, bounds: bounds) == pixels(live, width: width, height: height, bounds: bounds)
    }
}

// Native hit points stay capture-local. A fresh read cannot authorize a new
// location for an older observation, even when the accessibility frame agrees.
private enum NativeHitPointGuard {
    enum Failure: Error { case invalid, changed }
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

// Input revalidates the one retained native target, independently of the
// observation's whole-screen bookends. Node IDs never select a new tree index.
private enum NativeTargetValidation {
    enum Failure: Error { case changed }
    static func point(source: [String: Any], live: [String: Any], sourceIdentity: String, liveIdentity: String,
                      sourcePoint: [Double]?, livePoint: [Double]?, viewport: [String: Any], fields: [String]?) throws -> CGPoint {
        guard !sourceIdentity.isEmpty, sourceIdentity == liveIdentity,
              live["enabled"] as? Bool == true, live["visible"] as? Bool == true,
              live["clickable"] as? Bool == true else { throw Failure.changed }
        let keys: Set<String>
        if let fields {
            keys = Set(fields).union(["id", "class", "package", "bounds", "inputProtection", "enabled", "clickable", "visible", "editable"])
        } else {
            keys = ["id", "text", "class", "bounds", "inputProtection", "enabled", "clickable", "visible", "checked",
                    "focused", "label", "placeholder", "role", "selected", "editable"]
        }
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
        let keyboardVisible: Bool?
        let png: Data
    }
    private struct Step {
        let record: Any
        var before: (() throws -> Void)? = nil
        var after: (() throws -> Void)? = nil
    }
    private let session: ExecutionSession
    private let deviceId: String
    private let allowed: [String]
    private var current: String
    private var sequence: UInt64 = 0
    private var captures: [Capture] = []

    init(session: ExecutionSession, config: [String: Any]) throws {
        self.session = session
        deviceId = try required(config, "deviceId")
        allowed = config["allowedApps"] as? [String] ?? []
        guard let first = allowed.first else { throw ViloxError.invalid("explicit allowed Apps required") }
        current = first
    }

    func capabilities() -> [String: Any] {
        // Constructing records probes the private primitives without submitting input.
        func canPrepare(_ operation: String) -> Bool {
            (try? ViloxNativeEvents.record(forOperation: operation, point: .zero, end: CGPoint(x: 1, y: 1),
                                          duration: 0.1, text: "", orientation: 1)) != nil
        }
        let touch = canPrepare("tap"), text = canPrepare("text"), swipe = canPrepare("swipe")
        let selection = canPrepare("clearText") && canPrepare("caretEnd")
        let pinch = (try? ViloxNativeEvents.pinchRecord(atCenter: CGPoint(x: 10, y: 10), radius: 2, scale: 2, duration: 0.1, orientation: 1)) != nil
        let exposed = ["observe": true, "tap": touch, "type": touch && text && selection, "key": text,
                       "swipe": swipe, "gesture": swipe, "drag": canPrepare("drag"), "pinch": pinch,
                       "background": true, "launch": true, "terminate": true]
        var result: [String: Any] = [:]
        for (operation, available) in exposed {
            var capability: [String: Any] = ["operation": operation,
                "status": available ? "available" : "unsupported", "protocolVersion": "2.0.0",
                "certaintyMode": "native_rpc", "basis": available
                    ? "XCTest primitives available; calls complete through native SDK returns and callbacks"
                    : "Required XCTest input primitive unavailable"]
            if operation == "key" && available { capability["supportedKeys"] = ["Enter", "Backspace"] }
            result[operation] = capability
        }
        return result
    }

    private func capture(_ app: String, projection: String) throws -> (Capture, Data, [[String: Any]]?) {
        try checkReadable()
        let sessionId = session.id
        let value: [AnyHashable: Any]
        do { value = try ViloxNativeEvents.capture(for: XCUIApplication(bundleIdentifier: app), projection: projection) }
        catch let failure as NSError where failure.domain == ViloxNativeErrorDomain &&
            failure.code == ViloxNativeErrorCode.captureChanged.rawValue {
            throw NativeObservationFailure.captureChanged
        }
        catch { throw NativeObservationFailure.captureFailed }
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
              rawNodes.count <= 10000,
              let keyboardVisible = value["keyboardVisible"] as? Bool,
              sequence < UInt64.max else { throw NativeObservationFailure.captureShapeInvalid }
        let rawPeerNodes: [[String: Any]]?
        if foreground && projection == "combined" {
            guard let peer = value["peerNodes"] as? [[String: Any]], peer.count == rawNodes.count else {
                throw NativeObservationFailure.captureShapeInvalid
            }
            rawPeerNodes = peer
        } else {
            guard (foreground && projection == "tree" || rawNodes.isEmpty), value["peerNodes"] == nil else { throw NativeObservationFailure.captureShapeInvalid }
            rawPeerNodes = nil
        }
        guard logicalWidth > 0, logicalHeight > 0, width > 0, height > 0, png.count <= 32 * 1024 * 1024,
              width <= 40_000_000 / height else {
            throw NativeObservationFailure.geometryInvalid
        }
        try checkReadable()
        let scaleX = Double(width) / logicalWidth
        let scaleY = Double(height) / logicalHeight
        guard abs(scaleX - scaleY) < 0.01 else { throw NativeObservationFailure.geometryInvalid }
        sequence += 1
        let seq = String(sequence)
        let projected = try NativeCaptureTree.project(rawNodes, sequence: seq, app: app,
                                                      width: width, height: height, scaleX: scaleX, scaleY: scaleY)
        let nodes = projected.nodes, tree = projected.tree
        let peerTree: [[String: Any]]?
        if let rawPeerNodes {
            peerTree = try NativeCaptureTree.project(rawPeerNodes, sequence: seq, app: app,
                                                    width: width, height: height, scaleX: scaleX, scaleY: scaleY).tree
        } else {
            peerTree = nil
        }
        let viewport: [String: Any] = ["physicalSize": [width, height],
                                      "logicalSize": [Int(logicalWidth), Int(logicalHeight)],
                                      "orientation": width > height ? "landscape" : "portrait",
                                      "transform": [scaleX, 0, 0, scaleY, 0, 0]]
        for (index, point) in hitPoints {
            guard let bounds = nodes[index]["bounds"] as? [Int],
                  (try? NativeHitPointGuard.point(source: point, live: point, bounds: bounds, viewport: viewport)) != nil else {
                throw NativeObservationFailure.nodeInvalid
            }
        }
        return (Capture(sequence: seq, sessionId: sessionId,
                        app: foreground ? app : "unknown",
                        orientation: orientation, viewport: viewport, nodes: nodes, tree: tree, treeComplete: foreground && projection != "pixels", targets: targets,
                        nativeIdentities: nativeIdentities, hitPoints: hitPoints,
                        keyboardVisible: foreground && projection != "pixels" ? keyboardVisible : nil, png: png), png, peerTree)
    }

    // This read proves only App context. It neither creates a UI observation
    // nor supplies capture-local targets that could authorize native input.
    func appContext() throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        try checkReadable()
        let foreground = try ViloxNativeEvents.foreground(for: XCUIApplication(bundleIdentifier: current))
        try checkReadable()
        return ["deviceId": deviceId, "sessionId": session.id,
                "appContext": foreground.boolValue ? current : "unknown"]
    }

    private func checkReadable() throws {
        do { try session.checkReadable() }
        catch { throw NativeObservationFailure.sessionStopping }
    }

    func close() {
        dispatchPrecondition(condition: .onQueue(.main))
        precondition(session.status().state == "stopped")
        captures.removeAll()
    }

    func candidate(fields: [String]) throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        try checkReadable()
        let sessionId = session.id
        let includeVisibility = fields.contains("visible") || fields.contains("keyboardVisible")
        let value: [AnyHashable: Any]
        do { value = try ViloxNativeEvents.candidate(for: XCUIApplication(bundleIdentifier: current), fields: Set(fields)) }
        catch let error as NSError where error.domain == ViloxNativeErrorDomain &&
            error.code == ViloxNativeErrorCode.captureChanged.rawValue { throw NativeObservationFailure.captureChanged }
        catch { throw NativeObservationFailure.captureFailed }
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
        let projected = try NativeCaptureTree.project(nodes, sequence: String(sequence), app: current,
            width: width, height: height, scaleX: scaleX, scaleY: scaleY)
        try checkReadable()
        var result: [String: Any] = ["sessionId": sessionId,
            "captureSeq": String(sequence),
            "appContext": foreground ? current : "unknown", "treeStructure": "hierarchical", "treeComplete": foreground,
            "tree": projected.tree, "viewport": ["physicalSize": [width, height],
                "logicalSize": [Int(logicalWidth), Int(logicalHeight)],
                "orientation": width > height ? "landscape" : "portrait", "transform": [scaleX, 0, 0, scaleY, 0, 0]]]
        if includeVisibility {
            guard let keyboard = value["keyboardVisible"] as? Bool else { throw NativeObservationFailure.captureShapeInvalid }
            if foreground { result["keyboardVisible"] = keyboard }
        } else if value["keyboardVisible"] != nil { throw NativeObservationFailure.captureShapeInvalid }
        return result
    }

    func observe(projection: String) throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        try checkReadable()
        let (frame, png, peerTree) = try capture(current, projection: projection)
        captures.append(frame)
        while captures.count > 8 || captures.reduce(0, { $0 + $1.png.count }) > 64 * 1024 * 1024 { captures.removeFirst() }
        let method = projection == "tree" ? "tree-only-v1" : projection == "pixels" ? "pixels-only-v1" :
            frame.treeComplete ? "ios-xctest-bookends-v1" : "screen-only-v1"
        var evidence: [String: Any] = ["method": method, "source": ["sessionId": session.id]]
        if projection == "combined", let peerTree { evidence["peerTree"] = peerTree }
        var observation: [String: Any] = ["projection": projection, "capture": evidence,
            "appContext": frame.app, "viewport": frame.viewport,
            "captureSeq": frame.sequence, "sessionId": frame.sessionId]
        if projection != "pixels" {
            observation["treeStructure"] = "hierarchical"
            observation["treeComplete"] = frame.treeComplete
            observation["tree"] = frame.tree
            if let keyboardVisible = frame.keyboardVisible { observation["keyboardVisible"] = keyboardVisible }
        }
        if projection != "tree" { observation["screenshot"] = png.base64EncodedString() }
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

    private func selectedPoint(_ params: [String: Any], _ source: Capture, requestId: String, targetGuard: [String: Any]?) throws -> CGPoint {
        if let x = params["x"] as? Double, let y = params["y"] as? Double {
            return try logicalPoint([x, y], source)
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
        let matches = source.nodes.filter { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }
        guard matches.count == 1, matches[0]["enabled"] as? Bool == true,
              matches[0]["clickable"] as? Bool == true,
              matches[0]["visible"] as? Bool == true else { throw ViloxError.invalid("selector must match one hittable element") }
        let node = matches[0]
        guard let nodeID = node["nodeId"] as? String,
              let index = source.nodes.firstIndex(where: { $0["nodeId"] as? String == nodeID }),
              let target = source.targets[index] else {
            throw ViloxError.invalid("captured accessibility identity has no unique native binding")
        }
        let value = try ViloxNativeEvents.targetState(for: target, application: XCUIApplication(bundleIdentifier: source.app))
        guard let raw = value["node"] as? [String: Any],
              let identity = value["nativeIdentity"] as? String,
              let size = source.viewport["physicalSize"] as? [Int], size.count == 2,
              let transform = source.viewport["transform"] as? [Double], transform.count == 6 else {
            throw ViloxError.invalid("captured native target state unavailable")
        }
        let live = try NativeCaptureTree.project([raw], sequence: source.sequence, app: source.app,
                                                width: size[0], height: size[1], scaleX: transform[0], scaleY: transform[3]).nodes[0]
        let geometry = try ViloxNativeEvents.geometry(for: XCUIApplication(bundleIdentifier: source.app))
        guard let logical = source.viewport["logicalSize"] as? [Int], logical.count == 2,
              geometry["foreground"] as? Bool == true, geometry["orientation"] as? Int == source.orientation,
              geometry["width"] as? Double == Double(logical[0]), geometry["height"] as? Double == Double(logical[1]),
              source.sessionId == session.id else { throw ViloxError.invalid("application_or_geometry_changed") }
        let point = try NativeTargetValidation.point(source: node, live: live,
                                                sourceIdentity: source.nativeIdentities[index], liveIdentity: identity,
                                                sourcePoint: source.hitPoints[index], livePoint: value["hitPoint"] as? [Double],
                                                viewport: source.viewport, fields: targetFields)
        // Fixed geometric facts only: never log AX objects, labels or values.
        let nativeType = Int(node["class"] as? String ?? "") ?? 0
        let diagnosticBounds = (node["bounds"] as? [Int] ?? []).map(String.init).joined(separator: ",")
        let diagnosticTransform = (source.viewport["transform"] as? [Double] ?? []).map { String($0) }.joined(separator: ",")
        Self.inputLog.notice("event=selector_resolved input=\(requestId, privacy: .public) source=\(source.sequence, privacy: .public) type=\(nativeType) logical_point=(\(point.x),\(point.y)) bounds=\(diagnosticBounds, privacy: .public) transform=\(diagnosticTransform, privacy: .public)")
        return point
    }

    private func validateVisualPixels(_ source: Capture, bounds: [Int]) throws {
        guard source.sessionId == session.id,
              let size = source.viewport["physicalSize"] as? [Int],
              let logical = source.viewport["logicalSize"] as? [Int] else { throw NativeVisualGuard.Failure.invalid }
        let value = try ViloxNativeEvents.screenshot(for: XCUIApplication(bundleIdentifier: source.app))
        guard let geometry = value["geometry"] as? [String: Any],
              geometry["foreground"] as? Bool == true,
              geometry["orientation"] as? Int == source.orientation,
              geometry["width"] as? Double == Double(logical[0]),
              geometry["height"] as? Double == Double(logical[1]),
              value["width"] as? Int == size[0], value["height"] as? Int == size[1],
              let png = value["png"] as? Data,
              source.sessionId == session.id else { throw NativeVisualGuard.Failure.invalid }
        guard try NativeVisualGuard.unchanged(source.png, png, width: size[0], height: size[1], bounds: bounds) else { throw NativeVisualGuard.Failure.changed }
    }

    private func prepare(_ operation: String, _ params: [String: Any], _ source: Capture, requestId: String, targetGuard: [String: Any]?) throws -> [Step] {
        func record(_ kind: String, point: CGPoint = .zero, end: CGPoint = .zero,
                    duration: Double = 0.025, text: String = "") throws -> Step {
            Step(record: try ViloxNativeEvents.record(forOperation: kind, point: point, end: end,
                                                     duration: duration, text: text, orientation: source.orientation))
        }
        switch operation {
        case "tap":
            let point = try selectedPoint(params, source, requestId: requestId, targetGuard: targetGuard)
            var tap = try record("tap", point: point)
            if let guardValue = params["visualGuard"] {
                guard let size = source.viewport["physicalSize"] as? [Int], let x = params["x"] as? Double, let y = params["y"] as? Double else { throw NativeVisualGuard.Failure.invalid }
                let bounds = try NativeVisualGuard.bounds(guardValue, width: size[0], height: size[1], x: x, y: y)
                // Record construction and all potentially slow preflight reads
                // finish first. Fresh pixel/geometry checks run immediately
                // before the one owned native dispatch, without a second tree.
                tap.before = { try self.validateVisualPixels(source, bounds: bounds) }
            }
            return [tap]
        case "type":
            guard let text = params["text"] as? String else { throw ViloxError.invalid("resolved text required") }
            let point = try selectedPoint(params, source, requestId: requestId, targetGuard: targetGuard)
            guard let selector = params["selector"] as? [String: String],
                  let index = source.nodes.firstIndex(where: { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }) else {
                throw ViloxError.invalid("captured editable target required")
            }
            guard let target = source.targets[index] else { throw ViloxError.invalid("captured editable binding is ambiguous") }
            let app = XCUIApplication(bundleIdentifier: source.app)
            let replace = params["replace"] as? Bool ?? false
            let originalValue = replace ? "" : (try ViloxNativeEvents.textState(for: target, application: app, expectedValue: nil)["value"] as? String ?? "")
            let expected = originalValue + text
            let identity = source.nativeIdentities[index]
            func hasFocus() throws -> Bool {
                try ViloxNativeEvents.keyboardFocus(for: target, application: app, expectedIdentity: identity).boolValue
            }
            func focused() throws {
                guard try hasFocus() else { throw ViloxError.invalid("captured target lost native keyboard focus") }
            }
            var steps: [Step] = []
            if try !hasFocus() {
                var tap = try record("tap", point: point)
                tap.after = focused
                steps.append(tap)
            }
            if replace {
                var clear = try record("clearText")
                clear.before = focused
                clear.after = {
                    _ = try ViloxNativeEvents.textState(for: target, application: app, expectedValue: "")
                }
                steps.append(clear)
            } else {
                var caret = try record("caretEnd")
                caret.before = focused
                steps.append(caret)
            }
            if !text.isEmpty {
                var type = try record("text", text: text)
                type.before = focused
                type.after = {
                    _ = try ViloxNativeEvents.textState(for: target, application: app, expectedValue: expected)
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
            return [try record("text", text: text)]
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
            return [Step(record: try ViloxNativeEvents.pinchRecord(atCenter: point, radius: radius / transform[0], scale: scale,
                                                                 duration: duration, orientation: source.orientation))]
        default: throw ViloxError.invalid("operation unsupported")
        }
    }

    func execute(_ command: [String: Any], task: ExecutionSession.Task,
                 completion: @escaping (NativeExecutionReply) -> Void) {
        dispatchPrecondition(condition: .onQueue(.main))
        let requestId = task.requestId ?? ""
        func terminal(_ status: String, _ code: String? = nil, partial: Bool = false) {
            if let reply = session.finish(task, status: status, code: code, partial: partial) { completion(reply) }
        }
        do { try session.checkActive(task) }
        catch { terminal("rejected", "NATIVE_SESSION_STOPPING"); return }
        guard let operation = command["operation"] as? String, let params = command["params"] as? [String: Any],
              let target = params["app"] as? String, allowed.contains(target) else {
            terminal("rejected", "NATIVE_APP_OUTSIDE_SCOPE"); return
        }
        if params["visualGuard"] != nil && (operation != "tap" || params["selector"] != nil) {
            terminal("rejected", "NATIVE_VISUAL_GUARD_INVALID"); return
        }
        let app = XCUIApplication(bundleIdentifier: target)
        if operation == "launch" || operation == "terminate" {
            do {
                if let arguments = params["arguments"] as? [String: String] { app.launchEnvironment = arguments }
                try session.checkActive(task)
            } catch { terminal("rejected", "NATIVE_SESSION_STOPPING"); return }
            do {
                let lifecycle = try ViloxNativeEvents.lifecycle(operation, application: app)
                guard lifecycle["dispatched"] as? Bool == true else {
                    terminal("rejected", "NATIVE_LIFECYCLE_REJECTED"); return
                }
                if operation == "launch" { current = target }
                let confirmed = lifecycle["confirmed"] as? Bool == true
                terminal(confirmed ? "completed" : "failed", confirmed ? nil : "NATIVE_LIFECYCLE_STATE_UNCONFIRMED", partial: !confirmed)
            } catch { terminal("interrupted", "NATIVE_LIFECYCLE_INTERRUPTED") }
            return
        }
        let steps: [Step]
        do {
            guard let observation = command["observation"] as? [String: Any],
                  let seq = observation["captureSeq"] as? String,
                  let source = captures.first(where: { $0.sequence == seq }),
                  source.sessionId == session.id, source.app == target,
                  observation["appContext"] as? String == source.app,
                  observation["sessionId"] as? String == source.sessionId,
                  try jsonBytes(observation["viewport"] ?? [:]) == jsonBytes(source.viewport) else {
                terminal("rejected", "NATIVE_CAPTURE_SESSION_CHANGED"); return
            }
            let geometry = try ViloxNativeEvents.geometry(for: app)
            guard geometry["foreground"] as? Bool == true,
                  geometry["orientation"] as? Int == source.orientation,
                  let logical = source.viewport["logicalSize"] as? [Int], logical.count == 2,
                  geometry["width"] as? Double == Double(logical[0]),
                  geometry["height"] as? Double == Double(logical[1]) else {
                terminal("rejected", "NATIVE_APP_OR_GEOMETRY_CHANGED"); return
            }
            if operation == "background" {
                if let duration = params["durationMs"] as? Double,
                   !duration.isFinite || duration < 0 || duration > 10000 || duration.rounded() != duration {
                    terminal("rejected", "NATIVE_BACKGROUND_DURATION_INVALID"); return
                }
                background(app, params: params, task: task, completion: completion)
                return
            }
            steps = try prepare(operation, params, source, requestId: requestId, targetGuard: command["targetGuard"] as? [String: Any])
        } catch NativeTargetValidation.Failure.changed {
            terminal("rejected", "NATIVE_TARGET_CHANGED"); return
        } catch { terminal("rejected", "NATIVE_PREFLIGHT_REJECTED"); return }
        var completed = 0
        var finished = false
        func finish(_ status: String, _ code: String? = nil) {
            guard !finished else { return }
            finished = true
            terminal(status, code, partial: completed > 0)
        }
        func next() {
            guard !finished else { return }
            guard completed < steps.count else { finish("completed"); return }
            let step = steps[completed]
            let stepIndex = completed
            do { try step.before?() }
            catch { finish(completed == 0 ? "rejected" : "failed", "NATIVE_TARGET_PRECONDITION_CHANGED"); return }
            do { try session.checkActive(task) }
            catch { finish(completed == 0 ? "rejected" : "failed", "NATIVE_SESSION_STOPPING"); return }
            do {
                Self.inputLog.notice("event=record_submit request=\(requestId, privacy: .public) step=\(stepIndex)")
                try ViloxNativeEvents.submitRecord(step.record, completion: { success, _ in
                    DispatchQueue.main.async {
                        Self.inputLog.notice("event=record_complete request=\(requestId, privacy: .public) step=\(stepIndex) success=\(success)")
                        guard !finished else { return }
                        // The callback reports failure without proving every
                        // contact closed. Only a local Runner restart is safe.
                        guard success else { finish("interrupted", "NATIVE_EVENT_COMPLETION_UNCONFIRMED"); return }
                        completed += 1
                        do { try step.after?() }
                        catch { finish("failed", "NATIVE_READBACK_FAILED"); return }
                        next()
                    }
                })
            } catch { finish("interrupted", "NATIVE_EVENT_DISPATCH_INTERRUPTED") }
        }
        next()
    }

    private func background(_ app: XCUIApplication, params: [String: Any], task: ExecutionSession.Task,
                            completion: @escaping (NativeExecutionReply) -> Void) {
        var finished = false
        func terminal(_ status: String, _ code: String? = nil, partial: Bool = false) {
            guard !finished else { return }
            finished = true
            if let reply = session.finish(task, status: status, code: code, partial: partial) { completion(reply) }
        }
        do { try session.checkActive(task) }
        catch { terminal("rejected", "NATIVE_SESSION_STOPPING"); return }
        do {
            let lifecycle = try ViloxNativeEvents.lifecycle("background", application: app)
            guard lifecycle["dispatched"] as? Bool == true else {
                terminal("rejected", "NATIVE_BACKGROUND_NOT_DISPATCHED"); return
            }
            guard ViloxNativeEvents.confirmBackground(for: app) else {
                terminal("failed", "NATIVE_BACKGROUND_STATE_UNCONFIRMED", partial: true); return
            }
        } catch { terminal("interrupted", "NATIVE_BACKGROUND_INTERRUPTED"); return }
        guard let duration = params["durationMs"] as? Double else { terminal("completed"); return }
        let resume = DispatchWorkItem {
            self.session.onStop(task, nil)
            guard !finished else { return }
            do { try self.session.checkActive(task) }
            catch { terminal("failed", "NATIVE_SESSION_STOPPING", partial: true); return }
            do {
                let lifecycle = try ViloxNativeEvents.lifecycle("activate", application: app)
                guard lifecycle["dispatched"] as? Bool == true else {
                    terminal("failed", "NATIVE_BACKGROUND_PROCESS_UNAVAILABLE", partial: true); return
                }
                guard lifecycle["confirmed"] as? Bool == true else {
                    terminal("failed", "NATIVE_FOREGROUND_STATE_UNCONFIRMED", partial: true); return
                }
                terminal("completed")
            } catch { terminal("interrupted", "NATIVE_ACTIVATION_INTERRUPTED", partial: true) }
        }
        session.onStop(task) {
            // Home has already returned and this task is only waiting. There
            // is no outstanding SDK callback to fake or touch to abandon.
            resume.cancel()
            DispatchQueue.main.async { terminal("failed", "NATIVE_SESSION_STOPPING", partial: true) }
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + duration / 1000, execute: resume)
    }
}

// Both bookends use this pure projection of their own frozen raw nodes. No
// snapshot/AX getter or native target binding belongs in this conversion.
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
