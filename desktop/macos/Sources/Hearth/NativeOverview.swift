import SwiftUI

/// A page: large title, optional trailing text, scrolling content.
struct PageScroll<Content: View>: View {
    var title: String
    var trailing: String? = nil
    @ViewBuilder var content: () -> Content
    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                HStack(alignment: .firstTextBaseline) {
                    Text(title).font(.largeTitle.weight(.semibold)).accessibilityAddTraits(.isHeader)
                    Spacer()
                    if let t = trailing { Text(t).font(.callout).foregroundStyle(.secondary) }
                }
                content()
            }
            .padding(.horizontal, 28).padding(.top, 18).padding(.bottom, 32)
            .frame(maxWidth: 1000, alignment: .leading)
            .frame(maxWidth: .infinity)
        }
        .scrollIndicators(.automatic)
    }
}

/// A rounded card with an optional heading.
struct Panel<Content: View>: View {
    var title: String? = nil
    @ViewBuilder var content: () -> Content
    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            if let title {
                Text(title).font(.headline).accessibilityAddTraits(.isHeader)
            }
            VStack(alignment: .leading, spacing: 12) { content() }
                .padding(16)
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                .cardSurface()
        }
    }
}

/// The column grid shared by KPI tiles and cards, so card edges line up with the tiles above.
enum Columns {
    static let spacing: CGFloat = 12
    static let grid = Array(repeating: GridItem(.flexible(), spacing: spacing), count: 3)
}

/// A row of cards on the 3-column grid. `spans` is each card's width in columns;
/// every card gets the height of the tallest one.
struct CardRow: Layout {
    var spans: [Int]
    var spacing: CGFloat = Columns.spacing
    private func widths(_ total: CGFloat, _ n: Int) -> [CGFloat] {
        let unit = (total - spacing * 2) / 3
        return (0..<n).map { i in
            let s = CGFloat(i < spans.count ? spans[i] : 1)
            return unit * s + spacing * (s - 1)
        }
    }
    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let w = proposal.width ?? 900
        let h = zip(subviews, widths(w, subviews.count))
            .map { $0.sizeThatFits(ProposedViewSize(width: $1, height: nil)).height }.max() ?? 0
        return CGSize(width: w, height: h)
    }
    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX
        for (v, w) in zip(subviews, widths(bounds.width, subviews.count)) {
            v.place(at: CGPoint(x: x, y: bounds.minY), proposal: ProposedViewSize(width: w, height: bounds.height))
            x += w + spacing
        }
    }
}

struct KPI: View {
    var title: String
    var value: String
    var icon: String
    var tint: Color
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            Label {
                Text(title).foregroundStyle(.secondary)
            } icon: {
                Image(systemName: icon).foregroundStyle(tint)
            }
            .font(.callout.weight(.medium))
            Text(value).font(.title2.weight(.semibold)).monospacedDigit()
                .lineLimit(1).minimumScaleFactor(0.8)
                .contentTransition(.numericText())
                .animation(Theme.motion(Theme.spring, reduce: reduceMotion), value: value)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .cardSurface()
    }
}

/// Shared bar-chart primitive used by upload volume and daily count charts.
struct BarChart: View {
    struct Bar: Identifiable {
        var id: String
        var label: String
        var value: Double
        var tooltip: String
    }

    var bars: [Bar]
    var tint: Color
    var peakText: String
    @State private var grown = Snapshot.active
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let peak = max(bars.map(\.value).max() ?? 0, 1)
        VStack(spacing: 4) {
            GeometryReader { g in
                let h = g.size.height
                HStack(alignment: .bottom, spacing: 3) {
                    ForEach(Array(bars.enumerated()), id: \.element.id) { i, b in
                        RoundedRectangle(cornerRadius: 2, style: .continuous)
                            .fill(b.value > 0 ? tint : tint.opacity(0.18))
                            .frame(height: grown ? max(3, h * CGFloat(b.value / peak)) : 3)
                            .frame(maxWidth: .infinity)
                            .animation(Theme.motion(Theme.spring.delay(Double(i) * 0.012), reduce: reduceMotion), value: grown)
                            .help(b.tooltip)
                    }
                }
                .frame(width: g.size.width, height: h, alignment: .bottom)
            }
            .frame(minHeight: 90, maxHeight: .infinity)
            .onAppear { grown = true }
            HStack {
                Text(String((bars.first?.label ?? "").dropFirst(5)))
                Spacer()
                Text(peakText)
                Spacer()
                Text(String((bars.last?.label ?? "").dropFirst(5)))
            }
            .font(.system(size: 10)).foregroundStyle(.tertiary)
        }
    }
}

