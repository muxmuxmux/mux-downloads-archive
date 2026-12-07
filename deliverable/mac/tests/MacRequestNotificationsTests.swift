import AppKit
import Foundation

@main
enum MacRequestNotificationsTests {
    static func main() {
        // A notifying Discord friend request: requester and network, context, its local picture.
        let discord = MacRequestNotifications.spec(for: ["type": "request.new", "notify": true, "request": [
            "id": "req:7", "network": "discord", "name": "Alice", "avatar": "mxc://most.local/alice", "context": "Friend request"]])
        precondition(discord == .init(identifier: "request-req:7", title: "Alice · Discord", body: "Friend request",
                                      picture: "mxc://most.local/alice", letterName: "Alice"))
        // An Instagram message request without a picture shows its first message and the letter avatar.
        let instagram = MacRequestNotifications.spec(for: ["type": "request.new", "notify": true, "request": [
            "id": "conv:3", "network": "instagram", "name": "Bob", "preview": "hey there", "context": "Message request",
            "avatar": "https://example.com/b.jpg"]])
        precondition(instagram?.title == "Bob · Instagram" && instagram?.body == "hey there" && instagram?.picture == "")
        // Requests that do not notify, and other events, post nothing.
        precondition(MacRequestNotifications.spec(for: ["type": "request.new", "notify": false, "request": ["id": "req:1"]]) == nil)
        precondition(MacRequestNotifications.spec(for: ["type": "item.added", "notify": true]) == nil)

        precondition(MacRequestNotifications.letter("bob example") == "B")
        precondition(MacRequestNotifications.letter("+1 613 555 0123") == "123")

        // The letter avatar renders as a round PNG with transparent corners.
        guard let letterPNG = MacRequestNotifications.avatarPNG(picturePath: nil, letterName: "Bob", size: 64),
              let letterImage = NSBitmapImageRep(data: letterPNG) else { fatalError("no letter avatar") }
        precondition(letterImage.pixelsWide == 64 && letterImage.colorAt(x: 1, y: 1)!.alphaComponent < 0.01)
        precondition(letterImage.colorAt(x: 32, y: 6)!.alphaComponent > 0.99)

        // A picture is cropped into the circle.
        let source = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 40, pixelsHigh: 20, bitsPerSample: 8,
                                      samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
                                      bytesPerRow: 0, bitsPerPixel: 0)!
        for x in 0..<40 { for y in 0..<20 { source.setColor(NSColor(deviceRed: 1, green: 0, blue: 0, alpha: 1), atX: x, y: y) } }
        let path = FileManager.default.temporaryDirectory.appendingPathComponent("mux-request-test-\(getpid()).png")
        try! source.representation(using: .png, properties: [:])!.write(to: path)
        defer { try? FileManager.default.removeItem(at: path) }
        guard let picturePNG = MacRequestNotifications.avatarPNG(picturePath: path.path, letterName: "Alice", size: 64),
              let pictureImage = NSBitmapImageRep(data: picturePNG) else { fatalError("no picture avatar") }
        let centre = pictureImage.colorAt(x: 32, y: 32)!
        precondition(centre.redComponent > 0.9 && centre.greenComponent < 0.3)
        precondition(pictureImage.colorAt(x: 1, y: 1)!.alphaComponent < 0.01)

        let content = MacRequestNotifications.content(for: discord!, picturePath: path.path)
        precondition(content.title == "Alice · Discord" && content.body == "Friend request")
        print("MacRequestNotificationsTests passed")
    }
}
