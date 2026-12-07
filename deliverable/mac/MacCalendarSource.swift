@preconcurrency import EventKit
import AppKit
import Foundation

final class MacCalendarSource {
    private let store = EKEventStore()
    private let snapshotLock = NSLock()

    func access() -> String {
        Self.access(for: EKEventStore.authorizationStatus(for: .event))
    }

    static func access(for status: EKAuthorizationStatus) -> String {
        if #available(macOS 14.0, *) {
            switch status {
            case .notDetermined, .writeOnly: return "needs_access"
            case .fullAccess: return "ready"
            case .denied: return "denied"
            default: return "restricted"
            }
        }
        switch status {
        case .notDetermined: return "needs_access"
        case .authorized: return "ready"
        case .denied: return "denied"
        default: return "restricted"
        }
    }

    func requestAccess(completion: @escaping (String) -> Void) {
        let status = access()
        guard status == "needs_access" else {
            completion(status)
            return
        }
        let finish: EKEventStoreRequestAccessCompletionHandler = { _, error in
            completion(macPermissionOutcome(status: self.access(), error: error))
        }
        if #available(macOS 14.0, *) {
            store.requestFullAccessToEvents(completion: finish)
        } else {
            store.requestAccess(to: .event, completion: finish)
        }
    }

    func snapshot(now: Date) throws -> [String: Any] {
        try snapshot(window: MacCalendarSnapshot.window(around: now), historyOnly: false)
    }

    func history(start: Int64, end: Int64) throws -> [String: Any] {
        guard start > 0, end > start, end - start <= 90 * 86_400_000 else {
            throw MacCalendarReadError.invalidOccurrence
        }
        let window = DateInterval(start: Date(timeIntervalSince1970: Double(start) / 1_000),
                                  end: Date(timeIntervalSince1970: Double(end) / 1_000))
        return try snapshot(window: window, historyOnly: true)
    }

    private func snapshot(window: DateInterval, historyOnly: Bool) throws -> [String: Any] {
        try snapshotLock.withLock {
            let changes = MacCalendarReadChanges()
            let observer = NotificationCenter.default.addObserver(
                forName: .EKEventStoreChanged, object: nil, queue: nil
            ) { _ in
                changes.markChanged()
            }
            defer { NotificationCenter.default.removeObserver(observer) }

            func checkpoint() throws {
                if Thread.current.isCancelled || withUnsafeCurrentTask(body: { $0?.isCancelled ?? false }) {
                    throw CancellationError()
                }
                guard access() == "ready" else { throw MacCalendarReadError.accessUnavailable }
                guard !changes.changed else { throw MacCalendarReadError.storeChanged }
            }

            try checkpoint()
            let zone = TimeZone.current
            let calendars = store.calendars(for: .event)
            guard calendars.count <= 512 else { throw MacCalendarReadError.limitExceeded }
            let records = try calendars.map { calendar in
                try checkpoint()
                return try MacCalendarRecord(calendar)
            }
            var result = try MacCalendarSnapshot(window: window, zone: zone, calendars: records,
                                                 historyOnly: historyOnly)
            if !calendars.isEmpty {
                let predicate = store.predicateForEvents(withStart: window.start, end: window.end, calendars: calendars)
                var failure: Error?
                store.enumerateEvents(matching: predicate) { event, stop in
                    do {
                        try checkpoint()
                        try result.add(MacCalendarOccurrence(event, historyOnly: historyOnly))
                    } catch {
                        failure = error
                        stop.pointee = true
                    }
                }
                if let failure { throw failure }
            }
            return try result.finish(checkpoint: checkpoint)
        }
    }
}

private final class MacCalendarReadChanges: @unchecked Sendable {
    private let lock = NSLock()
    private var invalidated = false

    var changed: Bool { lock.withLock { invalidated } }

    func markChanged() {
        lock.withLock { invalidated = true }
    }
}

enum MacCalendarReadError: Error, Equatable {
    case accessUnavailable
    case storeChanged
    case invalidCalendar
    case invalidOccurrence
    case conflictingOccurrence
    case limitExceeded
}

struct MacCalendarRecord {
    let identifier: String
    let sourceIdentifier: String
    let sourceLabel: String
    let title: String
    let color: Int64
    let defaultIncluded: Bool

    var id: String { MacCalendarSnapshot.id("mac", identifier) }

