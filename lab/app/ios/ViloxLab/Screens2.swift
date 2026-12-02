import SwiftUI
import WebKit
import UIKit
import Network

// ---- animations ----------------------------------------------------------

struct AnimScreen: View {
    @EnvironmentObject var state: LabState
    @State private var entered = false
    @State private var taps = 0
    @State private var detail = false
    @State private var confirmed = 0

    var body: some View {
        ZStack {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                HStack(spacing: 16) {
                    Button("Tap me") { taps += 1 }
                        .buttonStyle(.borderedProminent)
                        .offset(x: entered ? 0 : 300)
                        .opacity(entered ? 1 : 0)
                        .accessibilityIdentifier("lab-anim-enter")
                    // ProgressView spins forever: the screen never becomes idle.
                    ProgressView().accessibilityIdentifier("lab-anim-spinner")
                }
                Text("Taps: \(taps)").accessibilityIdentifier("lab-anim-count")
                Button("Open detail") { withAnimation(.easeInOut(duration: 0.6)) { detail = true } }
                    .accessibilityIdentifier("lab-anim-push")
                Text("Confirmed: \(confirmed)").accessibilityIdentifier("lab-anim-detail-result")
                if detail {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("Detail")
                        Button("Confirm") {
                            confirmed += 1
                            withAnimation(.easeInOut(duration: 0.6)) { detail = false }
                        }
                        .accessibilityIdentifier("lab-anim-detail-confirm")
                    }
                    .padding()
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(RoundedRectangle(cornerRadius: 12).fill(Color(.secondarySystemBackground)))
                    .transition(.move(edge: .trailing))
                }
                Button("Rotation fixture") { state.rotation.open() }.accessibilityIdentifier("lab-rotation-open")
                Button("Target readiness") { state.push("readiness") }.accessibilityIdentifier("lab-anim-readiness-open")
            }
            .padding()
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        RotationFixtureOverlay(model: state.rotation)
        }
        .onDisappear { state.rotation.leave() }
        .onAppear { withAnimation(.easeOut(duration: 1.2)) { entered = true } }
    }
}

// ---- duplicates ----------------------------------------------------------

func randomHex() -> String { String(format: "%08x", UInt32.random(in: 0...UInt32.max)) }

struct DupScreen: View {
    @State private var rows = Array(0..<10)
    @State private var ids: [Int: String] = Dictionary(uniqueKeysWithValues: (0..<10).map { ($0, randomHex()) })
    @State private var result = "Deleted: none"

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                Button("Shuffle ids") { ids = Dictionary(uniqueKeysWithValues: (0..<10).map { ($0, randomHex()) }) }
                    .accessibilityIdentifier("lab-dup-shuffle")
                Text(result).accessibilityIdentifier("lab-dup-result")
                Text("Remaining: \(rows.count)").accessibilityIdentifier("lab-dup-count")
                ForEach(rows, id: \.self) { n in
                    HStack {
                        Text("Item \(n)")
                        Spacer()
                        Button("删除") {
                            rows.removeAll { $0 == n }
                            result = "Deleted: Item \(n)"
                        }
                        .buttonStyle(.bordered)
                        .accessibilityIdentifier("lab-dup-delete-\(ids[n] ?? "")")
                    }
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("lab-dup-row-\(n)")
                }
            }
            .padding()
        }
    }
}

// ---- gestures ------------------------------------------------------------

