import SwiftUI

/// One machine in a group card: calm high-density header, hover-revealed quick copy action,
/// and an Agent-first popover drawer (with full inspector kept for non-compact console contexts).
struct MachineRow: View {
    /// Leading inset matching row horizontal padding (11) + compact MachineIcon (30) + HStack spacing (10).
    static let contentLeadingInset: CGFloat = 51

    var m: Machine
    var open: Bool
    var toggle: () -> Void
    var say: (String) -> Void
    var rename: (String) async throws -> Void
    var updateTags: (([String]) async throws -> Void)? = nil
    /// Compact mode for the menu bar (slim action-first drawer); fuller inspector in non-compact contexts.
    var compact: Bool = true
    /// Server-side details, shown in the console window only.
    var info: Device? = nil
    /// Remove the machine from the account (console window only).
    var remove: (() -> Void)? = nil
    var recheck: (() async -> Void)? = nil
    /// Opens this machine directly in the Console window's Machines page.
    var openInConsole: (() -> Void)? = nil

    @State private var renaming = false
    @State private var checking = false
    @State private var hover = false
    @State private var copiedName = false
    @State private var copiedSSH = false
    @State private var copyNameToken = 0
    @State private var copySSHToken = 0
    @State private var draft = ""
    @State private var saving = false
    @FocusState private var renameFocused: Bool
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            rowHeader
                .contextMenu {
                    Button("复制机器名", action: copyName)
                    if let openInConsole {
                        Button("在控制台查看详情", action: openInConsole)
                    }
                    Button(detailAction, action: toggle)
                    if !m.isThis && m.online {
                        Divider()
                        Button("复制 SSH 命令", action: copySSH)
                    }
                    if let remove {
                        Divider()
                        Button("移除这台机器…", role: .destructive, action: remove)
                    }
                }

