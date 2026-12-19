import AppKit
import SwiftUI

/// The one action notice of the Hearth window. Pages and sheets don't draw
/// their own banners: the topmost layer (the open sheet, else the window)
/// shows it as a floating toast. Success hides itself after two seconds;
/// errors stay until closed.
@MainActor
final class Toasts: ObservableObject {
    static let shared = Toasts()
    @Published private(set) var text: String?
    @Published private(set) var isError = false
    /// Number of sheets on screen; the toast is drawn by the layer at this depth.
    @Published var depth = 0
    private var generation = 0

    func show(_ text: String, error: Bool) {
        generation += 1
        let g = generation
        self.text = text
        isError = error
        Self.announce(text, urgent: error)
        guard !error else { return }
        Task { [weak self] in
            try? await Task.sleep(nanoseconds: 2_000_000_000)
            guard let self, self.generation == g else { return }
            self.text = nil
        }
    }

    func hide() {
        generation += 1
        text = nil
    }

    static func announce(_ message: String, urgent: Bool = false) {
        guard !Snapshot.active, let app = NSApp else { return }
        let priority = urgent ? NSAccessibilityPriorityLevel.high : .medium
        NSAccessibility.post(
            element: app,
            notification: .announcementRequested,
            userInfo: [
                .announcement: message,
                .priority: priority.rawValue,
            ]
        )
    }
}

struct ToastView: View {
    var text: String
    var isError: Bool
    var close: () -> Void
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: isError ? "exclamationmark.triangle.fill" : "checkmark.circle.fill")
                .foregroundStyle(isError ? Theme.bad : Theme.ok)
            Text(text).font(.system(size: 12, weight: .medium)).lineLimit(3)
                .fixedSize(horizontal: false, vertical: true)
            if isError {
                Button(action: close) {
                    Image(systemName: "xmark")
                        .font(.system(size: 9, weight: .bold))
                        .frame(width: 20, height: 20)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .foregroundStyle(.secondary)
                .accessibilityLabel("关闭错误提示")
                .help("关闭")
            }
        }
        .padding(.horizontal, 14).padding(.vertical, 9)
        .background {
            if reduceTransparency || Snapshot.active {
                Capsule().fill(Theme.menuBackground)
            } else {
                Capsule().fill(.regularMaterial)
            }
        }
        .overlay(Capsule().strokeBorder(Color.primary.opacity(0.1)))
        .shadow(color: .black.opacity(reduceTransparency ? 0.08 : 0.16), radius: 10, y: 4)
        .frame(maxWidth: 460)
        .padding(.top, 10)
        .transition(.move(edge: .top).combined(with: .opacity))
        .accessibilityElement(children: .contain)
    }
}

@MainActor
struct ToastHost: ViewModifier {
    var root: Bool
    @ObservedObject private var center = Toasts.shared
    @State private var level: Int?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func body(content: Content) -> some View {
        content
            .overlay(alignment: .top) {
                if (root ? 0 : level) == center.depth, let t = center.text {
                    ToastView(text: t, isError: center.isError) { center.hide() }
                }
            }
            .animation(Theme.motion(.easeOut(duration: 0.2), reduce: reduceMotion), value: center.text)
            .onAppear {
                guard !root, level == nil else { return }
                center.depth += 1
                level = center.depth
            }
            .onDisappear {
                guard !root, level != nil else { return }
                center.depth = max(0, center.depth - 1)
                level = nil
            }
    }
}

extension View {
    /// Draw the window's action notice here when this is the topmost layer.
    /// Use `root: true` on the window content and the default on each sheet.
    func toastHost(root: Bool = false) -> some View { modifier(ToastHost(root: root)) }
}