struct GestureScreen: View {
    @State private var order = ["A", "B", "C", "D", "E"]
    @State private var dragging: String?
    @State private var dragOffset: CGFloat = 0
    @State private var scale: CGFloat = 1
    @State private var baseScale: CGFloat = 1
    @State private var menu = false
    @State private var menuResult = "none"
    @State private var doubles = 0
    @State private var singles = 0
    private let rowHeight: CGFloat = 56

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                Text("Order: \(order.joined(separator: ","))").accessibilityIdentifier("lab-reorder-order")
                VStack(spacing: 0) {
                    ForEach(order, id: \.self) { letter in
                        let active = dragging == letter
                        Text(letter)
                            .padding(.leading, 16)
                            .frame(maxWidth: .infinity, minHeight: rowHeight, maxHeight: rowHeight, alignment: .leading)
                            .background(active ? Color(red: 0.78, green: 0.82, blue: 1) : Color(red: 0.95, green: 0.96, blue: 0.98))
                            .offset(y: active ? dragOffset : 0)
                            .zIndex(active ? 1 : 0)
                            .gesture(
                                DragGesture(minimumDistance: 4)
                                    .onChanged { value in dragging = letter; dragOffset = value.translation.height }
                                    .onEnded { value in
                                        if let from = order.firstIndex(of: letter) {
                                            let to = min(max(from + Int((value.translation.height / rowHeight).rounded()), 0), order.count - 1)
                                            if from != to { order.insert(order.remove(at: from), at: to) }
                                        }
                                        dragging = nil; dragOffset = 0
                                    }
                            )
                            .accessibilityIdentifier("lab-reorder-\(letter)")
                    }
                }
                ZStack {
                    Color(red: 1, green: 0.97, blue: 0.93)
                    Rectangle().fill(Color.orange).frame(width: 80, height: 80).scaleEffect(scale)
                }
                .frame(height: 200)
                .contentShape(Rectangle())
                .gesture(
                    MagnificationGesture()
                        .onChanged { value in scale = min(max(baseScale * value, 0.5), 4) }
                        .onEnded { _ in baseScale = scale }
                )
                .accessibilityIdentifier("lab-gesture-image")
                Text(String(format: "Scale: %.1f", Double(scale))).accessibilityIdentifier("lab-gesture-scale")
                // Custom menu (not .contextMenu) so the items carry spec ids.
                Text("Long press me")
                    .padding()
                    .background(RoundedRectangle(cornerRadius: 8).fill(Color.accentColor.opacity(0.2)))
                    .onLongPressGesture(minimumDuration: 0.5) { menu = true }
                    .accessibilityAddTraits(.isButton)
                    .accessibilityIdentifier("lab-gesture-press")
                if menu {
                    VStack(alignment: .leading, spacing: 4) {
                        Button("复制") { menuResult = "复制"; menu = false }.accessibilityIdentifier("lab-menu-copy")
                        Button("分享") { menuResult = "分享"; menu = false }.accessibilityIdentifier("lab-menu-share")
                    }
                    .padding()
                    .background(RoundedRectangle(cornerRadius: 8).fill(Color(.systemBackground)).shadow(radius: 4))
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("lab-menu")
                }
                Text("Menu: \(menuResult)").accessibilityIdentifier("lab-gesture-menu-result")
                Text("Double tap me")
                    .padding()
                    .background(RoundedRectangle(cornerRadius: 8).fill(Color.secondary.opacity(0.2)))
                    .gesture(
                        TapGesture(count: 2).onEnded { doubles += 1 }
                            .exclusively(before: TapGesture().onEnded { singles += 1 })
                    )
                    .accessibilityAddTraits(.isButton)
                    .accessibilityIdentifier("lab-gesture-double")
                Text("Double taps: \(doubles)").accessibilityIdentifier("lab-gesture-double-count")
                Text("Single taps: \(singles)").accessibilityIdentifier("lab-gesture-single-count")
            }
            .padding()
        }
        // Dragging rows must not scroll the page.
        .scrollDisabled(dragging != nil)
    }
}

// ---- keyboard ------------------------------------------------------------

struct KeyboardScreen: View {
    @State private var text = ""
    @State private var sent = "none"
    @FocusState private var focused: Bool

    var body: some View {
        ZStack(alignment: .bottom) {
            VStack(alignment: .leading, spacing: 8) {
                Button("Hide keyboard") { focused = false }.accessibilityIdentifier("lab-kb-hide")
                Text("Focused: \(focused ? "yes" : "no")").accessibilityIdentifier("lab-kb-focused")
                Text(sent == "none" ? "Sent: none" : "Sent: \(sent)").accessibilityIdentifier("lab-kb-result")
                Spacer()
            }
            .padding()
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            TextField("Message", text: $text)
                .textFieldStyle(.roundedBorder)
                .focused($focused)
                .submitLabel(.send)
                .onSubmit { sent = text; text = "" }
                .padding()
                .accessibilityIdentifier("lab-kb-input")
        }
        // Keyboard trap: the layout does not move for the keyboard, so it covers the input.
        .ignoresSafeArea(.keyboard, edges: .bottom)
    }
}

// ---- hybrid --------------------------------------------------------------