            if open {
                if compact {
                    compactDetail
                        .transition(.opacity.combined(with: .scale(scale: 0.98, anchor: .top)))
                } else {
                    fullDetail
                        .transition(.opacity.combined(with: .scale(scale: 0.98, anchor: .top)))
                }
            }
        }
        .background(Color.primary.opacity(open ? 0.04 : (hover ? 0.05 : 0)))
        .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hover)
        .onHover { hover = $0 }
        .onChange(of: open) { isOpen in
            if !isOpen {
                renaming = false
                draft = m.alias ?? ""
            }
        }
    }

    private var showQuickActions: Bool { hover && !Snapshot.active }

    private var compactSubtitle: String {
        var parts: [String] = []
        let facts = Words.facts(m)
        if !facts.isEmpty { parts.append(facts) }
        if m.online, let r = m.resources {
            if let gpus = r.gpus, !gpus.isEmpty {
                let avgUtil = gpus.map(\.util_pct).reduce(0, +) / gpus.count
                let prefix = gpus.count > 1 ? "\(gpus.count)×GPU" : "GPU"
                parts.append("\(prefix) \(avgUtil)%")
            } else {
                if let cores = r.cpu_cores, cores > 0 {
                    parts.append("\(cores)c")
                }
                if let totalMB = r.mem_total_mb, totalMB > 0 {
                    let gb = Int((Double(totalMB) / 1024.0).rounded())
                    if gb > 0 { parts.append("\(gb)G") }
                }
            }
        }
        return parts.joined(separator: " · ")
    }

    private var compactInstalledTools: [String] {
        guard let tools = m.tools, !tools.isEmpty else { return [] }
        var ordered = Self.compactToolOrder.filter { tools[$0]?.installed == true }
        for key in tools.keys.sorted() where tools[key]?.installed == true && !ordered.contains(key) {
            ordered.append(key)
        }
        return ordered
    }

    private var compactFallbackMeta: String? {
        guard m.online, let r = m.resources else { return nil }
        var parts: [String] = []
        if let gpus = r.gpus, !gpus.isEmpty {
            if let cores = r.cpu_cores, cores > 0 { parts.append("\(cores)c") }
            if let totalMB = r.mem_total_mb, totalMB > 0 {
                let gb = Int((Double(totalMB) / 1024.0).rounded())
                if gb >= 1024 {
                    parts.append(String(format: "内存 %.1fT", Double(gb) / 1024.0))
                } else if gb > 0 {
                    parts.append("内存 \(gb)G")
                }
            }
        }
        if let free = r.disk_free_gb, free > 0 {
            if free >= 1024 {
                parts.append(String(format: "磁盘余 %.1fT", free / 1024.0))
            } else {
                parts.append(String(format: "磁盘余 %.0fG", free))
            }
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    private var hasCompactMetaLine: Bool {
        !m.tagList.isEmpty || !compactInstalledTools.isEmpty || compactFallbackMeta != nil
    }

    private var rowHeader: some View {
        Button(action: toggle) {
            HStack(alignment: compact ? .top : .center, spacing: 10) {
                MachineIcon(m: m, showOnlineDot: !compact, size: compact ? 30 : 26)
                    .padding(.top, compact ? 1 : 0)

                VStack(alignment: .leading, spacing: compact ? 3.5 : 1.5) {
                    HStack(spacing: 5) {
                        Text(m.title)
                            .font(.system(size: 12.5, weight: m.failing ? .semibold : .medium))
                            .lineLimit(1)
                            .truncationMode(.middle)
                        if m.isThis {
                            Badge(text: "本机", color: .secondary)
                        }
                        if m.isRelayed && m.online {
                            Badge(text: "中继", color: Theme.tealText, fill: Theme.teal)
                        }
                        if !compact {
                            ForEach(m.tagList.prefix(3), id: \.self) { t in
                                Badge(text: "#\(t)", color: Theme.blueText, fill: Theme.blue, maxWidth: 140)
                            }
                        }
                    }

                    if compact {
                        let sub = compactSubtitle
                        if !sub.isEmpty {
                            Text(sub)
                                .font(.system(size: 10.5))
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                        if hasCompactMetaLine {
                            compactMetaStrip
                                .padding(.top, 1)
                        }
                    } else if let sub = m.subtitleHost {
                        Text(sub)
                            .font(.system(size: 10.5))
                            .foregroundStyle(.tertiary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                }
                .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
                .layoutPriority(1)

                Spacer(minLength: 6)

                if !m.online {
                    Text(Words.ago(m.last_seen))
                        .font(.system(size: 11))
                        .foregroundStyle(.tertiary)
                        .lineLimit(1)
                        .fixedSize()
                        .padding(.top, compact ? 2 : 0)
                }

                HStack(spacing: 6) {
                    EnvGlyph(m: m, quietWhenOK: compact)
                    Image(systemName: "chevron.right")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(.tertiary)
                        .rotationEffect(.degrees(open ? 90 : 0))
                }
                .fixedSize()
                .padding(.top, compact ? 3 : 0)
            }
            .padding(.horizontal, compact ? 11 : 12)
            .padding(.vertical, compact ? 11 : 8)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPressStyle())
        .accessibilityLabel(rowAccessibilityLabel)
        .accessibilityValue(open ? "已展开" : "已收起")
        .accessibilityHint(open ? "收起机器详情" : "展开机器详情")
        .accessibilityAction(named: Text("复制机器名"), copyName)
        .modifier(RemoteCopySSHAccessibilityAction(enabled: !m.isThis && m.online, copySSH: copySSH))
        .help(rowHelpText)
        .overlay(alignment: compact ? .topTrailing : .trailing) {
            hoverQuickActions
                .padding(.trailing, 26)
                .padding(.top, compact ? 9 : 0)
                .opacity(showQuickActions ? 1 : 0)
                .allowsHitTesting(showQuickActions)
                .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: showQuickActions)
        }
    }

    private var rowHelpText: String {
        var lines = [m.host]
        if !m.tagList.isEmpty {
            lines.append("标签：" + m.tagList.map { "#\($0)" }.joined(separator: " "))
        }
        lines.append("单击\(detailAction)，右键查看更多操作")
        return lines.joined(separator: "\n")
    }

    private var compactNeedsDrawerTags: Bool {
        let tags = m.tagList
        guard !tags.isEmpty else { return false }
        return tags.count > 3
            || tags.contains(where: { $0.count > 14 })
            || tags.reduce(0, { $0 + $1.count }) > 24
    }

    private var compactMetaStrip: some View {
        let allTags = m.tagList
        let displayTags = Array(allTags.prefix(3))
        let installed = compactInstalledTools
        let toolsText = installed.isEmpty ? nil : installed.joined(separator: " · ")

        return Group {
            if displayTags.isEmpty {
                if let toolsText {
                    compactMetaTrailingText(toolsText)
                } else if let fallback = compactFallbackMeta {
                    compactMetaTrailingText(fallback)
                }
            } else {
                ViewThatFits(in: .horizontal) {
                    if let toolsText {
                        if displayTags.count >= 3 {
                            compactTagRow(tags: Array(displayTags.prefix(3)), overflowCount: allTags.count - 3, toolsText: toolsText)
                        }
                        if displayTags.count >= 2 {
                            compactTagRow(tags: Array(displayTags.prefix(2)), overflowCount: allTags.count - 2, toolsText: toolsText)
                        }
                        compactTagRow(tags: Array(displayTags.prefix(1)), overflowCount: allTags.count - 1, toolsText: toolsText)
                    }

                    if displayTags.count >= 3 {
                        compactTagRow(tags: Array(displayTags.prefix(3)), overflowCount: allTags.count - 3, toolsText: nil)
                    }
                    if displayTags.count >= 2 {
                        compactTagRow(tags: Array(displayTags.prefix(2)), overflowCount: allTags.count - 2, toolsText: nil)
                    }
                    compactTagRow(tags: Array(displayTags.prefix(1)), overflowCount: allTags.count - 1, toolsText: nil)

                    HStack(spacing: 4.5) {
                        compactTagPill(displayTags[0], truncatable: true)
                        if allTags.count > 1 {
                            compactOverflowPill(allTags.count - 1)
                        }
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .clipped()
    }

    private func compactTagRow(tags: [String], overflowCount: Int, toolsText: String?) -> some View {
        HStack(spacing: 4.5) {
            ForEach(tags, id: \.self) { t in
                compactTagPill(t)
            }
            if overflowCount > 0 {
                compactOverflowPill(overflowCount)
            }
            if let toolsText {
                Text(toolsText)
                    .font(.system(size: 10, weight: .regular))
                    .foregroundStyle(.tertiary)
                    .lineLimit(1)
                    .fixedSize()
                    .padding(.leading, 2)
            }
        }
    }

    private func compactMetaTrailingText(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 10, weight: .regular))
            .foregroundStyle(.tertiary)
            .lineLimit(1)
            .truncationMode(.tail)
    }

    private func compactTagPill(_ tag: String, truncatable: Bool = false) -> some View {
        let pill = Text("#\(tag)")
            .font(.system(size: 9.5, weight: .medium))
            .foregroundStyle(.secondary)
            .lineLimit(1)
            .truncationMode(.tail)
            .padding(.horizontal, 5)
            .padding(.vertical, 1.5)
            .background(Capsule().fill(Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.055)))
        return Group {
            if truncatable {
                pill.fixedSize(horizontal: false, vertical: true)
            } else {
                pill.fixedSize()
            }
        }
    }

    private func compactOverflowPill(_ count: Int) -> some View {
        Text("+\(count)")
            .font(.system(size: 9.5, weight: .medium))
            .monospacedDigit()
            .foregroundStyle(.tertiary)
            .padding(.horizontal, 5)
            .padding(.vertical, 1.5)
            .background(Capsule().fill(Color.primary.opacity(colorScheme == .dark ? 0.065 : 0.045)))
            .fixedSize()
    }

    private var hoverQuickActions: some View {
        RowQuickIconButton(
            systemImage: copiedName ? "checkmark" : "doc.on.doc",
            accessibilityLabel: "复制机器名 \(m.host)",
            helpText: "复制机器名 \(m.host)",
            tint: copiedName ? Theme.okText : nil,
            action: copyName
        )
        .padding(2)
        .background(
            Circle()
                .fill(Theme.controlSurface)
                .shadow(color: .black.opacity(colorScheme == .dark ? 0.30 : 0.08), radius: 3, y: 1)
        )
        .overlay(Circle().strokeBorder(Theme.controlBorder, lineWidth: 1))
    }

    private var rowAccessibilityLabel: String {
        var parts = [m.title]
        if m.isThis { parts.append("本机") }
        parts.append(m.online ? "在线" : "离线 \(Words.ago(m.last_seen))")
        if m.isRelayed { parts.append("经由中继") }
        parts.append(Words.env(m))
        return parts.joined(separator: "，")
    }

    private var detailAction: String { compact ? (open ? "收起" : "展开") : "查看详情" }

    private func copyName() {
        Actions.copy(m.host)
        say("已复制机器名 \(m.host)")
        copyNameToken += 1
        let token = copyNameToken
        copiedName = true
        Task {
            try? await Task.sleep(nanoseconds: 1_500_000_000)
            if copyNameToken == token {
                copiedName = false
            }
        }
    }

    private func copySSH() {
        let cmd = "ssh \(m.host)"
        Actions.copy(cmd)
        say("已复制 \(cmd)")
        copySSHToken += 1
        let token = copySSHToken
        copiedSSH = true
        Task {
            try? await Task.sleep(nanoseconds: 1_500_000_000)
            if copySSHToken == token {
                copiedSSH = false
            }
        }
    }

    private var sortedProblems: [Problem] {
        let filtered = m.problems.filter {
            !(m.online && m.ssh == "down" && m.ssh_route == nil && $0.code == "ssh_down")
        }
        let errors = filtered.filter { $0.level == "error" }
        let others = filtered.filter { $0.level != "error" }
        return errors + others
    }

    private static let compactToolOrder = ["ducc", "agy", "codex", "ducx"]

    private var compactTelemetryText: String {
        var parts: [String] = []
        if !m.online {
            parts.append("离线 · \(Words.ago(m.last_seen))")
        } else if m.isThis {
            parts.append("本机在线")
        } else if let route = conciseRoute(m) {
            parts.append(route)
        }
        if m.online, let res = Words.resources(m.resources) {
            parts.append(res)
        } else {
            let f = Words.facts(m)
            if !f.isEmpty { parts.append(f) }
        }
        return parts.joined(separator: " · ")
    }

    private var compactToolsText: String? {
        guard let tools = m.tools, !tools.isEmpty else { return nil }
        var orderedKeys = Self.compactToolOrder.filter { tools[$0] != nil }
        for key in tools.keys.sorted() where !orderedKeys.contains(key) {
            orderedKeys.append(key)
        }
        var installed: [String] = []
        var missing: [String] = []
        for name in orderedKeys {
            guard let probe = tools[name] else { continue }
            if probe.installed {
                if let v = probe.version, !v.isEmpty {
                    installed.append("\(name) \(v)")
                } else {
                    installed.append(name)
                }
            } else {
                missing.append(name)
            }
        }
        var parts: [String] = []
        if !installed.isEmpty {
            parts.append("工具：" + installed.joined(separator: " · "))
        }
        if !missing.isEmpty {
            parts.append("未装 " + missing.joined(separator: "、"))
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    private func conciseRoute(_ machine: Machine) -> String? {
        switch machine.ssh_route {
        case "direct": return "直连"
        case "relay": return "中继"
        case "unreachable": return "本机无法连接"
        default: return Words.ssh(machine)
        }
    }

    // MARK: - Agent-First Popover Drawer

    private var compactDetail: some View {
        let problems = sortedProblems
        let toolsSummary = compactToolsText
        let canCopySSH = !m.isThis && m.online
        return VStack(alignment: .leading, spacing: 8) {
            // 1) Agent-first top action strip
            HStack(spacing: 6) {
                DrawerActionPill(
                    title: copiedName ? "已复制" : "复制机器名",
                    systemImage: copiedName ? "checkmark" : "doc.on.doc",
                    tint: copiedName ? Theme.okText : nil,
                    action: copyName
                )
                .help("复制机器名 \(m.host)，方便直接发给 Agent 指定执行目标")

                if let openInConsole {
                    DrawerActionPill(
                        title: "控制台详情",
                        trailingSystemImage: "arrow.up.forward",
                        subtle: true,
                        action: openInConsole
                    )
                    .help("在控制台查看完整详情、重命名与标签管理")
                }

                Spacer(minLength: 4)

                if let recheck {
                    recheckButton(recheck)
                }
            }

            // 2) Top-2 highest-severity problems + overflow link
            if !problems.isEmpty {
                VStack(alignment: .leading, spacing: 5) {
                    ForEach(Array(problems.prefix(2)), id: \.self) { p in
                        HStack(alignment: .firstTextBaseline, spacing: 6) {
                            Image(systemName: p.level == "error" ? "xmark.circle.fill" : "exclamationmark.circle.fill")
                                .font(.system(size: 10))
                                .foregroundStyle(!m.online ? Theme.idle : (p.level == "error" ? Theme.badText : Theme.warnText))
                            Text(Words.problem(p))
                                .font(.system(size: 11.5))
                                .foregroundStyle(.primary.opacity(0.92))
                                .lineLimit(2)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }

                    if problems.count > 2 {
                        HStack(spacing: 6) {
                            if let openInConsole {
                                Button(action: openInConsole) {
                                    Text("还有 \(problems.count - 2) 项 · 查看全部")
                                        .font(.system(size: 10.5, weight: .medium))
                                        .foregroundStyle(Theme.accentText)
                                }
                                .buttonStyle(.plain)
                            } else {
                                Text("还有 \(problems.count - 2) 项")
                                    .font(.system(size: 10.5))
                                    .foregroundStyle(.secondary)
                            }
                            Spacer(minLength: 4)
                        }
                        .padding(.top, 2)
                    }
                }
                .padding(.horizontal, 9)
                .padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .fill(Theme.surfaceMuted)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .strokeBorder(Theme.popoverHairline, lineWidth: 1)
                )
            }

            // 3) Full wrapping tag list when tags are long or numerous
            if compactNeedsDrawerTags {
                Flow(spacing: 4) {
                    ForEach(m.tagList, id: \.self) { t in
                        compactTagPill(t, truncatable: true)
                            .help("#\(t)")
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }

            // 4) Agent-oriented telemetry (route · resources + tools) + low-priority SSH copy link
            VStack(alignment: .leading, spacing: 4) {
                Text(compactTelemetryText)
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
                    .fixedSize(horizontal: false, vertical: true)

                if let toolsSummary {
                    Text(toolsSummary)
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary.opacity(0.88))
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                }

                if canCopySSH {
                    HStack {
                        Spacer(minLength: 0)
                        QuietDrawerLink(
                            title: copiedSSH ? "已复制 SSH" : "复制 SSH 命令",
                            helpText: "复制 ssh \(m.host)",
                            accessibilityLabel: "复制 SSH 命令 \(m.host)",
                            action: copySSH
                        )
                    }
                    .padding(.top, 2)
                }
            }
        }
        .padding(.leading, Self.contentLeadingInset)
        .padding(.trailing, 11)
        .padding(.top, 2)
        .padding(.bottom, 12)
    }

    private func recheckButton(_ action: @escaping () async -> Void) -> some View {
        Button {
            checking = true
            Task { await action(); checking = false }
        } label: {
            HStack(spacing: 3) {
                if checking {
                    ProgressView()
                        .controlSize(.mini)
                        .scaleEffect(0.7)
                } else {
                    Image(systemName: "arrow.clockwise")
                        .font(.system(size: 9, weight: .semibold))
                }
                Text(checking ? "检测中…" : "重测")
                    .font(.system(size: 10.5, weight: .medium))
            }
            .foregroundStyle(.secondary)
            .padding(.horizontal, 7)
            .padding(.vertical, 2.5)
            .background(Capsule().fill(Color.primary.opacity(0.055)))
        }
        .buttonStyle(.plain)
        .disabled(checking)
    }

    // MARK: - Full Detail (non-compact contexts)

    private var fullDetail: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                let status = m.online ? "在线" : "离线 · " + Words.ago(m.last_seen)
                let connection = m.online && !m.isThis ? Words.ssh(m) : nil
                Text([status, connection].compactMap { $0 }.joined(separator: " · "))
                    .font(.callout.weight(.medium))
                Spacer()
                if let openInConsole {
                    Button("控制台详情", action: openInConsole)
                        .buttonStyle(.plain)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(Theme.accentText)
                }
                if let recheck {
                    Button(checking ? "检测中…" : "重新检测") {
                        checking = true
                        Task { await recheck(); checking = false }
                    }
                    .controlSize(.small)
                    .disabled(checking)
                }
            }

            let problems = sortedProblems
            if !problems.isEmpty {
                VStack(alignment: .leading, spacing: 5) {
                    ForEach(problems, id: \.self) { p in
                        HStack(alignment: .firstTextBaseline, spacing: 7) {
                            Image(systemName: p.level == "error" ? "xmark.circle.fill" : "exclamationmark.circle.fill")
                                .font(.system(size: 10))
                                .foregroundStyle(!m.online ? Theme.idle : p.level == "error" ? Theme.badText : Theme.warnText)
                            Text(Words.problem(p))
                                .font(.system(size: 11.5))
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }
                }
                .padding(9)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: 7, style: .continuous).fill(Theme.surfaceMuted))
            }

            VStack(spacing: 6) {
                Fact(label: "主机", value: m.name, selectable: true)
                aliasRow
                let f = Words.facts(m)
                if !f.isEmpty { Fact(label: "系统", value: f) }
                if m.online, let res = Words.resources(m.resources) {
                    Fact(label: "资源", value: res)
                }
                if let tools = m.tools, !tools.isEmpty {
                    ToolsFactRow(tools: tools, say: say)
                }
                if let v = m.version, !v.isEmpty {
                    Fact(label: "版本", value: "Hearth \(v)")
                }
                if let d = info {
                    if let ip = d.ip, !ip.isEmpty { Fact(label: "IP", value: ip, selectable: true) }
                    if let c = d.created_at, c > 0 {
                        Fact(label: "加入于", value: Date(timeIntervalSince1970: TimeInterval(c)).formatted(date: .abbreviated, time: .omitted))
                    }
                }
                if let updateTags {
                    TagEditorRow(tags: m.tagList, onSave: updateTags, say: say)
                } else if !m.tagList.isEmpty {
                    Fact(label: "标签", value: m.tagList.map { "#\($0)" }.joined(separator: "  "))
                }
            }

            if let remove {
                HStack(spacing: 8) {
                    Spacer()
                    Button(role: .destructive, action: remove) { Text("移除…") }
                }
                .controlSize(.small)
            }
        }
        .padding(.leading, Self.contentLeadingInset)
        .padding(.trailing, 12)
        .padding(.top, 2)
        .padding(.bottom, 12)
        .onAppear { draft = m.alias ?? "" }
        .onChange(of: m.alias) { draft = $0 ?? "" }
    }

    @ViewBuilder
    private var aliasRow: some View {
        if renaming && m.online {
            HStack(alignment: .center, spacing: 6) {
                Text("名称")
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                    .frame(width: 34, alignment: .leading)
                TextField(m.name, text: $draft)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(size: 11))
                    .controlSize(.small)
                    .focused($renameFocused)
                    .disabled(saving)
                    .onSubmit(save)
                if saving {
                    ProgressView().controlSize(.small).scaleEffect(0.7)
                } else {
                    Button("保存", action: save)
                        .modifier(PrimaryButton())
                        .controlSize(.mini)
                        .disabled(!changed)
                    Button("取消") {
                        renaming = false
                        draft = m.alias ?? ""
                    }
                    .buttonStyle(.plain)
                    .font(.system(size: 10.5))
                    .foregroundStyle(.secondary)
                }
            }
        } else {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Text("名称")
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                    .frame(width: 34, alignment: .leading)
                Text((m.alias?.isEmpty == false) ? m.alias! : "默认（同主机名）")
                    .font(.system(size: 11))
                    .foregroundStyle((m.alias?.isEmpty == false) ? Color.primary : Color.secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                if m.online {
                    Button {
                        draft = m.alias ?? ""
                        renaming = true
                        DispatchQueue.main.async { renameFocused = true }
                    } label: {
                        HStack(spacing: 2.5) {
                            Image(systemName: "pencil").font(.system(size: 8.5, weight: .semibold))
                            Text("改名").font(.system(size: 10.5))
                        }
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule().fill(Color.primary.opacity(0.06)))
                        .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("修改机器名称")
                }
                Spacer(minLength: 0)
            }
        }
    }

    private var changed: Bool { draft.trimmingCharacters(in: .whitespaces) != (m.alias ?? "") }

    static func validateAlias(_ name: String) -> String? {
        guard !name.isEmpty else { return nil }
        if name.range(of: #"^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$"#, options: .regularExpression) == nil {
            return "名称只能用字母、数字、. _ -，不超过 63 个字符"
        }
        return nil
    }

    private func save() {
        let name = draft.trimmingCharacters(in: .whitespaces)
        guard changed, !saving else { return }
        if let validationError = Self.validateAlias(name) {
            say(validationError)
            return
        }
        saving = true
        Task {
            do {
                try await rename(name)
                renaming = false
                say(name.isEmpty ? "已恢复为 \(m.name)" : "已改名为 \(name)")
            } catch {
                let s = error.localizedDescription
                say(s.contains("has that name") ? "已有机器叫 \(name)" : s)
            }
            saving = false
        }
    }
}

private struct RemoteCopySSHAccessibilityAction: ViewModifier {
    var enabled: Bool
    var copySSH: () -> Void

    func body(content: Content) -> some View {
        if enabled {
            content
                .accessibilityAction(named: Text("复制 SSH 命令"), copySSH)
        } else {
            content
        }
    }
}

private struct RowQuickIconButton: View {
    let systemImage: String
    let accessibilityLabel: String
    let helpText: String
    var tint: Color? = nil
    let action: () -> Void

    @State private var hovering = false

    var body: some View {
        Button(action: action) {
            Image(systemName: systemImage)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(tint ?? (hovering ? .primary : .secondary))
                .frame(width: 22, height: 22)
                .background(
                    Circle().fill(hovering ? Color.primary.opacity(0.09) : Color.clear)
                )
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .onHover { hovering = $0 }
        .accessibilityLabel(accessibilityLabel)
        .help(helpText)
    }
}

private struct DrawerActionPill: View {
    let title: String
    var systemImage: String? = nil
    var trailingSystemImage: String? = nil
    var subtle: Bool = false
    var tint: Color? = nil
    let action: () -> Void

    @State private var hovering = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Button(action: action) {
            HStack(spacing: 4) {
                if let systemImage {
                    Image(systemName: systemImage)
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(tint ?? (subtle ? .secondary : .primary.opacity(0.82)))
                }
                Text(title)
                    .font(.system(size: 11, weight: .medium))
                if let trailingSystemImage {
                    Image(systemName: trailingSystemImage)
                        .font(.system(size: 8.5, weight: .semibold))
                }
            }
            .foregroundStyle(tint ?? (subtle ? .secondary : .primary.opacity(0.90)))
            .padding(.horizontal, 9)
            .frame(height: 24)
            .background(
                Capsule().fill(
                    subtle
                        ? (hovering ? Color.primary.opacity(0.08) : Color.primary.opacity(0.045))
                        : (hovering ? Theme.controlSurfaceHover : Theme.controlSurface)
                )
            )
            .overlay(
                Capsule().strokeBorder(
                    subtle ? Color.primary.opacity(hovering ? 0.14 : 0.08) : Theme.controlBorder,
                    lineWidth: 1
                )
            )
            .clipShape(Capsule())
            .contentShape(Capsule())
            .fixedSize()
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
        }
        .buttonStyle(.plain)
        .fixedSize()
        .onHover { hovering = $0 }
    }
}

private struct QuietDrawerLink: View {
    let title: String
    let helpText: String
    let accessibilityLabel: String
    let action: () -> Void

    @State private var hovering = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 10.5, weight: .regular))
                .foregroundStyle(hovering ? .secondary : .tertiary)
                .underline(hovering)
                .fixedSize()
                .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
        }
        .buttonStyle(.plain)
        .fixedSize()
        .onHover { hovering = $0 }
        .accessibilityLabel(accessibilityLabel)
        .help(helpText)
    }
}

