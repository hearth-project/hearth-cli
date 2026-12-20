import AppKit
import Combine
import SwiftUI

extension Notification.Name {
    /// Posted when any surface initiates an explicit logout.
    static let hearthDidLogout = Notification.Name("HearthDidLogout")
}

enum NativeWindowMode: Equatable {
    case login
    case console
}

enum AuthPhase: Equatable {
    case unknown
    case unauthenticated
    case authenticated
}

enum LoginTriggerSource {
    case notification
    case inAppCallback
    case stateTransition
}

@MainActor
final class HearthAppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        NativeController.shared.applicationDidFinishLaunching()
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        NativeController.shared.handleAppReopen(hasVisibleWindows: flag)
        return false
    }

    func applicationWillTerminate(_ notification: Notification) {
        NativeController.shared.shutdown()
    }
}

@MainActor
final class NavModel: ObservableObject {
    @Published var dest: Dest = .user(.overview)
    @Published var selectedMachineID: String? = nil
}

private enum WindowGeometry {
    static let loginSize = NSSize(width: 380, height: 480)
    static let defaultConsoleSize = NSSize(width: 960, height: 640)
    static let minConsoleSize = NSSize(width: 820, height: 540)
    static let consoleFrameDefaultsKey = "HearthNativeConsoleFrame"
    static let loginStyleMask: NSWindow.StyleMask = [.titled, .closable, .fullSizeContentView]
    static let consoleStyleMask: NSWindow.StyleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
}

/// Manages the lifecycle and presentation mode of Hearth's primary NSWindow:
/// - Unauthenticated launch or logout: opens/shrinks to a compact centered login window (380×480)
///   with all console chrome hidden and brings it to the foreground.
/// - Login success (real-time `HearthDidLoginSuccess` notification, in-app callback, or polling
///   transition from unauthenticated -> authenticated): dismisses any open MenuBarExtra popover,
///   expands/opens to the centered Console window (960×640+), brings it to the foreground, and
///   refreshes all stores.
/// - Authenticated launch: stays quietly in the menu bar until the user opens the Console.
@MainActor
final class NativeController: NSObject, ObservableObject, NSWindowDelegate {
    static let shared = NativeController()

    let portal = PortalStore()
    let admin = AdminStore()
    let nav = NavModel()

    @Published private(set) var windowMode: NativeWindowMode = .console
    @Published private(set) var isWindowVisible = false
    @Published private(set) var loggingOut = false

    private var window: NSWindow?
    private var machines: MachineStore?
    private var cancellables: Set<AnyCancellable> = []
    private var notificationTokens: [NSObjectProtocol] = []

    private var authPhase: AuthPhase = .unknown
    private var didFinishLaunching = false
    private var pendingInitialLoginPresentation = false
    private var pendingConsolePage: NativePage?
    private var pendingMachineID: String?

    private var loginPollTask: Task<Void, Never>?
    private var postLoginRefreshTask: Task<Void, Never>?
    private var suppressUnauthUntil: Date = .distantPast
    private var lastLoginTransitionAt: Date = .distantPast
    private var isAnimatingModeTransition = false

    override private init() {
        super.init()
    }

    // MARK: - Lifecycle Wiring

    func attach(machines: MachineStore) {
        if self.machines === machines { return }
        self.machines = machines
        cancellables.removeAll()

        if notificationTokens.isEmpty {
            let nc = NotificationCenter.default
            notificationTokens.append(
                nc.addObserver(forName: .hearthDidLoginSuccess, object: nil, queue: .main) { _ in
                    Task { @MainActor in
                        NativeController.shared.handleLoginSuccess(source: .notification)
                    }
                }
            )
            notificationTokens.append(
                nc.addObserver(forName: .hearthDidLogout, object: nil, queue: .main) { _ in
                    Task { @MainActor in
                        NativeController.shared.handleLogoutTransition(showToast: true)
                    }
                }
            )
        }

        let triggerEval: () -> Void = { [weak self] in
            self?.evaluateAuthState()
        }

        machines.$loginExpired.dropFirst().receive(on: DispatchQueue.main).sink { _ in triggerEval() }.store(in: &cancellables)
        machines.$loadState.dropFirst().receive(on: DispatchQueue.main).sink { _ in triggerEval() }.store(in: &cancellables)
        machines.$list.dropFirst().receive(on: DispatchQueue.main).sink { _ in triggerEval() }.store(in: &cancellables)
        machines.$loading.dropFirst().receive(on: DispatchQueue.main).sink { _ in triggerEval() }.store(in: &cancellables)
        portal.$loginExpired.dropFirst().receive(on: DispatchQueue.main).sink { _ in triggerEval() }.store(in: &cancellables)
        portal.$me.dropFirst().receive(on: DispatchQueue.main).sink { _ in triggerEval() }.store(in: &cancellables)
        admin.$error.dropFirst().receive(on: DispatchQueue.main).sink { _ in triggerEval() }.store(in: &cancellables)

        evaluateAuthState()
    }

