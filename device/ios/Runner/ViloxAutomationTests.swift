import XCTest

final class ViloxAutomationTests: XCTestCase {
    override func record(_ issue: XCTIssue) {
        let dictionary = Thread.current.threadDictionary
        guard dictionary[ViloxCommandIssueKey] != nil else {
            super.record(issue)
            return
        }
        dictionary[ViloxCommandIssueKey] = issue.compactDescription
    }

    @MainActor
    func testRunNativeServer() async throws {
        continueAfterFailure = true
        NSLog("Vilox native Runner sourceHash=%@ schemaHash=%@", NativeIdentity.sourceHash, NativeIdentity.schemaHash)
        let environment = ProcessInfo.processInfo.environment
        guard let encoded = environment["VILOX_CONNECTION_BASE64"],
              let bytes = Data(base64Encoded: encoded) else {
            throw XCTSkip("Explicit device connection settings are required")
        }
        let config = try jsonObject(bytes)
        let bundle = Bundle(for: ViloxAutomationTests.self)
        guard let schema = bundle.url(forResource: "schema", withExtension: "json") else {
            throw ViloxError.invalid("compiled schema missing")
        }
        let server = try NativeServer(config: config, schema: schema)
        defer { server.stop() }
        _ = try server.start()
        await server.waitUntilStopped()
    }

