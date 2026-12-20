import SwiftUI

enum BannerTone {
    case info
    case warning
    case error
    case success

    var tint: Color {
        switch self {
        case .info: return Theme.accent
        case .warning: return Theme.warn
        case .error: return Theme.bad
        case .success: return Theme.ok
        }
    }

    var defaultIcon: String {
        switch self {
        case .info: return "info.circle.fill"
        case .warning: return "exclamationmark.triangle.fill"
        case .error: return "exclamationmark.octagon.fill"
        case .success: return "checkmark.circle.fill"
        }
    }
}

/// Reusable inline state, warning or error callout shared across menu, console and admin pages.
struct InlineBanner: View {
    var tone: BannerTone = .error
    var icon: String? = nil
    var title: String? = nil
    var text: String
    var actionTitle: String? = nil
    var actionDisabled: Bool = false
    var action: (() -> Void)? = nil
    var dismiss: (() -> Void)? = nil

    var body: some View {
        HStack(alignment: .center, spacing: 9) {
            Image(systemName: icon ?? tone.defaultIcon)
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(tone.tint)
            VStack(alignment: .leading, spacing: 2) {
                if let title, !title.isEmpty {
                    Text(title)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(.primary)
                }
                Text(text)
                    .font(.system(size: 12))
                    .foregroundStyle(title == nil ? Color.primary : Color.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 6)
            if let actionTitle, let action {
                Button(actionTitle, action: action)
                    .modifier(SecondaryButton())
                    .controlSize(.small)
                    .disabled(actionDisabled)
            }
            if let dismiss {
                Button(action: dismiss) {
                    Image(systemName: "xmark")
                        .font(.system(size: 9.5, weight: .bold))
                        .frame(width: 20, height: 20)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .foregroundStyle(.secondary)
                .accessibilityLabel("关闭提示")
                .help("关闭")
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .fill(tone.tint.opacity(0.09))
        )
        .overlay(
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .strokeBorder(tone.tint.opacity(0.24))
        )
        .accessibilityElement(children: .contain)
    }
}

/// Non-blocking status banner for store states (offline with stale cached data,
/// generic refresh failures, or revoked device) rendered above page content.
struct StateBanner: View {
    enum Kind: Equatable {
        case offline(lastSyncedAt: Date?)
        case refreshFailed(String)
        case deviceRevoked
    }

    var kind: Kind
    var loading: Bool = false
    var retry: (() -> Void)? = nil

    private var tone: BannerTone {
        switch kind {
        case .offline: return .warning
        case .refreshFailed, .deviceRevoked: return .error
        }
    }

    private var icon: String {
        switch kind {
        case .offline: return "wifi.slash"
        case .refreshFailed: return BannerTone.error.defaultIcon
        case .deviceRevoked: return "exclamationmark.shield.fill"
        }
    }

    private var text: String {
        switch kind {
        case .offline(let syncedAt):
            if let syncedAt {
                let relative = HearthDate.relative(syncedAt)
                let prefix = relative.first?.isASCII == true ? " " : ""
                return "服务器不可达 · 显示的是\(prefix)\(relative)的内容"
            }
            return "服务器不可达 · 当前显示的是缓存内容"
        case .refreshFailed(let message):
            return message
        case .deviceRevoked:
            return HearthCLI.Failure.deviceRevoked.localizedDescription
        }
    }

    var body: some View {
        InlineBanner(
            tone: tone,
            icon: icon,
            text: text,
            actionTitle: retry == nil ? nil : (loading ? "重试中…" : "重试"),
            actionDisabled: loading,
            action: retry
        )
    }
}

/// Reusable async initial-loading and failure/retry state for console pages, admin pages and sheets.
struct AsyncStateView: View {
    var loading: Bool
    var error: String?
    var loadingTitle: String = "正在加载…"
    var errorTitle: String = "读取失败"
    var icon: String = "exclamationmark.triangle.fill"
    var iconTint: Color = Theme.warn
    var compact: Bool = false
    var retry: (() -> Void)? = nil

    var body: some View {
        Group {
            if let error, !error.isEmpty {
                VStack(spacing: compact ? 8 : 10) {
                    Image(systemName: icon)
                        .font(.system(size: compact ? 18 : 22))
                        .foregroundStyle(iconTint)
                    Text(errorTitle)
                        .font(.system(size: compact ? 12.5 : 13.5, weight: .semibold))
                    Text(error)
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                        .multilineTextAlignment(.center)
                        .fixedSize(horizontal: false, vertical: true)
                    if let retry {
                        Button(action: retry) {
                            HStack(spacing: 5) {
                                if loading {
                                    ProgressView().controlSize(.small)
                                }
                                Text(loading ? "重试中…" : "重试")
                            }
                        }
                        .modifier(SecondaryButton())
                        .controlSize(compact ? .small : .regular)
                        .disabled(loading)
                        .padding(.top, 2)
                    }
                }
                .padding(compact ? 18 : 28)
                .frame(maxWidth: .infinity)
                .modifier(AsyncCardModifier(card: !compact))
            } else {
                VStack(spacing: 8) {
                    ProgressView()
                        .controlSize(compact ? .small : .regular)
                    Text(loadingTitle)
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                }
                .padding(compact ? 22 : 44)
                .frame(maxWidth: .infinity)
                .accessibilityElement(children: .combine)
                .accessibilityLabel(loadingTitle)
            }
        }
    }

    private struct AsyncCardModifier: ViewModifier {
        var card: Bool
        func body(content: Content) -> some View {
            if card {
                content.cardSurface()
            } else {
                content
            }
        }
    }
}
