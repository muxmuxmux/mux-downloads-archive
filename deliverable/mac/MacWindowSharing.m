// Hide mux from screen sharing on the Mac (safety.md "Screen sharing"): every NSWindow of the app gets
// sharing type none while the setting is on, and read-only (the AppKit default) while it is off.
// Built into libmux-email-webkit.dylib, beside MacEmailWebView.m.
#import <AppKit/AppKit.h>
#import <jni.h>

static BOOL hidden = NO;
static BOOL observing = NO;

static void applyToWindow(NSWindow *window) {
    NSWindowSharingType type = hidden ? NSWindowSharingNone : NSWindowSharingReadOnly;
    if (window.sharingType != type) window.sharingType = type;
}

static void applyToAllWindows(void) {
    for (NSWindow *window in NSApp.windows) applyToWindow(window);
}

// New windows (dialogs and popups too) are marked when they first become visible or key.
static void observeNewWindows(void) {
    if (observing) return;
    observing = YES;
    NSNotificationCenter *center = NSNotificationCenter.defaultCenter;
    void (^mark)(NSNotification *) = ^(NSNotification *note) {
        if ([note.object isKindOfClass:NSWindow.class]) applyToWindow(note.object);
    };
    [center addObserverForName:NSWindowDidChangeOcclusionStateNotification object:nil queue:nil usingBlock:mark];
    [center addObserverForName:NSWindowDidBecomeKeyNotification object:nil queue:nil usingBlock:mark];
    [center addObserverForName:NSWindowDidBecomeMainNotification object:nil queue:nil usingBlock:mark];
}

JNIEXPORT void JNICALL Java_io_most_desktop_MacWindowSharing_setHidden(JNIEnv *env, jclass cls, jboolean value) {
    BOOL want = value == JNI_TRUE;
    // AppKit only on its main thread; async, so the AWT thread never waits on it.
    dispatch_async(dispatch_get_main_queue(), ^{
        hidden = want;
        observeNewWindows();
        applyToAllWindows();
    });
}
