import AppKit
import Foundation

final class MacSystemSources {
    private lazy var contacts = MacContactsSource()
    private lazy var calendar = MacCalendarSource()
    private lazy var photos = MacPhotosSource()
    private var photoCursor: String?
    private var photoScanID: UUID?
    private var photoOffset = 0
    private var lastPhotoScan: Date?
    private var photoBrowsing = false
    private let messages = MacMessagesSource(database: FileManager.default.homeDirectoryForCurrentUser
        .appendingPathComponent("Library/Messages/chat.db"))
    private let queue = DispatchQueue(label: "io.most.desktop.system-sources", qos: .utility)
    private let core: (String, [String: Any]) throws -> Any
    private var pendingPermission: [String: UUID] = [:]
    private var permissionErrors: Set<String> = []
    private var cachedCalendar: [String: Any]?
    private var nextCalendarHistoryAttempt: TimeInterval = 0
    private lazy var historyDevice = SystemMacPhoneDevice()

    init(core: @escaping (String, [String: Any]) throws -> Any) {
        self.core = core
    }

    /// Saves to Contacts (contacts.md "Saving and editing phone contacts"), on the sources queue.
    func contactsWrite(_ method: String, _ params: [String: Any]) throws -> Any {
        try queue.sync {
            func text(_ key: String) -> String { params[key] as? String ?? "" }
            switch method {
            case "desktop.contacts.capabilities":
                return ["notes": contacts.notesAllowed]
            case "desktop.contacts.containers":
                return try contacts.writableContainers()
            case "desktop.contacts.create":
                var photo: Data?
                let path = text("photo_path")
                if !path.isEmpty { photo = try? Data(contentsOf: URL(fileURLWithPath: path)) }
                return try contacts.createContact(container: text("container"), given: text("given"), family: text("family"),
                    phones: params["phones"] as? [String] ?? [], emails: params["emails"] as? [String] ?? [],
                    note: text("note"), photo: photo)
            case "desktop.contacts.name":
                return try contacts.name(of: text("id"))
            case "desktop.contacts.edit_name":
                try contacts.editName(of: text("id"), oldGiven: text("old_given"), oldFamily: text("old_family"),
                    given: text("given"), family: text("family"))
                return NSNull()
            case "desktop.contacts.edit_note":
                try contacts.writeNote(to: text("id"), old: text("old"), value: text("value"))
                return NSNull()
            case "desktop.contacts.add":
                try contacts.addDetail(to: text("id"), kind: text("kind"), value: text("value"))
                return NSNull()
            default:
                throw MacSourceError.provider
            }
        }
    }

    func run(_ source: String, request: Bool) -> String {
        queue.sync {
            if source == "imessage" {
                do {
                    var after = try number(core("imessage.cursor", [:]))
                    // One timer tick can catch up several pages without monopolizing the helper.
                    for _ in 0..<5 {
                        let page = try messages.page(after: after)
                        let next = try number(core("imessage.ingest", page))
                        if next == after { return "ready" }
                        after = next
                    }
                    return "catching_up"
                } catch MacMessagesError.historyMissing {
                    return "messages_missing"
                } catch MacSourceError.denied {
                    return "denied"
                } catch {
                    return "error"
                }
            }
            guard ["maccontacts", "maccalendar", "macphotos"].contains(source) else { return "error" }
            let isContacts = source == "maccontacts"
            let isPhotos = source == "macphotos"
            let method = isContacts ? "contacts" : "calendar"
            let access = isContacts ? contacts.access() : (isPhotos ? photos.access() : calendar.access())
            if access == "needs_access" && request && pendingPermission[source] == nil {
                let attempt = UUID()
                pendingPermission[source] = attempt
                permissionErrors.remove(source)
                queue.asyncAfter(deadline: .now() + 120) { [self] in
                    guard pendingPermission[source] == attempt else { return }
                    pendingPermission.removeValue(forKey: source)
                    permissionErrors.insert(source)
                }
                DispatchQueue.main.async { [self] in
                    let completed: (String) -> Void = { [self] result in
                        queue.async { [self] in
                            guard pendingPermission[source] == attempt else { return }
                            pendingPermission.removeValue(forKey: source)
                            if result == "permission_error" { permissionErrors.insert(source) }
                        }
                    }
                    if isContacts { contacts.requestAccess(completion: completed) }
                    else if isPhotos { photos.requestAccess(completion: completed) }
                    else { calendar.requestAccess(completion: completed) }
                }
            }
            if isPhotos {
                if access == "ready" || access == "limited" {
                    permissionErrors.remove(source)
                    return syncPhotos(access: access, refresh: request)
                }
                photoBrowsing = false
                resetPhotoScan()
                lastPhotoScan = nil
                if pendingPermission[source] != nil { return "waiting" }
                return permissionErrors.contains(source) && access == "needs_access" ? "permission_error" : access
            }
            if access != "ready" {
                if !isContacts { cachedCalendar = nil }
                if access == "denied" {
                    _ = try? core(method + ".device_state", ["network": source, "state": "off"])
                }
                if pendingPermission[source] != nil { return "waiting" }
                if access == "needs_access" && permissionErrors.contains(source) { return "permission_error" }
                return access
            }
            permissionErrors.remove(source)
            do {
                let snapshot = try isContacts ? contacts.snapshot() : calendar.snapshot(now: Date())
                _ = try core(method + ".device_sync", snapshot)
                if !isContacts {
                    cachedCalendar = snapshot
                    syncCalendarHistory()
                }
                return "ready"
            } catch {
                _ = try? core(method + ".device_state", [
                    "network": source, "state": "error", "message": "Could not complete the Mac source read",
                ])
                return "error"
            }
        }
    }

