import SwiftUI

/// A calm, mostly neutral palette: the warm accent (Hearth's flame) for the
/// main action, soft status colours that read well on light and dark menus.
enum Theme {
    static let accent = Color(red: 0.91, green: 0.45, blue: 0.22)
    /// High-contrast Ember text for links, chips and inline action labels on light and dark cards.
    static let accentText = adaptive(
        light: NSColor(red: 0.74, green: 0.30, blue: 0.10, alpha: 1),
        dark:  NSColor(red: 0.96, green: 0.56, blue: 0.34, alpha: 1)
    )
    static let ok = Color(red: 0.20, green: 0.68, blue: 0.42)
    static let warn = Color(red: 0.88, green: 0.60, blue: 0.13)
    static let bad = Color(red: 0.86, green: 0.30, blue: 0.27)
    static let idle = Color.secondary.opacity(0.55)
    static let blue = Color(red: 0.25, green: 0.52, blue: 0.92)
    static let purple = Color(red: 0.55, green: 0.40, blue: 0.85)
    static let teal = Color(red: 0.16, green: 0.64, blue: 0.66)
    static let slate = Color(red: 0.42, green: 0.47, blue: 0.56)

    // Appearance-aware semantic foregrounds calibrated for >= 4.5:1 WCAG contrast in both Aqua and DarkAqua.
    static let okText = adaptive(
        light: NSColor(red: 0.11, green: 0.49, blue: 0.29, alpha: 1),
        dark:  NSColor(red: 0.34, green: 0.82, blue: 0.56, alpha: 1)
    )
    static let warnText = adaptive(
        light: NSColor(red: 0.65, green: 0.39, blue: 0.02, alpha: 1),
        dark:  NSColor(red: 0.96, green: 0.72, blue: 0.28, alpha: 1)
    )
    static let badText = adaptive(
        light: NSColor(red: 0.74, green: 0.19, blue: 0.18, alpha: 1),
        dark:  NSColor(red: 0.98, green: 0.45, blue: 0.42, alpha: 1)
    )
    static let blueText = adaptive(
        light: NSColor(red: 0.14, green: 0.39, blue: 0.78, alpha: 1),
        dark:  NSColor(red: 0.46, green: 0.70, blue: 1.00, alpha: 1)
    )
    static let tealText = adaptive(
        light: NSColor(red: 0.07, green: 0.46, blue: 0.48, alpha: 1),
        dark:  NSColor(red: 0.32, green: 0.80, blue: 0.82, alpha: 1)
    )

    /// Opaque canvas fallback for snapshots and Reduce Transparency mode so
    /// grouped cards keep clear elevation in light mode.
    static let menuBackground = adaptive(
        light: NSColor(white: 0.945, alpha: 1),
        dark:  NSColor.windowBackgroundColor
    )
    /// High-opacity adaptive canvas for the live MenuBarExtra popover.
    /// Prevents dark windows behind a Light-Mode popover from turning the raw
    /// system backdrop muddy gray (and bright windows behind Dark Mode from
    /// washing out dark cards) while preserving subtle depth inside the native
    /// rounded popover window mask.
    static let popoverCanvas = adaptive(
        light: NSColor(white: 0.952, alpha: 0.96),
        dark:  NSColor(red: 0.14, green: 0.145, blue: 0.155, alpha: 0.95)
    )
    /// Elevated popover card surface with crisp separation over vibrancy & opaque canvas.
    static let popoverCard = adaptive(
        light: NSColor(white: 1.0, alpha: 0.94),
        dark:  NSColor(white: 1.0, alpha: 0.095)
    )
    static let popoverHairline = adaptive(
        light: NSColor(white: 0.0, alpha: 0.085),
        dark:  NSColor(white: 1.0, alpha: 0.115)
    )
    static let controlSurface = adaptive(
        light: NSColor(white: 1.0, alpha: 0.95),
        dark:  NSColor(white: 1.0, alpha: 0.08)
    )
    static let controlSurfaceHover = adaptive(
        light: NSColor(white: 0.965, alpha: 1.0),
        dark:  NSColor(white: 1.0, alpha: 0.13)
    )
    static let controlBorder = adaptive(
        light: NSColor(white: 0.0, alpha: 0.12),
        dark:  NSColor(white: 1.0, alpha: 0.14)
    )
    /// The grouped cards in Console pages: crisp lifted white in light mode, lifted gray in dark.
    static let card = adaptive(
        light: NSColor(white: 1.0, alpha: 0.88),
        dark:  NSColor(white: 1.0, alpha: 0.085)
    )
    static let surfaceMuted = adaptive(
        light: NSColor(white: 0.0, alpha: 0.04),
        dark:  NSColor(white: 1.0, alpha: 0.05)
    )

