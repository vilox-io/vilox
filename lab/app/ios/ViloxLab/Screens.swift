import SwiftUI
import LabNetworking
import UserNotifications

// ---- login ---------------------------------------------------------------

struct LoginScreen: View {
    @EnvironmentObject var state: LabState
    @State private var disabledTaps = 0
    @State private var consent = false
    @State private var username = ""
    @State private var password = ""
    @State private var nickname = ""
    @State private var punct = ""
    @State private var bio = ""
    @State private var error: String?
    @State private var welcome: String?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                TextField("Username", text: $username).textFieldStyle(.roundedBorder)
                    .textInputAutocapitalization(.never).autocorrectionDisabled()
                    .accessibilityIdentifier("lab-login-username")
                SecureField("Password", text: $password).textFieldStyle(.roundedBorder)
                    .accessibilityIdentifier("lab-login-password")
                TextField("Nickname", text: $nickname).textFieldStyle(.roundedBorder)
                    .accessibilityIdentifier("lab-login-nickname")
                Text("Nickname: \(nickname)").accessibilityIdentifier("lab-login-nickname-echo")
                // Spec: UTF-16 code unit count, identical to Kotlin String.length.
                Text(verbatim: "Length: \(nickname.utf16.count)").accessibilityIdentifier("lab-login-nickname-length")
                Toggle("Remember selection", isOn: $consent).accessibilityIdentifier("lab-form-consent")
                TextField("Punctuation", text: $punct).textFieldStyle(.roundedBorder)
                    .accessibilityIdentifier("lab-login-punct")
                Text("Punct: \(punct)").accessibilityIdentifier("lab-login-punct-echo")
                TextEditor(text: $bio)
                    .frame(minHeight: 96, maxHeight: 200)
                    .border(Color.secondary)
                    .accessibilityLabel("Bio")
                    .accessibilityIdentifier("lab-login-bio")
                    .onChange(of: bio) { value in
                        if value.utf16.count > 2000 { bio = truncateUTF16(value, 2000) }
                    }
                Text(verbatim: "Bio: \(bio.utf16.count)/2000").accessibilityIdentifier("lab-login-bio-count")
                Button("登录") { Task { await submit() } }
                    .buttonStyle(.borderedProminent)
                    .accessibilityIdentifier("lab-login-submit")
                if let error { Text(error).foregroundStyle(.red).accessibilityIdentifier("lab-login-error") }
                if let welcome { Text("Welcome, \(welcome)").accessibilityIdentifier("lab-login-result") }
                if state.account != nil {
                    Button("My account") { state.push("account") }.accessibilityIdentifier("lab-account-open")
                }
                Button("Disabled action") { disabledTaps += 1 }
                    .disabled(true)
                    .accessibilityIdentifier("lab-ui-disabled")
                Text("Disabled taps: \(disabledTaps)").accessibilityIdentifier("lab-ui-disabled-count")
            }
            .padding()
        }
        .accessibilityIdentifier("lab-login-scroll")
    }

    @MainActor func submit() async {
        error = nil; welcome = nil
        let prior = state.account?.token ?? ""
        state.account = nil
        if username.isEmpty { error = "请输入用户名"; return }
        if password.count < 6 { error = "密码至少 6 位"; return }
        do {
            let (code, data) = try await Net.post("/api/login", json: ["username": username, "password": password], token: prior)
            switch code {
            case 200:
                let identity = try JSONDecoder().decode(AccountIdentity.self, from: data)
                guard !identity.token.isEmpty, !identity.username.isEmpty else { throw URLError(.cannotParseResponse) }
                state.account = identity; welcome = identity.username
            case 401: error = "用户名或密码错误"
            default: error = "HTTP \(code)"
            }
        } catch { self.error = "网络错误\n" + Net.failureDescription(error) }
    }
}

/// Keeps at most `limit` UTF-16 code units without splitting a Character.
func truncateUTF16(_ s: String, _ limit: Int) -> String {
    var out = "", units = 0
    for ch in s {
        let n = ch.utf16.count
        if units + n > limit { break }
        out.append(ch); units += n
    }
    return out
}

// ---- list ----------------------------------------------------------------

