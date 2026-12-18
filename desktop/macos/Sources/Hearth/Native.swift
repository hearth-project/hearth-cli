import AppKit
import SwiftUI

@MainActor
final class NavModel: ObservableObject {
    @Published var dest: Dest = .user(.overview)
}

/// The native console window: overview, machines, skills and agents, teams,
/// settings, and administration (for admins).
@MainActor final class NativeController {
    static let shared = NativeController()
    private var window: NSWindow?
    let portal = PortalStore()
    let admin = AdminStore()
    let nav = NavModel()

    func show(machines: MachineStore, page: NativePage? = nil) {
        if let p = page { nav.dest = .user(p) }
        if let w = window {
            w.makeKeyAndOrderFront(nil)
            NSApp.activate(ignoringOtherApps: true)
            Task { await portal.refresh(); if portal.me?.admin == true { await admin.refresh() } }
            return
        }
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1080, height: 740),
                         styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                         backing: .buffered, defer: false)
        w.title = "Hearth"
        w.titlebarAppearsTransparent = true
        w.isReleasedWhenClosed = false
        w.minSize = NSSize(width: 820, height: 540)
        w.contentView = NSHostingView(rootView: NativeRoot(machines: machines, portal: portal, admin: admin, nav: nav))
        w.center()
        w.setFrameAutosaveName("HearthNative")
        window = w
        w.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        Task { await portal.refresh(); if portal.me?.admin == true { await admin.refresh() } }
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
    @ObservedObject var machines: MachineStore
    @ObservedObject var portal: PortalStore
    @ObservedObject var admin: AdminStore
    @ObservedObject var nav: NavModel

    @State private var refreshing = false

    private var isAdmin: Bool { portal.me?.admin == true }
    private var busy: Bool { refreshing || machines.syncing || machines.loading || portal.loading || admin.loading }

    var body: some View {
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
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 9)
                }
            }
            .navigationSplitViewColumnWidth(min: 180, ideal: 216, max: 260)
        } detail: {
            Group {
                if portal.loginExpired || machines.loginExpired || (admin.error?.contains("登录已过期") == true) {
                    ExpiredView(retry: { Task { await portal.refresh(); await machines.refresh() } })
                } else {
                    switch nav.dest {
                    case .user(.overview): OverviewPage(portal: portal, machines: machines, go: { nav.dest = .user($0) })
                    case .user(.machines): MachinesPage(store: machines, portal: portal)
                    case .user(.library): LibraryPage(portal: portal, machines: machines)
                    case .user(.teams): TeamsPage(portal: portal)
                    case .user(.settings): MySettingsPage(portal: portal)
                    case .admin(.dashboard): AdminDashboardPage(store: admin)
                    case .admin(.users): AdminUsersPage(store: admin)
                    case .admin(.invites): AdminInvitesPage(store: admin)
                    case .admin(.teams): AdminTeamsPage(store: admin)
                    case .admin(.settings): AdminSettingsPage(store: admin)
                    case .admin(.maintenance): AdminMaintenancePage(store: admin)
                    case .admin(.audit): AdminAuditPage(store: admin)
                    }
                }
            }
            .id(nav.dest)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Color(nsColor: .windowBackgroundColor))
            .toastHost(root: true)
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        guard !busy else { return }
                        refreshing = true
                        Task {
                            defer { refreshing = false }
                            let res = await machines.syncNow()
                            await portal.refresh()
                            if isAdmin { await admin.refresh() }
                            let refreshError = portal.loginExpired ? "登录已过期，请重新登录" : portal.error ?? (isAdmin ? admin.error : nil)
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
    }

    @ViewBuilder private func sidebarBadge(for p: NativePage) -> some View {
        switch p {
        case .machines:
            if machines.onlineCount > 0 {
                Text("\(machines.onlineCount)")
                    .font(.system(size: 10, weight: .semibold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(Theme.ok)
                    .padding(.horizontal, 5.5)
                    .padding(.vertical, 1)
                    .background(Capsule().fill(Theme.ok.opacity(0.14)))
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

struct ExpiredView: View {
    var retry: () -> Void
    @State private var note: String?
    @State private var waiting = false
    var body: some View {
        VStack(spacing: 12) {
            Image(systemName: "lock.trianglebadge.exclamationmark").font(.system(size: 34)).foregroundStyle(Theme.warn)
            Text("登录已过期").font(.system(size: 17, weight: .semibold))
            Text("重新登录后才能查看。选择如流扫码或输入主密码。")
                .font(.system(size: 12)).foregroundStyle(.secondary)
            Button("如流扫码登录") {
                note = Actions.loginInTerminal(aigate: true)
                waiting = true
            }
            Button("主密码登录") {
                note = Actions.loginInTerminal()
                waiting = true
            }
            .modifier(PrimaryButton())
            if let n = note { Text(n).font(.system(size: 11)).foregroundStyle(.tertiary) }
        }
        .task(id: waiting) {
            guard waiting else { return }
            for _ in 0..<200 {
                try? await Task.sleep(nanoseconds: 3_000_000_000)
                if Task.isCancelled { return }
                retry()
            }
        }
    }
}
