import AppKit
import ApplicationServices
import CoreGraphics
import Foundation
import ScreenCaptureKit

public func makeController() -> any Controller {
    MacComputerController()
}

/// Raised when ScreenCaptureKit reports a window owner other than the
/// policy-checked app; never fall back to another capture path on this.
private struct WindowOwnershipError: Error {
    let message: String
}

private enum CUError: LocalizedError {
    case message(String)
    var errorDescription: String? {
        switch self {
        case .message(let m): return m
        }
    }
}

private final class MacComputerController: Controller {
    private let lock = NSLock()
    // bundleID (lowercased) -> (ref -> AXUIElement)
    private var axRefs: [String: [String: AXUIElement]] = [:]

    func checkPermissions() throws -> PermissionStatus {
        let screen = CGPreflightScreenCaptureAccess()
        let ax = AXIsProcessTrusted()
        return PermissionStatus(screenRecording: screen, accessibility: ax)
    }

    func requestPermissions(screen: Bool, accessibility: Bool) throws -> PermissionStatus {
        if screen {
            _ = CGRequestScreenCaptureAccess()
            if !CGPreflightScreenCaptureAccess() {
                if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture") {
                    DispatchQueue.main.async { NSWorkspace.shared.open(url) }
                }
            }
        }
        if accessibility {
            let opts = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary
            _ = AXIsProcessTrustedWithOptions(opts)
            if !AXIsProcessTrusted() {
                if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility") {
                    DispatchQueue.main.async { NSWorkspace.shared.open(url) }
                }
            }
        }
        return PermissionStatus(
            screenRecording: CGPreflightScreenCaptureAccess(),
            accessibility: AXIsProcessTrusted()
        )
    }

    func listApps() throws -> [AppInfo] {
        let apps = NSWorkspace.shared.runningApplications
        var out: [AppInfo] = []
        for app in apps {
            guard app.activationPolicy == .regular else { continue }
            guard let bid = app.bundleIdentifier, !bid.isEmpty else { continue }
            let name = app.localizedName ?? bid
            out.append(AppInfo(
                name: name,
                bundleID: bid,
                pid: Int(app.processIdentifier),
                active: app.isActive
            ))
        }
        out.sort { $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending }
        return out
    }

    func listWindows(bundleID: String) throws -> [WindowInfo] {
        let filterBID = bundleID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        var pidToBID: [pid_t: String] = [:]
        for app in NSWorkspace.shared.runningApplications {
            if let bid = app.bundleIdentifier, !bid.isEmpty {
                pidToBID[app.processIdentifier] = bid
            }
        }
        guard let rawList = CGWindowListCopyWindowInfo([.optionAll, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] else {
            return []
        }
        var out: [WindowInfo] = []
        for item in rawList {
            let layer = (item[kCGWindowLayer as String] as? Int) ?? 0
            if layer != 0 { continue }
            let alpha = (item[kCGWindowAlpha as String] as? Double) ?? 1.0
            if alpha <= 0.01 { continue }
            guard let pidNum = item[kCGWindowOwnerPID as String] as? Int32 else { continue }
            guard let bid = pidToBID[pidNum] else { continue }
            if !filterBID.isEmpty && bid.lowercased() != filterBID { continue }
            guard let wid = item[kCGWindowNumber as String] as? Int else { continue }
            var rect = CGRect.zero
            if let boundsDict = item[kCGWindowBounds as String] as? NSDictionary {
                CGRectMakeWithDictionaryRepresentation(boundsDict, &rect)
            }
            // Skip macOS menu-bar / status-strip backing windows (typically 30-38px tall with empty title).
            if rect.width < 50 || rect.height < 50 { continue }
            let title = (item[kCGWindowName as String] as? String) ?? ""
            let onScreen = (item[kCGWindowIsOnscreen as String] as? Bool) ?? false
            out.append(WindowInfo(
                windowID: wid,
                title: title,
                bundleID: bid,
                pid: Int(pidNum),
                x: Double(rect.origin.x),
                y: Double(rect.origin.y),
                width: Double(rect.size.width),
                height: Double(rect.size.height),
                onScreen: onScreen
            ))
        }
        return out
    }

    func uiTree(bundleID: String, maxDepth: Int) throws -> String {
        guard AXIsProcessTrusted() else {
            throw CUError.message("macOS Accessibility permission is not granted for Agent Desk")
        }
        let app = try findRunningApp(bundleID: bundleID)
        let depthLimit = max(1, min(maxDepth > 0 ? maxDepth : 6, 12))
        let maxNodes = 250
        let root = AXUIElementCreateApplication(app.processIdentifier)

        var lines: [String] = []
        var refMap: [String: AXUIElement] = [:]
        var nextRef = 0

        func walk(_ el: AXUIElement, depth: Int) {
            if depth > depthLimit || lines.count >= maxNodes { return }
            let role = axString(el, kAXRoleAttribute)
            let title = axString(el, kAXTitleAttribute)
            let desc = axString(el, kAXDescriptionAttribute)
            let val = axString(el, kAXValueAttribute)
            let label = !title.isEmpty ? title : desc
            let actions = axActions(el)
            let rect = axRect(el)

            let interestingActions = actions.filter {
                $0 == (kAXPressAction as String) ||
                $0 == (kAXConfirmAction as String) ||
                $0 == (kAXShowMenuAction as String) ||
                $0 == (kAXIncrementAction as String) ||
                $0 == (kAXDecrementAction as String)
            }
            let isEditable = role == "AXTextField" || role == "AXTextArea" || role == "AXSearchField" || role == "AXComboBox"
            let shouldEmit = !role.isEmpty && (
                !interestingActions.isEmpty ||
                isEditable ||
                !label.isEmpty ||
                !val.isEmpty ||
                role == "AXWindow" ||
                role == "AXSheet"
            )

            var nextDepth = depth
            if shouldEmit && role != "AXApplication" {
                let indent = String(repeating: "  ", count: min(depth, 8))
                var parts: [String] = []
                if !interestingActions.isEmpty || isEditable {
                    nextRef += 1
                    let ref = "ax\(nextRef)"
                    refMap[ref] = el
                    parts.append("[\(ref)]")
                }
                parts.append(role)
                if !label.isEmpty {
                    parts.append("\"\(truncate(label, 80))\"")
                }
                if !val.isEmpty && val != label {
                    parts.append("value=\"\(truncate(val, 80))\"")
                }
                if !interestingActions.isEmpty {
                    parts.append("actions=[\(interestingActions.joined(separator: ","))]")
                }
                if let r = rect, r.width > 0 && r.height > 0 {
                    parts.append(String(format: "rect=(%.0f,%.0f,%.0f,%.0f)", r.origin.x, r.origin.y, r.size.width, r.size.height))
                }
                lines.append(indent + parts.joined(separator: " "))
                nextDepth = depth + 1
            }

            if depth < depthLimit {
                for child in axChildren(el) {
                    walk(child, depth: nextDepth)
                    if lines.count >= maxNodes { return }
                }
            }
        }

        walk(root, depth: 0)
        lock.lock()
        axRefs[bundleID.lowercased()] = refMap
        lock.unlock()

        if lines.isEmpty {
            return "(no accessible UI elements found for \(bundleID))"
        }
        if lines.count >= maxNodes {
            lines.append("... (truncated at \(maxNodes) nodes)")
        }
        return lines.joined(separator: "\n")
    }

    func screenshot(bundleID: String, windowID: Int, maxWidth: Int) throws -> Data {
        guard CGPreflightScreenCaptureAccess() else {
            throw CUError.message("macOS Screen Recording permission is not granted for Agent Desk")
        }
        let targetWID = try resolveWindowID(bundleID: bundleID, windowID: windowID)
        // Re-check ownership immediately before capture so a window that was
        // closed (or whose ID now resolves to another process) is refused.
        let ownerPIDs = try verifyWindowOwner(bundleID: bundleID, windowID: targetWID)
        let cgImage: CGImage
        var scImage: CGImage?
        if #available(macOS 14.0, *) {
            do {
                scImage = try captureWithScreenCaptureKit(windowID: CGWindowID(targetWID), ownerPIDs: ownerPIDs)
            } catch let err as WindowOwnershipError {
                throw CUError.message(err.message)
            } catch {
                scImage = nil
            }
        }
        if let scImg = scImage {
            cgImage = scImg
        } else {
            _ = try verifyWindowOwner(bundleID: bundleID, windowID: targetWID)
            guard let legacy = CGWindowListCreateImage(.null, .optionIncludingWindow, CGWindowID(targetWID), [.boundsIgnoreFraming, .bestResolution]) else {
                throw CUError.message("failed to capture background window \(targetWID) for \(bundleID)")
            }
            cgImage = legacy
        }
        return try encodePNG(cgImage, maxWidth: maxWidth > 0 ? maxWidth : 1280)
    }

    func performAction(bundleID: String, ref: String, action: String) throws {
        guard AXIsProcessTrusted() else {
            throw CUError.message("macOS Accessibility permission is not granted for Agent Desk")
        }
        let el = try lookupRef(bundleID: bundleID, ref: ref)
        let act = action.trimmingCharacters(in: .whitespacesAndNewlines)
        let actionName = act.isEmpty ? (kAXPressAction as String) : act
        if let rect = axRect(el), rect.width > 0 && rect.height > 0 {
            OverlayHUD.shared.showVirtualCursor(
                cgX: Double(rect.midX),
                cgY: Double(rect.midY),
                label: "Agent · \(actionName)",
                ripple: true
            )
        }
        let err = AXUIElementPerformAction(el, actionName as CFString)
        if err != .success {
            throw CUError.message("AXUIElementPerformAction(\(actionName)) failed on \(ref): code \(err.rawValue)")
        }
    }

    func setValue(bundleID: String, ref: String, value: String) throws {
        guard AXIsProcessTrusted() else {
            throw CUError.message("macOS Accessibility permission is not granted for Agent Desk")
        }
        let el = try lookupRef(bundleID: bundleID, ref: ref)
        if let rect = axRect(el), rect.width > 0 && rect.height > 0 {
            OverlayHUD.shared.showVirtualCursor(
                cgX: Double(rect.midX),
                cgY: Double(rect.midY),
                label: "Agent · 输入",
                ripple: true
            )
        }
        let err = AXUIElementSetAttributeValue(el, kAXValueAttribute as CFString, value as CFTypeRef)
        if err != .success {
            throw CUError.message("AXUIElementSetAttributeValue(AXValue) failed on \(ref): code \(err.rawValue)")
        }
    }

    func click(bundleID: String, windowID: Int, x: Double, y: Double, button: String, clicks: Int, allowForeground: Bool) throws {
        guard AXIsProcessTrusted() else {
            throw CUError.message("macOS Accessibility permission is not granted for Agent Desk")
        }
        let app = try findRunningApp(bundleID: bundleID)
        let point = CGPoint(x: x, y: y)
        OverlayHUD.shared.showVirtualCursor(cgX: x, cgY: y, label: "Agent · 点击", ripple: true)
        let btnLower = button.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let (downType, upType, cgButton): (CGEventType, CGEventType, CGMouseButton) = {
            switch btnLower {
            case "right": return (.rightMouseDown, .rightMouseUp, .right)
            case "middle": return (.otherMouseDown, .otherMouseUp, .center)
            default: return (.leftMouseDown, .leftMouseUp, .left)
            }
        }()
        let count = max(1, min(clicks > 0 ? clicks : 1, 3))

        let postClick: (_ toHID: Bool) throws -> Void = { toHID in
            for i in 1...count {
                guard let down = CGEvent(mouseEventSource: nil, mouseType: downType, mouseCursorPosition: point, mouseButton: cgButton),
                      let up = CGEvent(mouseEventSource: nil, mouseType: upType, mouseCursorPosition: point, mouseButton: cgButton) else {
                    throw CUError.message("failed to create CGEvent for mouse click")
                }
                down.setIntegerValueField(.mouseEventClickState, value: Int64(i))
                up.setIntegerValueField(.mouseEventClickState, value: Int64(i))
                if toHID {
                    down.post(tap: .cghidEventTap)
                    usleep(12_000)
                    up.post(tap: .cghidEventTap)
                } else {
                    // Background Tier 2: deliver straight to target PID; zero cursor warp, zero focus steal.
                    down.postToPid(app.processIdentifier)
                    usleep(12_000)
                    up.postToPid(app.processIdentifier)
                }
                if i < count { usleep(25_000) }
            }
        }

        if allowForeground {
            try withForegroundRestore(target: app, restoreCursor: true) {
                try postClick(true)
            }
        } else {
            try postClick(false)
        }
    }

    func typeText(bundleID: String, text: String, allowForeground: Bool) throws {
        guard AXIsProcessTrusted() else {
            throw CUError.message("macOS Accessibility permission is not granted for Agent Desk")
        }
        let app = try findRunningApp(bundleID: bundleID)
        let utf16 = Array(text.utf16)

        let postText: (_ toHID: Bool) throws -> Void = { toHID in
            let chunkSize = 20
            var idx = 0
            while idx < utf16.count {
                let end = min(idx + chunkSize, utf16.count)
                var slice = Array(utf16[idx..<end])
                guard let down = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: true),
                      let up = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: false) else {
                    throw CUError.message("failed to create CGEvent for text input")
                }
                down.keyboardSetUnicodeString(stringLength: slice.count, unicodeString: &slice)
                up.keyboardSetUnicodeString(stringLength: slice.count, unicodeString: &slice)
                if toHID {
                    down.post(tap: .cghidEventTap)
                    up.post(tap: .cghidEventTap)
                } else {
                    down.postToPid(app.processIdentifier)
                    up.postToPid(app.processIdentifier)
                }
                usleep(5_000)
                idx = end
            }
        }

        if allowForeground {
            try withForegroundRestore(target: app, restoreCursor: false) {
                try postText(true)
            }
        } else {
            try postText(false)
        }
    }

    func pressKey(bundleID: String, combo: String, allowForeground: Bool) throws {
        guard AXIsProcessTrusted() else {
            throw CUError.message("macOS Accessibility permission is not granted for Agent Desk")
        }
        let app = try findRunningApp(bundleID: bundleID)
        let (keyCode, flags) = try parseKeyCombo(combo)

        let postKey: (_ toHID: Bool) throws -> Void = { toHID in
            guard let down = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: true),
                  let up = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: false) else {
                throw CUError.message("failed to create CGEvent for key \(combo)")
            }
            down.flags = flags
            up.flags = flags
            if toHID {
                down.post(tap: .cghidEventTap)
                usleep(10_000)
                up.post(tap: .cghidEventTap)
            } else {
                down.postToPid(app.processIdentifier)
                usleep(10_000)
                up.postToPid(app.processIdentifier)
            }
        }

        if allowForeground {
            try withForegroundRestore(target: app, restoreCursor: false) {
                try postKey(true)
            }
        } else {
            try postKey(false)
        }
    }

    func scroll(bundleID: String, x: Double, y: Double, dx: Double, dy: Double, allowForeground: Bool) throws {
        guard AXIsProcessTrusted() else {
            throw CUError.message("macOS Accessibility permission is not granted for Agent Desk")
        }
        let app = try findRunningApp(bundleID: bundleID)
        let point = CGPoint(x: x, y: y)
        OverlayHUD.shared.showVirtualCursor(cgX: x, cgY: y, label: "Agent · 滚动", ripple: false)

        let postScroll: (_ toHID: Bool) throws -> Void = { toHID in
            guard let ev = CGEvent(scrollWheelEvent2Source: nil, units: .pixel, wheelCount: 2, wheel1: Int32(-dy), wheel2: Int32(-dx), wheel3: 0) else {
                throw CUError.message("failed to create CGEvent for scroll")
            }
            ev.location = point
            if toHID {
                CGWarpMouseCursorPosition(point)
                ev.post(tap: .cghidEventTap)
            } else {
                ev.postToPid(app.processIdentifier)
            }
        }

        if allowForeground {
            try withForegroundRestore(target: app, restoreCursor: true) {
                try postScroll(true)
            }
        } else {
            try postScroll(false)
        }
    }

    func setStopHandler(onStop: @escaping @Sendable () -> Void) throws {
        OverlayHUD.shared.setStopHandler(onStop)
    }

    func showStatusHUD(title: String, subtitle: String) throws {
        OverlayHUD.shared.showBanner(title: title, subtitle: subtitle)
    }

    func hideStatusHUD() throws {
        OverlayHUD.shared.hide()
    }

    func showVirtualCursor(x: Double, y: Double, label: String, ripple: Bool) throws {
        OverlayHUD.shared.showVirtualCursor(cgX: x, cgY: y, label: label, ripple: ripple)
    }

    // MARK: - Helpers

    private func findRunningApp(bundleID: String) throws -> NSRunningApplication {
        let norm = bundleID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !norm.isEmpty else {
            throw CUError.message("bundle_id is required")
        }
        if let match = NSWorkspace.shared.runningApplications.first(where: { $0.bundleIdentifier?.lowercased() == norm }) {
            return match
        }
        throw CUError.message("application \(bundleID) is not running")
    }

    /// Returns the PIDs of running apps whose bundle identifier equals bundleID
    /// (case-insensitive). Several instances of one app may run at once.
    private func runningPIDs(bundleID: String) -> Set<pid_t> {
        let norm = bundleID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !norm.isEmpty else { return [] }
        var pids = Set<pid_t>()
        for app in NSWorkspace.shared.runningApplications where app.bundleIdentifier?.lowercased() == norm {
            pids.insert(app.processIdentifier)
        }
        return pids
    }

    /// Verifies, from the system window server, that windowID exists right now
    /// and is owned by a process of bundleID. Returns the allowed owner PIDs.
    /// Closed windows, windows without an owner PID and windows owned by any
    /// other app are rejected.
    @discardableResult
    private func verifyWindowOwner(bundleID: String, windowID: Int) throws -> Set<pid_t> {
        guard windowID > 0 else {
            throw CUError.message("invalid window id \(windowID)")
        }
        let pids = runningPIDs(bundleID: bundleID)
        guard !pids.isEmpty else {
            throw CUError.message("application \(bundleID) is not running")
        }
        guard let info = CGWindowListCopyWindowInfo([.optionIncludingWindow], CGWindowID(windowID)) as? [[String: Any]],
              let item = info.first(where: { ($0[kCGWindowNumber as String] as? Int) == windowID }) else {
            throw CUError.message("window \(windowID) is closed or unavailable; refusing to capture")
        }
        guard let ownerPID = item[kCGWindowOwnerPID as String] as? Int32 else {
            throw CUError.message("window \(windowID) has no attributable owner process; refusing to capture")
        }
        guard pids.contains(ownerPID) else {
            throw CUError.message("window \(windowID) does not belong to \(bundleID); refusing to capture")
        }
        return pids
    }

    private func resolveWindowID(bundleID: String, windowID: Int) throws -> Int {
        if windowID > 0 {
            try verifyWindowOwner(bundleID: bundleID, windowID: windowID)
            return windowID
        }
        let wins = try listWindows(bundleID: bundleID)
        // Prefer titled, on-screen windows first, then largest window area.
        let best = wins.max { a, b in
            let aScore = (a.onScreen ? 2 : 0) + (a.title.isEmpty ? 0 : 1)
            let bScore = (b.onScreen ? 2 : 0) + (b.title.isEmpty ? 0 : 1)
            if aScore != bScore { return aScore < bScore }
            return (a.width * a.height) < (b.width * b.height)
        }
        if let best {
            return best.windowID
        }
        throw CUError.message("no window found for \(bundleID)")
    }

    private func lookupRef(bundleID: String, ref: String) throws -> AXUIElement {
        let key = bundleID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let refKey = ref.trimmingCharacters(in: .whitespacesAndNewlines)
        lock.lock()
        let el = axRefs[key]?[refKey]
        lock.unlock()
        guard let found = el else {
            throw CUError.message("unknown ref \(ref) for \(bundleID) (call computer_ui_tree first)")
        }
        return found
    }

    // Tier 3 opt-in helper: briefly runs an action in foreground and immediately
    // restores the user's previous frontmost app and hardware cursor coordinates.
    private func withForegroundRestore(target: NSRunningApplication, restoreCursor: Bool, _ body: () throws -> Void) throws {
        let prevApp = NSWorkspace.shared.frontmostApplication
        let prevMouse = CGEvent(source: nil)?.location
        target.activate(options: [.activateIgnoringOtherApps])
        usleep(45_000)
        defer {
            usleep(30_000)
            if restoreCursor, let pt = prevMouse {
                CGWarpMouseCursorPosition(pt)
            }
            if let prev = prevApp, prev.processIdentifier != target.processIdentifier {
                prev.activate(options: [.activateIgnoringOtherApps])
            }
        }
        try body()
    }

    @available(macOS 14.0, *)
    private func captureWithScreenCaptureKit(windowID: CGWindowID, ownerPIDs: Set<pid_t>) throws -> CGImage {
        final class Box: @unchecked Sendable {
            var img: CGImage?
            var err: Error?
        }
        let box = Box()
        let sem = DispatchSemaphore(value: 0)
        Task {
            defer { sem.signal() }
            do {
                let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: false)
                guard let win = content.windows.first(where: { $0.windowID == windowID }) else {
                    box.err = CUError.message("window \(windowID) not found in SCShareableContent")
                    return
                }
                guard let owner = win.owningApplication, ownerPIDs.contains(owner.processID) else {
                    box.err = WindowOwnershipError(message: "window \(windowID) owner does not match the requested app; refusing to capture")
                    return
                }
                let filter = SCContentFilter(desktopIndependentWindow: win)
                let cfg = SCStreamConfiguration()
                cfg.showsCursor = false
                cfg.scalesToFit = true
                cfg.width = max(1, Int(win.frame.width))
                cfg.height = max(1, Int(win.frame.height))
                box.img = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: cfg)
            } catch {
                box.err = error
            }
        }
        if sem.wait(timeout: .now() + 8.0) == .timedOut {
            throw CUError.message("ScreenCaptureKit screenshot timed out")
        }
        if let e = box.err { throw e }
        guard let img = box.img else {
            throw CUError.message("ScreenCaptureKit returned empty image")
        }
        return img
    }

    private func encodePNG(_ image: CGImage, maxWidth: Int) throws -> Data {
        let w = image.width
        let h = image.height
        var finalImage = image
        if w > maxWidth && maxWidth > 0 && w > 0 && h > 0 {
            let nw = maxWidth
            let nh = max(1, h * maxWidth / w)
            if let cs = image.colorSpace ?? CGColorSpace(name: CGColorSpace.sRGB),
               let ctx = CGContext(data: nil, width: nw, height: nh, bitsPerComponent: 8, bytesPerRow: 0, space: cs, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) {
                ctx.interpolationQuality = .medium
                ctx.draw(image, in: CGRect(x: 0, y: 0, width: nw, height: nh))
                if let resized = ctx.makeImage() {
                    finalImage = resized
                }
            }
        }
        let rep = NSBitmapImageRep(cgImage: finalImage)
        guard let data = rep.representation(using: .png, properties: [:]) else {
            throw CUError.message("failed to encode screenshot as PNG")
        }
        return data
    }
}

