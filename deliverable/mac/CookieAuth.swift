import AppKit
import Foundation
import JavaScriptCore
import WebKit

private struct Source: Decodable {
    let type: String
    let name: String
    let domain: String
}

private struct Field: Decodable {
    let id: String
    let required: Bool
    let pattern: String
    let sources: [Source]

    func accepts(_ value: String) -> Bool {
        !value.isEmpty && (pattern.isEmpty || value.range(of: pattern, options: .regularExpression) != nil)
    }
}

private struct Request: Decodable {
    let network: String
    let url: URL
    let fields: [Field]
    var waitForUrlPattern: String?

    var domains: [String] {
        switch network {
        case "messenger": return ["messenger.com", "facebook.com"]
        case "instagram": return ["instagram.com"]
        case "x": return ["x.com", "twitter.com"]
        case "reddit": return ["reddit.com"]
        case "slack": return ["slack.com"]
        case "linkedin": return ["linkedin.com"]
        default: return []
        }
    }

    func includes(_ host: String) -> Bool {
        let name = host.lowercased()
        return domains.contains { name == $0 || name.hasSuffix("." + $0) }
    }

    func permits(_ url: URL) -> Bool {
        url.scheme == "https" && url.user == nil && url.password == nil && (url.port ?? 443) == 443 &&
            (url.host.map(includes) ?? false)
    }

    var valid: Bool {
        let pattern = waitForUrlPattern ?? ""
        return (pattern.isEmpty || (try? NSRegularExpression(pattern: pattern)) != nil) && permits(url) && !fields.isEmpty && fields.count <= 32 && Set(fields.map(\.id)).count == fields.count &&
            fields.allSatisfy { field in
                !field.id.isEmpty && !field.sources.isEmpty && field.sources.allSatisfy {
                    if $0.type == "request_header" {
                        return network == "linkedin" && linkedInHeaderFields[$0.name.lowercased()] == field.id
                    }
                    if network == "linkedin" { return false }
                    if $0.type == "special" {
                        return network == "slack" && field.id == "auth_token" && $0.name == "fi.mau.slack.auth_token"
                    }
                    return $0.type == "cookie" && !$0.name.isEmpty &&
                        ($0.domain.isEmpty || includes($0.domain.trimmingCharacters(in: CharacterSet(charactersIn: "."))))
                }
            }
    }

    func values(from cookies: [HTTPCookie], at page: URL, slackToken: String? = nil, linkedIn: LinkedInRequest? = nil) -> [String: String]? {
        guard permits(page), let host = page.host?.lowercased() else { return nil }
        if let pattern = waitForUrlPattern, !pattern.isEmpty,
           page.absoluteString.range(of: pattern, options: .regularExpression) == nil { return nil }
        let ordered = cookies.sorted { $0.path.count > $1.path.count }
        var values: [String: String] = [:]
        for field in fields {
            for source in field.sources {
                if source.type == "request_header" {
                    guard let value = linkedIn?.value(source.name, cookies: cookies, page: page),
                          field.accepts(value) else { continue }
                    values[field.id] = value
                    break
                }
                if source.type == "special" {
                    if network == "slack", let slackToken, field.accepts(slackToken) {
                        values[field.id] = slackToken
                        break
                    }
                    continue
                }
                let expected = source.domain.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "."))
                let cookie = ordered.first { cookie in
                    let domain = cookie.domain.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "."))
                    let cookieHost = expected.isEmpty ? host : expected
                    let matches = cookieHost == domain || cookieHost.hasSuffix("." + domain)
                    return cookie.name == source.name && includes(domain) && matches &&
                        field.accepts(cookie.value) && (cookie.expiresDate.map { $0 > Date() } ?? true)
                }
                if let cookie {
                    values[field.id] = cookie.value
                    break
                }
            }
            if field.required && values[field.id] == nil { return nil }
        }
        return values.isEmpty ? nil : values
    }
}

