import AppKit
import CoreImage
import Darwin
import SwiftUI

// MARK: - Public Notifications & Models

public extension Notification.Name {
    /// Posted on the main actor the moment silent CLI login (`--ui-stdio`) completes.
    /// `object` is a `QRLoginSuccess` value and `userInfo` contains `"email"`, `"server"`, and `"device_id"`.
    static let hearthDidLoginSuccess = Notification.Name("HearthDidLoginSuccess")
}

/// Payload delivered when silent CLI login completes.
public struct QRLoginSuccess: Equatable, Sendable {
    public let email: String
    public let server: String
    public let deviceID: String

    public init(email: String, server: String, deviceID: String) {
        self.email = email
        self.server = server
        self.deviceID = deviceID
    }
}

/// Active authentication flow presented inside `QRLoginView`.
public enum QRLoginMode: Equatable, Sendable {
    case qr
    case password
}

/// State machine phases for `QRLoginController`.
public enum QRLoginPhase: Equatable {
    case idle
    case loading
    case qrReady(authorizeURL: URL, expiresAt: Date)
    /// Phone scanned the QR code and is awaiting confirmation on mobile.
    case qrScanned(expiresAt: Date, accountHint: String?, message: String?)
    case needPassword(email: String, errorMessage: String?, retriesLeft: Int?)
    case confirmVaultReset(email: String, errorMessage: String?)
    case passwordForm(errorMessage: String?, retriesLeft: Int?)
    case expired(message: String)
    case error(code: String, message: String)
    case succeeded(QRLoginSuccess)
}

// MARK: - CoreImage Crisp QR Generator

public enum QRCodeGenerator {
    private static let ciContext = CIContext(options: [.useSoftwareRenderer: false])

    /// Generates a pixel-aligned monochrome QR code `NSImage` using macOS native CoreImage.
    /// Combine with `.interpolation(.none)` in SwiftUI so module edges remain razor-sharp.
    public static func makeImage(from string: String, targetPixels: Int = 512) -> NSImage? {
        guard let payload = string.data(using: .utf8),
              let filter = CIFilter(name: "CIQRCodeGenerator") else {
            return nil
        }
        filter.setValue(payload, forKey: "inputMessage")
        filter.setValue("M", forKey: "inputCorrectionLevel")
        guard let output = filter.outputImage else { return nil }

        let extent = output.extent.integral
        let moduleWidth = Int(extent.width)
        let moduleHeight = Int(extent.height)
        guard moduleWidth > 0, moduleHeight > 0,
              let baseCG = ciContext.createCGImage(output, from: extent) else {
            return nil
        }

        // Upscale by an exact integer factor using nearest-neighbor sampling so
        // every QR module aligns to exact device pixels with zero anti-aliasing blur.
        let scale = max(1, (targetPixels + max(moduleWidth, moduleHeight) - 1) / max(moduleWidth, moduleHeight))
        let outW = moduleWidth * scale
        let outH = moduleHeight * scale

        guard let colorSpace = CGColorSpace(name: CGColorSpace.sRGB),
              let ctx = CGContext(
                  data: nil,
                  width: outW,
                  height: outH,
                  bitsPerComponent: 8,
                  bytesPerRow: 0,
                  space: colorSpace,
                  bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
              ) else {
            return NSImage(cgImage: baseCG, size: NSSize(width: moduleWidth, height: moduleHeight))
        }

        ctx.setShouldAntialias(false)
        ctx.interpolationQuality = .none
        ctx.draw(baseCG, in: CGRect(x: 0, y: 0, width: outW, height: outH))
        guard let sharpCG = ctx.makeImage() else {
            return NSImage(cgImage: baseCG, size: NSSize(width: moduleWidth, height: moduleHeight))
        }
        return NSImage(cgImage: sharpCG, size: NSSize(width: outW, height: outH))
    }
}

// MARK: - Silent Process Login State Machine

@MainActor
public final class QRLoginController: ObservableObject {
    @Published public private(set) var mode: QRLoginMode = .qr
    @Published public private(set) var phase: QRLoginPhase = .idle
    @Published public private(set) var qrImage: NSImage?
    @Published public private(set) var authorizeURL: URL?
    @Published public private(set) var remainingSeconds: Int = 0
    @Published public private(set) var submittingPassword: Bool = false
    @Published public private(set) var isResettingVault: Bool = false

    /// Optional controller-level callback invoked on login success (in addition to
    /// `Notification.Name.hearthDidLoginSuccess` and `QRLoginView.onLoginSuccess`).
    public var onLoginSuccess: ((QRLoginSuccess) -> Void)?

    private var process: Process?
    private var stdinPipe: Pipe?
    private var stdoutPipe: Pipe?
    private var stderrPipe: Pipe?
    private var sessionID = UUID()
    private var countdownTimer: Timer?
    private var hasEmittedSuccess = false
    private var awaitingBrowserCallback = false
    private var activePasswordEmail: String?
    private var pendingPasswordToSend: String?
    private var terminateObserver: NSObjectProtocol?
    private let isPreview: Bool