// MARK: - AX Helpers

private func axString(_ el: AXUIElement, _ attr: String) -> String {
    var value: CFTypeRef?
    if AXUIElementCopyAttributeValue(el, attr as CFString, &value) == .success, let s = value as? String {
        return s.trimmingCharacters(in: .whitespacesAndNewlines)
    }
    return ""
}

private func axChildren(_ el: AXUIElement) -> [AXUIElement] {
    var value: CFTypeRef?
    if AXUIElementCopyAttributeValue(el, kAXChildrenAttribute as CFString, &value) == .success,
       let arr = value as? [AXUIElement] {
        return arr
    }
    if AXUIElementCopyAttributeValue(el, kAXWindowsAttribute as CFString, &value) == .success,
       let arr = value as? [AXUIElement] {
        return arr
    }
    return []
}

private func axActions(_ el: AXUIElement) -> [String] {
    var names: CFArray?
    if AXUIElementCopyActionNames(el, &names) == .success, let list = names as? [String] {
        return list
    }
    return []
}

private func axRect(_ el: AXUIElement) -> CGRect? {
    var posRef: CFTypeRef?
    var sizeRef: CFTypeRef?
    guard AXUIElementCopyAttributeValue(el, kAXPositionAttribute as CFString, &posRef) == .success,
          AXUIElementCopyAttributeValue(el, kAXSizeAttribute as CFString, &sizeRef) == .success,
          let posVal = posRef, let sizeVal = sizeRef,
          CFGetTypeID(posVal) == AXValueGetTypeID(),
          CFGetTypeID(sizeVal) == AXValueGetTypeID() else {
        return nil
    }
    var pt = CGPoint.zero
    var sz = CGSize.zero
    AXValueGetValue(posVal as! AXValue, .cgPoint, &pt)
    AXValueGetValue(sizeVal as! AXValue, .cgSize, &sz)
    return CGRect(origin: pt, size: sz)
}

