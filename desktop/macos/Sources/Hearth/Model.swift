import AppKit
import Foundation

// The data `hearth machine list --json` prints (cmd/hearth/machine.go).
struct MachineList: Decodable {
    let server: String
    let email: String
    let machines: [Machine]
    let displayOrder: [Int]
    let onlineCount: Int
    let attentionCount: Int
    let failingCount: Int
    let warningCount: Int
    let allTags: [String]
    let tagCounts: [String: Int]

    private enum CodingKeys: String, CodingKey { case server, email, machines }

    init(server: String, email: String, machines rows: [Machine]) {
        self.server = server
        self.email = email
        machines = rows
        displayOrder = rows.indices.sorted { left, right in
            let a = rows[left], b = rows[right]
            if a.online != b.online { return a.online }
            if a.isThis != b.isThis { return a.isThis }
            if a.envSortRank != b.envSortRank { return a.envSortRank < b.envSortRank }
            return a.title.localizedStandardCompare(b.title) == .orderedAscending
        }
        onlineCount = rows.lazy.filter(\.online).count
        attentionCount = rows.lazy.filter(\.needsAttention).count
        failingCount = rows.lazy.filter(\.failing).count
        warningCount = rows.lazy.filter(\.warning).count
        var counts = [String: Int]()
        for machine in rows {
            for tag in Set(machine.tagList) where !tag.isEmpty {
                counts[tag, default: 0] += 1
            }
        }
        tagCounts = counts
        allTags = counts.keys.sorted()
    }

    init(from decoder: Decoder) throws {
        let data = try decoder.container(keyedBy: CodingKeys.self)
        let server = try data.decode(String.self, forKey: .server)
        let email = try data.decode(String.self, forKey: .email)
        let rows = try data.decode([Machine].self, forKey: .machines)
        self.init(server: server, email: email, machines: rows)
    }

    func updatingTags(for machineID: String, to tags: [String]) -> MachineList {
        let rows = machines.map { machine -> Machine in
            guard machine.id == machineID else { return machine }
            var updated = machine
            updated.tags = tags.isEmpty ? nil : tags
            return updated
        }
        return MachineList(server: server, email: email, machines: rows)
    }

    static func load() async throws -> MachineList {
        let data = try await HearthCLI.run(["machine", "list", "--json"], probeRoutes: true)
        return try JSONDecoder().decode(MachineList.self, from: data)
    }
}

enum MachineTag {
    static func parse(_ raw: String) throws -> [String] {
        let parts = raw
            .split(whereSeparator: { $0 == "," || $0 == "，" || $0.isWhitespace })
            .map { part -> String in
                var s = part.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
                while s.hasPrefix("#") { s.removeFirst() }
                return s
            }
            .filter { !$0.isEmpty }
        var seen = Set<String>()
        var out: [String] = []
        for tag in parts {
            if tag.range(of: #"^[a-z0-9][a-z0-9._:-]{0,63}$"#, options: .regularExpression) == nil {
                throw HearthCLI.Failure.failed("标签 \"\(tag)\" 格式无效（仅支持小写字母、数字和 . _ : -，不超过 64 个字符）")
            }
            if seen.insert(tag).inserted {
                out.append(tag)
            }
        }
        return out
    }
}

struct Problem: Decodable, Hashable {
    var code: String
    var level: String
    var tool: String?
    var have: String?
    var latest: String?
    var behind: Int?
    var text: String
}

struct GPUMetric: Decodable, Hashable {
    var index: Int
    var name: String?
    var util_pct: Int
    var mem_used_mb: Int
    var mem_total_mb: Int
}

struct MachineResources: Decodable, Hashable {
    var cpu_cores: Int?
    var load1: Double?
    var mem_total_mb: Int64?
    var mem_avail_mb: Int64?
    var disk_free_gb: Double?
    var gpus: [GPUMetric]?
}

struct ToolProbe: Decodable, Hashable {
    var installed: Bool
    var version: String?
    var path: String?
}

