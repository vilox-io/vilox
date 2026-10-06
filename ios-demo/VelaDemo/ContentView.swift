import SwiftUI

struct ContentView: View {
    @State private var value = ""
    @State private var submitted = ""
    @State private var taps = 0
    @State private var listsVisible = false
    @State private var dialogVisible = false
    @State private var confirmations = 0
    @State private var pinches = 0
    @State private var drops = 0
    @FocusState private var inputFocused: Bool
    private let velaPink = Color(red: 251 / 255, green: 114 / 255, blue: 153 / 255)
    private let velaNavy = Color(red: 24 / 255, green: 32 / 255, blue: 52 / 255)

    var body: some View {
        if listsVisible {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    Button("Back") { listsVisible = false }.accessibilityIdentifier("vela-close-lists")
                    Text("Independent lists").font(.title2)
                    HStack(spacing: 8) {
                        listPane("left")
                        listPane("right")
                    }
                    ScrollView(.horizontal) {
                        HStack(spacing: 0) { ForEach(0..<4, id: \.self) { index in
                            Text("Horizontal page \(index)").frame(width: 240, height: 80).accessibilityIdentifier("vela-page-\(index)")
                        } }
                    }.accessibilityIdentifier("vela-horizontal")
                    Text("Pinch count: \(pinches)").accessibilityIdentifier("vela-pinch-result")
                    Text("Gesture pad").frame(maxWidth: .infinity).frame(height: 180)
                        .background(Color.blue.opacity(0.15)).contentShape(Rectangle())
                        .gesture(MagnificationGesture().onEnded { _ in pinches += 1 })
                        .accessibilityIdentifier("vela-gesture-pad")
                    Text("Drop count: \(drops)").accessibilityIdentifier("vela-drag-result")
                    GeometryReader { geometry in
                        HStack(spacing: 0) {
                            Text("Drag source").frame(maxWidth: .infinity, maxHeight: .infinity).contentShape(Rectangle())
                                .gesture(DragGesture(coordinateSpace: .named("vela-drag-space")).onEnded { value in
                                    if value.location.x > geometry.size.width / 2 && value.location.x < geometry.size.width && value.location.y >= 0 && value.location.y < 70 { drops += 1 }
                                }).accessibilityIdentifier("vela-drag-source")
                            Text("Drop target").frame(maxWidth: .infinity, maxHeight: .infinity).accessibilityIdentifier("vela-drag-target")
                        }.coordinateSpace(name: "vela-drag-space")
                    }.frame(height: 70)
                    Text("Each list scrolls independently.").padding(.bottom, 400)
                }.padding(20)
            }.accessibilityIdentifier("vela-nested-page")
        } else {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("Vela Demo")
                    .font(.system(size: 28, weight: .bold))
                    .foregroundStyle(velaNavy)
                    .accessibilityIdentifier("vela-title")
                Text("Cross-platform provider contract")
                    .font(.system(size: 15))
                    .foregroundStyle(.secondary)
                    .accessibilityIdentifier("vela-subtitle")
                Button("Nested lists") { inputFocused = false; listsVisible = true }
                    .accessibilityIdentifier("vela-open-lists")
                TextField("Enter test text", text: $value)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(size: 17))
                    .focused($inputFocused)
                    .accessibilityIdentifier("vela-input")
                Text("Value: \(value)")
                    .foregroundStyle(Color(red: 64 / 255, green: 80 / 255, blue: 106 / 255))
                    .accessibilityIdentifier("vela-echo")
                Button("Submit") {
                    submitted = value
                    inputFocused = false
                }
                    .frame(maxWidth: .infinity)
                    .buttonStyle(.borderedProminent)
                    .tint(velaPink)
                    .accessibilityIdentifier("vela-submit")
                Text("Submitted: \(submitted)")
                    .foregroundStyle(Color(red: 64 / 255, green: 80 / 255, blue: 106 / 255))
                    .accessibilityIdentifier("vela-submitted")
                Button("Tap count: \(taps)") { taps += 1 }
                    .frame(maxWidth: .infinity)
                    .buttonStyle(.bordered)
                    .tint(Color(red: 36 / 255, green: 89 / 255, blue: 166 / 255))
                    .accessibilityIdentifier("vela-counter")
                Text("Dialog confirmations: \(confirmations)").accessibilityIdentifier("vela-dialog-result")
                Button("Open dialog") { inputFocused = false; dialogVisible = true }
                    .accessibilityIdentifier("vela-open-dialog")
                    .alert("Confirm action", isPresented: $dialogVisible) {
                        Button("Cancel", role: .cancel) {}
                        Button("Confirm") { confirmations += 1 }
                    } message: { Text("The page stays unchanged until confirmation.") }
                Text("Scrollable fixtures")
                    .font(.headline)
                    .foregroundStyle(velaNavy)
                    .padding(.top, 8)
                ForEach(0..<12, id: \.self) { index in
                    Text("Fixture row \(index)")
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(16)
                        .background(.white, in: RoundedRectangle(cornerRadius: 12))
                        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color(red: 222 / 255, green: 227 / 255, blue: 236 / 255)))
                        .accessibilityIdentifier("vela-row-\(index)")
                }
            }
            .padding(20)
        }
        .background(Color(red: 244 / 255, green: 246 / 255, blue: 250 / 255))
        .accessibilityIdentifier("vela-list")
        }
    }

    private func listPane(_ side: String) -> some View {
        ScrollView {
            LazyVStack(spacing: 4) {
                ForEach(0..<80, id: \.self) { index in
                    Text("Repeated row \(index)")
                        .font(.system(size: 14))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.vertical, 18).padding(.horizontal, 8)
                        .background(.white, in: RoundedRectangle(cornerRadius: 8))
                        .accessibilityIdentifier("vela-\(side)-row-\(index)")
                }
            }
        }.frame(maxWidth: .infinity).frame(height: 280)
            .background(Color.gray.opacity(0.1))
            .accessibilityIdentifier("vela-pane-\(side)")
    }
}