private func truncate(_ s: String, _ limit: Int) -> String {
    let clean = s.replacingOccurrences(of: "\n", with: " ").trimmingCharacters(in: .whitespaces)
    if clean.count <= limit { return clean }
    return String(clean.prefix(limit)) + "..."
}

private func parseKeyCombo(_ combo: String) throws -> (CGKeyCode, CGEventFlags) {
    let tokens = combo.lowercased().split(separator: "+").map { String($0).trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
    guard let keyToken = tokens.last else {
        throw CUError.message("empty key combo")
    }
    var flags: CGEventFlags = []
    for mod in tokens.dropLast() {
        switch mod {
        case "cmd", "command", "meta", "super": flags.insert(.maskCommand)
        case "ctrl", "control": flags.insert(.maskControl)
        case "alt", "opt", "option": flags.insert(.maskAlternate)
        case "shift": flags.insert(.maskShift)
        default: throw CUError.message("unknown modifier \(mod)")
        }
    }
    let keyMap: [String: CGKeyCode] = [
        "return": 36, "enter": 36, "tab": 48, "space": 49, "backspace": 51, "delete": 117,
        "escape": 53, "esc": 53, "left": 123, "arrowleft": 123, "right": 124, "arrowright": 124,
        "down": 125, "arrowdown": 125, "up": 126, "arrowup": 126,
        "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9,
        "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "1": 18, "2": 19,
        "3": 20, "4": 21, "6": 22, "5": 23, "=": 24, "9": 25, "7": 26, "-": 27, "8": 28,
        "0": 29, "]": 30, "o": 31, "u": 32, "[": 33, "i": 34, "p": 35, "l": 37, "j": 38,
        "'": 39, "k": 40, ";": 41, "\\": 42, ",": 43, "/": 44, "n": 45, "m": 46, ".": 47,
        "`": 50,
        "f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97,
        "f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111,
    ]
    guard let code = keyMap[keyToken] else {
        throw CUError.message("unsupported key \(keyToken)")
    }
    return (code, flags)
}
