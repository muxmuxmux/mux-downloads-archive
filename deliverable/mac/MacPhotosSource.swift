import AppKit
import Foundation
import ImageIO
@preconcurrency import Photos
import UniformTypeIdentifiers

final class MacPhotosSource {
    private static let pageCap = 500
    private static let thumbnailDimensionCap = 1_024
    private static let thumbnailBytesCap = 2 * 1_024 * 1_024
    private static let identifierBytesCap = 1_024

    private let library: MacPhotosLibrary
    private let lock = NSLock()
    private var lastAccess: MacPhotosAccess?
    private var scan: Scan?

    private struct Scan {
        let id = UUID()
        let access: MacPhotosAccess
        let generation: UInt64
        let assets: MacPhotosAssetSnapshot
        var offset = 0

        var cursor: String { "1.\(access.rawValue).\(id.uuidString.lowercased()).\(offset)" }
    }

    init() {
        library = NativeMacPhotosLibrary()
    }

    init(library: MacPhotosLibrary) {
        self.library = library
    }

    func access() -> String {
        lock.withLock { observeAccess().rawValue }
    }

    func requestAccess(completion: @escaping (String) -> Void) {
        let current = access()
        guard current == MacPhotosAccess.needsAccess.rawValue else {
            completion(current)
            return
        }
        library.requestAccess { [self] in
            completion(access())
        }
    }

    func page(after: String?, limit: Int) throws -> [String: Any] {
        try lock.withLock {
            do {
                try Self.checkCancellation()
                let current = observeAccess()
                guard current.canRead else { throw MacPhotosError.accessUnavailable }
                var state: Scan
                if let after {
                    guard let scan, after == scan.cursor else { throw MacPhotosError.invalidCursor }
                    state = scan
                } else {
                    scan = nil
                    library.prepareRead()
                    let generation = library.generation
                    state = Scan(access: current, generation: generation, assets: try library.assets())
                }

                try validate(state)
                let count = state.assets.count
                guard count >= state.offset else { throw MacPhotosError.invalidSnapshot }
                let pageSize = min(max(1, limit), Self.pageCap, count - state.offset)
                let end = state.offset + pageSize
                var assets: [[String: Any]] = []
                assets.reserveCapacity(pageSize)
                for index in state.offset..<end {
                    try Self.checkCancellation()
                    assets.append(try Self.encode(state.assets.asset(at: index)))
                }
                try validate(state)

                let terminal = end == count
                var result: [String: Any] = [
                    "assets": assets,
                    "coverage": terminal && current == .ready ? "full" : "limited",
                ]
                if terminal {
                    scan = nil
                } else {
                    state.offset = end
                    result["next_cursor"] = state.cursor
                    scan = state
                }
                return result
            } catch {
                scan = nil
                throw error
            }
        }
    }

    func thumbnail(id: String, maxSize: Int, completion: @escaping (Data?) -> Void) {
        guard maxSize > 0, let identifier = Self.localIdentifier(from: id) else {
            completion(nil)
            return
        }
        let current = lock.withLock { observeAccess() }
        guard current.canRead else {
            completion(nil)
            return
        }
        library.prepareRead()
        let generation = library.generation
        let output = MacPhotosThumbnailCompletion(completion)
        // The host RPC's caller must receive a result even if no final PhotoKit callback arrives.
        DispatchQueue.global(qos: .userInitiated).asyncAfter(deadline: .now() + 8) {
            output.finish(nil)
        }
        library.thumbnail(localIdentifier: identifier, dimension: min(maxSize, Self.thumbnailDimensionCap)) { [self] data in
            guard self.lock.withLock({ self.observeAccess() }) == current, self.library.generation == generation,
                  let data, !data.isEmpty, data.count <= Self.thumbnailBytesCap else {
                output.finish(nil)
                return
            }
            output.finish(data)
        }
    }

    private func observeAccess() -> MacPhotosAccess {
        let current = library.access
        if current != lastAccess {
            scan = nil
            lastAccess = current
        }
        return current
    }

    private func validate(_ state: Scan) throws {
        try Self.checkCancellation()
        guard observeAccess() == state.access, library.generation == state.generation else {
            throw MacPhotosError.invalidSnapshot
        }
    }

    private static func checkCancellation() throws {
        if Thread.current.isCancelled || withUnsafeCurrentTask(body: { $0?.isCancelled ?? false }) {
            throw CancellationError()
        }
    }

