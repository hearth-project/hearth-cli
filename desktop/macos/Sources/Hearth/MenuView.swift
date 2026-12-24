import SwiftUI
import os

/// Calm, high-density menu bar dropdown: Agent-first machine status, quick machine-name copy,
/// quick add-machine command, and direct entry to the Hearth console.
struct MenuView: View {
    @ObservedObject var store: MachineStore
    @ObservedObject var updates: AppUpdateStore
    var openConsole: (NativePage?, String?) -> Void
    var snapshot = false

    @State var expanded: String? = nil
    @StateObject private var note = MenuNote()
    @StateObject private var loginController = QRLoginController()
    @State private var copyError: String?
    @State private var installCommandNotice: String?
    @State private var copying = false
    @State private var copiedOneTime = false
    @State private var copiedFeedbackToken = 0
    @State private var confirmUpdate = false
    @State private var installError: String?
    @State private var checkingUpdate = false
    @State private var hiddenHover = false
    @State private var menuWindow = MenuWindowAnchor.Reference()
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State var listHeight: CGFloat = 0

    private static let outerPadding: CGFloat = 14
    private static let popoverWidth: CGFloat = 356
    private static let minListHeight: CGFloat = 352

    var body: some View {
        Group {
            if store.loginExpired {
                QRLoginView(
                    controller: snapshot ? QRLoginController.previewQR() : loginController,
                    autoStart: !snapshot,
                    showQuitAction: true,
                    onLoginSuccess: {
                        Task { await store.refresh() }
                    }
                )
                .accessibilityElement(children: .contain)
                .accessibilityLabel("Hearth 登录已过期，请扫码重新登录")
            } else {
                authenticatedBody
            }
        }
        .background((snapshot || reduceTransparency ? Theme.menuBackground : Theme.popoverCanvas).ignoresSafeArea())
        .background(snapshot ? nil : MenuWindowAnchor(reference: menuWindow) { visible in
            if visible {
                if store.loginExpired, loginController.phase == .idle {
                    loginController.startQRLogin()
                }
            } else {
                loginController.suspendIfSafe()
            }
        })
        .onChange(of: store.loginExpired) { expired in
            if !expired {
                loginController.stop()
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: NSWindow.didBecomeKeyNotification)) { _ in
            if store.loginExpired || store.error != nil || store.isOffline { Task { await store.refresh() } }
        }
    }

    private var authenticatedBody: some View {
        VStack(spacing: 0) {
            header
            Rectangle().fill(Theme.popoverHairline).frame(height: 1)
            updateStatus
            content.overlay(alignment: .bottom) { noteView }
            if let copyError {
                InlineBanner(
                    tone: .error,
                    text: copyError,
                    actionTitle: "重试",
                    actionDisabled: copying,
                    action: copyInstallCommand,
                    dismiss: { self.copyError = nil }
                )
                .padding(.horizontal, Self.outerPadding)
                .padding(.bottom, 8)
            } else if let installCommandNotice {
                InlineBanner(
                    tone: .warning,
                    title: "已复制通用接入命令",
                    text: installCommandNotice,
                    dismiss: { self.installCommandNotice = nil }
                )
                .padding(.horizontal, Self.outerPadding)
                .padding(.bottom, 8)
            }
            Rectangle().fill(Theme.popoverHairline).frame(height: 1)
            footer
        }
        .frame(width: Self.popoverWidth)
    }