    func applicationDidFinishLaunching() {
        didFinishLaunching = true
        if pendingInitialLoginPresentation {
            pendingInitialLoginPresentation = false
            presentLoginWindow(animate: false)
            return
        }
        evaluateAuthState()
    }

    func handleAppReopen(hasVisibleWindows: Bool) {
        guard let machines else { return }
        if authPhase == .unauthenticated || isCurrentlyExpired() {
            presentLoginWindow(animate: false)
            return
        }
        show(machines: machines, page: nil)
    }

    func shutdown() {
        stopUnauthenticatedPolling()
        postLoginRefreshTask?.cancel()
        postLoginRefreshTask = nil
        cancellables.removeAll()
        notificationTokens.forEach(NotificationCenter.default.removeObserver)
        notificationTokens.removeAll()
    }

    // MARK: - Public Entry Points

    func show(machines: MachineStore, page: NativePage? = nil, machineID: String? = nil) {
        attach(machines: machines)

        if authPhase == .unauthenticated || isCurrentlyExpired() {
            if let page { pendingConsolePage = page }
            if let machineID { pendingMachineID = machineID }
            dismissMenuBarPopover()
            presentLoginWindow(animate: window?.isVisible == true && windowMode != .login)
            return
        }

        if let page { nav.dest = .user(page) }
        if let machineID { nav.selectedMachineID = machineID }
        dismissMenuBarPopover()
        let wasVisibleInLogin = (window?.isVisible == true && windowMode == .login)
        presentConsoleWindow(animate: wasVisibleInLogin, center: wasVisibleInLogin)
        Task { await refreshConsoleStores() }
    }

    /// Unified login-success handler triggered by:
    /// 1) Real-time `Notification.Name("HearthDidLoginSuccess")` from `QRLoginView`
    /// 2) Direct `UnauthenticatedLoginContainer(onLoginSuccess:)` callback
    /// 3) Polling state transition `.unauthenticated -> .authenticated` (e.g. terminal `hearth login`)
    func handleLoginSuccess(source: LoginTriggerSource) {
        // Deduplicate simultaneous notification + callback + polling signals.
        if authPhase == .authenticated,
           windowMode == .console,
           let w = window,
           w.isVisible,
           Date().timeIntervalSince(lastLoginTransitionAt) < 1.5 {
            dismissMenuBarPopover()
            bringWindowToFront(w)
            return
        }

        lastLoginTransitionAt = Date()
        suppressUnauthUntil = Date().addingTimeInterval(6.0)
        authPhase = .authenticated
        pendingInitialLoginPresentation = false
        stopUnauthenticatedPolling()

        // Clear stale expired flags immediately so the console renders without flickering back to login.
        machines?.loginExpired = false
        portal.loginExpired = false
        if admin.error?.contains("登录已过期") == true {
            admin.error = nil
        }

        dismissMenuBarPopover()

        let destination = pendingConsolePage ?? .overview
        pendingConsolePage = nil
        if let machineID = pendingMachineID {
            pendingMachineID = nil
            nav.selectedMachineID = machineID
        }
        nav.dest = .user(destination)

        let wasVisibleInLogin = (window?.isVisible == true && windowMode == .login)
        presentConsoleWindow(animate: wasVisibleInLogin, center: true)
        let alreadyFreshMachines = (source == .stateTransition && machines?.list != nil && machines?.loginExpired == false)
        schedulePostLoginFullRefresh(skipImmediateMachineRefresh: alreadyFreshMachines)
    }