    private func syncCalendarHistory() {
        let uptime = ProcessInfo.processInfo.systemUptime
        guard uptime >= nextCalendarHistoryAttempt else { return }
        do {
            guard let window = try core("calendar.history_next", ["network": "maccalendar"]) as? [String: Any],
                  let start = window["window_start"] as? NSNumber, let end = window["window_end"] as? NSNumber,
                  !ProcessInfo.processInfo.isLowPowerModeEnabled,
                  let path = historyDevice.networkPath(), path.satisfied, !path.expensive else { return }
            nextCalendarHistoryAttempt = uptime + 1_800
            let page = try calendar.history(start: start.int64Value, end: end.int64Value)
            _ = try core("calendar.device_history", page)
        } catch {
            // A failed history page keeps its cursor. It cannot invalidate the live calendar snapshot.
            nextCalendarHistoryAttempt = uptime + 1_800
        }
    }

    private func syncPhotos(access: String, refresh: Bool) -> String {
        if refresh {
            resetPhotoScan()
            lastPhotoScan = nil
        }
        if photoCursor == nil, let lastPhotoScan, Date().timeIntervalSince(lastPhotoScan) < 300 {
            return access
        }
        do {
            if photoScanID == nil { photoScanID = UUID() }
            let page = try photos.page(after: photoCursor, limit: 500)
            guard let assets = page["assets"] as? [[String: Any]],
                  let scan = photoScanID, let coverage = page["coverage"] as? String else {
                throw MacSourceError.provider
            }
            _ = try core("macphotos.ingest", [
                "assets": assets, "scan_id": scan.uuidString.lowercased(),
                "offset": photoOffset, "coverage": coverage,
            ])
            photoBrowsing = access == "ready"
            photoCursor = page["next_cursor"] as? String
            photoOffset += assets.count
            if photoCursor != nil { return access == "limited" ? "limited_catching_up" : "catching_up" }
            resetPhotoScan()
            lastPhotoScan = Date()
            return access
        } catch {
            resetPhotoScan()
            return "error"
        }
    }

    private func resetPhotoScan() {
        photoCursor = nil
        photoScanID = nil
        photoOffset = 0
    }

    func stopPhotoBrowsing() {
        queue.sync {
            photoBrowsing = false
            resetPhotoScan()
            lastPhotoScan = nil
        }
    }

    func canBrowsePhotos() -> Bool {
        queue.sync { photoBrowsing && photos.access() == "ready" }
    }

    func photoThumbnail(id: String, size: Int) -> String? {
        guard canBrowsePhotos() else { return nil }
        let finished = DispatchSemaphore(value: 0)
        let result = PhotoThumbnailResult()
        photos.thumbnail(id: id, maxSize: size) { data in
            result.set(data)
            finished.signal()
        }
        guard finished.wait(timeout: .now() + 9) == .success, canBrowsePhotos() else { return nil }
        return result.base64()
    }

    func calendarOccurrences(ids: Set<String>, start: Int64, end: Int64) throws -> [[String: Any]] {
        try queue.sync {
            guard calendar.access() == "ready", let cachedCalendar,
                  let instances = cachedCalendar["instances"] as? [[String: Any]] else { throw MacSourceError.denied }
            return instances.filter { row in
                guard let id = row["calendar_id"] as? String, ids.contains(id),
                      let begin = row["begin"] as? NSNumber, let finish = row["end"] as? NSNumber else { return false }
                return begin.int64Value < end && max(begin.int64Value + 1, finish.int64Value) > start
            }
        }
    }

    func calendarDetails(id: String) throws -> [String: Any] {
        try queue.sync {
            guard calendar.access() == "ready", let cachedCalendar,
                  let instances = cachedCalendar["instances"] as? [[String: Any]],
                  let instance = instances.first(where: { $0["event_id"] as? String == id }) else {
                throw MacSourceError.denied
            }
            let attendees = cachedCalendar["attendees"] as? [String: [[String: Any]]] ?? [:]
            let reminders = cachedCalendar["reminders"] as? [String: [Int]] ?? [:]
            return [
                "attendees": attendees[id] ?? [],
                "reminders": reminders[id] ?? [],
                "self_status": instance["self_status"] as? Int ?? 0,
            ]
        }
    }

    private func number(_ result: Any) throws -> Int64 {
        guard let value = result as? NSNumber else { throw MacSourceError.provider }
        return value.int64Value
    }
}

private final class PhotoThumbnailResult: @unchecked Sendable {
    private let lock = NSLock()
    private var bytes: Data?

    func set(_ bytes: Data?) { lock.withLock { self.bytes = bytes } }
    func base64() -> String? { lock.withLock { bytes?.base64EncodedString() } }
}
