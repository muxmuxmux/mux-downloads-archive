import Darwin
import Foundation
import SQLite3

enum MacMessagesError: Error {
    case historyMissing
}

struct MacMessagesSource {
    let database: URL

    func page(after: Int64) throws -> [String: Any] {
        var db: OpaquePointer?
        let rc = sqlite3_open_v2(database.path, &db, SQLITE_OPEN_READONLY | SQLITE_OPEN_NOFOLLOW, nil)
        defer { if let db { sqlite3_close(db) } }
        guard rc == SQLITE_OK, let db else {
            let reason = db.map { sqlite3_system_errno($0) }
            if rc == SQLITE_CANTOPEN && reason == ENOENT { throw MacMessagesError.historyMissing }
            if rc == SQLITE_PERM || reason == EACCES || reason == EPERM { throw MacSourceError.denied }
            throw MacSourceError.provider
        }
        sqlite3_busy_timeout(db, 1000)
        guard sqlite3_exec(db, "BEGIN", nil, nil, nil) == SQLITE_OK else { throw MacSourceError.provider }
        let hasAttributedBody = sqlite3_table_column_metadata(db, nil, "message", "attributedBody", nil, nil, nil, nil, nil) == SQLITE_OK
        let attributedBody = hasAttributedBody ? "CASE WHEN length(m.attributedBody) <= 65536 THEN m.attributedBody END" : "NULL"
        let query = """
            WITH page AS (
                SELECT ROWID FROM message WHERE ROWID > ? ORDER BY ROWID LIMIT 60
            )
            SELECT m.ROWID, m.guid, c.guid, coalesce(c.display_name, ''), c.style,
                   coalesce(sender.id, ''), m.is_from_me, m.date,
                   substr(coalesce(m.text, ''), 1, 16000), c.ROWID, \(attributedBody)
            FROM page JOIN message m ON m.ROWID = page.ROWID
            LEFT JOIN chat_message_join cm ON cm.message_id = m.ROWID AND m.service = 'iMessage'
            LEFT JOIN chat c ON c.ROWID = cm.chat_id AND c.service_name = 'iMessage'
            LEFT JOIN handle sender ON sender.ROWID = m.handle_id
            ORDER BY m.ROWID, c.ROWID
            LIMIT 513
            """
        var rows: [[String: Any]] = []
        var through = after
        try statement(db, query, after) { s in
            var count = 0
            while try step(s) {
                count += 1
                guard count <= 512 else { throw MacSourceError.incomplete }
                let sequence = sqlite3_column_int64(s, 0)
                through = max(through, sequence)
                let chat = string(s, 2)
                guard !chat.isEmpty else { continue }
                let chatRow = sqlite3_column_int64(s, 9)
                let members = try values(db, """
                    SELECT h.id FROM chat_handle_join j JOIN handle h ON h.ROWID = j.handle_id
                    WHERE j.chat_id = ? ORDER BY h.ROWID LIMIT 129
                    """, chatRow, limit: 128)
                let files = try values(db, """
                    SELECT a.transfer_name FROM message_attachment_join j JOIN attachment a ON a.ROWID = j.attachment_id
                    WHERE j.message_id = ? ORDER BY a.ROWID LIMIT 32
                    """, sequence, limit: 32)
                let rawTime = sqlite3_column_int64(s, 7)
                let millis = rawTime > 10_000_000_000 ? rawTime / 1_000_000 : rawTime * 1000
                guard millis > 0 else { continue }
                let plain = string(s, 8)
                let body = plain.isEmpty ? attributedText(s, 10) : plain
                rows.append([
                    "row": sequence, "guid": string(s, 1), "chat": chat, "title": string(s, 3),
                    "group": members.count != 1 || sqlite3_column_int(s, 4) != 45,
                    "sender": string(s, 5), "members": members, "from_me": sqlite3_column_int(s, 6) != 0,
                    "ts": millis + 978_307_200_000, "body": body, "files": files,
                ])
            }
        }
        return ["after": after, "through": through, "region": Locale.current.region?.identifier ?? "", "rows": rows]
    }