    @ViewBuilder private var updateStatus: some View {
        if updates.updating {
            InlineBanner(
                tone: .info,
                icon: "arrow.down.circle.fill",
                text: "正在更新 Hearth，完成后会自动重新打开…"
            )
            .padding(.horizontal, Self.outerPadding).padding(.top, 8)
        } else if confirmUpdate && updates.info?.available == true {
            VStack(alignment: .leading, spacing: 6) {
                Text("更新到 \(updates.latestVersion)？").font(.system(size: 12.5, weight: .semibold))
                Text("下载并校验后，Hearth 会自动重新打开。").font(.system(size: 11.5)).foregroundStyle(.secondary)
                HStack(spacing: 8) {
                    Button("稍后") { confirmUpdate = false }
                        .modifier(SecondaryButton())
                        .controlSize(.small)
                    Button("更新") {
                        confirmUpdate = false
                        Task {
                            await updates.install()
                            installError = updates.error
                        }
                    }
                    .modifier(PrimaryButton())
                    .controlSize(.small)
                }
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.popoverCard, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 9, style: .continuous).strokeBorder(Theme.popoverHairline))
            .padding(.horizontal, Self.outerPadding).padding(.top, 8)
        } else if let installError {
            InlineBanner(
                tone: .error,
                text: "更新失败：" + installError,
                dismiss: { self.installError = nil }
            )
            .padding(.horizontal, Self.outerPadding).padding(.top, 8)
        }
    }

    private func showNote(_ message: String) {
        withAnimation(Theme.motion(Theme.spring, reduce: reduceMotion)) {
            note.show(message)
        }
    }

    private func copyInstallCommand() {
        copying = true
        Task {
            defer { copying = false }
            copyError = nil
            installCommandNotice = nil
            do {
                let result = try await store.copyInstallCommand()
                if result.isOneTime {
                    copiedFeedbackToken += 1
                    let token = copiedFeedbackToken
                    withAnimation(Theme.motion(Theme.hover, reduce: reduceMotion)) {
                        copiedOneTime = true
                    }
                    showNote(result.message)
                    Task {
                        try? await Task.sleep(nanoseconds: 2_000_000_000)
                        if copiedFeedbackToken == token {
                            withAnimation(Theme.motion(Theme.hover, reduce: reduceMotion)) {
                                copiedOneTime = false
                            }
                        }
                    }
                } else {
                    copiedFeedbackToken += 1
                    copiedOneTime = false
                    note.clear()
                    installCommandNotice = result.message
                    Toasts.announce(result.message, urgent: true)
                }
            } catch {
                copiedFeedbackToken += 1
                copiedOneTime = false
                copyError = error.localizedDescription
            }
        }
    }

    private func triggerSync() {
        Task {
            let res = await store.syncNow()
            showNote(res.message)
        }
    }

    private var maxListHeight: CGFloat {
        let screen = (menuWindow.tracker?.window?.screen ?? NSScreen.main)?.visibleFrame.height ?? 800
        return max(220, min(560, screen - 200))
    }

    private var syncHelpText: String {
        if store.isOffline {
            if let synced = store.lastSyncedAt {
                return "离线，稍后自动重试 · 上次同步 " + HearthDate.shortTime(synced)
            }
            return "离线，稍后自动重试"
        }
        if let err = store.error { return err }
        if let updated = store.lastSyncedAt {
            return "同步与刷新 · 更新于 " + HearthDate.shortTime(updated)
        }
        return "同步与刷新"
    }

    private var header: some View {
        HStack(spacing: 10) {
            AppTile(size: 30)

            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text("Hearth")
                        .font(.system(size: 13.5, weight: .semibold))
                        .layoutPriority(1)
                    if let email = store.list?.email, !email.isEmpty {
                        Text(email)
                            .font(.system(size: 11))
                            .foregroundStyle(.tertiary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                }
                headerStatusText
                    .font(.system(size: 11.5))
                    .lineLimit(1)
            }

            Spacer(minLength: 6)

            if (store.error != nil || store.isOffline) && store.list != nil {
                Button("重试") { Task { await store.refresh() } }
                    .buttonStyle(QuietMiniPillButtonStyle())
                    .disabled(store.loading)
            }

            HStack(spacing: 3) {
                HeaderIconButton(
                    systemImage: store.isOffline ? "wifi.slash" : (store.error == nil ? "arrow.triangle.2.circlepath" : "exclamationmark.arrow.circlepath"),
                    loading: store.syncing || store.loading,
                    accessibilityLabel: store.isOffline ? "离线，点击重试同步与刷新" : "同步与刷新",
                    helpText: syncHelpText,
                    action: triggerSync
                )
                .disabled(store.syncing || store.loading || store.loginExpired)

                OverflowMenuButton(
                    accessibilityLabel: "更多操作",
                    helpText: "关于 Hearth、更新与退出",
                    badgeDot: updates.info?.available == true ? Theme.accent : nil,
                    size: 28
                ) {
                    Button(updateTitle, action: checkForUpdates)
                        .disabled(updates.updating || checkingUpdate)
                    Button("关于 Hearth \(updates.currentVersion)", action: Actions.showAbout)
                    Button("GitHub 开源", action: Actions.openGitHub)
                    Divider()
                    Button("退出 Hearth") { NSApp.terminate(nil) }
                }
            }
        }
        .padding(.horizontal, Self.outerPadding)
        .padding(.vertical, 13)
        .help(store.list.map { "\($0.email) · \($0.server)" } ?? "")
    }

    private var headerStatusText: Text {
        if store.loginExpired {
            return Text("登录已过期").foregroundColor(Theme.warnText)
        }
        if store.loadState == .deviceRevoked {
            return Text("设备已被撤销").foregroundColor(Theme.badText)
        }
        if store.isOffline {
            if let synced = store.lastSyncedAt, store.list != nil {
                return Text("离线，稍后自动重试 · \(HearthDate.shortTime(synced))")
                    .foregroundColor(Theme.warnText)
            }
            return Text("离线，稍后自动重试").foregroundColor(Theme.warnText)
        }
        guard store.list != nil else {
            return Text(store.error == nil ? "正在读取机器…" : "读取失败")
                .foregroundColor(store.error == nil ? .secondary : Theme.badText)
        }
        if store.error != nil, let updated = store.lastSyncedAt {
            return Text("刷新失败 · 上次 \(HearthDate.shortTime(updated))")
                .foregroundColor(Theme.badText)
        }
        if store.machines.isEmpty {
            return Text("暂无在线机器").foregroundColor(.secondary)
        }
        var out = Text("\(store.onlineCount) 台在线").foregroundColor(.secondary)
        let bad = store.failingCount
        let warn = store.warningCount
        if bad > 0 {
            out = out
                + Text(" · ").foregroundColor(.secondary)
                + Text("\(bad) 异常").foregroundColor(Theme.badText).fontWeight(.medium)
        }
        if warn > 0 {
            out = out
                + Text(" · ").foregroundColor(.secondary)
                + Text("\(warn) 待处理").foregroundColor(Theme.warnText).fontWeight(.medium)
        }
        if bad == 0 && warn == 0 {
            out = out + Text(" · 全部正常").foregroundColor(.secondary)
        }
        return out
    }

    private var groups: [(title: String, machines: [Machine])] {
        let machines = store.machines
        let on = machines.filter(\.online)
        let off = machines.filter { !$0.online }
        return [("在线", on), ("最近离线", off)].filter { !$0.1.isEmpty }
    }

    @ViewBuilder private var content: some View {
        if store.list == nil, store.isOffline || store.loadState == .deviceRevoked || store.error != nil {
            AsyncStateView(
                loading: store.loading,
                error: store.isOffline ? "服务器不可达，离线状态下将自动重试。" : (store.error ?? HearthCLI.Failure.deviceRevoked.localizedDescription),
                errorTitle: store.isOffline ? "离线，稍后自动重试" : (store.loadState == .deviceRevoked ? "设备已被撤销" : "无法读取机器状态"),
                icon: store.isOffline ? "wifi.slash" : (store.loadState == .deviceRevoked ? "exclamationmark.shield.fill" : "exclamationmark.triangle.fill"),
                iconTint: store.loadState == .deviceRevoked ? Theme.bad : Theme.warn,
                compact: true,
                retry: { Task { await store.refresh() } }
            )
        } else if store.list == nil {
            AsyncStateView(loading: true, error: nil, loadingTitle: "正在读取机器…", compact: true)
        } else if store.machines.isEmpty {
            VStack(spacing: 10) {
                Text(store.hiddenCount > 0 ? "最近 12 小时没有在线的机器" : "还没有机器")
                    .font(.system(size: 12))
                    .foregroundStyle(.secondary)
                if store.hiddenCount > 0 { hiddenMachines }
            }
            .frame(maxWidth: .infinity)
            .padding(.horizontal, Self.outerPadding)
            .padding(.vertical, 24)
        } else {
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    ForEach(groups, id: \.title) { g in
                        section(g.title, g.machines)
                    }
                    if store.hiddenCount > 0 {
                        hiddenMachines
                    }
                }
                .padding(.horizontal, Self.outerPadding)
                .padding(.top, 12)
                .padding(.bottom, 14)
                .frame(width: Self.popoverWidth, alignment: .topLeading)
                .frame(minHeight: Self.minListHeight, alignment: .top)
                .clipped()
                .background(GeometryReader { g in
                    Color.clear.preference(key: ListHeight.self, value: g.size.height)
                })
            }
            .onPreferenceChange(ListHeight.self) { listHeight = $0 }
            .scrollIndicators(.never) // .hidden still shows them when a mouse is connected
            .frame(width: Self.popoverWidth, height: snapshot ? nil : min(max(listHeight, Self.minListHeight), maxListHeight))
            .fixedSize(horizontal: false, vertical: snapshot)
        }
    }

    private var hiddenMachines: some View {
        let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
        return Button {
            menuWindow.tracker?.window?.orderOut(nil)
            openConsole(.machines, nil)
        } label: {
            HStack(spacing: 6) {
                Circle()
                    .fill(Theme.idle)
                    .frame(width: 6, height: 6)
                    .accessibilityHidden(true)
                Text("\(store.hiddenCount) 台长期离线")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
                Spacer(minLength: 6)
                HStack(spacing: 2.5) {
                    Text("查看")
                    Image(systemName: "arrow.up.forward")
                        .font(.system(size: 9, weight: .semibold))
                }
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(Theme.accentText)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .background(
                shape.fill(
                    hiddenHover
                        ? Color.primary.opacity(colorScheme == .dark ? 0.085 : 0.055)
                        : Theme.surfaceMuted
                )
            )
            .overlay(shape.strokeBorder(Theme.popoverHairline, lineWidth: 1))
            .contentShape(shape)
        }
        .buttonStyle(.plain)
        .onHover { hiddenHover = $0 }
        .accessibilityLabel("查看 \(store.hiddenCount) 台长期离线的机器")
    }

    private var noteView: some View {
        ZStack {
            if let n = note.text {
                Button {
                    withAnimation(Theme.motion(Theme.spring, reduce: reduceMotion)) { note.clear() }
                } label: {
                    Text(n)
                        .font(.system(size: 11, weight: .medium))
                        .lineLimit(2)
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 10).padding(.vertical, 5)
                        .background {
                            if reduceTransparency || snapshot {
                                RoundedRectangle(cornerRadius: 12, style: .continuous).fill(Theme.menuBackground)
                            } else {
                                RoundedRectangle(cornerRadius: 12, style: .continuous).fill(.regularMaterial)
                            }
                        }
                        .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(Theme.popoverHairline))
                        .shadow(color: .black.opacity(reduceTransparency ? 0.06 : 0.12), radius: 4, y: 1)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("提示：\(n)，点击关闭")
                .padding(.horizontal, 16)
                .padding(.bottom, 8)
                .transition(.opacity.combined(with: .scale(scale: 0.96, anchor: .bottom)))
            }
        }
        .animation(Theme.motion(Theme.spring, reduce: reduceMotion), value: note.text)
    }

    private func section(_ title: String, _ ms: [Machine]) -> some View {
        let cardShape = RoundedRectangle(cornerRadius: 10, style: .continuous)
        return VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 5) {
                Text(title)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(.secondary)
                Text("\(ms.count)")
                    .font(.system(size: 11))
                    .monospacedDigit()
                    .foregroundStyle(.tertiary)
                Spacer()
            }
            .padding(.horizontal, 2)

            VStack(spacing: 0) {
                ForEach(Array(ms.enumerated()), id: \.element.id) { i, m in
                    if i > 0 {
                        Rectangle()
                            .fill(Theme.popoverHairline)
                            .frame(height: 1)
                            .padding(.leading, MachineRow.contentLeadingInset)
                    }
                    MachineRow(
                        m: m,
                        open: expanded == m.id,
                        toggle: {
                            withAnimation(Theme.motion(Theme.spring, reduce: reduceMotion)) {
                                expanded = expanded == m.id ? nil : m.id
                            }
                        },
                        say: showNote,
                        rename: { name in try await store.rename(m, to: name) },
                        updateTags: { tags in try await store.setTags(m, tags: tags) },
                        compact: true,
                        recheck: { await store.refresh() },
                        openInConsole: {
                            menuWindow.tracker?.window?.orderOut(nil)
                            openConsole(.machines, m.id)
                        }
                    )
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.popoverCard)
            .clipShape(cardShape)
            .overlay(cardShape.strokeBorder(Theme.popoverHairline, lineWidth: 1))
            .shadow(
                color: .black.opacity(reduceTransparency || colorScheme == .dark ? 0 : 0.035),
                radius: 2,
                y: 0.5
            )
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var footer: some View {
        HStack(spacing: 8) {
            FooterNeutralPillButton(
                title: copiedOneTime ? "已复制免密命令" : "复制接入命令",
                systemImage: copiedOneTime ? "checkmark" : "plus",
                iconTint: copiedOneTime ? Theme.ok : nil,
                loading: copying,
                helpText: "复制一次性免密接入命令（30 分钟内有效，绑定当前账号）",
                action: copyInstallCommand
            )
            .disabled(copying || store.loginExpired)

            Spacer(minLength: 6)

            FooterAccentCapsuleButton(
                title: "打开控制台",
                systemImage: "macwindow"
            ) {
                menuWindow.tracker?.window?.orderOut(nil)
                openConsole(nil, nil)
            }
        }
        .padding(.horizontal, Self.outerPadding)
        .frame(height: 46)
    }

    private var updateTitle: String {
        if updates.updating { return "正在更新…" }
        if updates.info?.available == true { return "更新到 \(updates.latestVersion)…" }
        return "检查更新"
    }

    private func checkForUpdates() {
        installError = nil
        if updates.info?.available == true {
            confirmUpdate = true
            return
        }
        checkingUpdate = true
        Task {
            await updates.check()
            checkingUpdate = false
            if updates.info?.available == true {
                confirmUpdate = true
                return
            }
            let s: String
            if let err = updates.error {
                s = "检查更新失败：" + err
            } else if (updates.info?.sha256 ?? "").isEmpty {
                s = "服务器没有提供 Mac App"
            } else {
                s = "已是最新版本" + (updates.currentVersion.isEmpty ? "" : " \(updates.currentVersion)")
            }
            showNote(s)
        }
    }
}

