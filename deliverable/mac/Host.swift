import AppKit
import Darwin
import Foundation
import os
import Security
import ServiceManagement
import UserNotifications

private let service = "io.most.desktop"
private let launchAgent = "io.most.desktop.host.plist"
private let maxFrame = 8 * 1024 * 1024
private let syntheticReads: Set<String> = [
    "core.info", "accounts.list", "networks.list", "hub.threads", "search.query", "settings.get",
    "conversation.get", "conversation.participants", "channel.items", "channel.timeline", "thread.get",
    "draft.get", "profiles.list", "graph.status", "scheduled.list", "people.clusters", "groups.suggestions", "labels.list",
    "email.attachments", "email.html", "person.timeline", "person.get",
    "archive.current.contacts", "archive.current.conversations", "archive.current.items", "media.path",
    "archive.current.graph", "archive.current.graph.facts",
]

private enum HostError: Error {
    case system(String, Int32), keychain(OSStatus), badResponse
}

private func privateDirectory(_ url: URL) throws {
    try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true,
                                            attributes: [.posixPermissions: 0o700])
    var info = stat()
    guard lstat(url.path, &info) == 0, (info.st_mode & S_IFMT) == S_IFDIR,
          info.st_uid == getuid(), (info.st_mode & 0o077) == 0 else {
        throw HostError.system("private directory", EACCES)
    }
}

private func writeFrame(_ data: Data, to fd: Int32) -> Bool {
    var frame = data
    frame.append(10)
    return frame.withUnsafeBytes { bytes in
        var offset = 0
        while offset < bytes.count {
            let sent = Darwin.write(fd, bytes.baseAddress!.advanced(by: offset), bytes.count - offset)
            if sent < 0 && errno == EINTR { continue }
            if sent <= 0 { return false }
            offset += sent
        }
        return true
    }
}

private func readFrame(from fd: Int32) -> Data? {
    var frame = Data()
    var buffer = [UInt8](repeating: 0, count: 8192)
    while frame.count < maxFrame {
        let count = Darwin.read(fd, &buffer, buffer.count)
        if count < 0 && errno == EINTR { continue }
        guard count > 0 else { return nil }
        let chunk = buffer.prefix(count)
        let end = chunk.firstIndex(of: 10)
        let content = end.map { chunk.prefix(upTo: $0) } ?? chunk
        guard frame.count + content.count <= maxFrame else { return nil }
        frame.append(contentsOf: content)
        if end != nil { return frame }
    }
    return nil
}

private func callABI(_ data: Data, _ call: (UnsafeMutablePointer<CChar>?) -> UnsafeMutablePointer<CChar>?) -> Data? {
    var request = Array(data) + [0]
    return request.withUnsafeMutableBytes { bytes in
        guard let result = call(bytes.baseAddress?.assumingMemoryBound(to: CChar.self)) else { return nil }
        defer { free(result) }
        return Data(bytes: result, count: strlen(result))
    }
}

/// Incoming calls on the Mac (apps.md "macOS incoming calls"): Answer opens the network's own Mac
/// app, which answers the call; mux never answers or declines one.
enum MacCalls {
    static let category = "mux.call"
    static let answer = "answer"
    /// The network's Mac apps, first installed one wins.
    static let apps: [String: [String]] = [
        "whatsapp": ["net.whatsapp.WhatsApp"],
        "telegram": ["ru.keepcoder.Telegram", "org.telegram.desktop"],
        "messenger": ["com.facebook.archon"],
        "signal": ["org.whispersystems.signal-desktop"],
        "discord": ["com.hnc.Discord"],
    ]
    static let labels = ["whatsapp": "WhatsApp", "telegram": "Telegram", "messenger": "Messenger",
                         "signal": "Signal", "matrix": "Matrix", "instagram": "Instagram", "discord": "Discord"]

    static func appURL(network: String) -> URL? {
        for id in apps[network] ?? [] {
            if let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id) { return url }
        }
        return nil
    }

    /// The notification for a ringing call whose alert is on, or nil for any other event.
    static func content(for event: [String: Any]) -> UNMutableNotificationContent? {
        guard let call = event["call"] as? [String: Any], call["state"] as? String == "ringing",
              let conv = event["conversation"] as? [String: Any] else { return nil }
        let network = conv["network"] as? String ?? ""
        let label = labels[network] ?? network.capitalized
        let kind = call["type"] as? String == "video" ? "video call" : "voice call"
        let content = UNMutableNotificationContent()
        let caller = (call["caller_name"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? "Incoming call"
        content.title = caller
        content.body = ([label + " " + kind, call["account_label"] as? String ?? ""].filter { !$0.isEmpty })
            .joined(separator: " · ")
        content.categoryIdentifier = category
        content.userInfo = ["network": network]
        content.sound = .default
        return content
    }
}

private final class NotificationHandler: NSObject, UNUserNotificationCenterDelegate {
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler completionHandler: @escaping () -> Void) {
        let content = response.notification.request.content
        if content.categoryIdentifier == MacCalls.category,
           response.actionIdentifier == MacCalls.answer || response.actionIdentifier == UNNotificationDefaultActionIdentifier,
           let network = content.userInfo["network"] as? String, let app = MacCalls.appURL(network: network) {
            NSWorkspace.shared.openApplication(at: app, configuration: NSWorkspace.OpenConfiguration())
        } else if response.actionIdentifier != UNNotificationDismissActionIdentifier {
            NSWorkspace.shared.open(Bundle.main.bundleURL)
        }
        completionHandler()
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .list])
    }
}

