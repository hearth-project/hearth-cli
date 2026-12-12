import SwiftUI

/// One machine in a group card: a crisp single-line row with icon, online dot,
/// name, subtle badges/tags, hover copy button, and status glyph. Expanding
/// reveals inline alias & tag editing, essential facts, and problems.
struct MachineRow: View {
    var m: Machine
    var open: Bool
    var toggle: () -> Void
    var say: (String) -> Void
    var rename: (String) async throws -> Void
    var updateTags: (([String]) async throws -> Void)? = nil
    /// Compact mode for the menu bar; fuller tags/facts in the console window.
    var compact: Bool = true
    /// Server-side details, shown in the console window only.
    var info: Device? = nil
    /// Remove the machine from the account (console window only).
    var remove: (() -> Void)? = nil

    var recheck: (() async -> Void)? = nil

    @State private var editing = false
    @State private var checking = false
    @State private var hover = false
    @State private var draft = ""
    @State private var saving = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Button(action: toggle) {
                HStack(spacing: 10) {
                    MachineIcon(m: m)

                    VStack(alignment: .leading, spacing: 1.5) {
                        HStack(spacing: 5) {
                            Text(m.title)
                                .font(.system(size: 13, weight: m.failing ? .semibold : .medium))
                                .lineLimit(1)
                                .truncationMode(.middle)
                            if m.isThis { Badge(text: "本机", color: .secondary) }
                            if m.isRelayed && m.online { Badge(text: "中继", color: Theme.teal) }
                            if !compact {
                                ForEach(m.tagList.prefix(3), id: \.self) { t in
                                    Badge(text: "#\(t)", color: Theme.blue)
                                }
                            }
                        }
                        if compact {
                            let tags = m.tagList
                            let facts = Words.facts(m)
                            if !tags.isEmpty || !facts.isEmpty {
                                HStack(spacing: 5) {
                                    if !facts.isEmpty {
                                        Text(facts)
                                            .font(.system(size: 10.5))
                                            .foregroundStyle(.secondary)
                                            .lineLimit(1)
                                    }
                                    ForEach(tags.prefix(2), id: \.self) { t in
                                        Text("#\(t)")
                                            .font(.system(size: 10, weight: .medium))
                                            .foregroundStyle(Theme.blue.opacity(0.85))
                                            .lineLimit(1)
                                            .fixedSize()
                                    }
                                }
                            }
                        } else if let sub = m.subtitleHost {
                            Text(sub)
                                .font(.system(size: 10.5))
                                .foregroundStyle(.tertiary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                    }
                    .layoutPriority(1)

                    Spacer(minLength: 6)

                    if !m.online {
                        Text(Words.ago(m.last_seen))
                            .font(.system(size: 11))
                            .foregroundStyle(.tertiary)
                            .lineLimit(1)
                            .fixedSize()
                    }
                    // Reserve the hover copy slot before the trailing status glyphs
                    // so the chevron stays flush on the right and hovering never shifts text.
                    Color.clear
                        .frame(width: 16, height: 18)
                        .anchorPreference(key: CopySlotKey.self, value: .bounds) { $0 }
                    EnvGlyph(m: m)
                    Image(systemName: "chevron.right")
                        .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                        .rotationEffect(.degrees(open ? 90 : 0))
                }
                .padding(.horizontal, 10)
                .padding(.vertical, compact ? 5 : 8)
                .contentShape(Rectangle())
            }
            .buttonStyle(RowPressStyle())
            .accessibilityHint(detailAction)
            .overlayPreferenceValue(CopySlotKey.self) { anchor in
                GeometryReader { proxy in
                    if let anchor {
                        let rect = proxy[anchor]
                        Button(action: copyName) {
                            Image(systemName: "doc.on.doc")
                                .font(.system(size: 11))
                                .frame(width: 22, height: 22)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.borderless)
                        .foregroundStyle(.secondary)
                        .opacity(hover ? 1 : 0)
                        .allowsHitTesting(hover)
                        .accessibilityHidden(!hover)
                        .help("复制 \(m.host)")
                        .position(x: rect.midX, y: rect.midY)
                    }
                }
                .allowsHitTesting(hover)
            }
            .contextMenu {
                Button("复制机器名", action: copyName)
                if !m.isThis && m.online {
                    Button("复制 SSH 命令", action: copySSH)
                    Button("在终端打开 SSH", action: openSSH)
                }
                Button(detailAction, action: toggle)
                if let remove {
                    Divider()
                    Button("移除这台机器…", role: .destructive, action: remove)
                }
            }
            .help("\(m.host)\n单击查看详情，悬停或右键可复制机器名")

            if open {
                detail.transition(.opacity.combined(with: .scale(scale: 0.98, anchor: .top)))
            }
        }
        .background(Color.primary.opacity(open ? 0.035 : (hover ? 0.028 : 0)))
        .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hover)
        .onHover { hover = $0 }
    }

    private var detailAction: String { compact ? (open ? "收起" : "展开") : "查看详情" }

    private func copyName() {
        Actions.copy(m.host)
        say("已复制 \(m.host)")
    }

    private func copySSH() {
        let cmd = "ssh \(m.host)"
        Actions.copy(cmd)
        say("已复制 \(cmd)")
    }

    private func openSSH() {
        say(Actions.openSSHInTerminal(m.host))
    }

    private var detail: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                let status = m.online ? "在线" : "离线 · " + Words.ago(m.last_seen)
                let connection = m.online && !m.isThis ? Words.ssh(m) : nil
                Text([status, connection].compactMap { $0 }.joined(separator: " · "))
                    .font(.callout.weight(.medium))
                Spacer()
                if let recheck {
                    Button(checking ? "检测中…" : "重新检测") {
                        checking = true
                        Task { await recheck(); checking = false }
                    }
                    .controlSize(.small).disabled(checking)
                }
            }
            let problems = m.problems.filter { !(m.online && m.ssh == "down" && m.ssh_route == nil && $0.code == "ssh_down") }
            if !problems.isEmpty {
                VStack(alignment: .leading, spacing: 5) {
                    ForEach(problems.prefix(5), id: \.self) { p in
                        HStack(alignment: .firstTextBaseline, spacing: 7) {
                            Image(systemName: p.level == "error" ? "xmark.circle.fill" : "exclamationmark.circle.fill")
                                .font(.system(size: 10))
                                .foregroundStyle(!m.online ? Theme.idle : p.level == "error" ? Theme.bad : Theme.warn)
                            Text(Words.problem(p))
                                .font(.system(size: 11.5))
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }
                    if problems.count > 5 {
                        Text("还有 \(problems.count - 5) 项，在控制台查看")
                            .font(.system(size: 10.5))
                            .foregroundStyle(.secondary)
                    }
                }
                .padding(9)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: 7, style: .continuous).fill(Theme.surfaceMuted))
            }

            VStack(spacing: 5) {
                Fact(label: "主机", value: m.name, selectable: true)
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
            }

            DisclosureGroup("编辑名称和标签", isExpanded: $editing) {
                if m.online { nameField }
                if let updateTags {
                    TagEditorRow(tags: m.tagList, onSave: updateTags, say: say)
                } else if !m.tagList.isEmpty {
                    Fact(label: "标签", value: m.tagList.map { "#\($0)" }.joined(separator: "  "))
                }
            }
            .font(.caption)

            if let remove {
                HStack(spacing: 8) {
                    Spacer()
                    Button(role: .destructive, action: remove) { Text("移除…") }
                }
                .controlSize(.small)
            }
        }
        .padding(.leading, 48)
        .padding(.trailing, 12)
        .padding(.top, 2)
        .padding(.bottom, 12)
        .onAppear { draft = m.alias ?? "" }
        .onChange(of: m.alias) { draft = $0 ?? "" }
    }

    private var nameField: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Text("名称").font(.system(size: 11)).foregroundStyle(.secondary).frame(width: 34, alignment: .leading)
            TextField(m.name, text: $draft)
                .textFieldStyle(.roundedBorder)
                .font(.system(size: 11))
                .controlSize(.small)
                .disabled(saving)
                .onSubmit(save)
            if saving {
                ProgressView().controlSize(.small).scaleEffect(0.7)
            } else if changed {
                Button("保存", action: save).controlSize(.small)
            }
        }
    }

    private var changed: Bool { draft.trimmingCharacters(in: .whitespaces) != (m.alias ?? "") }

    private func save() {
        let name = draft.trimmingCharacters(in: .whitespaces)
        guard changed, !saving else { return }
        if !name.isEmpty, name.range(of: #"^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$"#, options: .regularExpression) == nil {
            say("名称只能用字母、数字、. _ -，不超过 63 个字符")
            return
        }
        saving = true
        Task {
            do {
                try await rename(name)
                say(name.isEmpty ? "已恢复为 \(m.name)" : "已改名为 \(name)")
            } catch {
                let s = error.localizedDescription
                say(s.contains("has that name") ? "已有机器叫 \(name)" : s)
            }
            saving = false
        }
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
                if let c = count {
                    Text("\(c)")
                        .font(.system(size: 10, design: .rounded))
                        .monospacedDigit()
                        .foregroundStyle(selected ? Theme.accent.opacity(0.85) : Color.secondary)
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 3.5)
            .background(Capsule().fill(selected ? Theme.accent.opacity(0.14) : Color.primary.opacity(0.055)))
            .overlay(Capsule().strokeBorder(selected ? Theme.accent.opacity(0.32) : Color.clear, lineWidth: 1))
            .foregroundStyle(selected ? Theme.accent : Color.primary.opacity(0.8))
        }
        .buttonStyle(.plain)
        .fixedSize()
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
                        Text("#\(t)").font(.system(size: 10.5, weight: .medium))
                        Button { remove(t) } label: {
                            Image(systemName: "xmark").font(.system(size: 7.5, weight: .bold))
                        }
                        .buttonStyle(.plain)
                        .foregroundStyle(Theme.blue.opacity(0.75))
                        .disabled(busy)
                        .help("移除标签 \(t)")
                    }
                    .padding(.leading, 7).padding(.trailing, 5).padding(.vertical, 2)
                    .background(Capsule().fill(Theme.blue.opacity(0.12)))
                    .foregroundStyle(Theme.blue)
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

