import SwiftUI

struct MachinesPage: View {
    @ObservedObject var store: MachineStore
    @ObservedObject var portal: PortalStore

    private enum ScrollTarget: Hashable {
        case map, row(String), detail(String)
    }

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @AppStorage("machines.showConnectionMap") private var showMap = true
    @State var selectedID: String? = nil
    @State private var query = ""
    @State private var selectedTag: String? = nil
    @State private var tagTarget: Machine?
    @State private var copying = false
    @State private var removing: Machine?
    @State private var removingID: String?
    @State private var gone: Set<String> = []
    @State private var result: String?

    private var filteredMachines: [Machine] {
        let q = query.trimmingCharacters(in: .whitespaces).lowercased()
        guard let list = store.list else { return [] }
        return list.displayOrder.compactMap { index in
            let m = list.machines[index]
            guard !gone.contains(m.id) else { return nil }
            if let tag = selectedTag, !m.tagList.contains(tag) { return nil }
            if !q.isEmpty {
                let hay = ([m.title, m.name, m.host, m.ip ?? ""] + m.tagList).joined(separator: " ").lowercased()
                if !hay.contains(q) { return nil }
            }
            return m
        }
    }

    var body: some View {
        ScrollViewReader { proxy in
            collection(proxy)
                .onChange(of: selectedID) { id in
                    if let id { scroll(to: .detail(id), using: proxy) }
                }
        }
        .onChange(of: store.list?.machines.map(\.id)) { ids in
            if let id = selectedID, ids?.contains(id) != true { selectedID = nil }
        }
        .sheet(item: $tagTarget) { target in
            AddMachineTagSheet(store: store, machineID: target.id)
        }
        .alert(result ?? "", isPresented: Binding(get: { result != nil }, set: { if !$0 { result = nil } })) {
            Button("好") { result = nil }
        }
        .overlay(alignment: .top) {
            if removingID != nil {
                HStack(spacing: 8) { ProgressView().controlSize(.small); Text("正在移除…").font(.system(size: 12)) }
                    .padding(.horizontal, 12).padding(.vertical, 6)
                    .background(.regularMaterial, in: Capsule())
                    .padding(.top, 8)
            }
        }
    }

    private var selectedMachine: Machine? {
        guard let selectedID else { return nil }
        return store.list?.machines.first(where: { $0.id == selectedID })
    }

    private func scroll(to target: ScrollTarget, using proxy: ScrollViewProxy) {
        withAnimation(reduceMotion ? nil : .easeInOut(duration: 0.28)) {
            proxy.scrollTo(target, anchor: .top)
        }
    }

    private func detailPane(_ machine: Machine, close: @escaping () -> Void) -> some View {
        MachineDetail(machine: machine, info: portal.device(machine),
                      rename: { try await store.rename(machine, to: $0) },
                      updateTags: { try await store.setTags(machine, tags: $0) },
                      remove: { removing = machine })
            .cardSurface()
            .overlay(alignment: .topTrailing) {
                Button(action: close) {
                    Image(systemName: "xmark")
                        .font(.system(size: 11, weight: .semibold))
                        .padding(7)
                }
                .buttonStyle(.borderless)
                .accessibilityLabel("关闭机器详情")
                .help("关闭机器详情")
                .padding(.top, 10).padding(.trailing, 12)
            }
            .confirmationDialog("移除这台机器？",
                                isPresented: Binding(get: { removing?.id == machine.id }, set: { if !$0 { removing = nil } }),
                                presenting: removing) { m in
                Button("移除 \(m.title)", role: .destructive) {
                    Task {
                        removingID = m.id
                        let ok = await portal.call("DELETE", "/v1/me/devices/" + adminPath(m.id), reload: false) != nil
                        removingID = nil
                        if ok {
                            gone.insert(m.id)
                            result = "已移除 \(m.title)。" + (m.online ? "它会在约 30 秒内停止同步并清理 Hearth 自己的数据。" : "它下次上线时会完成清理。")
                        } else {
                            result = "没有移除 \(m.title)：" + (portal.notice ?? "未知错误") + "\n请稍后重试。"
                            portal.notice = nil
                        }
                        await store.refresh()
                        await portal.refresh()
                        if let list = store.list, !list.machines.contains(where: { $0.id == m.id }) { gone.remove(m.id) }
                    }
                }
            } message: { _ in
                Text("这台机器会被退出登录。它在线时，上面的 Hearth 会在约 30 秒内停止同步，关掉自己启动的 sshd，撤下自己写入的 SSH 配置和授权公钥，并删除本地保存的私人数据（登录信息、密钥、库缓存）。其他工具的文件不会动。离线的机器会在下次上线时完成清理。要再次使用，需要在它上面重新运行 hearth setup。")
            }
    }