    /// Runs `hearth logout`, clears cached account data, and smoothly transitions
    /// the foreground window back into the compact login prompt.
    func logout() async {
        guard !loggingOut else { return }
        loggingOut = true
        defer { loggingOut = false }
        do {
            _ = try await HearthCLI.run(["logout"], timeout: 30)
        } catch {
            Toasts.shared.show("退出登录失败：" + error.localizedDescription, error: true)
            return
        }
        handleLogoutTransition(showToast: true)
    }

    // MARK: - Auth State Machine

    private func isCurrentlyExpired() -> Bool {
        let machineExpired = machines?.loginExpired ?? false
        let portalExpired = portal.loginExpired
        let adminExpired = admin.error?.contains("登录已过期") == true
        return machineExpired || portalExpired || adminExpired
    }

    private func evaluateAuthState() {
        guard let machines else { return }

        let expired = isCurrentlyExpired()
        let machinesConfirmed = machines.list != nil && (machines.loadState == .ready || machines.loadState == .offline)
        let loggedIn = !expired && (machinesConfirmed || portal.me != nil)

        // Ignore stale pre-login expired results while a fresh post-login refresh is settling.
        if expired && Date() < suppressUnauthUntil {
            return
        }

        let previous = authPhase

        if expired {
            authPhase = .unauthenticated
            startUnauthenticatedPolling()

            switch previous {
            case .unknown:
                // Path 1: First status load on launch detected unauthenticated/expired state ->
                // automatically open, center, and foreground the compact login window.
                if didFinishLaunching {
                    presentLoginWindow(animate: false)
                } else {
                    pendingInitialLoginPresentation = true
                }
            case .authenticated:
                handleSessionBecameUnauthenticated()
            case .unauthenticated:
                if windowMode != .login {
                    windowMode = .login
                    if let w = window, w.isVisible {
                        applyWindowMode(.login, to: w, animate: true, center: true)
                    }
                }
            }
        } else if loggedIn {
            authPhase = .authenticated
            pendingInitialLoginPresentation = false
            stopUnauthenticatedPolling()

            switch previous {
            case .unknown:
                // Path 5: App launched already logged in -> remain quietly in the menu bar.
                windowMode = .console
            case .unauthenticated:
                // Path 4 (and fallback for Paths 2 & 3):
                // Detected unauthenticated -> authenticated transition -> open & focus Console!
                handleLoginSuccess(source: .stateTransition)
            case .authenticated:
                if windowMode != .console {
                    windowMode = .console
                    if let w = window, w.isVisible {
                        applyWindowMode(.console, to: w, animate: true, center: true)
                    }
                }
            }
        }
    }

    private func handleLogoutTransition(showToast: Bool) {
        postLoginRefreshTask?.cancel()
        postLoginRefreshTask = nil
        suppressUnauthUntil = .distantPast

        clearAuthenticatedStores()
        authPhase = .unauthenticated
        pendingInitialLoginPresentation = false
        startUnauthenticatedPolling()
        dismissMenuBarPopover()

        let shouldAnimate = (window?.isVisible == true && windowMode == .console)
        presentLoginWindow(animate: shouldAnimate)
        if showToast {
            Toasts.shared.show("已退出登录，请重新登录", error: false)
        }
    }

    private func handleSessionBecameUnauthenticated() {
        postLoginRefreshTask?.cancel()
        postLoginRefreshTask = nil
        machines?.clearForLogout()

        if let w = window, w.isVisible {
            let shouldAnimate = (windowMode == .console)
            presentLoginWindow(animate: shouldAnimate)
            Toasts.shared.show("登录已过期，请重新登录", error: false)
        } else {
            windowMode = .login
        }
    }