struct Machine: Decodable, Identifiable, Hashable {
    var id: String
    var name: String
    var alias: String?
    var label: String
    var host: String
    var this: Bool?
    var status: String
    var online: Bool
    var last_seen: Int64
    var ip: String?
    var os: String?
    var arch: String?
    var gpu: String?
    var tags: [String]?
    var resources: MachineResources?
    var tools: [String: ToolProbe]?
    var version: String?
    var env: String
    var problems: [Problem]
    var ssh: String?
    var ssh_route: String?
    var ssh_addr: String?
    var checked_at: Int64?

    var isThis: Bool { this ?? false }
    var tagList: [String] { tags ?? [] }
    /// The short name shown first: the user's name for it, else the host.
    var title: String { (alias?.isEmpty == false ? alias! : name) }
    var subtitleHost: String? { alias?.isEmpty == false ? name : nil }
    var isRelayed: Bool { !isThis && online && ssh_route == "relay" }
    var failing: Bool { online && env == "error" }
    var warning: Bool { online && env == "warn" }
    var needsAttention: Bool { online && (env == "error" || env == "warn") }
    var envSortRank: Int {
        switch env {
        case "error": return 0
        case "warn": return 1
        case "ok": return 2
        default: return 3
        }
    }
}

/// What `hearth machine install-command --json` prints.
struct InstallCommand: Decodable {
    var command: String
    var one_time: Bool
}

struct AppUpdateInfo: Decodable {
    var installed: Bool
    var current_version: String?
    var latest_version: String?
    var automatic: Bool?
    var available: Bool
    var sha256: String?
}

/// The CLI the app talks to. A Finder-started app has a minimal PATH, so the
/// usual install locations are tried first.
enum HearthCLI {
    static var binary: String? {
        if let p = ProcessInfo.processInfo.environment["HEARTH_CLI"], FileManager.default.isExecutableFile(atPath: p) {
            return p
        }
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        let candidates = [home + "/.local/bin/hearth", "/usr/local/bin/hearth", "/opt/homebrew/bin/hearth", home + "/bin/hearth"]
        return candidates.first { FileManager.default.isExecutableFile(atPath: $0) }
    }

    enum Failure: LocalizedError {
        case notInstalled
        case tooOld
        case loginExpired
        case timedOut(Int)
        case failed(String)
        var errorDescription: String? {
            switch self {
            case .notInstalled: return "没有找到 hearth 命令。先在终端安装并登录 Hearth。"
            case .tooOld: return "hearth 命令版本太旧。在终端运行 hearth self-update 后再刷新。"
            case .loginExpired: return "登录已过期或还没有登录，重新登录后才能查看机器。"
            case .timedOut(let s): return "hearth 命令超过 \(s) 秒没有返回，已停止。"
            case .failed(let s): return s
            }
        }
    }

