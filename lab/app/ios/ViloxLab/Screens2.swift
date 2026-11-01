import SwiftUI
import WebKit

// ---- animations ----------------------------------------------------------

struct AnimScreen: View {
    @State private var entered = false
    @State private var taps = 0
    @State private var detail = false
    @State private var confirmed = 0

    var body: some View {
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
            }
            .padding()
            .frame(maxWidth: .infinity, alignment: .leading)
        }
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

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button("Open web page") { open = true }.accessibilityIdentifier("lab-hybrid-open-web")
            Text("From web: \(state.hybridFromWeb ?? "none")").accessibilityIdentifier("lab-hybrid-native-result")
            if open {
                LabWebView { url in
                    open = false
                    state.open(url)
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
        let web = WKWebView(frame: .zero, configuration: WKWebViewConfiguration())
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
            Text("Cold starts: \(state.coldStarts)").accessibilityIdentifier("lab-life-cold")
            Text("Resumes: \(state.resumes)").accessibilityIdentifier("lab-life-resumes")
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
            guard code == 200 else { return "Failed: \(code)" }
            let rows = Net.object(data)["products"] as? [[String: Any]] ?? []
            products = rows.compactMap { r in
                guard let id = r["id"] as? String, let name = r["name"] as? String, let cents = r["priceCents"] as? Int else { return nil }
                return Product(id: id, name: name, priceCents: cents)
            }
            return nil
        } catch { return "Failed: network error" }
    }

    func checkout() async -> String? {
        let items: [[String: Any]] = cart.map { ["productId": $0.productId, "qty": $0.qty] }
        do {
            let (code, data) = try await Net.post("/api/orders", json: ["items": items])
            guard code == 201, let id = Net.object(data)["id"] as? String else { return "Failed: \(code)" }
            lastOrder = id
            cart = []
            return nil
        } catch { return "Failed: network error" }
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

    var body: some View {
        VStack(spacing: 0) {
            CartBar()
            if let error { Text(error).foregroundStyle(.red).padding() }
            List(shop.products) { p in
                Button("\(p.name) · \(price(p.priceCents))") { state.push("detail/\(p.id)") }
                    .accessibilityIdentifier("lab-product-\(p.id)")
            }
            .listStyle(.plain)
            .accessibilityIdentifier("lab-shop-list")
        }
        .task { error = await shop.load() }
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
