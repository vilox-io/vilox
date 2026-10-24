import SwiftUI

@main struct ViloxMobileApp: App {
    var body: some Scene { WindowGroup { MobileView() } }
}

/// XCTest uses this application as its UI-test target and icon source.
/// Automation and its journal run in the separately signed XCTest runner.
struct MobileView: View {
    @State private var stopMessage = ""
    private var sharedGroup: String? {
        guard let value = Bundle.main.object(forInfoDictionaryKey: "VILOXAppGroup") as? String,
              value.hasPrefix("group."), !value.contains("$(") else { return nil }
        return value
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 24) {
                Text("Vilox Mobile").font(.largeTitle.bold())
                Text("在电脑准备测试").font(.title2)
                Text("连接 USB，或在电脑配置无线开发连接后，在 Vilox Studio 中选择这台 iPhone。保持手机解锁。")
                Text("首次使用按 Studio 提示完成开发者模式与系统签名信任。此页面无需单独连接或授权。")
                if let group = sharedGroup {
                    Button("停止本机运行") {
                        do {
                            _ = try FenceFile(group: group).localStop()
                            stopMessage = "本地围栏已登记；正在执行的操作仍需在电脑核对结果。"
                        } catch { stopMessage = "本地围栏未确认，请在电脑停止并核对执行结果。" }
                    }
                    .buttonStyle(PlainButtonStyle())
                    .foregroundColor(.red)
                    .padding(.horizontal, 12)
                    .frame(minHeight: 44)
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Color.red.opacity(0.35)))
                    Text("停止登记后，正在执行的操作仍需在电脑核对实际结果。")
                        .font(.footnote).foregroundColor(.secondary)
                } else {
                    Text("请在电脑停止测试。")
                        .font(.footnote).foregroundColor(.secondary)
                }
                if !stopMessage.isEmpty { Text(stopMessage).accessibilityAddTraits(.updatesFrequently) }
            }.padding(24)
        }
    }
}