/// Interactive pill for filtering by tag.
struct FilterChip: View {
    var title: String
    var selected: Bool
    var count: Int? = nil
    var action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 4) {
                Text(title)
                    .font(.system(size: 11, weight: selected ? .semibold : .medium))
                    .lineLimit(1)
                    .truncationMode(.tail)
                if let c = count {
                    Text("\(c)")
                        .font(.system(size: 10, design: .rounded))
                        .monospacedDigit()
                        .foregroundStyle(selected ? Theme.accentText.opacity(0.88) : Color.secondary)
                        .fixedSize()
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 3.5)
            .background(Capsule().fill(selected ? Theme.accent.opacity(0.14) : Color.primary.opacity(0.055)))
            .overlay(Capsule().strokeBorder(selected ? Theme.accent.opacity(0.36) : Color.clear, lineWidth: 1))
            .foregroundStyle(selected ? Theme.accentText : Color.primary.opacity(0.8))
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: false, vertical: true)
        .help(title)
        .accessibilityAddTraits(selected ? .isSelected : [])
    }
}

/// Lightweight inline tag editor (`hearth machine tag`).
struct TagEditorRow: View {
    var tags: [String]
    var onSave: ([String]) async throws -> Void
    var say: (String) -> Void
    @State private var adding = false
    @State private var draft = ""
    @State private var busy = false

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Text("标签")
                .font(.system(size: 11))
                .foregroundStyle(.secondary)
                .frame(width: 34, alignment: .leading)
                .padding(.top, 2)
            Flow(spacing: 5) {
                ForEach(tags, id: \.self) { t in
                    HStack(spacing: 3) {
                        Text("#\(t)")
                            .font(.system(size: 10.5, weight: .medium))
                            .lineLimit(1)
                            .truncationMode(.tail)
                        Button { remove(t) } label: {
                            Image(systemName: "xmark").font(.system(size: 7.5, weight: .bold))
                        }
                        .buttonStyle(.plain)
                        .foregroundStyle(Theme.blueText.opacity(0.75))
                        .disabled(busy)
                        .accessibilityLabel("移除标签 \(t)")
                        .help("移除标签 \(t)")
                    }
                    .padding(.leading, 7).padding(.trailing, 5).padding(.vertical, 2)
                    .background(Capsule().fill(Theme.blue.opacity(0.12)))
                    .foregroundStyle(Theme.blueText)
                    .help("#\(t)")
                }
                if adding {
                    HStack(spacing: 4) {
                        TextField("gpu, dev", text: $draft)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(size: 10.5))
                            .controlSize(.small)
                            .frame(width: 100)
                            .disabled(busy)
                            .onSubmit(commitAdd)
                        Button("添加", action: commitAdd)
                            .modifier(PrimaryButton())
                            .controlSize(.mini)
                            .disabled(busy || draft.trimmingCharacters(in: .whitespaces).isEmpty)
                        Button("取消") { adding = false; draft = "" }
                            .buttonStyle(.plain)
                            .font(.system(size: 10))
                            .foregroundStyle(.secondary)
                    }
                } else {
                    Button { adding = true } label: {
                        HStack(spacing: 2) {
                            Image(systemName: "plus").font(.system(size: 8.5, weight: .bold))
                            Text("标签").font(.system(size: 10.5))
                        }
                        .padding(.horizontal, 6).padding(.vertical, 2)
                        .background(Capsule().fill(Color.primary.opacity(0.06)))
                        .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .disabled(busy)
                    .accessibilityLabel("添加标签")
                }
            }
            Spacer(minLength: 0)
            if busy { ProgressView().controlSize(.small).scaleEffect(0.65) }
        }
    }

    private func commitAdd() {
        guard !busy else { return }
        let added: [String]
        do {
            added = try MachineTag.parse(draft)
        } catch {
            say(error.localizedDescription)
            return
        }
        guard !added.isEmpty else { return }
        save(Array(Set(tags + added)).sorted(), message: "已更新标签", clearDraftOnSuccess: true)
    }

    private func remove(_ tag: String) {
        guard !busy else { return }
        save(tags.filter { $0 != tag }, message: "已移除标签 #\(tag)", clearDraftOnSuccess: false)
    }

    private func save(_ next: [String], message: String, clearDraftOnSuccess: Bool) {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await onSave(next)
                if clearDraftOnSuccess {
                    draft = ""
                    adding = false
                }
                say(message)
            } catch {
                say(error.localizedDescription)
            }
        }
    }
}

