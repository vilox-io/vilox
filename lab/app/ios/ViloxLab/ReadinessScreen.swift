import SwiftUI
import UIKit

struct ReadinessScreen: View {
    @State private var mode = "unrelated"
    @State private var episode = 0
    @State private var phase = "idle"
    @State private var hits = 0
    @State private var early = 0
    @State private var blocked = 0

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(["unrelated", "moving", "delayed", "overlay"], id: \.self) { value in
                    Button(value) { mode = value; episode = 0; phase = "idle" }
                        .accessibilityIdentifier("lab-ready-mode-\(value)")
                }
                Button("Start episode") {
                    hits = 0; early = 0; blocked = 0
                    phase = "running"; episode += 1
                }.accessibilityIdentifier("lab-ready-arm")
                Text("Phase: \(phase)").accessibilityIdentifier("lab-ready-phase")
                HStack {
                    ZStack(alignment: .topLeading) {
                        ReadinessTarget(mode: mode, episode: episode,
                            enabled: episode > 0 && (mode != "delayed" || phase == "ready"),
                            onHit: { hits += 1; if mode != "unrelated", phase != "ready" { early += 1 } },
                            onReady: { phase = "ready" })
                        if mode == "overlay", phase == "running" {
                            Color.black.opacity(0.4).contentShape(Rectangle()).onTapGesture { blocked += 1 }
                                .accessibilityIdentifier("lab-ready-blocker")
                        }
                    }.frame(width: 260, height: 64)
                    if mode == "unrelated", episode > 0 { ProgressView().accessibilityIdentifier("lab-ready-spinner") }
                }
                Text("Target hits: \(hits)").accessibilityIdentifier("lab-ready-hits")
                Text("Early hits: \(early)").accessibilityIdentifier("lab-ready-early")
                Text("Blocker hits: \(blocked)").accessibilityIdentifier("lab-ready-blocker-hits")
            }.padding()
        }
        .task(id: "\(mode):\(episode)") {
            guard episode > 0, mode != "unrelated", mode != "moving" else { return }
            do { try await Task.sleep(nanoseconds: 1_800_000_000) }
            catch { return }
            phase = "ready"
        }
    }
}

/// A UIKit animation completion, rather than a timer, records the moving
/// target's actual animation end. XCTest observes the ordinary native UIButton.
private struct ReadinessTarget: UIViewRepresentable {
    let mode: String
    let episode: Int
    let enabled: Bool
    let onHit: () -> Void
    let onReady: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }
    func makeUIView(context: Context) -> UIView {
        let view = UIView()
        let button = UIButton(type: .system)
        button.setTitle("Target", for: .normal)
        button.accessibilityIdentifier = "lab-ready-target"
        button.frame = CGRect(x: 0, y: 0, width: 110, height: 44)
        button.addAction(UIAction { [weak coordinator = context.coordinator] _ in coordinator?.parent.onHit() }, for: .touchUpInside)
        view.addSubview(button); context.coordinator.button = button
        return view
    }
    func updateUIView(_ view: UIView, context: Context) {
        let coordinator = context.coordinator
        coordinator.parent = self
        guard let button = coordinator.button else { return }
        button.isEnabled = enabled
        let key = "\(mode):\(episode)"
        guard coordinator.key != key else { return }
        coordinator.animator?.stopAnimation(true)
        coordinator.key = key
        button.frame.origin.x = mode == "moving" ? 140 : 0
        guard episode > 0, mode == "moving" else { return }
        let animator = UIViewPropertyAnimator(duration: 1.8, curve: .linear) { button.frame.origin.x = 0 }
        animator.addCompletion { [weak coordinator] position in
            guard position == .end, let coordinator, coordinator.key == key else { return }
            coordinator.parent.onReady()
        }
        coordinator.animator = animator
        animator.startAnimation()
    }
    static func dismantleUIView(_ view: UIView, coordinator: Coordinator) { coordinator.animator?.stopAnimation(true) }
    final class Coordinator {
        var parent: ReadinessTarget
        weak var button: UIButton?
        var animator: UIViewPropertyAnimator?
        var key = ""
        init(_ parent: ReadinessTarget) { self.parent = parent }
    }
}