    private static func encode(_ asset: MacPhotosAsset) throws -> [String: Any] {
        guard !asset.localIdentifier.isEmpty, asset.localIdentifier.utf8.count <= identifierBytesCap,
              asset.width >= 0, asset.height >= 0 else { throw MacPhotosError.invalidSnapshot }
        var row: [String: Any] = [
            "id": "macphotos:" + token(Data(asset.localIdentifier.utf8)),
            "media_type": asset.kind.rawValue,
            "width": asset.width,
            "height": asset.height,
        ]
        if let timestamp = millis(asset.creationDate) { row["creation_ms"] = timestamp }
        if let timestamp = millis(asset.modificationDate) { row["modification_ms"] = timestamp }
        return row
    }

    private static func millis(_ date: Date?) -> Int64? {
        guard let date else { return nil }
        return Int64(exactly: (date.timeIntervalSince1970 * 1_000).rounded())
    }

    private static func token(_ data: Data) -> String {
        data.base64EncodedString()
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "=", with: "")
    }

    private static func localIdentifier(from id: String) -> String? {
        let prefix = "macphotos:"
        guard id.hasPrefix(prefix), id.utf8.count <= prefix.count + (identifierBytesCap + 2) / 3 * 4 else { return nil }
        let value = String(id.dropFirst(prefix.count))
        let base64 = value.replacingOccurrences(of: "_", with: "/").replacingOccurrences(of: "-", with: "+")
        let padded = base64 + String(repeating: "=", count: (4 - base64.count % 4) % 4)
        guard let data = Data(base64Encoded: padded), !data.isEmpty, data.count <= identifierBytesCap,
              token(data) == value else { return nil }
        return String(data: data, encoding: .utf8)
    }
}

enum MacPhotosError: Error, Equatable {
    case accessUnavailable
    case invalidCursor
    case invalidSnapshot
}

enum MacPhotosAccess: String {
    case ready, restricted, denied, limited
    case needsAccess = "needs_access"
    case permissionError = "permission_error"

    var canRead: Bool { self == .ready || self == .limited }

    init(_ status: PHAuthorizationStatus) {
        switch status {
        case .authorized: self = .ready
        case .limited: self = .limited
        case .restricted: self = .restricted
        case .denied: self = .denied
        case .notDetermined: self = .needsAccess
        @unknown default: self = .permissionError
        }
    }
}

struct MacPhotosAsset {
    enum Kind: String { case image, video }

    let localIdentifier: String
    let kind: Kind
    let creationDate: Date?
    let modificationDate: Date?
    let width: Int
    let height: Int
}

protocol MacPhotosAssetSnapshot {
    var count: Int { get }
    func asset(at index: Int) throws -> MacPhotosAsset
}

protocol MacPhotosLibrary {
    var access: MacPhotosAccess { get }
    var generation: UInt64 { get }
    func requestAccess(completion: @escaping () -> Void)
    func prepareRead()
    func assets() throws -> MacPhotosAssetSnapshot
    func thumbnail(localIdentifier: String, dimension: Int, completion: @escaping (Data?) -> Void)
}

private final class NativeMacPhotosLibrary: NSObject, MacPhotosLibrary, PHPhotoLibraryChangeObserver {
    private let registrationLock = NSLock()
    private let generationLock = NSLock()
    private var registeredLibrary: PHPhotoLibrary?
    private var revision: UInt64 = 0

    deinit {
        registeredLibrary?.unregisterChangeObserver(self)
    }

    var access: MacPhotosAccess {
        MacPhotosAccess(PHPhotoLibrary.authorizationStatus(for: .readWrite))
    }

    var generation: UInt64 { generationLock.withLock { revision } }

    func requestAccess(completion: @escaping () -> Void) {
        PHPhotoLibrary.requestAuthorization(for: .readWrite) { _ in completion() }
    }

    func prepareRead() {
        registrationLock.withLock {
            guard registeredLibrary == nil, access.canRead else { return }
            let library = PHPhotoLibrary.shared()
            library.register(self)
            registeredLibrary = library
        }
    }

    func photoLibraryDidChange(_ changeInstance: PHChange) {
        generationLock.withLock { revision &+= 1 }
    }

    func assets() throws -> MacPhotosAssetSnapshot {
        guard access.canRead else { throw MacPhotosError.accessUnavailable }
        let options = Self.fetchOptions()
        options.sortDescriptors = [NSSortDescriptor(key: "creationDate", ascending: false)]
        return NativeMacPhotosSnapshot(results: PHAsset.fetchAssets(with: options))
    }

