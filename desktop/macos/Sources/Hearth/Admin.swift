import Foundation

// What `hearth app admin-data --json` prints (cmd/hearth/app.go,
// internal/client/portal.go): the administration pages' documents. Actions go
// through `hearth app admin-call METHOD PATH [BODY]`. Only admin accounts can
// read or call any of it; the server enforces that.

struct AdminReply: Decodable {
    var docs: Docs
    var errors: [String: String]?

    struct Docs: Decodable {
        var overview: AdminOverview?
        var users: [AdminUser]?
        var invites: [AdminInvite]?
        var teams: [AdminTeam]?
        var settings: AdminSettings?
        var audit: [AuditEntry]?
    }
}

struct AdminStats: Decodable {
    var Users: Int?
    var DisabledUsers: Int?
    var ActiveUsers30d: Int?
    var Devices: Int?
    var LibraryBytes: Int64?
    var Teams: Int?
    var Packages: Int?
    var PackageBytes: Int64?
    var PendingDeletes: Int?
}

struct AdminSeries: Decodable, Hashable {
    var day: String
    var active_users: Int?
    var uploads: Int?
    var bytes: Int64?
    var signups: Int?
}

struct AdminRank: Decodable, Hashable {
    var name: String
    var count: Int
    var users: Int?
}

struct AdminVersion: Decodable, Hashable {
    var name: String
    var count: Int
}

struct AdminDevice: Decodable, Hashable, Identifiable {
    var name: String
    var ip: String?
    var email: String?
    var version: String?
    var last_seen: Int64?
    var online: Bool?
    var id: String { (email ?? "") + "/" + name }
}

struct AdminOverview: Decodable {
    var stats: AdminStats
    var pending_users: Int?
    var online_devices: Int?
    var served_version: String?
    var started_at: Int64?
    var series: [AdminSeries]?
    var top_skills: [AdminRank]?
    var top_agents: [AdminRank]?
    var client_versions: [AdminVersion]?
    var team_skills: Int?
    var team_agents: Int?
}

struct AdminUser: Decodable, Hashable, Identifiable {
    var email: String
    var status: String
    var created_at: String?
    var last_seen: String?
    var devices: Int?
    var quota_bytes: Int64?
    var quota_source: String?
    var used_bytes: Int64?
    var admin: Bool?
    var online: [AdminDevice]?
    var id: String { email }
}

struct AdminInvite: Decodable, Hashable, Identifiable {
    var id: String
    var created_at: String?
    var expires_at: String?
    var used_by: String?
}

struct AdminTeam: Decodable, Hashable, Identifiable {
    var name: String
    var created_at: Int64?
    var members: Int?
    var owners: [String]?
    var skills: Int?
    var agents: Int?
    var bytes: Int64?
    var id: String { name }
}

struct AdminSettings: Decodable, Equatable {
    var registration: String
    var default_quota: Int64
    var client_auto_update: Bool
}

struct AuditEntry: Decodable, Hashable, Identifiable {
    var at: Int64
    var actor: String?
    var action: String
    var target: String?
    var detail: String?
    var id: String { "\(at)/\(actor ?? "")/\(action)/\(target ?? "")/\(detail ?? "")" }
}

struct GCResult: Decodable {
    var orphans: Int?
    var orphan_bytes: Int64?
    var orphans_deleted: Int?
}

struct InviteCode: Decodable { var code: String }

struct TeamDetail: Decodable {
    var members: [TeamMember]
}

@MainActor
final class AdminStore: ObservableObject {
    @Published var overview: AdminOverview?
    @Published var users: [AdminUser] = []
    @Published var invites: [AdminInvite] = []
    @Published var teams: [AdminTeam] = []
    @Published var settings: AdminSettings?
    @Published var audit: [AuditEntry] = []
    @Published var error: String?
    @Published var loading = false
    @Published var hasLoaded = false
    @Published var updated: Date?
    /// Last action result or failure, shown once as a toast on the topmost layer.
    /// Set `noticeIsError` before `notice`.
    @Published var notice: String? {
        didSet { if let n = notice { Toasts.shared.show(n, error: noticeIsError) } else { Toasts.shared.hide() } }
    }
    @Published var noticeIsError = false

    init() {}

    init(fixture r: AdminReply) {
        apply(r)
        error = r.errors?.isEmpty == false ? r.errors!.values.sorted().joined(separator: "；") : nil
        hasLoaded = r.docs.overview != nil || r.docs.settings != nil || r.docs.users != nil
            || r.docs.invites != nil || r.docs.teams != nil || r.docs.audit != nil
        if hasLoaded {
            updated = Snapshot.referenceUnix.map { Date(timeIntervalSince1970: TimeInterval($0)) } ?? Date()
        }
    }

    init(failedError: String) {
        error = failedError
        hasLoaded = false
        loading = false
    }

    private func apply(_ r: AdminReply) {
        overview = r.docs.overview
        users = r.docs.users ?? []
        invites = r.docs.invites ?? []
        teams = r.docs.teams ?? []
        settings = r.docs.settings
        audit = r.docs.audit ?? []
    }

    func ensureLoaded() async {
        if !hasLoaded && !loading && error == nil && !Snapshot.active {
            await refresh()
        }
    }

    func refresh() async {
        if loading { return }
        loading = true
        defer { loading = false }
        do {
            let data = try await HearthCLI.run(["app", "admin-data", "--json"], timeout: 40)
            let r = try JSONDecoder().decode(AdminReply.self, from: data)
            apply(r)
            hasLoaded = true
            error = r.errors?.isEmpty == false ? r.errors!.values.sorted().joined(separator: "；") : nil
            updated = Date()
        } catch {
            self.error = error.localizedDescription
        }
    }

    /// One admin request. Returns the reply body, or nil after showing the error.
    @discardableResult
    func call(_ method: String, _ path: String, _ body: [String: Any]? = nil, done: String? = nil, reload: Bool = true) async -> Data? {
        do {
            let out = try await HearthCLI.callConsole(admin: true, method: method, path: path, body: body)
            if let done { noticeIsError = false; notice = done }
            if reload { await refreshQuietly() }
            return out
        } catch {
            noticeIsError = true
            notice = error.localizedDescription
            return nil
        }
    }

    private func refreshQuietly() async {
        loading = false
        await refresh()
    }
}

@MainActor
enum AdminFmt {
    private static let isoFormatter = ISO8601DateFormatter()

    /// "2026-11-05T17:52:53+08:00" -> unix seconds.
    static func unix(_ iso: String?) -> Int64? {
        guard let iso, let d = isoFormatter.date(from: iso) else { return nil }
        return Int64(d.timeIntervalSince1970)
    }
    static func ago(_ iso: String?) -> String {
        guard let u = unix(iso) else { return "从未" }
        return Fmt.ago(u)
    }
    static func day(_ iso: String?) -> String {
        guard let u = unix(iso) else { return "" }
        return Date(timeIntervalSince1970: TimeInterval(u)).formatted(date: .abbreviated, time: .omitted)
    }
    static func when(_ unix: Int64) -> String {
        Date(timeIntervalSince1970: TimeInterval(unix)).formatted(date: .abbreviated, time: .standard)
    }
    static func quota(_ b: Int64?) -> String {
        guard let b else { return "—" }
        return b == 0 ? "不限" : Fmt.bytes(b)
    }
}