    private func clearAuthenticatedStores() {
        if let machines {
            machines.clearForLogout()
        }
        portal.me = nil
        portal.library = nil
        portal.teams = []
        portal.devices = []
        portal.settings = nil
        portal.intents = []
        portal.pendingResident = nil
        portal.error = nil
        portal.updated = nil
        portal.loginExpired = true
        portal.loadState = .loginExpired

        admin.overview = nil
        admin.users = []
        admin.invites = []
        admin.teams = []
        admin.settings = nil
        admin.audit = []
        admin.error = nil
        admin.hasLoaded = false
        admin.updated = nil
        pendingMachineID = nil
        nav.selectedMachineID = nil
    }

    // MARK: - Refresh & External Login Polling

    private func startUnauthenticatedPolling() {
        guard loginPollTask == nil else { return }
        loginPollTask = Task { [weak self] in
            while !Task.isCancelled {
                guard let self, self.authPhase == .unauthenticated else { break }
                let delay: UInt64 = (self.window?.isVisible == true) ? 3_000_000_000 : 10_000_000_000
                try? await Task.sleep(nanoseconds: delay)
                if Task.isCancelled { break }
                guard self.authPhase == .unauthenticated, let machines = self.machines else { break }
                await machines.refresh()
            }
            self?.loginPollTask = nil
        }
    }

    private func stopUnauthenticatedPolling() {
        loginPollTask?.cancel()
        loginPollTask = nil
    }

    private func schedulePostLoginFullRefresh(skipImmediateMachineRefresh: Bool = false) {
        postLoginRefreshTask?.cancel()
        postLoginRefreshTask = Task { [weak self] in
            guard let self else { return }
            await self.performPostLoginRefresh(skipImmediateMachineRefresh: skipImmediateMachineRefresh)
            guard !Task.isCancelled else { return }
            self.suppressUnauthUntil = .distantPast
            self.evaluateAuthState()
        }
    }

    private func performPostLoginRefresh(skipImmediateMachineRefresh: Bool) async {
        guard let machines else { return }

        if skipImmediateMachineRefresh {
            await refreshPortalAfterLogin()
        } else {
            async let machineRefresh: Void = refreshMachinesAfterLogin(machines)
            async let portalRefresh: Void = refreshPortalAfterLogin()
            _ = await (machineRefresh, portalRefresh)
        }
        if !Task.isCancelled && portal.me?.admin == true {
            await admin.refresh()
        }
    }

    private func refreshMachinesAfterLogin(_ machines: MachineStore) async {
        await machines.refresh()
        // If the first call awaited an in-flight pre-login refresh that returned expired,
        // run one guaranteed post-login refresh.
        if !Task.isCancelled && (machines.loginExpired || machines.list == nil) {
            await machines.refresh()
        }
    }

    private func refreshPortalAfterLogin() async {
        // Wait briefly if a pre-login portal refresh is still in flight so we don't drop our call.
        for _ in 0..<40 where portal.loading {
            if Task.isCancelled { return }
            try? await Task.sleep(nanoseconds: 100_000_000)
        }
        await portal.refresh()
        if !Task.isCancelled && portal.loginExpired {
            try? await Task.sleep(nanoseconds: 200_000_000)
            await portal.refresh()
        }
    }

    private func refreshConsoleStores() async {
        await portal.refresh()
        if portal.me?.admin == true {
            await admin.refresh()
        }
    }

    // MARK: - Window Presentation & Geometry

    private func presentLoginWindow(animate: Bool) {
        guard let w = ensureWindow(initialMode: .login) else { return }
        isWindowVisible = true
        applyWindowMode(.login, to: w, animate: animate, center: true)
        bringWindowToFront(w)
    }

    private func presentConsoleWindow(animate: Bool, center: Bool) {
        guard let w = ensureWindow(initialMode: .console) else { return }
        isWindowVisible = true
        applyWindowMode(.console, to: w, animate: animate, center: center)
        bringWindowToFront(w)
    }

