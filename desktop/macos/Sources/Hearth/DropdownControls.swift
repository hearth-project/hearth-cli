import SwiftUI

/// Visual presentation style for `DropdownPicker`.
enum DropdownSurfaceStyle {
    /// Full-width form field matching rounded TextField height & alignment (e.g., RepoSheet).
    case field
    /// Compact intrinsic-width pill matching SegmentedControl & SearchField toolbars (e.g., Admin quota/role).
    case pill

    var height: CGFloat { self == .field ? 28 : 26 }
    var radius: CGFloat { self == .field ? 7 : 7 }
    var horizontalPadding: CGFloat { self == .field ? 10 : 9 }
    var fontSize: CGFloat { self == .field ? 12.5 : 12 }
    var expandWidth: Bool { self == .field }
}

/// Option descriptor for `DropdownPicker`.
struct DropdownOption<Value: Hashable>: Identifiable {
    let value: Value
    let title: String
    var subtitle: String? = nil
    var statusDot: Color? = nil

    var id: Value { value }
}

/// Unified custom-styled dropdown value selector backed by native macOS `Menu` + inline `Picker`.
/// Replaces raw system `Picker` (NSPopUpButton) and naked borderless `Menu` selectors while preserving
/// native NSMenu checkmarks, arrow/type-ahead keyboard navigation, and VoiceOver traits.
struct DropdownPicker<Value: Hashable, ExtraActions: View>: View {
    let accessibilityTitle: String
    let options: [DropdownOption<Value>]
    @Binding var selection: Value
    var style: DropdownSurfaceStyle = .pill
    var placeholder: String = "请选择"
    var leadingIcon: String? = nil
    @ViewBuilder var extraActions: () -> ExtraActions

    @State private var hovering = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    private var selectedOption: DropdownOption<Value>? {
        options.first(where: { $0.value == selection })
    }

    var body: some View {
        Menu {
            Picker("", selection: $selection) {
                ForEach(options) { opt in
                    Text(opt.subtitle.map { "\(opt.title)（\($0)）" } ?? opt.title)
                        .tag(opt.value)
                }
            }
            .pickerStyle(.inline)
            .labelsHidden()

            extraActions()
        } label: {
            triggerLabel
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .menuIndicator(.hidden)
        .frame(maxWidth: style.expandWidth ? .infinity : nil, alignment: .leading)
        .fixedSize(horizontal: !style.expandWidth, vertical: true)
        .onHover { hovering = $0 && isEnabled }
        .accessibilityLabel(accessibilityTitle)
        .accessibilityValue(selectedOption?.title ?? placeholder)
        .accessibilityHint("按下空格或回车展开选项菜单")
    }

    private var triggerLabel: some View {
        let shape = RoundedRectangle(cornerRadius: style.radius, style: .continuous)
        return HStack(spacing: 6) {
            if let dot = selectedOption?.statusDot {
                Circle()
                    .fill(dot)
                    .frame(width: 6.5, height: 6.5)
                    .accessibilityHidden(true)
            } else if let leadingIcon {
                Image(systemName: leadingIcon)
                    .font(.system(size: style.fontSize - 1, weight: .medium))
                    .foregroundStyle(.secondary)
                    .accessibilityHidden(true)
            }

            Text(selectedOption?.title ?? placeholder)
                .font(.system(size: style.fontSize, weight: .medium))
                .foregroundStyle(selectedOption == nil ? .tertiary : .primary)
                .lineLimit(1)
                .truncationMode(.middle)

            if style.expandWidth {
                Spacer(minLength: 6)
            }

            Image(systemName: "chevron.up.chevron.down")
                .font(.system(size: 9.5, weight: .semibold))
                .foregroundStyle(.secondary.opacity(hovering ? 0.95 : 0.72))
                .accessibilityHidden(true)
        }
        .padding(.horizontal, style.horizontalPadding)
        .frame(maxWidth: style.expandWidth ? .infinity : nil, alignment: .leading)
        .frame(height: style.height)
        .background(shape.fill(surfaceFill))
        .overlay(shape.strokeBorder(borderColor, lineWidth: 1))
        .shadow(
            color: .black.opacity(reduceTransparency || colorScheme == .dark ? 0 : 0.035),
            radius: 1.5,
            y: 0.5
        )
        .opacity(isEnabled ? 1 : 0.45)
        .contentShape(shape)
        .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
    }

    private var surfaceFill: Color {
        if style == .field {
            return hovering ? Theme.controlSurfaceHover : Theme.controlSurface
        }
        return hovering
            ? Color.primary.opacity(colorScheme == .dark ? 0.11 : 0.08)
            : Theme.surfaceMuted
    }

    private var borderColor: Color {
        if hovering {
            return Color.primary.opacity(colorScheme == .dark ? 0.22 : 0.18)
        }
        return style == .field
            ? Theme.controlBorder
            : Color.primary.opacity(colorScheme == .dark ? 0.10 : 0.09)
    }
}

extension DropdownPicker where ExtraActions == EmptyView {
    init(
        _ accessibilityTitle: String,
        options: [DropdownOption<Value>],
        selection: Binding<Value>,
        style: DropdownSurfaceStyle = .pill,
        placeholder: String = "请选择",
        leadingIcon: String? = nil
    ) {
        self.accessibilityTitle = accessibilityTitle
        self.options = options
        self._selection = selection
        self.style = style
        self.placeholder = placeholder
        self.leadingIcon = leadingIcon
        self.extraActions = { EmptyView() }
    }
}

/// Action-menu pill (e.g., "快速选择" on MySettingsPage) with unified toolbar height & hover surface.
struct MenuPill<Content: View>: View {
    let title: String
    var systemImage: String? = nil
    var accessibilityTitle: String? = nil
    @ViewBuilder var content: () -> Content