    private static func adaptive(light: NSColor, dark: NSColor) -> Color {
        Color(nsColor: NSColor(name: nil) { a in
            a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light
        })
    }

    static func envColor(_ env: String) -> Color {
        switch env {
        case "ok": return ok
        case "warn": return warn
        case "error": return bad
        default: return idle
        }
    }

    static func envTextColor(_ env: String) -> Color {
        switch env {
        case "ok": return okText
        case "warn": return warnText
        case "error": return badText
        default: return idle
        }
    }

    // Motion. Critically damped by default (no overshoot): rows and panels
    // that open or close are not thrown, so they should not bounce. Hover is
    // a short ease-out; a press shows at once (see `RowPressStyle`).
    static let spring = Animation.spring(response: 0.34, dampingFraction: 1.0)
    static let hover = Animation.easeOut(duration: 0.12)

    /// `nil` when the user asked for reduced motion.
    static func motion(_ a: Animation, reduce: Bool) -> Animation? { reduce ? nil : a }
}

extension View {
    /// The native pages' card: the grouped fill with a hairline border.
    func cardSurface(radius: CGFloat = 12) -> some View {
        self
            .background(Theme.card, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: radius, style: .continuous).strokeBorder(Theme.popoverHairline))
    }
}

/// Menu rows and similar plain buttons: the press shows on pointer-down with
/// no delay and eases away on release, like a native menu item.
struct RowPressStyle: ButtonStyle {
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .opacity(isEnabled ? 1 : 0.45)
            .overlay(
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .fill(Color.primary.opacity(isEnabled && configuration.isPressed ? 0.06 : 0))
                    .allowsHitTesting(false)
            )
            .animation(configuration.isPressed ? nil : Theme.motion(Theme.hover, reduce: reduceMotion), value: configuration.isPressed)
    }
}

/// Clickable list rows (library items, team packages): a soft highlight on
/// hover, a firmer one the moment the pointer goes down, keyboard and
/// VoiceOver activation for free because the row is a real Button.
struct ListRowStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View { ListRowBody(configuration: configuration) }
}

private struct ListRowBody: View {
    let configuration: ButtonStyleConfiguration
    @State private var hover = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        configuration.label
            .opacity(isEnabled ? 1 : 0.45)
            .padding(.horizontal, 6)
            .background(
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(Color.primary.opacity(!isEnabled ? 0 : (configuration.isPressed ? 0.07 : (hover ? 0.035 : 0))))
            )
            .padding(.horizontal, -6)
            .contentShape(Rectangle())
            .onHover { hover = $0 && isEnabled }
            .animation(configuration.isPressed ? nil : Theme.motion(Theme.hover, reduce: reduceMotion), value: configuration.isPressed)
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hover)
    }
}

/// Flush-left segmented control that avoids AppKit NSSegmentedControl's leading
/// label gutter inside SwiftUI stacks, while remaining keyboard- and VoiceOver-operable.
struct SegmentedControl<Value: Hashable>: View {
    struct Option {
        var label: String
        var value: Value
        init(_ label: String, _ value: Value) {
            self.label = label
            self.value = value
        }
    }

    var options: [Option]
    @Binding var selection: Value
    var expand = false
    var accessibilityTitle: String? = nil

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        HStack(spacing: 2) {
            ForEach(Array(options.enumerated()), id: \.element.value) { _, opt in
                let selected = selection == opt.value
                Button {
                    withAnimation(Theme.motion(Theme.hover, reduce: reduceMotion)) {
                        selection = opt.value
                    }
                } label: {
                    Text(opt.label)
                        .font(.system(size: 12, weight: selected ? .semibold : .regular))
                        .foregroundStyle(selected ? Color.primary : Color.secondary)
                        .lineLimit(1)
                        .padding(.horizontal, 11)
                        .padding(.vertical, 4.5)
                        .frame(maxWidth: expand ? .infinity : nil)
                        .background {
                            if selected {
                                RoundedRectangle(cornerRadius: 6, style: .continuous)
                                    .fill(colorScheme == .dark ? Color.white.opacity(0.14) : Color.white)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                                            .strokeBorder(Theme.accent.opacity(colorScheme == .dark ? 0.42 : 0.28), lineWidth: 1)
                                    )
                                    .shadow(
                                        color: .black.opacity(reduceTransparency ? 0 : (colorScheme == .dark ? 0.22 : 0.07)),
                                        radius: 1.5,
                                        y: 0.5
                                    )
                            }
                        }
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(selected ? .isSelected : [])
            }
        }
        .padding(2.5)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.055))
        )
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(Color.primary.opacity(0.06))
        )
        .opacity(isEnabled ? 1 : 0.45)
        .fixedSize(horizontal: !expand, vertical: true)
        .accessibilityElement(children: .contain)
        .accessibilityLabel(accessibilityTitle ?? "选项切换")
    }
}