    private func ensureWindow(initialMode: NativeWindowMode) -> NSWindow? {
        if let existing = window { return existing }
        guard let machines else { return nil }

        windowMode = initialMode
        let initialSize = (initialMode == .login) ? WindowGeometry.loginSize : WindowGeometry.defaultConsoleSize
        let initialStyle = (initialMode == .login) ? WindowGeometry.loginStyleMask : WindowGeometry.consoleStyleMask

        let w = NSWindow(
            contentRect: NSRect(origin: .zero, size: initialSize),
            styleMask: initialStyle,
            backing: .buffered,
            defer: false
        )
        w.title = (initialMode == .login) ? "登录 Hearth" : "Hearth"
        w.titleVisibility = (initialMode == .login) ? .hidden : .visible
        w.titlebarAppearsTransparent = true
        w.isMovableByWindowBackground = (initialMode == .login)
        w.isReleasedWhenClosed = false
        w.delegate = self
        w.contentView = NSHostingView(
            rootView: NativeRoot(controller: self, machines: machines, portal: portal, admin: admin, nav: nav)
        )
        window = w
        return w
    }

    private func applyWindowMode(_ mode: NativeWindowMode, to w: NSWindow, animate: Bool, center: Bool) {
        let wasVisible = w.isVisible
        let previousMode = windowMode

        if wasVisible && previousMode == .console && mode == .login {
            saveConsoleFrame(w.frame)
        }

        windowMode = mode

        let screen = w.screen ?? NSScreen.main ?? NSScreen.screens.first
        let targetFrame: NSRect
        switch mode {
        case .login:
            targetFrame = centeredFrame(size: WindowGeometry.loginSize, on: screen)
        case .console:
            if center || !wasVisible {
                if !center, let restored = restoredConsoleFrame(for: screen) {
                    targetFrame = restored
                } else {
                    targetFrame = centeredFrame(size: preferredConsoleSize(for: screen), on: screen)
                }
            } else if previousMode == .console {
                targetFrame = w.frame
            } else {
                targetFrame = centeredFrame(size: preferredConsoleSize(for: screen), on: screen)
            }
        }

        isAnimatingModeTransition = true

        switch mode {
        case .login:
            // Relax minSize before shrinking so AppKit does not clamp to minConsoleSize.
            w.minSize = WindowGeometry.loginSize
            w.maxSize = WindowGeometry.loginSize
            w.styleMask = WindowGeometry.loginStyleMask
            w.title = "登录 Hearth"
            w.titleVisibility = .hidden
            w.titlebarAppearsTransparent = true
            w.isMovableByWindowBackground = true
            w.toolbar = nil
            DispatchQueue.main.async { [weak self, weak w] in
                guard let self, let w, self.windowMode == .login else { return }
                w.toolbar = nil
            }
        case .console:
            // Expand maxSize before growing so AppKit does not clamp to loginSize.
            w.minSize = WindowGeometry.minConsoleSize
            w.maxSize = NSSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
            w.styleMask = WindowGeometry.consoleStyleMask
            w.title = "Hearth"
            w.titleVisibility = .visible
            w.titlebarAppearsTransparent = true
            w.isMovableByWindowBackground = false
        }

        let shouldAnimate = animate && wasVisible
        if w.frame != targetFrame {
            w.setFrame(targetFrame, display: true, animate: shouldAnimate)
        }

        DispatchQueue.main.asyncAfter(deadline: .now() + (shouldAnimate ? 0.35 : 0.05)) { [weak self] in
            self?.isAnimatingModeTransition = false
        }
    }

    private func bringWindowToFront(_ w: NSWindow) {
        // An LSUIElement (.accessory) app must switch to .regular while presenting
        // a foreground desktop window so macOS reliably brings it above other apps
        // (and makes it reachable in Cmd+Tab / Dock until closed).
        if NSApp.activationPolicy() != .regular {
            NSApp.setActivationPolicy(.regular)
        }
        if w.isMiniaturized {
            w.deminiaturize(nil)
        }
        w.collectionBehavior.insert(.moveToActiveSpace)
        w.makeKeyAndOrderFront(nil)
        w.orderFrontRegardless()
        NSApp.activate(ignoringOtherApps: true)

        // Re-assert foreground focus on the next runloop turn in case AppKit
        // finishes applying the .accessory -> .regular policy transition asynchronously.
        DispatchQueue.main.async { [weak w] in
            guard let w, w.isVisible else { return }
            NSApp.activate(ignoringOtherApps: true)
            w.makeKeyAndOrderFront(nil)
        }
    }