    init(identifier: String, sourceIdentifier: String, sourceLabel: String, title: String, color: Int64,
         modifiable: Bool, subscribed: Bool, birthday: Bool, delegated: Bool) {
        self.identifier = identifier
        self.sourceIdentifier = sourceIdentifier
        self.sourceLabel = sourceLabel
        self.title = title
        self.color = color
        defaultIncluded = modifiable && !subscribed && !birthday && !delegated
    }

    init(_ calendar: EKCalendar) throws {
        guard let source = calendar.source else { throw MacCalendarReadError.invalidCalendar }
        let srgb = calendar.color?.usingColorSpace(.sRGB)
        let color: Int64
        if let srgb {
            let components = [srgb.alphaComponent, srgb.redComponent, srgb.greenComponent, srgb.blueComponent]
            color = components.reduce(0) { ($0 << 8) | Int64((min(1, max(0, $1)) * 255).rounded()) }
        } else {
            color = 0
        }
        self.init(identifier: calendar.calendarIdentifier, sourceIdentifier: source.sourceIdentifier, sourceLabel: source.title,
                  title: calendar.title, color: color, modifiable: calendar.allowsContentModifications,
                  subscribed: calendar.isSubscribed || calendar.type == .subscription || source.sourceType == .subscribed,
                  birthday: calendar.type == .birthday || source.sourceType == .birthdays, delegated: source.isDelegate)
    }
}

struct MacCalendarParticipant {
    let url: URL
    let name: String
    let status: EKParticipantStatus
    let currentUser: Bool
    let resource: Bool

    init(url: URL, name: String = "", status: EKParticipantStatus = .unknown, currentUser: Bool = false, resource: Bool = false) {
        self.url = url
        self.name = name
        self.status = status
        self.currentUser = currentUser
        self.resource = resource
    }

    init(_ participant: EKParticipant, historyOnly: Bool) {
        self.init(url: participant.url, name: historyOnly ? "" : participant.name ?? "", status: participant.participantStatus,
                  currentUser: participant.isCurrentUser,
                  resource: participant.participantType == .room || participant.participantType == .resource)
    }

    var email: String? {
        let address = url.path
        guard url.scheme?.lowercased() == "mailto", url.host == nil, url.fragment == nil,
              !address.isEmpty, !address.contains(where: { $0.isWhitespace || $0.isNewline || "<>,;".contains($0) }) else {
            return nil
        }
        let parts = address.split(separator: "@", omittingEmptySubsequences: false)
        guard parts.count == 2, !parts[0].isEmpty, !parts[1].isEmpty else { return nil }
        return address
    }

    var response: Int {
        switch status {
        case .accepted: return 1
        case .declined: return 2
        case .pending: return 3
        case .tentative: return 4
        default: return 0
        }
    }
}

struct MacCalendarOccurrence {
    let calendarIdentifier: String
    let itemIdentifier: String
    var externalIdentifier: String?
    let start: Date
    let end: Date
    var occurrenceDate: Date?
    var allDay = false
    var timeZone: TimeZone?
    var title = ""
    var location = ""
    var notes = ""
    var url: URL?
    var status: EKEventStatus = .none
    var recurring = false
    var daily = false
    var organizer: MacCalendarParticipant?
    var attendees: [MacCalendarParticipant] = []
    var alarms: [EKAlarm] = []

    init(calendarIdentifier: String, itemIdentifier: String, start: Date, end: Date) {
        self.calendarIdentifier = calendarIdentifier
        self.itemIdentifier = itemIdentifier
        self.start = start
        self.end = end
    }

    init(_ event: EKEvent, historyOnly: Bool) throws {
        guard let calendar = event.calendar, let start = event.startDate, let end = event.endDate else {
            throw MacCalendarReadError.invalidOccurrence
        }
        self.init(calendarIdentifier: calendar.calendarIdentifier, itemIdentifier: event.calendarItemIdentifier,
                  start: start, end: end)
        externalIdentifier = event.calendarItemExternalIdentifier
        occurrenceDate = event.occurrenceDate
        allDay = event.isAllDay
        timeZone = event.timeZone
        status = event.status
        recurring = event.hasRecurrenceRules || event.isDetached || occurrenceDate != nil
        organizer = event.organizer.map { MacCalendarParticipant($0, historyOnly: historyOnly) }
        attendees = event.attendees?.map { MacCalendarParticipant($0, historyOnly: historyOnly) } ?? []
        if !historyOnly {
            title = event.title ?? ""
            location = event.location ?? ""
            notes = event.notes ?? ""
            url = event.url
            daily = event.recurrenceRules?.contains { $0.frequency == .daily } == true
            alarms = event.alarms ?? []
        }
    }

