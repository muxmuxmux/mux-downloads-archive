import Contacts
import Foundation

/// A write refused with a reason the app can show (contacts.md "Saving and editing phone contacts").
struct MacContactsWriteError: Error {
    let message: String
}

/// Saving new contacts and names to the Mac's Contacts through CNContactStore. Every edit re-reads
/// the contact and writes only when it still holds the values the user saw; nothing is deleted.
extension MacContactsSource {
    private var writeStore: CNContactStore { CNContactStore() }

    private func requireAccess() throws {
        guard access() == "ready" else { throw MacContactsWriteError(message: "Allow mux to use Contacts first.") }
    }

    /// The containers a new contact can be saved in, and the default container's identifier.
    func writableContainers() throws -> [String: Any] {
        try requireAccess()
        let store = writeStore
        let containers = try store.containers(matching: nil)
        let rows: [[String: Any]] = containers.map { c in
            let name = c.name.isEmpty ? (c.type == .local ? "On this Mac" : "Contacts") : c.name
            return ["id": c.identifier, "name": name]
        }
        return ["containers": rows, "default": store.defaultContainerIdentifier()]
    }

    /// Saves a new contact in the container and returns its identifier. Refuses a number already saved.
    func createContact(container: String, given: String, family: String, phones: [String], emails: [String],
                       note: String, photo: Data?) throws -> String {
        try requireAccess()
        let store = writeStore
        let numbers = phones.map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
        let addresses = emails.map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
        guard !given.isEmpty || !family.isEmpty || !numbers.isEmpty || !addresses.isEmpty else {
            throw MacContactsWriteError(message: "Add a name, number or email address.")
        }
        for number in numbers {
            let predicate = CNContact.predicateForContacts(matching: CNPhoneNumber(stringValue: number))
            let found = try store.unifiedContacts(matching: predicate, keysToFetch: [CNContactFormatter.descriptorForRequiredKeys(for: .fullName)])
            if let first = found.first {
                let name = CNContactFormatter.string(from: first, style: .fullName) ?? "a contact"
                throw MacContactsWriteError(message: "This number is already saved as \(name).")
            }
        }
        let contact = CNMutableContact()
        contact.givenName = given
        contact.familyName = family
        contact.phoneNumbers = numbers.map { CNLabeledValue(label: CNLabelPhoneNumberMobile, value: CNPhoneNumber(stringValue: $0)) }
        contact.emailAddresses = addresses.map { CNLabeledValue(label: CNLabelOther, value: $0 as NSString) }
        let note = note.trimmingCharacters(in: .whitespacesAndNewlines)
        if !note.isEmpty {
            try requireNotes()
            contact.note = note
        }
        if let photo { contact.imageData = photo }
        let save = CNSaveRequest()
        save.add(contact, toContainerWithIdentifier: container)
        do {
            try store.execute(save)
        } catch {
            throw MacContactsWriteError(message: "Contacts could not save this contact.")
        }
        if !note.isEmpty {
            try verifyNote(id: contact.identifier, expected: note,
                           failure: "Contact saved, but Contacts did not confirm the note. Refresh it before retrying.")
        }
        return contact.identifier
    }

    private func requireNotes() throws {
        guard notesAllowed else {
            throw MacContactsWriteError(message: "This build cannot write notes in Mac Contacts.")
        }
    }

    private func verifyNote(id: String, expected: String, failure: String) throws {
        guard let saved = try? fetch(id, keys: [CNContactNoteKey as NSString]),
              saved.note == expected else { throw MacContactsWriteError(message: failure) }
    }

    /// Updates the contact's one note, only while it holds the value mux showed.
    func writeNote(to id: String, old: String, value: String) throws {
        try requireAccess()
        try requireNotes()
        let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { throw MacContactsWriteError(message: "Enter a note.") }
        let contact = try fetch(id, keys: [CNContactNoteKey as NSString])
        if old.isEmpty && contact.note == trimmed { return }
        guard contact.note.trimmingCharacters(in: .whitespacesAndNewlines) == old,
              let mutable = contact.mutableCopy() as? CNMutableContact else {
            throw MacContactsWriteError(message: "This note changed in Contacts. Check the current note before saving.")
        }
        mutable.note = trimmed
        let save = CNSaveRequest()
        save.update(mutable)
        do { try writeStore.execute(save) } catch {
            throw MacContactsWriteError(message: "Contacts could not save this note.")
        }
        try verifyNote(id: id, expected: trimmed, failure: "Contacts did not confirm the saved note. Refresh it before retrying.")
    }

    private func fetch(_ id: String, keys: [CNKeyDescriptor]) throws -> CNContact {
        do {
            return try writeStore.unifiedContact(withIdentifier: id, keysToFetch: keys)
        } catch {
            throw MacContactsWriteError(message: "This contact changed. Refresh it before saving.")
        }
    }

    /// The given and family name of a contact.
    func name(of id: String) throws -> [String: String] {
        try requireAccess()
        let contact = try fetch(id, keys: [CNContactGivenNameKey as NSString, CNContactFamilyNameKey as NSString])
        return ["given": contact.givenName, "family": contact.familyName]
    }

    /// Changes the name when the contact still holds the name the user saw.
    func editName(of id: String, oldGiven: String, oldFamily: String, given: String, family: String) throws {
        try requireAccess()
        guard !given.isEmpty || !family.isEmpty else { throw MacContactsWriteError(message: "Add a name.") }
        let contact = try fetch(id, keys: [CNContactGivenNameKey as NSString, CNContactFamilyNameKey as NSString])
        guard contact.givenName == oldGiven, contact.familyName == oldFamily else {
            throw MacContactsWriteError(message: "This name changed in Contacts. Check the current name before saving.")
        }
        guard let mutable = contact.mutableCopy() as? CNMutableContact else { throw MacContactsWriteError(message: "Contacts could not save this name.") }
        mutable.givenName = given
        mutable.familyName = family
        let save = CNSaveRequest()
        save.update(mutable)
        do { try writeStore.execute(save) } catch {
            throw MacContactsWriteError(message: "Contacts could not save this name.")
        }
    }

    /// Adds a phone number or email address to a contact unless it already has it.
    func addDetail(to id: String, kind: String, value: String) throws {
        if kind == "note" {
            try writeNote(to: id, old: "", value: value)
            return
        }
        try requireAccess()
        let trimmed = value.trimmingCharacters(in: .whitespaces)
        guard !trimmed.isEmpty, kind == "phone" || kind == "email" else { throw MacContactsWriteError(message: "This detail can't be saved to Contacts.") }
        let contact = try fetch(id, keys: [CNContactPhoneNumbersKey as NSString, CNContactEmailAddressesKey as NSString])
        guard let mutable = contact.mutableCopy() as? CNMutableContact else { throw MacContactsWriteError(message: "Contacts could not save this detail.") }
        if kind == "phone" {
            let digits = trimmed.filter(\.isNumber)
            if contact.phoneNumbers.contains(where: { $0.value.stringValue.filter(\.isNumber) == digits }) { return }
            mutable.phoneNumbers.append(CNLabeledValue(label: CNLabelPhoneNumberMobile, value: CNPhoneNumber(stringValue: trimmed)))
        } else {
            if contact.emailAddresses.contains(where: { ($0.value as String).lowercased() == trimmed.lowercased() }) { return }
            mutable.emailAddresses.append(CNLabeledValue(label: CNLabelOther, value: trimmed as NSString))
        }
        let save = CNSaveRequest()
        save.update(mutable)
        do { try writeStore.execute(save) } catch {
            throw MacContactsWriteError(message: "Contacts could not save this detail.")
        }
    }
}
