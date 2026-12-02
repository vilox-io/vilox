import SwiftUI

/// Portable app.launch arguments are explicitly injected by the iOS executor
/// into XCUIApplication.launchEnvironment. Read that one device launch channel.
enum LabConfig {
    static func value(_ key: String) -> String? {
        return ProcessInfo.processInfo.environment[key]
    }
    static let server: String = {
        var s = value("labServer") ?? ""
        while s.hasSuffix("/") { s.removeLast() }
        return s
    }()
    static let renderDelay = value("labRenderDelay") ?? "random"
    static let startup = value("labStartup") == "on"
    static let run = value("labRun") ?? ""
    static let serverInstance = value("labServerInstance") ?? ""
    static let proxy = value("labProxy") ?? ""
    static let processId = "\(ProcessInfo.processInfo.processIdentifier):\(UUID().uuidString)"

    static func delayMs() -> Int {
        switch renderDelay {
        case "off": return 0
        case "random": return Int.random(in: 0...2000)
        default: return Int(renderDelay).map { min(max($0, 0), 10_000) } ?? Int.random(in: 0...2000)
        }
    }
}

/// Screen id -> title, in home-page order.
let screens: [(id: String, title: String)] = [
    ("login", "Login & Forms"), ("list", "Long List"), ("anim", "Animations"), ("overlay", "Overlays"),
    ("dup", "Duplicates"), ("gesture", "Gestures"), ("keyboard", "Keyboard"), ("hybrid", "Hybrid"),
    ("network", "Network"), ("lifecycle", "Lifecycle"), ("delay", "Random Delay"), ("shop", "Shop"),
    ("render", "Rendering"), ("components", "Components"), ("media", "Media"), ("startup", "Startup"),
]

func titleOf(_ route: String) -> String {
    if let s = screens.first(where: { $0.id == route }) { return s.title }
    if route.hasPrefix("detail/") { return "Product" }
    if route == "cart" { return "Cart" }
    if route == "orders" { return "Orders" }
    if route == "account" { return "My account" }
    if route == "profile" { return "Profile" }
    if route == "search" { return "Search" }
    if route == "panes" { return "Independent lists" }
    if route == "readiness" { return "Target readiness" }
    return route
}

@MainActor
final class LabState: ObservableObject {
    @Published var path: [String] = []
    @Published var deepLink: String?
    @Published var hybridFromWeb: String?
    @Published var resumes = 0
    @Published var account: AccountIdentity?
    var startupPending = LabConfig.startup
    let rotation = LabRotationState()
    let coldStarts: Int
    let crashSource = UserDefaults.standard.string(forKey: "labCrashSource") ?? "none"

    init() {
        // Persisted counter, incremented once per process start.
        let n = UserDefaults.standard.integer(forKey: "labColdStarts") + 1
        UserDefaults.standard.set(n, forKey: "labColdStarts")
        coldStarts = n
        if startupPending { path = ["startup"] }
    }

    func push(_ route: String) { path.append(route) }
    func pop() { if !path.isEmpty { path.removeLast() } }

    /// viloxlab://screen/{screen}[?from=...] opens that screen on top of home.
    func open(_ url: URL) {
        deepLink = url.absoluteString
        guard url.scheme == "viloxlab", url.host == "screen" else { return }
        let screen = url.pathComponents.dropFirst().first
        if screen == "hybrid", let from = URLComponents(url: url, resolvingAgainstBaseURL: false)?
            .queryItems?.first(where: { $0.name == "from" })?.value {
            hybridFromWeb = from
        }
        path = screen.flatMap { s in screens.contains { $0.id == s } ? [s] : nil } ?? []
    }
}

@main
struct ViloxLabApp: App {
    @StateObject private var state = LabState()
    @StateObject private var shop = ShopStore()
    @Environment(\.scenePhase) private var phase
    @State private var wasBackground = false

    var body: some Scene {
        WindowGroup {
            NavigationStack(path: $state.path) {
                Home()
                    .navigationDestination(for: String.self) { ScreenHost(route: $0) }
            }
            .environmentObject(state)
            .environmentObject(shop)
            .onOpenURL { state.open($0) }
        }
        .onChange(of: phase) { now in
            if now == .background { wasBackground = true }
            if now == .active, wasBackground { wasBackground = false; state.resumes += 1 }
        }
    }
}

struct Home: View {
    @EnvironmentObject var state: LabState
    var body: some View {
        ScrollView {
            VStack(spacing: 8) {
                Text("Vilox Lab").font(.largeTitle)
                ForEach(screens, id: \.id) { s in
                    Button(s.title) { state.push(s.id) }
                        .buttonStyle(.borderedProminent)
                        .frame(maxWidth: .infinity)
                        .accessibilityIdentifier("lab-nav-\(s.id)")
                }
            }
            .padding()
        }
        .accessibilityIdentifier("lab-home")
        .toolbar(.hidden, for: .navigationBar)
    }
}

/// Shared chrome (lab-back, lab-screen-title) and the random render delay.
struct ScreenHost: View {
    let route: String
    @EnvironmentObject var state: LabState
    @State private var ready = false

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Button("Back") { state.pop() }
                    .accessibilityIdentifier("lab-back")
                Text(titleOf(route)).font(.title2).accessibilityIdentifier("lab-screen-title")
                Spacer()
            }
            .padding(.horizontal)
            ZStack {
                if ready { content } else { ProgressView().accessibilityIdentifier("lab-screen-loading") }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .navigationBarBackButtonHidden(true)
        .toolbar(.hidden, for: .navigationBar)
        .task {
            let ms = LabConfig.delayMs()
            if ms > 0 { try? await Task.sleep(nanoseconds: UInt64(ms) * 1_000_000) }
            ready = true
        }
    }

    @ViewBuilder var content: some View {
        switch route {
        case "login": LoginScreen()
        case "account", "profile", "search": AccountScreen(route: route)
        case "list": ListScreen()
        case "panes": IndependentListsScreen()
        case "anim": AnimScreen()
        case "readiness": ReadinessScreen()
        case "overlay": OverlayScreen()
        case "dup": DupScreen()
        case "gesture": GestureScreen()
        case "keyboard": KeyboardScreen()
        case "hybrid": HybridScreen()
        case "network": NetworkScreen()
        case "lifecycle": LifecycleScreen()
        case "delay": DelayScreen()
        case "shop": ShopScreen()
        case "render": RenderingScreen()
        case "components": ComponentsScreen()
        case "media": MediaScreen()
        case "startup": StartupScreen()
        case "cart": CartScreen()
        case "orders": OrdersScreen()
        default:
            if route.hasPrefix("detail/") { DetailScreen(productId: String(route.dropFirst("detail/".count))) }
            else { Text("Unknown screen: \(route)") }
        }
    }
}
