import SwiftUI

@main struct ViloxMobileApp: App {
    var body: some Scene { WindowGroup { MobileView() } }
}

/// The UI-test target supplies the installed icon and onboarding. The owned
/// XCTest Runner executes native calls; Studio controls its session lifetime.
struct MobileView: View {
    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 24) {
                Text("Vilox Mobile").font(.largeTitle.bold())
                Text("在电脑准备测试").font(.title2)
                Text("连接 USB，或在电脑配置无线开发连接后，在 Vilox Studio 中选择这台 iPhone。保持手机解锁。")
                Text("首次使用按 Studio 提示完成开发者模式与系统签名信任。此页面无需单独连接或授权。")
                Text("请在电脑查看与停止测试。")
                    .font(.footnote).foregroundColor(.secondary)
            }.padding(24)
        }
    }
}