// MARK: - Popover Chrome Controls

private struct HeaderIconButton: View {
    let systemImage: String
    var loading = false
    let accessibilityLabel: String
    var helpText: String? = nil
    let action: () -> Void

    @State private var hovering = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 7, style: .continuous)
        Button(action: action) {
            Group {
                if loading {
                    ProgressView()
                        .controlSize(.mini)
                        .scaleEffect(0.85)
                } else {
                    Image(systemName: systemImage)
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(hovering ? .primary : .secondary)
                }
            }
            .frame(width: 28, height: 28)
            .background(
                shape.fill(hovering
                    ? Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.075)
                    : Color.clear)
            )
            .overlay(
                shape.strokeBorder(
                    hovering ? Color.primary.opacity(0.10) : Color.clear,
                    lineWidth: 1
                )
            )
            .contentShape(shape)
            .opacity(isEnabled ? 1 : 0.45)
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
        }
        .buttonStyle(.plain)
        .onHover { hovering = $0 && isEnabled }
        .accessibilityLabel(accessibilityLabel)
        .help(helpText ?? accessibilityLabel)
    }
}

private struct FooterAccentCapsuleButton: View {
    let title: String
    let systemImage: String
    let action: () -> Void

    @State private var hovering = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 14, style: .continuous)
        Button(action: action) {
            HStack(spacing: 5) {
                Image(systemName: systemImage)
                    .font(.system(size: 11, weight: .medium))
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
            }
            .foregroundStyle(Theme.accentText)
            .padding(.horizontal, 12)
            .frame(height: 28)
            .background(
                shape.fill(Theme.accent.opacity(hovering ? 0.20 : 0.13))
            )
            .overlay(
                shape.strokeBorder(Theme.accent.opacity(hovering ? 0.36 : 0.24), lineWidth: 1)
            )
            .clipShape(shape)
            .contentShape(shape)
            .fixedSize()
            .opacity(isEnabled ? 1 : 0.45)
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
        }
        .buttonStyle(.plain)
        .fixedSize()
        .onHover { hovering = $0 && isEnabled }
    }
}

