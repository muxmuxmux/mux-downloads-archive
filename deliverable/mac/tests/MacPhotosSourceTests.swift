// Run with xcrun swiftc -swift-version 5 -target arm64-apple-macos13.0 -warnings-as-errors
// deliverable/mac/MacPhotosSource.swift deliverable/mac/tests/MacPhotosSourceTests.swift -o /tmp/mux-mac-photos-tests
import Foundation
import Photos

@main
struct MacPhotosSourceTests {
    static func main() throws {
        try permissions()
        try readyPagingAndBounds()
        try limitedAndEmptyCoverage()
        try expiredAndInvalidCursors()
        try thumbnailAccessAndBounds()
        print("Mac Photos synthetic checks passed (5 cases)")
    }

    private enum Failure: Error {
        case assertion(String)
        case fixtureRead
    }

    private static func check(_ condition: @autoclosure () throws -> Bool, _ message: String) throws {
        if try !condition() { throw Failure.assertion(message) }
    }

    private static func expect<T: Error & Equatable>(_ error: T, _ operation: () throws -> Void) throws {
        do {
            try operation()
        } catch let actual as T where actual == error {
            return
        }
        throw Failure.assertion("Expected \(error)")
    }

    private static func permissions() throws {
        let states: [(PHAuthorizationStatus, String)] = [
            (.notDetermined, "needs_access"), (.denied, "denied"), (.restricted, "restricted"),
            (.authorized, "ready"), (.limited, "limited"),
        ]
        for (native, expected) in states {
            try check(MacPhotosAccess(native).rawValue == expected, "Native permission mapping")
        }
        let library = FakePhotosLibrary()
        let source = MacPhotosSource(library: library)
        for status in [MacPhotosAccess.denied, .restricted, .permissionError, .needsAccess] {
            library.access = status
            try check(source.access() == status.rawValue, "Unreadable state")
            try expect(MacPhotosError.accessUnavailable) { _ = try source.page(after: nil, limit: 5) }
        }
        library.access = .denied
        var completion = ""
        source.requestAccess { completion = $0 }
        try check(completion == "denied" && library.requestCount == 0, "Preserve existing decisions")
        library.access = .needsAccess
        source.requestAccess { completion = $0 }
        try check(completion == "ready" && library.requestCount == 1, "Explicit request only")
        try check(library.fetchCount == 0 && library.prepareCount == 0, "Permission checks never read assets")
    }

    private static func readyPagingAndBounds() throws {
        let library = FakePhotosLibrary()
        library.access = .ready
        library.rows = (0..<502).map { index in
            fixture("fixture/\(index)", kind: index == 0 ? .video : .image, dates: index == 0)
        }
        let source = MacPhotosSource(library: library)
        let first = try source.page(after: nil, limit: .max)
        let rows = first["assets"] as! [[String: Any]]
        try check(rows.count == 500 && first["coverage"] as? String == "limited", "Cap and intermediate coverage")
        try check(rows[0]["media_type"] as? String == "video" && rows[1]["media_type"] as? String == "image", "Media wire types")
        let id = rows[0]["id"] as! String
        try check(id.hasPrefix("macphotos:") && !id.contains("/"), "Stable namespaced ID")
        try check(rows[0]["creation_ms"] as? Int64 == 12_500 && rows[0]["modification_ms"] as? Int64 == 14_000, "Millisecond dates")
        try check(rows[1]["creation_ms"] == nil && rows[1]["modification_ms"] == nil, "Omit unknown dates")
        try check(rows[0]["width"] as? Int == 640 && rows[0]["height"] as? Int == 480, "Dimensions")
        try check(rows[0]["filename"] == nil && rows[0]["latitude"] == nil && rows[0]["longitude"] == nil, "Metadata privacy")
        let cursor = first["next_cursor"] as! String
        try check(cursor.hasPrefix("1.ready.") && cursor.hasSuffix(".500"), "Versioned cursor")
        _ = try JSONSerialization.data(withJSONObject: first, options: [.sortedKeys])

        let next = try source.page(after: cursor, limit: .min)
        try check((next["assets"] as! [[String: Any]]).count == 1, "Clamp zero or negative limits")
        let terminal = try source.page(after: next["next_cursor"] as? String, limit: 500)
        try check((terminal["assets"] as! [[String: Any]]).count == 1, "Return remaining rows")
        try check(terminal["next_cursor"] == nil && terminal["coverage"] as? String == "full", "Terminal ready coverage")
        try check(library.fetchCount == 1, "One snapshot retained across pages")
        try expect(MacPhotosError.invalidCursor) { _ = try source.page(after: cursor, limit: 500) }

        let restarted = try source.page(after: nil, limit: 1)
        try check((restarted["assets"] as! [[String: Any]])[0]["id"] as? String == id, "IDs survive a new scan")
    }

    private static func limitedAndEmptyCoverage() throws {
        let library = FakePhotosLibrary()
        library.access = .limited
        library.rows = [fixture("selected-only")]
        let source = MacPhotosSource(library: library)
        let terminal = try source.page(after: nil, limit: 50)
        try check(terminal["coverage"] as? String == "limited" && terminal["next_cursor"] == nil, "Limited terminal is not full")
        try check((terminal["assets"] as! [[String: Any]]).count == 1, "Granted assets only")
        library.rows = []
        let emptyLimited = try source.page(after: nil, limit: 50)
        try check(emptyLimited["coverage"] as? String == "limited", "Empty limited coverage")
        library.access = .ready
        let emptyReady = try source.page(after: nil, limit: 50)
        try check(emptyReady["coverage"] as? String == "full" && emptyReady["next_cursor"] == nil, "Authoritative empty ready coverage")
    }

