import SwiftUI

/// Launch arguments (spec.yaml app.launchArguments): `-labServer URL` style
/// arguments or environment variables of the same name.
enum LabConfig {
    static func value(_ key: String) -> String? {
        if let v = ProcessInfo.processInfo.environment[key] { return v }
        if let v = UserDefaults.standard.string(forKey: key) { return v }  // `-key value` launch argument
        return nil
    }
    static let server = (value("labServer") ?? "http://127.0.0.1:8787").trimmingCharacters(in: CharacterSet(charactersIn: "/"))
    static let renderDelay = value("labRenderDelay") ?? "random"
    static let run = value("labRun") ?? ""

    static func delayMs() -> Int {
        switch renderDelay {
        case "off": return 0
        case "random": return Int.random(in: 0...2000)
        default: return Int(renderDelay).map { min(max($0, 0), 10_000) } ?? Int.random(in: 0...2000)
        }
    }
}

/// Screen id -> title, in home-page order. Screens not yet implemented on iOS
/// render a placeholder so the navigation contract stays identical.
let screens: [(id: String, title: String)] = [
    ("login", "Login & Forms"), ("list", "Long List"), ("anim", "Animations"), ("overlay", "Overlays"),
    ("dup", "Duplicates"), ("gesture", "Gestures"), ("keyboard", "Keyboard"), ("hybrid", "Hybrid"),
    ("network", "Network"), ("lifecycle", "Lifecycle"), ("delay", "Random Delay"), ("shop", "Shop"),
]

@MainActor
final class LabState: ObservableObject {
    @Published var path: [String] = []
    @Published var deepLink: String?

    func open(_ url: URL) {
        deepLink = url.absoluteString
        guard url.scheme == "viloxlab", url.host == "screen" else { return }
        let screen = url.pathComponents.dropFirst().first
        path = screen.flatMap { s in screens.contains { $0.id == s } ? [s] : nil } ?? []
    }
}

@main
struct ViloxLabApp: App {
    @StateObject private var state = LabState()
    var body: some Scene {
        WindowGroup {
            NavigationStack(path: $state.path) {
                Home()
                    .navigationDestination(for: String.self) { ScreenHost(route: $0) }
            }
            .environmentObject(state)
            .onOpenURL { state.open($0) }
        }
    }
}

struct Home: View {
    @EnvironmentObject var state: LabState
    var body: some View {
        ScrollView {
            VStack(spacing: 8) {
                ForEach(screens, id: \.id) { s in
                    Button(s.title) { state.path.append(s.id) }
                        .buttonStyle(.borderedProminent)
                        .frame(maxWidth: .infinity)
                        .accessibilityIdentifier("lab-nav-\(s.id)")
                }
            }
            .padding()
        }
        .accessibilityIdentifier("lab-home")
        .navigationTitle("Vilox Lab")
    }
}

/// Shared chrome (lab-back, lab-screen-title) and the random render delay.
struct ScreenHost: View {
    let route: String
    @EnvironmentObject var state: LabState
    @State private var ready = false

    var title: String { screens.first { $0.id == route }?.title ?? route }

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Button("Back") { if !state.path.isEmpty { state.path.removeLast() } }
                    .accessibilityIdentifier("lab-back")
                Text(title).font(.title2).accessibilityIdentifier("lab-screen-title")
                Spacer()
            }
            .padding(.horizontal)
            ZStack {
                if ready { content } else { ProgressView().accessibilityIdentifier("lab-screen-loading") }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .navigationBarBackButtonHidden(true)
        .task {
            let ms = LabConfig.delayMs()
            if ms > 0 { try? await Task.sleep(nanoseconds: UInt64(ms) * 1_000_000) }
            ready = true
        }
    }

    @ViewBuilder var content: some View {
        switch route {
        case "login": LoginScreen()
        case "list": ListScreen()
        case "overlay": OverlayScreen()
        case "network": NetworkScreen()
        default: Text("Not implemented on iOS yet").accessibilityIdentifier("lab-not-implemented")
        }
    }
}