private let linkedInHeaderFields = [
    "cookie": "fi.mau.linkedin.login.cookie_header",
    "x-li-track": "fi.mau.linkedin.login.x_li_track",
    "x-li-page-instance": "fi.mau.linkedin.login.x_li_page_instance",
    "user-agent": "fi.mau.linkedin.login.header.user-agent",
]

private struct LinkedInRequest {
    let page: URL
    let endpoint: URL
    let headers: [String: String]

    private static func isFirstParty(_ url: URL) -> Bool {
        url.scheme == "https" && url.host?.lowercased() == "www.linkedin.com" &&
            url.user == nil && url.password == nil && (url.port ?? 443) == 443
    }

    init?(page: URL, data: [String: String]) {
        guard Self.isFirstParty(page), page.path == "/feed" || page.path.hasPrefix("/feed/"),
              let url = data["url"].flatMap(URL.init(string:)), Self.isFirstParty(url),
              url.path.hasPrefix("/voyager/api/"),
              let track = data["x-li-track"], track.utf8.count <= 4096,
              let trackData = track.data(using: .utf8),
              let trackJSON = (try? JSONSerialization.jsonObject(with: trackData)) as? [String: Any],
              trackJSON["mpName"] as? String == "voyager-web",
              let instance = data["x-li-page-instance"], instance.hasPrefix("urn:li:page:"), instance.utf8.count <= 512,
              let agent = data["user-agent"], !agent.isEmpty, agent.utf8.count <= 512 else { return nil }
        let headers = ["x-li-track": track, "x-li-page-instance": instance, "user-agent": agent]
        guard headers.values.allSatisfy({ $0.rangeOfCharacter(from: .newlines) == nil }) else { return nil }
        self.page = page
        endpoint = url
        self.headers = headers
    }

    func value(_ name: String, cookies: [HTTPCookie], page current: URL) -> String? {
        guard current == page else { return nil }
        let key = name.lowercased()
        guard key == "cookie" else { return headers[key] }
        let matching = cookies.filter { cookie in
            let domain = cookie.domain.lowercased()
            let path = cookie.path
            let matchesPath = endpoint.path == path ||
                endpoint.path.hasPrefix(path.hasSuffix("/") ? path : path + "/")
            return [".linkedin.com", "www.linkedin.com", ".www.linkedin.com"].contains(domain) &&
                matchesPath && (cookie.expiresDate.map { $0 > Date() } ?? true) &&
                !cookie.value.isEmpty && cookie.value.rangeOfCharacter(from: .newlines) == nil &&
                !cookie.value.contains(";")
        }.sorted { $0.path.count > $1.path.count }
        guard matching.contains(where: { $0.name == "li_at" }),
              matching.contains(where: { $0.name == "JSESSIONID" }) else { return nil }
        return HTTPCookie.requestHeaderFields(with: matching)["Cookie"]
    }
}

