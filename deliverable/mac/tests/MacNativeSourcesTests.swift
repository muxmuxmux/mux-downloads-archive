import Contacts
import Foundation
import SQLite3

@main
enum MacNativeSourcesTests {
    static func main() throws {
        precondition(macPermissionOutcome(status: "needs_access", error: MacSourceError.provider) == "permission_error")
        precondition(macPermissionOutcome(status: "denied", error: MacSourceError.provider) == "denied")
        precondition(macPermissionOutcome(status: "ready", error: nil) == "ready")
        precondition(MacContactsSource.access(for: .restricted) == "restricted")
        precondition(MacContactsSource.access(for: .denied) == "denied")
        precondition(MacContactsSource.access(for: .notDetermined) == "needs_access")
        var contacts = MacContactsSnapshot()
        precondition(contacts.add(key: "fixture-card", name: "Alice", phones: ["+16135550101"], emails: ["alice@example.com"], cancelled: false))
        precondition(contacts.add(key: "large-photo", name: "Bob", phones: [], emails: [], cancelled: false,
            extra: ["details": [["kind": "company", "value": "Example"]]], photo: Data(repeating: 0, count: 128_001)))
        precondition(!contacts.add(key: "cancelled", name: "", phones: [], emails: [], cancelled: true))
        do {
            _ = try contacts.finish(access: "ready", cancelled: true)
            preconditionFailure("Partial contacts snapshot accepted")
        } catch MacSourceError.incomplete {}
        do {
            _ = try contacts.finish(access: "denied", cancelled: false)
            preconditionFailure("A revoked grant accepted a contacts snapshot")
        } catch MacSourceError.denied {}
        let snapshot = try contacts.finish(access: "ready", cancelled: false)
        let cards = snapshot["contacts"] as! [[String: Any]]
        precondition(cards.count == 2 && cards[1]["photo_omitted"] as? Bool == true && cards[1]["details"] != nil)

        func typedFixture(_ value: String) -> [UInt8] {
            func cls(_ name: String, _ version: UInt8) -> [UInt8] {
                [0x84, 0x84, UInt8(name.utf8.count)] + Array(name.utf8) + [version]
            }
            let prefix: [UInt8] = [4, 11] + Array("streamtyped".utf8) + [0x81, 0xe8, 3, 0x84, 1, 0x40, 0x84]
            let header = prefix + cls("NSAttributedString", 0) + cls("NSObject", 0)
                + [0x85, 0x92, 0x84]
            let type = cls("NSString", 1) + [0x94, 0x84, 1, 0x2b]
            let size = value.utf8.count
            return header + type + [0x81, UInt8(size & 0xff), UInt8(size >> 8)] + Array(value.utf8) + [0x86]
        }
        let text = "Hello 😃 " + String(repeating: "a", count: 240)
        var typed = MessagesTypedText(bytes: typedFixture(text))
        precondition(typed.read() == text)
        var truncated = MessagesTypedText(bytes: Array(typedFixture(text).dropLast()))
        precondition(truncated.read() == nil)
        for path in CommandLine.arguments.dropFirst() {
            let data = try Data(contentsOf: URL(fileURLWithPath: path))
            var actual = MessagesTypedText(bytes: Array(data))
            precondition(actual.read()?.hasPrefix("Hello 😃 ") == true)
        }

        let dir = URL(fileURLWithPath: "/private/tmp", isDirectory: true).appendingPathComponent("mux-native-test." + UUID().uuidString)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: dir) }
        let database = dir.appendingPathComponent("chat.db")
        do {
            _ = try MacMessagesSource(database: database).page(after: 0)
            preconditionFailure("Reader created a missing store")
        } catch MacMessagesError.historyMissing {}
        precondition(!FileManager.default.fileExists(atPath: database.path))
        var conn: OpaquePointer?
        precondition(sqlite3_open(database.path, &conn) == SQLITE_OK)
        let attributed = try NSKeyedArchiver.archivedData(
            withRootObject: NSAttributedString(string: "A formatted message"), requiringSecureCoding: true)
        let hex = attributed.map { String(format: "%02x", $0) }.joined()
        let ddl = """
            CREATE TABLE message (guid, service, handle_id, is_from_me, date, text, attributedBody);
            CREATE TABLE chat (guid, display_name, style, service_name);
            CREATE TABLE handle (id);
            CREATE TABLE chat_message_join (chat_id, message_id);
            CREATE TABLE chat_handle_join (chat_id, handle_id);
            CREATE TABLE attachment (transfer_name);
            CREATE TABLE message_attachment_join (message_id, attachment_id);
            INSERT INTO message VALUES ('im', 'iMessage', 1, 0, 799000000000000000, 'Hi', NULL),
                ('sms','SMS',1,0,799000000000000000,'SMS',NULL),
                ('group','iMessage',2,0,799000001000000000,NULL,X'\(hex)');
            INSERT INTO chat VALUES ('direct','',45,'iMessage'), ('group','Test group',43,'iMessage');
            INSERT INTO handle VALUES ('alice@example.com'), ('+16135550101');
            INSERT INTO chat_message_join VALUES (1,1),(1,2),(2,3);
            INSERT INTO chat_handle_join VALUES (1,1),(2,1),(2,2);
            INSERT INTO attachment VALUES ('Memo.txt');
            INSERT INTO message_attachment_join VALUES (3,1);
            """
        precondition(sqlite3_exec(conn, ddl, nil, nil, nil) == SQLITE_OK)
        sqlite3_close(conn)
        let source = MacMessagesSource(database: database)
        let page = try source.page(after: 0)
        let rows = page["rows"] as! [[String: Any]]
        precondition(page["through"] as? Int64 == 3 && rows.count == 2)
        precondition(rows[0]["group"] as? Bool == false)
        precondition(rows[1]["group"] as? Bool == true)
        precondition(rows[1]["body"] as? String == "A formatted message")
        precondition(rows[1]["files"] as? [String] == ["Memo.txt"])
        let resumed = try source.page(after: 3)
        precondition((resumed["rows"] as? [[String: Any]])?.isEmpty == true)
        print("Mac Contacts permission and cancellation, and read-only Messages snapshot, scope and resume fixtures passed.")
    }
}