    private func copyCommand() {
        copying = true
        Task {
            defer { copying = false }
            do {
                let message = try await store.copyInstallCommand()
                Toasts.shared.show(message, error: false)
            } catch {
                Toasts.shared.show(error.localizedDescription, error: true)
            }
        }
    }

    private func collection(_ proxy: ScrollViewProxy) -> some View {
        func select(_ machine: Machine) {
            if selectedID == machine.id { scroll(to: .detail(machine.id), using: proxy) }
            else { selectedID = machine.id }
        }

        return PageScroll(title: "机器", trailing: store.updated.map { "更新于 " + $0.formatted(date: .omitted, time: .shortened) }) {
            HStack(spacing: 10) {
                Picker("机器视图", selection: $showMap) {
                    Label("地图", systemImage: "point.3.connected.trianglepath.dotted").tag(true)
                    Label("列表", systemImage: "list.bullet").tag(false)
                }
                .pickerStyle(.segmented).labelsHidden().frame(width: 130)

                SearchField(placeholder: "搜索机器名或标签", text: $query)
                    .frame(maxWidth: 230)
                Spacer(minLength: 4)
                Button(action: copyCommand) {
                    Label(copying ? "正在获取…" : "复制接入命令", systemImage: "doc.on.doc")
                }
                .modifier(PrimaryButton())
                .disabled(copying || store.loginExpired)
            }

            if let list = store.list, !list.machines.isEmpty {
                Flow(spacing: 6) {
                    FilterChip(title: "全部", selected: selectedTag == nil) {
                        selectedTag = nil
                    }
                    ForEach(store.allTags, id: \.self) { tag in
                        let c = store.list?.tagCounts[tag] ?? 0
                        FilterChip(title: "#\(tag)", selected: selectedTag == tag, count: c) {
                            selectedTag = (selectedTag == tag) ? nil : tag
                        }
                    }
                    Button {
                        tagTarget = selectedMachine ?? filteredMachines.first ?? list.machines.first
                    } label: {
                        Label("添加标签", systemImage: "plus")
                    }
                    .buttonStyle(.borderless)
                    .controlSize(.small)
                }
            }

            if store.loginExpired {
                Button("重新登录") {
                    Toasts.shared.show(Actions.loginInTerminal(), error: false)
                    Task { await store.waitForLogin() }
                }
            } else if let error = store.error {
                HStack {
                    Text(error).foregroundStyle(Theme.bad)
                    Button("重试") { Task { await store.refresh() } }.disabled(store.loading)
                }
            }
            let all = filteredMachines
            if store.list == nil {
                if store.error == nil && !store.loginExpired {
                    HStack { Spacer(); ProgressView(); Spacer() }.padding(.top, 60)
                }
            } else if all.isEmpty {
                if store.error == nil {
                    Panel {
                        if query.isEmpty && selectedTag == nil {
                            Text("接入第一台开发机").font(.headline)
                            Text("复制上方的接入命令，在新机器的终端运行。").foregroundStyle(.secondary)
                        } else {
                            Text("没有符合当前条件的机器")
                            Button("清除筛选") { query = ""; selectedTag = nil }
                        }
                    }
                }
            } else if showMap {
                MachineMap(machines: all, local: store.list?.machines.first(where: \.isThis), select: select)
                    .id(ScrollTarget.map)
            } else {
                group("在线", all.filter(\.online), select: select)
                group("离线", all.filter { !$0.online }, select: select)
            }
            if let machine = selectedMachine {
                detailPane(machine) {
                    selectedID = nil
                    scroll(to: showMap ? .map : .row(machine.id), using: proxy)
                }
                .id(ScrollTarget.detail(machine.id))
            }
        }
    }

