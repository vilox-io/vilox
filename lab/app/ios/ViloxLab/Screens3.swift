import SwiftUI
import UIKit
import AVFoundation

// ---- native drawing inside declarative UI --------------------------------

struct RenderingScreen: View {
    @State private var taps = 0

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                Text("SwiftUI hosts a native drawing surface. Tap its center to redraw.")
                LabDrawingSurface(taps: taps) { taps += 1 }
                    .frame(height: 240)
                Text("Custom taps: \(taps)").accessibilityIdentifier("lab-render-taps")
                Button("Reset") { taps = 0 }
                    .buttonStyle(.bordered)
                    .accessibilityIdentifier("lab-render-reset")
            }
            .padding()
        }
        .accessibilityIdentifier("lab-render-scroll")
    }
}

private struct LabDrawingSurface: UIViewRepresentable {
    let taps: Int
    let onTap: () -> Void

    func makeUIView(context: Context) -> LabDrawingView {
        let view = LabDrawingView()
        view.onTap = onTap
        return view
    }

    func updateUIView(_ view: LabDrawingView, context: Context) {
        view.onTap = onTap
        view.taps = taps
    }
}

private final class LabDrawingView: UIView {
    var onTap: (() -> Void)?
    var taps = 0 {
        didSet { if taps != oldValue { setNeedsDisplay() } }
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        isOpaque = true
        backgroundColor = .systemIndigo
        // The drawing has one real root identity. Its shapes are pixels, with
        // no synthesized accessibility children standing in for drawn objects.
        isAccessibilityElement = true
        accessibilityIdentifier = "lab-render-surface"
        accessibilityLabel = "Custom drawing surface"
        accessibilityTraits = [.button]
        addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(tapped)))
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }

    @objc private func tapped() { onTap?() }

    override func accessibilityActivate() -> Bool {
        onTap?()
        return true
    }

    override func draw(_ rect: CGRect) {
        guard let context = UIGraphicsGetCurrentContext() else { return }
        context.setFillColor(UIColor.systemIndigo.cgColor)
        context.fill(bounds)

        let center = CGPoint(x: bounds.midX, y: bounds.midY)
        let radius = min(bounds.width, bounds.height) * 0.27
        context.saveGState()
        context.translateBy(x: center.x, y: center.y)
        context.rotate(by: CGFloat(taps % 12) * .pi / 6)
        context.setFillColor((taps.isMultiple(of: 2) ? UIColor.systemOrange : .systemMint).cgColor)
        context.fill(CGRect(x: -radius, y: -radius, width: radius * 2, height: radius * 2))
        context.setStrokeColor(UIColor.white.cgColor)
        context.setLineWidth(5)
        context.strokeEllipse(in: CGRect(x: -radius * 0.6, y: -radius * 0.6,
                                        width: radius * 1.2, height: radius * 1.2))
        context.restoreGState()

        context.setStrokeColor(UIColor.systemYellow.cgColor)
        context.setLineWidth(4)
        context.move(to: CGPoint(x: 20, y: bounds.height - 24))
        context.addLine(to: CGPoint(x: bounds.width - 20, y: 24))
        context.strokePath()
    }
}

// ---- real tabs, paged banner, dynamic list and native sheet ----------------