    var eventStatus: Int {
        switch status {
        case .canceled: return 2
        case .tentative: return 0
        default: return 1
        }
    }
}

struct MacCalendarSnapshot {
    let window: DateInterval
    let zone: TimeZone
    private let calendars: [String: MacCalendarRecord]
    private let historyOnly: Bool
    private var instances: [[String: Any]] = []
    private var attendees: [String: [[String: Any]]] = [:]
    private var reminders: [String: [Int]] = [:]
    private var owners: [String: Set<String>] = [:]
    private var ids: Set<String> = []
    private var seriesBegins: Set<String> = []
    private var dailySeries: Set<String> = []

    static func window(around now: Date) throws -> DateInterval {
        let start = now.addingTimeInterval(-30 * 86_400)
        let end = now.addingTimeInterval(90 * 86_400)
        _ = try millis(start)
        _ = try millis(end)
        return DateInterval(start: start, end: end)
    }

    init(window: DateInterval, zone: TimeZone, calendars: [MacCalendarRecord], historyOnly: Bool = false) throws {
        self.window = window
        self.zone = zone
        self.historyOnly = historyOnly
        var index: [String: MacCalendarRecord] = [:]
        for calendar in calendars {
            guard !calendar.identifier.isEmpty, !calendar.sourceIdentifier.isEmpty,
                  index.updateValue(calendar, forKey: calendar.identifier) == nil else {
                throw MacCalendarReadError.invalidCalendar
            }
        }
        self.calendars = index
    }

