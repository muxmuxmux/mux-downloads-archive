import Contacts
import Foundation
import Security

enum MacSourceError: Error {
    case denied, incomplete, provider
}

final class MacContactsSource {
    private let store = CNContactStore()

    private(set) lazy var notesAllowed: Bool = {
        guard let task = SecTaskCreateFromSelf(nil) else { return false }
        return SecTaskCopyValueForEntitlement(task, "com.apple.developer.contacts.notes" as CFString, nil) as? Bool == true
    }()

    func access() -> String {
        Self.access(for: CNContactStore.authorizationStatus(for: .contacts))
    }

    static func access(for status: CNAuthorizationStatus) -> String {
        switch status {
        case .authorized: return "ready"
        case .notDetermined: return "needs_access"
        case .denied: return "denied"
        case .restricted: return "restricted"
        default: return "restricted"
        }
    }

    func requestAccess(completion: @escaping (String) -> Void) {
        guard access() == "needs_access" else { completion(access()); return }
        store.requestAccess(for: .contacts) { [self] _, error in
            completion(macPermissionOutcome(status: access(), error: error))
        }
    }

    func snapshot(isCancelled: () -> Bool = { false }) throws -> [String: Any] {
        guard access() == "ready" else { throw MacSourceError.denied }
        var keys: [CNKeyDescriptor] = [
            CNContactFormatter.descriptorForRequiredKeys(for: .fullName),
            CNContactIdentifierKey as NSString,
            CNContactPhoneNumbersKey as NSString,
            CNContactEmailAddressesKey as NSString,
            CNContactThumbnailImageDataKey as NSString,
            CNContactPostalAddressesKey as NSString,
            CNContactOrganizationNameKey as NSString,
            CNContactDepartmentNameKey as NSString,
            CNContactJobTitleKey as NSString,
            CNContactBirthdayKey as NSString,
            CNContactUrlAddressesKey as NSString,
        ]
        if notesAllowed { keys.append(CNContactNoteKey as NSString) }
        let request = CNContactFetchRequest(keysToFetch: keys)
        do {
            return try collectContacts(with: request, isCancelled: isCancelled)
        } catch let error as NSError where notesAllowed && error.domain == CNErrorDomain &&
                                            error.code == CNError.Code.unauthorizedKeys.rawValue {
            // Preserve ordinary sync if the signed entitlement cannot be used by Contacts.
            notesAllowed = false
            return try self.snapshot(isCancelled: isCancelled)
        }
    }

    private func collectContacts(with request: CNContactFetchRequest, isCancelled: () -> Bool) throws -> [String: Any] {
        var snapshot = MacContactsSnapshot()
        var interrupted = false
        try withoutActuallyEscaping(isCancelled) { cancelled in
            try store.enumerateContacts(with: request) { contact, stop in
                let accepted = snapshot.add(
                    key: contact.identifier,
                    name: CNContactFormatter.string(from: contact, style: .fullName) ?? "",
                    phones: contact.phoneNumbers.map { $0.value.stringValue },
                    emails: contact.emailAddresses.map { $0.value as String },
                    cancelled: cancelled(),
                    extra: Self.details(contact),
                    photo: contact.thumbnailImageData
                )
                if !accepted {
                    interrupted = true
                    stop.pointee = true
                }
            }
        }
        return try snapshot.finish(access: access(), cancelled: interrupted || isCancelled())
    }

    private static func details(_ contact: CNContact) -> [String: Any] {
        var fields: [[String: String]] = []
        var addresses: [[String: String]] = []
        var events: [[String: String]] = []
        func add(_ kind: String, _ value: String, _ label: String? = nil) {
            guard !value.isEmpty else { return }
            var row = ["kind": kind, "value": value]
            if let label { row["label"] = CNLabeledValue<NSString>.localizedString(forLabel: label) }
            fields.append(row)
        }
        for phone in contact.phoneNumbers { add("phone", phone.value.stringValue, phone.label) }
        for email in contact.emailAddresses { add("email", email.value as String, email.label) }
        for postal in contact.postalAddresses {
            let address = postal.value
            let formatted = CNPostalAddressFormatter.string(from: address, style: .mailingAddress)
            addresses.append([
                "formatted": formatted, "city": address.city, "region": address.state,
                "country": address.country.isEmpty ? address.isoCountryCode : address.country,
                "label": postal.label.map { CNLabeledValue<NSString>.localizedString(forLabel: $0) } ?? "",
            ])
            add("postal", formatted, postal.label)
        }
        if contact.isKeyAvailable(CNContactNoteKey) { add("note", contact.note) }
        add("company", contact.organizationName)
        add("department", contact.departmentName)
        add("title", contact.jobTitle)
        for url in contact.urlAddresses { add("website", url.value as String, url.label) }
        if let birthday = contact.birthday, let month = birthday.month, let day = birthday.day,
           (1...12).contains(month), (1...31).contains(day) {
            let date = birthday.year.flatMap { (1...9999).contains($0) ? $0 : nil }
                .map { String(format: "%04d-%02d-%02d", $0, month, day) }
                ?? String(format: "--%02d-%02d", month, day)
            add("birthday", date)
            events.append(["type": "birthday", "date": date])
        }
        return [
            "details": fields, "addresses": addresses, "company": contact.organizationName,
            "title": contact.jobTitle, "events": events,
        ]
    }
}

struct MacContactsSnapshot {
    private var rows: [[String: Any]] = []
    private var bytes = 0
    private var photoBytes = 0

    mutating func add(key: String, name: String, phones: [String], emails: [String], cancelled: Bool,
                      extra: [String: Any] = [:], photo: Data? = nil) -> Bool {
        guard !cancelled, rows.count < 20_000, (1...512).contains(key.utf8.count) else { return false }
        var row = extra
        row["key"] = key
        row["name"] = name
        row["phones"] = phones
        row["emails"] = emails
        guard let size = try? JSONSerialization.data(withJSONObject: row).count,
              bytes + size <= 8_000_000 else { return false }
        bytes += size
        if let photo, !photo.isEmpty {
            let encoded = (photo.count + 2) / 3 * 4
            if photo.count <= 128_000 && photoBytes + encoded <= 8_000_000 {
                row["photo"] = photo.base64EncodedString()
                photoBytes += encoded
            } else {
                row["photo_omitted"] = true
            }
        }
        rows.append(row)
        return true
    }

    func finish(access: String, cancelled: Bool) throws -> [String: Any] {
        guard access == "ready" else { throw MacSourceError.denied }
        guard !cancelled else { throw MacSourceError.incomplete }
        return ["network": "maccontacts", "region": Locale.current.region?.identifier ?? "", "contacts": rows]
    }
}

func macPermissionOutcome(status: String, error: Error?) -> String {
    if status == "ready" || status == "denied" || status == "restricted" { return status }
    return error == nil ? "needs_access" : "permission_error"
}