struct ComponentsScreen: View {
    @State private var tab = 0
    @State private var banner = 0
    @State private var items = Array(0..<3)
    @State private var loadTask: Task<Void, Never>?
    @State private var sheet = false
    @State private var sheetResult = "none"
    private let poster = LabMediaAssets.poster()

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                LabComponentTabs(selection: $tab).frame(height: 58)
                Text("Tab: \(tab)").accessibilityIdentifier("lab-components-tab-result")
                Text(tab == 0 ? "Discover components" : "Saved components")
                    .font(.headline)
                TabView(selection: $banner) {
                    ForEach(0..<3, id: \.self) { page in
                        ZStack(alignment: .bottomLeading) {
                            Color(hue: Double(page) / 3, saturation: 0.35, brightness: 0.8)
                            if let poster {
                                Image(uiImage: poster)
                                    .resizable()
                                    .scaledToFit()
                                    .padding(.horizontal, CGFloat(page) * 12)
                            }
                            Text("Banner \(page)")
                                .font(.title2.bold())
                                .padding(10)
                                .background(.black.opacity(0.65))
                                .foregroundStyle(.white)
                        }
                        .clipShape(RoundedRectangle(cornerRadius: 12))
                        .padding(.horizontal, 4)
                        .tag(page)
                    }
                }
                .tabViewStyle(.page(indexDisplayMode: .always))
                .frame(height: 180)
                .accessibilityIdentifier("lab-components-banner")
                HStack {
                    Button("Next banner") { banner = (banner + 1) % 3 }
                        .accessibilityIdentifier("lab-banner-next")
                    Text("Banner: \(banner)").accessibilityIdentifier("lab-banner-result")
                }
                Button("Load more") { loadMore() }
                    .disabled(loadTask != nil)
                    .accessibilityIdentifier("lab-components-load")
                Text("Items: \(items.count)").accessibilityIdentifier("lab-components-items")
                if loadTask != nil { ProgressView().accessibilityIdentifier("lab-components-loading") }
                Button("Open sheet") { sheet = true }
                    .accessibilityIdentifier("lab-components-open-sheet")
                Text("Sheet: \(sheetResult)").accessibilityIdentifier("lab-components-sheet-result")
                ForEach(items, id: \.self) { item in
                    Text("Dynamic item \(item)")
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(10)
                        .background(Color(.secondarySystemBackground))
                        .accessibilityIdentifier("lab-components-item-\(item)")
                }
            }
            .padding()
        }
        .accessibilityIdentifier("lab-components-scroll")
        .sheet(isPresented: $sheet) {
            VStack(alignment: .leading, spacing: 16) {
                Text("Choose a component").font(.headline)
                ForEach(0..<3, id: \.self) { option in
                    Button("Option \(option)") {
                        sheetResult = "Option \(option)"
                        sheet = false
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .accessibilityIdentifier("lab-components-sheet-option-\(option)")
                }
                Spacer()
            }
            .padding(24)
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .accessibilityElement(children: .contain)
            .accessibilityIdentifier("lab-components-sheet")
        }
        .onDisappear {
            loadTask?.cancel()
            loadTask = nil
        }
    }

    private func loadMore() {
        guard loadTask == nil else { return }
        // This is the scene's asynchronous data load. Leaving the screen
        // cancels it; test code waits on Items rather than sleeping.
        loadTask = Task { @MainActor in
            do { try await Task.sleep(nanoseconds: 300_000_000) }
            catch { return }
            guard !Task.isCancelled else { return }
            let first = items.count
            items.append(contentsOf: first..<(first + 3))
            loadTask = nil
        }
    }
}

private struct LabComponentTabs: UIViewRepresentable {
    @Binding var selection: Int

    func makeCoordinator() -> Coordinator { Coordinator(selection: $selection) }

    func makeUIView(context: Context) -> UITabBar {
        let bar = UITabBar()
        let items = (0..<2).map { index in
            let item = UITabBarItem(title: "Tab \(index)",
                                    image: UIImage(systemName: index == 0 ? "square.grid.2x2" : "bookmark"),
                                    tag: index)
            item.accessibilityIdentifier = "lab-components-tab-\(index)"
            return item
        }
        bar.items = items
        bar.selectedItem = items[selection]
        bar.delegate = context.coordinator
        return bar
    }

    func updateUIView(_ bar: UITabBar, context: Context) {
        context.coordinator.selection = $selection
        bar.selectedItem = bar.items?[selection]
    }

    final class Coordinator: NSObject, UITabBarDelegate {
        var selection: Binding<Int>
        init(selection: Binding<Int>) { self.selection = selection }

        func tabBar(_ tabBar: UITabBar, didSelect item: UITabBarItem) {
            selection.wrappedValue = item.tag
        }
    }
}

// ---- bundled image decoding and AVPlayer playback ------------------------

private enum LabMediaAssets {
    static func poster() -> UIImage? {
        guard let url = Bundle.main.url(forResource: "lab-poster", withExtension: "png"),
              let data = try? Data(contentsOf: url) else { return nil }
        return decode(data)
    }

    static func decode(_ data: Data) -> UIImage? {
        guard let image = UIImage(data: data), image.cgImage != nil else { return nil }
        return image
    }
}

