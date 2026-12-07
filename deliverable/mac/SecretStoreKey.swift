import Darwin
import Foundation
import Security

// The data key of the Core's encrypted secret store (data-model.md, "Secrets"). The random 32-byte
// key is a generic-password item in the login Keychain and is handed to the Core in memory only.

enum SecretStoreKeyLookup: Equatable {
    case found(Data), absent, unavailable(OSStatus)
}

enum SecretStoreKeyAction: Equatable {
    case use(Data)
    /// A fresh install: the item is absent and there is no store to lose.
    case create
    /// The item is absent but a store exists. Only the user's confirmed Start fresh may replace it.
    case askUser
    /// A locked Keychain, denied access or a malformed item: never replace the item, try again later.
    case refuse(OSStatus)
}

enum SecretStoreKeyResult: Equatable {
    case ready(Data)
    /// The Keychain item is missing while secrets.enc exists; the Core must not start yet.
    case keychainMissing
}

enum SecretStoreKeyError: Error, CustomStringConvertible {
    case keychain(OSStatus), random(OSStatus)

    var description: String {
        switch self {
        case .keychain(let status): return "secret store key unavailable from the Keychain (\(status))"
        case .random(let status): return "secret store key could not be generated (\(status))"
        }
    }
}

func secretStoreKeyAction(_ lookup: SecretStoreKeyLookup, storeExists: Bool) -> SecretStoreKeyAction {
    switch lookup {
    case .found(let key) where key.count == 32: return .use(key)
    case .found: return .refuse(errSecDecode)
    case .absent: return storeExists ? .askUser : .create
    case .unavailable(let status): return .refuse(status)
    }
}

/// Saves a new random key. `add` must fail rather than replace an existing item; if the item
/// reappeared in the meantime, its key is returned instead and `created` is false.
private func addNewKey(lookup: () -> SecretStoreKeyLookup, add: (Data) -> OSStatus,
                       random: () throws -> Data) throws -> (key: Data, created: Bool) {
    let key = try random()
    guard key.count == 32 else { throw SecretStoreKeyError.random(errSecParam) }
    let status = add(key)
    if status == errSecSuccess { return (key, true) }
    if status == errSecDuplicateItem, case .use(let existing) = secretStoreKeyAction(lookup(), storeExists: true) {
        return (existing, false)
    }
    throw SecretStoreKeyError.keychain(status)
}

/// Resolves the key at start (and on Retry). It creates a key only on a fresh install; a missing item
/// with an existing store is reported to the user, and nothing is created or moved.
func secretStoreKey(lookup: () -> SecretStoreKeyLookup, add: (Data) -> OSStatus,
                    random: () throws -> Data, storeExists: Bool) throws -> SecretStoreKeyResult {
    switch secretStoreKeyAction(lookup(), storeExists: storeExists) {
    case .use(let key):
        return .ready(key)
    case .refuse(let status):
        throw SecretStoreKeyError.keychain(status)
    case .askUser:
        return .keychainMissing
    case .create:
        return .ready(try addNewKey(lookup: lookup, add: add, random: random).key)
    }
}

/// The user's confirmed Start fresh. A key that is back by now is used and the store kept. Otherwise
/// a new key is saved first, then the store is renamed to secrets.enc.unreadable-<time>; it is never
/// deleted. Returns the key and the name the store was kept under, if it was moved.
func startFreshSecretStore(lookup: () -> SecretStoreKeyLookup, add: (Data) -> OSStatus,
                           random: () throws -> Data, store: URL, now: Date) throws -> (key: Data, keptAs: URL?) {
    let exists = FileManager.default.fileExists(atPath: store.path)
    switch secretStoreKeyAction(lookup(), storeExists: exists) {
    case .use(let key):
        return (key, nil)
    case .refuse(let status):
        throw SecretStoreKeyError.keychain(status)
    case .create, .askUser:
        let (key, created) = try addNewKey(lookup: lookup, add: add, random: random)
        guard created, exists else { return (key, nil) }
        let kept = store.deletingLastPathComponent().appendingPathComponent(
            store.lastPathComponent + ".unreadable-" + unreadableStamp(now))
        // RENAME_EXCL never replaces an earlier kept file.
        guard renamex_np(store.path, kept.path, UInt32(RENAME_EXCL)) == 0 else {
            // The Core keeps a store it cannot decrypt aside itself, so the start still goes on safely.
            return (key, nil)
        }
        return (key, kept)
    }
}

/// The same UTC form the Core uses for the files it keeps aside.
func unreadableStamp(_ date: Date) -> String {
    let format = DateFormatter()
    format.locale = Locale(identifier: "en_US_POSIX")
    format.timeZone = TimeZone(identifier: "UTC")
    format.dateFormat = "yyyyMMdd'T'HHmmss"
    return format.string(from: date)
}

/// The login Keychain item that holds the key; the identifiers are kept from the first Mac release.
struct SecretStoreKeychainItem {
    let service: String
    let account = "core-wrapping-key"

    private var query: [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
    }

    func lookup() -> SecretStoreKeyLookup {
        var item: CFTypeRef?
        let status = SecItemCopyMatching(
            query.merging([kSecReturnData as String: true]) { _, new in new } as CFDictionary, &item)
        switch status {
        case errSecSuccess:
            guard let key = item as? Data else { return .unavailable(errSecDecode) }
            return .found(key)
        case errSecItemNotFound:
            return .absent
        default:
            return .unavailable(status)
        }
    }

    func add(_ key: Data) -> OSStatus {
        SecItemAdd(query.merging([kSecValueData as String: key]) { _, new in new } as CFDictionary, nil)
    }
}

func secureRandomKey() throws -> Data {
    var bytes = [UInt8](repeating: 0, count: 32)
    let status = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
    guard status == errSecSuccess else { throw SecretStoreKeyError.random(status) }
    return Data(bytes)
}