    public init() {
        self.isPreview = false
        terminateObserver = NotificationCenter.default.addObserver(
            forName: NSApplication.willTerminateNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.stop()
            }
        }
    }

    private init(
        previewPhase: QRLoginPhase,
        mode: QRLoginMode,
        authorizeURL: String? = nil,
        qrURL: String?,
        remainingSeconds: Int,
        submitting: Bool = false,
        resetting: Bool = false
    ) {
        self.isPreview = true
        self.mode = mode
        self.phase = previewPhase
        self.remainingSeconds = remainingSeconds
        self.submittingPassword = submitting
        self.isResettingVault = resetting
        if let auth = authorizeURL ?? qrURL {
            self.authorizeURL = URL(string: auth)
        }
        if let qrURL {
            self.qrImage = QRCodeGenerator.makeImage(from: qrURL)
        }
    }

    deinit {
        if let token = terminateObserver {
            NotificationCenter.default.removeObserver(token)
        }
        countdownTimer?.invalidate()
        stdoutPipe?.fileHandleForReading.readabilityHandler = nil
        stderrPipe?.fileHandleForReading.readabilityHandler = nil
        if let p = process, p.isRunning {
            p.terminate()
        }
    }

    // MARK: - Public Controls

    /// Starts (or refreshes) silent AIGate QR login via `<hearth-bin> login --aigate --ui-stdio`.
    public func startQRLogin() {
        guard !isPreview else { return }
        teardownProcess()
        mode = .qr
        submittingPassword = false
        isResettingVault = false
        hasEmittedSuccess = false
        awaitingBrowserCallback = false
        activePasswordEmail = nil
        pendingPasswordToSend = nil
        authorizeURL = nil
        remainingSeconds = 0
        phase = .loading
        launchCLI(arguments: ["login", "--aigate", "--ui-stdio"], initialStdinLine: nil)
    }

    /// Convenience alias for `startQRLogin()`.
    public func refreshQR() {
        startQRLogin()
    }

    /// Switches the card in-place to the fallback email + master password form.
    public func switchToPasswordLogin() {
        guard !isPreview else {
            mode = .password
            phase = .passwordForm(errorMessage: nil, retriesLeft: nil)
            return
        }
        teardownProcess()
        mode = .password
        submittingPassword = false
        isResettingVault = false
        awaitingBrowserCallback = false
        activePasswordEmail = nil
        pendingPasswordToSend = nil
        phase = .passwordForm(errorMessage: nil, retriesLeft: nil)
    }

    /// Returns from the password form back to QR login and fetches a fresh QR code.
    public func switchToQRLogin() {
        startQRLogin()
    }

    /// Writes the legacy vault unlock password to the running `--ui-stdio` process stdin.
    public func submitVaultPassword(_ password: String) {
        guard !isPreview else { return }
        guard !password.isEmpty else { return }
        guard case .needPassword(let email, _, let retries) = phase else { return }
        guard let proc = process, proc.isRunning else {
            phase = .error(code: "expired", message: "会话已断开，请刷新二维码重新扫码")
            return
        }
        submittingPassword = true
        phase = .needPassword(email: email, errorMessage: nil, retriesLeft: retries)
        if !writeLineToStdin(password) {
            submittingPassword = false
            phase = .error(code: "process", message: "验证通道已关闭，请刷新二维码重试")
        }
    }

    /// Transitions in-place from legacy vault unlock to the vault reset confirmation
    /// without terminating the running `--ui-stdio` subprocess.
    public func showVaultResetConfirmation() {
        guard case .needPassword(let email, _, _) = phase else { return }
        guard !submittingPassword, !isResettingVault else { return }
        phase = .confirmVaultReset(email: email, errorMessage: nil)
    }

    /// Returns from vault reset confirmation back to legacy password entry,
    /// clearing any stale error while keeping the active `--ui-stdio` subprocess alive.
    public func cancelVaultResetConfirmation() {
        guard case .confirmVaultReset(let email, _) = phase else { return }
        guard !isResettingVault else { return }
        phase = .needPassword(email: email, errorMessage: nil, retriesLeft: nil)
    }

    /// Confirms resetting the legacy encrypted vault by writing `{"action":"reset_vault"}\n`
    /// to the active `--ui-stdio` subprocess stdin.
    public func confirmVaultReset() {
        guard !isPreview else { return }
        guard !isResettingVault, !submittingPassword else { return }
        guard case .confirmVaultReset(let email, _) = phase else { return }
        guard let proc = process, proc.isRunning else {
            phase = .error(code: "expired", message: "会话已断开，请刷新二维码重新扫码")
            return
        }
        isResettingVault = true
        phase = .confirmVaultReset(email: email, errorMessage: nil)
        if !writeLineToStdin(#"{"action":"reset_vault"}"#) {
            isResettingVault = false
            phase = .error(code: "process", message: "验证通道已关闭，请刷新二维码重试")
        }
    }

    /// Submits email + master password silently via `<hearth-bin> login --aigate=false --ui-stdio --email <email>`.
    public func submitPasswordLogin(email: String, password: String) {
        guard !isPreview else { return }
        let trimmedEmail = email.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedEmail.isEmpty else {
            phase = .passwordForm(errorMessage: "请输入邮箱地址", retriesLeft: nil)
            return
        }
        guard !password.isEmpty else {
            phase = .passwordForm(errorMessage: "请输入主密码", retriesLeft: nil)
            return
        }

        mode = .password
        submittingPassword = true
        phase = .passwordForm(errorMessage: nil, retriesLeft: nil)

        // Reuse the live process if it is awaiting another password retry for the same email.
        if let proc = process, proc.isRunning, activePasswordEmail == trimmedEmail {
            if !writeLineToStdin(password) {
                teardownProcess()
                activePasswordEmail = trimmedEmail
                pendingPasswordToSend = password
                launchCLI(
                    arguments: ["login", "--aigate=false", "--ui-stdio", "--email", trimmedEmail],
                    initialStdinLine: password
                )
            }
            return
        }

        teardownProcess()
        hasEmittedSuccess = false
        activePasswordEmail = trimmedEmail
        pendingPasswordToSend = password
        launchCLI(
            arguments: ["login", "--aigate=false", "--ui-stdio", "--email", trimmedEmail],
            initialStdinLine: password
        )
    }

    /// Opens the active authorization URL in the system default browser.
    public func openAuthorizeURLInBrowser() {
        guard let url = authorizeURL else { return }
        if Actions.openURL(url) {
            awaitingBrowserCallback = true
        }
    }

    /// Gracefully stops any background polling subprocess when the hosting view
    /// disappears, unless a password unlock submission or browser OAuth handoff
    /// is currently in flight. Resets phase to `.idle` so the next `onAppear`
    /// automatically fetches a fresh QR code.
    public func suspendIfSafe() {
        guard !isPreview else { return }
        if submittingPassword || isResettingVault || awaitingBrowserCallback { return }
        switch phase {
        case .qrScanned, .succeeded:
            // Keep polling alive if MenuBarExtra popover briefly loses focus while user taps Confirm on phone.
            return
        default:
            break
        }
        teardownProcess()
        authorizeURL = nil
        remainingSeconds = 0
        activePasswordEmail = nil
        pendingPasswordToSend = nil
        phase = .idle
    }

    /// Terminates any background login subprocess and stops countdown timers.
    public func stop() {
        teardownProcess()
        submittingPassword = false
        isResettingVault = false
        awaitingBrowserCallback = false
    }

    // MARK: - Preview Factories

    public static func previewQR(
        url: String = "https://aigate.example.com/oauth2/authorize?client_id=hearth-desktop&state=preview-8f2a9c4d1e7b&redirect_uri=http%3A%2F%2F127.0.0.1%3A41820%2Fcallback",
        qrURL: String = "https://hearth.example.com/q/8f2a9c4d",
        remainingSeconds: Int = 278
    ) -> QRLoginController {
        let parsed = URL(string: url) ?? URL(string: "https://aigate.example.com/oauth2/authorize")!
        return QRLoginController(
            previewPhase: .qrReady(authorizeURL: parsed, expiresAt: Date().addingTimeInterval(TimeInterval(remainingSeconds))),
            mode: .qr,
            authorizeURL: url,
            qrURL: qrURL,
            remainingSeconds: remainingSeconds
        )
    }

    public static func previewScanned(
        url: String = "https://aigate.example.com/oauth2/authorize?client_id=hearth-desktop&state=preview-scanned-9c4d1e7b",
        qrURL: String = "https://hearth.example.com/q/8f2a9c4d",
        accountHint: String? = nil,
        message: String? = nil,
        remainingSeconds: Int = 240
    ) -> QRLoginController {
        QRLoginController(
            previewPhase: .qrScanned(
                expiresAt: Date().addingTimeInterval(TimeInterval(remainingSeconds)),
                accountHint: accountHint,
                message: message
            ),
            mode: .qr,
            authorizeURL: url,
            qrURL: qrURL,
            remainingSeconds: remainingSeconds
        )
    }

    public static func previewExpired(
        url: String = "https://aigate.example.com/oauth2/authorize?client_id=hearth-desktop&state=preview-expired-9c4d1e7b",
        qrURL: String = "https://hearth.example.com/q/8f2a9c4d",
        message: String = "二维码已过期"
    ) -> QRLoginController {
        QRLoginController(
            previewPhase: .expired(message: message),
            mode: .qr,
            authorizeURL: url,
            qrURL: qrURL,
            remainingSeconds: 0
        )
    }

    public static func previewVaultUnlock(
        email: String = "chengyanfu@baidu.com",
        errorMessage: String? = nil,
        retriesLeft: Int? = nil
    ) -> QRLoginController {
        QRLoginController(
            previewPhase: .needPassword(email: email, errorMessage: errorMessage, retriesLeft: retriesLeft),
            mode: .qr,
            qrURL: nil,
            remainingSeconds: 0
        )
    }

    public static func previewVaultResetConfirm(
        email: String = "chengyanfu@baidu.com",
        errorMessage: String? = nil,
        resetting: Bool = false
    ) -> QRLoginController {
        QRLoginController(
            previewPhase: .confirmVaultReset(email: email, errorMessage: errorMessage),
            mode: .qr,
            qrURL: nil,
            remainingSeconds: 0,
            resetting: resetting
        )
    }

    public static func previewPasswordForm(errorMessage: String? = nil) -> QRLoginController {
        QRLoginController(
            previewPhase: .passwordForm(errorMessage: errorMessage, retriesLeft: nil),
            mode: .password,
            qrURL: nil,
            remainingSeconds: 0
        )
    }

    // MARK: - Subprocess Management

    private func launchCLI(arguments: [String], initialStdinLine: String?) {
        guard let bin = HearthCLI.binary else {
            submittingPassword = false
            isResettingVault = false
            if mode == .password {
                phase = .passwordForm(errorMessage: "未找到 hearth 命令，请先安装 CLI", retriesLeft: nil)
            } else {
                phase = .error(code: "not_installed", message: "未找到 hearth 命令")
            }
            return
        }

        let id = UUID()
        sessionID = id

        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: bin)
        proc.currentDirectoryURL = FileManager.default.homeDirectoryForCurrentUser
        proc.arguments = arguments
        proc.environment = Actions.silentLoginEnvironment(forBinary: bin)

        let inPipe = Pipe()
        let outPipe = Pipe()
        let errPipe = Pipe()
        // Prevent SIGPIPE from terminating the app if the CLI exits before stdin is written.
        _ = fcntl(inPipe.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)

        proc.standardInput = inPipe
        proc.standardOutput = outPipe
        proc.standardError = errPipe

        self.process = proc
        self.stdinPipe = inPipe
        self.stdoutPipe = outPipe
        self.stderrPipe = errPipe

        let reader = StreamCollector()
        let outHandle = outPipe.fileHandleForReading
        let errHandle = errPipe.fileHandleForReading

        outHandle.readabilityHandler = { [weak self] handle in
            let chunk = handle.availableData
            if chunk.isEmpty {
                handle.readabilityHandler = nil
                let trailing = reader.flushStdoutRemainder()
                if !trailing.isEmpty {
                    Task { @MainActor [weak self] in
                        self?.handleStdoutLine(trailing, sessionID: id)
                    }
                }
                return
            }
            let lines = reader.appendStdout(chunk)
            if !lines.isEmpty {
                Task { @MainActor [weak self] in
                    for line in lines {
                        self?.handleStdoutLine(line, sessionID: id)
                    }
                }
            }
        }

        errHandle.readabilityHandler = { handle in
            let chunk = handle.availableData
            if chunk.isEmpty {
                handle.readabilityHandler = nil
                return
            }
            reader.appendStderr(chunk)
        }

        proc.terminationHandler = { [weak self] terminated in
            outHandle.readabilityHandler = nil
            errHandle.readabilityHandler = nil
            let remainder = reader.flushStdoutRemainder()
            let errText = reader.stderrString()
            let status = terminated.terminationStatus
            Task { @MainActor [weak self] in
                guard let self else { return }
                if !remainder.isEmpty {
                    self.handleStdoutLine(remainder, sessionID: id)
                }
                self.handleTermination(status: status, stderr: errText, sessionID: id)
            }
        }

        do {
            try proc.run()
        } catch {
            teardownProcess()
            submittingPassword = false
            isResettingVault = false
            let msg = "无法启动登录进程：\(error.localizedDescription)"
            if mode == .password {
                phase = .passwordForm(errorMessage: msg, retriesLeft: nil)
            } else {
                phase = .error(code: "process", message: msg)
            }
            return
        }

        if let line = initialStdinLine {
            pendingPasswordToSend = nil
            _ = writeLineToStdin(line)
        }
    }

    @discardableResult
    private func writeLineToStdin(_ line: String) -> Bool {
        guard let handle = stdinPipe?.fileHandleForWriting,
              let data = (line + "\n").data(using: .utf8) else {
            return false
        }
        do {
            try handle.write(contentsOf: data)
            return true
        } catch {
            return false
        }
    }

    private func teardownProcess() {
        sessionID = UUID()
        countdownTimer?.invalidate()
        countdownTimer = nil

        stdoutPipe?.fileHandleForReading.readabilityHandler = nil
        stderrPipe?.fileHandleForReading.readabilityHandler = nil

        if let p = process {
            p.terminationHandler = nil
            if p.isRunning {
                p.terminate()
            }
        }
        try? stdinPipe?.fileHandleForWriting.close()
        process = nil
        stdinPipe = nil
        stdoutPipe = nil
        stderrPipe = nil
    }

    // MARK: - JSON-stdio Protocol Handling

    private struct UIStdioEvent: Decodable {
        let type: String?
        let event: String?
        let authorize_url: String?
        let qr_url: String?
        let expires_in: Int?
        let email: String?
        let display_name: String?
        let message: String?
        let retries_left: Int?
        let server: String?
        let device_id: String?
        let code: String?

        var kind: String { type ?? event ?? "" }
    }

    private func handleStdoutLine(_ rawLine: String, sessionID id: UUID) {
        guard id == self.sessionID else { return }
        let trimmed = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed.first == "{",
              let data = trimmed.data(using: .utf8),
              let event = try? JSONDecoder().decode(UIStdioEvent.self, from: data) else {
            return
        }

        switch event.kind {
        case "qr":
            guard let rawAuthURL = event.authorize_url?.trimmingCharacters(in: .whitespacesAndNewlines),
                  !rawAuthURL.isEmpty,
                  let url = URL(string: rawAuthURL) else {
                return
            }
            let trimmedQR = event.qr_url?.trimmingCharacters(in: .whitespacesAndNewlines)
            let qrPayload = (trimmedQR?.isEmpty == false) ? trimmedQR! : rawAuthURL
            let expiresIn = max(1, event.expires_in ?? 300)
            let expiresAt = Date().addingTimeInterval(TimeInterval(expiresIn))
            authorizeURL = url
            qrImage = QRCodeGenerator.makeImage(from: qrPayload)
            remainingSeconds = expiresIn
            phase = .qrReady(authorizeURL: url, expiresAt: expiresAt)
            startCountdown(until: expiresAt, sessionID: id)

        case "scanned", "qr_scanned":
            let expiresAt: Date
            if let expiresIn = event.expires_in, expiresIn > 0 {
                expiresAt = Date().addingTimeInterval(TimeInterval(expiresIn))
                remainingSeconds = expiresIn
                startCountdown(until: expiresAt, sessionID: id)
            } else if case .qrReady(_, let existing) = phase {
                expiresAt = existing
            } else if case .qrScanned(let existing, _, _) = phase {
                expiresAt = existing
            } else {
                let fallback = max(1, remainingSeconds > 0 ? remainingSeconds : 180)
                expiresAt = Date().addingTimeInterval(TimeInterval(fallback))
                remainingSeconds = fallback
                startCountdown(until: expiresAt, sessionID: id)
            }
            let accountHint = cleanMessage(event.email) ?? cleanMessage(event.display_name)
            let message = cleanMessage(event.message)
            phase = .qrScanned(expiresAt: expiresAt, accountHint: accountHint, message: message)
            Toasts.announce("已扫码，请在手机完成确认")

        case "need_password":
            awaitingBrowserCallback = false
            if mode == .password {
                // In password-form mode we already sent the initial password (or send now if buffered).
                if let pending = pendingPasswordToSend {
                    pendingPasswordToSend = nil
                    _ = writeLineToStdin(pending)
                }
                return
            }
            countdownTimer?.invalidate()
            countdownTimer = nil
            submittingPassword = false
            isResettingVault = false
            phase = .needPassword(email: event.email ?? "", errorMessage: nil, retriesLeft: nil)

        case "password_error":
            submittingPassword = false
            isResettingVault = false
            if case .confirmVaultReset(let existing, _) = phase {
                let email = existing.isEmpty ? (event.email ?? "") : existing
                let msg = cleanMessage(event.message) ?? "重置失败，请重试"
                phase = .confirmVaultReset(email: email, errorMessage: msg)
            } else if mode == .password {
                let msg = cleanMessage(event.message) ?? "主密码不正确"
                phase = .passwordForm(errorMessage: msg, retriesLeft: event.retries_left)
            } else {
                let msg = cleanMessage(event.message) ?? "主密码不正确"
                let email: String
                if case .needPassword(let existing, _, _) = phase, !existing.isEmpty {
                    email = existing
                } else {
                    email = event.email ?? ""
                }
                phase = .needPassword(email: email, errorMessage: msg, retriesLeft: event.retries_left)
            }

        case "success":
            guard !hasEmittedSuccess else { return }
            hasEmittedSuccess = true
            let info = QRLoginSuccess(
                email: event.email ?? "",
                server: event.server ?? "",
                deviceID: event.device_id ?? ""
            )
            teardownProcess()
            submittingPassword = false
            isResettingVault = false
            awaitingBrowserCallback = false
            phase = .succeeded(info)
            NotificationCenter.default.post(
                name: .hearthDidLoginSuccess,
                object: info,
                userInfo: [
                    "email": info.email,
                    "server": info.server,
                    "device_id": info.deviceID,
                ]
            )
            onLoginSuccess?(info)

        case "error":
            teardownProcess()
            submittingPassword = false
            isResettingVault = false
            awaitingBrowserCallback = false
            let code = event.code ?? "error"
            let msg = cleanMessage(event.message) ?? defaultErrorMessage(for: code)
            if mode == .password {
                phase = .passwordForm(errorMessage: msg, retriesLeft: nil)
            } else if code == "expired" || code == "cancelled" || code == "canceled" || code == "rejected" {
                phase = .expired(message: msg)
            } else {
                phase = .error(code: code, message: msg)
            }

        default:
            break
        }
    }

    private func handleTermination(status: Int32, stderr: String, sessionID id: UUID) {
        guard id == self.sessionID else { return }
        process = nil
        stdinPipe = nil
        stdoutPipe = nil
        stderrPipe = nil
        countdownTimer?.invalidate()
        countdownTimer = nil

        switch phase {
        case .succeeded, .expired, .error:
            return
        case .passwordForm(let existingErr, _):
            submittingPassword = false
            isResettingVault = false
            if status != 0 && existingErr == nil {
                phase = .passwordForm(errorMessage: cleanStderr(stderr) ?? "登录失败，请重试", retriesLeft: nil)
            }
        case .needPassword:
            submittingPassword = false
            isResettingVault = false
            let msg = cleanStderr(stderr) ?? "主密码验证已中断，请刷新二维码重试"
            phase = .error(code: "auth", message: msg)
        case .confirmVaultReset:
            submittingPassword = false
            isResettingVault = false
            let msg = cleanStderr(stderr) ?? "重置加密库已中断，请刷新二维码重试"
            phase = .error(code: "auth", message: msg)
        case .qrScanned:
            submittingPassword = false
            isResettingVault = false
            let msg = cleanStderr(stderr) ?? "手机确认已中断，请重新扫码"
            phase = .error(code: "process", message: msg)
        case .idle, .loading, .qrReady:
            submittingPassword = false
            isResettingVault = false
            let msg = cleanStderr(stderr) ?? "获取二维码失败，请重试"
            phase = .error(code: "process", message: msg)
        }
    }

    private func startCountdown(until deadline: Date, sessionID id: UUID) {
        countdownTimer?.invalidate()
        countdownTimer = Timer.scheduledTimer(withTimeInterval: 1.0, repeats: true) { [weak self] _ in
            Task { @MainActor [weak self] in
                guard let self, self.sessionID == id else { return }
                switch self.phase {
                case .qrReady, .qrScanned:
                    break
                default:
                    self.countdownTimer?.invalidate()
                    self.countdownTimer = nil
                    return
                }
                let left = Int(ceil(deadline.timeIntervalSinceNow))
                if left <= 0 {
                    self.remainingSeconds = 0
                    self.awaitingBrowserCallback = false
                    self.teardownProcess()
                    self.phase = .expired(message: "二维码已过期")
                } else {
                    self.remainingSeconds = left
                }
            }
        }
    }

    private func cleanMessage(_ raw: String?) -> String? {
        guard var s = raw?.trimmingCharacters(in: .whitespacesAndNewlines), !s.isEmpty else {
            return nil
        }
        if s.hasPrefix("error: ") {
            s = String(s.dropFirst(7)).trimmingCharacters(in: .whitespacesAndNewlines)
        }
        return s.isEmpty ? nil : s
    }

    private func cleanStderr(_ raw: String) -> String? {
        let lines = raw
            .split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
        guard let last = lines.last else { return nil }
        return cleanMessage(last)
    }

    private func defaultErrorMessage(for code: String) -> String {
        switch code {
        case "expired": return "二维码已过期"
        case "cancelled", "canceled", "rejected": return "已在手机端取消登录"
        case "network": return "网络连接异常"
        case "auth": return "认证失败，请重试"
        default: return "登录出错，请重试"
        }
    }
}

