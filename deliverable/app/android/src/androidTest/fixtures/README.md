# WebView handoff contrasts

`webview_handoff_contrasts.py` serves only fictional one-file Instagram pages on
loopback port 22443. It has no upstream client and rejects mutation methods. The
four modes are direct attachment, synchronous `window.open`, native
`target="_blank"` anchor navigation, and deliberately disallowed `about:blank`.

`WebViewHandoffContrastInstrumentation` exercises the unchanged installed app
using native Android pointer events. It does not inject a download callback or a
Core import. Prompt metadata includes activation booleans and a duration bucket;
handler metadata includes trusted/active booleans and the popup return class.
The server rejects metadata containing other fields. It retains no prompt text,
URL, headers, credential material, or provider content.

This is an opt-in disposable-emulator test, not a live provider test. Its local
TLS inputs are the existing synthetic fixture certificate/key directory
`/private/tmp/mux-provider-unified-tls`; no certificate or key is checked in.
Use only the guarded no-egress `MuxProviderGesture684` disposable AVD with the
fixture host mappings and ephemeral normal-roots-plus-fixture-CA mount. Never
apply these mappings or trust changes to a physical device or host browser.

Build the test APK with `:android:assembleDebugAndroidTest` and
`-PmuxTestInstrumentationRunner=io.most.app.WebViewHandoffContrastInstrumentation`.
Install the test APK alongside the independently hash-verified production APK.
The synthetic seed requires fictional Instagram IGID 75310002 and EIMU 96320002,
and no connector session cookies. Reset both fixture counters and the fictional
app database between cases; do not copy any real account database.

The instrumentation requires `fixture=synthetic-handoff-contrast`,
`egress=verified-denied`, and one of `mode=direct|window-open|anchor-blank|about-blank`.
The host guard must independently verify IPv4 and IPv6 non-loopback rejection
before invoking it. The blocked case observes the existing bounded timeout;
other cases report whether bounded native reads committed a one-file receipt.
The direct case is the required positive control. No export is requested.

A passing synthetic contrast does not identify a real provider's transport or
establish runtime parity with a physical handset.

`webview_handoff_recovery.py` is a separate loopback port 23443 fixture. Its
`rejected-recover` mode rejects the first trusted file navigation and serves the
same file on the next trusted tap, keeping the same visible dialog and collection.
The four baseline modes and original fixture remain unchanged.

The instrumentation also accepts opt-in `action=queued-rejection`,
`queued-probe-timeout`, or `http-rejection` with baseline `mode=direct`. These are
explicit synthetic callback-boundary injections, not real DownloadListener events.
They verify HTTP-fallback-before-native ordering, a finite lost page probe, and a
fallback that must not override destination rejection. Native ZIP reads and
receipts remain real. The seven-file runner's `early-native` action separately
models a verified page before collection initialization and a duplicate callback
during an active read; it must produce only a partial one-of-seven receipt.

`queued-changed-archive` and `queued-challenge` combine a queued callback with
actual fictional renderer changes. A changed file manifest invalidates the old
pickup; a visible password challenge pauses it. Both must prevent native reads,
even when URL/session metadata still matches. The unavailable-probe contrast
separately permits a validated current callback after a bounded probe timeout.