private final class Host {
    private let events = DispatchQueue(label: "io.most.desktop.events")
    private var subscribers: Set<Int32> = []
    /// Notices a subscriber's end of file at once, so a desktop app that is killed is noticed
    /// without waiting for the next failed write.
    private var subscriberWatchers: [Int32: DispatchSourceRead] = [:]
    private var wakeObserver: NSObjectProtocol?
    private var screenObservers: [NSObjectProtocol] = []
    // Phone tools for the on-device agent (phone-tools.md "Mac"); the desktop app shows approvals.
    private let phoneTools = MacPhoneTools()
    private var sleepObserver: NSObjectProtocol?
    private var heartbeat: DispatchSourceTimer?
    private let workers = DispatchSemaphore(value: 24)
    private let notifications = NotificationHandler()
    private var notificationCenter: UNUserNotificationCenter?
    private let synthetic: Bool
    private let archiveRoot: URL
    private var activeData: URL?
    private let systemSources = MacSystemSources { method, params in
        let request = try JSONSerialization.data(withJSONObject: ["method": method, "params": params])
        guard let raw = callABI(request, most_call),
              let answer = try JSONSerialization.jsonObject(with: raw) as? [String: Any],
              answer["ok"] as? Bool == true else { throw MacSourceError.provider }
        return answer["result"] ?? NSNull()
    }
    private var writerLock: Int32 = -1
    private var listener: Int32 = -1

    init(synthetic: Bool, archiveRoot: URL) {
        self.synthetic = synthetic
        self.archiveRoot = archiveRoot
    }

    private struct KeySource {
        let lookup: () -> SecretStoreKeyLookup
        let add: (Data) -> OSStatus
        let random: () throws -> Data
    }

    // Set while the Keychain item is missing and secrets.enc exists: the Core waits for Retry or
    // the user's confirmed Start fresh (data-model.md, "Secrets").
    private var pendingCore: (data: URL, notificationProbe: String?, keys: KeySource)?
    private let recovery = NSLock()
    private static let keychainMissing =
        #"{"ok":false,"error":"mux can't read its saved logins (Keychain item missing)","host_state":"keychain_missing"}"#