/// Thread-safe byte accumulator for streaming newline-delimited stdout and stderr chunks.
private final class StreamCollector: @unchecked Sendable {
    private let lock = NSLock()
    private var stdoutBuffer = Data()
    private var stderrBuffer = Data()

    func appendStdout(_ chunk: Data) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        stdoutBuffer.append(chunk)
        var lines: [String] = []
        while let newlineIndex = stdoutBuffer.firstIndex(of: 0x0A) {
            let lineData = stdoutBuffer[stdoutBuffer.startIndex..<newlineIndex]
            stdoutBuffer.removeSubrange(stdoutBuffer.startIndex...newlineIndex)
            if let line = String(data: lineData, encoding: .utf8) {
                lines.append(line)
            }
        }
        return lines
    }

    func flushStdoutRemainder() -> String {
        lock.lock()
        defer { lock.unlock() }
        guard !stdoutBuffer.isEmpty else { return "" }
        let s = String(data: stdoutBuffer, encoding: .utf8) ?? ""
        stdoutBuffer.removeAll()
        return s
    }

    func appendStderr(_ chunk: Data) {
        lock.lock()
        defer { lock.unlock() }
        stderrBuffer.append(chunk)
    }

    func stderrString() -> String {
        lock.lock()
        defer { lock.unlock() }
        return String(data: stderrBuffer, encoding: .utf8) ?? ""
    }
}