    // Core parses its conversation paths using slash separators. Mac IDs also share the calendar
    // preference namespace with Android and must be distinct from Android's numeric IDs.
    static func id(_ namespace: String, _ value: String) -> String {
        namespace + "-" + Data(value.utf8).base64EncodedString()
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "=", with: "")
    }

    static func millis(_ date: Date) throws -> Int64 {
        let value = (date.timeIntervalSince1970 * 1_000).rounded()
        guard let result = Int64(exactly: value) else { throw MacCalendarReadError.invalidOccurrence }
        return result
    }

    mutating func add(_ event: MacCalendarOccurrence) throws {
        guard let calendar = calendars[event.calendarIdentifier], !event.itemIdentifier.isEmpty,
              event.start <= event.end else {
            throw MacCalendarReadError.invalidOccurrence
        }
        // Include an ongoing event that began before the window and exclude the exclusive end.
        guard event.start < window.end, event.end > window.start || event.start == window.start else { return }

        guard instances.count < 20_000 else { throw MacCalendarReadError.limitExceeded }
        var local = Calendar(identifier: .gregorian)
        local.timeZone = zone
        // EventKit supplies floating all-day dates in the Mac's local zone.
        let start = event.allDay ? local.startOfDay(for: event.start) : event.start
        let end = event.allDay ? local.startOfDay(for: event.end) : event.end
        if historyOnly && (start < window.start || start >= window.end) { return }
        let begin = try Self.millis(start)
        let finish = try Self.millis(end)
        let external = event.externalIdentifier.flatMap { $0.isEmpty ? nil : $0 }
        let series = external.map { Self.id("series", $0) } ?? Self.id("local", event.itemIdentifier)
        let item = event.recurring ? series : Self.id("local", event.itemIdentifier)
        let original = event.occurrenceDate ?? event.start
        let occurrence: String
        if event.allDay {
            let date = local.dateComponents([.year, .month, .day], from: original)
            guard let year = date.year, let month = date.month, let day = date.day else {
                throw MacCalendarReadError.invalidOccurrence
            }
            occurrence = "\(year)-\(month)-\(day)"
        } else {
            occurrence = try String(Self.millis(original))
        }
        let eventID = calendar.id + "." + item + (event.recurring ? "." + occurrence : "")
        guard ids.insert(eventID).inserted else { throw MacCalendarReadError.conflictingOccurrence }
        if event.recurring {
            let group = calendar.id + "." + series
            // Core keys an item by its series and actual begin, which can collide after a move.
            guard seriesBegins.insert(group + "@" + String(begin)).inserted else {
                throw MacCalendarReadError.conflictingOccurrence
            }
            if event.daily { dailySeries.insert(group) }
        }

        var participants: [String: [String: Any]] = [:]
        var selfResponse = 0
        var hasSelfResponse = false
        func include(_ participant: MacCalendarParticipant, organizer: Bool) {
            if participant.currentUser, !hasSelfResponse || participant.response != 0 {
                selfResponse = participant.response
                hasSelfResponse = true
            }
            guard let email = participant.email else { return }
            let key = email.lowercased()
            if participant.currentUser {
                owners[event.calendarIdentifier, default: []].insert(key)
                if historyOnly || !organizer { return }
            }
            let previous = participants[key]
            let previousName = previous?["name"] as? String ?? ""
            let previousStatus = previous?["status"] as? Int ?? 0
            participants[key] = [
                "name": historyOnly ? "" : (participant.name.isEmpty ? previousName : participant.name),
                "email": email,
                "status": participant.response == 0 ? previousStatus : participant.response,
                "organizer": organizer || previous?["organizer"] as? Bool == true,
                "resource": participant.resource || previous?["resource"] as? Bool == true,
            ]
        }
        for participant in event.attendees { include(participant, organizer: false) }
        if let organizer = event.organizer { include(organizer, organizer: true) }
        if !participants.isEmpty { attendees[eventID] = participants.keys.sorted().compactMap { participants[$0] } }

        var instance: [String: Any] = [
            "event_id": eventID,
            "calendar_id": calendar.id,
            "begin": begin,
            "organizer": historyOnly && event.organizer?.currentUser == true ? "" : event.organizer?.email ?? "",
            "status": event.eventStatus,
            "self_status": selfResponse,
        ]
        if event.recurring { instance["series_id"] = item }
        if !historyOnly {
            let alerts = Set(event.alarms.compactMap { alarm -> Int? in
                guard alarm.structuredLocation == nil, alarm.proximity == .none,
                      alarm.type == .display || alarm.type == .audio else { return nil }
                let lead = alarm.absoluteDate.map { start.timeIntervalSince($0) } ?? -alarm.relativeOffset
                guard lead >= 0 else { return nil }
                return Int(exactly: lead / 60)
            })
            if !alerts.isEmpty { reminders[eventID] = alerts.sorted() }

            var notes = event.notes
            if let url = event.url, ["https", "http"].contains(url.scheme?.lowercased() ?? ""),
               !notes.contains(url.absoluteString), !event.location.contains(url.absoluteString) {
                // Core extracts meeting links from the location and notes.
                notes = [notes, url.absoluteString].filter { !$0.isEmpty }.joined(separator: "\n")
            }
            instance.merge([
                "end": finish,
                "all_day": event.allDay,
                "tz": (event.allDay ? zone : event.timeZone ?? zone).identifier,
                "title": event.title,
                "location": event.location,
                "description": notes,
                "recurring": event.recurring,
                "daily": event.daily,
            ]) { _, new in new }
        }
        // EventKit's server identifier groups occurrences but is not guaranteed to be an iCalendar UID.
        instances.append(instance)
    }

    func finish(checkpoint: () throws -> Void) throws -> [String: Any] {
        try checkpoint()
        let calendarRows: [[String: Any]] = calendars.values.sorted { $0.id < $1.id }.map { calendar in
            let candidates = owners[calendar.identifier] ?? []
            return [
                "id": calendar.id,
                "account_name": Self.id("source", calendar.sourceIdentifier),
                "account_type": "eventkit",
                "account_label": calendar.sourceLabel,
                "name": calendar.title,
                "color": calendar.color,
                "owner": candidates.count == 1 ? candidates.first ?? "" : "",
                "access": calendar.defaultIncluded ? 500 : 0,
                "visible": true,
            ]
        }
        let occurrenceRows = instances.map { row -> [String: Any] in
            guard let id = row["calendar_id"] as? String, let series = row["series_id"] as? String,
                  dailySeries.contains(id + "." + series) else { return row }
            var daily = row
            daily["daily"] = true
            return daily
        }.sorted {
            let left = $0["begin"] as? Int64 ?? 0
            let right = $1["begin"] as? Int64 ?? 0
            return left == right ? ($0["event_id"] as? String ?? "") < ($1["event_id"] as? String ?? "") : left < right
        }
        let params: [String: Any] = [
            "network": "maccalendar",
            "window_start": try Self.millis(window.start),
            "window_end": try Self.millis(window.end),
            "zone": zone.identifier,
            "calendars": calendarRows,
            "instances": occurrenceRows,
            "attendees": attendees,
            "reminders": reminders,
        ]
        try checkpoint()
        return params
    }
}
