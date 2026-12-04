import SwiftUI

/// The links describe the most recent SSH probe reported by Hearth.
private struct MapRoute {
    let label: String
    let color: Color
    let dashed: Bool

    init(_ machine: Machine) {
        if !machine.online {
            (label, color, dashed) = ("离线", .secondary, true)
            return
        }
        switch machine.ssh_route {
        case "direct": (label, color, dashed) = ("SSH 直连", Theme.teal, false)
        case "relay": (label, color, dashed) = ("经由中继", Theme.blue, false)
        case "unreachable": (label, color, dashed) = ("不可达", Theme.bad, true)
        default:
            switch machine.ssh {
            case "down": (label, color, dashed) = ("SSH 不通", Theme.bad, true)
            case "off": (label, color, dashed) = ("SSH 已关闭", .secondary, true)
            case "checking": (label, color, dashed) = ("检查中", Theme.warn, true)
            case "stale": (label, color, dashed) = ("状态过期", .secondary, true)
            default: (label, color, dashed) = ("路径未知", .secondary, true)
            }
        }
    }
}

struct MachineMap: View {
    let machines: [Machine]
    let local: Machine?
    @Binding var selected: String?
    @State private var page = 0
    private let pageSize = 5
    private var peers: [Machine] { machines.filter { !$0.isThis } }
    private var pages: Int { max(1, (peers.count + pageSize - 1) / pageSize) }
    private var current: Int { min(page, pages - 1) }
    private var visible: [Machine] { Array(peers.dropFirst(current * pageSize).prefix(pageSize)) }