struct HybridScreen: View {
    @EnvironmentObject var state: LabState
    @State private var open = false
    @State private var note = ""
    @State private var taps = 0
    @State private var selected = false
    @FocusState private var noteFocused: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !open {
                TextField("Native note", text: $note).textFieldStyle(.roundedBorder)
                    .focused($noteFocused).onSubmit { noteFocused = false }.accessibilityIdentifier("lab-hybrid-note")
                HStack {
                    Button("Native taps: \(taps)") { taps += 1 }.accessibilityIdentifier("lab-hybrid-counter")
                    Toggle("Selected", isOn: $selected).accessibilityIdentifier("lab-hybrid-toggle")
                }
            }
            if open {
                Button("Close web page") { open = false }.accessibilityIdentifier("lab-hybrid-close-web")
            } else {
                Button("Open web page") { noteFocused = false; open = true }.accessibilityIdentifier("lab-hybrid-open-web")
            }
            Text("From web: \(state.hybridFromWeb ?? "none")").accessibilityIdentifier("lab-hybrid-native-result")
            if open {
                LabWebView { url in
                    open = false
                    if url.host == "screen", url.path == "/hybrid" {
                        state.hybridFromWeb = URLComponents(url: url, resolvingAgainstBaseURL: false)?
                            .queryItems?.first(where: { $0.name == "from" })?.value
                    } else { state.open(url) }
                }
                .accessibilityIdentifier("lab-webview")
            }
        }
        .padding()
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

struct LabWebView: UIViewRepresentable {
    /// Called for viloxlab:// navigations, which close the web view.
    let onNativeLink: (URL) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(onNativeLink: onNativeLink) }

    func makeUIView(context: Context) -> WKWebView {
        let configuration = WKWebViewConfiguration()
        if !LabConfig.proxy.isEmpty, #available(iOS 17.0, *) {
            let parts = LabConfig.proxy.split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)
            guard parts.count == 2, !parts[0].isEmpty, let port = Int(parts[1]), (1...65535).contains(port) else {
                preconditionFailure("LAB_PROXY_INVALID")
            }
            let endpoint = NWEndpoint.hostPort(host: NWEndpoint.Host(String(parts[0])), port: NWEndpoint.Port(rawValue: UInt16(port))!)
            configuration.websiteDataStore.proxyConfigurations = [ProxyConfiguration(httpCONNECTProxy: endpoint)]
        }
        let web = WKWebView(frame: .zero, configuration: configuration)
        if #available(iOS 16.4, *) { web.isInspectable = true }
        web.navigationDelegate = context.coordinator
        if let file = Bundle.main.url(forResource: "hybrid", withExtension: "html"),
           var parts = URLComponents(url: file, resolvingAgainstBaseURL: false) {
            parts.queryItems = [URLQueryItem(name: "from", value: "native"), URLQueryItem(name: "server", value: LabConfig.server)]
            if let url = parts.url { web.loadFileURL(url, allowingReadAccessTo: file.deletingLastPathComponent()) }
        }
        return web
    }

    func updateUIView(_ uiView: WKWebView, context: Context) {}

    final class Coordinator: NSObject, WKNavigationDelegate {
        let onNativeLink: (URL) -> Void
        init(onNativeLink: @escaping (URL) -> Void) { self.onNativeLink = onNativeLink }

        func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                     decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            if let url = navigationAction.request.url, url.scheme == "viloxlab" {
                decisionHandler(.cancel)
                DispatchQueue.main.async { self.onNativeLink(url) }
                return
            }
            decisionHandler(.allow)
        }
    }
}

// ---- lifecycle -----------------------------------------------------------

struct LifecycleScreen: View {
    @EnvironmentObject var state: LabState
    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(verbatim: "Cold starts: \(state.coldStarts)").accessibilityIdentifier("lab-life-cold")
            Text(verbatim: "Resumes: \(state.resumes)").accessibilityIdentifier("lab-life-resumes")
            Text("Deep link: \(state.deepLink ?? "none")").accessibilityIdentifier("lab-life-deeplink")
            Text("Process: \(LabConfig.processId)").accessibilityIdentifier("lab-life-process")
            Text("Crash source: \(state.crashSource)").accessibilityIdentifier("lab-life-crash-source")
            Button("崩溃") {
                UserDefaults.standard.set(LabConfig.processId, forKey: "labCrashSource")
                guard UserDefaults.standard.synchronize() else { fatalError("LAB_CRASH_MARKER_WRITE_FAILED") }
                fatalError("Vilox Lab crash button")
            }
                .buttonStyle(.borderedProminent)
                .tint(.red)
                .accessibilityIdentifier("lab-life-crash")
        }
        .padding()
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

