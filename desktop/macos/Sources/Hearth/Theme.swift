import SwiftUI

/// A calm, mostly neutral palette: the warm accent (Hearth's flame) for the
/// main action, soft status colours that read well on light and dark menus.
enum Theme {
    static let accent = Color(red: 0.91, green: 0.45, blue: 0.22)
    static let ok = Color(red: 0.20, green: 0.68, blue: 0.42)
    static let warn = Color(red: 0.88, green: 0.60, blue: 0.13)
    static let bad = Color(red: 0.86, green: 0.30, blue: 0.27)
    static let idle = Color.secondary.opacity(0.55)
    static let blue = Color(red: 0.25, green: 0.52, blue: 0.92)
    static let purple = Color(red: 0.55, green: 0.40, blue: 0.85)
    static let teal = Color(red: 0.16, green: 0.64, blue: 0.66)
    static let slate = Color(red: 0.42, green: 0.47, blue: 0.56)
    /// Menu bar panel canvas: soft off-white in light mode so white cards keep
    /// clear elevation on macOS 26 (where windowBackgroundColor is pure white),
    /// and the system window background in dark mode.
    static let menuBackground = Color(nsColor: NSColor(name: nil) { a in
        a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
            ? NSColor.windowBackgroundColor
            : NSColor(white: 0.955, alpha: 1)
    })
    /// The grouped cards: crisp white on a light menu, a lifted gray on dark.
    static let card = Color(nsColor: NSColor(name: nil) { a in
        a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
            ? NSColor(white: 1, alpha: 0.07)
            : NSColor(white: 1, alpha: 1)
    })
    static let surfaceMuted = Color(nsColor: NSColor(name: nil) { a in
        a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
            ? NSColor(white: 1, alpha: 0.045)
            : NSColor(white: 0, alpha: 0.035)
    })

    static func envColor(_ env: String) -> Color {
        switch env {
        case "ok": return ok
        case "warn": return warn
        case "error": return bad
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
            .overlay(RoundedRectangle(cornerRadius: radius, style: .continuous).strokeBorder(Color.primary.opacity(0.07)))
    }
}

/// Menu rows and similar plain buttons: the press shows on pointer-down with
/// no delay and eases away on release, like a native menu item.
struct RowPressStyle: ButtonStyle {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .overlay(
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .fill(Color.primary.opacity(configuration.isPressed ? 0.06 : 0))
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
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        configuration.label
            .padding(.horizontal, 6)
            .background(
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(Color.primary.opacity(configuration.isPressed ? 0.07 : (hover ? 0.035 : 0)))
            )
            .padding(.horizontal, -6)
            .contentShape(Rectangle())
            .onHover { hover = $0 }
            .animation(configuration.isPressed ? nil : Theme.motion(Theme.hover, reduce: reduceMotion), value: configuration.isPressed)
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hover)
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
        case "hearth": return "Hearth 可升级到 \(p.latest ?? "新版本")"
        case "ssh_down": return "SSH 连不上"
        case "ssh_hostkey": return "SSH 主机密钥变了"
        case "ssh_blocked": return "直连受限，将自动走 Hearth 中继"
        case "ssh_nat": return "存在 NAT/代理，将自动走 Hearth 中继"
        default: return p.text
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
        if let g = m.gpu, !g.isEmpty, g != "apple" { parts.append(g.uppercased()) }
        else if let a = m.arch { parts.append(a) }
        return parts.joined(separator: " · ")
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