struct ListScreen: View {
    @EnvironmentObject var state: LabState
    @State private var loaded = 100
    @State private var refreshes = 0
    @State private var selected = "none"

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 16) {
                Text("Refreshes: \(refreshes)").accessibilityIdentifier("lab-list-refresh-count")
                Text("Selected: \(selected)").accessibilityIdentifier("lab-list-selected")
                Spacer()
            }
            .padding(.horizontal)
            List {
                ScrollView(.horizontal) {
                    LazyHStack(spacing: 8) {
                        ForEach(0..<30, id: \.self) { n in
                            Text("Card \(n)")
                                .frame(width: 120, height: 80)
                                .background(Color(red: 0.88, green: 0.91, blue: 1))
                                .accessibilityIdentifier("lab-card-\(n)")
                        }
                    }
                }
                .frame(height: 96)
                .accessibilityIdentifier("lab-carousel")
                Button("Independent lists") { state.push("panes") }.accessibilityIdentifier("lab-list-panes-open")
                ForEach(0..<loaded, id: \.self) { n in
                    Button("Row \(n)") { selected = "\(n)" }
                        .frame(height: 48)
                        .accessibilityIdentifier("lab-row-\(n)")
                }
                Text(loaded >= 1000 ? "End of list" : "Loaded \(loaded)/1000")
                    .accessibilityIdentifier("lab-list-footer")
                    .task(id: loaded) {
                        guard loaded < 1000 else { return }
                        try? await Task.sleep(nanoseconds: 300_000_000)
                        loaded = min(loaded + 100, 1000)
                    }
            }
            .listStyle(.plain)
            .accessibilityIdentifier("lab-list")
            .refreshable {
                try? await Task.sleep(nanoseconds: 300_000_000)
                loaded = 100
                refreshes += 1
            }
        }
    }
}