/// Compact search input shared across machines, library, settings and admin pages.
struct SearchField: View {
    var placeholder: String
    @Binding var text: String
    var card = false

    var body: some View {
        HStack(spacing: 5) {
            Image(systemName: "magnifyingglass").foregroundStyle(.tertiary)
            TextField(placeholder, text: $text).textFieldStyle(.plain)
            if !text.isEmpty {
                Button { text = "" } label: { Image(systemName: "xmark.circle.fill") }
                    .buttonStyle(.plain).foregroundStyle(.tertiary)
            }
        }
        .font(.system(size: 12))
        .padding(.horizontal, 9)
        .padding(.vertical, card ? 8 : 5.5)
        .modifier(SearchSurface(card: card))
    }

    private struct SearchSurface: ViewModifier {
        var card: Bool
        func body(content: Content) -> some View {
            if card {
                content.cardSurface(radius: 9)
            } else {
                content.background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(Theme.surfaceMuted))
            }
        }
    }
}

/// Readable Chinese for the environment check (codes from the server's
/// machineenv.go); unknown codes fall back to the CLI's English text.
enum Words {
    static func env(_ m: Machine) -> String {
        switch m.env {
        case "ok": return "环境正常"
        case "error": return m.problems.count > 0 ? "\(m.problems.count) 个问题" : "有问题"
        case "warn": return m.problems.count > 0 ? "\(m.problems.count) 项待处理" : "待处理"
        default: return "未上报"
        }
    }

    static func ssh(_ machine: Machine) -> String? {
        if !machine.online { return "离线" }
        switch machine.ssh_route {
        case "direct": return "SSH 直连可用"
        case "relay": return "SSH 经由中继可用"
        case "unreachable": return "本机无法连接"
        default: break
        }
        switch machine.ssh {
        case "ok": return "SSH 就绪 · 路径未知"
        case "blocked": return "服务端直连受限 · 本机路径未知"
        case "down": return "SSH 不通"
        case "off": return "SSH 已关闭"
        case "checking": return "SSH 检查中"
        case "stale": return "SSH 状态已过期"
        default: return nil
        }
    }

    static func problem(_ p: Problem) -> String {
        switch p.code {
        case "hearth":
            if let h = p.have, !h.isEmpty, let l = p.latest, !l.isEmpty {
                return "Hearth 可升级（\(h) → \(l)）"
            }
            return "Hearth 可升级到 \(p.latest ?? "新版本")"
        case "ssh_down":
            let detail = p.text.trimmingCharacters(in: .whitespacesAndNewlines)
            if !detail.isEmpty && detail != "ssh_down" {
                let prefix = "remote ssh does not work: "
                let cleaned = detail.hasPrefix(prefix) ? String(detail.dropFirst(prefix.count)) : detail
                return "远程 SSH 服务不可用：\(cleaned)"
            }
            return "远程 SSH 服务不可用"
        case "ssh_hostkey":
            return "SSH 主机密钥发生变化，请核对后重连"
        case "ssh_blocked":
            if let h = p.have, !h.isEmpty {
                return "服务端无法直连 \(h)，将自动走 Hearth 中继"
            }
            return "直连受限，将自动走 Hearth 中继"
        case "ssh_nat":
            if let h = p.have, !h.isEmpty {
                return "处于 NAT 或代理网络（监听 \(h)），将自动走 Hearth 中继"
            }
            return "处于 NAT 或代理网络，将自动走 Hearth 中继"
        case "missing":
            return "\((p.tool ?? "工具")) 未安装"
        case "outdated":
            let t = p.tool ?? "工具"
            if let h = p.have, !h.isEmpty, let l = p.latest, !l.isEmpty { return "\(t) 可升级（\(h) → \(l)）" }
            return "\(t) 可升级"
        case "doctor":
            return "\((p.tool ?? "环境")) 自检未通过"
        case "integration":
            return "\((p.tool ?? "工具")) 尚未接入 Hearth"
        case "node":
            return "Node.js 版本过旧"
        default:
            if !p.text.isEmpty && p.text != p.code { return p.text }
            return "环境检查提示（\(p.code)）"
        }
    }

    static func intentKind(_ k: String) -> String {
        switch k {
        case "resident": return "修改常驻 Skills"
        case "share-top": return "修改自动共享设置"
        case "link": return "保留团队共享内容"
        case "unlink": return "取消保留团队内容"
        default: return "待同步配置变更"
        }
    }

