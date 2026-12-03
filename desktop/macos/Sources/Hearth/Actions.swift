import AppKit

/// Native macOS actions for the menu bar and console window.
enum Actions {
    static let githubURL = URL(string: "https://github.com/hearth-project/hearth-cli")!

    /// Opens Terminal running `hearth login` only when the local login token
    /// has expired (the master password must never pass through this app).
    static func loginInTerminal() -> String {
        guard let bin = HearthCLI.binary else { return "没有找到 hearth 命令" }
        let quoted = "'" + bin.replacingOccurrences(of: "'", with: "'\\''") + "'"
        let script = "#!/bin/zsh\nclear\n\(quoted) login\necho\nread -k 1 '?按任意键关闭…'\nexit\n"
        let url = FileManager.default.temporaryDirectory.appendingPathComponent("hearth-login.command")
        do {
            try script.write(to: url, atomically: true, encoding: .utf8)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
        } catch {
            return "打不开终端：\(error.localizedDescription)"
        }
        NSWorkspace.shared.open(url)
        return "已在终端打开 hearth login"
    }

    static func showAbout() {
        let version = (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String) ?? "未知版本"
        let alert = NSAlert()
        alert.messageText = "关于 Hearth"
        alert.informativeText = """
        Hearth \(version)

        简洁的多 Agent Skills 管理与多机协作助手。

        • 一览所有机器的在线状态、标签与连接情况
        • 跨机器集中同步 Codex、Claude Code、AGY、Comate 的 Skills 与 Agents
        • 管理个人与团队共享资源库、常驻 Skills 与团队仓库
        """
        alert.alertStyle = .informational
        alert.addButton(withTitle: "好")
        alert.runModal()
    }

    static func openGitHub() {
        NSWorkspace.shared.open(githubURL)
    }

    static func copy(_ s: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
    }
}
