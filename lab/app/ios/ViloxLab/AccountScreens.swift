import SwiftUI

struct AccountIdentity: Decodable {
    let token: String
    let username: String
}

private struct AccountDetails: Decodable {
    let displayName: String
    let tier: String
    let badge: String?
}

private struct SearchResults: Decodable {
    let query: String
    let items: [String]
}

/// Account, profile and search are business subpages of the existing login flow.
struct AccountScreen: View {
    let route: String
    @EnvironmentObject var state: LabState
    @State private var details: AccountDetails?
    @State private var query = ""
    @State private var items: [String]?
    @State private var error: String?
    @State private var busy = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if busy { ProgressView().accessibilityIdentifier("lab-account-loading") }
            if state.account == nil {
                Text("Authentication required").accessibilityIdentifier("lab-account-unauthenticated")
                Button("Log in") { state.push("login") }.accessibilityIdentifier("lab-account-login")
            } else if route == "search" {
                TextField("Search", text: $query).textFieldStyle(.roundedBorder)
                    .textInputAutocapitalization(.never).autocorrectionDisabled()
                    .accessibilityIdentifier("lab-search-query")
                Button("Search") { Task { await search() } }
                    .disabled(busy).accessibilityIdentifier("lab-search-submit")
                if let items {
                    Text("Results: \(items.count)").accessibilityIdentifier("lab-search-count")
                    ScrollView {
                        VStack(alignment: .leading, spacing: 8) {
                            ForEach(Array(items.enumerated()), id: \.offset) { index, item in
                                Text(item).accessibilityIdentifier("lab-search-item-\(index)")
                            }
                        }
                    }.accessibilityIdentifier("lab-search-results")
                }
            } else {
                if let details {
                    Text("Hello, \(details.displayName)").accessibilityIdentifier("lab-account-name")
                    Text("Tier: \(details.tier)").accessibilityIdentifier("lab-account-tier")
                    if let badge = details.badge { Text(badge).accessibilityIdentifier("lab-profile-badge") }
                }
                if route == "account" {
                    Button("Profile") { state.push("profile") }.accessibilityIdentifier("lab-account-profile")
                    Button("Search") { state.push("search") }.accessibilityIdentifier("lab-account-search")
                    Button("Log out") { Task { await logout() } }
                        .disabled(busy).accessibilityIdentifier("lab-account-logout")
                }
            }
            if let error { Text(error).accessibilityIdentifier("lab-account-error") }
            Spacer(minLength: 0)
        }
        .padding().frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .task { if route != "search" { await load() } }
    }

    @MainActor private func load() async {
        details = nil; error = nil; busy = true
        defer { busy = false }
        do {
            let (code, data) = try await Net.get(route == "account" ? "/api/account" : "/api/profile",
                token: state.account?.token ?? "")
            guard code == 200 else { error = "HTTP \(code)"; return }
            details = try JSONDecoder().decode(AccountDetails.self, from: data)
        } catch { if !Task.isCancelled { self.error = "Network error" } }
    }

    @MainActor private func search() async {
        items = nil; error = nil; busy = true
        defer { busy = false }
        do {
            // URLComponents preserves punctuation such as &, +, # and Unicode.
            var parts = URLComponents()
            parts.path = "/api/search"
            parts.queryItems = [URLQueryItem(name: "q", value: query)]
            parts.percentEncodedQuery = parts.percentEncodedQuery?.replacingOccurrences(of: "+", with: "%2B")
            guard let path = parts.string else { throw URLError(.badURL) }
            let (code, data) = try await Net.get(path, token: state.account?.token ?? "")
            guard code == 200 else { error = "HTTP \(code)"; return }
            items = try JSONDecoder().decode(SearchResults.self, from: data).items
        } catch { if !Task.isCancelled { self.error = "Network error" } }
    }

    @MainActor private func logout() async {
        error = nil; busy = true
        defer { busy = false }
        do {
            let (code, _) = try await Net.post("/api/logout", json: [:], token: state.account?.token ?? "")
            guard code == 200 else { error = "HTTP \(code)"; return }
            state.account = nil; state.path = ["login"]
        } catch { if !Task.isCancelled { self.error = "Network error" } }
    }
}
