import XCTest
import UIKit

/// Every substep belongs to one admission. A fence prevents later substeps.
final class NativeExecutor {
    private struct Capture {
        let sequence: String
        let epoch: String
        let app: String
        let orientation: Int
        let viewport: [String: Any]
        let nodes: [[String: Any]]
    }
    private struct Step { let record: Any; let contact: Bool }
    private let journal: NativeJournal
    private let allowed: [String]
    private var current: String
    private var sequence: UInt64 = 0
    private var captures: [Capture] = []
    private var busy = false

    init(journal: NativeJournal, config: [String: Any]) throws {
        self.journal = journal
        allowed = config["allowedApps"] as? [String] ?? []
        guard let first = allowed.first else { throw ViloxError.invalid("explicit allowed Apps required") }
        current = first
    }

    private func capture(_ app: String) throws -> (Capture, Data) {
        let value = try ViloxNativeEvents.capture(for: XCUIApplication(bundleIdentifier: app))
        guard let geometry = value["geometry"] as? [String: Any],
              let orientation = geometry["orientation"] as? Int,
              let logicalWidth = geometry["width"] as? Double,
              let logicalHeight = geometry["height"] as? Double,
              let width = value["width"] as? Int, let height = value["height"] as? Int,
              let png = value["png"] as? Data,
              let rawNodes = value["nodes"] as? [[String: Any]],
              logicalWidth > 0, logicalHeight > 0, width > 0, height > 0,
              sequence < UInt64.max else { throw ViloxError.invalid("native capture unavailable") }
        let scaleX = Double(width) / logicalWidth
        let scaleY = Double(height) / logicalHeight
        guard abs(scaleX - scaleY) < 0.01 else { throw ViloxError.invalid("screen and application coordinate systems differ") }
        sequence += 1
        let seq = String(sequence)
        var nodes: [[String: Any]] = []
        for (index, raw) in rawNodes.enumerated() {
            guard let bounds = raw["bounds"] as? [Double], bounds.count == 4 else { throw ViloxError.invalid("native node bounds") }
            var node = raw
            node["bounds"] = [max(0, min(width, Int(floor(bounds[0] * scaleX)))),
                              max(0, min(height, Int(floor(bounds[1] * scaleY)))),
                              max(0, min(width, Int(ceil(bounds[2] * scaleX)))),
                              max(0, min(height, Int(ceil(bounds[3] * scaleY))))]
            node["nodeId"] = seq + ":" + String(index)
            node["package"] = app
            node["children"] = []
            nodes.append(node)
        }
        let viewport: [String: Any] = ["physicalSize": [width, height],
                                      "logicalSize": [Int(logicalWidth), Int(logicalHeight)],
                                      "orientation": width > height ? "landscape" : "portrait",
                                      "transform": [scaleX, 0, 0, scaleY, 0, 0]]
        return (Capture(sequence: seq, epoch: try journal.epoch(),
                        app: geometry["foreground"] as? Bool == true ? app : "unknown",
                        orientation: orientation, viewport: viewport, nodes: nodes), png)
    }

    func observe() throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        guard !busy else { throw ViloxError.invalid("native input active; no settled capture") }
        let (frame, png) = try capture(current)
        captures.append(frame)
        if captures.count > 8 { captures.removeFirst(captures.count - 8) }
        return ["tree": frame.nodes, "screenshot": png.base64EncodedString(),
                "appContext": frame.app, "viewport": frame.viewport,
                "captureSeq": frame.sequence, "providerInstance": journal.providerInstance,
                "epoch": frame.epoch]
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

    private func selectedPoint(_ params: [String: Any], _ source: Capture, _ live: Capture) throws -> CGPoint {
        if let x = params["x"] as? Double, let y = params["y"] as? Double {
            return try logicalPoint([x, y], source)
        }
        guard let selector = params["selector"] as? [String: String], !selector.isEmpty,
              selector.keys.allSatisfy({ ["id", "text", "nodeId"].contains($0) }) else {
            throw ViloxError.invalid("selector required")
        }
        let matches = source.nodes.filter { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }
        guard matches.count == 1, matches[0]["enabled"] as? Bool == true,
              matches[0]["clickable"] as? Bool == true else { throw ViloxError.invalid("selector must match one hittable element") }
        let node = matches[0]
        // A capture-local node ID never becomes an index in a fresh tree.
        let keys = ["id", "text", "class", "bounds", "sensitive", "enabled", "clickable"]
        let identity = try jsonBytes(node.filter { keys.contains($0.key) })
        let liveMatches = try live.nodes.filter { try jsonBytes($0.filter { keys.contains($0.key) }) == identity }
        guard liveMatches.count == 1, let bounds = node["bounds"] as? [Int], bounds.count == 4,
              bounds[2] > bounds[0], bounds[3] > bounds[1] else { throw ViloxError.invalid("selected element changed since capture") }
        return try logicalPoint([Double(bounds[0] + bounds[2]) / 2, Double(bounds[1] + bounds[3]) / 2], source)
    }

