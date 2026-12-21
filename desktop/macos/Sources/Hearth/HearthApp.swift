import ServiceManagement
import SwiftUI

@main
enum Entry {
    @MainActor static func main() {
        try? SMAppService.mainApp.unregister()

        let args = CommandLine.arguments
        if let i = args.firstIndex(of: "--snapshot"), args.count > i + 2 {
            _ = NSApplication.shared
            Snapshot.render(fixture: args[i + 1], outDir: args[i + 2])
            exit(0)
        }
        if let i = args.firstIndex(of: "--qr-preview"), args.count > i + 1 {
            _ = NSApplication.shared
            Snapshot.renderQRPreviews(outDir: args[i + 1])
            exit(0)
        }
        if let i = args.firstIndex(of: "--icon"), args.count > i + 1 {
            _ = NSApplication.shared
            Snapshot.icon(to: args[i + 1])
            exit(0)
        }
        if let i = args.firstIndex(of: "--update-ready"), args.indices.contains(i + 1) {
            let ready = URL(fileURLWithPath: args[i + 1]).standardizedFileURL
            let stage = ready.deletingLastPathComponent()
            if ready.lastPathComponent == "ready", stage.lastPathComponent.hasPrefix(".hearth-app-"),
               stage.deletingLastPathComponent().path == Bundle.main.bundleURL.deletingLastPathComponent().standardizedFileURL.path {
                _ = NotificationCenter.default.addObserver(forName: NSApplication.didFinishLaunchingNotification, object: nil, queue: .main) { _ in
                    try? Data().write(to: ready, options: .withoutOverwriting)
                }
            }
        }
        HearthApp.main()
    }
}

struct HearthApp: App {
    @NSApplicationDelegateAdaptor(HearthAppDelegate.self) private var appDelegate
    @StateObject private var store: MachineStore
    @StateObject private var updates = AppUpdateStore()

    init() {
        let machineStore = MachineStore()
        _store = StateObject(wrappedValue: machineStore)
        NativeController.shared.attach(machines: machineStore)
    }

    var body: some Scene {
        MenuBarExtra {
            MenuView(store: store, updates: updates, openConsole: { page, machineID in
                NativeController.shared.show(machines: store, page: page, machineID: machineID)
            })
        } label: {
            MenuBarLabel(store: store)
        }
        .menuBarExtraStyle(.window)
        .windowResizability(.contentSize)
    }
}

/// The flame in the menu bar: filled on error, circled on warning/attention, outline when healthy.
struct MenuBarLabel: View {
    @ObservedObject var store: MachineStore
    var body: some View {
        if store.loginExpired {
            Image(systemName: "flame.circle.fill")
                .accessibilityLabel("Hearth，登录已过期，请重新登录")
        } else if store.loadState == .deviceRevoked {
            Image(systemName: "flame.circle.fill")
                .accessibilityLabel("Hearth，设备已被撤销")
        } else if store.isOffline {
            Image(systemName: "flame.circle")
                .accessibilityLabel(store.list == nil ? "Hearth，离线，服务器不可达" : "Hearth，离线，显示缓存状态")
        } else if store.hasError {
            Image(systemName: "flame.fill")
                .accessibilityLabel("Hearth，\(store.failingCount) 台机器异常")
        } else if store.error != nil {
            Image(systemName: "flame.circle.fill")
                .accessibilityLabel("Hearth，读取机器状态失败")
        } else if store.warningCount > 0 {
            Image(systemName: "flame.circle.fill")
                .accessibilityLabel("Hearth，\(store.warningCount) 台机器待处理")
        } else {
            Image(systemName: "flame")
                .accessibilityLabel("Hearth，状态正常")
        }
    }
}