// MARK: - Minimalist Native macOS QR Login Card

public struct QRLoginView: View {
    @StateObject private var controller: QRLoginController
    private let autoStart: Bool
    private let showQuitAction: Bool
    private let onLoginSuccess: (() -> Void)?

    @State private var vaultPassword = ""
    @State private var email = ""
    @State private var masterPassword = ""
    @State private var revealPassword = false
    @State private var skeletonPulse = false
    @FocusState private var focusedField: FocusTarget?

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private enum FocusTarget: Hashable {
        case vaultPassword
        case email
        case masterPassword
    }

    /// Creates a self-managed minimalist QR login card.
    public init(
        autoStart: Bool = true,
        showQuitAction: Bool = false,
        onLoginSuccess: (() -> Void)? = nil
    ) {
        _controller = StateObject(wrappedValue: QRLoginController())
        self.autoStart = autoStart
        self.showQuitAction = showQuitAction
        self.onLoginSuccess = onLoginSuccess
    }

    /// Creates a QR login card backed by a caller-supplied `QRLoginController`.
    public init(
        controller: QRLoginController,
        autoStart: Bool = true,
        showQuitAction: Bool = false,
        onLoginSuccess: (() -> Void)? = nil
    ) {
        _controller = StateObject(wrappedValue: controller)
        self.autoStart = autoStart
        self.showQuitAction = showQuitAction
        self.onLoginSuccess = onLoginSuccess
    }