private struct FooterNeutralPillButton: View {
    let title: String
    let systemImage: String
    var iconTint: Color? = nil
    var loading = false
    var helpText: String? = nil
    let action: () -> Void

    @State private var hovering = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 14, style: .continuous)
        Button(action: action) {
            HStack(spacing: 5) {
                if loading {
                    ProgressView()
                        .controlSize(.mini)
                        .scaleEffect(0.8)
                } else {
                    Image(systemName: systemImage)
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(iconTint ?? Color.secondary)
                }
                Text(title)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(.primary.opacity(0.88))
                    .lineLimit(1)
            }
            .padding(.horizontal, 11)
            .frame(height: 28)
            .background(
                shape.fill(hovering ? Theme.controlSurfaceHover : Theme.controlSurface)
            )
            .overlay(
                shape.strokeBorder(Theme.controlBorder, lineWidth: 1)
            )
            .clipShape(shape)
            .contentShape(shape)
            .fixedSize()
            .opacity(isEnabled ? 1 : 0.45)
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
        }
        .buttonStyle(.plain)
        .fixedSize()
        .onHover { hovering = $0 && isEnabled }
        .help(helpText ?? title)
    }
}

private struct QuietMiniPillButtonStyle: ButtonStyle {
    @Environment(\.isEnabled) private var isEnabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 11, weight: .medium))
            .foregroundStyle(.primary)
            .padding(.horizontal, 9)
            .frame(height: 24)
            .background(
                Capsule()
                    .fill(configuration.isPressed ? Theme.controlSurfaceHover : Theme.controlSurface)
            )
            .overlay(
                Capsule()
                    .strokeBorder(Theme.controlBorder, lineWidth: 1)
            )
            .opacity(isEnabled ? 1 : 0.45)
    }
}