    @ViewBuilder private func group(_ title: String, _ ms: [Machine], select: @escaping (Machine) -> Void) -> some View {
        if !ms.isEmpty {
            Panel(title: "\(title)  \(ms.count)") {
                VStack(spacing: 0) {
                    ForEach(Array(ms.enumerated()), id: \.element.id) { i, m in
                        if i > 0 { Divider().opacity(0.5) }
                        MachineRow(
                            m: m,
                            open: false,
                            toggle: { select(m) },
                            say: { msg in Toasts.shared.show(msg, error: false) },
                            rename: { try await store.rename(m, to: $0) },
                            updateTags: { try await store.setTags(m, tags: $0) },
                            compact: false,
                            info: portal.device(m),
                            remove: m.isThis ? nil : { removing = m }
                        )
                        .id(ScrollTarget.row(m.id))
                    }
                }
            }
        }
    }
}

private struct AddMachineTagSheet: View {
    @ObservedObject var store: MachineStore
    @State var machineID: String
    @Environment(\.dismiss) private var dismiss
    @State private var draft = ""
    @State private var saving = false
    @State private var error: String?

    private var tag: String { draft.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("添加标签").font(.title2.bold())
            Picker("机器", selection: $machineID) {
                if let list = store.list {
                    ForEach(list.displayOrder, id: \.self) { index in
                        let machine = list.machines[index]
                        Text(machine.title).tag(machine.id)
                    }
                }
            }
            TextField("标签名", text: $draft, prompt: Text("例如 gpu 或 staging"))
                .textFieldStyle(.roundedBorder)
            if let error { Text(error).foregroundStyle(.red) }
            HStack {
                Spacer()
                Button("取消") { dismiss() }.keyboardShortcut(.cancelAction)
                Button(saving ? "正在添加…" : "添加", action: save)
                    .keyboardShortcut(.defaultAction)
                    .disabled(tag.isEmpty || store.list?.machines.contains(where: { $0.id == machineID }) != true)
            }
        }
        .padding(24).frame(width: 380)
        .disabled(saving).interactiveDismissDisabled(saving)
    }

    private func save() {
        guard !saving else { return }
        saving = true
        error = nil
        Task {
            defer { saving = false }
            do {
                try await store.addTag(tag, to: machineID)
                Toasts.shared.show("已添加标签 #" + tag, error: false)
                dismiss()
            } catch {
                self.error = error.localizedDescription
            }
        }
    }
}

struct LibraryPage: View {
    @ObservedObject var portal: PortalStore
    @ObservedObject var machines: MachineStore
    @State private var kind = "skill"
    @State private var query = ""
    @State private var open: LibraryItem?
    @State private var selectedIDs: Set<String> = []
    @State private var sharing = false

    private let supportedAgents = ["Codex", "DuCX", "Claude Code", "AGY", "Comate"]