struct MediaScreen: View {
    @State private var image: UIImage? = LabMediaAssets.poster()
    @StateObject private var playback = LabPlaybackModel()
    @Environment(\.scenePhase) private var phase

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                LabDecodedImage(image: image)
                    .frame(maxWidth: .infinity)
                    .frame(height: 160)
                    .background(Color(.secondarySystemBackground))
                Text(image == nil ? "Image: error" : "Image: ready")
                    .accessibilityIdentifier("lab-media-image-state")
                HStack {
                    Button("Load image") { image = LabMediaAssets.poster() }
                        .accessibilityIdentifier("lab-media-image-load")
                    Button("Break image") {
                        image = LabMediaAssets.decode(Data("This is not PNG image data".utf8))
                    }
                    .accessibilityIdentifier("lab-media-image-break")
                }
                LabPlayerSurface(player: playback.player)
                    .frame(height: 200)
                    .background(.black)
                    .accessibilityIdentifier("lab-media-video")
                if let state = playback.state {
                    Text("Video: \(state.rawValue)").accessibilityIdentifier("lab-media-video-state")
                } else {
                    ProgressView().accessibilityIdentifier("lab-media-video-loading")
                }
                Text(playback.hasProgress ? "Video progress: started" : "Video progress: zero")
                    .accessibilityIdentifier("lab-media-progress")
                HStack {
                    Button("Play") { playback.play() }
                        .disabled(!playback.canPlay)
                        .accessibilityIdentifier("lab-media-play")
                    Button("Pause") { playback.pause() }
                        .disabled(!playback.canPlay)
                        .accessibilityIdentifier("lab-media-pause")
                }
            }
            .padding()
        }
        .accessibilityIdentifier("lab-media-scroll")
        .onAppear { playback.prepare() }
        .onDisappear { playback.stop() }
        .onChange(of: phase) { phase in
            if phase != .active { playback.pause() }
        }
    }
}

private struct LabDecodedImage: UIViewRepresentable {
    let image: UIImage?

    func makeUIView(context: Context) -> UIImageView {
        let view = UIImageView()
        view.contentMode = .scaleAspectFit
        view.isAccessibilityElement = true
        view.accessibilityTraits = [.image]
        view.accessibilityIdentifier = "lab-media-image"
        return view
    }

    func updateUIView(_ view: UIImageView, context: Context) {
        view.image = image
        view.accessibilityLabel = image == nil ? "Image unavailable" : "Lab poster"
    }
}

private struct LabPlayerSurface: UIViewRepresentable {
    let player: AVPlayer

    func makeUIView(context: Context) -> LabPlayerView {
        let view = LabPlayerView()
        view.playerLayer.videoGravity = .resizeAspect
        view.playerLayer.player = player
        return view
    }

    func updateUIView(_ view: LabPlayerView, context: Context) {
        view.playerLayer.player = player
    }

    static func dismantleUIView(_ view: LabPlayerView, coordinator: ()) {
        view.playerLayer.player = nil
    }
}

private final class LabPlayerView: UIView {
    override class var layerClass: AnyClass { AVPlayerLayer.self }
    var playerLayer: AVPlayerLayer { layer as! AVPlayerLayer }
}

private final class LabPlaybackModel: ObservableObject {
    enum State: String { case ready, playing, paused, ended, error }

    let player = AVPlayer()
    @Published private(set) var state: State?
    @Published private(set) var hasProgress = false
    private var itemObservation: NSKeyValueObservation?
    private var playerObservation: NSKeyValueObservation?
    private var controlObservation: NSKeyValueObservation?
    private var timeObserver: Any?
    private var notificationObservers: [NSObjectProtocol] = []
    private var interacted = false
    private var ended = false
    private var wantsPlayback = false

    var canPlay: Bool { state != .error && player.currentItem?.status == .readyToPlay }

    func prepare() {
        guard player.currentItem == nil else { return }
        state = nil
        hasProgress = false
        interacted = false
        ended = false
        wantsPlayback = false
        guard let url = Bundle.main.url(forResource: "lab-clip", withExtension: "mp4") else {
            state = .error
            return
        }
        let item = AVPlayerItem(url: url)
        player.replaceCurrentItem(with: item)
        itemObservation = item.observe(\.status, options: [.initial, .new]) { [weak self, weak item] _, _ in
            DispatchQueue.main.async {
                guard let self, let item, self.player.currentItem === item else { return }
                self.syncState()
            }
        }
        playerObservation = player.observe(\.status, options: [.initial, .new]) { [weak self, weak item] _, _ in
            DispatchQueue.main.async {
                guard let self, let item, self.player.currentItem === item else { return }
                self.syncState()
            }
        }
        controlObservation = player.observe(\.timeControlStatus, options: [.initial, .new]) { [weak self, weak item] _, _ in
            DispatchQueue.main.async {
                guard let self, let item, self.player.currentItem === item else { return }
                self.syncState()
            }
        }
        timeObserver = player.addPeriodicTimeObserver(forInterval: CMTime(value: 1, timescale: 10), queue: .main) {
            [weak self, weak item] time in
            guard let self, let item, self.player.currentItem === item else { return }
            // This observes the player's media clock, not a simulated UI timer.
            if time.isNumeric, CMTimeCompare(time, .zero) > 0 { self.hasProgress = true }
        }
        notificationObservers = [
            NotificationCenter.default.addObserver(forName: AVPlayerItem.didPlayToEndTimeNotification,
                                                   object: item, queue: .main) { [weak self, weak item] _ in
                guard let self, let item, self.player.currentItem === item else { return }
                self.ended = true
                self.state = .ended
            },
            NotificationCenter.default.addObserver(forName: AVPlayerItem.failedToPlayToEndTimeNotification,
                                                   object: item, queue: .main) { [weak self, weak item] _ in
                guard let self, let item, self.player.currentItem === item else { return }
                self.state = .error
            },
        ]
    }