// ---- random delay --------------------------------------------------------

struct DelayScreen: View {
    @State private var reloads = 1
    @State private var loaded = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button("Reload") { reloads += 1 }.accessibilityIdentifier("lab-delay-reload")
            if loaded { Text("Loaded #\(reloads)").accessibilityIdentifier("lab-delay-content") }
            else { ProgressView().accessibilityIdentifier("lab-delay-pending") }
        }
        .padding()
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .task(id: reloads) {
            loaded = false
            try? await Task.sleep(nanoseconds: UInt64(Int.random(in: 0...2000)) * 1_000_000)
            if !Task.isCancelled { loaded = true }
        }
    }
}

// ---- shop ----------------------------------------------------------------

struct Product: Identifiable, Equatable {
    let id: String
    let name: String
    let priceCents: Int
}

func price(_ cents: Int) -> String { String(format: "¥%d.%02d", cents / 100, cents % 100) }

@MainActor
final class ShopStore: ObservableObject {
    @Published var products: [Product] = []
    /// Insertion-ordered cart lines.
    @Published var cart: [(productId: String, qty: Int)] = []
    @Published var lastOrder: String?

    func product(_ id: String) -> Product? { products.first { $0.id == id } }
    var count: Int { cart.reduce(0) { $0 + $1.qty } }
    var totalCents: Int { cart.reduce(0) { $0 + (product($1.productId)?.priceCents ?? 0) * $1.qty } }

    func add(_ id: String) {
        if let i = cart.firstIndex(where: { $0.productId == id }) { cart[i].qty += 1 }
        else { cart.append((id, 1)) }
    }

    func load() async -> String? {
        do {
            let (code, data) = try await Net.get("/api/products")
            try Task.checkCancellation()
            guard code == 200 else { return "Failed: \(code)" }
            let rows = Net.object(data)["products"] as? [[String: Any]] ?? []
            products = rows.compactMap { r in
                guard let id = r["id"] as? String, let name = r["name"] as? String, let cents = r["priceCents"] as? Int else { return nil }
                return Product(id: id, name: name, priceCents: cents)
            }
            return nil
        } catch { return "Failed: network error\n" + Net.failureDescription(error) }
    }

    func checkout() async -> String? {
        let items: [[String: Any]] = cart.map { ["productId": $0.productId, "qty": $0.qty] }
        do {
            let (code, data) = try await Net.post("/api/orders", json: ["items": items])
            guard code == 201, let id = Net.object(data)["id"] as? String else { return "Failed: \(code)" }
            lastOrder = id
            cart = []
            return nil
        } catch { return "Failed: network error\n" + Net.failureDescription(error) }
    }
}

struct CartBar: View {
    @EnvironmentObject var state: LabState
    @EnvironmentObject var shop: ShopStore
    var body: some View {
        HStack(spacing: 8) {
            Text("Cart: \(shop.count)").accessibilityIdentifier("lab-cart-badge")
            Spacer()
            Button("购物车") { state.push("cart") }.buttonStyle(.bordered).accessibilityIdentifier("lab-cart-open")
            Button("我的订单") { state.push("orders") }.buttonStyle(.bordered).accessibilityIdentifier("lab-orders-open")
        }
        .padding(.horizontal)
    }
}

struct ShopScreen: View {
    @EnvironmentObject var state: LabState
    @EnvironmentObject var shop: ShopStore
    @State private var error: String?
    @State private var ready = false

    var body: some View {
        VStack(spacing: 0) {
            CartBar()
            if ready { Text("Products ready").accessibilityIdentifier("lab-shop-ready") }
            if let error { Text(error).foregroundStyle(.red).padding() }
            List(shop.products) { p in
                Button("\(p.name) · \(price(p.priceCents))") { state.push("detail/\(p.id)") }
                    .accessibilityIdentifier("lab-product-\(p.id)")
            }
            .listStyle(.plain)
            .accessibilityIdentifier("lab-shop-list")
        }
        .task {
            ready = false
            error = nil
            let failure = await shop.load()
            guard !Task.isCancelled else { return }
            error = failure
            ready = failure == nil
        }
        .onDisappear { ready = false }
    }
}

