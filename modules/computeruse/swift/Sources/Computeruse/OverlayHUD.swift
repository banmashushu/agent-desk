import AppKit
import CoreGraphics
import Foundation
import QuartzCore

// NonActivatingPanel never steals keyboard focus or activates Agent Desk,
// even when the user clicks its Stop button.
private final class NonActivatingPanel: NSPanel {
    override var canBecomeKey: Bool { false }
    override var canBecomeMain: Bool { false }
}

private final class VirtualCursorView: NSView {
    private let tagLabel = NSTextField(labelWithString: "")
    private let tagPill = NSView()
    private let pointerLayer = CAShapeLayer()
    private let rippleLayer = CAShapeLayer()

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        layer?.backgroundColor = NSColor.clear.cgColor

        // Expanding click ripple centered at tip (x=40, y=frame.height-40)
        let tip = CGPoint(x: 40, y: frameRect.height - 40)
        rippleLayer.bounds = CGRect(x: 0, y: 0, width: 36, height: 36)
        rippleLayer.position = tip
        rippleLayer.path = CGPath(ellipseIn: CGRect(x: 0, y: 0, width: 36, height: 36), transform: nil)
        rippleLayer.fillColor = NSColor.systemIndigo.withAlphaComponent(0.18).cgColor
        rippleLayer.strokeColor = NSColor.systemCyan.withAlphaComponent(0.95).cgColor
        rippleLayer.lineWidth = 2.0
        rippleLayer.opacity = 0
        layer?.addSublayer(rippleLayer)

        // Stylized macOS-like virtual pointer with tip at (40, frame.height-40)
        let path = CGMutablePath()
        path.move(to: tip)
        path.addLine(to: CGPoint(x: tip.x, y: tip.y - 22))
        path.addLine(to: CGPoint(x: tip.x + 6, y: tip.y - 16))
        path.addLine(to: CGPoint(x: tip.x + 11, y: tip.y - 25))
        path.addLine(to: CGPoint(x: tip.x + 14.5, y: tip.y - 23.2))
        path.addLine(to: CGPoint(x: tip.x + 9.5, y: tip.y - 14.5))
        path.addLine(to: CGPoint(x: tip.x + 17, y: tip.y - 14.5))
        path.closeSubpath()

        pointerLayer.path = path
        pointerLayer.fillColor = NSColor.systemIndigo.cgColor
        pointerLayer.strokeColor = NSColor.white.cgColor
        pointerLayer.lineWidth = 1.6
        pointerLayer.lineJoin = .round
        pointerLayer.shadowColor = NSColor.black.cgColor
        pointerLayer.shadowOpacity = 0.35
        pointerLayer.shadowRadius = 4
        pointerLayer.shadowOffset = CGSize(width: 0, height: -2)
        layer?.addSublayer(pointerLayer)

        // Floating tag badge next to the virtual pointer
        tagPill.wantsLayer = true
        tagPill.layer?.backgroundColor = NSColor.systemIndigo.withAlphaComponent(0.94).cgColor
        tagPill.layer?.cornerRadius = 9
        tagPill.layer?.borderWidth = 0.8
        tagPill.layer?.borderColor = NSColor.white.withAlphaComponent(0.35).cgColor
        addSubview(tagPill)

        tagLabel.font = NSFont.systemFont(ofSize: 11, weight: .semibold)
        tagLabel.textColor = .white
        tagLabel.lineBreakMode = .byTruncatingTail
        tagPill.addSubview(tagLabel)

        updateLabel("Agent")
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) not supported") }

    func updateLabel(_ text: String) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        tagLabel.stringValue = trimmed.isEmpty ? "Agent" : trimmed
        tagLabel.sizeToFit()
        let w = min(max(tagLabel.frame.width + 14, 48), 150)
        let h: CGFloat = 19
        tagPill.frame = NSRect(x: 56, y: bounds.height - 68, width: w, height: h)
        tagLabel.frame = NSRect(x: 7, y: 2, width: w - 14, height: 15)
    }

    func playRipple() {
        rippleLayer.removeAllAnimations()
        let scale = CABasicAnimation(keyPath: "transform.scale")
        scale.fromValue = 0.25
        scale.toValue = 2.1
        let fade = CABasicAnimation(keyPath: "opacity")
        fade.fromValue = 0.95
        fade.toValue = 0.0
        let group = CAAnimationGroup()
        group.animations = [scale, fade]
        group.duration = 0.55
        group.timingFunction = CAMediaTimingFunction(name: .easeOut)
        group.isRemovedOnCompletion = true
        rippleLayer.opacity = 0
        rippleLayer.add(group, forKey: "ripple")
    }
}