    func start(data: URL, socket: URL, notificationProbe: String?) throws {
        try privateDirectory(data)
        try privateDirectory(socket.deletingLastPathComponent())
        writerLock = open(data.appendingPathComponent("host.lock").path, O_CREAT | O_RDWR | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard writerLock >= 0, flock(writerLock, LOCK_EX | LOCK_NB) == 0 else {
            throw HostError.system("Core host lock", errno)
        }

        let keys: KeySource
        if synthetic && notificationProbe == "keychain-missing" {
            // An in-memory stand-in for the Keychain, so the blocking screen can be exercised offline.
            var fake: Data?
            let store = data.appendingPathComponent("secrets.enc")
            if !FileManager.default.fileExists(atPath: store.path) {
                FileManager.default.createFile(atPath: store.path, contents: Data("synthetic store".utf8),
                                               attributes: [.posixPermissions: 0o600])
            }
            keys = KeySource(lookup: { fake.map { .found($0) } ?? .absent },
                             add: { fake = $0; return errSecSuccess },
                             random: { Data(repeating: 1, count: 32) })
        } else if synthetic {
            keys = KeySource(lookup: { .found(Data(repeating: 1, count: 32)) }, add: { _ in errSecParam },
                             random: { Data(repeating: 1, count: 32) })
        } else {
            let item = SecretStoreKeychainItem(service: service)
            keys = KeySource(lookup: item.lookup, add: item.add, random: secureRandomKey)
        }
        let resolved = try secretStoreKey(lookup: keys.lookup, add: keys.add, random: keys.random,
                                          storeExists: storeExists(data))
        // Socket paths are private and short. Take the store lock before removing a stale socket.
        var address = sockaddr_un()
        let path = Array(socket.path.utf8CString)
        guard path.count <= MemoryLayout.size(ofValue: address.sun_path) else {
            throw HostError.system("socket path", ENAMETOOLONG)
        }
        address.sun_family = sa_family_t(AF_UNIX)
        address.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        withUnsafeMutableBytes(of: &address.sun_path) { $0.copyBytes(from: path.map { UInt8(bitPattern: $0) }) }
        listener = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        guard listener >= 0 else { throw HostError.system("socket", errno) }
        unlink(socket.path)
        let bound = withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                bind(listener, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard bound == 0 else { throw HostError.system("bind", errno) }
        switch resolved {
        case .ready(let key):
            try startCore(data: data, key: key, notificationProbe: notificationProbe)
        case .keychainMissing:
            pendingCore = (data, notificationProbe, keys)
            fputs("mux host: the Keychain item for the secret store key is missing; waiting for Retry or Start fresh\n", stderr)
        }
        guard listen(listener, 16) == 0 else { throw HostError.system("listen", errno) }
        // A host started by the desktop app that never sees it subscribe (the app died while the host
        // was starting) stops on its own too, unless it is the login item (apps.md "macOS app").
        if !synthetic { events.async { self.stopWithoutApp(after: 60) } }
        DispatchQueue.global(qos: .userInitiated).async { self.acceptClients() }
    }

    private func storeExists(_ data: URL) -> Bool {
        FileManager.default.fileExists(atPath: data.appendingPathComponent("secrets.enc").path)
    }

    private func startCore(data: URL, key: Data, notificationProbe: String?) throws {
        let config = try JSONSerialization.data(withJSONObject: [
            "data_dir": data.path,
            "device_name": "mux for Mac",
            "mac_host": true,
            "secrets_key": key.base64EncodedString(),
        ])
        guard let response = callABI(config, most_init),
              let result = try JSONSerialization.jsonObject(with: response) as? [String: Any],
              result["ok"] as? Bool == true else { throw HostError.badResponse }
        if (!synthetic || notificationProbe == "notifications"), Bundle.main.bundleIdentifier == "io.most.desktop" {
            notificationCenter = muxNotificationCenter(notifications)
            notificationCenter?.setNotificationCategories([UNNotificationCategory(
                identifier: MacCalls.category,
                actions: [UNNotificationAction(identifier: MacCalls.answer, title: "Answer", options: [.foreground])],
                intentIdentifiers: [], options: [.customDismissAction])])
        }
        if !synthetic && notificationCenter == nil {
            fputs("mux host: native notifications unavailable\n", stderr)
        }
        activeData = data
        currentHost = self
        most_set_event_callback { pointer in
            guard let pointer else { return }
            currentHost?.publish(Data(bytes: pointer, count: strlen(pointer)))
        }
        if !synthetic {
            wakeObserver = NSWorkspace.shared.notificationCenter.addObserver(
                forName: NSWorkspace.didWakeNotification, object: nil, queue: nil
            ) { [weak self] _ in
                DispatchQueue.global(qos: .utility).async {
                    _ = callABI(Data(#"{"method":"device.state","params":{"wake":true,"screen_on":true,"reason":"mac_wake"}}"#.utf8),
                                most_call)
                    // MCP Background access resumes on wake only while the desktop app runs, so its
                    // menu bar Stop is always there (mcp-server.md "Availability").
                    if let self, self.events.sync(execute: { !self.subscribers.isEmpty }) { reportMCPBackground(true) }
                }
            }
            // Locking the screen ends phone tool work at once; the desktop app hears it as an event.
            for (name, locked) in [("com.apple.screenIsLocked", true), ("com.apple.screenIsUnlocked", false)] {
                screenObservers.append(DistributedNotificationCenter.default().addObserver(
                    forName: Notification.Name(name), object: nil, queue: nil
                ) { [weak self] _ in
                    if locked { self?.endPhoneTools() }
                    self?.publish(Data((locked ? #"{"type":"desktop.screen","locked":true}"#
                        : #"{"type":"desktop.screen","locked":false}"#).utf8))
                })
            }
            sleepObserver = NSWorkspace.shared.notificationCenter.addObserver(
                forName: NSWorkspace.willSleepNotification, object: nil, queue: nil
            ) { _ in
                reportMCPBackground(false)
            }
        }
        let timer = DispatchSource.makeTimerSource(queue: events)
        timer.schedule(deadline: .now() + 20, repeating: 20)
        timer.setEventHandler { [weak self] in
            self?.broadcast(Data(#"{"type":"desktop.heartbeat"}"#.utf8))
        }
        timer.resume()
        heartbeat = timer
    }

    /// Answers a request while the Core waits for the user's decision about a missing Keychain item;
    /// nil once the Core runs. Only Retry, the confirmed Start fresh and Stop act; nothing else does.
    private func keyRecoveryResponse(_ method: String, _ params: [String: Any]) -> String? {
        recovery.lock()
        defer { recovery.unlock() }
        guard let pending = pendingCore else {
            switch method {
            case "desktop.secrets.retry": return #"{"ok":true}"#
            case "desktop.secrets.start_fresh": return #"{"ok":false,"error":"mux is already running with its saved logins."}"#
            default: return nil
            }
        }
        let keys = pending.keys
        do {
            let key: Data
            switch method {
            case "desktop.stop":
                return nil
            case "desktop.ping":
                return #"{"ok":true,"result":1}"#
            case "desktop.secrets.retry":
                let resolved = try secretStoreKey(lookup: keys.lookup, add: keys.add, random: keys.random,
                                                  storeExists: storeExists(pending.data))
                guard case .ready(let found) = resolved else { return Self.keychainMissing }
                key = found
            case "desktop.secrets.start_fresh":
                guard params["confirmed"] as? Bool == true else { return Self.keychainMissing }
                let fresh = try startFreshSecretStore(
                    lookup: keys.lookup, add: keys.add, random: keys.random,
                    store: pending.data.appendingPathComponent("secrets.enc"), now: Date())
                if let kept = fresh.keptAs {
                    fputs("mux host: started a fresh secret store; kept the old one as \(kept.lastPathComponent)\n", stderr)
                }
                key = fresh.key
            default:
                return Self.keychainMissing
            }
            try DispatchQueue.main.sync {
                try startCore(data: pending.data, key: key, notificationProbe: pending.notificationProbe)
            }
            pendingCore = nil
            return #"{"ok":true}"#
        } catch {
            fputs("mux host: \(error)\n", stderr)
            return #"{"ok":false,"error":"Unlock the login Keychain and try again."}"#
        }
    }

    func acceptClients() {
        while true {
            let client = accept(listener, nil, nil)
            if client < 0 {
                if errno == EINTR { continue }
                return
            }
            var uid: uid_t = 0
            var group: gid_t = 0
            guard getpeereid(client, &uid, &group) == 0, uid == getuid(),
                  workers.wait(timeout: .now()) == .success else {
                close(client)
                continue
            }
            var noSignal: Int32 = 1
            var timeout = timeval(tv_sec: 3, tv_usec: 0)
            setsockopt(client, SOL_SOCKET, SO_NOSIGPIPE, &noSignal, socklen_t(MemoryLayout<Int32>.size))
            setsockopt(client, SOL_SOCKET, SO_RCVTIMEO, &timeout, socklen_t(MemoryLayout<timeval>.size))
            setsockopt(client, SOL_SOCKET, SO_SNDTIMEO, &timeout, socklen_t(MemoryLayout<timeval>.size))
            DispatchQueue.global(qos: .userInitiated).async {
                defer { self.workers.signal() }
                if !self.handle(client) { close(client) }
            }
        }
    }

    private func handle(_ fd: Int32) -> Bool {
        guard let request = readFrame(from: fd),
              let payload = (try? JSONSerialization.jsonObject(with: request)) as? [String: Any],
              let method = payload["method"] as? String else { return false }
        if let answer = keyRecoveryResponse(method, payload["params"] as? [String: Any] ?? [:]) {
            _ = writeFrame(Data(answer.utf8), to: fd)
            return false
        }
        switch method {
        case "desktop.subscribe":
            return events.sync {
                guard subscribers.count < 4, writeFrame(Data(#"{"ok":true}"#.utf8), to: fd) else { return false }
                let firstSubscriber = subscribers.isEmpty
                subscribers.insert(fd)
                watchSubscriber(fd)
                if firstSubscriber {
                    setAppVisible(true)
                    if !synthetic { reportMCPBackground(true) }
                }
                return true
            }
        case "desktop.sources.run", "desktop.calendar.occurrences", "desktop.calendar.details",
             "desktop.photos.thumbnail", "desktop.photos.stop":
            let params = payload["params"] as? [String: Any] ?? [:]
            do {
                guard !synthetic else { throw MacSourceError.denied }
                let result: Any
                if method == "desktop.sources.run" {
                    guard let source = params["source"] as? String else { throw MacSourceError.provider }
                    result = systemSources.run(source, request: params["request"] as? Bool == true)
                } else if method == "desktop.photos.thumbnail" {
                    guard let id = params["id"] as? String, let size = params["size"] as? Int,
                          (1...1024).contains(size) else { throw MacSourceError.provider }
                    result = systemSources.photoThumbnail(id: id, size: size) as Any? ?? NSNull()
                } else if method == "desktop.photos.stop" {
                    systemSources.stopPhotoBrowsing()
                    result = NSNull()
                } else if method == "desktop.calendar.details" {
                    guard let id = params["event_id"] as? String else { throw MacSourceError.provider }
                    result = try systemSources.calendarDetails(id: id)
                } else {
                    guard let ids = params["calendar_ids"] as? [String], ids.count <= 512,
                          let start = params["start"] as? Int64, let end = params["end"] as? Int64,
                          start < end else { throw MacSourceError.provider }
                    result = try systemSources.calendarOccurrences(ids: Set(ids), start: start, end: end)
                }
                let frame = try JSONSerialization.data(withJSONObject: ["ok": true, "result": result])
                _ = writeFrame(frame, to: fd)
            } catch {
                _ = writeFrame(Data(#"{"ok":false,"error":"Mac system source unavailable."}"#.utf8), to: fd)
            }
        case "desktop.contacts.capabilities", "desktop.contacts.containers", "desktop.contacts.create",
             "desktop.contacts.name", "desktop.contacts.edit_name", "desktop.contacts.add", "desktop.contacts.edit_note":
            let params = payload["params"] as? [String: Any] ?? [:]
            do {
                guard !synthetic else { throw MacSourceError.denied }
                let result = try systemSources.contactsWrite(method, params)
                let frame = try JSONSerialization.data(withJSONObject: ["ok": true, "result": result])
                _ = writeFrame(frame, to: fd)
            } catch let error as MacContactsWriteError {
                let frame = (try? JSONSerialization.data(withJSONObject: ["ok": false, "error": error.message])) ?? Data()
                _ = writeFrame(frame, to: fd)
            } catch {
                _ = writeFrame(Data(#"{"ok":false,"error":"Contacts is unavailable."}"#.utf8), to: fd)
            }
        case "desktop.phone.tools":
            let tools = synthetic ? [] : phoneTools.tools
            if let frame = try? JSONSerialization.data(withJSONObject: ["ok": true, "result": tools]) {
                _ = writeFrame(frame, to: fd)
            }
        case "desktop.phone.run":
            let params = payload["params"] as? [String: Any] ?? [:]
            var answer: [String: Any] = ["outcome": "unavailable"]
            if !synthetic, let tool = params["tool"] as? String, MacPhoneTools.hostTools.contains(tool) {
                answer = phoneTools.run(tool, args: params["args"] as? [String: Any] ?? [:])
            }
            if let frame = try? JSONSerialization.data(withJSONObject: ["ok": true, "result": answer]) {
                _ = writeFrame(frame, to: fd)
            }
        case "desktop.phone.stop":
            phoneTools.stop()
            _ = writeFrame(Data(#"{"ok":true}"#.utf8), to: fd)
        case "desktop.archive.preview", "desktop.archive.apply":
            do {
                guard let data = activeData,
                      let params = payload["params"] as? [String: Any],
                      let id = params["review_id"] as? String else { throw HostError.badResponse }
                let response = try withArchiveLock(at: archiveRoot, id: id, create: false) { parent -> Data in
                    var fields: [String: Any] = ["parent": parent.path, "active_data": data.path,
                        "method": method == "desktop.archive.apply" ? "unified.current_apply" : "unified.current_preview"]
                    for key in ["bytes", "digest", "encrypted", "selection", "stageToken", "profile_id"] {
                        fields[key] = params[key]
                    }
                    let input = try JSONSerialization.data(withJSONObject: fields)
                    guard let response = callABI(input, most_backup_call) else { throw HostError.badResponse }
                    return response
                }
                _ = writeFrame(response, to: fd)
            } catch {
                _ = writeFrame(Data(#"{"ok":false,"error":"This archive review is unavailable. Open the backup for review again."}"#.utf8), to: fd)
            }
        case "desktop.notifications.status":
            _ = writeFrame(Data((notificationCenter == nil ? #"{"ok":true,"result":false}"#
                : #"{"ok":true,"result":true}"#).utf8), to: fd)
        case "desktop.notifications":
            guard !synthetic, let notificationCenter else {
                _ = writeFrame(Data(#"{"ok":false,"error":"Native notifications are unavailable."}"#.utf8), to: fd)
                return false
            }
            DispatchQueue.main.async {
                notificationCenter.requestAuthorization(options: [.alert, .badge]) { _, _ in }
            }
            _ = writeFrame(Data(#"{"ok":true}"#.utf8), to: fd)
        case "desktop.background.enable", "desktop.background.disable":
            do {
                guard !synthetic else { return false }
                let agent = SMAppService.agent(plistName: launchAgent)
                if method.hasSuffix(".enable") { try agent.register() }
                else { try agent.unregister() }
                _ = writeFrame(Data(#"{"ok":true}"#.utf8), to: fd)
            } catch {
                _ = writeFrame(Data(#"{"ok":false,"error":"Update Login Items in System Settings and try again."}"#.utf8), to: fd)
            }
        case "desktop.stop":
            _ = writeFrame(Data(#"{"ok":true}"#.utf8), to: fd)
            kill(getpid(), SIGTERM)
        case "desktop.background.status":
            let enabled = !synthetic && SMAppService.agent(plistName: launchAgent).status == .enabled
            _ = writeFrame(Data((enabled ? #"{"ok":true,"result":true}"# : #"{"ok":true,"result":false}"#).utf8), to: fd)
        case "desktop.feedback.compose":
            // Opens the system email composer with a staged feedback ZIP attached. The user sends
            // it; mux never sends email (login-and-health.md "Feedback").
            let params = payload["params"] as? [String: Any] ?? [:]
            guard !synthetic, let path = params["path"] as? String,
                  let url = feedbackAttachment(path) else {
                _ = writeFrame(Data(#"{"ok":false,"error":"The feedback report is unavailable."}"#.utf8), to: fd)
                return false
            }
            let body = (params["body"] as? String) ?? ""
            let opened: Bool = DispatchQueue.main.sync {
                guard let service = NSSharingService(named: .composeEmail) else { return false }
                service.recipients = ["mux.feedback@smotana.com"]
                service.subject = "mux feedback"
                let items: [Any] = [body, url]
                guard service.canPerform(withItems: items) else { return false }
                service.perform(withItems: items)
                return true
            }
            _ = writeFrame(Data((opened ? #"{"ok":true}"#
                : #"{"ok":false,"error":"No email composer is available."}"#).utf8), to: fd)
        case "desktop.ping":
            _ = writeFrame(Data(#"{"ok":true,"result":1}"#.utf8), to: fd)
        default:
            if method == "macphotos.ingest" ||
                (method == "macphotos.list" && (synthetic || !systemSources.canBrowsePhotos())) {
                _ = writeFrame(Data(#"{"ok":false,"error":"Apple Photos is unavailable."}"#.utf8), to: fd)
                return false
            }
            let params = payload["params"] as? [String: Any] ?? [:]
            let network = params["network"] as? String
            // Rendering an opened fixture should not perform a provider read receipt.
            if synthetic && method == "channel.mark_read" && params["auto"] as? Bool == true {
                _ = writeFrame(Data(#"{"ok":true}"#.utf8), to: fd)
                return false
            }
            // Offline fixtures can open forms whose first step makes no provider request.
            let localForm = method == "login.start" &&
                ["gmail", "imap", "pop3", "outlook", "github", "matrix", "xmpp", "irc", "linkedin", "discord", "whatsapp", "googlechat",
                 "messenger", "instagram", "x", "reddit", "slack"].contains(network ?? "") &&
                (network != "slack" || ["token", "email"].contains(params["flow_id"] as? String ?? "")) &&
                (network != "discord" || params["flow_id"] as? String == "DEBUG_USERINPUT_token") &&
                (network != "whatsapp" || params["flow_id"] as? String == "phone")
            let fixtureLogout = method == "account.remove" &&
                (params["account_id"] as? String ?? "").hasPrefix("imap:")
            let allowed = !synthetic || syntheticReads.contains(method) || method == "draft.set" ||
                method == "login.cancel" || localForm || fixtureLogout
            guard allowed else {
                _ = writeFrame(Data(#"{"ok":false,"error":"This request is unavailable in the Mac preview."}"#.utf8), to: fd)
                return false
            }
            guard let response = callABI(request, most_call) else { return false }
            if method == "macphotos.list", !systemSources.canBrowsePhotos() {
                _ = writeFrame(Data(#"{"ok":false,"error":"Apple Photos is unavailable."}"#.utf8), to: fd)
                return false
            }
            _ = writeFrame(response, to: fd)
        }
        return false
    }

    private func broadcast(_ data: Data) {
        for fd in subscribers.filter({ !writeFrame(data, to: $0) }) { dropSubscriber(fd) }
    }

    /// Watches a subscriber for its end of file. Runs on the event queue.
    private func watchSubscriber(_ fd: Int32) {
        let source = DispatchSource.makeReadSource(fileDescriptor: fd, queue: events)
        source.setEventHandler { [weak self] in
            var buffer = [UInt8](repeating: 0, count: 512)
            let n = Darwin.read(fd, &buffer, buffer.count)
            if n == 0 || (n < 0 && errno != EINTR && errno != EAGAIN) { self?.dropSubscriber(fd) }
        }
        source.setCancelHandler { close(fd) }
        subscriberWatchers[fd] = source
        source.resume()
    }

    /// Removes a subscriber after its end of file or a failed write: every removal goes through here,
    /// so the last one always ends visibility and Background access and schedules the self-stop.
    /// Runs on the event queue.
    private func dropSubscriber(_ fd: Int32) {
        guard subscribers.remove(fd) != nil else { return }
        lifecycleLog.notice("desktop app disconnected; \(self.subscribers.count, privacy: .public) left")
        if let watcher = subscriberWatchers.removeValue(forKey: fd) { watcher.cancel() } else { close(fd) }
        guard subscribers.isEmpty else { return }
        setAppVisible(false)
        // The desktop app is gone: Background access needs it running (mcp-server.md "Availability").
        if !synthetic {
            reportMCPBackground(false)
            stopWithoutApp()
        }
    }

    /// Tells the Core the desktop app cannot show phone tool approvals, which cancels their work.
    private func endPhoneTools() {
        guard !synthetic else { return }
        phoneTools.stop()
        _ = callABI(Data(#"{"method":"phonetools.host.state","params":{"visible":false,"unlocked":false}}"#.utf8), most_call)
    }

    /// The host runs without the desktop app only when the user turned on Launch at Login. If the app
    /// disappears without quitting (a crash or force quit), the host stops after a short grace period,
    /// unless a window reconnects first (apps.md "macOS app"). Called on the event queue.
    private func stopWithoutApp(after seconds: Int = 15) {
        let status = SMAppService.agent(plistName: launchAgent).status
        lifecycleLog.notice("no desktop app; login item status \(status.rawValue, privacy: .public); checking in \(seconds, privacy: .public) s")
        guard status != .enabled else { return }
        events.asyncAfter(deadline: .now() + .seconds(seconds)) { [weak self] in
            guard let self else { return }
            let later = SMAppService.agent(plistName: launchAgent).status
            lifecycleLog.notice("self-stop check: subscribers \(self.subscribers.count, privacy: .public), login item status \(later.rawValue, privacy: .public)")
            guard self.subscribers.isEmpty, later != .enabled else { return }
            lifecycleLog.notice("stopping: no desktop app for \(seconds, privacy: .public) s")
            kill(getpid(), SIGTERM)
            // If the main queue does not run the SIGTERM handler, stop from here so the host is
            // never left running alone (apps.md "macOS app").
            DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + 10) {
                lifecycleLog.error("SIGTERM handler did not exit within 10 s; exiting without a Core shutdown")
                if !hostSocketPath.isEmpty { unlink(hostSocketPath) }
                exit(0)
            }
        }
    }

    private func setAppVisible(_ visible: Bool) {
        guard !synthetic else { return }
        if !visible { endPhoneTools() }
        let request = visible ? #"{"method":"app.visible","params":{"visible":true}}"#
            : #"{"method":"app.visible","params":{"visible":false}}"#
        _ = callABI(Data(request.utf8), most_call)
    }

    /// The local file of a blob URI, nil when there is none.
    private func mediaPath(_ uri: String) -> String? {
        guard !uri.isEmpty,
              let request = try? JSONSerialization.data(withJSONObject: ["method": "media.path", "params": ["uri": uri]]),
              let raw = callABI(request, most_call),
              let answer = try? JSONSerialization.jsonObject(with: raw) as? [String: Any],
              answer["ok"] as? Bool == true, let result = answer["result"] as? [String: Any] else { return nil }
        return result["path"] as? String
    }

    private func publish(_ data: Data) {
        events.async {
            self.broadcast(data)
            guard !self.synthetic, let notificationCenter = self.notificationCenter,
                  let event = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else { return }
            if let request = MacRequestNotifications.spec(for: event) {
                // A new request names its requester and shows their picture (requests.md "Notifications").
                let content = MacRequestNotifications.content(for: request, picturePath: self.mediaPath(request.picture))
                DispatchQueue.main.async {
                    notificationCenter.add(UNNotificationRequest(identifier: request.identifier, content: content, trigger: nil))
                }
                return
            }
            guard event["type"] as? String == "item.added",
                  event["notify"] as? Bool == true, event["system_allowed"] as? Bool != false,
                  let item = event["item"] as? [String: Any], item["from_me"] as? Bool != true,
                  let itemID = item["id"] as? Int else { return }
            if item["kind"] as? String == "call", let content = MacCalls.content(for: event) {
                // A ringing call (apps.md "macOS incoming calls"); a missed call notifies as a message.
                DispatchQueue.main.async {
                    notificationCenter.add(UNNotificationRequest(identifier: "call-\(itemID)", content: content, trigger: nil))
                }
                return
            }
            let content = UNMutableNotificationContent()
            content.title = "mux"
            content.body = item["kind"] as? String == "reaction_activity" ? "New reaction" : "New message"
            DispatchQueue.main.async {
                notificationCenter.add(UNNotificationRequest(
                    identifier: "message-\(itemID)", content: content, trigger: nil))
            }
        }
    }
}

private var currentHost: Host?

private let applicationSupport = FileManager.default.homeDirectoryForCurrentUser
    .appendingPathComponent("Library/Application Support", isDirectory: true)

/// A staged feedback ZIP the app wrote: a regular file named mux-feedback-*.zip in the app's
/// private mux-feedback-<pid> folder under the temporary directory. Anything else is refused.
private func feedbackAttachment(_ path: String) -> URL? {
    let url = URL(fileURLWithPath: path).resolvingSymlinksInPath()
    let name = url.lastPathComponent
    let folder = url.deletingLastPathComponent()
    let temp = URL(fileURLWithPath: NSTemporaryDirectory()).resolvingSymlinksInPath()
    guard name.hasPrefix("mux-feedback-"), name.hasSuffix(".zip"), !name.contains("/"),
          folder.lastPathComponent.hasPrefix("mux-feedback-"),
          folder.deletingLastPathComponent().path == temp.path,
          let values = try? url.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey]),
          values.isRegularFile == true, values.isSymbolicLink != true else { return nil }
    return url
}

private func validLibrary(_ id: String) -> Bool {
    UUID(uuidString: id)?.uuidString.lowercased() == id
}

private func archiveLibrary(at root: URL, id: String) throws -> URL {
    guard validLibrary(id) else { throw HostError.system("library ID", EINVAL) }
    return root.appendingPathComponent(id, isDirectory: true)
}

private let archiveRecoveryItem: [String: Any] = [
    kSecClass as String: kSecClassGenericPassword,
    kSecAttrService as String: service,
    kSecAttrAccount as String: "archive-import-recovery-code",
    kSecAttrSynchronizable as String: false,
]

private func archiveRecoveryCode() throws -> String? {
    var item: CFTypeRef?
    let query = archiveRecoveryItem.merging([
        kSecReturnData as String: true,
        kSecUseAuthenticationUI as String: kSecUseAuthenticationUIFail,
    ]) { _, new in new }
    let status = SecItemCopyMatching(query as CFDictionary, &item)
    if status == errSecItemNotFound { return nil }
    guard status == errSecSuccess, let data = item as? Data, let code = String(data: data, encoding: .utf8) else {
        throw HostError.keychain(status)
    }
    return code
}

private func boundedInput(_ limit: Int) throws -> [String: Any] {
    var raw = Data()
    while raw.count < limit,
          let chunk = try FileHandle.standardInput.read(upToCount: limit - raw.count), !chunk.isEmpty {
        raw.append(chunk)
    }
    guard raw.count < limit, let request = try JSONSerialization.jsonObject(with: raw) as? [String: Any] else {
        throw HostError.badResponse
    }
    return request
}

private func archiveReply(_ value: [String: Any]) throws {
    FileHandle.standardOutput.write(try JSONSerialization.data(withJSONObject: value))
}

private func manageArchiveRecoveryCode() throws {
    let request = try boundedInput(1024)
    switch request["method"] as? String {
    case "status":
        try archiveReply(["ok": true, "saved": try archiveRecoveryCode() != nil])
    case "save":
        guard let code = request["code"] as? String else { throw HostError.badResponse }
        let base64 = code.replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
        guard code.utf8.count == 43, let raw = Data(base64Encoded: base64 + "="), raw.count == 32,
              raw.base64EncodedString() == base64 + "=", !code.contains("+"), !code.contains("/") else {
            try archiveReply(["ok": false, "error": "Enter the recovery code provided when the backup was exported."])
            return
        }
        let data = [kSecValueData as String: Data(code.utf8)]
        var status = SecItemUpdate(archiveRecoveryItem as CFDictionary, data as CFDictionary)
        if status == errSecItemNotFound {
            status = SecItemAdd(archiveRecoveryItem.merging(data) { _, new in new } as CFDictionary, nil)
        }
        guard status == errSecSuccess else { throw HostError.keychain(status) }
        try archiveReply(["ok": true, "saved": true])
    case "clear":
        let status = SecItemDelete(archiveRecoveryItem as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw HostError.keychain(status) }
        try archiveReply(["ok": true, "saved": false])
    default:
        throw HostError.badResponse
    }
}

private func withArchiveLock<T>(at root: URL, id: String, create: Bool, action: (URL) throws -> T) throws -> T {
    let parent = try archiveLibrary(at: root, id: id)
    if !create {
        var info = stat()
        guard lstat(parent.path, &info) == 0, (info.st_mode & S_IFMT) == S_IFDIR else {
            throw HostError.badResponse
        }
    }
    try privateDirectory(root)
    try privateDirectory(parent)
    let lock = open(parent.appendingPathComponent("archive.lock").path, O_CREAT | O_RDWR | O_NOFOLLOW | O_CLOEXEC, 0o600)
    guard lock >= 0 else { throw HostError.system("archive lock", errno) }
    defer { close(lock) }
    guard flock(lock, LOCK_EX | LOCK_NB) == 0 else { throw HostError.system("archive lock", errno) }
    return try action(parent)
}

private func runArchive(at root: URL, id: String, fixtureSource: URL? = nil, reviewOnly: Bool = false) throws {
    let request = try boundedInput(64_000)
    guard let method = request["method"] as? String else { throw HostError.badResponse }
    if reviewOnly && !["unified.stage", "unified.verify", "archive.close"].contains(method) {
        throw HostError.badResponse
    }
    try withArchiveLock(at: root, id: id, create: true) { parent in
        try performArchiveRequest(parent: parent, request: request, method: method, fixtureSource: fixtureSource)
    }
}

private func performArchiveRequest(parent: URL, request: [String: Any], method: String, fixtureSource: URL?) throws {
    let live = parent.appendingPathComponent("most", isDirectory: true)
    var liveInfo = stat()
    let exists = lstat(live.path, &liveInfo) == 0 || errno != ENOENT
    // The desktop helper has no operation that can edit an already restored library.
    if exists {
        throw HostError.system("archive requires a fresh destination", EEXIST)
    }

    var fields: [String: Any] = ["parent": parent.path, "method": method]
    var fd: Int32 = -1
    defer { if fd >= 0 { close(fd) } }
    let readsSource = method == "unified.verify" || method == "unified.stage"
    let automatic = readsSource && request["automatic"] as? Bool == true
    let progress = readsSource && request["progress"] as? Bool == true
    var progressFD: Int32 = -1
    defer { if progressFD >= 0 { close(progressFD) } }
    if automatic {
        alarm(300)
    }
    defer { if automatic { alarm(0) } }
    switch method {
    case "unified.write":
        guard let fixtureSource,
              let name = request["name"] as? String, ["plain.mux", "encrypted.mux"].contains(name),
              let encrypted = request["encrypted"] as? Bool else { throw HostError.badResponse }
        fd = open(fixtureSource.appendingPathComponent(name).path, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard fd >= 3 else { throw HostError.system("archive fixture", errno) }
        fields["parent"] = fixtureSource.path
        fields["fd"] = fd
        fields["encrypted"] = encrypted
    case "unified.verify", "unified.stage", "unified.prepare":
        guard let path = request["path"] as? String, path.hasPrefix("/") else { throw HostError.badResponse }
        fd = open(path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC)
        var info = stat()
        guard fd >= 3, fstat(fd, &info) == 0, (info.st_mode & S_IFMT) == S_IFREG else {
            throw HostError.system("archive file", EINVAL)
        }
        if method == "unified.stage" || automatic {
            // The archive is uncompressed, so the encoded file bounds verification scratch.
            let reserve = UInt64(256) << 20
            var disk = statfs()
            guard statfs(parent.path, &disk) == 0,
                  UInt64(disk.f_bavail) * UInt64(disk.f_bsize) >= UInt64(info.st_size) + reserve else {
                try archiveReply(["ok": false, "archive_issue": "space", "error": "Free up space to verify backups."])
                return
            }
        }
        fields["fd"] = fd
        if request["saved_recovery_code"] as? Bool == true {
            guard fixtureSource == nil, request["code"] == nil else { throw HostError.badResponse }
            do {
                guard let code = try archiveRecoveryCode() else {
                    try archiveReply(["ok": false, "archive_issue": "missing_code", "error": "Enter the archive recovery code."])
                    return
                }
                fields["code"] = code
            } catch {
                try archiveReply(["ok": false, "archive_issue": "keychain", "error": "Unlock the Mac Keychain and try again."])
                return
            }
        } else { fields["code"] = request["code"] as? String }
        if method == "unified.prepare" {
            for key in ["bytes", "digest", "encrypted", "selection"] { fields[key] = request[key] }
        }
        if progress {
            progressFD = fcntl(STDOUT_FILENO, F_DUPFD_CLOEXEC, 3)
            guard progressFD >= 3 else { throw HostError.system("archive progress pipe", errno) }
            fields["progress_fd"] = progressFD
        }
    case "unified.prepare_staged":
        for key in ["bytes", "digest", "encrypted", "selection", "stageToken"] { fields[key] = request[key] }
    case "unified.activate", "unified.discard":
        fields["token"] = request["token"] as? String
    case "archive.close":
        // Session IDs are random and private. Never remove the active library.
        try FileManager.default.removeItem(at: parent)
        FileHandle.standardOutput.write(Data(#"{"ok":true}"#.utf8))
        return
    default:
        throw HostError.badResponse
    }
    let input = try JSONSerialization.data(withJSONObject: fields)
    guard let result = callABI(input, most_backup_call) else { throw HostError.badResponse }
    FileHandle.standardOutput.write(result)
    if progress { FileHandle.standardOutput.write(Data([0x0a])) }
}

private func run() throws {
    umask(0o077)
    let args = Array(CommandLine.arguments.dropFirst())
    if args.count == 3 && args.first == "--publish-settings" {
        let temporary = URL(fileURLWithPath: args[1])
        let final = URL(fileURLWithPath: args[2])
        guard temporary.deletingLastPathComponent() == final.deletingLastPathComponent(),
              temporary.lastPathComponent.hasPrefix(".mux-settings-"),
              temporary.pathExtension == "part",
              final.lastPathComponent.range(of: #"^mux-settings-v1-[0-9a-f]{64}\.json$"#, options: .regularExpression) != nil else {
            throw HostError.badResponse
        }
        var info = stat()
        guard lstat(temporary.path, &info) == 0, (info.st_mode & S_IFMT) == S_IFREG,
              info.st_uid == getuid(), (1...16_384).contains(info.st_size) else {
            throw HostError.system("settings staging file", EINVAL)
        }
        if renamex_np(temporary.path, final.path, UInt32(RENAME_EXCL)) != 0 && errno != EEXIST {
            throw HostError.system("publish settings file", errno)
        }
        return
    }
    if args.count == 2 && args.first == "--archive-review" {
        try runArchive(at: applicationSupport.appendingPathComponent("mux-archive-reviews"), id: args[1], reviewOnly: true)
        return
    }
    if args.count == 3 && args.first == "--archive-review-fixture", args[1].hasPrefix("/private/tmp/mux-test.") {
        let testRoot = URL(fileURLWithPath: args[1], isDirectory: true)
        try privateDirectory(testRoot)
        try runArchive(at: testRoot.appendingPathComponent("reviews"), id: args[2], fixtureSource: testRoot, reviewOnly: true)
        return
    }
    if args == ["--archive-import-recovery"] {
        try manageArchiveRecoveryCode()
        return
    }
    if args.count == 3 && args.first == "--archive-fixture", args[1].hasPrefix("/private/tmp/mux-test.") {
        let testRoot = URL(fileURLWithPath: args[1], isDirectory: true)
        try privateDirectory(testRoot)
        try runArchive(at: testRoot.appendingPathComponent("libraries"), id: args[2], fixtureSource: testRoot)
        return
    }
    let synthetic = args.first == "--synthetic"
    let data: URL
    let socket: URL
    var archiveRoot = applicationSupport.appendingPathComponent("mux-archive-reviews")
    var notificationProbe: String?
    if synthetic {
        guard args.count == 3, args[1].hasPrefix("/private/tmp/mux-test.") else {
            throw HostError.system("synthetic directory", EINVAL)
        }
        let root = URL(fileURLWithPath: args[1], isDirectory: true)
        try privateDirectory(root)
        archiveRoot = root.appendingPathComponent("reviews")
        data = root.appendingPathComponent("data")
        socket = root.appendingPathComponent("core.sock")
        guard ["offline", "notifications", "notifications-unavailable", "keychain-missing"].contains(args[2]) else { throw HostError.system("synthetic mode", EINVAL) }
        notificationProbe = args[2]
    } else {
        guard args.isEmpty else { throw HostError.system("arguments", EINVAL) }
        data = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Application Support/mux")
        socket = URL(fileURLWithPath: "/private/tmp/io.most.desktop-\(getuid())/core.sock")
    }
    let host = Host(synthetic: synthetic, archiveRoot: archiveRoot)
    try host.start(data: data, socket: socket, notificationProbe: notificationProbe)

    signal(SIGTERM, SIG_IGN)
    let stop = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
    hostSocketPath = socket.path
    stop.setEventHandler {
        lifecycleLog.notice("SIGTERM: shutting down")
        hostShutdown()
    }
    stop.resume()
    // A plain run loop, never NSApplication: an NSApplication checks in with Launch Services under
    // the enclosing app's bundle ID, so quit events sent to mux would reach the host instead of the
    // window. The MCP menu bar item lives in the desktop app (mcp-server.md "Availability").
    RunLoop.main.run()
    withExtendedLifetime(stop) {}
}

@main
private enum MacHostMain {
    static func main() {
        do {
            try run()
        } catch {
            fputs("mux host: \(error)\n", stderr)
            exit(1)
        }
    }
}

/// Tells Core whether the Mac's background mode runs: the desktop app is running and the Mac is
/// awake. Core serves MCP in the background only when the user chose Background access.
private func reportMCPBackground(_ running: Bool) {
    let request = running ? #"{"method":"mcp.background","params":{"running":true}}"#
        : #"{"method":"mcp.background","params":{"running":false}}"#
    _ = callABI(Data(request.utf8), most_call)
}

private let lifecycleLog = Logger(subsystem: "io.most.desktop.host", category: "lifecycle")
private var hostSocketPath = ""
private let shutdownOnce = NSLock()
private var shuttingDown = false

/// Stops Core, removes the socket and exits. Safe to call from any queue, at most once.
private func hostShutdown() -> Never {
    shutdownOnce.lock()
    if shuttingDown {
        shutdownOnce.unlock()
        while true { sleep(60) }
    }
    shuttingDown = true
    shutdownOnce.unlock()
    most_set_event_callback(nil)
    most_shutdown()
    if !hostSocketPath.isEmpty { unlink(hostSocketPath) }
    lifecycleLog.notice("exited")
    exit(0)
}