struct DetailScreen: View {
    let productId: String
    @EnvironmentObject var shop: ShopStore

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            CartBar()
            if let p = shop.product(productId) {
                VStack(alignment: .leading, spacing: 8) {
                    Text(p.name).font(.title2).accessibilityIdentifier("lab-detail-title")
                    Text(price(p.priceCents)).accessibilityIdentifier("lab-detail-price")
                    Button("加入购物车") { shop.add(p.id) }
                        .buttonStyle(.borderedProminent)
                        .accessibilityIdentifier("lab-detail-add")
                }
                .padding()
            } else {
                Text("No such product").padding()
            }
            Spacer()
        }
    }
}

struct CartScreen: View {
    @EnvironmentObject var shop: ShopStore
    @State private var error: String?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(shop.cart, id: \.productId) { line in
                    Text("\(shop.product(line.productId)?.name ?? line.productId) × \(line.qty)")
                        .accessibilityIdentifier("lab-cart-item-\(line.productId)")
                }
                Text("Total: \(price(shop.totalCents))").accessibilityIdentifier("lab-cart-total")
                Button("下单") { Task { error = await shop.checkout() } }
                    .buttonStyle(.borderedProminent)
                    .disabled(shop.cart.isEmpty)
                    .accessibilityIdentifier("lab-cart-checkout")
                if let id = shop.lastOrder { Text("Order \(id) placed").accessibilityIdentifier("lab-order-success") }
                if let error { Text(error).foregroundStyle(.red).accessibilityIdentifier("lab-cart-error") }
            }
            .padding()
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

struct OrdersScreen: View {
    @State private var orders: [(id: String, cents: Int)] = []
    @State private var error: String?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                if let error { Text(error).foregroundStyle(.red) }
                ForEach(orders, id: \.id) { o in
                    Text("\(o.id) · \(price(o.cents))").accessibilityIdentifier("lab-order-\(o.id)")
                }
            }
            .padding()
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .task {
            do {
                let (code, data) = try await Net.get("/api/orders")
                guard code == 200 else { error = "Failed: \(code)"; return }
                let rows = Net.object(data)["orders"] as? [[String: Any]] ?? []
                orders = rows.compactMap { r in
                    guard let id = r["id"] as? String, let cents = r["totalCents"] as? Int else { return nil }
                    return (id, cents)
                }
            } catch { self.error = "Failed: network error" }
        }
    }
}

// Actual scene geometry is observed independently from requestGeometryUpdate's result.
@MainActor
final class LabRotationState: ObservableObject {
    @Published var presented = false
    @Published private(set) var targetCount = 0
    @Published private(set) var neighborCount = 0
    @Published private(set) var status = "{}"
    @Published private(set) var journal = "[]"
    @Published private(set) var requestEpoch = 0
    @Published private(set) var touchMode = false
    private var touchArmed = false
    private var touchSerial = 0
    private var activeTouch = 0
    private var activeTouchTarget = false
    private weak var activeNativeTouch: UITouch?
    private weak var probe: RotationLayoutController?
    private var episode = 0
    private var phase = "inactive"
    private var requested = "portrait"
    private var actual = "unknown"
    private var width: CGFloat = 0
    private var height: CGFloat = 0
    private var layoutEpoch = 0
    private var autoUntil: TimeInterval = 0
    private var closeWhenReady = false
    private var events: [[String: Any]] = []
    private var next: DispatchWorkItem?
    private var end: DispatchWorkItem?
    private var now: TimeInterval { ProcessInfo.processInfo.systemUptime }

