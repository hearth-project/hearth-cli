import AppKit
import SwiftUI

/// Renders the menu with sample data to PNG files (light and dark), for CI
/// and for reviewing the design without a menu bar.
enum Snapshot {
    /// True while rendering PNGs.
    @MainActor static var active = false
    /// Deterministic reference clock from the machine fixture so relative timestamps never drift.
    static var referenceUnix: Int64? = nil

    @MainActor static func render(fixture: String, outDir: String) {
        guard let data = FileManager.default.contents(atPath: fixture),
              let list = try? JSONDecoder().decode(MachineList.self, from: data) else {
            FileHandle.standardError.write("cannot read \(fixture)\n".data(using: .utf8)!)
            exit(1)
        }
        try? FileManager.default.createDirectory(atPath: outDir, withIntermediateDirectories: true)
        active = true
        referenceUnix = list.machines.map(\.last_seen).max()
        let fixtureDir = URL(fileURLWithPath: fixture).deletingLastPathComponent()
        let store = MachineStore(fixture: list)
        let refUnix = referenceUnix ?? Int64(Date().timeIntervalSince1970)
        let refDate = Date(timeIntervalSince1970: TimeInterval(refUnix))
        let offlineSyncedAt = Date(timeIntervalSince1970: TimeInterval(refUnix - 12 * 60))
        let offlineStore = MachineStore(fixture: list, offlineSyncedAt: offlineSyncedAt)
        let offlineEmptyStore = MachineStore.offlineEmptyFixture(referenceDate: refDate)
        let first = store.machines.first(where: { !$0.isThis })?.id ?? store.machines.first?.id
        let expired = MachineStore(fixture: list)
        expired.loginExpired = true
        expired.loadState = .loginExpired
        expired.list = nil
        if let first {
            let page = MachinesPage(store: store, portal: PortalStore(), selectedID: first)
            renderNativePages([("machine-detail", AnyView(page))], outDir: outDir)
        }
        let defaultPortal = fixtureDir.appendingPathComponent("portal.json").path
        let portalPath = ProcessInfo.processInfo.environment["HEARTH_PORTAL_FIXTURE"]
            ?? (FileManager.default.fileExists(atPath: defaultPortal) ? defaultPortal : nil)
        if let pf = portalPath {
            renderNative(
                store: store,
                offlineStore: offlineStore,
                offlineEmptyStore: offlineEmptyStore,
                offlineSyncedAt: offlineSyncedAt,
                portalFixture: pf,
                outDir: outDir
            )
        }
        let defaultAdmin = fixtureDir.appendingPathComponent("admin.json").path
        let adminPath = ProcessInfo.processInfo.environment["HEARTH_ADMIN_FIXTURE"]
            ?? (FileManager.default.fileExists(atPath: defaultAdmin) ? defaultAdmin : nil)
        if let af = adminPath {
            renderAdmin(fixture: af, outDir: outDir)
        }
        for (name, scheme) in [("light", ColorScheme.light), ("dark", ColorScheme.dark)] {
            for (suffix, open, s) in [
                ("", nil as String?, store),
                ("-open", first, store),
                ("-expired", nil as String?, expired),
                ("-offline", nil as String?, offlineStore),
            ] {
                renderMenuView(store: s, scheme: scheme, expanded: open, outPath: (outDir as NSString).appendingPathComponent("menu-\(name)\(suffix).png"))
            }
        }
        let stressFixture = fixtureDir.appendingPathComponent("stress/machines-long-tags.json").path
        if FileManager.default.fileExists(atPath: stressFixture),
           let stressData = FileManager.default.contents(atPath: stressFixture),
           let stressList = try? JSONDecoder().decode(MachineList.self, from: stressData) {
            let prevRef = referenceUnix
            referenceUnix = stressList.machines.map(\.last_seen).max()
            let stressRef = referenceUnix ?? Int64(Date().timeIntervalSince1970)
            let stressStore = MachineStore(fixture: stressList)
            let stressOffline = MachineStore(fixture: stressList, offlineSyncedAt: Date(timeIntervalSince1970: TimeInterval(stressRef - 12 * 60)))
            let stressFirst = stressStore.machines.first(where: { !$0.isThis })?.id ?? stressStore.machines.first?.id
            for (name, scheme) in [("light", ColorScheme.light), ("dark", ColorScheme.dark)] {
                for (suffix, open, s) in [
                    ("", nil as String?, stressStore),
                    ("-open", stressFirst, stressStore),
                    ("-offline", nil as String?, stressOffline),
                ] {
                    renderMenuView(
                        store: s,
                        scheme: scheme,
                        expanded: open,
                        outPath: (outDir as NSString).appendingPathComponent("stress-long-tags-\(name)\(suffix).png")
                    )
                }
            }
            referenceUnix = prevRef
        }
    }