/// Ephemeral floating notice inside the menu bar dropdown.
/// Auto-dismisses independently of SwiftUI's `.task(id:)` lifecycle so closing
/// or reopening the MenuBarExtra window (or showing the same text twice) cannot
/// leave a notice stuck on screen.
@MainActor
final class MenuNote: ObservableObject {
    @Published private(set) var text: String?
    private var generation = 0
    private var dismissTask: Task<Void, Never>?

    func show(_ message: String, duration: UInt64 = 3_000_000_000) {
        generation += 1
        let g = generation
        dismissTask?.cancel()
        text = message
        Toasts.announce(message)
        dismissTask = Task { [weak self] in
            do {
                try await Task.sleep(nanoseconds: duration)
            } catch {
                return
            }
            guard let self, self.generation == g else { return }
            self.text = nil
            self.dismissTask = nil
        }
    }

    func clear() {
        generation += 1
        dismissTask?.cancel()
        dismissTask = nil
        text = nil
    }
}

struct MenuWindowAnchor: NSViewRepresentable {
    final class Reference {
        weak var tracker: Tracker?
    }

    let reference: Reference
    var onVisibilityChange: ((Bool) -> Void)? = nil

    final class Tracker: NSView {
        private static let logger = Logger(subsystem: "io.github.hearth-project.menubar", category: "menu")
        var onVisibilityChange: ((Bool) -> Void)?
        private var top: CGFloat?
        private var tokens: [NSObjectProtocol] = []
        private var pending: DispatchWorkItem?
        private var trims = 0
        private var trimmedFor: NSSize = .zero

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            tokens.forEach(NotificationCenter.default.removeObserver)
            tokens = []
            guard let w = window else { return }
            let nc = NotificationCenter.default
            tokens.append(nc.addObserver(forName: NSWindow.didBecomeKeyNotification, object: w, queue: .main) { [weak self] _ in
                self?.top = nil
                self?.trims = 0
                self?.pin(w)
                self?.onVisibilityChange?(true)
                DispatchQueue.main.async { self?.fit() }
                self?.scheduleFit()
            })
            tokens.append(nc.addObserver(forName: NSWindow.didResignKeyNotification, object: w, queue: .main) { [weak self, weak w] _ in
                DispatchQueue.main.async {
                    guard let self, let w else { return }
                    if !w.isVisible {
                        self.onVisibilityChange?(false)
                    }
                }
            })
            tokens.append(nc.addObserver(forName: NSWindow.didChangeOcclusionStateNotification, object: w, queue: .main) { [weak self, weak w] _ in
                guard let self, let w else { return }
                if !w.isVisible {
                    self.onVisibilityChange?(false)
                }
            })
            tokens.append(nc.addObserver(forName: NSWindow.didResizeNotification, object: w, queue: .main) { [weak self] _ in
                self?.pin(w)
                self?.scheduleFit()
            })
            pin(w)
            scheduleFit()
        }