    /// Runs `hearth <args>` and returns its standard output.
    /// Drains stdout and stderr concurrently to avoid pipe-buffer deadlocks.
    static func run(_ args: [String], timeout: TimeInterval = 20, probeRoutes: Bool = false) async throws -> Data {
        guard let bin = binary else { throw Failure.notInstalled }
        return try await withCheckedThrowingContinuation { cont in
            DispatchQueue.global(qos: .userInitiated).async {
                let p = Process()
                p.executableURL = URL(fileURLWithPath: bin)
                p.currentDirectoryURL = FileManager.default.homeDirectoryForCurrentUser
                p.arguments = args
                var env = ProcessInfo.processInfo.environment
                if probeRoutes { env["HEARTH_PROBE_SSH_ROUTES"] = "1" }
                env["HEARTH_NO_WORKSPACE_DISCOVERY"] = "1"
                env["PATH"] = (env["PATH"] ?? "/usr/bin:/bin") + ":" + (bin as NSString).deletingLastPathComponent
                env["NO_COLOR"] = "1"
                p.environment = env
                let out = Pipe(), err = Pipe()
                p.standardOutput = out
                p.standardError = err
                do { try p.run() } catch { cont.resume(throwing: error); return }
                let deadline = DispatchTime.now() + timeout
                let timer = DispatchWorkItem { if p.isRunning { p.terminate() } }
                DispatchQueue.global().asyncAfter(deadline: deadline, execute: timer)

                var outData = Data()
                var errData = Data()
                let group = DispatchGroup()
                group.enter()
                DispatchQueue.global(qos: .userInitiated).async {
                    outData = out.fileHandleForReading.readDataToEndOfFile()
                    group.leave()
                }
                group.enter()
                DispatchQueue.global(qos: .userInitiated).async {
                    errData = err.fileHandleForReading.readDataToEndOfFile()
                    group.leave()
                }
                group.wait()
                p.waitUntilExit()
                timer.cancel()

                if p.terminationReason == .uncaughtSignal, DispatchTime.now() >= deadline {
                    cont.resume(throwing: Failure.timedOut(Int(timeout)))
                    return
                }
                if p.terminationStatus != 0 {
                    var msg = String(data: errData, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                    if msg.hasPrefix("error: ") { msg = String(msg.dropFirst(7)) }
                    if msg.contains("unknown flag: --json") || msg.contains("unknown command") {
                        cont.resume(throwing: Failure.tooOld)
                    } else if msg.contains("server: 401") || msg.contains("not logged in") {
                        cont.resume(throwing: Failure.loginExpired)
                    } else {
                        cont.resume(throwing: Failure.failed(msg.isEmpty ? "hearth 退出码 \(p.terminationStatus)" : msg))
                    }
                    return
                }
                cont.resume(returning: outData)
            }
        }
    }

    /// Calls `hearth app call|admin-call METHOD PATH [JSON-BODY]`.
    static func callConsole(admin: Bool, method: String, path: String, body: [String: Any]? = nil, timeout: TimeInterval = 40) async throws -> Data {
        var args = ["app", admin ? "admin-call" : "call", method, path]
        if let body, let d = try? JSONSerialization.data(withJSONObject: body), let s = String(data: d, encoding: .utf8) {
            args.append(s)
        }
        return try await run(args, timeout: timeout)
    }
}

@MainActor
final class AppUpdateStore: ObservableObject {
    @Published var info: AppUpdateInfo?
    @Published var error: String?
    @Published var updating = false
    private var timer: Timer?
    /// The check in flight: another caller (检查更新 while the periodic check
    /// runs) waits for its answer instead of returning without one.
    private var running: Task<Void, Never>?

    private var checkingAutomatically = false

    private func automaticUpdate() async {
        guard !checkingAutomatically, !updating else { return }
        checkingAutomatically = true
        defer { checkingAutomatically = false }
        await check()
        guard info?.automatic == true, info?.available == true, let digest = info?.sha256 else { return }
        do {
            let data = try await HearthCLI.run(["app", "update", "--prepare-auto", "--current-version", currentVersion], timeout: 10 * 60)
            let stage = try JSONDecoder().decode(String.self, from: data)
            guard !stage.isEmpty else { return }
            let path = URL(fileURLWithPath: stage).standardizedFileURL
            let userApps = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Applications").standardizedFileURL.path
            let allowedParents: Set<String> = [userApps, "/Applications"]
            guard path.lastPathComponent.hasPrefix(".hearth-app-"),
                  allowedParents.contains(path.deletingLastPathComponent().path) else { return }
            // The CLI owns the stage after activation, including any rollback copy.
            var applying = false
            defer { if !applying { try? FileManager.default.removeItem(at: path) } }
            var lastCheck = Date.distantPast
            while true {
                if Date().timeIntervalSince(lastCheck) >= 60 {
                    await check()
                    guard info?.automatic == true, info?.available == true, info?.sha256 == digest, error == nil else { return }
                    lastCheck = Date()
                }
                if !updating && !NSApp.windows.contains(where: { $0.isVisible && ($0.canBecomeKey || $0.canBecomeMain) }) { break }
                try await Task.sleep(nanoseconds: 5_000_000_000)
            }
            updating = true
            defer { updating = false }
            applying = true
            _ = try await HearthCLI.run(["app", "update", "--apply-prepared", stage], timeout: 60)
        } catch {
            self.error = error.localizedDescription
        }
    }

    init(start: Bool = true) {
        if start {
            Task { await automaticUpdate() }
            timer = Timer.scheduledTimer(withTimeInterval: 30 * 60, repeats: true) { [weak self] _ in
                Task { await self?.automaticUpdate() }
            }
        }
    }