    public var body: some View {
        ZStack(alignment: .topTrailing) {
            VStack(spacing: 0) {
                switch controller.phase {
                case .idle, .loading, .qrReady, .qrScanned, .expired, .error:
                    qrSection
                        .transition(.opacity)
                case .needPassword(let accountEmail, let errorMessage, let retriesLeft):
                    vaultUnlockSection(email: accountEmail, errorMessage: errorMessage, retriesLeft: retriesLeft)
                        .transition(.opacity.combined(with: .scale(scale: 0.98)))
                case .confirmVaultReset(let accountEmail, let errorMessage):
                    vaultResetConfirmSection(email: accountEmail, errorMessage: errorMessage)
                        .transition(.opacity.combined(with: .scale(scale: 0.98)))
                case .passwordForm(let errorMessage, let retriesLeft):
                    passwordFormSection(errorMessage: errorMessage, retriesLeft: retriesLeft)
                        .transition(.opacity.combined(with: .scale(scale: 0.98)))
                case .succeeded(let info):
                    succeededSection(info)
                        .transition(.opacity.combined(with: .scale(scale: 0.97)))
                }
            }
            .frame(maxWidth: .infinity)
            .padding(.horizontal, 28)
            .padding(.top, 30)
            .padding(.bottom, 24)
            .animation(Theme.motion(Theme.spring, reduce: reduceMotion), value: phaseTransitionKey)

            if showQuitAction {
                QuietCornerButton(title: "退出", helpText: "退出 Hearth") {
                    controller.stop()
                    NSApp.terminate(nil)
                }
                .padding(.top, 12)
                .padding(.trailing, 12)
            }
        }
        .frame(width: 340)
        .onAppear {
            if let callback = onLoginSuccess {
                controller.onLoginSuccess = { _ in callback() }
            }
            if autoStart, controller.phase == .idle {
                controller.startQRLogin()
            }
            syncFocusForCurrentPhase()
        }
        .onDisappear {
            controller.suspendIfSafe()
        }
        .onChange(of: controller.phase) { newPhase in
            if case .needPassword = newPhase {
                vaultPassword = ""
                revealPassword = false
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                    focusedField = .vaultPassword
                }
            } else if case .confirmVaultReset = newPhase {
                focusedField = nil
            } else if case .passwordForm = newPhase {
                revealPassword = false
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                    focusedField = email.isEmpty ? .email : .masterPassword
                }
            }
        }
    }

    private var phaseTransitionKey: String {
        switch controller.phase {
        case .idle, .loading, .qrReady, .qrScanned, .expired, .error: return "qr"
        case .needPassword: return "vault"
        case .confirmVaultReset: return "vault-reset"
        case .passwordForm: return "password"
        case .succeeded: return "succeeded"
        }
    }

    private func syncFocusForCurrentPhase() {
        switch controller.phase {
        case .needPassword:
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                focusedField = .vaultPassword
            }
        case .passwordForm:
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                focusedField = email.isEmpty ? .email : .masterPassword
            }
        default:
            break
        }
    }

    // MARK: - 1. Default Minimalist QR Card

    private var qrSection: some View {
        VStack(spacing: 0) {
            brandHeader(title: "Hearth", subtitle: "使用如流扫码登录")

            Spacer().frame(height: 24)

            qrSurface

            qrStatusLine
                .frame(height: 36)

            if case .qrScanned = controller.phase {
                SubtleLinkButton(title: "↺ 重新扫码") {
                    controller.refreshQR()
                }
                .accessibilityLabel("重新扫码")
                .help("若在手机端取消了登录，点击刷新新的二维码")
            } else {
                SubtleLinkButton(
                    title: "在浏览器打开",
                    disabled: !canOpenInBrowser
                ) {
                    controller.openAuthorizeURLInBrowser()
                }
            }
        }
    }

    private var canOpenInBrowser: Bool {
        if case .qrReady = controller.phase, controller.authorizeURL != nil {
            return true
        }
        return false
    }

    private var qrSurface: some View {
        let shape = RoundedRectangle(cornerRadius: 16, style: .continuous)
        return ZStack {
            // Pure white backing ensures instant camera recognition in both light and dark modes.
            shape.fill(Color.white)

            switch controller.phase {
            case .idle, .loading:
                qrLoadingSkeleton
            case .qrReady:
                if let img = controller.qrImage {
                    Image(nsImage: img)
                        .interpolation(.none)
                        .resizable()
                        .scaledToFit()
                        .padding(16)
                } else {
                    qrLoadingSkeleton
                }
            case .qrScanned(_, let accountHint, let message):
                dimmedQRBackdrop
                QRScannedOverlay(
                    accountHint: accountHint,
                    subtitle: message ?? "请在手机完成确认"
                )
                .transition(.opacity.combined(with: .scale(scale: 0.96)))
            case .expired(let message):
                dimmedQRBackdrop
                qrRefreshOverlay(message: message, isExpired: true)
            case .error(_, let message):
                dimmedQRBackdrop
                qrRefreshOverlay(message: message, isExpired: false)
            default:
                EmptyView()
            }
        }
        .frame(width: 200, height: 200)
        .clipShape(shape)
        .overlay(
            shape.strokeBorder(
                colorScheme == .dark ? Color.white.opacity(0.16) : Color.black.opacity(0.075),
                lineWidth: 1
            )
        )
        .shadow(
            color: Color.black.opacity(colorScheme == .dark ? 0.36 : 0.07),
            radius: colorScheme == .dark ? 16 : 12,
            y: colorScheme == .dark ? 6 : 4
        )
        .shadow(
            color: Color.black.opacity(colorScheme == .dark ? 0.16 : 0.03),
            radius: 2,
            y: 1
        )
    }

    @ViewBuilder
    private var dimmedQRBackdrop: some View {
        if let img = controller.qrImage {
            Image(nsImage: img)
                .interpolation(.none)
                .resizable()
                .scaledToFit()
                .padding(16)
                .opacity(0.16)
                .blur(radius: 3)
        }
    }

    private var qrLoadingSkeleton: some View {
        let blockColor = Color(white: 0.90)
        return ZStack {
            VStack(spacing: 0) {
                HStack {
                    finderPlaceholder(color: blockColor)
                    Spacer()
                    finderPlaceholder(color: blockColor)
                }
                Spacer()
                HStack {
                    finderPlaceholder(color: blockColor)
                    Spacer()
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(blockColor.opacity(0.65))
                        .frame(width: 34, height: 34)
                }
            }
            .padding(22)
            .opacity(skeletonPulse ? 0.45 : 0.9)
            .onAppear {
                guard !reduceMotion else { return }
                withAnimation(.easeInOut(duration: 1.05).repeatForever(autoreverses: true)) {
                    skeletonPulse = true
                }
            }
            .onDisappear { skeletonPulse = false }

            ProgressView()
                .controlSize(.small)
                .tint(Color(white: 0.45))
        }
    }

    private func finderPlaceholder(color: Color) -> some View {
        RoundedRectangle(cornerRadius: 7, style: .continuous)
            .strokeBorder(color, lineWidth: 5)
            .frame(width: 38, height: 38)
            .overlay(
                RoundedRectangle(cornerRadius: 3, style: .continuous)
                    .fill(color)
                    .frame(width: 14, height: 14)
            )
    }

    private func qrRefreshOverlay(message: String, isExpired: Bool) -> some View {
        ZStack {
            // Frosted veil over the white QR surface: airy white frost in light mode,
            // deep smoked glass in dark mode for crisp legibility.
            Rectangle()
                .fill(.ultraThinMaterial)
            Rectangle()
                .fill(
                    colorScheme == .dark
                        ? Color(red: 0.13, green: 0.135, blue: 0.145).opacity(0.84)
                        : Color.white.opacity(0.78)
                )

            VStack(spacing: 12) {
                VStack(spacing: 5) {
                    Image(systemName: isExpired ? "clock.arrow.circlepath" : "exclamationmark.triangle")
                        .font(.system(size: 18, weight: .medium))
                        .foregroundStyle(colorScheme == .dark ? Color.white.opacity(0.86) : Color.black.opacity(0.65))

                    Text(message)
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(colorScheme == .dark ? Color.white.opacity(0.92) : Color.black.opacity(0.82))
                        .multilineTextAlignment(.center)
                        .lineLimit(2)
                        .padding(.horizontal, 16)
                }

                RefreshPillButton(title: "点击刷新") {
                    controller.refreshQR()
                }
            }
        }
    }

    @ViewBuilder
    private var qrStatusLine: some View {
        Group {
            switch controller.phase {
            case .loading:
                Text("正在获取登录二维码…")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.tertiary)
            case .qrReady:
                if controller.remainingSeconds > 0 && controller.remainingSeconds <= 60 {
                    HStack(spacing: 4) {
                        Image(systemName: "clock")
                            .font(.system(size: 10.5, weight: .medium))
                        Text("二维码将在 \(controller.remainingSeconds) 秒后过期")
                            .monospacedDigit()
                    }
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(Theme.warnText)
                    .transition(.opacity)
                } else {
                    Text(" ")
                        .font(.system(size: 11.5))
                }
            case .qrScanned:
                if controller.remainingSeconds > 0 && controller.remainingSeconds <= 60 {
                    HStack(spacing: 4) {
                        Image(systemName: "clock")
                            .font(.system(size: 10.5, weight: .medium))
                        Text("请在 \(controller.remainingSeconds) 秒内于手机确认")
                            .monospacedDigit()
                    }
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(Theme.warnText)
                    .transition(.opacity)
                } else {
                    HStack(spacing: 6) {
                        if !Snapshot.active {
                            ProgressView()
                                .controlSize(.mini)
                                .scaleEffect(0.85)
                        } else {
                            Image(systemName: "iphone.radiowaves.left.and.right")
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(Theme.okText)
                        }
                        Text("等待手机端确认…")
                    }
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
                    .transition(.opacity)
                }
            case .expired, .error:
                Text("刷新后请使用如流重新扫码")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.tertiary)
            default:
                Text(" ")
                    .font(.system(size: 11.5))
            }
        }
        .frame(height: 16)
    }

    // MARK: - 2. Inline Legacy Vault Unlock View

    private func vaultUnlockSection(email accountEmail: String, errorMessage: String?, retriesLeft: Int?) -> some View {
        VStack(spacing: 0) {
            AppTile(size: 44)

            Spacer().frame(height: 14)

            Text("恢复旧版加密数据")
                .font(.system(size: 18, weight: .semibold))
                .tracking(-0.2)
                .foregroundStyle(.primary)

            if !accountEmail.isEmpty {
                verifiedEmailPill(accountEmail)
                    .padding(.top, 10)
            }

            Text("仅老账号迁移一次，之后永久免密")
                .font(.system(size: 12))
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .lineSpacing(3)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.top, 11)
                .padding(.horizontal, 6)

            Spacer().frame(height: 20)

            passwordInputField(
                placeholder: "输入原主密码",
                text: $vaultPassword,
                focused: .vaultPassword,
                disabled: controller.submittingPassword,
                onSubmit: submitVault
            )

            if let formatted = formattedPasswordError(errorMessage, retriesLeft: retriesLeft) {
                inlineErrorView(formatted)
                    .padding(.top, 8)
            }

            Spacer().frame(height: 14)

            AccentActionButton(
                title: controller.submittingPassword ? "正在验证…" : "解锁并登录",
                loading: controller.submittingPassword,
                disabled: vaultPassword.isEmpty || controller.submittingPassword,
                action: submitVault
            )

            Spacer().frame(height: 18)

            HStack(spacing: 8) {
                SubtleLinkButton(title: "← 重新扫码", disabled: controller.submittingPassword) {
                    vaultPassword = ""
                    controller.startQRLogin()
                }

                Text("·")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(.tertiary)
                    .accessibilityHidden(true)

                SubtleLinkButton(title: "忘记原密码？", disabled: controller.submittingPassword) {
                    vaultPassword = ""
                    controller.showVaultResetConfirmation()
                }
            }
        }
    }

    private func submitVault() {
        guard !vaultPassword.isEmpty, !controller.submittingPassword else { return }
        controller.submitVaultPassword(vaultPassword)
    }

    // MARK: - 2b. Inline Legacy Vault Reset Confirmation

    private func vaultResetConfirmSection(email accountEmail: String, errorMessage: String?) -> some View {
        VStack(spacing: 0) {
            AppTile(size: 44)

            Spacer().frame(height: 14)

            Text("忘记原主密码？")
                .font(.system(size: 18, weight: .semibold))
                .tracking(-0.2)
                .foregroundStyle(.primary)

            if !accountEmail.isEmpty {
                verifiedEmailPill(accountEmail)
                    .padding(.top, 10)
            }

            Spacer().frame(height: 16)

            VStack(alignment: .leading, spacing: 7) {
                resetBulletRow("保留当前账号与团队关系，直接开启永久免密登录")
                resetBulletRow("云端旧密码加密的凭据将清空；本机已有的 Skills 会自动重新同步")
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 11)
            .padding(.vertical, 11)
            .background(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(Theme.warn.opacity(colorScheme == .dark ? 0.11 : 0.08))
            )
            .overlay(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(Theme.warn.opacity(colorScheme == .dark ? 0.24 : 0.22), lineWidth: 1)
            )

            (Text("若有恢复码，也可在终端运行\n")
                + Text("hearth recover").font(.system(size: 11, weight: .medium, design: .monospaced))
                + Text(" 找回旧数据"))
                .font(.system(size: 11))
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .lineSpacing(3)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.top, 10)

            if let errorMessage, !errorMessage.isEmpty {
                inlineErrorView(errorMessage)
                    .padding(.top, 8)
            }

            Spacer().frame(height: 16)

            AccentActionButton(
                title: controller.isResettingVault ? "正在重置并登录…" : "确认重置并免密登录",
                loading: controller.isResettingVault,
                disabled: controller.isResettingVault,
                tint: Theme.bad
            ) {
                controller.confirmVaultReset()
            }

            Spacer().frame(height: 14)

            SubtleLinkButton(title: "← 返回输入原密码", disabled: controller.isResettingVault) {
                controller.cancelVaultResetConfirmation()
            }
        }
    }

    private func verifiedEmailPill(_ accountEmail: String) -> some View {
        HStack(spacing: 5) {
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(Theme.ok)
            Text(accountEmail)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.primary)
                .lineLimit(1)
                .truncationMode(.middle)
        }
        .padding(.horizontal, 11)
        .padding(.vertical, 4.5)
        .background(Theme.surfaceMuted, in: Capsule())
        .overlay(
            Capsule().strokeBorder(Color.primary.opacity(0.07), lineWidth: 1)
        )
    }

    private func resetBulletRow(_ text: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 5) {
            Text("•")
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(Theme.warn)
            Text(text)
                .font(.system(size: 11.5))
                .foregroundStyle(.primary.opacity(colorScheme == .dark ? 0.90 : 0.85))
                .lineSpacing(2.5)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    // MARK: - 3. Fallback Master Password Form

    private func passwordFormSection(errorMessage: String?, retriesLeft: Int?) -> some View {
        VStack(spacing: 0) {
            brandHeader(title: "主密码登录", subtitle: "使用 Hearth 账号邮箱与主密码登录")

            Spacer().frame(height: 22)

            VStack(spacing: 10) {
                textInputField(
                    icon: "envelope",
                    placeholder: "邮箱地址",
                    text: $email,
                    focused: .email,
                    disabled: controller.submittingPassword,
                    onSubmit: { focusedField = .masterPassword }
                )

                passwordInputField(
                    placeholder: "主密码",
                    text: $masterPassword,
                    focused: .masterPassword,
                    disabled: controller.submittingPassword,
                    onSubmit: submitMasterPassword
                )
            }

            if let formatted = formattedPasswordError(errorMessage, retriesLeft: retriesLeft) {
                inlineErrorView(formatted)
                    .padding(.top, 8)
            }

            Spacer().frame(height: 16)

            AccentActionButton(
                title: controller.submittingPassword ? "正在登录…" : "登录",
                loading: controller.submittingPassword,
                disabled: email.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    || masterPassword.isEmpty
                    || controller.submittingPassword,
                action: submitMasterPassword
            )

            Spacer().frame(height: 18)

            SubtleLinkButton(title: "← 返回扫码登录", disabled: controller.submittingPassword) {
                masterPassword = ""
                controller.switchToQRLogin()
            }
        }
    }

    private func submitMasterPassword() {
        guard !controller.submittingPassword else { return }
        controller.submitPasswordLogin(email: email, password: masterPassword)
    }

    // MARK: - 4. Success Handoff State

    private func succeededSection(_ info: QRLoginSuccess) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 40, weight: .medium))
                .foregroundStyle(Theme.ok)

            Text("登录成功")
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(.primary)

            if !info.email.isEmpty {
                Text(info.email)
                    .font(.system(size: 12.5))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .padding(.vertical, 52)
    }

    // MARK: - Shared Subcomponents

    private func brandHeader(title: String, subtitle: String) -> some View {
        VStack(spacing: 0) {
            AppTile(size: 44)

            Spacer().frame(height: 14)

            Text(title)
                .font(.system(size: 19, weight: .semibold))
                .tracking(-0.3)
                .foregroundStyle(.primary)

            Spacer().frame(height: 4)

            Text(subtitle)
                .font(.system(size: 12.5, weight: .regular))
                .foregroundStyle(.secondary)
        }
    }

    private func textInputField(
        icon: String,
        placeholder: String,
        text: Binding<String>,
        focused target: FocusTarget,
        disabled: Bool,
        onSubmit: @escaping () -> Void
    ) -> some View {
        let isFocused = focusedField == target
        return HStack(spacing: 8) {
            Image(systemName: icon)
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(isFocused ? Theme.accent : .secondary.opacity(0.75))
                .frame(width: 16)

            ZStack(alignment: .leading) {
                if text.wrappedValue.isEmpty {
                    Text(placeholder)
                        .font(.system(size: 13))
                        .foregroundStyle(.tertiary)
                        .allowsHitTesting(false)
                }
                TextField("", text: text)
                    .textFieldStyle(.plain)
                    .font(.system(size: 13))
                    .focused($focusedField, equals: target)
                    .disabled(disabled)
                    .onSubmit(onSubmit)
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 38)
        .background(inputSurface(focused: isFocused))
    }

    private func passwordInputField(
        placeholder: String,
        text: Binding<String>,
        focused target: FocusTarget,
        disabled: Bool,
        onSubmit: @escaping () -> Void
    ) -> some View {
        let isFocused = focusedField == target
        return HStack(spacing: 8) {
            Image(systemName: "lock")
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(isFocused ? Theme.accent : .secondary.opacity(0.75))
                .frame(width: 16)

            ZStack(alignment: .leading) {
                if text.wrappedValue.isEmpty {
                    Text(placeholder)
                        .font(.system(size: 13))
                        .foregroundStyle(.tertiary)
                        .allowsHitTesting(false)
                }
                Group {
                    if revealPassword {
                        TextField("", text: text)
                    } else {
                        SecureField("", text: text)
                    }
                }
                .textFieldStyle(.plain)
                .font(.system(size: 13))
                .focused($focusedField, equals: target)
                .disabled(disabled)
                .onSubmit(onSubmit)
            }

            if !text.wrappedValue.isEmpty {
                Button {
                    revealPassword.toggle()
                } label: {
                    Image(systemName: revealPassword ? "eye.slash" : "eye")
                        .font(.system(size: 12))
                        .foregroundStyle(.tertiary)
                }
                .buttonStyle(.plain)
                .help(revealPassword ? "隐藏主密码" : "显示主密码")
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 38)
        .background(inputSurface(focused: isFocused))
    }

    private func inputSurface(focused: Bool) -> some View {
        let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
        return shape
            .fill(colorScheme == .dark ? Color.white.opacity(0.07) : Color.white.opacity(0.88))
            .overlay(
                shape.strokeBorder(
                    focused ? Theme.accent.opacity(0.8) : Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.10),
                    lineWidth: focused ? 1.5 : 1
                )
            )
            .shadow(color: Color.black.opacity(colorScheme == .dark ? 0 : 0.03), radius: 2, y: 1)
    }

    private func inlineErrorView(_ message: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 5) {
            Image(systemName: "exclamationmark.circle.fill")
                .font(.system(size: 11.5))
            Text(message)
                .font(.system(size: 11.5))
                .multilineTextAlignment(.leading)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .foregroundStyle(Theme.bad)
        .padding(.horizontal, 2)
    }

    private func formattedPasswordError(_ message: String?, retriesLeft: Int?) -> String? {
        guard let message, !message.isEmpty else { return nil }
        if let retries = retriesLeft, retries > 0, !message.contains("次") {
            return "\(message)（还可重试 \(retries) 次）"
        }
        return message
    }
}