    private func dismissMenuBarPopover() {
        for candidate in NSApp.windows where candidate !== window && candidate.isVisible {
            if candidate.sheetParent === window { continue }
            if candidate is NSOpenPanel || candidate is NSSavePanel { continue }
            let className = NSStringFromClass(type(of: candidate))
            // Never hide the menu bar icon's own NSStatusBarWindow.
            if className.contains("StatusBar") { continue }
            if className.contains("MenuBarExtra")
                || className.contains("Popover")
                || (candidate is NSPanel && !candidate.styleMask.contains(.titled)) {
                candidate.orderOut(nil)
            }
        }
    }

    private func centeredFrame(size: NSSize, on screen: NSScreen?) -> NSRect {
        let visible = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let width = min(size.width, visible.width)
        let height = min(size.height, visible.height)
        let origin = NSPoint(
            x: round(visible.midX - width / 2),
            y: round(visible.midY - height / 2)
        )
        return NSRect(origin: origin, size: NSSize(width: width, height: height))
    }

    private func preferredConsoleSize(for screen: NSScreen?) -> NSSize {
        if let saved = loadSavedConsoleFrame() {
            let visible = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
            let w = min(max(saved.width, WindowGeometry.minConsoleSize.width), visible.width)
            let h = min(max(saved.height, WindowGeometry.minConsoleSize.height), visible.height)
            return NSSize(width: w, height: h)
        }
        return WindowGeometry.defaultConsoleSize
    }

    private func restoredConsoleFrame(for screen: NSScreen?) -> NSRect? {
        guard let saved = loadSavedConsoleFrame() else { return nil }
        guard saved.width >= WindowGeometry.minConsoleSize.width,
              saved.height >= WindowGeometry.minConsoleSize.height else { return nil }
        let visible = (NSScreen.screens.first { $0.visibleFrame.intersects(saved) } ?? screen)?.visibleFrame
            ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let width = min(saved.width, visible.width)
        let height = min(saved.height, visible.height)
        let x = min(max(saved.origin.x, visible.minX), visible.maxX - width)
        let y = min(max(saved.origin.y, visible.minY), visible.maxY - height)
        return NSRect(x: x, y: y, width: width, height: height)
    }

    private func saveConsoleFrame(_ frame: NSRect) {
        guard frame.width >= WindowGeometry.minConsoleSize.width,
              frame.height >= WindowGeometry.minConsoleSize.height else { return }
        UserDefaults.standard.set(NSStringFromRect(frame), forKey: WindowGeometry.consoleFrameDefaultsKey)
    }

    private func loadSavedConsoleFrame() -> NSRect? {
        guard let raw = UserDefaults.standard.string(forKey: WindowGeometry.consoleFrameDefaultsKey) else { return nil }
        let rect = NSRectFromString(raw)
        return rect.isEmpty ? nil : rect
    }

    // MARK: - NSWindowDelegate

    func windowDidResize(_ notification: Notification) {
        guard let w = notification.object as? NSWindow,
              w === window,
              windowMode == .console,
              !isAnimatingModeTransition else { return }
        saveConsoleFrame(w.frame)
    }

    func windowDidMove(_ notification: Notification) {
        guard let w = notification.object as? NSWindow,
              w === window,
              windowMode == .console,
              !isAnimatingModeTransition else { return }
        saveConsoleFrame(w.frame)
    }

    func windowWillClose(_ notification: Notification) {
        guard let closed = notification.object as? NSWindow, closed === window else { return }
        isWindowVisible = false
        if windowMode == .console {
            saveConsoleFrame(closed.frame)
        }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            if self.window?.isVisible != true {
                NSApp.setActivationPolicy(.accessory)
            }
        }
    }
}