    var currentVersion: String {
        (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String) ?? ""
    }

    var latestVersion: String {
        info?.latest_version ?? ""
    }

    func check() async {
        if updating { return }
        if let running {
            await running.value
            return
        }
        let t = Task { await ask() }
        running = t
        await t.value
        running = nil
    }

    private func ask() async {
        do {
            let data = try await HearthCLI.run([
                "app", "update", "--check", "--json",
                "--current-version", currentVersion
            ], timeout: 30)
            info = try JSONDecoder().decode(AppUpdateInfo.self, from: data)
            error = nil
        } catch let failure {
            error = failure.localizedDescription
        }
    }

    func install() async {
        if info?.available != true {
            await check()
        }
        guard !updating, info?.available == true else { return }
        updating = true
        defer { updating = false }
        do {
            _ = try await HearthCLI.run([
                "app", "update", "--yes",
                "--current-version", currentVersion
            ], timeout: 10 * 60)
            error = nil
        } catch let failure {
            // The updater terminates this app after the new bundle is ready.
            // If it returns, surface the failure and keep the old app running.
            error = failure.localizedDescription
        }
    }
}

@MainActor
final class MachineStore: ObservableObject {
    @Published var list: MachineList?
    @Published var error: String?
    @Published var loading = false
    @Published var updated: Date?
    /// The login on this Mac is gone or expired: nothing is listed until it
    /// is renewed.
    @Published var loginExpired = false
    private var timer: Timer?
    /// The clock the 12-hour cutoff is measured against. Fixtures use the
    /// newest last_seen in the file so snapshots do not change with the date.
    private var now: () -> Date = Date.init

    /// Machines offline for longer than this are left out of the menu; the
    /// console still lists them.
    static let staleAfter: TimeInterval = 12 * 3600

    init(fixture: MachineList? = nil) {
        if let f = fixture {
            list = f
            let newest = f.machines.map(\.last_seen).max() ?? 0
            let refDate = newest > 0 ? Date(timeIntervalSince1970: TimeInterval(newest)) : Date()
            updated = refDate
            now = { refDate }
            return
        }
        Task { await refresh() }
        timer = Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in
            Task { await self?.refresh() }
        }
    }

    /// Machines shown in the menu: online ones, this machine, and machines
    /// seen within the last 12 hours.
    var machines: [Machine] {
        let cutoff = now().timeIntervalSince1970 - Self.staleAfter
        guard let list else { return [] }
        return list.displayOrder.compactMap { index in
            let m = list.machines[index]
            return m.online || m.isThis || TimeInterval(m.last_seen) >= cutoff ? m : nil
        }
    }
    var hiddenCount: Int {
        let cutoff = now().timeIntervalSince1970 - Self.staleAfter
        return list?.machines.lazy.filter { !$0.online && !$0.isThis && TimeInterval($0.last_seen) < cutoff }.count ?? 0
    }
    var onlineCount: Int { list?.onlineCount ?? 0 }
    var attentionCount: Int { list?.attentionCount ?? 0 }
    var failingCount: Int { list?.failingCount ?? 0 }
    var warningCount: Int { list?.warningCount ?? 0 }
    var hasError: Bool { failingCount > 0 }
    var hasWarning: Bool { warningCount > 0 || error != nil || loginExpired }
    var allTags: [String] { list?.allTags ?? [] }
    @Published var syncing = false
    private var runningRefresh: Task<Void, Never>?
    private var mutationVersion = 0
    private var supportsTagNoPush = true
    private var tagPushTask: Task<Void, Never>?
    private var tagPushPending = false

    func refresh() async {
        if let runningRefresh {
            await runningRefresh.value
            return
        }
        let task = Task { await reload() }
        runningRefresh = task
        await task.value
        runningRefresh = nil
    }

    private func reload() async {
        loading = true
        defer { loading = false }
        for _ in 0..<2 {
            let version = mutationVersion
            do {
                let loaded = try await MachineList.load()
                if mutationVersion != version { continue }
                list = loaded
                error = nil
                loginExpired = false
                updated = Date()
            } catch {
                if mutationVersion != version { continue }
                if case HearthCLI.Failure.loginExpired = error {
                    // Do not keep showing the last list as if it were current.
                    loginExpired = true
                    list = nil
                    self.error = nil
                } else {
                    self.error = error.localizedDescription
                }
            }
            return
        }
    }

