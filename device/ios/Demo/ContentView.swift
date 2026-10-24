import SwiftUI
import UIKit
import WebKit

enum DemoKeyboard {
    static func dismiss() {
        UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
    }
}

private struct HybridView: UIViewRepresentable {
    func makeUIView(context: Context) -> WKWebView {
        let view = WKWebView()
        if #available(iOS 16.4, *) { view.isInspectable = true }
        if let url = Bundle.main.url(forResource: "hybrid", withExtension: "html") {
            view.loadFileURL(url, allowingReadAccessTo: url.deletingLastPathComponent())
        }
        return view
    }
    func updateUIView(_ view: WKWebView, context: Context) {}
}

struct ContentView: View {
    @State private var checked = false
    @State private var proxy = ""
    @State private var networkResult = "Network: idle"
    @State private var value = ""
    @State private var submitted = ""
    @State private var taps = 0
    @State private var listsVisible = false
    @State private var hybridVisible = false
    @State private var businessVisible = false
    @State private var dialogVisible = false
    @State private var confirmations = 0
    @State private var pinches = 0
    @State private var drops = 0
    private let viloxPink = Color(red: 251 / 255, green: 114 / 255, blue: 153 / 255)
    private let viloxNavy = Color(red: 24 / 255, green: 32 / 255, blue: 52 / 255)