    private func record(_ event: String, error: String? = nil, touch: UITouch? = nil) {
        var row: [String: Any] = ["event": event, "processId": LabConfig.processId, "episode": episode, "uptimeMs": now * 1000,
            "clock": "ios.systemUptime.ms", "touchSequence": activeTouch, "touchTarget": activeTouchTarget,
            "touchMode": touchMode, "touchArmed": touchArmed,
            "requested": requested, "actual": actual, "widthPt": width, "heightPt": height,
            "layoutEpoch": layoutEpoch, "target": targetCount, "neighbor": neighborCount]
        if let touch {
            let point = touch.location(in: nil)
            row["nativeEventUptimeMs"] = touch.timestamp * 1000
            row["nativeEventClock"] = "ios.UITouch.timestamp.ms"
            row["nativeX"] = point.x; row["nativeY"] = point.y; row["nativeCoordinateSpace"] = "window_pt"
        }
        if let error { row["error"] = error }
        events.append(row); if events.count > 32 { events.removeFirst(events.count - 32) }
        journal = encode(events)
        status = encode(["processId": LabConfig.processId, "episode": episode, "phase": phase,
            "touchMode": touchMode, "touchArmed": touchArmed, "touchSequence": activeTouch,
            "requested": requested, "actual": actual, "widthPt": width, "heightPt": height,
            "layoutEpoch": layoutEpoch, "autoUntilUptimeMs": autoUntil * 1000, "error": error as Any? ?? NSNull()])
    }
    private func encode(_ value: Any) -> String {
        // Only the finite numbers and strings owned above enter this receipt.
        String(data: try! JSONSerialization.data(withJSONObject: value, options: [.sortedKeys]), encoding: .utf8)!
    }
    func attach(_ value: RotationLayoutController) { probe = value }
    private func stopAuto() { next?.cancel(); end?.cancel(); next = nil; end = nil; autoUntil = 0 }
    func open() { presented = true; phase = "observing"; record("opened") }
    func arm(_ direction: String, alternating: Bool = false) {
        stopAuto(); touchMode = false; touchArmed = false; episode += 1; closeWhenReady = false
        if alternating {
            autoUntil = now + 8
            let token = episode
            let work = DispatchWorkItem { [weak self] in
                guard let self, self.episode == token else { return }
                self.stopAuto()
                if self.phase == "ready" || self.phase == "alternating" { self.phase = "complete" }
                self.record("alternate_finished")
            }
            end = work; DispatchQueue.main.asyncAfter(deadline: .now() + 8, execute: work)
        }
        request(direction)
    }
    func armTouch() {
        guard activeTouch == 0, phase == "ready", actual == requested else {
            record("touch_arm_rejected", error: "No stable layout or previous touch unresolved"); return
        }
        stopAuto(); episode += 1; closeWhenReady = false; touchMode = true; touchArmed = true
        record("touch_armed")
    }
    func touch(_ target: Bool, phase: String, native: UITouch) {
        guard touchMode else { return }
        if phase == "down" {
            guard activeTouch == 0 else { record("touch_overlap_unresolved", touch: native); return }
            touchSerial += 1; activeTouch = touchSerial; activeTouchTarget = target; activeNativeTouch = native
            record(target ? "target_touch_down" : "neighbor_touch_down", touch: native)
            if target && touchArmed {
                touchArmed = false
                request(actual == "portrait" ? "landscape" : "portrait")
            }
        } else {
            guard activeTouch != 0, activeTouchTarget == target, activeNativeTouch === native else {
                record("touch_terminal_unmatched", touch: native); return
            }
            record(phase == "cancel" ? "touch_cancel" : "touch_up", touch: native)
            activeTouch = 0
        }
    }
    func touchObserverDetached(_ target: Bool) {
        if touchMode && activeTouch != 0 && activeTouchTarget == target { record("touch_observer_detached_unknown") }
    }
    func transitionBegan() { record("orientation_transition_begin") }
    private func request(_ direction: String) {
        requested = direction; phase = "rotating"; requestEpoch += 1; record("orientation_requested")
        guard let controller = probe, let scene = controller.view.window?.windowScene else {
            stopAuto(); phase = "invalid"; record("request_failed", error: "No owning UIWindowScene"); return
        }
        let token = requestEpoch
        controller.setNeedsUpdateOfSupportedInterfaceOrientations()
        scene.requestGeometryUpdate(.iOS(interfaceOrientations: direction == "landscape" ? .landscapeRight : .portrait)) { [weak self] error in
            guard let self, self.requestEpoch == token else { return }
            self.stopAuto(); self.phase = "invalid"; self.record("request_failed", error: error.localizedDescription)
        }
        controller.view.setNeedsLayout()
    }
    func layout(_ controller: RotationLayoutController, token: Int, laidOutLandscape: Bool) {
        guard token == requestEpoch, !controller.transitioning,
              let window = controller.view.window, let scene = window.windowScene,
              window.bounds.width > 0, window.bounds.height > 0 else { return }
        let orientation = scene.interfaceOrientation
        guard orientation.isPortrait || orientation.isLandscape,
              laidOutLandscape == orientation.isLandscape,
              (window.bounds.width > window.bounds.height) == orientation.isLandscape else { return }
        let observed = orientation.isLandscape ? "landscape" : "portrait"
        if phase != "rotating" && phase != "observing" && actual == observed && width == window.bounds.width && height == window.bounds.height { return }
        let orientationChanged = actual != observed
        actual = observed; width = window.bounds.width; height = window.bounds.height; layoutEpoch += 1
        if orientationChanged { record("orientation_observed") }
        if phase == "invalid" { record("layout_after_invalid"); return }
        if phase == "rotating" && actual != requested { record("layout_pending"); return }
        let wasRotating = phase == "rotating"
        phase = autoUntil > 0 ? "alternating" : "ready"; record("layout_confirmed")
        if closeWhenReady && actual == "portrait" { presented = false; closeWhenReady = false; phase = "inactive"; record("closed"); return }
        if wasRotating && autoUntil > now {
            let token = episode
            let work = DispatchWorkItem { [weak self] in
                guard let self, self.episode == token, self.autoUntil > self.now else { return }
                self.request(self.actual == "portrait" ? "landscape" : "portrait")
            }
            next = work; DispatchQueue.main.asyncAfter(deadline: .now() + 0.25, execute: work)
        }
    }
    func tap(_ target: Bool) { stopAuto(); if target { targetCount += 1 } else { neighborCount += 1 }; if phase == "alternating" { phase = "complete" }; record(target ? "target_tapped" : "neighbor_tapped") }
    func reset(close: Bool = false) { stopAuto(); touchArmed = false; touchMode = false; activeTouch = 0; episode += 1; if !close { targetCount = 0; neighborCount = 0 }; closeWhenReady = close; record(close ? "close_requested" : "reset"); request("portrait") }
    func leave() { guard presented else { return }; stopAuto(); closeWhenReady = false; request("portrait"); presented = false; phase = "inactive"; record("route_left") }
}