/// A rounded tile with a symbol for the machine and an online status dot.
struct MachineIcon: View {
    var m: Machine
    var body: some View {
        let hasGPU = m.gpu?.isEmpty == false && m.gpu != "apple"
        let symbol = m.os == "darwin" ? "laptopcomputer" : (hasGPU ? "cpu" : "server.rack")
        let tint = m.os == "darwin" ? Theme.blue : (hasGPU ? Theme.accent : Theme.slate)
        RoundedRectangle(cornerRadius: 7, style: .continuous)
            .fill(tint.opacity(m.online ? 0.15 : 0.08))
            .frame(width: 26, height: 26)
            .overlay(Image(systemName: symbol).font(.system(size: 12, weight: .medium)).foregroundStyle(m.online ? tint : Color.secondary))
            .overlay(alignment: .bottomTrailing) {
                Circle()
                    .fill(m.online ? Theme.ok : Color(nsColor: .tertiaryLabelColor))
                    .frame(width: 8, height: 8)
                    .overlay(Circle().strokeBorder(Theme.card, lineWidth: 1.5))
                    .offset(x: 2, y: 2)
            }
    }
}

/// The environment state at the end of a row.
struct EnvGlyph: View {
    var m: Machine
    var body: some View {
        Group {
            switch m.env {
            case "ok":
                Image(systemName: "checkmark.circle.fill").foregroundStyle(Theme.ok.opacity(0.85))
            case "error", "warn":
                let c = m.online ? Theme.envColor(m.env) : Theme.idle
                HStack(spacing: 3) {
                    Image(systemName: m.env == "error" ? "xmark.circle.fill" : "exclamationmark.circle.fill")
                    if !m.problems.isEmpty { Text("\(m.problems.count)").monospacedDigit() }
                }
                .foregroundStyle(c)
                .padding(.horizontal, 6).padding(.vertical, 2)
                .background(Capsule().fill(c.opacity(0.12)))
            default:
                Image(systemName: "minus.circle").foregroundStyle(.tertiary)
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
    var body: some View {
        Text(text).font(.system(size: 10, weight: .medium))
            .padding(.horizontal, 5.5).padding(.vertical, 1.5)
            .background(Capsule().fill(color.opacity(0.14)))
            .foregroundStyle(color)
            .fixedSize()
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

private struct CopySlotKey: PreferenceKey {
    static var defaultValue: Anchor<CGRect>? = nil
    static func reduce(value: inout Anchor<CGRect>?, nextValue: () -> Anchor<CGRect>?) {
        value = nextValue() ?? value
    }
}