/// A rounded tile with a symbol for the machine and an optional online status dot.
struct MachineIcon: View {
    var m: Machine
    var showOnlineDot: Bool = true
    var size: CGFloat = 26

    var body: some View {
        let hasGPU = m.gpu?.isEmpty == false && m.gpu != "apple"
        let symbol = m.os == "darwin" ? "laptopcomputer" : (hasGPU ? "cpu" : "server.rack")
        let tint = m.os == "darwin" ? Theme.blue : (hasGPU ? Theme.accent : Theme.slate)
        let fg = m.os == "darwin" ? Theme.blueText : (hasGPU ? Theme.accentText : Theme.slate)
        RoundedRectangle(cornerRadius: size >= 30 ? 8 : 7, style: .continuous)
            .fill(tint.opacity(m.online ? 0.14 : 0.08))
            .frame(width: size, height: size)
            .overlay(
                Image(systemName: symbol)
                    .font(.system(size: size >= 30 ? 13 : 12, weight: .medium))
                    .foregroundStyle(m.online ? fg : Color.secondary)
            )
            .overlay(alignment: .bottomTrailing) {
                if showOnlineDot {
                    Circle()
                        .fill(m.online ? Theme.ok : Color(nsColor: .tertiaryLabelColor))
                        .frame(width: 8, height: 8)
                        .overlay(Circle().strokeBorder(Theme.popoverCard, lineWidth: 1.5))
                        .offset(x: 2, y: 2)
                }
            }
    }
}