/// Bytes uploaded per day, as bars.
struct UploadChart: View {
    var series: [DaySeries]
    var body: some View {
        let peak = max(series.map(\.bytes).max() ?? 0, 1)
        BarChart(
            bars: series.map { BarChart.Bar(id: $0.day, label: $0.day, value: Double($0.bytes), tooltip: "\($0.day)  \(Fmt.bytes($0.bytes))") },
            tint: Theme.blue,
            peakText: "最高 \(Fmt.bytes(peak))"
        )
    }
}

/// A ranking: name, bar, count.
struct RankBars: View {
    var items: [NameCount]
    var tint: Color
    @State private var grown = Snapshot.active
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    var body: some View {
        if items.isEmpty {
            Text("最近 30 天还没有使用记录").font(.system(size: 12)).foregroundStyle(.tertiary)
        } else {
            let top = max(items.map(\.count).max() ?? 1, 1)
            Grid(alignment: .leading, horizontalSpacing: 8, verticalSpacing: 7) {
                ForEach(Array(items.prefix(6).enumerated()), id: \.element.name) { i, it in
                    GridRow {
                        Text(it.name).font(.system(size: 12)).lineLimit(1).truncationMode(.middle)
                            .frame(maxWidth: 120, alignment: .leading)
                            .help(it.name)
                        GeometryReader { g in
                            Capsule().fill(tint.opacity(0.75))
                                .frame(width: grown ? max(4, g.size.width * CGFloat(it.count) / CGFloat(top)) : 4, height: 6)
                                .frame(maxHeight: .infinity, alignment: .center)
                                .animation(Theme.motion(Theme.spring.delay(Double(i) * 0.03), reduce: reduceMotion), value: grown)
                        }
                        .frame(minWidth: 40, maxWidth: .infinity)
                        .frame(height: 12)
                        Text("\(it.count)").font(.system(size: 11).monospacedDigit()).foregroundStyle(.secondary)
                            .gridColumnAlignment(.trailing)
                    }
                }
            }
            .onAppear { grown = true }
        }
    }
}

struct OverviewPage: View {
    @ObservedObject var portal: PortalStore
    @ObservedObject var machines: MachineStore
    var go: (NativePage) -> Void
    var goMachine: ((String?) -> Void)? = nil

    private var trailingText: String? {
        if machines.isOffline || portal.isOffline {
            if let synced = machines.lastSyncedAt ?? portal.updated {
                return "离线 · 上次同步 " + HearthDate.shortTime(synced)
            }
            return "离线"
        }
        return (portal.updated ?? machines.lastSyncedAt).map { "更新于 " + HearthDate.shortTime($0) }
    }

    var body: some View {
        PageScroll(title: "概览", trailing: trailingText) {
            if let me = portal.me {
                if machines.isOffline || portal.isOffline {
                    StateBanner(
                        kind: .offline(lastSyncedAt: machines.lastSyncedAt ?? portal.updated),
                        loading: machines.loading || portal.loading,
                        retry: {
                            Task {
                                await machines.refresh()
                                await portal.refresh()
                            }
                        }
                    )
                } else if machines.loadState == .deviceRevoked || portal.loadState == .deviceRevoked {
                    StateBanner(
                        kind: .deviceRevoked,
                        loading: machines.loading || portal.loading,
                        retry: {
                            Task {
                                await machines.refresh()
                                await portal.refresh()
                            }
                        }
                    )
                } else if let e = portal.error {
                    StateBanner(
                        kind: .refreshFailed(e),
                        loading: portal.loading,
                        retry: { Task { await portal.refresh() } }
                    )
                }
                loaded(me)
            } else if portal.isOffline || (portal.error != nil && machines.isOffline) {
                VStack(spacing: 12) {
                    AsyncStateView(
                        loading: portal.loading || machines.loading,
                        error: machines.offlineDetailMessage,
                        loadingTitle: "正在读取概览…",
                        errorTitle: "当前处于离线状态",
                        icon: "wifi.slash",
                        retry: {
                            Task {
                                await machines.refresh()
                                await portal.refresh()
                            }
                        }
                    )
                    if machines.list != nil {
                        Button("查看已缓存的机器列表") { go(.machines) }
                            .modifier(SecondaryButton())
                    }
                }
            } else {
                AsyncStateView(
                    loading: portal.loading,
                    error: portal.error,
                    loadingTitle: "正在读取概览…",
                    errorTitle: portal.loadState == .deviceRevoked ? "设备已被撤销" : "无法读取概览数据",
                    icon: portal.loadState == .deviceRevoked ? "exclamationmark.shield.fill" : "exclamationmark.triangle.fill",
                    iconTint: portal.loadState == .deviceRevoked ? Theme.bad : Theme.warn,
                    retry: { Task { await portal.refresh() } }
                )
            }
        }
    }