enum AdminPage: String, CaseIterable, Identifiable {
    case dashboard, users, invites, teams, settings, maintenance, audit
    var id: String { rawValue }
    var title: String {
        switch self {
        case .dashboard: return "管理概览"
        case .users: return "用户"
        case .invites: return "邀请码"
        case .teams: return "团队管理"
        case .settings: return "服务器设置"
        case .maintenance: return "维护"
        case .audit: return "审计日志"
        }
    }
    var icon: String {
        switch self {
        case .dashboard: return "chart.bar.xaxis"
        case .users: return "person.crop.circle"
        case .invites: return "ticket"
        case .teams: return "person.3"
        case .settings: return "gearshape"
        case .maintenance: return "wrench.and.screwdriver"
        case .audit: return "list.bullet.rectangle"
        }
    }
    var tint: Color {
        switch self {
        case .dashboard: return Theme.blue
        case .users: return Theme.purple
        case .invites: return Theme.accent
        case .teams: return Theme.ok
        case .settings: return Theme.slate
        case .maintenance: return Theme.warn
        case .audit: return Theme.idle
        }
    }
}

enum Dest: Hashable {
    case user(NativePage)
    case admin(AdminPage)
}

enum NativePage: String, CaseIterable, Identifiable {
    case overview, machines, library, teams, settings
    var id: String { rawValue }
    var title: String {
        switch self {
        case .overview: return "概览"
        case .machines: return "机器"
        case .library: return "技能与 Agent"
        case .teams: return "团队"
        case .settings: return "我的设置"
        }
    }
    var icon: String {
        switch self {
        case .overview: return "square.grid.2x2"
        case .machines: return "desktopcomputer"
        case .library: return "books.vertical"
        case .teams: return "person.2"
        case .settings: return "gearshape"
        }
    }
    var tint: Color {
        switch self {
        case .overview: return Theme.blue
        case .machines: return Theme.ok
        case .library: return Theme.accent
        case .teams: return Theme.purple
        case .settings: return .gray
        }
    }
}

struct NativeRoot: View {
    @ObservedObject var controller: NativeController
    @ObservedObject var machines: MachineStore
    @ObservedObject var portal: PortalStore
    @ObservedObject var admin: AdminStore
    @ObservedObject var nav: NavModel

    @State private var refreshing = false
    @State private var confirmLogout = false

    private var isAdmin: Bool { portal.me?.admin == true }
    private var busy: Bool { refreshing || machines.syncing || machines.loading || portal.loading || admin.loading }