// MARK: - Bespoke Minimal Controls

private struct QRScannedOverlay: View {
    var accountHint: String?
    var subtitle: String

    @State private var pulsing = false
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    private var animatePulse: Bool { !reduceMotion && !Snapshot.active }

    var body: some View {
        ZStack {
            if !reduceTransparency && !Snapshot.active {
                Rectangle().fill(.ultraThinMaterial)
            }
            Rectangle()
                .fill(
                    colorScheme == .dark
                        ? Color(red: 0.13, green: 0.135, blue: 0.145).opacity(reduceTransparency || Snapshot.active ? 0.94 : 0.85)
                        : Color.white.opacity(reduceTransparency || Snapshot.active ? 0.94 : 0.82)
                )

            VStack(spacing: 10) {
                ZStack {
                    Circle()
                        .fill(Theme.ok.opacity(animatePulse ? (pulsing ? 0.0 : 0.28) : 0.16))
                        .frame(width: 44, height: 44)
                        .scaleEffect(animatePulse ? (pulsing ? 1.48 : 1.0) : 1.24)

                    Circle()
                        .fill(Theme.ok.opacity(0.14))
                        .frame(width: 52, height: 52)

                    Circle()
                        .fill(Theme.ok)
                        .frame(width: 42, height: 42)
                        .overlay(
                            Image(systemName: "checkmark")
                                .font(.system(size: 19, weight: .bold))
                                .foregroundStyle(.white)
                        )
                        .shadow(color: Theme.ok.opacity(0.30), radius: 8, y: 3)
                }
                .frame(width: 64, height: 64)
                .onAppear {
                    guard animatePulse else { return }
                    withAnimation(.easeOut(duration: 1.65).repeatForever(autoreverses: false)) {
                        pulsing = true
                    }
                }
                .onDisappear { pulsing = false }

                VStack(spacing: 4) {
                    Text("已扫码")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(colorScheme == .dark ? Color.white.opacity(0.95) : Color.black.opacity(0.88))

                    Text(subtitle)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(colorScheme == .dark ? Color.white.opacity(0.72) : Color.black.opacity(0.62))
                        .multilineTextAlignment(.center)
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.horizontal, 14)

                    if let accountHint, !accountHint.isEmpty {
                        Text(accountHint)
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(Theme.okText)
                            .lineLimit(1)
                            .truncationMode(.middle)
                            .padding(.top, 1)
                    }
                }
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("已扫码，\(subtitle)")
    }
}

private struct RefreshPillButton: View {
    let title: String
    let action: () -> Void
    @State private var hovering = false

