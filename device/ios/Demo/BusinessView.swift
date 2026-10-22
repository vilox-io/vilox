import SwiftUI

private struct DemoLogin: Decodable { let sessionToken: String }
private struct DemoHome: Decodable { let greeting: String }
private struct DemoProfile: Decodable { let label: String }
private struct DemoSearchItem: Decodable, Identifiable { let id: String; let title: String }
private struct DemoSearch: Decodable { let items: [DemoSearchItem]; let total: Int }

struct BusinessView: View {
    let back: () -> Void
    @State private var username = ""
    @State private var password = ""
    @State private var token = ""
    @State private var greeting = "未登录"
    @State private var badge = "—"
    @State private var query = ""
    @State private var items: [DemoSearchItem] = []
    @State private var count: Int?
    @State private var status = "Business: idle"
    @State private var pending = false
    @State private var operation: Task<Void, Never>?
    @FocusState private var focused: String?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Button("Back", action: back).accessibilityIdentifier("vilox-close-business")
                Text("Business network").font(.title2).accessibilityIdentifier("business-title")
                Text(status).accessibilityIdentifier("business-status")
                TextField("Fixture username", text: $username).textFieldStyle(.roundedBorder).textInputAutocapitalization(.never).autocorrectionDisabled().focused($focused, equals: "username").accessibilityIdentifier("username")
                SecureField("Fixture password", text: $password).textFieldStyle(.roundedBorder).focused($focused, equals: "password").onSubmit { focused = nil }.accessibilityIdentifier("password")
                Button("Log in") { operation = Task { await login() } }.disabled(pending).accessibilityIdentifier("login")
                Text(greeting).accessibilityIdentifier("greeting")
                Text(badge).accessibilityIdentifier("badge")
                TextField("Search fixture catalog", text: $query).textFieldStyle(.roundedBorder).autocorrectionDisabled().focused($focused, equals: "search").onSubmit { focused = nil }.accessibilityIdentifier("search-input")
                Button("Search") { operation = Task { await search() } }.disabled(pending).accessibilityIdentifier("search-submit")
                Text(count.map { "Results: \($0)" } ?? "Results: idle").accessibilityIdentifier("search-count")
                if count == 0 { Text("没有找到结果").accessibilityIdentifier("empty-state") }
                Text(items.map(\.title).joined(separator: "\n")).accessibilityIdentifier("search-results")
            }.padding(20)
        }.onDisappear { operation?.cancel() }
    }

    @MainActor private func login() async {
        focused = nil; pending = true; status = "Business: pending"
        defer { pending = false }
        do {
            let client = try DemoNetworkClient()
            defer { client.close() }
            let login: DemoLogin = try await client.request("POST", path: "/login", body: ["username": username, "password": password])
            let home: DemoHome = try await client.request("GET", path: "/home", token: login.sessionToken)
            let profile: DemoProfile = try await client.request("GET", path: "/profile", token: login.sessionToken)
            try Task.checkCancellation()
            token = login.sessionToken; greeting = home.greeting; badge = profile.label; status = "Business: ready"
        } catch {
            token = ""; greeting = "未登录"; badge = "—"; status = "Business error: " + error.localizedDescription
        }
    }

    @MainActor private func search() async {
        focused = nil; pending = true; count = nil; items = []; status = "Business: pending"
        defer { pending = false }
        do {
            guard !token.isEmpty else { throw DemoNetworkError.http(401) }
            let client = try DemoNetworkClient()
            defer { client.close() }
            let response: DemoSearch = try await client.request("GET", path: "/search", query: [URLQueryItem(name: "q", value: query)], token: token)
            guard response.total == response.items.count else { throw DemoNetworkError.response }
            try Task.checkCancellation()
            items = response.items; count = response.total; status = "Business: ready"
        } catch { status = "Business error: " + error.localizedDescription }
    }
}
