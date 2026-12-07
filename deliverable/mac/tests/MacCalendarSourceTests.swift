// Run with xcrun swiftc -swift-version 5 -target arm64-apple-macos13.0
// deliverable/mac/MacCalendarSource.swift deliverable/mac/tests/MacCalendarSourceTests.swift -o /tmp/mux-calendar-tests
import EventKit
import Foundation

@main
struct MacCalendarSourceTests {
    static func main() throws {
        try permissionStates()
        try snapshotWindowAndCalendars()
        try occurrenceIdentityAndPayload()
        try historyPayload()
        try allDayAndDST()
        try cancellationAndMalformedReads()
        print("Mac Calendar synthetic checks passed (6 cases)")
    }

    static let zone = TimeZone(identifier: "America/Toronto")!
    static let now = Date(timeIntervalSince1970: 1_772_964_000)
    static let work = calendar("work/meeting", "source/one")

    static func calendar(_ id: String, _ source: String, modifiable: Bool = true, subscribed: Bool = false,
                         birthday: Bool = false, delegated: Bool = false) -> MacCalendarRecord {
        MacCalendarRecord(identifier: id, sourceIdentifier: source, sourceLabel: "Fixture account",
                          title: "Fixture calendar", color: 0xFFAABBCC, modifiable: modifiable,
                          subscribed: subscribed, birthday: birthday, delegated: delegated)
    }

    static func participant(_ url: String, _ name: String, _ status: EKParticipantStatus,
                            selfParticipant: Bool = false) -> MacCalendarParticipant {
        MacCalendarParticipant(url: URL(string: url)!, name: name, status: status, currentUser: selfParticipant)
    }

    static func check(_ condition: @autoclosure () -> Bool, _ message: String) throws {
        if !condition() { throw Failure.assertion(message) }
    }

    enum Failure: Error { case assertion(String) }