    var body: some View {
        if businessVisible {
            BusinessView { businessVisible = false }
        } else if hybridVisible {
            VStack {
                Button("Back") { hybridVisible = false }.accessibilityIdentifier("vilox-close-hybrid")
                HybridView().accessibilityIdentifier("vilox-hybrid-webview")
            }
        } else if listsVisible {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    Button("Back") { listsVisible = false }.accessibilityIdentifier("vilox-close-lists")
                    Text("Independent lists").font(.title2)
                    HStack(spacing: 8) {
                        listPane("left")
                        listPane("right")
                    }
                    ScrollView(.horizontal) {
                        HStack(spacing: 0) { ForEach(0..<4, id: \.self) { index in
                            Text("Horizontal page \(index)").frame(width: 240, height: 80).accessibilityIdentifier("vilox-page-\(index)")
                        } }
                    }.accessibilityIdentifier("vilox-horizontal")
                    Text("Pinch count: \(pinches)").accessibilityIdentifier("vilox-pinch-result")
                    Text("Gesture pad").frame(maxWidth: .infinity).frame(height: 180)
                        .background(Color.blue.opacity(0.15)).contentShape(Rectangle())
                        .gesture(MagnificationGesture().onEnded { _ in pinches += 1 })
                        .accessibilityIdentifier("vilox-gesture-pad")
                    Text("Drop count: \(drops)").accessibilityIdentifier("vilox-drag-result")
                    GeometryReader { geometry in
                        HStack(spacing: 0) {
                            Text("Drag source").frame(maxWidth: .infinity, maxHeight: .infinity).contentShape(Rectangle())
                                .gesture(DragGesture(coordinateSpace: .named("vilox-drag-space")).onEnded { value in
                                    if value.location.x > geometry.size.width / 2 && value.location.x < geometry.size.width && value.location.y >= 0 && value.location.y < 70 { drops += 1 }
                                }).accessibilityIdentifier("vilox-drag-source")
                            Text("Drop target").frame(maxWidth: .infinity, maxHeight: .infinity).accessibilityIdentifier("vilox-drag-target")
                        }.coordinateSpace(name: "vilox-drag-space")
                    }.frame(height: 70)
                    Text("Each list scrolls independently.").padding(.bottom, 400)
                }.padding(20)
            }.accessibilityIdentifier("vilox-nested-page")
        } else {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("Vilox Demo")
                    .font(.system(size: 28, weight: .bold))
                    .foregroundColor(viloxNavy)
                    .accessibilityIdentifier("vilox-title")
                Text("Cross-platform provider contract")
                    .font(.system(size: 15))
                    .foregroundColor(.secondary)
                    .accessibilityIdentifier("vilox-subtitle")
                Button("Nested lists") { DemoKeyboard.dismiss(); listsVisible = true }
                    .accessibilityIdentifier("vilox-open-lists")
                Button("Hybrid form") { DemoKeyboard.dismiss(); hybridVisible = true }
                    .accessibilityIdentifier("vilox-open-hybrid")
                Button("Business network") { DemoKeyboard.dismiss(); businessVisible = true }
                    .accessibilityIdentifier("vilox-open-business")
                TextField("Enter test text", text: $value, onCommit: DemoKeyboard.dismiss)
                    .textFieldStyle(RoundedBorderTextFieldStyle())
                    .font(.system(size: 17))
                    .accessibilityIdentifier("vilox-input")
                Text("Value: \(value)")
                    .foregroundColor(Color(red: 64 / 255, green: 80 / 255, blue: 106 / 255))
                    .accessibilityIdentifier("vilox-echo")
                Button("Submit") {
                    submitted = value
                    DemoKeyboard.dismiss()
                }
                    .frame(maxWidth: .infinity)
                    .buttonStyle(.borderedProminent)
                    .tint(viloxPink)
                    .accessibilityIdentifier("vilox-submit")
                Text("Submitted: \(submitted)")
                    .foregroundColor(Color(red: 64 / 255, green: 80 / 255, blue: 106 / 255))
                    .accessibilityIdentifier("vilox-submitted")
                Button("Tap count: \(taps)") { taps += 1 }
                    .frame(maxWidth: .infinity)
                    .buttonStyle(.bordered)
                    .tint(Color(red: 36 / 255, green: 89 / 255, blue: 166 / 255))
                    .accessibilityIdentifier("vilox-counter")
                Text("Dialog confirmations: \(confirmations)").accessibilityIdentifier("vilox-dialog-result")
                Button("Open dialog") { DemoKeyboard.dismiss(); dialogVisible = true }
                    .accessibilityIdentifier("vilox-open-dialog")
                    .alert(isPresented: $dialogVisible) {
                        Alert(title: Text("Confirm action"),
                              message: Text("The page stays unchanged until confirmation."),
                              primaryButton: .cancel(Text("Cancel")),
                              secondaryButton: .default(Text("Confirm")) { confirmations += 1 })
                    }
                Text("Scrollable fixtures")
                    .font(.headline)
                    .foregroundColor(viloxNavy)
                    .padding(.top, 8)
                ForEach(0..<12, id: \.self) { index in
                    Text("Fixture row \(index)")
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(16)
                        .background(RoundedRectangle(cornerRadius: 12).fill(Color.white))
                        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color(red: 222 / 255, green: 227 / 255, blue: 236 / 255)))
                        .accessibilityIdentifier("vilox-row-\(index)")
                }
                TextField("Proxy host:port", text: $proxy, onCommit: DemoKeyboard.dismiss).textFieldStyle(RoundedBorderTextFieldStyle()).accessibilityIdentifier("vilox-proxy")
                Text(networkResult).accessibilityIdentifier("vilox-network-result")
                Button("Send request") { Task { await sendRequest() } }.accessibilityIdentifier("vilox-network-send")
                Toggle("Enabled", isOn: $checked).accessibilityIdentifier("vilox-toggle")
            }
            .padding(20)
        }
        .background(Color(red: 244 / 255, green: 246 / 255, blue: 250 / 255))
        .accessibilityIdentifier("vilox-list")
        }
    }

    @MainActor private func sendRequest() async {
        let parts = proxy.split(separator: ":")
        guard parts.count == 2, let port = Int(parts[1]), port > 0, port < 65536 else { networkResult = "Network error: Proxy host:port required"; return }
        networkResult = "Network: pending"
        let config = URLSessionConfiguration.ephemeral
        config.connectionProxyDictionary = ["HTTPEnable": 1, "HTTPProxy": String(parts[0]), "HTTPPort": port]
        config.timeoutIntervalForRequest = 10
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        var request = URLRequest(url: URL(string: "http://vilox.invalid/contract")!)
        switch ProxyAuthentication.configuration {
        case .none: break
        case .invalid:
            networkResult = "Network error: Invalid or expired proxy authentication"
            return
        case .credential(let credential):
            guard credential.address == proxy, credential.expiresAt > Date().timeIntervalSince1970 else { networkResult = "Network error: Proxy authentication address differs or expired"; return }
            let authorization = Data(("vilox:" + credential.token).utf8).base64EncodedString()
            request.setValue("Basic " + authorization, forHTTPHeaderField: "Proxy-Authorization")
        }
        do {
            let (data, _) = try await session.data(for: request)
            let response = try JSONDecoder().decode(ContractResponse.self, from: data)
            networkResult = "Network: " + response.message
        } catch { networkResult = "Network error: " + error.localizedDescription }
    }
    private struct ContractResponse: Decodable { let message: String }

    private func listPane(_ side: String) -> some View {
        ScrollView {
            LazyVStack(spacing: 4) {
                ForEach(0..<80, id: \.self) { index in
                    Text("Repeated row \(index)")
                        .font(.system(size: 14))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.vertical, 18).padding(.horizontal, 8)
                        .background(RoundedRectangle(cornerRadius: 8).fill(Color.white))
                        .accessibilityIdentifier("vilox-\(side)-row-\(index)")
                }
            }
        }.frame(maxWidth: .infinity).frame(height: 280)
            .background(Color.gray.opacity(0.1))
            .accessibilityIdentifier("vilox-pane-\(side)")
    }
}