    @MainActor private static func renderMenuView(store: MachineStore, scheme: ColorScheme, expanded: String?, outPath: String) {
        let view = MenuView(store: store, updates: AppUpdateStore(start: false), openConsole: { _, _ in }, snapshot: true, expanded: expanded)
            .environment(\.colorScheme, scheme)
        let host = NSHostingView(rootView: view)
        host.appearance = NSAppearance(named: scheme == .dark ? .darkAqua : .aqua)
        host.frame.size = host.fittingSize
        host.layoutSubtreeIfNeeded()
        guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { return }
        host.cacheDisplay(in: host.bounds, to: rep)
        try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: outPath))
        print(outPath)
    }

    /// The native window's pages (HEARTH_PORTAL_FIXTURE = `hearth app data --json` output).
    @MainActor static func renderNative(
        store: MachineStore,
        offlineStore: MachineStore,
        offlineEmptyStore: MachineStore,
        offlineSyncedAt: Date,
        portalFixture: String,
        outDir: String
    ) {
        guard let data = FileManager.default.contents(atPath: portalFixture),
              let reply = try? JSONDecoder().decode(PortalReply.self, from: data) else {
            FileHandle.standardError.write("cannot read \(portalFixture)\n".data(using: .utf8)!)
            exit(1)
        }
        let portal = PortalStore(fixture: reply)
        let offlinePortal = PortalStore(fixture: reply, offlineSyncedAt: offlineSyncedAt)
        let pages: [(String, AnyView)] = [
            ("overview", AnyView(OverviewPage(portal: portal, machines: store, go: { _ in }))),
            ("overview-offline", AnyView(OverviewPage(portal: offlinePortal, machines: offlineStore, go: { _ in }))),
            ("machines", AnyView(MachinesPage(store: store, portal: portal))),
            ("machines-offline", AnyView(MachinesPage(store: offlineStore, portal: offlinePortal))),
            ("machines-offline-empty", AnyView(MachinesPage(store: offlineEmptyStore, portal: PortalStore()))),
            ("library", AnyView(LibraryPage(portal: portal, machines: store))),
            ("teams", AnyView(TeamsPage(portal: portal))),
            ("settings", AnyView(MySettingsPage(portal: portal, go: { _ in }))),
        ]
        renderNativePages(pages, outDir: outDir)
        renderSheets(portal: portal, outDir: outDir)
    }

    @MainActor private static func renderNativePages(_ pages: [(String, AnyView)], outDir: String) {
        for (name, scheme) in [("light", ColorScheme.light), ("dark", ColorScheme.dark)] {
            for (page, v) in pages {
                let height: CGFloat = (page == "machine-detail") ? 1140 : 760
                let view = v.frame(width: 900, height: height)
                    .background(Color(nsColor: .windowBackgroundColor))
                    .environment(\.colorScheme, scheme)
                let host = NSHostingView(rootView: view)
                host.appearance = NSAppearance(named: scheme == .dark ? .darkAqua : .aqua)
                host.frame = NSRect(x: 0, y: 0, width: 900, height: height)
                host.layoutSubtreeIfNeeded()
                guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { continue }
                host.cacheDisplay(in: host.bounds, to: rep)
                let path = (outDir as NSString).appendingPathComponent("native-\(page)-\(name).png")
                try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: path))
                print(path)
            }
        }
    }

    /// The invite sheet in each of its states, from sample accounts (no
    /// network), and the repository sheet opened to set a commit prefix.
    @MainActor static func renderSheets(portal: PortalStore, outDir: String) {
        let team = portal.teams.first { $0.canPublish } ?? Team(name: "demo", role: "owner", members: [], packages: [])
        let people = [
            TeamMemberSearchResult(email: "zhangsan@example.com", role: nil, in_team: false),
            TeamMemberSearchResult(email: "zhangwei@example.com", role: "maintainer", in_team: true),
            TeamMemberSearchResult(email: "zhangxiaoming.with.a.long.name@example.com", role: nil, in_team: false),
        ]
        let baseNow = referenceUnix ?? Int64(Date().timeIntervalSince1970)
        let code = TeamInviteCode(code: "team-7k2mq9xw4hb3ncfd", expires_at: baseNow + 7 * 86400,
                              role: "member", max_uses: 1)
        let states: [(String, InvitePreview)] = [
            ("search", InvitePreview(mode: .account, query: "zhang", users: people, selected: people[0].email)),
            ("none", InvitePreview(mode: .account, query: "lisi")),
            ("code-new", InvitePreview(mode: .code)),
            ("code", InvitePreview(mode: .code, code: code)),
        ]
        var sheets: [(String, AnyView)] = states.map { s in
            ("invite-" + s.0, AnyView(MemberInviteSheet(portal: portal, team: team, close: {}, preview: s.1)))
        }
        if team.role == "owner" {
            sheets.append(("repo-prefix", AnyView(RepoSheet(portal: portal, team: team, focusPrefix: true) {})))
        }
        if let items = portal.library?.items, !items.isEmpty {
            sheets.append(("share", AnyView(ShareSheet(portal: portal, items: Array(items.prefix(2))) {})))
        }
        for (name, scheme) in [("light", ColorScheme.light), ("dark", ColorScheme.dark)] {
            for (sheet, v) in sheets {
                let view = v.background(Color(nsColor: .windowBackgroundColor)).environment(\.colorScheme, scheme)
                let host = NSHostingView(rootView: view)
                host.appearance = NSAppearance(named: scheme == .dark ? .darkAqua : .aqua)
                host.frame.size = host.fittingSize
                host.layoutSubtreeIfNeeded()
                guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { continue }
                host.cacheDisplay(in: host.bounds, to: rep)
                let path = (outDir as NSString).appendingPathComponent("sheet-\(sheet)-\(name).png")
                try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: path))
                print(path)
            }
        }
    }

    /// The admin pages (HEARTH_ADMIN_FIXTURE = `hearth app admin-data --json` output).
    @MainActor static func renderAdmin(fixture: String, outDir: String) {
        guard let data = FileManager.default.contents(atPath: fixture),
              let reply = try? JSONDecoder().decode(AdminReply.self, from: data) else {
            FileHandle.standardError.write("cannot read \(fixture)\n".data(using: .utf8)!)
            exit(1)
        }
        let admin = AdminStore(fixture: reply)
        let failedAdmin = AdminStore(failedError: "hearth app admin-data 退出码 1：连接服务器超时（hearth.example.com:8787）")
        let pages: [(String, AnyView)] = [
            ("dashboard", AnyView(AdminDashboardPage(store: admin, go: { _ in }))),
            ("users", AnyView(AdminUsersPage(store: admin))),
            ("invites", AnyView(AdminInvitesPage(store: admin))),
            ("teams", AnyView(AdminTeamsPage(store: admin))),
            ("settings", AnyView(AdminSettingsPage(store: admin))),
            ("maintenance", AnyView(AdminMaintenancePage(store: admin))),
            ("audit", AnyView(AdminAuditPage(store: admin))),
            ("error", AnyView(AdminSettingsPage(store: failedAdmin))),
        ]
        for (name, scheme) in [("light", ColorScheme.light), ("dark", ColorScheme.dark)] {
            for (page, v) in pages {
                let view = v.frame(width: 900, height: 760)
                    .background(Color(nsColor: .windowBackgroundColor))
                    .environment(\.colorScheme, scheme)
                let host = NSHostingView(rootView: view)
                host.appearance = NSAppearance(named: scheme == .dark ? .darkAqua : .aqua)
                host.frame = NSRect(x: 0, y: 0, width: 900, height: 760)
                host.layoutSubtreeIfNeeded()
                guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { continue }
                host.cacheDisplay(in: host.bounds, to: rep)
                let path = (outDir as NSString).appendingPathComponent("admin-\(page)-\(name).png")
                try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: path))
                print(path)
            }
        }
    }

    /// Renders standalone QR login card previews (light and dark) for design review.
    @MainActor static func renderQRPreviews(outDir: String) {
        try? FileManager.default.createDirectory(atPath: outDir, withIntermediateDirectories: true)
        active = true
        let cases: [(String, QRLoginController)] = [
            ("1-qr-login-clean", QRLoginController.previewQR()),
            ("2-qr-expired-overlay", QRLoginController.previewExpired()),
            ("3-inline-vault-unlock", QRLoginController.previewVaultUnlock()),
            ("4-inline-vault-reset-confirm", QRLoginController.previewVaultResetConfirm()),
            ("5-inline-vault-error", QRLoginController.previewVaultUnlock(errorMessage: "主密码不正确，请重试", retriesLeft: 2)),
            ("6-qr-scanned-overlay", QRLoginController.previewScanned()),
        ]
        for (suffix, scheme) in [("", ColorScheme.light), ("-dark", ColorScheme.dark)] {
            let canvasBG = scheme == .dark
                ? Color(red: 0.09, green: 0.095, blue: 0.11)
                : Color(red: 0.90, green: 0.905, blue: 0.915)
            let cardBG = scheme == .dark
                ? Color(red: 0.15, green: 0.155, blue: 0.165)
                : Color(red: 0.965, green: 0.965, blue: 0.97)
            let cardShape = RoundedRectangle(cornerRadius: 16, style: .continuous)
            for (name, ctrl) in cases {
                let card = QRLoginView(controller: ctrl, autoStart: false, showQuitAction: true)
                    .background(cardBG, in: cardShape)
                    .overlay(
                        cardShape.strokeBorder(
                            scheme == .dark ? Color.white.opacity(0.10) : Color.black.opacity(0.06),
                            lineWidth: 1
                        )
                    )
                    .shadow(color: Color.black.opacity(scheme == .dark ? 0.45 : 0.14), radius: 22, y: 10)
                    .padding(28)
                    .background(canvasBG)
                    .environment(\.colorScheme, scheme)
                let host = NSHostingView(rootView: card)
                host.appearance = NSAppearance(named: scheme == .dark ? .darkAqua : .aqua)
                host.frame.size = host.fittingSize
                host.layoutSubtreeIfNeeded()
                guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { continue }
                host.cacheDisplay(in: host.bounds, to: rep)
                let path = (outDir as NSString).appendingPathComponent("\(name)\(suffix).png")
                try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: path))
                print(path)
            }
        }
    }

    /// The app icon (1024 px): the flame on a warm rounded square. The build
    /// script turns it into AppIcon.icns.
    @MainActor static func icon(to path: String) {
        let view = ZStack {
            RoundedRectangle(cornerRadius: 230, style: .continuous)
                .fill(LinearGradient(colors: [Color(red: 0.98, green: 0.62, blue: 0.30), Color(red: 0.86, green: 0.33, blue: 0.16)],
                                     startPoint: .top, endPoint: .bottom))
                .frame(width: 824, height: 824)
                .shadow(color: .black.opacity(0.25), radius: 18, y: 10)
            Image(systemName: "flame.fill")
                .font(.system(size: 470, weight: .regular))
                .foregroundStyle(.white)
                .shadow(color: Color(red: 0.6, green: 0.2, blue: 0.05).opacity(0.35), radius: 10, y: 6)
        }
        .frame(width: 1024, height: 1024)
        let host = NSHostingView(rootView: view)
        host.frame = NSRect(x: 0, y: 0, width: 1024, height: 1024)
        host.layoutSubtreeIfNeeded()
        guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { exit(1) }
        host.cacheDisplay(in: host.bounds, to: rep)
        try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: path))
        print(path)
    }
}