    static func intentDetail(_ it: Intent) -> String? {
        guard let data = it.data else { return nil }
        switch it.kind {
        case "resident":
            if case .array(let arr)? = data["names"] {
                let names = arr.map(\.text).filter { !$0.isEmpty }
                if names.isEmpty { return "全部 Skills 设为常驻" }
                return "常驻 \(names.count) 个：\(names.joined(separator: "、"))"
            }
            return nil
        case "share-top":
            if case .number(let raw)? = data["n"] {
                let n = Int(raw)
                return n <= 0 ? "已关闭自动共享" : "自动共享最常用的 \(n) 个 Skills"
            }
            return nil
        case "link":
            let kind = (data["type"]?.text == "agent") ? "Agent" : "Skill"
            let name = data["name"]?.text ?? ""
            let team = data["team"]?.text ?? ""
            if !name.isEmpty && !team.isEmpty { return "\(kind)「\(name)」（来自团队 \(team)）" }
            if !name.isEmpty { return "\(kind)「\(name)」" }
            return nil
        case "unlink":
            let kind = (data["type"]?.text == "agent") ? "Agent" : "Skill"
            let name = data["name"]?.text ?? ""
            if !name.isEmpty { return "取消保留 \(kind)「\(name)」" }
            return nil
        default:
            let raw = data.text
            return raw.isEmpty ? nil : raw
        }
    }

    static func auditAction(_ action: String) -> (label: String, tint: Color) {
        switch action {
        case "panel-login": return ("登录管理台", Theme.slate)
        case "approve-user": return ("批准用户", Theme.ok)
        case "reject-user": return ("拒绝注册", Theme.bad)
        case "enable-user": return ("启用用户", Theme.ok)
        case "disable-user": return ("停用用户", Theme.warn)
        case "delete-user": return ("删除用户", Theme.bad)
        case "set-quota": return ("调整存储配额", Theme.blue)
        case "add-admin": return ("设为管理员", Theme.accent)
        case "remove-admin": return ("取消管理员", Theme.warn)
        case "revoke-devices": return ("下线全部设备", Theme.warn)
        case "remove-device": return ("移除设备", Theme.warn)
        case "create-invite": return ("生成邀请码", Theme.accent)
        case "revoke-invite": return ("撤销邀请码", Theme.warn)
        case "create-team": return ("创建团队", Theme.ok)
        case "delete-team": return ("删除团队", Theme.bad)
        case "add-team-member": return ("添加团队成员", Theme.blue)
        case "set-team-member": return ("变更成员角色", Theme.blue)
        case "remove-team-member": return ("移出团队成员", Theme.warn)
        case "settings": return ("修改服务器设置", Theme.purple)
        case "gc": return ("执行存储清理", Theme.teal)
        case "issue-password-reset": return ("签发密码重置码", Theme.accent)
        case "redeem-password-reset": return ("完成密码重置", Theme.ok)
        default: return (action, Theme.slate)
        }
    }

    static func auditActor(_ actor: String?) -> String? {
        guard let actor, !actor.isEmpty else { return nil }
        switch actor {
        case "cli": return "命令行 (CLI)"
        case "reset-code": return "重置码验证"
        default: return actor
        }
    }

