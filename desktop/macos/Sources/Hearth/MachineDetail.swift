import SwiftUI

struct MachineDetail: View {
    let machine: Machine
    let info: Device?
    let rename: (String) async throws -> Void
    let updateTags: ([String]) async throws -> Void
    let remove: () -> Void

    @State private var renaming = false
    @State private var draft = ""
    @State private var saving = false
    @State private var editError: String?
    @State private var addingTag = false
    @State private var tagDraft = ""
    @State private var tagBusy = false
    @State private var copiedName = false
    @State private var copyNameToken = 0
    @FocusState private var renameFocused: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            VStack(alignment: .leading, spacing: 10) {
                header
                if renaming && machine.online {
                    renameBar
                }
                if let editError {
                    InlineBanner(tone: .error, text: editError, dismiss: { self.editError = nil })
                        .padding(.leading, 38)
                }
                tagsBar
            }

            if !machine.problems.isEmpty {
                GroupBox {
                    ForEach(Array(machine.problems.enumerated()), id: \.offset) { idx, problem in
                        if idx > 0 { Divider() }
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            Image(systemName: problem.level == "error" ? "xmark.circle.fill" : "exclamationmark.circle.fill")
                                .foregroundStyle(!machine.online ? Theme.idle : (problem.level == "error" ? Theme.bad : Theme.warn))
                            Text(Words.problem(problem))
                                .font(.callout)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 7)
                    }
                } label: {
                    sectionTitle("需要关注（\(machine.problems.count)）")
                }
            }

            GroupBox {
                property("主机名", machine.name)
                if let alias = machine.alias, !alias.isEmpty { Divider(); property("自定义名称", alias) }
                if let ip = info?.ip ?? machine.ip { Divider(); property("IP 地址", ip) }
                if !machine.isThis, let ssh = Words.ssh(machine) { Divider(); property("SSH 连接", ssh) }
                if let version = machine.version { Divider(); property("Hearth 版本", version) }
                if let joined = info?.created_at, joined > 0 {
                    Divider()
                    property("加入日期", Date(timeIntervalSince1970: TimeInterval(joined)).formatted(date: .abbreviated, time: .omitted))
                }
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
        }
        .padding(16)
        .onChange(of: machine.id) { _ in
            renaming = false
            editError = nil
            addingTag = false
            tagDraft = ""
            copiedName = false
        }
    }

    private static let toolOrder = ["ducc", "agy", "codex", "ducx"]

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
        HStack(spacing: 12) {
            MachineIcon(m: machine)
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 8) {
                    Text(machine.title)
                        .font(.title3.bold())
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .textSelection(.enabled)
                        .help(machine.title)
                    EnvGlyph(m: machine)
                }
                HStack(spacing: 7) {
                    Circle().fill(machine.online ? Theme.ok : Theme.idle).frame(width: 7, height: 7)
                    Text([machine.isThis ? "本机" : "", machine.online ? "在线" : "离线 · " + Words.ago(machine.last_seen), Words.facts(machine)]
                        .filter { !$0.isEmpty }.joined(separator: "  ·  "))
                }
                .font(.callout).foregroundStyle(.secondary)
            }
            Spacer(minLength: 8)
            HStack(spacing: 8) {
                Button(action: copyName) {
                    Label(copiedName ? "已复制" : "复制机器名", systemImage: copiedName ? "checkmark" : "doc.on.doc")
                }
                .modifier(SecondaryButton())
                .help("复制机器名 \(machine.host)，方便直接发给 Agent 指定执行目标")

                if machine.online {
                    Button(renaming ? "收起改名" : "重命名") {
                        if renaming {
                            renaming = false
                            editError = nil
                        } else {
                            draft = machine.alias ?? ""
                            editError = nil
                            renaming = true
                            DispatchQueue.main.async { renameFocused = true }
                        }
                    }
                    .modifier(SecondaryButton())
                }

                if !machine.isThis {
                    OverflowMenuButton(accessibilityLabel: "更多机器操作", helpText: "更多机器操作", size: 28) {
                        if machine.online && machine.ssh != "down" {
                            Button("复制 SSH 命令") { copy("ssh " + machine.host, message: "已复制 SSH 命令") }
                            Divider()
                        }
                        Button("移除机器…", role: .destructive, action: remove)
                    }
                }
            }
        }
        .padding(.trailing, 24)
    }

    private var nameChanged: Bool {
        draft.trimmingCharacters(in: .whitespacesAndNewlines) != (machine.alias ?? "")
    }

    private var renameBar: some View {
        HStack(spacing: 8) {
            Text("新名称")
                .font(.system(size: 12))
                .foregroundStyle(.secondary)
            TextField("留空恢复主机名", text: $draft, prompt: Text(machine.name))
                .textFieldStyle(.roundedBorder)
                .frame(maxWidth: 240)
                .focused($renameFocused)
                .disabled(saving)
                .onSubmit(commitRename)
            Button(saving ? "保存中…" : "保存", action: commitRename)
                .modifier(PrimaryButton())
                .controlSize(.small)
                .disabled(saving || !nameChanged)
            Button("取消") {
                renaming = false
                editError = nil
                draft = machine.alias ?? ""
            }
            .modifier(SecondaryButton())
            .controlSize(.small)
            .disabled(saving)
            Spacer(minLength: 0)
        }
        .padding(.leading, 38)
    }

    private func commitRename() {
        let name = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard machine.online, nameChanged, !saving else { return }
        if let validationError = MachineRow.validateAlias(name) {
            editError = validationError
            return
        }
        saving = true
        editError = nil
        Task {
            defer { saving = false }
            do {
                try await rename(name)
                renaming = false
                Toasts.shared.show(name.isEmpty ? "已恢复为 \(machine.name)" : "已改名为 \(name)", error: false)
            } catch {
                let s = error.localizedDescription
                editError = s.contains("has that name") ? "已有机器叫 \(name)" : s
            }
        }
    }

    private var tagsBar: some View {
        HStack(alignment: .top, spacing: 8) {
            Flow(spacing: 6) {
                ForEach(machine.tagList, id: \.self) { t in
                    HStack(spacing: 4) {
                        Text("#\(t)")
                            .font(.system(size: 11.5, weight: .medium))
                            .lineLimit(1)
                            .truncationMode(.tail)
                        Button { removeTag(t) } label: {
                            Image(systemName: "xmark").font(.system(size: 8.5, weight: .bold))
                        }
                        .buttonStyle(.plain)
                        .foregroundStyle(Theme.blue.opacity(0.75))
                        .disabled(tagBusy)
                        .accessibilityLabel("移除标签 \(t)")
                        .help("移除标签 #\(t)")
                    }
                    .padding(.leading, 8).padding(.trailing, 6).padding(.vertical, 3)
                    .background(Capsule().fill(Theme.blue.opacity(0.12)))
                    .foregroundStyle(Theme.blue)
                    .help("#\(t)")
                }
                if addingTag {
                    HStack(spacing: 6) {
                        TextField("gpu, dev", text: $tagDraft)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(size: 11.5))
                            .controlSize(.small)
                            .frame(width: 130)
                            .disabled(tagBusy)
                            .onSubmit(commitAddTag)
                        Button("添加", action: commitAddTag)
                            .modifier(PrimaryButton())
                            .controlSize(.small)
                            .disabled(tagBusy || tagDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                        Button("取消") { addingTag = false; tagDraft = "" }
                            .buttonStyle(.plain)
                            .font(.system(size: 11.5))
                            .foregroundStyle(.secondary)
                    }
                } else {
                    Button { addingTag = true } label: {
                        HStack(spacing: 3) {
                            Image(systemName: "plus").font(.system(size: 9.5, weight: .bold))
                            Text("添加标签").font(.system(size: 11.5, weight: .medium))
                        }
                        .padding(.horizontal, 8).padding(.vertical, 3)
                        .background(Capsule().fill(Color.primary.opacity(0.06)))
                        .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .disabled(tagBusy)
                    .accessibilityLabel("添加标签")
                }
            }
            if tagBusy { ProgressView().controlSize(.small).scaleEffect(0.7) }
        }
        .padding(.leading, 38)
    }

    private func commitAddTag() {
        guard !tagBusy else { return }
        let added: [String]
        do {
            added = try MachineTag.parse(tagDraft)
        } catch {
            Toasts.shared.show(error.localizedDescription, error: true)
            return
        }
        guard !added.isEmpty else { return }
        let label = added.map { "#\($0)" }.joined(separator: " ")
        saveTags(Array(Set(machine.tagList + added)).sorted(), message: "已添加标签 \(label)", clearDraftOnSuccess: true)
    }

    private func removeTag(_ tag: String) {
        guard !tagBusy else { return }
        saveTags(machine.tagList.filter { $0 != tag }, message: "已移除标签 #\(tag)", clearDraftOnSuccess: false)
    }

    private func saveTags(_ next: [String], message: String, clearDraftOnSuccess: Bool) {
        tagBusy = true
        Task {
            defer { tagBusy = false }
            do {
                try await updateTags(next)
                if clearDraftOnSuccess {
                    tagDraft = ""
                    addingTag = false
                }
                Toasts.shared.show(message, error: false)
            } catch {
                Toasts.shared.show(error.localizedDescription, error: true)
            }
        }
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

    private func copyName() {
        copy(machine.host, message: "已复制机器名 \(machine.host)")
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

    private func copy(_ value: String, message: String) {
        Actions.copy(value)
        Toasts.shared.show(message, error: false)
    }
}