    var body: some View {
        PageScroll(title: "技能与 Agent", trailing: portal.library.map { "资源库 v\($0.version)" }) {
            if let e = portal.error { Text(e).font(.system(size: 12)).foregroundStyle(Theme.bad) }

            HStack(spacing: 8) {
                Image(systemName: "sparkles.rectangle.stack")
                    .font(.system(size: 12))
                    .foregroundStyle(Theme.accent)
                Text("支持同步")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
                ForEach(supportedAgents, id: \.self) { agent in
                    Badge(text: agent, color: Theme.slate)
                }
                Spacer()
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .cardSurface(radius: 10)

            if let lib = portal.library {
                let count = { (k: String) in lib.items.filter { $0.type == k }.count }
                HStack(spacing: 10) {
                    Picker("", selection: $kind) {
                        Text("Skills \(count("skill"))").tag("skill")
                        Text("Agents \(count("agent"))").tag("agent")
                    }
                    .pickerStyle(.segmented).labelsHidden().frame(width: 220)
                    SearchField(placeholder: "搜索", text: $query).frame(maxWidth: 260)
                    if !selectedIDs.isEmpty {
                        Text("已选 \(selectedIDs.count) 项").font(.system(size: 11)).foregroundStyle(.secondary)
                        if portal.teams.contains(where: \.canPublish) {
                            Button("共享到团队…") { sharing = true }
                                .modifier(PrimaryButton())
                        }
                        Button("清除") { selectedIDs.removeAll() }
                            .buttonStyle(.borderless)
                    }
                    Spacer()
                }
                let q = query.lowercased()
                let items = lib.items.filter { $0.type == kind && (q.isEmpty || ($0.name + " " + $0.description).lowercased().contains(q)) }
                Panel {
                    if items.isEmpty {
                        Text("这里还没有内容").font(.system(size: 12)).foregroundStyle(.tertiary)
                    } else {
                        VStack(spacing: 0) {
                            ForEach(Array(items.enumerated()), id: \.element.id) { i, x in
                                if i > 0 { Divider().opacity(0.5) }
                                HStack(spacing: 8) {
                                    Toggle("", isOn: Binding(
                                        get: { selectedIDs.contains(x.id) },
                                        set: { on in
                                            if on { selectedIDs.insert(x.id) } else { selectedIDs.remove(x.id) }
                                        }))
                                    .labelsHidden()
                                    .toggleStyle(.checkbox)
                                    Button { open = x } label: { itemRow(x) }
                                        .buttonStyle(ListRowStyle())
                                        .help("查看 \(x.name)")
                                }
                            }
                        }
                    }
                }
                Text("按最近 30 天的使用次数排序（所有机器）。可勾选多个 skill 或 agent 一次共享到团队，点一项查看内容、设为常驻或查看团队调用统计。")
                    .font(.system(size: 11)).foregroundStyle(.tertiary)
            } else if portal.error == nil {
                HStack { Spacer(); ProgressView(); Spacer() }.padding(.top, 60)
            }
        }
        .sheet(item: $open) { x in LibraryDetailSheet(portal: portal, item: x) { open = nil }.toastHost() }
        .sheet(isPresented: $sharing) {
            let selected = portal.library?.items.filter { selectedIDs.contains($0.id) } ?? []
            ShareSheet(portal: portal, items: selected) {
                sharing = false
                selectedIDs.removeAll()
            }
            .toastHost()
        }
    }

    private func itemRow(_ x: LibraryItem) -> some View {
        let teams = portal.teams.filter { t in t.packages.contains { $0.type == x.type && $0.name == x.name } }.map(\.name)
        let resident = x.type == "skill" && portal.residentNames.contains(x.name)
        return HStack(alignment: .top, spacing: 10) {
            Image(systemName: x.type == "agent" ? "sparkles" : "books.vertical").foregroundStyle(Theme.accent).frame(width: 20).padding(.top, 2)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(x.name).font(.system(size: 13, weight: .medium))
                    if resident || x.resident == true { Badge(text: "常驻", color: Theme.blue) }
                    ForEach(teams, id: \.self) { Badge(text: $0, color: Theme.slate) }
                }
                if !x.description.isEmpty {
                    Text(x.description).font(.system(size: 11)).foregroundStyle(.secondary).lineLimit(2)
                }
            }
            Spacer(minLength: 8)
            VStack(alignment: .trailing, spacing: 2) {
                Text("\(x.uses) 次").font(.system(size: 11)).foregroundStyle(.secondary)
                Text(Fmt.bytes(x.size)).font(.system(size: 10)).foregroundStyle(.tertiary)
            }
            Image(systemName: "chevron.right").font(.system(size: 10, weight: .semibold)).foregroundStyle(.quaternary).padding(.top, 4)
        }
        .padding(.vertical, 8)
    }
}