    /// After "重新登录" opened Terminal: checks every few seconds until the
    /// login works again (at most 10 minutes).
    func waitForLogin() async {
        for _ in 0..<200 where loginExpired {
            try? await Task.sleep(nanoseconds: 3_000_000_000)
            await refresh()
        }
    }

    /// Copies the command that adds a machine (one-time, 30 minutes) without
    /// showing it; returns what to tell the user.
    func copyInstallCommand() async throws -> String {
        let data = try await HearthCLI.run(["machine", "install-command", "--json"], timeout: 30)
        let command = try JSONDecoder().decode(InstallCommand.self, from: data)
        guard !command.command.isEmpty, Actions.copy(command.command) else {
            throw HearthCLI.Failure.failed("未能复制接入命令，请重试。")
        }
        return command.one_time ? "已复制，请在新机器的终端运行。30 分钟内可用一次。" : "已复制，请在新机器的终端运行并输入主密码。"
    }

    /// Names a machine (`hearth device rename <id> <name>`; "" clears it),
    /// then reloads the list.
    func rename(_ m: Machine, to name: String) async throws {
        _ = try await HearthCLI.run(["device", "rename", m.id, name])
        mutationVersion += 1
        await refresh()
    }

    /// Replaces the synced tags on a machine (`hearth machine tag --set|--clear`).
    /// Saves locally with `--no-push` when supported so the UI updates immediately,
    /// then coalesces library upload in the background instead of blocking on a
    /// full library bundle push or SSH route probe.
    func setTags(_ m: Machine, tags: [String]) async throws {
        let cleaned = Array(Set(tags.map { $0.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }.filter { !$0.isEmpty })).sorted()
        let baseArgs = cleaned.isEmpty
            ? ["machine", "tag", "--clear", "--", m.id]
            : ["machine", "tag", "--set", "--", m.id] + cleaned
        var usedNoPush = false
        if supportsTagNoPush {
            let fastArgs = ["machine", "tag", "--no-push"] + Array(baseArgs.dropFirst(2))
            do {
                _ = try await HearthCLI.run(fastArgs, timeout: 20)
                usedNoPush = true
            } catch let HearthCLI.Failure.failed(msg) where msg.contains("unknown flag: --no-push") {
                supportsTagNoPush = false
            }
        }
        if !usedNoPush {
            // Older CLIs push the entire library synchronously; allow enough
            // time for large libraries and conflict merges without SIGTERMing
            // mid-merge.
            _ = try await HearthCLI.run(baseArgs, timeout: 120)
        }
        mutationVersion += 1
        if let list {
            self.list = list.updatingTags(for: m.id, to: cleaned)
        } else {
            await refresh()
        }
        if usedNoPush {
            scheduleTagPush()
        }
    }

    private func scheduleTagPush() {
        tagPushPending = true
        guard tagPushTask == nil else { return }
        tagPushTask = Task { [weak self] in
            while let self, self.tagPushPending {
                self.tagPushPending = false
                try? await Task.sleep(nanoseconds: 1_500_000_000)
                if self.tagPushPending { continue }
                _ = try? await HearthCLI.run(["lib", "push"], timeout: 120)
            }
            self?.tagPushTask = nil
        }
    }

    /// Syncs local skills, agents and config, then refreshes machines even if sync fails.
    func syncNow() async -> (ok: Bool, message: String) {
        if syncing || loading { return (false, "正在同步与刷新…") }
        syncing = true
        defer { syncing = false }
        var syncError: String?
        do {
            _ = try await HearthCLI.run(["lib", "pull"], timeout: 60)
        } catch {
            syncError = error.localizedDescription
        }
        await refresh()
        if let syncError { return (false, "同步失败：" + syncError) }
        if loginExpired { return (false, "同步完成，登录已过期，请重新登录") }
        if let error { return (false, "同步完成，刷新失败：" + error) }
        return (true, "本机技能与配置已同步，机器状态已刷新")
    }
}