        override func setFrameSize(_ newSize: NSSize) {
            super.setFrameSize(newSize)
            DispatchQueue.main.async { [weak self] in self?.fit() }
            scheduleFit()
        }

        private func pin(_ w: NSWindow) {
            let limit = (w.screen ?? NSScreen.main)?.visibleFrame.maxY ?? w.frame.maxY
            let want = min(top ?? w.frame.maxY, limit)
            top = want
            if abs(w.frame.maxY - want) > 0.5 {
                w.setFrameTopLeftPoint(NSPoint(x: w.frame.minX, y: want))
            }
        }

        private func scheduleFit() {
            pending?.cancel()
            let item = DispatchWorkItem { [weak self] in self?.fit() }
            pending = item
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.25, execute: item)
        }

        private func fit() {
            guard let w = window, w.isVisible, w.attachedSheet == nil, !w.inLiveResize else { return }
            let area = w.contentLayoutRect
            let menu = convert(bounds, to: nil)
            guard menu.width > 1, menu.height > 1 else { return }
            let extraHeight = area.height - menu.height
            let extraWidth = area.width - menu.width
            guard extraHeight > 2 || extraWidth > 2 else { return }
            if abs(menu.height - trimmedFor.height) > 0.5 || abs(menu.width - trimmedFor.width) > 0.5 {
                trimmedFor = menu.size
                trims = 0
            }
            guard trims < 3 else { return }
            trims += 1
            let old = w.frame
            var frame = old
            if extraHeight > 2 {
                frame.size.height -= extraHeight
                frame.origin.y += extraHeight
            }
            if extraWidth > 2 {
                frame.size.width -= extraWidth
            }
            let note = String(format: "menu window %.0fx%.0f pt for %.0fx%.0f pt of menu (extra %.0fx%.0f pt); trimming",
                              Double(old.width), Double(old.height), Double(menu.width), Double(menu.height),
                              Double(max(0, extraWidth)), Double(max(0, extraHeight)))
            Self.logger.notice("\(note, privacy: .public)")
            w.setFrame(frame, display: true)
            w.layoutIfNeeded()
            let afterArea = w.contentLayoutRect
            let afterMenu = convert(bounds, to: nil)
            if afterMenu.minY < afterArea.minY - 1 || afterMenu.maxY > afterArea.maxY + 1
                || afterMenu.minX < afterArea.minX - 1 || afterMenu.maxX > afterArea.maxX + 1 {
                w.setFrame(old, display: true)
                trims = 3
                Self.logger.error("menu window trim would cut the menu off; restored")
            }
        }

        deinit {
            pending?.cancel()
            tokens.forEach(NotificationCenter.default.removeObserver)
        }
    }

    func makeNSView(context: Context) -> Tracker {
        let tracker = Tracker()
        tracker.onVisibilityChange = onVisibilityChange
        reference.tracker = tracker
        return tracker
    }
    func updateNSView(_ nsView: Tracker, context: Context) {
        nsView.onVisibilityChange = onVisibilityChange
    }
}