/// The environment state at the end of a row.
struct EnvGlyph: View {
    var m: Machine
    var quietWhenOK: Bool = false

    var body: some View {
        Group {
            switch m.env {
            case "ok":
                if !quietWhenOK {
                    Image(systemName: "checkmark.circle.fill")
                        .foregroundStyle(Theme.okText.opacity(0.9))
                }
            case "error", "warn":
                let fg = m.online ? Theme.envTextColor(m.env) : Theme.idle
                let bg = m.online ? Theme.envColor(m.env) : Theme.idle
                HStack(spacing: 3) {
                    Image(systemName: m.env == "error" ? "xmark.circle.fill" : "exclamationmark.circle.fill")
                    if !m.problems.isEmpty { Text("\(m.problems.count)").monospacedDigit() }
                }
                .foregroundStyle(fg)
                .padding(.horizontal, 6).padding(.vertical, 2)
                .background(Capsule().fill(bg.opacity(0.13)))
            default:
                if !quietWhenOK {
                    Image(systemName: "minus.circle").foregroundStyle(.tertiary)
                }
            }
        }
        .font(.system(size: 11, weight: .semibold))
        .fixedSize()
        .help(Words.env(m))
    }
}

struct Badge: View {
    var text: String
    var color: Color
    var fill: Color? = nil
    var maxWidth: CGFloat? = nil

