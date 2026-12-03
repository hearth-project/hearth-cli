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
        if let i = args.firstIndex(of: "--icon"), args.count > i + 1 {
            _ = NSApplication.shared
            Snapshot.icon(to: args[i + 1])
            exit(0)
        }
        HearthApp.main()
    }
}

struct HearthApp: App {
    @StateObject private var store = MachineStore()
    @StateObject private var updates = AppUpdateStore()

    var body: some Scene {
        MenuBarExtra {
            MenuView(store: store, updates: updates, openConsole: { page in
                NativeController.shared.show(machines: store, page: page)
            })
        } label: {
            MenuBarLabel(store: store)
        }
        .menuBarExtraStyle(.window)
    }
}

/// The flame in the menu bar; filled when a machine has a problem.
struct MenuBarLabel: View {
    @ObservedObject var store: MachineStore
    var body: some View {
        Image(systemName: store.hasError ? "flame.fill" : "flame")
    }
}