    private func statement(_ db: OpaquePointer, _ query: String, _ value: Int64,
                           read: (OpaquePointer) throws -> Void) throws {
        var statement: OpaquePointer?
        guard sqlite3_prepare_v2(db, query, -1, &statement, nil) == SQLITE_OK, let statement else {
            throw MacSourceError.provider
        }
        defer { sqlite3_finalize(statement) }
        guard sqlite3_bind_int64(statement, 1, value) == SQLITE_OK else { throw MacSourceError.provider }
        try read(statement)
    }

    private func step(_ statement: OpaquePointer) throws -> Bool {
        switch sqlite3_step(statement) {
        case SQLITE_ROW: return true
        case SQLITE_DONE: return false
        default: throw MacSourceError.incomplete
        }
    }

    private func string(_ statement: OpaquePointer, _ column: Int32) -> String {
        sqlite3_column_text(statement, column).map { String(cString: $0) } ?? ""
    }

    private func attributedText(_ statement: OpaquePointer, _ column: Int32) -> String {
        let count = Int(sqlite3_column_bytes(statement, column))
        guard (8...65536).contains(count), let blob = sqlite3_column_blob(statement, column) else { return "" }
        let data = Data(bytes: blob, count: count)
        let text: String?
        if data.starts(with: Data("bplist00".utf8)) {
            text = (try? NSKeyedUnarchiver.unarchivedObject(ofClass: NSAttributedString.self, from: data))?.string
        } else {
            var archive = MessagesTypedText(bytes: Array(data))
            text = archive.read()
        }
        return String((text ?? "").replacingOccurrences(of: "\u{fffc}", with: "").prefix(16_000))
    }

    private func values(_ db: OpaquePointer, _ query: String, _ value: Int64, limit: Int) throws -> [String] {
        var values: [String] = []
        try statement(db, query, value) { s in
            while try step(s) {
                guard values.count < limit else { throw MacSourceError.incomplete }
                let value = String(string(s, 0).prefix(512))
                if !value.isEmpty { values.append(value) }
            }
        }
        return values
    }
}


/// Read the first NSString field from Foundation's little-endian typedstream shape.
struct MessagesTypedText {
    let bytes: [UInt8]
    private var cursor = 0

    init(bytes: [UInt8]) { self.bytes = bytes }

    mutating func read() -> String? {
        guard consume([4, 11] + Array("streamtyped".utf8)), number() != nil,
              consume([0x84, 1, 0x40, 0x84]) else { return nil } // root literal object
        _ = declaration("NSMutableAttributedString", version: 0)
        guard declaration("NSAttributedString", version: 0), declaration("NSObject", version: 0),
              consume([0x85, 0x92, 0x84]) else { return nil } // nil superclass, shared @, literal object
        let mutable = declaration("NSMutableString", version: 1)
        guard declaration("NSString", version: 1), consume([mutable ? 0x95 : 0x94, 0x84, 1, 0x2b]),
              let size = number(), size >= 0, size < bytes.count - cursor else { return nil }
        let value = String(bytes: bytes[cursor..<(cursor + size)], encoding: .utf8)
        cursor += size
        return consume([0x86]) ? value : nil
    }

    private mutating func declaration(_ name: String, version: UInt8) -> Bool {
        consume([0x84, 0x84, UInt8(name.utf8.count)] + Array(name.utf8) + [version])
    }

    private mutating func consume(_ expected: [UInt8]) -> Bool {
        guard expected.count <= bytes.count - cursor,
              bytes[cursor..<(cursor + expected.count)].elementsEqual(expected) else { return false }
        cursor += expected.count
        return true
    }

    private mutating func number() -> Int? {
        guard cursor < bytes.count else { return nil }
        let tag = bytes[cursor]
        cursor += 1
        if tag < 0x80 { return Int(tag) }
        let width: Int
        switch tag {
        case 0x81: width = 2
        case 0x82: width = 4
        default: return nil
        }
        guard width <= bytes.count - cursor else { return nil }
        var value = 0
        for index in 0..<width { value |= Int(bytes[cursor + index]) << (8 * index) }
        cursor += width
        return value
    }
}