    @State private var hovering = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 7, style: .continuous)
        Menu {
            content()
        } label: {
            HStack(spacing: 5) {
                if let systemImage {
                    Image(systemName: systemImage)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(.secondary)
                        .accessibilityHidden(true)
                }
                Text(title)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                Image(systemName: "chevron.down")
                    .font(.system(size: 9, weight: .semibold))
                    .foregroundStyle(.secondary.opacity(hovering ? 0.95 : 0.72))
                    .accessibilityHidden(true)
            }
            .padding(.horizontal, 9)
            .frame(height: 26)
            .background(
                shape.fill(hovering
                    ? Color.primary.opacity(colorScheme == .dark ? 0.11 : 0.08)
                    : Theme.surfaceMuted)
            )
            .overlay(
                shape.strokeBorder(
                    Color.primary.opacity(hovering ? 0.18 : 0.09),
                    lineWidth: 1
                )
            )
            .opacity(isEnabled ? 1 : 0.45)
            .contentShape(shape)
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .menuIndicator(.hidden)
        .fixedSize()
        .onHover { hovering = $0 && isEnabled }
        .accessibilityLabel(accessibilityTitle ?? title)
    }
}

/// Consistent icon-only overflow trigger (`•••`) that enforces `.menuIndicator(.hidden)`,
/// a 28×28 rounded hover hit target, optional 6pt update dot, and a mandatory VoiceOver label.
struct OverflowMenuButton<Content: View>: View {
    let accessibilityLabel: String
    var helpText: String? = nil
    var badgeDot: Color? = nil
    var size: CGFloat = 28
    @ViewBuilder var content: () -> Content

    @State private var hovering = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 7, style: .continuous)
        Menu {
            content()
        } label: {
            ZStack(alignment: .topTrailing) {
                Image(systemName: "ellipsis")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(hovering ? .primary : .secondary)
                    .frame(width: size, height: size)
                    .background(
                        shape.fill(hovering
                            ? Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.075)
                            : Color.clear)
                    )
                    .overlay(
                        shape.strokeBorder(
                            hovering ? Color.primary.opacity(0.10) : Color.clear,
                            lineWidth: 1
                        )
                    )
                if let badgeDot {
                    Circle()
                        .fill(badgeDot)
                        .frame(width: 6, height: 6)
                        .offset(x: -3, y: 3)
                        .accessibilityHidden(true)
                }
            }
            .contentShape(shape)
            .opacity(isEnabled ? 1 : 0.45)
            .animation(Theme.motion(Theme.hover, reduce: reduceMotion), value: hovering)
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .menuIndicator(.hidden)
        .fixedSize()
        .onHover { hovering = $0 && isEnabled }
        .accessibilityLabel(accessibilityLabel)
        .help(helpText ?? accessibilityLabel)
    }
}