    private static func fetchOptions() -> PHFetchOptions {
        let options = PHFetchOptions()
        options.predicate = NSPredicate(format: "mediaType == %d OR mediaType == %d",
                                       PHAssetMediaType.image.rawValue, PHAssetMediaType.video.rawValue)
        options.includeHiddenAssets = false
        options.includeAllBurstAssets = true
        return options
    }

    func thumbnail(localIdentifier: String, dimension: Int, completion: @escaping (Data?) -> Void) {
        DispatchQueue.global(qos: .userInitiated).async {
            guard self.access.canRead,
                  let asset = PHAsset.fetchAssets(withLocalIdentifiers: [localIdentifier], options: Self.fetchOptions()).firstObject,
                  !asset.isHidden, asset.mediaType == .image || asset.mediaType == .video else {
                completion(nil)
                return
            }
            let options = PHImageRequestOptions()
            options.isNetworkAccessAllowed = false
            options.deliveryMode = .highQualityFormat
            options.resizeMode = .exact
            let manager = PHImageManager.default()
            let result = MacPhotosThumbnailCompletion(completion)
            let request = manager.requestImage(
                for: asset, targetSize: CGSize(width: dimension, height: dimension),
                contentMode: .aspectFit, options: options
            ) { image, info in
                if info?[PHImageCancelledKey] as? Bool == true || info?[PHImageErrorKey] != nil ||
                    info?[PHImageResultIsInCloudKey] as? Bool == true {
                    result.finish(nil)
                } else if info?[PHImageResultIsDegradedKey] as? Bool != true {
                    result.finish(image.flatMap { Self.jpeg($0, dimension: dimension) })
                }
            }
            DispatchQueue.global(qos: .userInitiated).asyncAfter(deadline: .now() + 8) {
                if result.finish(nil) { manager.cancelImageRequest(request) }
            }
        }
    }

    private static func jpeg(_ image: NSImage, dimension: Int) -> Data? {
        guard let original = image.cgImage(forProposedRect: nil, context: nil, hints: nil) else { return nil }
        let largest = max(original.width, original.height)
        guard largest > 0 else { return nil }
        let scaled: CGImage
        if largest > dimension {
            let scale = Double(dimension) / Double(largest)
            let width = max(1, Int((Double(original.width) * scale).rounded(.down)))
            let height = max(1, Int((Double(original.height) * scale).rounded(.down)))
            guard let context = CGContext(
                data: nil, width: width, height: height, bitsPerComponent: 8, bytesPerRow: 0,
                space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
            ) else { return nil }
            context.interpolationQuality = .high
            context.draw(original, in: CGRect(x: 0, y: 0, width: width, height: height))
            guard let resized = context.makeImage() else { return nil }
            scaled = resized
        } else {
            scaled = original
        }
        let data = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(data, UTType.jpeg.identifier as CFString, 1, nil) else {
            return nil
        }
        CGImageDestinationAddImage(destination, scaled, [kCGImageDestinationLossyCompressionQuality: 0.82] as CFDictionary)
        return CGImageDestinationFinalize(destination) ? data as Data : nil
    }
}

private struct NativeMacPhotosSnapshot: MacPhotosAssetSnapshot {
    let results: PHFetchResult<PHAsset>

    var count: Int { results.count }

    func asset(at index: Int) throws -> MacPhotosAsset {
        let asset = results.object(at: index)
        guard !asset.isHidden else { throw MacPhotosError.invalidSnapshot }
        let kind: MacPhotosAsset.Kind
        switch asset.mediaType {
        case .image: kind = .image
        case .video: kind = .video
        default: throw MacPhotosError.invalidSnapshot
        }
        return MacPhotosAsset(localIdentifier: asset.localIdentifier, kind: kind,
                             creationDate: asset.creationDate, modificationDate: asset.modificationDate,
                             width: asset.pixelWidth, height: asset.pixelHeight)
    }
}

private final class MacPhotosThumbnailCompletion: @unchecked Sendable {
    private let lock = NSLock()
    private var completion: ((Data?) -> Void)?

    init(_ completion: @escaping (Data?) -> Void) {
        self.completion = completion
    }

    @discardableResult
    func finish(_ data: Data?) -> Bool {
        let callback = lock.withLock {
            let callback = completion
            completion = nil
            return callback
        }
        callback?(data)
        return callback != nil
    }
}