private final class StatusBannerView: NSView {
    private let effectView = NSVisualEffectView()
    private let dotView = NSView()
    private let titleLabel = NSTextField(labelWithString: "")
    private let subLabel = NSTextField(labelWithString: "")
    private let stopButton = NSButton(title: "停止", target: nil, action: nil)
    private var onStopClick: (() -> Void)?

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        layer?.backgroundColor = NSColor.clear.cgColor

        effectView.frame = bounds
        effectView.autoresizingMask = [.width, .height]
        effectView.material = .hudWindow
        effectView.blendingMode = .behindWindow
        effectView.state = .active
        effectView.wantsLayer = true
        effectView.layer?.cornerRadius = 19
        effectView.layer?.masksToBounds = true
        effectView.layer?.borderWidth = 1
        effectView.layer?.borderColor = NSColor.white.withAlphaComponent(0.18).cgColor
        addSubview(effectView)

        dotView.wantsLayer = true
        dotView.layer?.backgroundColor = NSColor.systemGreen.cgColor
        dotView.layer?.cornerRadius = 4.5
        effectView.addSubview(dotView)

        let pulse = CABasicAnimation(keyPath: "opacity")
        pulse.fromValue = 1.0
        pulse.toValue = 0.3
        pulse.duration = 0.9
        pulse.autoreverses = true
        pulse.repeatCount = .infinity
        dotView.layer?.add(pulse, forKey: "pulse")

        titleLabel.font = NSFont.systemFont(ofSize: 12.5, weight: .semibold)
        titleLabel.textColor = .labelColor
        titleLabel.lineBreakMode = .byTruncatingTail
        effectView.addSubview(titleLabel)

        subLabel.font = NSFont.systemFont(ofSize: 11.5, weight: .regular)
        subLabel.textColor = .secondaryLabelColor
        subLabel.lineBreakMode = .byTruncatingMiddle
        effectView.addSubview(subLabel)

        stopButton.bezelStyle = .rounded
        stopButton.isBordered = false
        stopButton.wantsLayer = true
        stopButton.layer?.backgroundColor = NSColor.systemRed.withAlphaComponent(0.9).cgColor
        stopButton.layer?.cornerRadius = 11
        stopButton.attributedTitle = NSAttributedString(
            string: "停止",
            attributes: [
                .foregroundColor: NSColor.white,
                .font: NSFont.systemFont(ofSize: 11, weight: .semibold),
            ]
        )
        stopButton.target = self
        stopButton.action = #selector(handleStop)
        effectView.addSubview(stopButton)
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) not supported") }

    func configure(title: String, subtitle: String, onStop: (() -> Void)?) -> CGFloat {
        onStopClick = onStop
        titleLabel.stringValue = title
        titleLabel.sizeToFit()
        subLabel.stringValue = subtitle
        subLabel.sizeToFit()

        let hasSub = !subtitle.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        let titleW = min(titleLabel.frame.width, 230)
        let subW = hasSub ? min(subLabel.frame.width, 190) : 0
        let stopW: CGFloat = 48
        let totalW = 14 + 9 + 8 + titleW + (hasSub ? 8 + subW : 0) + 12 + stopW + 10
        let clampedW = min(max(totalW, 240), 540)

        frame = NSRect(x: 0, y: 0, width: clampedW, height: 38)
        effectView.frame = bounds
        dotView.frame = NSRect(x: 14, y: 14.5, width: 9, height: 9)
        titleLabel.frame = NSRect(x: 31, y: 10, width: titleW, height: 18)
        if hasSub {
            subLabel.isHidden = false
            subLabel.frame = NSRect(x: 31 + titleW + 8, y: 10.5, width: min(subW, clampedW - (31 + titleW + 8 + stopW + 22)), height: 16)
        } else {
            subLabel.isHidden = true
        }
        stopButton.frame = NSRect(x: clampedW - stopW - 8, y: 8, width: stopW, height: 22)
        return clampedW
    }

    @objc private func handleStop() {
        onStopClick?()
    }
}

/// OverlayHUD manages the Codex-style non-activating top status pill and
/// click-through virtual pointer overlay on macOS.
final class OverlayHUD {
    static let shared = OverlayHUD()

    private let lock = NSLock()
    private var stopHandler: (() -> Void)?

    // Main-thread UI state
    private var bannerPanel: NonActivatingPanel?
    private var bannerView: StatusBannerView?
    private var cursorPanel: NonActivatingPanel?
    private var cursorView: VirtualCursorView?
    private var cursorHideWork: DispatchWorkItem?

    func setStopHandler(_ handler: @escaping () -> Void) {
        lock.lock()
        stopHandler = handler
        lock.unlock()
    }

    private func invokeStop() {
        lock.lock()
        let fn = stopHandler
        lock.unlock()
        hide()
        fn?()
    }