// Only the experimental mode uses this standard native control. Events come
// from UIKit dispatch, while target activation remains normal touchUpInside.
private final class RotationTouchControl: UIButton {
    weak var model: LabRotationState?
    var targetControl = false
    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        super.touchesBegan(touches, with: event)
        if let touch = touches.first { model?.touch(targetControl, phase: "down", native: touch) }
    }
    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        if let touch = touches.first { model?.touch(targetControl, phase: "up", native: touch) }
        super.touchesEnded(touches, with: event)
    }
    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        if let touch = touches.first { model?.touch(targetControl, phase: "cancel", native: touch) }
        super.touchesCancelled(touches, with: event)
    }
    @objc func activated() { model?.tap(targetControl) }
}

private struct RotationTouchButton: UIViewRepresentable {
    let model: LabRotationState
    let target: Bool
    func makeUIView(context: Context) -> RotationTouchControl {
        let button = RotationTouchControl(type: .custom)
        button.model = model; button.targetControl = target
        button.isMultipleTouchEnabled = false
        button.setTitle(target ? "Target" : "Neighbor", for: .normal)
        button.setTitleColor(.label, for: .normal)
        button.backgroundColor = (target ? UIColor.systemBlue : UIColor.systemOrange).withAlphaComponent(0.2)
        button.accessibilityIdentifier = target ? "lab-rotation-target" : "lab-rotation-neighbor"
        button.addTarget(button, action: #selector(RotationTouchControl.activated), for: .touchUpInside)
        return button
    }
    func updateUIView(_ button: RotationTouchControl, context: Context) {}
    static func dismantleUIView(_ button: RotationTouchControl, coordinator: ()) {
        button.model?.touchObserverDetached(button.targetControl)
    }
}

final class RotationLayoutController: UIViewController {
    weak var model: LabRotationState?
    var token = 0
    var laidOutLandscape = false
    var transitioning = false
    override func loadView() { view = UIView(); view.isUserInteractionEnabled = false }
    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let token = token, landscape = laidOutLandscape
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.model?.layout(self, token: token, laidOutLandscape: landscape)
        }
    }
    override func viewWillTransition(to size: CGSize, with coordinator: UIViewControllerTransitionCoordinator) {
        transitioning = true
        model?.transitionBegan()
        super.viewWillTransition(to: size, with: coordinator)
        coordinator.animate(alongsideTransition: nil) { [weak self] _ in self?.transitioning = false; self?.view.setNeedsLayout() }
    }
}