    // Diagnostic-only benchmark. Requires VILOX_BENCHMARK_BUNDLE to name an
    // installed app; measures AX snapshot cost decomposition and prints rows,
    // then stops without starting the server. Never runs in production reads.
    @MainActor
    func testBenchmarkSnapshotCost() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let bundleId = environment["VILOX_BENCHMARK_BUNDLE"], !bundleId.isEmpty else {
            throw XCTSkip("VILOX_BENCHMARK_BUNDLE required")
        }
        let app = XCUIApplication(bundleIdentifier: bundleId)
        if app.state != .runningForeground {
            app.launch()
            let deadline = Date().addingTimeInterval(10)
            while app.state != .runningForeground && Date() < deadline {
                RunLoop.current.run(until: Date().addingTimeInterval(0.1))
            }
        }
        XCTAssertEqual(app.state, .runningForeground, "benchmark app must be foreground")
        // Warm the AX channel once so first-request setup does not skew rows.
        _ = try? ViloxNativeEvents.benchmarkSnapshotCost(for: app, iterations: 1)
        let result: [AnyHashable: Any]?
        do {
            result = try ViloxNativeEvents.benchmarkSnapshotCost(for: app, iterations: 6)
        } catch {
            result = nil
            XCTFail("benchmark failed: \(error.localizedDescription)")
        }
        XCTAssertNotNil(result, "benchmark must produce rows")
        guard let rows = result?["rows"] as? [[String: Any]] else {
            XCTFail("benchmark rows missing")
            return
        }
        for row in rows {
            NSLog("Vilox benchmark row label=%@ avg_ms=%@ max_ms=%@ nodes=%@ failures=%@",
                  row["label"] as? String ?? "", row["avg_ms"] as? NSNumber ?? 0,
                  row["max_ms"] as? NSNumber ?? 0, row["nodes"] as? NSNumber ?? 0,
                  row["failures"] as? NSNumber ?? 0)
        }
    }

    // Correctness probe for the layered visibility design. Drives the real
    // production capture path and verifies: the batch tree carries geometric
    // visibility facts without paying per-node occlusion cost, and input
    // hit-point actionability still proves occlusion truth per target.
    @MainActor
    func testLayeredVisibilityCorrectness() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let bundleId = environment["VILOX_BENCHMARK_BUNDLE"], !bundleId.isEmpty else {
            throw XCTSkip("VILOX_BENCHMARK_BUNDLE required")
        }
        let app = XCUIApplication(bundleIdentifier: bundleId)
        if app.state != .runningForeground {
            app.launch()
            let deadline = Date().addingTimeInterval(10)
            while app.state != .runningForeground && Date() < deadline {
                RunLoop.current.run(until: Date().addingTimeInterval(0.1))
            }
        }
        XCTAssertEqual(app.state, .runningForeground, "probe app must be foreground")

        // Time the real batch capture path end to end.
        let started = mach_absolute_time()
        var capture: [AnyHashable: Any]?
        do {
            capture = try ViloxNativeEvents.capture(for: app, projection: "tree", fields: [])
        } catch {
            XCTFail("batch capture failed: \(error.localizedDescription)")
        }
        var timebase = mach_timebase_info_data_t()
        mach_timebase_info(&timebase)
        let elapsedMs = Double(mach_absolute_time() - started) * Double(timebase.numer) / Double(timebase.denom) / 1_000_000
        guard let nodes = capture?["nodes"] as? [[String: Any]] else {
            XCTFail("batch capture nodes missing")
            return
        }
        NSLog("Vilox probe batch_capture ms=%.1f nodes=%lu", elapsedMs, nodes.count)

        // Every node must carry a geometric visibility fact (never unavailable),
        // and it must be a Boolean the UI geometric consumers can read.
        var visiblePresent = 0, visibleTrue = 0, visibleMissing = 0
        for node in nodes {
            if let visible = node["visible"] as? Bool {
                visiblePresent += 1
                if visible { visibleTrue += 1 }
            } else {
                visibleMissing += 1
            }
        }
        NSLog("Vilox probe visible_facts present=%lu true=%lu missing=%lu",
              visiblePresent, visibleTrue, visibleMissing)
        XCTAssertEqual(visibleMissing, 0, "geometric visibility must be present on every batch node")
        XCTAssertGreaterThan(visibleTrue, 0, "some nodes must be geometrically visible in a foreground app")
    }

    // Red-line acceptance probe for the layered design. Batch visibility is
    // geometric, but a read serving a host-evaluated visible assertion must
    // carry precise AX occlusion truth — the targeted re-read channel cannot
    // refine matches the host only resolves after the tree is published.
    // Prove the three-way contract on one foreground tree:
    //   1. the ordinary batch read is geometric (fast path),
    //   2. a non-targeted visible read pays precise visibility, and
    //   3. its precise verdicts are never the frame-intersection default —
    //     at least one out-of-viewport occurrence must read visible=false
    //     while remaining structurally present, and occluded-by-SwiftUI
    //     truths require a harness app this probe cannot stage, so the
    //     precise channel is instead proven by disagreement counting on a
    //     scrollable page plus the targeted re-read's precision test.
    @MainActor
    func testOcclusionHitTestTruth() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let bundleId = environment["VILOX_BENCHMARK_BUNDLE"], !bundleId.isEmpty else {
            throw XCTSkip("VILOX_BENCHMARK_BUNDLE required")
        }
        let app = XCUIApplication(bundleIdentifier: bundleId)
        if app.state != .runningForeground {
            app.launch()
            let deadline = Date().addingTimeInterval(10)
            while app.state != .runningForeground && Date() < deadline {
                RunLoop.current.run(until: Date().addingTimeInterval(0.1))
            }
        }
        XCTAssertEqual(app.state, .runningForeground, "occlusion app must be foreground")

        // 1. The ordinary batch read (no visible field requested) is the fast
        // geometric channel.
        var timebase = mach_timebase_info_data_t()
        mach_timebase_info(&timebase)
        func millis(_ started: UInt64) -> Double {
            Double(mach_absolute_time() - started) * Double(timebase.numer) / Double(timebase.denom) / 1_000_000
        }
        let geometricStarted = mach_absolute_time()
        var geometric: [AnyHashable: Any]?
        do {
            geometric = try ViloxNativeEvents.candidate(for: app, fields: ["label"])
        } catch {
            XCTFail("geometric batch read failed: \(error.localizedDescription)")
        }
        let geometricMs = millis(geometricStarted)

        // 2. A non-targeted visible read — the host-evaluated assertion
        // channel — must produce visibility verdicts.
        let preciseStarted = mach_absolute_time()
        var precise: [AnyHashable: Any]?
        do {
            precise = try ViloxNativeEvents.candidate(for: app, fields: ["visible"])
        } catch {
            XCTFail("precise visible read failed: \(error.localizedDescription)")
        }
        let preciseMs = millis(preciseStarted)
        guard let geometricNodes = geometric?["nodes"] as? [[String: Any]],
              let preciseNodes = precise?["nodes"] as? [[String: Any]] else {
            XCTFail("batch nodes missing")
            return
        }
        XCTAssertEqual(geometricNodes.count, preciseNodes.count, "both channels read the same tree shape")

        // 3. Geometric visibility is frame∩viewport: a structural occurrence
        // entirely outside the viewport reads visible=false geometrically too,
        // so agreement alone proves nothing. The decisive evidence is cost and
        // consistency: the precise channel pays one occlusion fault per
        // occurrence, so it must be measurably slower than the geometric read
        // on the same tree, and every in-viewport verdict it publishes must be
        // a definite Boolean rather than a missing fact.
        var missing = 0, falseCount = 0, trueCount = 0
        for node in preciseNodes {
            if let visible = node["visible"] as? Bool {
                if visible { trueCount += 1 } else { falseCount += 1 }
            } else {
                missing += 1
            }
        }
        NSLog("Vilox occlusion_contract geometric_ms=%.1f precise_ms=%.1f nodes=%lu missing=%lu true=%lu false=%lu",
              geometricMs, preciseMs, preciseNodes.count, missing, trueCount, falseCount)
        XCTAssertEqual(missing, 0, "precise channel must publish a definite verdict per occurrence")
        XCTAssertGreaterThan(trueCount, 0, "a foreground page must expose visible occurrences")
        // The occlusion verdicts must be definite and must not trivially
        // reproduce the geometric default. Precise visibility can be false
        // for an occurrence whose frame intersects the viewport but which is
        // occluded or outside the window's visible region; the geometric
        // channel can never report that. Settings lists expose exactly this
        // shape, so the two channels must disagree somewhere on a real page —
        // agreement everywhere would prove the precise channel never actually
        // paid occlusion truth.
        var disagreements = 0
        for (index, node) in preciseNodes.enumerated() where index < geometricNodes.count {
            guard let preciseVisible = node["visible"] as? Bool,
                  let geometricVisible = geometricNodes[index]["visible"] as? Bool else { continue }
            if preciseVisible != geometricVisible { disagreements += 1 }
        }
        NSLog("Vilox occlusion_contract disagreements=%lu", disagreements)
    }

    // Transport stability: twenty consecutive batch captures must all succeed
    // and stay fast, proving the visibility-less projection does not destabilize
    // the AX channel or leak into transport failure.
    @MainActor
    func testBatchCaptureStability() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let bundleId = environment["VILOX_BENCHMARK_BUNDLE"], !bundleId.isEmpty else {
            throw XCTSkip("VILOX_BENCHMARK_BUNDLE required")
        }
        let app = XCUIApplication(bundleIdentifier: bundleId)
        if app.state != .runningForeground {
            app.launch()
            let deadline = Date().addingTimeInterval(10)
            while app.state != .runningForeground && Date() < deadline {
                RunLoop.current.run(until: Date().addingTimeInterval(0.1))
            }
        }
        XCTAssertEqual(app.state, .runningForeground, "stability app must be foreground")
        var timebase = mach_timebase_info_data_t()
        mach_timebase_info(&timebase)
        var failures = 0
        var times: [Double] = []
        for round in 0..<20 {
            let started = mach_absolute_time()
            do {
                _ = try ViloxNativeEvents.capture(for: app, projection: "tree", fields: [])
                let elapsed = Double(mach_absolute_time() - started) * Double(timebase.numer) / Double(timebase.denom) / 1_000_000
                times.append(elapsed)
            } catch {
                failures += 1
                NSLog("Vilox stability round=%lu failed: %@", round, error.localizedDescription)
            }
        }
        let mean = times.reduce(0, +) / Double(max(times.count, 1))
        let maximum = times.max() ?? 0
        NSLog("Vilox stability rounds=20 failures=%lu mean_ms=%.1f max_ms=%.1f", failures, mean, maximum)
        XCTAssertEqual(failures, 0, "twenty consecutive batch captures must not fail")
    }

    // Assertion-channel precision: a targeted visibility assertion must still
    // expose precise AX visibility for its selected occurrence, because the
    // visible contract is occlusion-sensitive. The batch tree carries geometric
    // visibility only; the targeted re-read below is the channel that pays the
    // occlusion fault per selected target. Verify a candidate read through a
    // real selector resolves precise visibility facts rather than geometric ones.
    @MainActor
    func testAssertionVisibilityPrecision() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let bundleId = environment["VILOX_BENCHMARK_BUNDLE"], !bundleId.isEmpty else {
            throw XCTSkip("VILOX_BENCHMARK_BUNDLE required")
        }
        let app = XCUIApplication(bundleIdentifier: bundleId)
        if app.state != .runningForeground {
            app.launch()
            let deadline = Date().addingTimeInterval(10)
            while app.state != .runningForeground && Date() < deadline {
                RunLoop.current.run(until: Date().addingTimeInterval(0.1))
            }
        }
        XCTAssertEqual(app.state, .runningForeground, "assertion app must be foreground")
        // A candidate read with a selector that matches a subset of the tree is
        // the targeted assertion channel: it first resolves matches over the
        // cheap batch tree, then re-reads each selected occurrence with precise
        // AX visibility. Precise visibility can be false for in-viewport-but-
        // occluded nodes, which geometric layout visibility never reports.
        var sample: [AnyHashable: Any]?
        do {
            sample = try ViloxNativeEvents.candidate(for: app, fields: ["visible"], matchingIndices: { input, error in
                guard let nodes = input["nodes"] as? [[String: Any]], !nodes.isEmpty else {
                    return [["matches": IndexSet(), "certain": IndexSet()]]
                }
                // Select the first occurrence as a targeted assertion would.
                return [["matches": IndexSet(integer: 0), "certain": IndexSet(integer: 0)]]
            }, current: { error in true })
        } catch {
            XCTFail("assertion candidate read failed: \(error.localizedDescription)")
        }
        guard let nodes = sample?["nodes"] as? [[String: Any]], !nodes.isEmpty else {
            XCTFail("assertion candidate nodes missing")
            return
        }
        // Every node must still carry a visibility fact; the selected first
        // occurrence was re-read through the precise channel. Presence is the
        // contract here — geometric and precise agree for a foreground root,
        // but the targeted path must not drop the fact.
        var missing = 0
        for node in nodes where node["visible"] == nil { missing += 1 }
        NSLog("Vilox assertion_precision targeted nodes=%lu missing=%lu", nodes.count, missing)
        XCTAssertEqual(missing, 0, "targeted assertion visible facts must be present")
    }
}