    private func prepare(_ operation: String, _ params: [String: Any], _ source: Capture, _ live: Capture) throws -> [Step] {
        func record(_ kind: String, point: CGPoint = .zero, end: CGPoint = .zero,
                    duration: Double = 0.025, text: String = "") throws -> Step {
            Step(record: try ViloxNativeEvents.record(forOperation: kind, point: point, end: end,
                                                     duration: duration, text: text, orientation: source.orientation),
                 contact: kind != "text")
        }
        switch operation {
        case "tap": return [try record("tap", point: selectedPoint(params, source, live))]
        case "type":
            guard let text = params["text"] as? String else { throw ViloxError.invalid("resolved text required") }
            return [try record("tap", point: selectedPoint(params, source, live)), try record("text", text: text)]
        case "key":
            let text: String
            switch params["key"] as? String {
            case "Enter": text = "\n"
            case "Backspace": text = XCUIKeyboardKey.delete.rawValue
            default: throw ViloxError.invalid("key unsupported")
            }
            return [try record("text", text: text)]
        case "swipe", "gesture":
            guard let from = params["from"] as? [Double], let to = params["to"] as? [Double] else {
                throw ViloxError.invalid("gesture malformed")
            }
            let duration = (params["durationMs"] as? Double ?? 300) / 1000
            guard duration >= 0.05, duration <= 10 else { throw ViloxError.invalid("gesture duration outside budget") }
            return [try record("swipe", point: logicalPoint(from, source), end: logicalPoint(to, source), duration: duration)]
        default: throw ViloxError.invalid("operation unsupported")
        }
    }

    func execute(_ command: [String: Any], admitted: [String: Any], completion: @escaping ([String: Any]) -> Void) {
        dispatchPrecondition(condition: .onQueue(.main))
        func unknown() { var result = admitted; result["outcome"] = "unknown"; completion(result) }
        func reject(_ basis: String) {
            do { completion(try journal.finish(admitted, outcome: "rejected_before_effect", basis: basis)) }
            catch { unknown() }
        }
        guard !busy else { reject("native_lane_busy"); return }
        guard let operation = command["operation"] as? String, let params = command["params"] as? [String: Any],
              let target = params["app"] as? String, allowed.contains(target) else { reject("App outside explicit bootstrap scope"); return }
        let app = XCUIApplication(bundleIdentifier: target)
        if operation == "launch" || operation == "terminate" {
            busy = true
            defer { busy = false }
            do {
                if let arguments = params["arguments"] as? [String: String] { app.launchEnvironment = arguments }
                let dispatched = try journal.dispatch(admitted, activeContact: false) {
                    _ = try ViloxNativeEvents.lifecycle(operation, application: app)
                }
                if !dispatched { reject("epoch_changed_before_lifecycle"); return }
                if operation == "launch" { current = target }
                completion(try journal.finish(admitted, outcome: "native_settled_ok", basis: "xctest_lifecycle_return_and_final_process_state"))
            } catch { unknown() }
            return
        }
        let steps: [Step]
        do {
            guard let observation = command["observation"] as? [String: Any],
                  let seq = observation["captureSeq"] as? String,
                  let source = captures.first(where: { $0.sequence == seq }),
                  source.epoch == (try journal.epoch()), source.app == target,
                  observation["providerInstance"] as? String == journal.providerInstance,
                  observation["epoch"] as? String == source.epoch,
                  try jsonBytes(observation["viewport"] ?? [:]) == jsonBytes(source.viewport) else {
                reject("capture_identity_or_epoch_changed"); return
            }
            let (live, _) = try capture(target)
            guard live.app == target, live.orientation == source.orientation,
                  try jsonBytes(live.viewport) == jsonBytes(source.viewport) else { reject("application_or_geometry_changed"); return }
            steps = try prepare(operation, params, source, live)
        } catch { reject("native_preflight_rejected"); return }
        busy = true
        var completed = 0
        var finished = false
        func finishUnknown() {
            guard !finished else { return }
            finished = true
            // An unknown dispatch has no trustworthy completion. Keep the lane and journal open.
            unknown()
        }
        func next() {
            guard !finished else { return }
            guard completed < steps.count else {
                do {
                    let result = try journal.finish(admitted, outcome: "native_settled_ok", basis: "all_xctest_event_completions_success_with_closed_paths")
                    finished = true; busy = false; completion(result)
                } catch { finishUnknown() }
                return
            }
            let step = steps[completed]
            do {
                let dispatched = try journal.dispatch(admitted, activeContact: step.contact) {
                    _ = try ViloxNativeEvents.submitRecord(step.record, completion: { success, _ in
                        DispatchQueue.main.async {
                            guard !finished else { return }
                            guard success else { finishUnknown(); return }
                            completed += 1
                            do { try self.journal.progress(admitted, activeContact: false) }
                            catch { finishUnknown(); return }
                            next()
                        }
                    })
                }
                if !dispatched {
                    let result = try journal.finish(admitted, outcome: completed == 0 ? "rejected_before_effect" : "native_settled_error",
                                                    basis: "epoch_changed_between_completed_native_steps", partial: completed > 0)
                    finished = true; busy = false; completion(result)
                }
            } catch { finishUnknown() }
        }
        next()
    }
}