    func showBanner(title: String, subtitle: String) {
        DispatchQueue.main.async { [weak self] in
            guard let self = self else { return }
            let screen = NSScreen.main ?? NSScreen.screens.first
            guard let visible = screen?.visibleFrame else { return }

            let view = self.bannerView ?? StatusBannerView(frame: NSRect(x: 0, y: 0, width: 320, height: 38))
            let width = view.configure(title: title, subtitle: subtitle) { [weak self] in
                self?.invokeStop()
            }
            self.bannerView = view

            let originX = visible.midX - width / 2
            let originY = visible.maxY - 48
            let frame = NSRect(x: originX, y: originY, width: width, height: 38)

            if let panel = self.bannerPanel {
                panel.setFrame(frame, display: true, animate: true)
                panel.orderFrontRegardless()
            } else {
                let panel = NonActivatingPanel(
                    contentRect: frame,
                    styleMask: [.borderless, .nonactivatingPanel],
                    backing: .buffered,
                    defer: false
                )
                panel.isFloatingPanel = true
                panel.level = .statusBar
                panel.isOpaque = false
                panel.backgroundColor = .clear
                panel.hasShadow = true
                panel.hidesOnDeactivate = false
                panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .ignoresCycle]
                panel.contentView = view
                panel.alphaValue = 0
                panel.orderFrontRegardless()
                NSAnimationContext.runAnimationGroup { ctx in
                    ctx.duration = 0.18
                    panel.animator().alphaValue = 1
                }
                self.bannerPanel = panel
            }
        }
    }

    func showVirtualCursor(cgX: Double, cgY: Double, label: String, ripple: Bool) {
        DispatchQueue.main.async { [weak self] in
            guard let self = self else { return }
            // Convert CG top-left coordinates to AppKit bottom-left screen coordinates.
            let primaryH = NSScreen.screens.first(where: { $0.frame.origin == .zero })?.frame.height
                ?? NSScreen.main?.frame.height
                ?? 900
            let nsX = CGFloat(cgX)
            let nsY = primaryH - CGFloat(cgY)

            let panelSize = NSSize(width: 220, height: 110)
            // Tip of pointer in VirtualCursorView is at (40, panelSize.height - 40) = (40, 70).
            let targetOrigin = NSPoint(x: nsX - 40, y: nsY - (panelSize.height - 40))
            let targetFrame = NSRect(origin: targetOrigin, size: panelSize)

            let view = self.cursorView ?? VirtualCursorView(frame: NSRect(origin: .zero, size: panelSize))
            view.updateLabel(label)
            self.cursorView = view

            if let panel = self.cursorPanel {
                panel.orderFrontRegardless()
                NSAnimationContext.runAnimationGroup { ctx in
                    ctx.duration = 0.22
                    ctx.timingFunction = CAMediaTimingFunction(name: .easeInEaseOut)
                    panel.animator().setFrame(targetFrame, display: true)
                    panel.animator().alphaValue = 1
                }
            } else {
                let panel = NonActivatingPanel(
                    contentRect: targetFrame,
                    styleMask: [.borderless, .nonactivatingPanel],
                    backing: .buffered,
                    defer: false
                )
                panel.isFloatingPanel = true
                panel.level = .screenSaver
                panel.isOpaque = false
                panel.backgroundColor = .clear
                panel.hasShadow = false
                panel.ignoresMouseEvents = true
                panel.hidesOnDeactivate = false
                panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .ignoresCycle]
                panel.contentView = view
                panel.alphaValue = 0
                panel.orderFrontRegardless()
                NSAnimationContext.runAnimationGroup { ctx in
                    ctx.duration = 0.16
                    panel.animator().alphaValue = 1
                }
                self.cursorPanel = panel
            }

            if ripple {
                view.playRipple()
            }

            self.cursorHideWork?.cancel()
            let work = DispatchWorkItem { [weak self] in
                self?.hideCursorOnly()
            }
            self.cursorHideWork = work
            DispatchQueue.main.asyncAfter(deadline: .now() + 6.0, execute: work)
        }
    }

    private func hideCursorOnly() {
        guard let panel = cursorPanel else { return }
        NSAnimationContext.runAnimationGroup({ ctx in
            ctx.duration = 0.2
            panel.animator().alphaValue = 0
        }, completionHandler: { [weak self] in
            if self?.cursorPanel?.alphaValue == 0 {
                self?.cursorPanel?.orderOut(nil)
            }
        })
    }

    func hide() {
        DispatchQueue.main.async { [weak self] in
            guard let self = self else { return }
            self.cursorHideWork?.cancel()
            self.cursorHideWork = nil
            if let bp = self.bannerPanel {
                NSAnimationContext.runAnimationGroup({ ctx in
                    ctx.duration = 0.18
                    bp.animator().alphaValue = 0
                }, completionHandler: {
                    bp.orderOut(nil)
                })
                self.bannerPanel = nil
                self.bannerView = nil
            }
            self.hideCursorOnly()
        }
    }
}
