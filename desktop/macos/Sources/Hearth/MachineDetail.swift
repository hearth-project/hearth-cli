import SwiftUI

struct MachineDetail: View {
    let machine: Machine
    let info: Device?
    let rename: (String) async throws -> Void
    let updateTags: ([String]) async throws -> Void
    let remove: () -> Void

    @State private var editing = false
    @State private var draft = ""
    @State private var saving = false
    @State private var editError: String?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 24) {
                header
                if !machine.isThis {
                    Button("移除这台机器…", role: .destructive, action: remove)
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
                GroupBox {
                    property("主机名", machine.name)
                    if let ip = info?.ip ?? machine.ip { Divider(); property("IP 地址", ip) }
                    if !machine.isThis, let ssh = Words.ssh(machine) { Divider(); property("SSH 连接", ssh) }
                    if let version = machine.version { Divider(); property("Hearth 版本", version) }
                    if let joined = info?.created_at, joined > 0 {
                        Divider()
                        property("加入日期", Date(timeIntervalSince1970: TimeInterval(joined)).formatted(date: .abbreviated, time: .omitted))
                    }
                    if !machine.tagList.isEmpty { Divider(); property("标签", machine.tagList.joined(separator: " · ")) }
                } label: { sectionTitle("设备信息") }

                if machine.online, let r = machine.resources, Words.resources(r) != nil {
                    VStack(alignment: .leading, spacing: 8) {
                        sectionTitle("资源")
                        LazyVGrid(columns: [GridItem(.adaptive(minimum: 215), spacing: 10)], spacing: 10) {
                            if let cores = r.cpu_cores, cores > 0 { metric("处理器", "\(cores) 核") }
                            if let load = r.load1 { metric("一分钟平均负载", load.formatted(.number.precision(.fractionLength(1)))) }
                            if let total = r.mem_total_mb, total > 0 {
                                let available = r.mem_avail_mb.map { "  ·  可用 " + memory($0) } ?? ""
                                metric("内存", memory(total) + available)
                            }
                            if let free = r.disk_free_gb { metric("可用磁盘", "\(free.formatted(.number.precision(.fractionLength(0)))) GB") }
                            ForEach(r.gpus ?? [], id: \.index) { gpu in
                                metric(gpu.name ?? "GPU \(gpu.index)", "\(gpu.util_pct)%  ·  \(memory(Int64(gpu.mem_used_mb))) / \(memory(Int64(gpu.mem_total_mb)))")
                            }
                        }
                    }
                }

                if !orderedTools.isEmpty {
                    GroupBox {
                        ForEach(Array(orderedTools.enumerated()), id: \.element.name) { idx, item in
                            if idx > 0 { Divider() }
                            HStack {
                                property(item.name, item.tool.installed ? item.tool.version ?? "已安装" : "未安装")
                                if let cmd = Actions.toolInstallCommands[item.name] {
                                    Button { copy(cmd, message: "已复制 \(item.name) 安装命令") } label: { Image(systemName: "doc.on.doc") }
                                        .buttonStyle(.borderless)
                                        .accessibilityLabel("复制 \(item.name) 安装命令")
                                        .help("点击复制 \(item.name) 安装命令\n\(cmd)")
                                }
                            }
                        }
                    } label: { sectionTitle("开发工具") }
                }
                if !machine.problems.isEmpty {
                    GroupBox {
                        ForEach(machine.problems, id: \.self) { problem in
                            Label(Words.problem(problem), systemImage: "exclamationmark.circle")
                                .frame(maxWidth: .infinity, alignment: .leading).padding(8)
                        }
                    } label: { sectionTitle("需要关注") }
                }
            }
            .frame(maxWidth: 760).padding(32).frame(maxWidth: .infinity)
        }
        .sheet(isPresented: $editing) { editor }
    }

    private static let toolOrder = ["ducc", "ducx", "agy"]

    private var orderedTools: [(name: String, tool: ToolProbe)] {
        guard let tools = machine.tools else { return [] }
        var out: [(String, ToolProbe)] = []
        var seen: Set<String> = []
        for name in Self.toolOrder {
            if let tool = tools[name] {
                out.append((name, tool))
                seen.insert(name)
            }
        }
        for name in tools.keys.sorted() where !seen.contains(name) {
            if let tool = tools[name] {
                out.append((name, tool))
            }
        }
        return out
    }

    private var header: some View {
        VStack(spacing: 10) {
            Image(systemName: machine.os == "darwin" ? "laptopcomputer" : "server.rack")
                .font(.system(size: 48, weight: .light)).foregroundStyle(.secondary)
                .accessibilityHidden(true)
            Text(machine.title).font(.largeTitle.bold()).multilineTextAlignment(.center).textSelection(.enabled)
            HStack(spacing: 7) {
                Circle().fill(machine.online ? Theme.ok : Theme.idle).frame(width: 7, height: 7)
                Text([machine.isThis ? "本机" : "", machine.online ? "在线" : "离线 · " + Words.ago(machine.last_seen), Words.facts(machine)]
                    .filter { !$0.isEmpty }.joined(separator: "  ·  "))
            }
            .foregroundStyle(.secondary)
            HStack {
                if machine.online && !machine.isThis {
                    Button("打开 SSH") { Toasts.shared.show(Actions.openSSHInTerminal(machine.host), error: false) }
                        .buttonStyle(.borderedProminent)
                }
                Button("编辑…") { draft = machine.alias ?? ""; editError = nil; editing = true }
                Menu {
                    Button("复制机器名") { copy(machine.host, message: "已复制机器名") }
                    if !machine.isThis && machine.online {
                        Button("复制 SSH 命令") { copy("ssh " + machine.host, message: "已复制 SSH 命令") }
                    }
                } label: { Image(systemName: "ellipsis") }
                    .menuStyle(.borderlessButton).fixedSize().accessibilityLabel("更多操作")
            }
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity).padding(.vertical, 8)
    }

    private var editor: some View {
        VStack(alignment: .leading, spacing: 18) {
            Text("编辑机器").font(.title2.bold())
            if machine.online {
                TextField("名称", text: $draft, prompt: Text(machine.name)).textFieldStyle(.roundedBorder)
            }
            TagEditorRow(tags: machine.tagList, onSave: updateTags, say: { Toasts.shared.show($0, error: false) })
            if let editError { Text(editError).foregroundStyle(.red) }
            HStack {
                Spacer()
                Button("完成") {
                    let name = draft.trimmingCharacters(in: .whitespacesAndNewlines)
                    guard machine.online, name != (machine.alias ?? "") else { editing = false; return }
                    saving = true
                    Task {
                        defer { saving = false }
                        do { try await rename(name); editing = false }
                        catch { editError = error.localizedDescription }
                    }
                }
                .keyboardShortcut(.defaultAction)
                Button("关闭") { editing = false }.keyboardShortcut(.cancelAction)
            }
        }
        .padding(24).frame(width: 440).disabled(saving).interactiveDismissDisabled(saving)
    }

    private func sectionTitle(_ title: String) -> some View {
        Text(title).font(.headline).padding(.bottom, 4)
    }

    private func property(_ label: String, _ value: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 16) {
            Text(label).foregroundStyle(.secondary)
            Spacer(minLength: 8)
            Text(value).textSelection(.enabled).multilineTextAlignment(.trailing)
        }
        .padding(.horizontal, 10).padding(.vertical, 7)
    }

    private func metric(_ label: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            Text(label).font(.callout).foregroundStyle(.secondary)
            Text(value).font(.headline).monospacedDigit().textSelection(.enabled)
        }
        .padding(14)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        .background(Theme.surfaceMuted, in: RoundedRectangle(cornerRadius: 9))
    }

    private func memory(_ mb: Int64) -> String {
        let gb = Double(mb) / 1024
        return gb.formatted(.number.precision(.fractionLength(0...1))) + " GB"
    }

    private func copy(_ value: String, message: String) {
        Actions.copy(value)
        Toasts.shared.show(message, error: false)
    }
}
