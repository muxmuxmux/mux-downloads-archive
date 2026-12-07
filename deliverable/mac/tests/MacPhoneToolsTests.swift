import Foundation
import IOKit.ps

private final class FakeDevice: MacPhoneDevice {
    var sources: [[String: Any]] = []
    var path: MacNetworkPath? = MacNetworkPath(satisfied: true, expensive: false, wifi: true, wired: false, cellular: false)
    var clock: URL? = URL(fileURLWithPath: "/System/Applications/Clock.app")
    var voice = true
    var copied: [String] = []
    var spoken: [String] = []
    var stops = 0
    func powerSources() -> [[String: Any]] { sources }
    func networkPath() -> MacNetworkPath? { path }
    func osMajor() -> Int { 16 }
    func appVersion() -> String? { "1.0.0" }
    func notificationsAuthorized() -> Bool? { true }
    func copyConcealed(_ text: String) -> Bool { copied.append(text); return true }
    func clockApp() -> URL? { clock }
    func open(_ app: URL) -> Bool { true }
    func hasLocalVoice(_ locale: String?) -> Bool { voice }
    func speak(_ text: String, locale: String?) -> String? { spoken.append(text); return "spoken" }
    func stopSpeaking() { stops += 1 }
}

@main
enum MacPhoneToolsTests {
    static func main() {
        let device = FakeDevice()
        let tools = MacPhoneTools(device: device)
        precondition(Set(tools.tools) == Set(MacPhoneTools.hostTools))
        for t in tools.tools { precondition(t.hasPrefix("phone.")) }

        // A desktop without a battery reports none.
        var r = tools.run("phone.battery.get", args: [:])
        var res = r["result"] as! [String: Any]
        precondition(r["outcome"] as? String == "ok" && res["present"] as? Bool == false && res["percent"] == nil)
        device.sources = [[kIOPSTypeKey: kIOPSInternalBatteryType, kIOPSCurrentCapacityKey: 50,
                           kIOPSMaxCapacityKey: 80, kIOPSIsChargingKey: true, kIOPSNameKey: "InternalBattery-0"]]
        res = tools.run("phone.battery.get", args: [:])["result"] as! [String: Any]
        precondition(res["percent"] as? Int == 62 && res["charging"] as? Bool == true && res["Name"] == nil)

        res = tools.run("phone.network.get", args: [:])["result"] as! [String: Any]
        precondition(res["transport"] as? String == "wifi" && res["connected"] as? Bool == true && res.count == 4)
        device.path = MacNetworkPath(satisfied: false, expensive: false, wifi: false, wired: false, cellular: false)
        res = tools.run("phone.network.get", args: [:])["result"] as! [String: Any]
        precondition(res["transport"] as? String == "none")
        device.path = nil
        precondition(tools.run("phone.network.get", args: [:])["outcome"] as? String == "timeout")

        res = tools.run("phone.device.get", args: [:])["result"] as! [String: Any]
        precondition(res["platform"] as? String == "macos" && res["form_factor"] as? String == "desktop" && res["os_major"] as? Int == 16)

        r = tools.run("phone.clipboard.copy_text", args: ["text": "Hello Alice"])
        precondition(r["outcome"] as? String == "ok" && device.copied == ["Hello Alice"])
        precondition(tools.run("phone.clipboard.copy_text", args: ["text": String(repeating: "a", count: 1025)])["outcome"] as? String == "unavailable")

        precondition(tools.run("phone.tts.speak", args: ["text": "Hi Bob"])["outcome"] as? String == "ok")
        tools.stop()
        precondition(device.stops == 1)

        // Unsupported on the Mac.
        for t in ["phone.flashlight.set", "phone.sensors.sample", "phone.location.current", "phone.camera.capture_photo", "phone.contacts.pick"] {
            precondition(!tools.tools.contains(t) && tools.run(t, args: [:])["outcome"] as? String == "unavailable")
        }
        device.clock = nil
        device.voice = false
        precondition(!tools.tools.contains("phone.alarm.open_clock") && !tools.tools.contains("phone.tts.speak"))
        precondition(tools.run("phone.alarm.open_clock", args: [:])["outcome"] as? String == "unavailable")
        print("MacPhoneToolsTests passed")
    }
}
