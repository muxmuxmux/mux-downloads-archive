// Run with xcrun swiftc -swift-version 5 -target arm64-apple-macos13.0 -warnings-as-errors
// deliverable/mac/SecretStoreKey.swift deliverable/mac/tests/SecretStoreKeyTests.swift -o /tmp/mux-secret-key-tests
// The tests use an in-memory Keychain and a temporary directory; they never touch the real Keychain.
import Foundation
import Security

/// A stand-in for the login Keychain item.
final class FakeKeychain {
    var item: Data?
    var failure: OSStatus?
    var adds = 0

    func lookup() -> SecretStoreKeyLookup {
        if let failure { return .unavailable(failure) }
        return item.map { .found($0) } ?? .absent
    }

    func add(_ key: Data) -> OSStatus {
        adds += 1
        if item != nil { return errSecDuplicateItem }
        item = key
        return errSecSuccess
    }
}

/// precondition, but the checked expression may throw.
func expect(_ condition: @autoclosure () throws -> Bool, line: UInt = #line) throws {
    let passed = try condition()
    precondition(passed, "check failed", line: line)
}

@main
enum SecretStoreKeyTests {
    static func main() throws {
        let stored = Data(repeating: 7, count: 32)
        let fresh = Data(repeating: 9, count: 32)
        let random = { fresh }

        try expect(secretStoreKeyAction(.found(stored), storeExists: true) == .use(stored))
        try expect(secretStoreKeyAction(.found(Data(repeating: 7, count: 16)), storeExists: true) == .refuse(errSecDecode))
        try expect(secretStoreKeyAction(.absent, storeExists: false) == .create)
        try expect(secretStoreKeyAction(.absent, storeExists: true) == .askUser)
        try expect(secretStoreKeyAction(.unavailable(errSecInteractionNotAllowed), storeExists: true)
            == .refuse(errSecInteractionNotAllowed))

        // An existing item is used and never rewritten.
        var keychain = FakeKeychain()
        keychain.item = stored
        try expect(try secretStoreKey(lookup: keychain.lookup, add: keychain.add, random: random, storeExists: true)
            == .ready(stored))
        try expect(keychain.adds == 0)

        // Fresh install: no item and no store, so a key is created silently.
        keychain = FakeKeychain()
        try expect(try secretStoreKey(lookup: keychain.lookup, add: keychain.add, random: random, storeExists: false)
            == .ready(fresh))
        try expect(keychain.item == fresh && keychain.adds == 1)

        // Synthetic store on disk.
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("mux-secret-key-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let store = dir.appendingPathComponent("secrets.enc")
        let original = Data("most-secrets-v1\nsynthetic ciphertext for Alice and Bob".utf8)
        try original.write(to: store)

        // A missing item with an existing store: nothing is created and nothing is moved.
        keychain = FakeKeychain()
        try expect(try secretStoreKey(lookup: keychain.lookup, add: keychain.add, random: random, storeExists: true)
            == .keychainMissing)
        try expect(keychain.adds == 0 && keychain.item == nil)
        try expect(try Data(contentsOf: store) == original)
        try expect(try FileManager.default.contentsOfDirectory(atPath: dir.path) == ["secrets.enc"])

        // Retry while it is still missing changes nothing; once it reappears, Retry uses it.
        try expect(try secretStoreKey(lookup: keychain.lookup, add: keychain.add, random: random, storeExists: true)
            == .keychainMissing)
        keychain.item = stored
        try expect(try secretStoreKey(lookup: keychain.lookup, add: keychain.add, random: random, storeExists: true)
            == .ready(stored))
        try expect(keychain.adds == 0 && (try Data(contentsOf: store)) == original)

        // Start fresh with the item back by now: the store is kept and the old key used.
        var started = try startFreshSecretStore(lookup: keychain.lookup, add: keychain.add, random: random,
                                                store: store, now: Date())
        try expect(started.key == stored && started.keptAs == nil && (try Data(contentsOf: store)) == original)

        // Start fresh with the item still missing: a new key, and the store kept aside byte-identical.
        keychain = FakeKeychain()
        let when = Date(timeIntervalSince1970: 1_800_000_000)
        started = try startFreshSecretStore(lookup: keychain.lookup, add: keychain.add, random: random,
                                            store: store, now: when)
        try expect(started.key == fresh && keychain.item == fresh)
        try expect(started.keptAs?.lastPathComponent == "secrets.enc.unreadable-" + unreadableStamp(when))
        try expect(unreadableStamp(when) == "20270115T080000")
        try expect(!FileManager.default.fileExists(atPath: store.path))
        try expect(try Data(contentsOf: started.keptAs!) == original)

        // A second Start fresh at the same time never replaces the earlier kept file.
        try Data("second synthetic store".utf8).write(to: store)
        keychain = FakeKeychain()
        started = try startFreshSecretStore(lookup: keychain.lookup, add: keychain.add, random: random,
                                            store: store, now: when)
        try expect(started.keptAs == nil && (try Data(contentsOf: dir.appendingPathComponent(
            "secrets.enc.unreadable-" + unreadableStamp(when)))) == original)

        // A locked or denied Keychain neither creates nor moves anything, at start or on Start fresh.
        for status in [errSecInteractionNotAllowed, errSecAuthFailed, errSecUserCanceled] {
            keychain = FakeKeychain()
            keychain.failure = status
            let before = try Data(contentsOf: store)
            try expect((try? secretStoreKey(lookup: keychain.lookup, add: keychain.add, random: random,
                                              storeExists: true)) == nil)
            try expect((try? startFreshSecretStore(lookup: keychain.lookup, add: keychain.add, random: random,
                                                     store: store, now: Date())) == nil)
            try expect(keychain.adds == 0 && (try Data(contentsOf: store)) == before)
        }

        // A malformed item is left in place.
        keychain = FakeKeychain()
        keychain.item = Data(repeating: 7, count: 31)
        try expect((try? secretStoreKey(lookup: keychain.lookup, add: keychain.add, random: random,
                                          storeExists: true)) == nil)
        try expect(keychain.adds == 0)

        // Errors carry the status only.
        let message = String(describing: SecretStoreKeyError.keychain(errSecInteractionNotAllowed))
        try expect(message.contains("\(errSecInteractionNotAllowed)"))

        let generated = try secureRandomKey()
        try expect(generated.count == 32 && generated != Data(count: 32))
        print("SecretStoreKeyTests passed")
    }
}
