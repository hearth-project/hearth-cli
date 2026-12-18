import AppKit

/// Native macOS actions for the menu bar and console window.
enum Actions {
    static let githubURL = URL(string: "https://github.com/hearth-project/hearth-cli")!

    /// Official one-line install/upgrade commands for supported CLIs.
    static let toolInstallCommands: [String: String] = [
        "ducc": #"/bin/bash -c "$(curl -fsSL http://baidu-cc-client.bj.bcebos.com/baidu-cc/install.sh)""#,
        "ducx": #"/bin/bash -c "$(curl -fsSL http://baidu-cc-client.bj.bcebos.com/baidu-cx/install.sh)""#,
        "agy": "curl -fsSL https://antigravity.google/cli/install.sh | bash",
    ]

    /// Opens Terminal running `hearth login` only when the local login token
    /// has expired (the master password must never pass through this app).
    static func loginInTerminal(aigate: Bool = false) -> String {
        guard let bin = HearthCLI.binary else { return "没有找到 hearth 命令" }
        let quoted = "'" + bin.replacingOccurrences(of: "'", with: "'\\''") + "'"
        let login = aigate ? "login --aigate" : "login --aigate=false"
        var envFallback = ""
        if aigate {
            for key in ["HEARTH_SERVER", "HEARTH_AIGATE_PATH", "HEARTH_AIGATE_ENV", "HEARTH_AIGATE_DUAL_TICKET"] {
                if let val = ProcessInfo.processInfo.environment[key], !val.isEmpty {
                    let qVal = "'" + val.replacingOccurrences(of: "'", with: "'\\''") + "'"
                    envFallback += "if [ -z \"${\(key):-}\" ]; then export \(key)=\(qVal); fi\n"
                }
            }
        }
        let script = "#!/bin/zsh\nrm -- \"$0\"\nclear\n\(envFallback)\(quoted) \(login)\necho\nread -k 1 '?按任意键关闭…'\nexit\n"
        let url = FileManager.default.temporaryDirectory.appendingPathComponent("hearth-login-\(UUID().uuidString).command")
        do {
            try script.write(to: url, atomically: true, encoding: .utf8)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
        } catch {
            return "打不开终端：\(error.localizedDescription)"
        }
        NSWorkspace.shared.open(url)
        return "已在终端打开 hearth \(login)"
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

    /// Opens macOS Terminal connected to a remote machine via `hearth ssh`
    /// (automatic direct SSH or Hearth relay fallback).
    static func openSSHInTerminal(_ host: String) -> String {
        let qHost = "'" + host.replacingOccurrences(of: "'", with: "'\\''") + "'"
        let cmdLine: String
        if let bin = HearthCLI.binary {
            let qBin = "'" + bin.replacingOccurrences(of: "'", with: "'\\''") + "'"
            cmdLine = "\(qBin) ssh \(qHost)"
        } else {
            cmdLine = "ssh \(qHost)"
        }
        let safe = host.map { ($0.isLetter || $0.isNumber || $0 == "-" || $0 == "_") ? $0 : "_" }
        let script = "#!/bin/zsh\nclear\nexec \(cmdLine)\n"
        let url = FileManager.default.temporaryDirectory.appendingPathComponent("hearth-ssh-\(String(safe)).command")
        do {
            try script.write(to: url, atomically: true, encoding: .utf8)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
        } catch {
            return "打不开终端：\(error.localizedDescription)"
        }
        NSWorkspace.shared.open(url)
        return "已在终端打开 \(host)"
    }

    @discardableResult
    static func copy(_ s: String) -> Bool {
        NSPasteboard.general.clearContents()
        return NSPasteboard.general.setString(s, forType: .string)
    }
}