    private static func expiredAndInvalidCursors() throws {
        let library = FakePhotosLibrary()
        library.access = .ready
        library.rows = [fixture("a"), fixture("b")]
        let source = MacPhotosSource(library: library)
        func start() throws -> String { try source.page(after: nil, limit: 1)["next_cursor"] as! String }

        let forged = try start()
        let wrongOffset = String(forged.dropLast()) + "2"
        try expect(MacPhotosError.invalidCursor) { _ = try source.page(after: wrongOffset, limit: 1) }
        let old = try start()
        _ = try start()
        try expect(MacPhotosError.invalidCursor) { _ = try source.page(after: old, limit: 1) }
        let otherProcess = MacPhotosSource(library: library)
        let processCursor = try start()
        try expect(MacPhotosError.invalidCursor) { _ = try otherProcess.page(after: processCursor, limit: 1) }

        let revoked = try start()
        library.access = .limited
        try expect(MacPhotosError.invalidCursor) { _ = try source.page(after: revoked, limit: 10) }
        library.access = .ready
        let changed = try start()
        library.generation += 1
        try expect(MacPhotosError.invalidSnapshot) { _ = try source.page(after: changed, limit: 1) }

        library.readRow = { index in if index == 1 { library.generation += 1 } }
        let duringLastPage = try start()
        try expect(MacPhotosError.invalidSnapshot) { _ = try source.page(after: duringLastPage, limit: 1) }
        library.readRow = { index in if index == 1 { throw Failure.fixtureRead } }
        do {
            _ = try source.page(after: nil, limit: 5)
            throw Failure.assertion("Asset read failure returned partial data")
        } catch Failure.fixtureRead {}
        library.readRow = nil
    }

    private static func thumbnailAccessAndBounds() throws {
        let library = FakePhotosLibrary()
        library.access = .limited
        library.rows = [fixture("fixture/selected")]
        let source = MacPhotosSource(library: library)
        let page = try source.page(after: nil, limit: 1)
        let id = (page["assets"] as! [[String: Any]])[0]["id"] as! String
        let preview = Data([0xff, 0xd8, 0xff, 0xd9])
        library.thumbnailData = [preview, nil]
        var callbacks: [Data?] = []
        source.thumbnail(id: id, maxSize: Int.max) { callbacks.append($0) }
        try check(callbacks == [preview], "Only first result forwarded")
        try check(library.thumbnailRequests.last?.0 == "fixture/selected" && library.thumbnailRequests.last?.1 == 1_024,
            "Decode exact local ID and cap dimensions")

        source.thumbnail(id: "not-a-macphotos-id", maxSize: 100) { callbacks.append($0) }
        source.thumbnail(id: id, maxSize: 0) { callbacks.append($0) }
        try check(library.thumbnailRequests.count == 1 && callbacks.count == 3, "Reject bad request before PhotoKit")

        library.thumbnailData = [Data(count: 2 * 1_024 * 1_024 + 1)]
        source.thumbnail(id: id, maxSize: 400) { callbacks.append($0) }
        try check(callbacks.last! == nil, "Cap outgoing bytes")

        library.thumbnailData = [preview]
        library.beforeThumbnail = { library.access = .denied }
        source.thumbnail(id: id, maxSize: 400) { callbacks.append($0) }
        try check(callbacks.last! == nil, "A revoked permission cannot deliver bytes")
        library.beforeThumbnail = nil
        let requestCount = library.thumbnailRequests.count
        source.thumbnail(id: id, maxSize: 400) { callbacks.append($0) }
        try check(library.thumbnailRequests.count == requestCount && callbacks.last! == nil, "Never look up assets while denied")
    }

    private static func fixture(_ id: String, kind: MacPhotosAsset.Kind = .image, dates: Bool = false) -> MacPhotosAsset {
        MacPhotosAsset(localIdentifier: id, kind: kind,
                       creationDate: dates ? Date(timeIntervalSince1970: 12.5) : nil,
                       modificationDate: dates ? Date(timeIntervalSince1970: 14) : nil,
                       width: 640, height: 480)
    }
}

private final class FakePhotosLibrary: MacPhotosLibrary {
    var access: MacPhotosAccess = .needsAccess
    var generation: UInt64 = 0
    var requestCount = 0
    var prepareCount = 0
    var fetchCount = 0
    var rows: [MacPhotosAsset] = []
    var readRow: ((Int) throws -> Void)?
    var thumbnailRequests: [(String, Int)] = []
    var thumbnailData: [Data?] = []
    var beforeThumbnail: (() -> Void)?

    func requestAccess(completion: @escaping () -> Void) {
        requestCount += 1
        access = .ready
        completion()
    }

    func prepareRead() { prepareCount += 1 }

    func assets() throws -> MacPhotosAssetSnapshot {
        fetchCount += 1
        return FakePhotosSnapshot(rows: rows, readRow: readRow)
    }

    func thumbnail(localIdentifier: String, dimension: Int, completion: @escaping (Data?) -> Void) {
        thumbnailRequests.append((localIdentifier, dimension))
        beforeThumbnail?()
        guard rows.contains(where: { $0.localIdentifier == localIdentifier }) else {
            completion(nil)
            return
        }
        for data in thumbnailData { completion(data) }
    }
}

private struct FakePhotosSnapshot: MacPhotosAssetSnapshot {
    let rows: [MacPhotosAsset]
    let readRow: ((Int) throws -> Void)?

    var count: Int { rows.count }

    func asset(at index: Int) throws -> MacPhotosAsset {
        try readRow?(index)
        return rows[index]
    }
}