private struct RotationLayoutProbe: UIViewControllerRepresentable {
    let model: LabRotationState
    let token: Int
    let landscape: Bool
    func makeUIViewController(context: Context) -> RotationLayoutController {
        let controller = RotationLayoutController(); controller.model = model; model.attach(controller); return controller
    }
    func updateUIViewController(_ controller: RotationLayoutController, context: Context) {
        controller.token = token; controller.laidOutLandscape = landscape; controller.view.setNeedsLayout()
    }
}

private struct RotationFixtureOverlay: View {
    @ObservedObject var model: LabRotationState
    var body: some View {
        if model.presented {
            GeometryReader { geometry in
                let landscape = geometry.size.width > geometry.size.height
                Group {
                    if landscape {
                        HStack(alignment: .top, spacing: 8) {
                            targetPanel(landscape)
                            controls(landscape)
                        }
                    } else {
                        VStack(alignment: .leading, spacing: 8) {
                            targetPanel(landscape)
                            controls(landscape)
                        }
                    }
                }
                .padding(8)
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                .background(Color(.systemBackground))
                .background(RotationLayoutProbe(model: model, token: model.requestEpoch, landscape: landscape))
            }
        }
    }

    private func targetPanel(_ landscape: Bool) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            ZStack(alignment: .topLeading) {
                if model.touchMode {
                    RotationTouchButton(model: model, target: true).frame(width: 140, height: 144).offset(x: landscape ? 160 : 0)
                    RotationTouchButton(model: model, target: false).frame(width: 140, height: 144).offset(x: landscape ? 0 : 160)
                } else {
                    Button { model.tap(true) } label: {
                        Text("Target").frame(width: 140, height: 144).background(Color.blue.opacity(0.2))
                    }.buttonStyle(.plain).offset(x: landscape ? 160 : 0)
                        .accessibilityIdentifier("lab-rotation-target")
                    Button { model.tap(false) } label: {
                        Text("Neighbor").frame(width: 140, height: 144).background(Color.orange.opacity(0.2))
                    }.buttonStyle(.plain).offset(x: landscape ? 0 : 160)
                        .accessibilityIdentifier("lab-rotation-neighbor")
                }
            }
            .frame(width: 300, height: 160, alignment: .topLeading)
            .accessibilityElement(children: .contain)
            .accessibilityIdentifier("lab-rotation-zone")
            HStack(spacing: 8) {
                Text("Target taps: \(model.targetCount)").accessibilityIdentifier("lab-rotation-target-count")
                Text("Neighbor taps: \(model.neighborCount)").accessibilityIdentifier("lab-rotation-neighbor-count")
            }.font(.system(size: 12)).lineLimit(1)
            // Truncation changes only visual painting. The native AX label is the complete JSON.
            Text(model.status).font(.system(size: 10)).lineLimit(1)
                .accessibilityLabel(model.status).accessibilityIdentifier("lab-rotation-status")
            Text(model.journal).font(.system(size: 10)).lineLimit(1)
                .accessibilityLabel(model.journal).accessibilityIdentifier("lab-rotation-journal")
        }.frame(width: 300, alignment: .leading)
    }

    private func fixtureButton(_ text: String, _ id: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(text).font(.system(size: 12)).lineLimit(1).minimumScaleFactor(0.8)
                .frame(maxWidth: .infinity, minHeight: 44)
                .background(Color.accentColor.opacity(0.15)).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityIdentifier(id)
    }

    private func controls(_ landscape: Bool) -> some View {
        VStack(spacing: 4) {
            HStack(spacing: 4) {
                fixtureButton("Rotate landscape", "lab-rotation-arm-landscape") { model.arm("landscape") }
                fixtureButton("Rotate portrait", "lab-rotation-arm-portrait") { model.arm("portrait") }
            }
            fixtureButton("Alternate for 8s", "lab-rotation-alternate") { model.arm(landscape ? "portrait" : "landscape", alternating: true) }
            fixtureButton("Rotate on target DOWN", "lab-rotation-touch-arm") { model.armTouch() }
            HStack(spacing: 4) {
                fixtureButton("Reset portrait", "lab-rotation-reset") { model.reset() }
                fixtureButton("Close rotation fixture", "lab-rotation-close") { model.reset(close: true) }
            }
        }.frame(maxWidth: .infinity)
    }
}