    func play() {
        guard canPlay else { return }
        interacted = true
        wantsPlayback = true
        if ended {
            ended = false
            hasProgress = false
            let item = player.currentItem
            player.seek(to: .zero) { [weak self, weak item] finished in
                DispatchQueue.main.async {
                    guard finished, let self, let item, self.player.currentItem === item,
                          self.wantsPlayback else { return }
                    self.player.play()
                }
            }
        } else {
            player.play()
        }
    }

    func pause() {
        wantsPlayback = false
        guard player.currentItem != nil else { return }
        interacted = true
        player.pause()
        syncState()
    }

    func stop() {
        wantsPlayback = false
        player.pause()
        itemObservation?.invalidate()
        playerObservation?.invalidate()
        controlObservation?.invalidate()
        itemObservation = nil
        playerObservation = nil
        controlObservation = nil
        if let timeObserver { player.removeTimeObserver(timeObserver) }
        timeObserver = nil
        notificationObservers.forEach { NotificationCenter.default.removeObserver($0) }
        notificationObservers.removeAll()
        player.replaceCurrentItem(with: nil)
    }

    private func syncState() {
        guard let item = player.currentItem else { return }
        if player.status == .failed || item.status == .failed { state = .error; return }
        guard item.status == .readyToPlay, state != .error else { return }
        if ended { state = .ended; return }
        switch player.timeControlStatus {
        case .playing: state = .playing
        case .paused: state = interacted ? .paused : .ready
        case .waitingToPlayAtSpecifiedRate: break
        @unknown default: break
        }
    }

    deinit {
        player.pause()
        if let timeObserver { player.removeTimeObserver(timeObserver) }
        notificationObservers.forEach { NotificationCenter.default.removeObserver($0) }
    }
}

// ---- in-app startup overlay ----------------------------------------------

struct StartupScreen: View {
    @EnvironmentObject private var labState: LabState
    @State private var state = "ready"
    @State private var startupTask: Task<Void, Never>?
    private var showing: Bool { state == "showing" }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Startup: \(state)").accessibilityIdentifier("lab-startup-state")
            ZStack {
                VStack(alignment: .leading, spacing: 16) {
                    Text("Startup content")
                        .font(.title2)
                        .accessibilityIdentifier("lab-startup-content")
                    Text("Run the in-app startup flow to show its splash overlay.")
                    Button("Start startup") { start() }
                        .buttonStyle(.borderedProminent)
                        .accessibilityIdentifier("lab-startup-start")
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                .disabled(showing)
                .accessibilityHidden(showing)
                if showing {
                    VStack(spacing: 24) {
                        Text("Vilox Lab").font(.largeTitle.bold())
                        ProgressView().tint(.white)
                        Text("Starting your experience")
                        Button("Skip") { skip() }
                            .buttonStyle(.borderedProminent)
                            .tint(.orange)
                            .accessibilityIdentifier("lab-startup-skip")
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Color.indigo)
                    .foregroundStyle(.white)
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("lab-startup-overlay")
                }
            }
        }
        .padding()
        .onAppear {
            if labState.startupPending {
                labState.startupPending = false
                start()
            }
        }
        .onDisappear {
            startupTask?.cancel()
            startupTask = nil
        }
    }

    private func start() {
        startupTask?.cancel()
        state = "showing"
        startupTask = Task { @MainActor in
            do { try await Task.sleep(nanoseconds: 6_000_000_000) }
            catch { return }
            guard !Task.isCancelled else { return }
            state = "completed"
            startupTask = nil
        }
    }

    private func skip() {
        startupTask?.cancel()
        startupTask = nil
        state = "skipped"
    }
}
