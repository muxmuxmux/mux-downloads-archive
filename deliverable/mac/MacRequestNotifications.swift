import AppKit
import Foundation
import UserNotifications

/// New requests on the Mac (requests.md "Notifications"): a request that notifies posts a native
/// notification titled with the requester and network, with the request's first message or context
/// as its text and the requester's round picture attached, or their letter avatar without one.
enum MacRequestNotifications {
    struct Spec: Equatable {
        let identifier: String
        let title: String
        let body: String
        /// The requester's picture as the core resolved it, a local blob URI or "".
        let picture: String
        let letterName: String
    }

    static let labels = ["whatsapp": "WhatsApp", "telegram": "Telegram", "messenger": "Messenger",
                         "signal": "Signal", "matrix": "Matrix", "instagram": "Instagram", "discord": "Discord",
                         "linkedin": "LinkedIn", "facebook": "Facebook", "github": "GitHub", "steam": "Steam",
                         "reddit": "Reddit", "x": "X", "googlechat": "Google Chat", "slack": "Slack"]

    /// The notification of a request.new event that notifies, nil for any other event.
    static func spec(for event: [String: Any]) -> Spec? {
        guard event["type"] as? String == "request.new", event["notify"] as? Bool == true,
              let request = event["request"] as? [String: Any] else { return nil }
        func str(_ key: String) -> String {
            (request[key] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        }
        let network = str("network")
        let who = [str("name"), str("handle")].first { !$0.isEmpty } ?? "Someone"
        let label = labels[network] ?? network.capitalized
        let picture = str("avatar")
        return Spec(identifier: "request-" + str("id"),
                    title: label.isEmpty ? who : who + " · " + label,
                    body: [str("preview"), str("context")].first { !$0.isEmpty } ?? "New request",
                    picture: picture.hasPrefix("mxc://") ? picture : "",
                    letterName: who)
    }

    /// The letter the app's avatar draws: a phone number's last 3 digits, else the first letter or
    /// digit, upper-cased.
    static func letter(_ name: String) -> String {
        let digits = name.filter(\.isNumber)
        let phoneLike = !digits.isEmpty && name.allSatisfy { $0.isNumber || " +-()".contains($0) }
        if phoneLike { return String(digits.suffix(3)) }
        return name.first { $0.isLetter || $0.isNumber }.map { String($0).uppercased() } ?? "?"
    }

    /// A round PNG of the picture at [path], or of the letter avatar when there is none or it
    /// cannot be read.
    static func avatarPNG(picturePath: String?, letterName: String, size: Int = 256) -> Data? {
        let picture = picturePath.flatMap { NSImage(contentsOfFile: $0) }
            .flatMap { $0.cgImage(forProposedRect: nil, context: nil, hints: nil) }
        guard let context = CGContext(data: nil, width: size, height: size, bitsPerComponent: 8, bytesPerRow: 0,
                                      space: CGColorSpaceCreateDeviceRGB(),
                                      bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else { return nil }
        let rect = CGRect(x: 0, y: 0, width: size, height: size)
        context.addEllipse(in: rect)
        context.clip()
        if let picture {
            // Fill the circle, cropping the longer side around the centre.
            let scale = CGFloat(size) / CGFloat(min(picture.width, picture.height))
            let w = CGFloat(picture.width) * scale, h = CGFloat(picture.height) * scale
            context.interpolationQuality = .high
            context.draw(picture, in: CGRect(x: (CGFloat(size) - w) / 2, y: (CGFloat(size) - h) / 2, width: w, height: h))
        } else {
            context.setFillColor(CGColor(red: 0.85, green: 0.88, blue: 0.95, alpha: 1))
            context.fill(rect)
            let text = letter(letterName)
            let font = NSFont.boldSystemFont(ofSize: CGFloat(size) / (text.count > 1 ? 4.2 : 2.4))
            let attributed = NSAttributedString(string: text, attributes: [
                .font: font, .foregroundColor: NSColor(calibratedRed: 0.1, green: 0.11, blue: 0.13, alpha: 1)])
            let bounds = attributed.size()
            NSGraphicsContext.saveGraphicsState()
            NSGraphicsContext.current = NSGraphicsContext(cgContext: context, flipped: false)
            attributed.draw(at: NSPoint(x: (CGFloat(size) - bounds.width) / 2, y: (CGFloat(size) - bounds.height) / 2))
            NSGraphicsContext.restoreGraphicsState()
        }
        guard let image = context.makeImage() else { return nil }
        return NSBitmapImageRep(cgImage: image).representation(using: .png, properties: [:])
    }

    /// The notification content, with the requester's picture attached when the system accepts it.
    static func content(for spec: Spec, picturePath: String?) -> UNMutableNotificationContent {
        let content = UNMutableNotificationContent()
        content.title = spec.title
        content.body = spec.body
        if let png = avatarPNG(picturePath: picturePath, letterName: spec.letterName) {
            // The notification center moves the file into its own store.
            let url = FileManager.default.temporaryDirectory
                .appendingPathComponent("mux-request-\(UUID().uuidString).png")
            if (try? png.write(to: url, options: .atomic)) != nil,
               let attachment = try? UNNotificationAttachment(identifier: "avatar", url: url,
                                                              options: [UNNotificationAttachmentOptionsTypeHintKey: "public.png"]) {
                content.attachments = [attachment]
            } else {
                try? FileManager.default.removeItem(at: url)
            }
        }
        return content
    }
}