    var body: some View {
        let nodes = visible
        let height = max(250, CGFloat(nodes.count) * 88 + 68)
        VStack(spacing: 0) {
            HStack {
                Label("连接地图", systemImage: "point.3.connected.trianglepath.dotted")
                    .font(.headline)
                Spacer()
                Circle().fill(Theme.ok).frame(width: 6, height: 6)
                Text("\(machines.filter(\.online).count) 在线 / \(machines.count) 台")
                    .font(.caption).foregroundStyle(.secondary)
            }
            .padding(.horizontal, 16).padding(.vertical, 12)
            Divider()
            GeometryReader { geo in
                let width = max(520, geo.size.width)
                ScrollView(.horizontal, showsIndicators: width > geo.size.width) {
                    diagram(nodes, width: width, height: height)
                }
            }
            .frame(height: height)
            Divider()
            HStack(spacing: 14) {
                legend("路径可用", dashed: false)
                legend("不可用或待检测", dashed: true)
                Spacer()
                if pages > 1 {
                    Button { page = current - 1 } label: { Image(systemName: "chevron.left") }
                        .disabled(current == 0).accessibilityLabel("上一页")
                    Text("\(current + 1) / \(pages)").monospacedDigit()
                    Button { page = current + 1 } label: { Image(systemName: "chevron.right") }
                        .disabled(current + 1 == pages).accessibilityLabel("下一页")
                }
            }
            .font(.caption).foregroundStyle(.secondary).buttonStyle(.borderless)
            .padding(.horizontal, 16).padding(.vertical, 10)
        }
        .background(Color(nsColor: .controlBackgroundColor))
        .clipShape(RoundedRectangle(cornerRadius: 14))
        .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(Color.primary.opacity(0.12)))
        .onChange(of: machines.map(\.id)) { _ in page = 0 }
    }

    private func diagram(_ nodes: [Machine], width: CGFloat, height: CGFloat) -> some View {
        let padding = width * 0.065
        let rootWidth = min(190, width * 0.26)
        let peerWidth = min(260, width * 0.34)
        let sourceX = padding + rootWidth
        let targetX = width - padding - peerWidth
        let midY = (height + 20) / 2
        func rowY(_ index: Int) -> CGFloat {
            midY + (CGFloat(index) - CGFloat(nodes.count - 1) / 2) * 88
        }

        return ZStack(alignment: .topLeading) {
            Canvas { context, size in
                for x in stride(from: 12.0, to: size.width, by: 18) {
                    for y in stride(from: 12.0, to: size.height, by: 18) {
                        context.fill(Path(ellipseIn: CGRect(x: x, y: y, width: 1.5, height: 1.5)),
                                     with: .color(.secondary.opacity(0.22)))
                    }
                }
                for (i, machine) in nodes.enumerated() {
                    let route = MapRoute(machine)
                    let targetY = rowY(i)
                    let bend = (targetX - sourceX) * 0.34
                    var path = Path()
                    path.move(to: CGPoint(x: sourceX, y: midY))
                    path.addCurve(to: CGPoint(x: targetX - 60, y: targetY),
                                  control1: CGPoint(x: sourceX + bend, y: midY),
                                  control2: CGPoint(x: sourceX + bend, y: targetY))
                    path.addLine(to: CGPoint(x: targetX, y: targetY))
                    context.stroke(path, with: .color(route.color.opacity(0.8)),
                                   style: StrokeStyle(lineWidth: 1.6, lineCap: .round, dash: route.dashed ? [4, 5] : []))
                }
            }
            .accessibilityHidden(true)
            Text("此设备").offset(x: padding, y: 15)
            if !nodes.isEmpty { Text("远程机器").offset(x: targetX, y: 15) }

            Button {
                if let local { select(local) }
            } label: {
                HStack(spacing: 9) {
                    Image(systemName: "laptopcomputer").foregroundStyle(Theme.accent)
                    Text(local?.title ?? "此设备").lineLimit(1).truncationMode(.middle)
                }
                .font(.system(size: 13, weight: .semibold)).foregroundStyle(.primary)
                .padding(.horizontal, 12).frame(width: rootWidth, height: 44)
                .background(Capsule().fill(Color(nsColor: .controlBackgroundColor)))
                .overlay(Capsule().strokeBorder(local != nil && selected == local?.id ? Theme.accent : .secondary.opacity(0.45)))
            }
            .buttonStyle(.plain).disabled(local == nil || !machines.contains(where: \.isThis))
            .position(x: sourceX - rootWidth / 2, y: midY)

            if nodes.isEmpty {
                Text("没有匹配的远程机器").position(x: targetX + peerWidth / 2, y: midY)
            }
            ForEach(Array(nodes.enumerated()), id: \.element.id) { i, machine in
                let route = MapRoute(machine)
                Text(route.label)
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(route.color)
                    .padding(.horizontal, 9).padding(.vertical, 3)
                    .background(Capsule().fill(Color(nsColor: .controlBackgroundColor)))
                    .overlay(Capsule().strokeBorder(route.color.opacity(0.55)))
                    .position(x: targetX - 46, y: rowY(i))
                    .accessibilityHidden(true)
                Button { select(machine) } label: {
                    HStack(spacing: 10) {
                        MachineIcon(m: machine)
                        VStack(alignment: .leading, spacing: 4) {
                            Text(machine.title).font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(.primary).lineLimit(1).truncationMode(.middle)
                            Text(machine.online ? Words.facts(machine) : "上次在线 · " + Words.ago(machine.last_seen))
                                .font(.caption).foregroundStyle(.secondary).lineLimit(1)
                        }
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 12).frame(width: peerWidth, height: 57)
                    .background(RoundedRectangle(cornerRadius: 10).fill(Color(nsColor: .controlBackgroundColor)))
                    .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(
                        selected == machine.id ? route.color : Color.primary.opacity(0.18)))
                }
                .buttonStyle(.plain)
                .accessibilityLabel("\(machine.title)，\(route.label)，机器详情")
                .help("\(machine.name) · \(route.label)")
                .position(x: targetX + peerWidth / 2, y: rowY(i))
            }
        }
        .font(.caption.weight(.medium)).foregroundStyle(.secondary)
        .frame(width: width, height: height)
    }

    private func select(_ machine: Machine) { selected = selected == machine.id ? nil : machine.id }

    private func legend(_ title: String, dashed: Bool) -> some View {
        HStack(spacing: 5) {
            Path { p in p.move(to: CGPoint(x: 0, y: 3)); p.addLine(to: CGPoint(x: 19, y: 3)) }
                .stroke(dashed ? Color.secondary : Theme.teal, style: StrokeStyle(lineWidth: 1.6, dash: dashed ? [3, 3] : []))
                .frame(width: 19, height: 6)
            Text(title)
        }
    }
}