struct IndependentListsScreen: View {
    var body: some View {
        HStack(spacing: 8) {
            ForEach(["left", "right"], id: \.self) { side in
                ScrollView(.vertical) {
                    VStack(spacing: 0) {
                        ForEach(0..<21, id: \.self) { index in
                            Text("Repeated row \(index)").frame(maxWidth: .infinity, minHeight: 56)
                        }
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .accessibilityIdentifier("lab-pane-\(side)")
            }
        }
    }
}

// ---- overlays ------------------------------------------------------------

struct OverlayScreen: View {
    @State private var dialog = false
    @State private var dialogResult = "none"
    @State private var sheet = false
    @State private var sheetResult = "none"
    @State private var toastToken = 0
    @State private var mask = true
    @State private var maskedTaps = 0
    @State private var permission = "unknown"
    @State private var temporaryMask = false
    @State private var temporaryTaps = 0

    var body: some View {
        ZStack(alignment: .bottom) {
            ScrollView {
                VStack(alignment: .leading, spacing: 8) {
                    Button("Open dialog") { dialog = true }.accessibilityIdentifier("lab-overlay-open-dialog")
                    Text("Dialog: \(dialogResult)").accessibilityIdentifier("lab-overlay-dialog-result")
                    Button("Open sheet") { sheet = true }.accessibilityIdentifier("lab-overlay-open-sheet")
                    Text("Sheet: \(sheetResult)").accessibilityIdentifier("lab-overlay-sheet-result")
                    Button("Show toast") { toastToken += 1 }.accessibilityIdentifier("lab-overlay-show-toast")
                    Button("Masked action") { maskedTaps += 1 }
                        .buttonStyle(.bordered)
                        .accessibilityIdentifier("lab-overlay-masked")
                        .overlay {
                            if mask {
                                // Translucent layer that swallows taps aimed at the button below.
                                Color.black.opacity(0.4)
                                    .contentShape(Rectangle())
                                    .onTapGesture {}
                                    .accessibilityIdentifier("lab-overlay-mask")
                            }
                        }
                    Text("Masked taps: \(maskedTaps)").accessibilityIdentifier("lab-overlay-masked-count")
                    Button("Remove mask") { mask = false }.accessibilityIdentifier("lab-overlay-unmask")
                    Button("Request permission") { Task { await requestPermission() } }
                        .accessibilityIdentifier("lab-overlay-permission")
                    Text("Permission: \(permission)").accessibilityIdentifier("lab-overlay-permission-result")
                    Button("Temporary action") { temporaryTaps += 1 }
                        .buttonStyle(.bordered)
                        .accessibilityIdentifier("lab-overlay-temporary-target")
                        .overlay {
                            if temporaryMask {
                                Color.black.opacity(0.4)
                                    .contentShape(Rectangle())
                                    .onTapGesture {}
                                    .accessibilityIdentifier("lab-overlay-temporary-mask")
                                    .task {
                                        do { try await Task.sleep(nanoseconds: 3_000_000_000) }
                                        catch { return }
                                        temporaryMask = false
                                    }
                            }
                        }
                    Button("Show temporary mask") { temporaryMask = true }
                        .accessibilityIdentifier("lab-overlay-temporary-show")
                    Text("Temporary taps: \(temporaryTaps)").accessibilityIdentifier("lab-overlay-temporary-count")
                }
                .padding()
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .accessibilityIdentifier("lab-overlay-scroll")
            if toastToken > 0 {
                Text("已保存")
                    .padding(.horizontal, 16).padding(.vertical, 8)
                    .background(Color.black.opacity(0.85)).foregroundStyle(.white)
                    .padding(32)
                    .accessibilityIdentifier("lab-toast")
                    .task(id: toastToken) {
                        try? await Task.sleep(nanoseconds: 2_000_000_000)
                        toastToken = 0
                    }
            }
        }
        // SwiftUI .alert cannot carry identifiers on its container, so the dialog
        // is a custom overlay with the spec ids.
        .overlay {
            if dialog {
                ZStack {
                    Color.black.opacity(0.3).ignoresSafeArea()
                    VStack(spacing: 16) {
                        Text("确认删除？")
                        HStack(spacing: 24) {
                            Button("取消") { dialog = false; dialogResult = "cancelled" }
                                .accessibilityIdentifier("lab-dialog-cancel")
                            Button("确定") { dialog = false; dialogResult = "confirmed" }
                                .accessibilityIdentifier("lab-dialog-confirm")
                        }
                    }
                    .padding(24)
                    .background(RoundedRectangle(cornerRadius: 12).fill(Color(.systemBackground)))
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("lab-dialog")
                }
            }
        }
        .sheet(isPresented: $sheet) {
            VStack(spacing: 8) {
                ForEach(0..<3, id: \.self) { n in
                    Button("Option \(n)") { sheetResult = "Option \(n)"; sheet = false }
                        .frame(maxWidth: .infinity)
                        .accessibilityIdentifier("lab-sheet-option-\(n)")
                }
            }
            .padding()
            .accessibilityElement(children: .contain)
            .accessibilityIdentifier("lab-sheet")
            .presentationDetents([.height(220)])
        }
    }

    @MainActor func requestPermission() async {
        let granted = (try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .badge])) ?? false
        permission = granted ? "granted" : "denied"
    }
}

// ---- network -------------------------------------------------------------

struct NetworkScreen: View {
    @State private var inFlight = 0
    @State private var tasks: [String: Task<Void, Never>] = [:]
    @State private var longSseFacts: String?
    @State private var bodyFacts: [String: String] = [:]
    @State private var results: [String: String] = [:]
    @State private var grpcFacts: String?
    @State private var grpcBurstProgress: Net.GRPCBurstProgress?
    @State private var failed: String?
    @State private var retryOk = false
    @State private var flakyKey = String(UInt64.random(in: 0...UInt64.max), radix: 16)

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 12) {
                    Text("Server: \(Net.serverDescription)").accessibilityIdentifier("lab-net-server")
                    if inFlight > 0 { ProgressView().accessibilityIdentifier("lab-net-loading") }
                }
                row("lab-net-rest", "REST", "rest") {
                    do {
                        let (code, data) = try await Net.get("/api/items?page=0&size=3")
                        guard code == 200 else { return "REST: error \(code)" }
                        let items = Net.object(data)["items"] as? [[String: Any]] ?? []
                        return "REST: " + items.compactMap { $0["title"] as? String }.joined(separator: ", ")
                    } catch { return "REST: network error" }
                }
                row("lab-net-grpc", "gRPC", "grpc") {
                    grpcFacts = "gRPC wire facts: pending"
                    do {
                        let reply = try await Net.grpcEcho("hello")
                        grpcFacts = grpcWireFacts(reply)
                        return "gRPC: " + reply.message
                    } catch is CancellationError {
                        grpcFacts = "gRPC wire facts: cancelled"
                        return "gRPC: error"
                    } catch {
                        grpcFacts = "gRPC wire facts: decode/request failed: \(error.localizedDescription)"
                        return "gRPC: error"
                    }
                }
                if let grpcFacts {
                    Text(grpcFacts).accessibilityIdentifier("lab-net-grpc-facts")
                }
                Button("Stress: gRPC burst — \(Net.grpcBurstRequests) requests / \(Net.grpcBurstConcurrency) concurrent") {
                    guard tasks["grpc-burst"] == nil else { return }
                    grpcBurstProgress = Net.GRPCBurstProgress()
                    track(key: "grpc-burst") {
                        await Net.grpcBurst { grpcBurstProgress = $0 }
                    }
                }
                .accessibilityIdentifier("lab-net-grpc-burst")
                .disabled(tasks["grpc-burst"] != nil)
                Button("Cancel gRPC burst") { tasks["grpc-burst"]?.cancel() }
                    .accessibilityIdentifier("lab-net-grpc-burst-cancel")
                    .disabled(tasks["grpc-burst"] == nil)
                if let progress = grpcBurstProgress {
                    Text(progress.summary).accessibilityIdentifier("lab-net-grpc-burst-result")
                    if let first = progress.firstServerCount, let last = progress.lastServerCount {
                        Text("gRPC burst server counts: first=\(first), last=\(last)")
                            .accessibilityIdentifier("lab-net-grpc-burst-server-counts")
                    }
                    if !progress.failures.isEmpty {
                        Text(progress.failures.sorted { $0.request < $1.request }
                            .map { "request=\($0.request): \($0.detail)" }.joined(separator: "\n"))
                            .accessibilityIdentifier("lab-net-grpc-burst-errors")
                    }
                }
                row("lab-net-ws", "WebSocket", "ws") {
                    do { return "WebSocket: " + (try await Net.wsEcho("ping")) } catch { return "WebSocket: error" }
                }
                Button("SSE") { track { await sse() } }.accessibilityIdentifier("lab-net-sse")
                if let r = results["sse"] { Text(r).accessibilityIdentifier("lab-net-sse-result") }
                Button("Long SSE") { track(key: "sse-long") { await longSse() } }
                    .accessibilityIdentifier("lab-net-sse-long").disabled(tasks["sse-long"] != nil)
                if let r = results["sse-long"] { Text(r).accessibilityIdentifier("lab-net-sse-long-result") }
                Button("Cancel long SSE") { tasks["sse-long"]?.cancel() }
                    .accessibilityIdentifier("lab-net-sse-long-cancel").disabled(tasks["sse-long"] == nil)
                if let longSseFacts { Text(longSseFacts).accessibilityIdentifier("lab-net-sse-long-facts") }
                ForEach(Net.BodyFixture.allCases, id: \.rawValue) { fixture in
                    let key = "body-" + fixture.rawValue
                    Button(fixture.label) { track(key: key) { await bodyFixture(fixture) } }
                        .accessibilityIdentifier("lab-net-" + key).disabled(tasks[key] != nil)
                    if let r = results[key] { Text(r).accessibilityIdentifier("lab-net-" + key + "-result") }
                    if let facts = bodyFacts[key] { Text(facts).accessibilityIdentifier("lab-net-" + key + "-facts") }
                }
                row("lab-net-h2", "HTTP/2", "h2") {
                    do {
                        let (_, data) = try await Net.get("/api/proto")
                        return "HTTP/2: " + (Net.object(data)["proto"] as? String ?? "?")
                    } catch { return "HTTP/2: error" }
                }
                row("lab-net-slow", "Slow", "slow") {
                    do { return try await Net.get("/api/slow?ms=3000").0 == 200 ? "Slow: done" : "Slow: error" } catch { return "Slow: error" }
                }
                Button("Fail then retry") { retryOk = false; track { await flaky(retry: false) } }
                    .accessibilityIdentifier("lab-net-fail")
                if let failed {
                    HStack(spacing: 12) {
                        Text("Failed: \(failed)").foregroundStyle(.red).accessibilityIdentifier("lab-net-error")
                        Button("重试") { track { await flaky(retry: true) } }.accessibilityIdentifier("lab-net-retry")
                    }
                }
                if retryOk { Text("Retry: ok").accessibilityIdentifier("lab-net-retry-result") }
                row("lab-net-drop", "Drop", "drop") {
                    do { return "Drop: unexpected \(try await Net.get("/api/drop").0)" } catch { return "Drop: network error" }
                }
            }
            .padding()
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .onDisappear { tasks.values.forEach { $0.cancel() } }
    }

    private func grpcWireFacts(_ reply: LabEchoReply) -> String {
        func optional(_ value: String?) -> String {
            if let value { return "present " + String(reflecting: value) }
            return "absent"
        }
        func child(_ value: LabEchoChild) -> String {
            "label=\(optional(value.label)), retained=\(String(reflecting: value.retained)), stable=\(String(reflecting: value.stable))"
        }
        let selection: String
        switch reply.selection {
        case nil: selection = "selection=absent"
        case .alternate(let value): selection = "selection=alternate " + String(reflecting: value)
        case .selected(let value): selection = "selection=selected {\(child(value))}"
        }
        let childFact: String
        if let value = reply.child { childFact = "child=present {\(child(value))}" }
        else { childFact = "child=absent" }
        return ["gRPC wire facts: count=\(reply.count)", "explicit_empty=\(optional(reply.explicitEmpty))",
                selection, childFact].joined(separator: "\n")
    }

    private func track(key: String = UUID().uuidString, _ work: @escaping @MainActor () async -> Void) {
        guard tasks[key] == nil else { return }
        tasks[key] = Task { @MainActor in
            inFlight += 1
            await work()
            inFlight -= 1
            tasks.removeValue(forKey: key)
        }
    }

    @MainActor private func bodyFixture(_ fixture: Net.BodyFixture) async {
        let key = "body-" + fixture.rawValue
        bodyFacts.removeValue(forKey: key)
        results[key] = fixture.label + ": pending"
        do {
            let result = try await Net.bodyFixture(fixture)
            bodyFacts[key] = result.facts
            results[key] = result.summary
        } catch {
            results[key] = fixture.label + (Task.isCancelled ? ": cancelled" : ": error: " + error.localizedDescription)
        }
    }

    @MainActor private func longSse() async {
        var received = 0
        var ordered = true
        longSseFacts = nil
        results["sse-long"] = "Long SSE: receiving, received=0"
        do {
            let end = try await Net.sse("/api/sse?count=100&intervalMs=100") { tick in
                received += 1
                ordered = ordered && tick == "tick-\(received)"
                results["sse-long"] = "Long SSE: receiving, received=\(received)"
            }
            let complete = received == 100 && ordered && end.doneObserved && end.eofObserved
            longSseFacts = "{\"received\":\(received),\"ordered\":\(ordered),\"doneObserved\":\(end.doneObserved),\"eofObserved\":\(end.eofObserved),\"complete\":\(complete)}"
            results["sse-long"] = "Long SSE: \(complete ? "complete" : "incomplete"), received=\(received), done=\(end.doneObserved), eof=\(end.eofObserved)"
        } catch {
            results["sse-long"] = "Long SSE: \(Task.isCancelled ? "cancelled" : "error"), received=\(received)" + (Task.isCancelled ? "" : ": " + error.localizedDescription)
        }
    }

    @ViewBuilder private func row(_ id: String, _ label: String, _ key: String, _ work: @escaping @MainActor () async -> String) -> some View {
        Button(label) { track { results[key] = await work() } }.accessibilityIdentifier(id)
        if let r = results[key] { Text(r).accessibilityIdentifier(id + "-result") }
    }

    @MainActor private func sse() async {
        var ticks: [String] = []
        results["sse"] = "SSE: "
        do {
            try await Net.sse("/api/sse?count=3&intervalMs=100") { tick in
                ticks.append(tick)
                results["sse"] = "SSE: " + ticks.joined(separator: ",")
            }
        } catch { results["sse"] = "SSE: error" }
    }

    @MainActor private func flaky(retry: Bool) async {
        let code = (try? await Net.get("/api/flaky?key=\(flakyKey)&fails=1").0) ?? -1
        if code == 200 { failed = nil; if retry { retryOk = true } }
        else { failed = code < 0 ? "network error" : "\(code)" }
    }
}