    var body: some View {
        let pill = Text(text)
            .font(.system(size: 10, weight: .medium))
            .lineLimit(1)
            .truncationMode(.tail)
            .padding(.horizontal, 5.5).padding(.vertical, 1.5)
            .background(Capsule().fill((fill ?? color).opacity(0.14)))
            .foregroundStyle(color)
        if let maxWidth {
            pill
                .frame(maxWidth: maxWidth)
                .fixedSize(horizontal: false, vertical: true)
        } else {
            pill.fixedSize()
        }
    }
}

/// Informational CLI probe row (`ducc`, `ducx`, `agy`) with one-click copy
/// of official install commands for `ducc`, `ducx`, and `agy`.
struct ToolsFactRow: View {
    var tools: [String: ToolProbe]
    var say: (String) -> Void

    private static let order = ["ducc", "ducx", "agy"]

    private var entries: [(name: String, info: ToolProbe)] {
        Self.order.compactMap { name in
            guard let info = tools[name] else { return nil }
            return (name, info)
        }
    }

    var body: some View {
        if !entries.isEmpty {
            HStack(alignment: .top, spacing: 10) {
                Text("工具")
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                    .frame(width: 34, alignment: .leading)
                    .padding(.top, 2)
                Flow(spacing: 5) {
                    ForEach(entries, id: \.name) { item in
                        toolPill(name: item.name, info: item.info)
                    }
                }
                Spacer(minLength: 0)
            }
        }
    }