    var body: some View {
        Group {
            if controller.windowMode == .login {
                if controller.isWindowVisible {
                    UnauthenticatedLoginContainer(onLoginSuccess: {
                        controller.handleLoginSuccess(source: .inAppCallback)
                    })
                    .id(NativeWindowMode.login)
                } else {
                    Color(nsColor: .windowBackgroundColor)
                }
            } else {
                consoleBody
                    .id(NativeWindowMode.console)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color(nsColor: .windowBackgroundColor))
        .toastHost(root: true)
    }

    private var consoleBody: some View {
        NavigationSplitView {
            VStack(spacing: 0) {
                List(selection: Binding<Dest?>(get: { nav.dest }, set: { if let d = $0 { nav.dest = d } })) {
                    Section("工作区") {
                        ForEach(NativePage.allCases) { p in
                            HStack {
                                Label { Text(p.title) } icon: { Image(systemName: p.icon).foregroundStyle(.secondary) }
                                Spacer()
                                sidebarBadge(for: p)
                            }
                            .tag(Dest.user(p))
                        }
                    }
                    if isAdmin {
                        Section("管理") {
                            ForEach(AdminPage.allCases) { p in
                                Label { Text(p.title) } icon: { Image(systemName: p.icon).foregroundStyle(.secondary) }
                                    .tag(Dest.admin(p))
                            }
                        }
                    }
                }
                .listStyle(.sidebar)
                .environment(\.defaultMinListRowHeight, 32)

                if let email = machines.list?.email ?? portal.me?.email {
                    Divider().opacity(0.4)
                    HStack(spacing: 8) {
                        AppTile(size: 28)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(email)
                                .font(.system(size: 11, weight: .medium))
                                .lineLimit(1)
                                .truncationMode(.middle)
                            if let server = machines.list?.server {
                                Text(server.replacingOccurrences(of: "https://", with: "").replacingOccurrences(of: "http://", with: ""))
                                    .font(.caption)
                                    .foregroundStyle(.tertiary)
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                            }
                        }
                        Spacer(minLength: 0)
                        Button {
                            confirmLogout = true
                        } label: {
                            if controller.loggingOut {
                                ProgressView().controlSize(.mini)
                            } else {
                                Image(systemName: "rectangle.portrait.and.arrow.right")
                                    .font(.system(size: 12))
                                    .foregroundStyle(.secondary)
                            }
                        }
                        .buttonStyle(.borderless)
                        .disabled(controller.loggingOut)
                        .help("退出登录")
                        .accessibilityLabel("退出登录")
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 9)
                }
            }
            .navigationSplitViewColumnWidth(min: 180, ideal: 216, max: 260)
        } detail: {
            Group {
                switch nav.dest {
                case .user(.overview):
                    OverviewPage(
                        portal: portal,
                        machines: machines,
                        go: { nav.dest = .user($0) },
                        goMachine: { id in
                            nav.selectedMachineID = id
                            nav.dest = .user(.machines)
                        }
                    )
                case .user(.machines): MachinesPage(store: machines, portal: portal, nav: nav)
                case .user(.library): LibraryPage(portal: portal, machines: machines)
                case .user(.teams): TeamsPage(portal: portal)
                case .user(.settings): MySettingsPage(portal: portal, go: { nav.dest = .user($0) })
                case .admin(.dashboard): AdminDashboardPage(store: admin, go: { nav.dest = .admin($0) })
                case .admin(.users): AdminUsersPage(store: admin)
                case .admin(.invites): AdminInvitesPage(store: admin)
                case .admin(.teams): AdminTeamsPage(store: admin)
                case .admin(.settings): AdminSettingsPage(store: admin)
                case .admin(.maintenance): AdminMaintenancePage(store: admin)
                case .admin(.audit): AdminAuditPage(store: admin)
                }
            }
            .id(nav.dest)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Color(nsColor: .windowBackgroundColor))
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        guard !busy else { return }
                        refreshing = true
                        Task {
                            defer { refreshing = false }
                            let res = await machines.syncNow()
                            await portal.refresh()
                            if machines.loginExpired || portal.loginExpired { return }
                            if isAdmin { await admin.refresh() }
                            let refreshError = portal.error ?? (isAdmin ? admin.error : nil)
                            if res.ok, let refreshError {
                                Toasts.shared.show("同步完成，控制台刷新失败：" + refreshError, error: true)
                            } else {
                                Toasts.shared.show(res.message, error: !res.ok)
                            }
                        }
                    } label: {
                        if busy {
                            ProgressView().controlSize(.small)
                        } else {
                            Label("同步与刷新", systemImage: "arrow.triangle.2.circlepath")
                        }
                    }
                    .disabled(busy || machines.loginExpired || portal.loginExpired)
                    .help("同步本机技能、Agent 与配置，并刷新机器和控制台状态")
                }
            }
            .onChange(of: nav.dest) { d in
                if case .admin = d { Task { await admin.refresh() } }
            }
        }
        .confirmationDialog("退出登录？", isPresented: $confirmLogout) {
            Button("退出登录", role: .destructive) {
                Task { await controller.logout() }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("将清除本机登录态并切换回登录窗口，重新登录后即可继续使用 Hearth。")
        }
    }

    @ViewBuilder private func sidebarBadge(for p: NativePage) -> some View {
        switch p {
        case .machines:
            if machines.onlineCount > 0 || machines.attentionCount > 0 {
                let badgeColor = machines.hasError ? Theme.bad : (machines.warningCount > 0 ? Theme.warn : Theme.ok)
                Text("\(machines.onlineCount)")
                    .font(.system(size: 10, weight: .semibold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(badgeColor)
                    .padding(.horizontal, 5.5)
                    .padding(.vertical, 1)
                    .background(Capsule().fill(badgeColor.opacity(0.14)))
            }
        case .library:
            if let n = portal.library?.items.count, n > 0 {
                Text("\(n)")
                    .font(.system(size: 10, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.tertiary)
            }
        default:
            EmptyView()
        }
    }
}
