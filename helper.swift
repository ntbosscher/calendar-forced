// cf-helper — native macOS helper for calendar-forced.
//
// Two subcommands:
//   cf-helper events <minutesAhead>   -> prints upcoming events as JSON to stdout
//   cf-helper alert --title T --subtitle S --level warn|urgent [--timeout N]
//                                     -> draws a full-screen overlay above everything
//
// The overlay sits at the screen-saver window level and joins all Spaces, so it
// appears over full-screen apps and is NOT suppressed by Focus / Do Not Disturb
// (Focus only filters Notification Center, not an app drawing its own window).
//
// Exit codes for `alert`: 0 = dismissed by the user (keypress/click),
//                          2 = timed out on its own.

import Foundation
import EventKit
import Cocoa

// MARK: - events subcommand

struct EventOut: Codable {
    let id: String
    let title: String
    let start: Int      // unix seconds
    let end: Int        // unix seconds
    let allDay: Bool
    let calendar: String
    let location: String
    let notes: String
}

func authStatusString() -> String {
    switch EKEventStore.authorizationStatus(for: .event) {
    case .notDetermined: return "not determined (no prompt could be shown in this context)"
    case .restricted:    return "restricted (blocked by device policy)"
    case .denied:        return "denied (enable it in System Settings ▸ Privacy ▸ Calendars)"
    case .authorized:    return "authorized"
    case .fullAccess:    return "full access"
    case .writeOnly:     return "write-only (need full access to read events)"
    @unknown default:    return "unknown"
    }
}

func requestCalendarAccess(_ store: EKEventStore) -> Bool {
    let sem = DispatchSemaphore(value: 0)
    var granted = false
    if #available(macOS 14.0, *) {
        store.requestFullAccessToEvents { ok, _ in granted = ok; sem.signal() }
    } else {
        store.requestAccess(to: .event) { ok, _ in granted = ok; sem.signal() }
    }
    sem.wait()
    return granted
}

func runEvents(minutesAhead: Int) -> Never {
    let store = EKEventStore()
    guard requestCalendarAccess(store) else {
        let msg = """
        calendar-forced: Calendar access was not granted.

        Fix it in one of these ways:
          1. Run this once from your own Terminal.app / iTerm and click "Allow"
             when macOS prompts, OR
          2. System Settings ▸ Privacy & Security ▸ Calendars ▸ enable the app
             running this (Terminal, or "cf-helper" once installed as a LaunchAgent).

        Current status: \(authStatusString())

        """
        FileHandle.standardError.write(Data(msg.utf8))
        exit(3)
    }

    let now = Date()
    // Look back 2 min so an event that just started is still reported.
    let start = now.addingTimeInterval(-120)
    let end = now.addingTimeInterval(Double(minutesAhead) * 60)
    let predicate = store.predicateForEvents(withStart: start, end: end, calendars: nil)

    let out = store.events(matching: predicate).map { ev in
        EventOut(
            id: ev.eventIdentifier ?? "\(ev.calendarItemIdentifier)",
            title: ev.title ?? "(no title)",
            start: Int(ev.startDate.timeIntervalSince1970),
            end: Int(ev.endDate.timeIntervalSince1970),
            allDay: ev.isAllDay,
            calendar: ev.calendar?.title ?? "",
            location: ev.location ?? "",
            notes: ev.notes ?? ""
        )
    }

    let enc = JSONEncoder()
    let data = (try? enc.encode(out)) ?? Data("[]".utf8)
    FileHandle.standardOutput.write(data)
    exit(0)
}

// MARK: - alert subcommand

final class OverlayWindow: NSWindow {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { true }
}

final class AlertController {
    let title: String
    let subtitle: String
    let urgent: Bool
    let timeout: Double
    var windows: [NSWindow] = []

    init(title: String, subtitle: String, urgent: Bool, timeout: Double) {
        self.title = title
        self.subtitle = subtitle
        self.urgent = urgent
        self.timeout = timeout
    }

    func dismiss(code: Int32) {
        for w in windows { w.orderOut(nil) }
        exit(code)
    }

    func run() {
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)

        let bg = urgent
            ? NSColor(calibratedRed: 0.62, green: 0.05, blue: 0.05, alpha: 0.97)
            : NSColor(calibratedRed: 0.70, green: 0.42, blue: 0.02, alpha: 0.95)