    @ViewBuilder private func metrics(_ me: Me, all: [Machine], online: [Machine]) -> some View {
        let lib = portal.library?.items ?? []
        KPI(title: "在线机器", value: "\(online.count) / \(all.filter { $0.status == "active" }.count)", icon: "desktopcomputer", tint: Theme.ok)
        KPI(title: "Skills", value: "\(lib.filter { $0.type == "skill" }.count)", icon: "books.vertical", tint: Theme.accent)
        KPI(title: "Agents", value: "\(lib.filter { $0.type == "agent" }.count)", icon: "sparkles", tint: Theme.purple)
        KPI(title: "已用空间", value: Fmt.bytes(me.used_bytes) + (me.account.quota_bytes.map { $0 > 0 ? " / " + Fmt.bytes($0) : "" } ?? ""), icon: "externaldrive", tint: Theme.blue)
    }

    @ViewBuilder private func loaded(_ me: Me) -> some View {
        let all = machines.list.map { list in list.displayOrder.map { list.machines[$0] } } ?? []
        let online = all.filter(\.online)
        if let n = me.pending_changes, n > 0 {
            InlineBanner(
                tone: .warning,
                icon: "bolt.fill",
                text: "有 \(n) 项改动等待你的机器应用，装有 hearth 的机器约一分钟内生效。",
                actionTitle: "查看改动",
                action: { go(.settings) }
            )
        }
        ViewThatFits(in: .horizontal) {
            HStack(spacing: Columns.spacing) { metrics(me, all: all, online: online) }.frame(minWidth: 620)
            LazyVGrid(columns: [GridItem(.flexible()), GridItem(.flexible())], spacing: Columns.spacing) {
                metrics(me, all: all, online: online)
            }
        }
        CardRow(spans: [2, 1]) {
            Panel(title: "每日上传") { UploadChart(series: me.series) }
            Panel(title: "在线机器") {
                if online.isEmpty {
                    Text("现在没有机器在线").font(.system(size: 12)).foregroundStyle(.tertiary)
                    Button(all.isEmpty ? "去接入机器" : "查看全部机器") { go(.machines) }
                        .buttonStyle(.plain)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(Theme.accentText)
                } else {
                    ForEach(online.prefix(6)) { m in
                        Button {
                            if let goMachine { goMachine(m.id) } else { go(.machines) }
                        } label: {
                            HStack(spacing: 8) {
                                MachineIcon(m: m)
                                Text(m.title).font(.system(size: 12)).lineLimit(1).truncationMode(.middle)
                                if m.isThis { Badge(text: "本机", color: .secondary) }
                                Spacer()
                                EnvGlyph(m: m)
                            }
                            .padding(.vertical, 2)
                        }
                        .buttonStyle(ListRowStyle())
                    }
                    Button {
                        go(.machines)
                    } label: {
                        Text("全部机器")
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(Theme.accentText)
                    }
                    .buttonStyle(.plain)
                }
            }
        }
        CardRow(spans: [2, 1]) {
            Panel(title: "常用 Skills（30 天）") { RankBars(items: me.top_skills, tint: Theme.accent) }
            Panel(title: "常用 Agents（30 天）") { RankBars(items: me.top_agents, tint: Theme.purple) }
        }
        Panel(title: "团队动态（7 天）") {
            if me.feed.isEmpty {
                Text("本周团队里没有新内容").font(.system(size: 12)).foregroundStyle(.tertiary)
            } else {
                ForEach(me.feed) { f in
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: f.type == "agent" ? "sparkles" : "books.vertical").foregroundStyle(Theme.accent).frame(width: 18)
                        VStack(alignment: .leading, spacing: 2) {
                            HStack(spacing: 6) {
                                Text(f.name).font(.system(size: 12, weight: .medium))
                                Badge(text: "v\(f.version)", color: .secondary)
                                Text("在 \(f.team)").font(.system(size: 11)).foregroundStyle(.tertiary)
                            }
                            Text("\(f.version > 1 ? "更新" : "分享")：\(f.published_by) · \(Fmt.ago(f.published_at))")
                                .font(.system(size: 11)).foregroundStyle(.secondary)
                        }
                    }
                }
            }
            Button {
                go(.teams)
            } label: {
                Text("前往团队页")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Theme.accentText)
            }
            .buttonStyle(.plain)
        }
        Text("个人资料库和凭证是端到端加密的，服务器看不到它们的内容。支持 Codex、Claude Code、AGY、Comate 多端集中同步。")
            .font(.system(size: 11)).foregroundStyle(.tertiary)
    }
}

struct CountChart: View {
    var series: [(String, Int)]
    var tint: Color
    var unit: String
    var body: some View {
        let peak = max(series.map(\.1).max() ?? 0, 1)
        BarChart(
            bars: series.enumerated().map { i, d in BarChart.Bar(id: "\(i)-\(d.0)", label: d.0, value: Double(d.1), tooltip: "\(d.0)  \(d.1) \(unit)") },
            tint: tint,
            peakText: "最高 \(peak) \(unit)"
        )
    }
}
