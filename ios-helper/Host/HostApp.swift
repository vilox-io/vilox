import SwiftUI
@main
struct HostApp: App {
    @State private var text = ""
    @State private var clicked = false
    var body: some Scene {
        WindowGroup {
            VStack(spacing: 24) {
                Text("Vela Demo").font(.largeTitle.bold())
                Text("设备自动化测试样本").foregroundStyle(.secondary)
                TextField("输入验证", text: $text).accessibilityIdentifier("mtest-input").textFieldStyle(.roundedBorder)
                Button("禁用按钮") {}.disabled(true).accessibilityIdentifier("disabled-button")
                Button(clicked ? "点击成功" : "点击验证") { clicked = true }.accessibilityIdentifier("test-button")
            }.padding(32)
        }
    }
}