        for screen in NSScreen.screens {
            let win = OverlayWindow(
                contentRect: screen.frame,
                styleMask: .borderless,
                backing: .buffered,
                defer: false)
            win.setFrame(screen.frame, display: true)
            win.isOpaque = false
            win.backgroundColor = bg
            win.level = NSWindow.Level(rawValue: Int(CGShieldingWindowLevel()))
            win.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
            win.ignoresMouseEvents = false
            win.hasShadow = false

            let content = NSView(frame: screen.frame)
            content.wantsLayer = true

            let stack = NSStackView()
            stack.orientation = .vertical
            stack.alignment = .centerX
            stack.spacing = 24
            stack.translatesAutoresizingMaskIntoConstraints = false

            let kicker = makeLabel(urgent ? "⏰  MEETING STARTING NOW" : "⏳  MEETING IN 5 MINUTES",
                                   size: 26, weight: .semibold, alpha: 0.85)
            let titleLabel = makeLabel(title, size: 64, weight: .bold, alpha: 1.0)
            titleLabel.maximumNumberOfLines = 3
            titleLabel.lineBreakMode = .byWordWrapping
            titleLabel.preferredMaxLayoutWidth = min(screen.frame.width - 200, 1100)
            let subLabel = makeLabel(subtitle, size: 30, weight: .regular, alpha: 0.9)
            subLabel.maximumNumberOfLines = 2
            let hint = makeLabel("press any key to dismiss" + (urgent ? " and join" : ""),
                                 size: 20, weight: .regular, alpha: 0.6)

            stack.addArrangedSubview(kicker)
            stack.addArrangedSubview(titleLabel)
            if !subtitle.isEmpty { stack.addArrangedSubview(subLabel) }
            stack.addArrangedSubview(hint)

            content.addSubview(stack)
            NSLayoutConstraint.activate([
                stack.centerXAnchor.constraint(equalTo: content.centerXAnchor),
                stack.centerYAnchor.constraint(equalTo: content.centerYAnchor),
                stack.widthAnchor.constraint(lessThanOrEqualTo: content.widthAnchor, constant: -160),
            ])

            win.contentView = content
            win.makeKeyAndOrderFront(nil)
            windows.append(win)
        }

        app.activate(ignoringOtherApps: true)

        NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .leftMouseDown, .rightMouseDown]) { [weak self] _ in
            self?.dismiss(code: 0)
            return nil
        }

        if timeout > 0 {
            DispatchQueue.main.asyncAfter(deadline: .now() + timeout) { [weak self] in
                self?.dismiss(code: 2)
            }
        }

        app.run()
    }

    private func makeLabel(_ text: String, size: CGFloat, weight: NSFont.Weight, alpha: CGFloat) -> NSTextField {
        let l = NSTextField(labelWithString: text)
        l.font = NSFont.systemFont(ofSize: size, weight: weight)
        l.textColor = NSColor.white.withAlphaComponent(alpha)
        l.alignment = .center
        l.isEditable = false
        l.isBordered = false
        l.drawsBackground = false
        return l
    }
}

func runAlert(_ args: [String]) -> Never {
    var title = "Meeting"
    var subtitle = ""
    var level = "urgent"
    var timeout = 180.0

    var i = 0
    while i < args.count {
        switch args[i] {
        case "--title":    if i + 1 < args.count { title = args[i+1]; i += 1 }
        case "--subtitle": if i + 1 < args.count { subtitle = args[i+1]; i += 1 }
        case "--level":    if i + 1 < args.count { level = args[i+1]; i += 1 }
        case "--timeout":  if i + 1 < args.count { timeout = Double(args[i+1]) ?? timeout; i += 1 }
        default: break
        }
        i += 1
    }

    let controller = AlertController(title: title, subtitle: subtitle,
                                     urgent: level == "urgent", timeout: timeout)
    controller.run()
    exit(0)
}

// MARK: - entry

let argv = Array(CommandLine.arguments.dropFirst())
guard let cmd = argv.first else {
    FileHandle.standardError.write(Data("usage: cf-helper events <minutes> | alert [...]\n".utf8))
    exit(64)
}

switch cmd {
case "events":
    let minutes = argv.count > 1 ? (Int(argv[1]) ?? 120) : 120
    runEvents(minutesAhead: minutes)
case "alert":
    runAlert(Array(argv.dropFirst()))
default:
    FileHandle.standardError.write(Data("unknown command: \(cmd)\n".utf8))
    exit(64)
}