    @ViewBuilder
    private func toolPill(name: String, info: ToolProbe) -> some View {
        let label: String = {
            if !info.installed { return "\(name) 未安装" }
            if let v = info.version, !v.isEmpty { return "\(name) \(v)" }
            return "\(name) 已安装"
        }()
        if let cmd = Actions.toolInstallCommands[name] {
            Button {
                Actions.copy(cmd)
                say("已复制 \(name) 安装命令")
            } label: {
                HStack(spacing: 4) {
                    Text(label)
                        .font(.system(size: 10.5, weight: info.installed ? .medium : .regular))
                    Image(systemName: "doc.on.doc")
                        .font(.system(size: 9))
                        .foregroundStyle(.secondary)
                }
                .padding(.horizontal, 7).padding(.vertical, 2)
                .background(Capsule().fill(Color.primary.opacity(info.installed ? 0.07 : 0.045)))
                .foregroundStyle(info.installed ? Color.primary : Color.secondary)
            }
            .buttonStyle(.plain)
            .fixedSize()
            .accessibilityLabel("复制 \(name) 安装命令，当前状态：\(label)")
            .help("点击复制 \(name) 安装命令\n\(cmd)")
        } else {
            Text(label)
                .font(.system(size: 10.5, weight: info.installed ? .medium : .regular))
                .padding(.horizontal, 7).padding(.vertical, 2)
                .background(Capsule().fill(Color.primary.opacity(info.installed ? 0.07 : 0.045)))
                .foregroundStyle(info.installed ? Color.primary : Color.secondary)
                .fixedSize()
        }
    }
}

/// A label on the left, the value on the right (detail of an open row).
struct Fact: View {
    var label: String
    var value: String
    var selectable = false
    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Text(label).font(.system(size: 11)).foregroundStyle(.secondary).frame(width: 34, alignment: .leading)
            if selectable {
                Text(value).font(.system(size: 11)).textSelection(.enabled).lineLimit(1).truncationMode(.middle)
            } else {
                Text(value).font(.system(size: 11)).lineLimit(1).truncationMode(.middle)
            }
            Spacer(minLength: 0)
        }
    }
}