    static func permissionStates() throws {
        try check(MacCalendarSource.access(for: .notDetermined) == "needs_access", "unknown access")
        try check(MacCalendarSource.access(for: .denied) == "denied", "denied access")
        try check(MacCalendarSource.access(for: .restricted) == "restricted", "restricted access")
        if #available(macOS 14.0, *) {
            try check(MacCalendarSource.access(for: .fullAccess) == "ready", "full access")
            try check(MacCalendarSource.access(for: .writeOnly) == "needs_access", "write-only requires an upgrade to read")
        } else {
            try check(MacCalendarSource.access(for: .authorized) == "ready", "legacy access")
        }
    }

    static func snapshotWindowAndCalendars() throws {
        let window = try MacCalendarSnapshot.window(around: now)
        try check(window.start.timeIntervalSince(now) == -30 * 86_400, "30-day lookback")
        try check(window.end.timeIntervalSince(now) == 90 * 86_400, "90-day lookahead")

        let optIn = [
            calendar("read-only", "source/one", modifiable: false),
            calendar("subscription", "source/two", subscribed: true),
            calendar("birthday", "source/two", birthday: true),
            calendar("delegate", "source/three", delegated: true),
        ]
        var snapshot = try MacCalendarSnapshot(window: window, zone: zone, calendars: [work] + optIn)
        try snapshot.add(MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "ongoing",
            start: window.start.addingTimeInterval(-60), end: window.start.addingTimeInterval(60)))
        try snapshot.add(MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "tooLate",
            start: window.end, end: window.end.addingTimeInterval(60)))
        let params = try snapshot.finish(checkpoint: {})
        let rows = params["calendars"] as! [[String: Any]]
        let events = params["instances"] as! [[String: Any]]
        try check(params["network"] as? String == "maccalendar" && params["zone"] as? String == zone.identifier, "Core source")
        try check(rows.count == 5 && rows.filter { $0["access"] as? Int == 500 }.count == 1, "default import eligibility")
        try check(rows.allSatisfy { ($0["id"] as? String)?.contains("/") == false && $0["visible"] as? Bool == true },
            "slash-safe, selectable identifiers")
        try check(rows.filter { $0["account_name"] as? String == MacCalendarSnapshot.id("source", "source/one") }.count == 2,
            "one stable identity per source")
        try check(rows.allSatisfy { $0["account_label"] as? String == "Fixture account" }, "display label separate from identity")
        try check(events.count == 1, "ongoing included and upper boundary excluded")
        let data = try JSONSerialization.data(withJSONObject: params)
        try check((try? JSONSerialization.jsonObject(with: data)) != nil, "strict JSON snapshot")
    }

    static func occurrenceIdentityAndPayload() throws {
        let window = try MacCalendarSnapshot.window(around: now)
        var snapshot = try MacCalendarSnapshot(window: window, zone: zone, calendars: [work])
        let organizer = participant("mailto:alice%2Bteam@example.com", "Alice", .accepted, selfParticipant: true)
        let guest = participant("mailto:bob@example.com", "Bob", .tentative)
        let directoryGuest = participant("urn:uuid:opaque", "No email", .pending)
        var event = MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "repeating/event",
            start: now, end: now.addingTimeInterval(3_600))
        event.externalIdentifier = "recurrence/id"
        event.recurring = true
        event.daily = true
        event.status = .tentative
        event.organizer = organizer
        event.attendees = [organizer, guest, directoryGuest]
        event.location = "Room A"
        event.notes = "Fixture notes"
        event.url = URL(string: "https://example.com/meeting")!
        event.timeZone = TimeZone(identifier: "Pacific/Auckland")!
        let geofence = EKAlarm(relativeOffset: 0)
        geofence.structuredLocation = EKStructuredLocation(title: "Fixture location")
        geofence.proximity = .enter
        let emailAlarm = EKAlarm(relativeOffset: -600)
        emailAlarm.emailAddress = "alice@example.com"
        event.alarms = [
            EKAlarm(relativeOffset: -900), EKAlarm(relativeOffset: -900), EKAlarm(relativeOffset: -30),
            EKAlarm(relativeOffset: 900), EKAlarm(absoluteDate: now.addingTimeInterval(-1_800)), geofence, emailAlarm,
        ]

        var detached = MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "different/item",
            start: now.addingTimeInterval(90_000), end: now.addingTimeInterval(93_600))
        detached.externalIdentifier = "recurrence/id"
        detached.occurrenceDate = now.addingTimeInterval(86_400)
        detached.recurring = true
        detached.status = .canceled
        detached.attendees = [participant("mailto:alice%2Bteam@example.com", "Alice", .declined, selfParticipant: true)]
        try snapshot.add(detached)
        try snapshot.add(event)
        let params = try snapshot.finish(checkpoint: {})
        let instances = params["instances"] as! [[String: Any]]
        let regular = instances[0]
        let exception = instances[1]
        let eventID = regular["event_id"] as! String
        let exceptionID = exception["event_id"] as! String
        try check(!eventID.contains("/") && eventID != exceptionID, "occurrence-specific IDs")
        try check(regular["series_id"] as? String == exception["series_id"] as? String, "shared series")
        try check(regular["uid"] == nil && exception["uid"] == nil, "EventKit external ID is not an RFC UID")
        try check(regular["status"] as? Int == 0 && exception["status"] as? Int == 2, "event statuses")
        try check(regular["self_status"] as? Int == 1 && exception["self_status"] as? Int == 2, "self statuses")
        try check(exception["daily"] as? Bool == true, "detached event inherits observed series frequency")
        try check(regular["tz"] as? String == "Pacific/Auckland", "explicit timed zone")
        try check(regular["description"] as? String == "Fixture notes\nhttps://example.com/meeting", "provider URL survives")
        let guests = (params["attendees"] as! [String: [[String: Any]]])[eventID]!
        try check(guests.count == 2 && guests[0]["organizer"] as? Bool == true, "only exact email and organizer role")
        try check(guests[0]["email"] as? String == "alice+team@example.com" && guests[1]["status"] as? Int == 4, "mail URI and response")
        try check((params["reminders"] as! [String: [Int]])[eventID] == [15, 30], "accurate supported alerts")
        try check((params["calendars"] as! [[String: Any]])[0]["owner"] as? String == "alice+team@example.com", "exact owner")

        var rescheduled = MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "yet/another",
            start: detached.start.addingTimeInterval(1_800), end: detached.end.addingTimeInterval(1_800))
        rescheduled.externalIdentifier = detached.externalIdentifier
        rescheduled.occurrenceDate = detached.occurrenceDate
        rescheduled.recurring = true
        var anotherSync = try MacCalendarSnapshot(window: window, zone: zone, calendars: [work])
        try anotherSync.add(rescheduled)
        let renewed = try anotherSync.finish(checkpoint: {})
        try check((renewed["instances"] as! [[String: Any]])[0]["event_id"] as? String == exceptionID, "reschedule preserves occurrence ID")
    }

    static func historyPayload() throws {
        let window = DateInterval(start: now, duration: 90 * 86_400)
        var snapshot = try MacCalendarSnapshot(window: window, zone: zone, calendars: [work], historyOnly: true)
        try snapshot.add(MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "earlier",
                                               start: now.addingTimeInterval(-300), end: now.addingTimeInterval(300)))
        try snapshot.add(MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "boundary",
                                               start: window.end, end: window.end.addingTimeInterval(300)))
        var event = MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "fixture",
                                          start: now, end: now.addingTimeInterval(3_600))
        event.organizer = participant("mailto:alice@example.com", "Alice", .accepted, selfParticipant: true)
        event.attendees = [participant("mailto:bob@example.com", "Bob", .accepted)]
        event.title = "Fixture title"
        event.notes = "Fixture notes"
        event.location = "Fixture location"
        event.url = URL(string: "https://example.com")
        event.alarms = [EKAlarm(relativeOffset: -600)]
        try snapshot.add(event)
        let result = try snapshot.finish {}
        let instances = result["instances"] as? [[String: Any]] ?? []
        try check(instances.count == 1, "include only starts in the history page")
        try check(Set(instances[0].keys) == ["event_id", "calendar_id", "begin", "organizer", "status", "self_status"],
                 "history sends only counting fields")
        try check(instances[0]["organizer"] as? String == "", "the current user isn't a co-attendee")
        let attendees = result["attendees"] as? [String: [[String: Any]]] ?? [:]
        let people = attendees.values.flatMap { $0 }
        try check(people.map { $0["email"] as? String } == ["bob@example.com"],
                  "history sends only the other attendee addresses")
        try check(people.allSatisfy { $0["name"] as? String == "" }, "history omits attendee names")
        try check((result["reminders"] as? [String: [Int]])?.isEmpty == true, "history omits alarms")
    }

    static func allDayAndDST() throws {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = zone
        let start = calendar.date(from: DateComponents(year: 2026, month: 3, day: 8))!
        let end = calendar.date(from: DateComponents(year: 2026, month: 3, day: 9))!
        var snapshot = try MacCalendarSnapshot(window: MacCalendarSnapshot.window(around: start), zone: zone, calendars: [work])
        var event = MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "day",
            start: start, end: end)
        event.allDay = true
        event.timeZone = TimeZone(secondsFromGMT: 0)
        try snapshot.add(event)
        let params = try snapshot.finish(checkpoint: {})
        let occurrence = (params["instances"] as! [[String: Any]])[0]
        let length = (occurrence["end"] as! Int64) - (occurrence["begin"] as! Int64)
        try check(length == 23 * 3_600_000, "all-day duration crosses DST without date shift")
        try check(occurrence["tz"] as? String == zone.identifier, "floating event uses system zone")
    }

    static func cancellationAndMalformedReads() throws {
        let window = try MacCalendarSnapshot.window(around: now)
        var snapshot = try MacCalendarSnapshot(window: window, zone: zone, calendars: [work])
        var event = MacCalendarOccurrence(calendarIdentifier: work.identifier, itemIdentifier: "original",
                                          start: now, end: now.addingTimeInterval(60))
        event.recurring = true
        event.externalIdentifier = "series"
        try snapshot.add(event)

        var checks = 0
        do {
            _ = try snapshot.finish {
                checks += 1
                if checks == 2 { throw CancellationError() }
            }
            throw Failure.assertion("cancelled snapshot published")
        } catch is CancellationError {}
        do {
            _ = try snapshot.finish { throw MacCalendarReadError.storeChanged }
            throw Failure.assertion("invalidated snapshot published")
        } catch MacCalendarReadError.storeChanged {}

        // The occurrence key changes, but Core would still overwrite the same series plus begin.
        event.occurrenceDate = now.addingTimeInterval(-86_400)
        do {
            try snapshot.add(event)
            throw Failure.assertion("Core identity collision escaped")
        } catch MacCalendarReadError.conflictingOccurrence {}
        do {
            try snapshot.add(MacCalendarOccurrence(calendarIdentifier: "unknown", itemIdentifier: "bad",
                                                   start: now, end: now.addingTimeInterval(60)))
            throw Failure.assertion("orphaned occurrence escaped")
        } catch MacCalendarReadError.invalidOccurrence {}
    }
}