struct PrimaryButton: ViewModifier {
    @Environment(\.accessibilityReduceTransparency) private var reduce
    func body(content: Content) -> some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *), !reduce, !Snapshot.active {
            content.buttonStyle(.glassProminent).tint(Theme.accent)
        } else {
            content.buttonStyle(.borderedProminent).tint(Theme.accent)
        }
        #else
        content.buttonStyle(.borderedProminent).tint(Theme.accent)
        #endif
    }
}

struct SecondaryButton: ViewModifier {
    @Environment(\.accessibilityReduceTransparency) private var reduce
    func body(content: Content) -> some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *), !reduce, !Snapshot.active {
            content.buttonStyle(.glass)
        } else {
            content.buttonStyle(.bordered)
        }
        #else
        content.buttonStyle(.bordered)
        #endif
    }
}

struct AppTile: View {
    var size: CGFloat
    var alertTone: BannerTone? = nil

    var body: some View {
        RoundedRectangle(cornerRadius: size * 0.27, style: .continuous)
            .fill(LinearGradient(colors: [Color(red: 0.98, green: 0.62, blue: 0.30), Color(red: 0.86, green: 0.33, blue: 0.16)],
                                 startPoint: .top, endPoint: .bottom))
            .frame(width: size, height: size)
            .overlay(Image(systemName: "flame.fill").font(.system(size: size * 0.52, weight: .semibold)).foregroundStyle(.white))
            .shadow(color: .black.opacity(0.12), radius: 1.5, y: 1)
            .overlay(alignment: .bottomTrailing) {
                if let alertTone {
                    Circle()
                        .fill(alertTone.tint)
                        .frame(width: max(10, size * 0.3), height: max(10, size * 0.3))
                        .overlay(
                            Image(systemName: alertTone == .error ? "xmark" : "exclamationmark")
                                .font(.system(size: max(6, size * 0.16), weight: .black))
                                .foregroundStyle(.white)
                        )
                        .overlay(Circle().strokeBorder(Theme.menuBackground, lineWidth: 1.5))
                        .offset(x: 2, y: 2)
                }
            }
    }
}

private struct ListHeight: PreferenceKey {
    static var defaultValue: CGFloat = 0
    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) { value = max(value, nextValue()) }
}