// Record only the two connector headers from a request LinkedIn's signed-in page makes itself.
private let linkedInHeadersScript = #"""
(() => {
    if (location.origin !== "https://www.linkedin.com" || !/^\/feed(?:\/|$)/.test(location.pathname)) return;
    function observe(input, headers) {
        try {
            const url = new URL(input, location.href);
            if (url.origin !== location.origin || url.username || url.password ||
                    !url.pathname.startsWith("/voyager/api/")) return;
            const track = headers.get("x-li-track"), instance = headers.get("x-li-page-instance");
            if (track && instance && track.length <= 4096 && instance.length <= 512 &&
                    JSON.parse(track).mpName === "voyager-web") {
                window.webkit.messageHandlers.muxLinkedInRequest.postMessage({
                    url: url.href, "x-li-track": track, "x-li-page-instance": instance,
                    "user-agent": navigator.userAgent
                });
            }
        } catch (_) {}
    }
    const fetch = window.fetch;
    window.fetch = function(input, init) {
        const result = fetch.apply(this, arguments);
        try {
            observe(input instanceof Request ? input.url : input,
                new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined)));
        } catch (_) {}
        return result;
    };
    const xhr = XMLHttpRequest.prototype, open = xhr.open, set = xhr.setRequestHeader, send = xhr.send;
    const requests = new WeakMap();
    xhr.open = function(method, url) {
        const result = open.apply(this, arguments);
        requests.set(this, {url, headers: new Headers()});
        return result;
    };
    xhr.setRequestHeader = function(name, value) {
        const result = set.apply(this, arguments);
        if (/^x-li-(track|page-instance)$/i.test(name)) {
            try { requests.get(this)?.headers.append(name, value); } catch (_) {}
        }
        return result;
    };
    xhr.send = function() {
        const result = send.apply(this, arguments);
        const request = requests.get(this);
        if (request) observe(request.url, request.headers);
        return result;
    };
})();
"""#

private let slackUnsupportedScript = #"""
(() => {
    const unsupported = /\b(?:unsupported browser|browser (?:is not|isn[’']t|not|is no longer) supported|not supported (?:in|on) this browser)\b/i;
    if (unsupported.test(document.title)) return true;
    const heading = document.querySelector("h1, [role=heading][aria-level='1']");
    if (unsupported.test(heading?.innerText || "")) return true;
    return !/^\/client(?:\/|$)/.test(location.pathname) && unsupported.test(document.body?.innerText || "");
})()
"""#

// Only the user-selected workspace is considered when several Slack teams share this window.
private let slackTokenScript = #"""
(() => {
    try {
        const config = JSON.parse(localStorage.getItem("localConfig_v2") || "{}");
        const teams = Object.entries(config.teams || {}).filter(([, team]) =>
            typeof team?.token === "string" && team.token.startsWith("xoxc-"));
        const active = location.pathname.match(/^\/client\/([A-Z0-9]+)(?:\/|$)/)?.[1];
        const eligible = active ? teams.filter(([key, team]) =>
            active === key || active === team.id || active === team.team_id) : teams;
        return eligible.length === 1 ? eligible[0][1].token : null;
    } catch {
        return null;
    }
})()
"""#

private final class SignInWindow: NSObject, WKNavigationDelegate, NSWindowDelegate, WKScriptMessageHandler, WKHTTPCookieStoreObserver {
    let request: Request
    private var linkedInRequest: LinkedInRequest?
    private var eventMonitor: Any?
    private var parentClose: NSObjectProtocol?
    private var urlObservation: NSKeyValueObservation?
    private var slackTimer: Timer?
    private var generation = 0
    private var navigation: WKNavigation?
    private var checking = false
    private var needsCheck = false
    private var pendingCommit = false
    private var navigationError: String?
    private(set) var result: Data?
    private var cookies: WKHTTPCookieStore { web.configuration.websiteDataStore.httpCookieStore }
    let window: NSWindow
    let web: WKWebView
    let notice = NSTextField(wrappingLabelWithString: "Finish signing in with the provider.")
    lazy var back = NSButton(title: "Back", target: self, action: #selector(goBack))
    lazy var proceed = NSButton(title: "Continue", target: self, action: #selector(continueSignIn))

    init(_ request: Request) {
        self.request = request
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        web = WKWebView(frame: .zero, configuration: configuration)
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 850, height: 700),
                          styleMask: [.titled, .closable, .resizable],
                          backing: .buffered, defer: false)
        super.init()
        window.title = "mux account sign-in"
        window.delegate = self
        window.isReleasedWhenClosed = false
        window.initialFirstResponder = web
        back.isEnabled = false
        proceed.isEnabled = false
        web.navigationDelegate = self
        if request.network == "linkedin" {
            let content = web.configuration.userContentController
            content.add(self, name: "muxLinkedInRequest")
            content.addUserScript(WKUserScript(source: linkedInHeadersScript, injectionTime: .atDocumentStart,
                                              forMainFrameOnly: true))
        }
        let cancel = NSButton(title: "Cancel", target: self, action: #selector(cancelSignIn))
        let controls = NSStackView(views: [back, notice, cancel, proceed])
        controls.spacing = 10
        let panel = NSStackView(views: [web, controls])
        panel.orientation = .vertical
        panel.alignment = .width
        panel.edgeInsets = NSEdgeInsets(top: 8, left: 8, bottom: 8, right: 8)
        panel.spacing = 8
        web.setContentHuggingPriority(.defaultLow, for: .vertical)
        controls.setContentHuggingPriority(.required, for: .vertical)
        window.contentView = panel
        window.minSize = NSSize(width: 550, height: 440)
    }

    func show(attachedTo parent: NSWindow) {
        parentClose = NotificationCenter.default.addObserver(forName: NSWindow.willCloseNotification,
                                                             object: parent, queue: nil) { [weak self] _ in
            self?.cancelSignIn()
        }
        eventMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            guard let self, event.window === self.window,
                  event.modifierFlags.intersection([.command, .control, .option, .shift]) == .command else {
                return event
            }
            if event.charactersIgnoringModifiers?.lowercased() == "w" {
                self.cancelSignIn()
                return nil
            }
            guard let action = Self.editAction(for: event.charactersIgnoringModifiers),
                  NSApp.sendAction(action, to: nil, from: self.window) else { return event }
            return nil
        }
        cookies.add(self)
        urlObservation = web.observe(\.url, options: [.new]) { [weak self] _, _ in
            self?.invalidateReadiness()
        }
        if request.network == "slack" {
            // Workspace selection and its app state can change without a navigation or a cookie event.
            slackTimer = Timer.scheduledTimer(withTimeInterval: 0.75, repeats: true) { [weak self] _ in
                self?.checkReadiness()
            }
        }
        parent.beginSheet(window) { [weak self] _ in self?.cancelSignIn() }
        window.makeFirstResponder(web)
    }

    static func editAction(for key: String?) -> Selector? {
        switch key?.lowercased() {
        case "a": return #selector(NSResponder.selectAll(_:))
        case "c": return #selector(NSText.copy(_:))
        case "v": return #selector(NSText.paste(_:))
        case "x": return #selector(NSText.cut(_:))
        default: return nil
        }
    }

    @objc func goBack() {
        guard web.canGoBack else { return }
        if let action = web.goBack() {
            navigation = action
            invalidateReadiness()
        }
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard navigationAction.targetFrame?.isMainFrame != false else {
            decisionHandler(.allow)
            return
        }
        guard let url = navigationAction.request.url, request.permits(url) else {
            navigationError = request.network == "slack"
                ? "Slack opened an unsupported sign-in page. Return to mux to choose another available method."
                : "This page is outside the provider’s sign-in domains."
            invalidateReadiness()
            decisionHandler(.cancel)
            return
        }
        if navigationAction.targetFrame == nil {
            decisionHandler(.cancel)
            web.load(navigationAction.request)
        } else {
            decisionHandler(.allow)
        }
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        linkedInRequest = nil
        navigationError = nil
        self.navigation = navigation
        invalidateReadiness()
    }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard request.network == "linkedin", message.name == "muxLinkedInRequest",
              message.frameInfo.isMainFrame, let page = message.frameInfo.request.url,
              let observed = LinkedInRequest(page: page, data: message.body as? [String: String] ?? [:]) else { return }
        guard web.url == page, linkedInRequest?.page != page else { return }
        linkedInRequest = observed
        invalidateReadiness()
    }

    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        if let host = webView.url?.host, request.includes(host) {
            window.title = "mux sign-in · " + host
        }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard self.navigation === navigation else { return }
        self.navigation = nil
        invalidateReadiness()
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        navigationFailed(navigation, error: error)
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        navigationFailed(navigation, error: error)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        navigation = nil
        navigationError = "The sign-in page stopped responding. Return to mux to try again."
        invalidateReadiness()
    }

    private func navigationFailed(_ failed: WKNavigation?, error: Error) {
        guard navigation === failed else { return }
        navigation = nil
        if (error as NSError).code != NSURLErrorCancelled {
            navigationError = "The sign-in page could not load. Go Back or return to mux to try again."
        }
        invalidateReadiness()
    }

    func cookiesDidChange(in cookieStore: WKHTTPCookieStore) {
        invalidateReadiness()
    }

    private var waitingMessage: String {
        if request.network == "slack" { return "Sign in and open the Slack workspace you want to link." }
        if request.network == "linkedin" { return "Finish LinkedIn’s checks and wait for the feed to load." }
        return "Finish signing in with the provider."
    }

    private func invalidateReadiness() {
        generation += 1
        pendingCommit = false
        proceed.isEnabled = false
        back.isEnabled = web.canGoBack
        notice.stringValue = navigationError ?? waitingMessage
        checkReadiness()
    }

    @objc func continueSignIn() {
        guard proceed.isEnabled else { return }
        proceed.isEnabled = false
        notice.stringValue = "Checking sign-in…"
        checkReadiness(commit: true)
    }

    private func checkReadiness(commit: Bool = false) {
        guard result == nil, navigation == nil, navigationError == nil,
              let page = web.url, request.permits(page) else { return }
        if checking {
            if commit { pendingCommit = true }
            else { needsCheck = true }
            return
        }
        if commit { generation += 1 }
        let revision = generation
        checking = true
        evaluate(at: page, revision: revision) { [weak self] encoded, unsupported in
            guard let self, self.result == nil else { return }
            self.checking = false
            if self.pendingCommit {
                self.pendingCommit = false
                self.checkReadiness(commit: true)
                return
            }
            if self.isCurrent(page, revision: revision) {
                if commit, let encoded {
                    self.finish(encoded)
                    return
                }
                self.proceed.isEnabled = encoded != nil
                self.notice.stringValue = unsupported
                    ? "Slack reports that this browser is unsupported. Return to mux to choose another available method."
                    : encoded != nil ? "Sign-in ready. Click Continue to link this account." : self.waitingMessage
            }
            if self.needsCheck {
                self.needsCheck = false
                self.checkReadiness()
            }
        }
    }

    private func isCurrent(_ page: URL, revision: Int) -> Bool {
        result == nil && generation == revision && navigation == nil && navigationError == nil && web.url == page
    }

    private func evaluate(at page: URL, revision: Int, completion: @escaping (Data?, Bool) -> Void) {
        func validate(_ token: String?) {
            guard isCurrent(page, revision: revision) else { completion(nil, false); return }
            cookies.getAllCookies { [weak self] cookies in
                guard let self, self.isCurrent(page, revision: revision),
                      let values = self.request.values(from: cookies, at: page, slackToken: token,
                                                       linkedIn: self.linkedInRequest),
                      let encoded = try? JSONEncoder().encode(values), encoded.count < 12_000 else {
                    completion(nil, false)
                    return
                }
                completion(encoded, false)
            }
        }
        if request.network == "slack" {
            // Keep the browser's identity and provider page intact. Read only the unsupported flag
            // and the existing workspace completion signal.
            let script = "(() => { const unsupported = (" + slackUnsupportedScript +
                "); return {unsupported, token: unsupported ? null : (" + slackTokenScript + ")}; })()"
            web.evaluateJavaScript(script) { value, error in
                guard error == nil, let state = value as? [String: Any],
                      let unsupported = state["unsupported"] as? Bool else {
                    completion(nil, false)
                    return
                }
                if unsupported { completion(nil, true) }
                else { validate(state["token"] as? String) }
            }
        } else {
            validate(nil)
        }
    }

    private func finish(_ data: Data) {
        guard result == nil else { return }
        result = data
        generation += 1
        cookies.remove(self)
        web.stopLoading()
        urlObservation?.invalidate()
        slackTimer?.invalidate()
        if request.network == "linkedin" {
            web.configuration.userContentController.removeScriptMessageHandler(forName: "muxLinkedInRequest")
        }
        if let eventMonitor { NSEvent.removeMonitor(eventMonitor) }
        if let parentClose { NotificationCenter.default.removeObserver(parentClose) }
        window.sheetParent?.endSheet(window)
        window.orderOut(nil)
    }

    @objc func cancelSignIn() { finish(Data()) }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        cancelSignIn()
        return false
    }
}

#if MUX_AUTH_SELF_TEST
private func linkedInSelfTest() -> Bool {
    let page = URL(string: "https://www.linkedin.com/feed/")!
    let endpoint = "https://www.linkedin.com/voyager/api/graphql"
    let data = ["url": endpoint, "x-li-track": #"{"mpName":"voyager-web","clientVersion":"fixture"}"#,
                "x-li-page-instance": "urn:li:page:fixture", "user-agent": "fixture"]
    let request = Request(network: "linkedin", url: URL(string: "https://linkedin.com/login")!,
                          fields: linkedInHeaderFields.map { name, id in
        Field(id: id, required: true, pattern: "", sources: [Source(type: "request_header", name: name, domain: "")])
    })
    guard request.valid, let observed = LinkedInRequest(page: page, data: data) else { return false }

    func cookie(_ name: String, domain: String = ".linkedin.com", path: String = "/") -> HTTPCookie {
        HTTPCookie(properties: [.domain: domain, .path: path, .name: name, .value: "fixture"])!
    }
    let cookies = [cookie("li_at"), cookie("JSESSIONID"), cookie("foreign", domain: "example.org"),
                   cookie("wrongPath", path: "/voyager/api/g")]
    guard let values = request.values(from: cookies, at: page, linkedIn: observed),
          let header = values[linkedInHeaderFields["cookie"]!], header.contains("li_at=fixture"),
          header.contains("JSESSIONID=fixture"), !header.contains("foreign"), !header.contains("wrongPath"),
          values[linkedInHeaderFields["x-li-track"]!] == data["x-li-track"],
          values[linkedInHeaderFields["x-li-page-instance"]!] == data["x-li-page-instance"],
          values[linkedInHeaderFields["user-agent"]!] == data["user-agent"] else { return false }
    let login = URL(string: "https://www.linkedin.com/checkpoint/challenge")!
    let foreign = data.merging(["url": "https://www.linkedin.com.example.org/voyager/api/graphql"]) { _, new in new }
    let bootstrap = data.merging(["x-li-track": #"{"mpName":"login"}"#]) { _, new in new }
    return LinkedInRequest(page: login, data: data) == nil &&
        LinkedInRequest(page: page, data: foreign) == nil &&
        LinkedInRequest(page: page, data: bootstrap) == nil &&
        request.values(from: cookies, at: login, linkedIn: observed) == nil &&
        request.values(from: [cookie("li_at", domain: "example.org"), cookie("JSESSIONID")],
                       at: page, linkedIn: observed) == nil
}

private func selfTest() -> Bool {
    var request = Request(network: "instagram", url: URL(string: "https://www.instagram.com/")!, fields: [
        Field(id: "session", required: true, pattern: "", sources: [
            Source(type: "cookie", name: "sessionid", domain: "instagram.com")
        ])
    ])
    func cookie(_ domain: String) -> HTTPCookie {
        HTTPCookie(properties: [.domain: domain, .path: "/", .name: "sessionid", .value: "fixture"])!
    }
    let foreign = URL(string: "https://instagram.com.example.org/")!
    let sibling = URL(string: "https://instagram.com:1234/")!
    guard let js = JSContext() else { return false }
    js.evaluateScript(#"""
        const localStorage = { getItem: () => '{"teams":{"T1":{"token":"xoxc-fixture1"},"T2":{"token":"xoxc-fixture2"}}}' };
        const location = { pathname: "/client/T2/channel" };
        """#)
    guard js.evaluateScript(slackTokenScript).toString() == "xoxc-fixture2" else { return false }
    js.evaluateScript(#"location.pathname = "/signin";"#)
    guard js.evaluateScript(slackTokenScript).isNull else { return false }
    js.evaluateScript(#"""
        const document = { title: "Slack", querySelector: () => null,
                           body: { innerText: "Your browser isn't supported." } };
        """#)
    guard js.evaluateScript(slackUnsupportedScript).toBool() else { return false }
    js.evaluateScript(#"location.pathname = "/client/T2/channel";"#)
    guard !js.evaluateScript(slackUnsupportedScript).toBool() else { return false }
    let signedIn = URL(string: "https://www.instagram.com/inbox/")!
    request.waitForUrlPattern = #"^https://www\.instagram\.com/inbox/"#
    let cookies = [cookie(".instagram.com")]
    return linkedInSelfTest() && request.valid &&
        request.values(from: cookies, at: signedIn) == ["session": "fixture"] &&
        request.values(from: cookies, at: request.url) == nil &&
        request.values(from: [cookie("example.org")], at: signedIn) == nil &&
        request.values(from: cookies, at: foreign) == nil && !request.permits(sibling)
}

private func sheetSelfTest() -> Bool {
    _ = NSApplication.shared
    let parent = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 700, height: 480),
                          styleMask: [.titled, .closable], backing: .buffered, defer: false)
    parent.isReleasedWhenClosed = false
    parent.orderFront(nil)
    defer { parent.orderOut(nil) }
    let fixture = Request(network: "instagram", url: URL(string: "https://www.instagram.com/")!, fields: [])
    let controller = SignInWindow(fixture)
    controller.show(attachedTo: parent)
    guard parent.attachedSheet === controller.window, controller.window.sheetParent === parent,
          !controller.proceed.isEnabled, !controller.back.isEnabled,
          SignInWindow.editAction(for: "v") == #selector(NSText.paste(_:)) else { return false }
    controller.continueSignIn()
    guard controller.result == nil else { return false }
    parent.close()
    guard controller.result?.isEmpty == true, parent.attachedSheet == nil else { return false }
    return true
}

@main
private struct CookieAuthSelfTest {
    static func main() {
        switch Array(CommandLine.arguments.dropFirst()) {
        case ["--self-test"]: exit(selfTest() ? 0 : 2)
        case ["--sheet-self-test"]: exit(sheetSelfTest() ? 0 : 2)
        default: exit(2)
        }
    }
}
#else
@_cdecl("MuxProviderBrowserOpen")
func muxProviderBrowserOpen(_ owner: UnsafeMutableRawPointer, _ json: UnsafePointer<UInt8>, _ length: Int) -> UnsafeMutableRawPointer? {
    let parent = Unmanaged<NSWindow>.fromOpaque(owner).takeUnretainedValue()
    guard parent.isVisible, parent.attachedSheet == nil, length <= 64_000,
          let request = try? JSONDecoder().decode(Request.self, from: Data(bytes: json, count: length)),
          request.valid else { return nil }
    let controller = SignInWindow(request)
    controller.show(attachedTo: parent)
    controller.web.load(URLRequest(url: request.url))
    return Unmanaged.passRetained(controller).toOpaque()
}

@_cdecl("MuxProviderBrowserResult")
func muxProviderBrowserResult(_ handle: UnsafeMutableRawPointer) -> UnsafeMutableRawPointer? {
    let controller = Unmanaged<SignInWindow>.fromOpaque(handle).takeUnretainedValue()
    guard let result = controller.result else { return nil }
    return Unmanaged.passRetained(result as NSData).toOpaque()
}

@_cdecl("MuxProviderBrowserClose")
func muxProviderBrowserClose(_ handle: UnsafeMutableRawPointer) {
    Unmanaged<SignInWindow>.fromOpaque(handle).takeRetainedValue().cancelSignIn()
}
#endif