    var body: some View {
        Button(action: action) {
            HStack(spacing: 5) {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 11.5, weight: .semibold))
                Text(title)
                    .font(.system(size: 12.5, weight: .semibold))
            }
            .foregroundStyle(.white)
            .padding(.horizontal, 15)
            .padding(.vertical, 7.5)
            .background(
                Capsule()
                    .fill(Theme.accent.opacity(hovering ? 0.92 : 1.0))
            )
            .shadow(color: Theme.accent.opacity(0.28), radius: 6, y: 2)
        }
        .buttonStyle(.plain)
        .onHover { hovering = $0 }
    }
}

private struct AccentActionButton: View {
    let title: String
    let loading: Bool
    let disabled: Bool
    var tint: Color = Theme.accent
    let action: () -> Void
    @State private var hovering = false
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        Button(action: action) {
            HStack(spacing: 7) {
                if loading {
                    ProgressView()
                        .controlSize(.small)
                        .tint(.white)
                }
                Text(title)
                    .font(.system(size: 13.5, weight: .semibold))
            }
            .foregroundStyle(
                disabled && !loading
                    ? (colorScheme == .dark ? Color.white.opacity(0.42) : Color.black.opacity(0.38))
                    : Color.white
            )
            .frame(maxWidth: .infinity)
            .frame(height: 36)
            .background(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(
                        disabled && !loading
                            ? (colorScheme == .dark ? Color.white.opacity(0.10) : Color.black.opacity(0.075))
                            : tint.opacity(hovering ? 0.92 : 1.0)
                    )
            )
            .shadow(color: disabled ? .clear : tint.opacity(0.22), radius: 6, y: 2)
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .onHover { hovering = $0 }
    }
}

private struct SubtleLinkButton: View {
    let title: String
    var disabled: Bool = false
    let action: () -> Void
    @State private var hovering = false

    var body: some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 12, weight: .regular))
                .foregroundStyle(disabled ? Color.secondary.opacity(0.42) : (hovering ? .primary : .secondary))
                .padding(.horizontal, 4)
                .padding(.vertical, 3)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .onHover { hovering = $0 }
    }
}

private struct QuietCornerButton: View {
    let title: String
    let helpText: String
    let action: () -> Void
    @State private var hovering = false

    var body: some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 11, weight: .regular))
                .foregroundStyle(hovering ? .secondary : .tertiary)
                .padding(.horizontal, 7)
                .padding(.vertical, 3.5)
                .background(
                    Capsule()
                        .fill(hovering ? Theme.surfaceMuted : Color.clear)
                )
        }
        .buttonStyle(.plain)
        .help(helpText)
        .onHover { hovering = $0 }
    }
}