    static func auditDetail(action: String, detail: String?) -> String? {
        guard let raw = detail?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else { return nil }
        switch action {
        case "panel-login":
            if raw.hasPrefix("link ") { return "来源 IP " + String(raw.dropFirst(5)) }
            return raw
        case "remove-device":
            if raw.hasPrefix("console ") { return "通过控制台 · IP " + String(raw.dropFirst(8)) }
            return raw
        case "set-quota":
            let lower = raw.lowercased()
            if lower == "-1" || lower == "default" { return "恢复服务器默认配额" }
            if lower == "0" || lower == "unlimited" || lower == "none" { return "设为不限空间" }
            if let b = Int64(raw) { return "配额设为 " + (b < 0 ? "默认" : (b == 0 ? "不限" : Fmt.bytes(b))) }
            return "配额设为 " + raw
        case "revoke-devices":
            if let n = Int(raw.split(separator: " ").first ?? "") { return "共下线 \(n) 台设备" }
            return raw
        case "create-invite":
            if let n = Int(raw.split(separator: " ").first ?? ""), raw.contains("day") { return "有效期 \(n) 天" }
            return raw
        case "create-team":
            if raw.hasPrefix("owner ") { return "所有者 " + String(raw.dropFirst(6)) }
            return raw
        case "add-team-member", "set-team-member":
            let parts = raw.split(separator: " ", maxSplits: 1).map(String.init)
            if parts.count == 2 {
                return "\(parts[0]) · \(TeamsPage.role(parts[1]))"
            }
            return raw
        case "settings":
            var kv: [String: String] = [:]
            for token in raw.split(separator: " ") {
                let pair = token.split(separator: "=", maxSplits: 1).map(String.init)
                if pair.count == 2 { kv[pair[0]] = pair[1] }
            }
            guard !kv.isEmpty else { return raw }
            var summary: [String] = []
            if let reg = kv["registration"] {
                let modeLabel: String
                switch reg {
                case "invite": modeLabel = "凭邀请码"
                case "approval": modeLabel = "需审批"
                case "open": modeLabel = "开放"
                case "closed": modeLabel = "关闭"
                default: modeLabel = reg
                }
                summary.append("注册：\(modeLabel)")
            }
            if let qRaw = kv["default_quota"], let q = Int64(qRaw) {
                summary.append("默认配额：" + (q <= 0 ? "不限" : Fmt.bytes(q)))
            }
            if let auto = kv["client_auto_update"] {
                summary.append("自动更新：" + (auto == "true" ? "开启" : "关闭"))
            }
            return summary.isEmpty ? raw : summary.joined(separator: " · ")
        case "gc":
            var kv: [String: String] = [:]
            for token in raw.split(separator: " ") {
                let pair = token.split(separator: "=", maxSplits: 1).map(String.init)
                if pair.count == 2 { kv[pair[0]] = pair[1] }
            }
            guard !kv.isEmpty else { return raw }
            let dry = kv["dry_run"] == "true"
            let orphans = kv["orphans"] ?? "0"
            return (dry ? "预览清理" : "执行清理") + " · 无引用文件 \(orphans) 个"
        default:
            return raw
        }
    }

    static func facts(_ m: Machine) -> String {
        var parts: [String] = []
        switch m.os {
        case "darwin": parts.append("macOS")
        case "linux": parts.append("Linux")
        case let s?: parts.append(s)
        default: break
        }
        if let g = m.gpu, !g.isEmpty, g != "apple" { parts.append(formatGPU(g)) }
        else if let a = m.arch { parts.append(a) }
        return parts.joined(separator: " · ")
    }

    static func formatGPU(_ raw: String) -> String {
        let up = raw.uppercased()
        if up.hasPrefix("RTX"), up.count > 3, up.dropFirst(3).allSatisfy(\.isNumber) {
            return "RTX " + up.dropFirst(3)
        }
        if up.hasPrefix("GTX"), up.count > 3, up.dropFirst(3).allSatisfy(\.isNumber) {
            return "GTX " + up.dropFirst(3)
        }
        return up
    }

    static func resources(_ r: MachineResources?) -> String? {
        guard let r else { return nil }
        var parts: [String] = []
        if let gpus = r.gpus, !gpus.isEmpty {
            let avgUtil = gpus.map(\.util_pct).reduce(0, +) / gpus.count
            let usedGB = Double(gpus.map(\.mem_used_mb).reduce(0, +)) / 1024.0
            let totalGB = Double(gpus.map(\.mem_total_mb).reduce(0, +)) / 1024.0
            parts.append(String(format: "%dxGPU %d%% · %.0f/%.0fGB", gpus.count, avgUtil, usedGB, totalGB))
        }
        if let cores = r.cpu_cores, cores > 0 {
            if let load = r.load1 {
                parts.append(String(format: "CPU %dc/%.1f", cores, load))
            } else {
                parts.append("CPU \(cores)c")
            }
        }
        if let total = r.mem_total_mb, total > 0 {
            let avail = r.mem_avail_mb ?? 0
            let usedGB = max(0, Double(total - avail) / 1024.0)
            let totalGB = Double(total) / 1024.0
            parts.append(String(format: "内存 %.0f/%.0fGB", usedGB, totalGB))
        }
        if let free = r.disk_free_gb, free > 0 {
            parts.append(String(format: "磁盘余 %.0fGB", free))
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    static func tools(_ tools: [String: ToolProbe]?) -> String? {
        guard let tools, !tools.isEmpty else { return nil }
        let order = ["ducc", "ducx", "agy"]
        var parts: [String] = []
        for name in order {
            guard let t = tools[name] else { continue }
            if !t.installed {
                parts.append("\(name) 未安装")
            } else if let v = t.version, !v.isEmpty {
                parts.append("\(name) \(v)")
            } else {
                parts.append("\(name) 已安装")
            }
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    static func ago(_ ts: Int64) -> String { Fmt.ago(ts) }
}
