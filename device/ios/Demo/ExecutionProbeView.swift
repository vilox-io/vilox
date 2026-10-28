import SwiftUI

// Adversarial UI belongs to the Demo. The executor sees ordinary native views.
struct ExecutionProbeView: View {
    let scenario: String
    @State private var armed = false
    @State private var phase = "idle"
    @State private var tick = 0
    @State private var targetOffset: CGFloat = 0
    @State private var pulseOffset: CGFloat = 0
    @State private var targetEnabled = false
    @State private var occluded = false
    @State private var hits = 0
    @State private var blockerHits = 0
    @State private var earlyHits = 0

    var body: some View {
        VStack(spacing: 24) {
            Text("Execution probes").font(.title)
            Text(scenario).accessibilityIdentifier("probe-scenario")
            Button("Arm") {
                phase = "running"
                occluded = scenario == "overlay"
                armed = true
            }
            .disabled(armed)
            .accessibilityIdentifier("probe-arm")

            Rectangle().fill(Color.orange).frame(width: 48, height: 24)
                .offset(x: pulseOffset)
                .animation(.linear(duration: 0.04), value: pulseOffset)
                .accessibilityHidden(true)
            Text("Tick: \(tick)").accessibilityIdentifier("probe-tick")

            ZStack {
                Button("Target") {
                    hits += 1
                    if scenario != "unrelated_animation" && phase != "ready" {
                        earlyHits += 1
                    }
                }
                .frame(width: 180, height: 56)
                .buttonStyle(.borderedProminent)
                .disabled(scenario == "delayed_enabled" && !targetEnabled)
                .offset(x: targetOffset)
                .accessibilityIdentifier("probe-target")

                if occluded {
                    Button("Blocking overlay") { blockerHits += 1 }
                        .frame(width: 210, height: 72)
                        .background(Color.red)
                        .foregroundColor(.white)
                        .accessibilityIdentifier("probe-blocker")
                }
            }.frame(width: 340, height: 88)

            Text("Hits: \(hits)").accessibilityIdentifier("probe-hits")
            Text("Blocker hits: \(blockerHits)").accessibilityIdentifier("probe-blocker-hits")
            Text("Early hits: \(earlyHits)").accessibilityIdentifier("probe-early-hits")
            Text(phase).accessibilityIdentifier("probe-phase")
            Spacer()
        }
        .padding(24)
        .task(id: armed) {
            guard armed else { return }
            do { try await runScenario() }
            catch is CancellationError { }
            catch { phase = "fixture_error" }
        }
    }

    @MainActor private func runScenario() async throws {
        switch scenario {
        case "unrelated_animation":
            while !Task.isCancelled {
                tick += 1
                pulseOffset = tick.isMultiple(of: 2) ? -40 : 40
                try await Task.sleep(nanoseconds: 40_000_000)
            }
        case "moving_target":
            // Frequent real layout changes, followed by a stable final target.
            for step in 1...80 {
                try await Task.sleep(nanoseconds: 25_000_000)
                targetOffset = CGFloat(step)
                tick = step
            }
            phase = "ready"
        case "delayed_enabled":
            try await Task.sleep(nanoseconds: 2_000_000_000)
            targetEnabled = true
            phase = "ready"
        case "overlay":
            try await Task.sleep(nanoseconds: 2_000_000_000)
            occluded = false
            phase = "ready"
        default:
            phase = "unknown_scenario"
        }
    }
}
