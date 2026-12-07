#import "MacEmailWebView.h"

@interface MacEmailWebView ()
@property(nonatomic, copy) void (^linkHandler)(NSString *);
@property(nonatomic) NSUInteger documentGeneration;
@property(nonatomic) BOOL loadingLocalDocument;
@property(nonatomic, strong, nullable) WKNavigation *documentNavigation;
@end

@implementation MacEmailWebView

- (instancetype)initWithLinkHandler:(void (^)(NSString *))linkHandler {
    WKWebViewConfiguration *configuration = [WKWebViewConfiguration new];
    configuration.websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore;
    configuration.defaultWebpagePreferences.allowsContentJavaScript = NO;
    configuration.preferences.javaScriptCanOpenWindowsAutomatically = NO;
    self = [super initWithFrame:NSZeroRect configuration:configuration];
    if (self) {
        self.linkHandler = linkHandler;
        self.navigationDelegate = self;
        self.UIDelegate = self;
        self.allowsLinkPreview = NO;
        self.appearance = [NSAppearance appearanceNamed:NSAppearanceNameAqua];
    }
    return self;
}

- (void)showDocument:(NSString *)document allowRemoteImages:(BOOL)allowRemoteImages {
    NSUInteger generation = ++self.documentGeneration;
    self.hidden = YES;
    self.loadingLocalDocument = NO;
    self.documentNavigation = nil;
    [self stopLoading];
    NSString *rules = allowRemoteImages
        ? @"[{\"trigger\":{\"url-filter\":\"^https?://\"},\"action\":{\"type\":\"block\"}},"
           "{\"trigger\":{\"url-filter\":\"^https?://\",\"resource-type\":[\"image\"]},"
           "\"action\":{\"type\":\"ignore-previous-rules\"}}]"
        : @"[{\"trigger\":{\"url-filter\":\"^https?://\"},\"action\":{\"type\":\"block\"}}]";
    NSString *identifier = allowRemoteImages ? @"mux-email-images-v1" : @"mux-email-offline-v1";
    __weak MacEmailWebView *weakSelf = self;
    [WKContentRuleListStore.defaultStore compileContentRuleListForIdentifier:identifier
        encodedContentRuleList:rules completionHandler:^(WKContentRuleList *list, NSError *error) {
        MacEmailWebView *view = weakSelf;
        if (!view || view.documentGeneration != generation || !list || error) return;
        WKUserContentController *controller = view.configuration.userContentController;
        [controller removeAllContentRuleLists];
        [controller addContentRuleList:list];
        view.loadingLocalDocument = YES;
        view.documentNavigation = [view loadHTMLString:document baseURL:nil];
    }];
}

- (void)webView:(WKWebView *)webView
    decidePolicyForNavigationAction:(WKNavigationAction *)action
                    decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
    NSURL *url = action.request.URL;
    if (self.loadingLocalDocument && action.targetFrame.isMainFrame &&
        action.navigationType == WKNavigationTypeOther &&
        [url.absoluteString isEqualToString:@"about:blank"]) {
        self.loadingLocalDocument = NO;
        decisionHandler(WKNavigationActionPolicyAllow);
        return;
    }
    decisionHandler(WKNavigationActionPolicyCancel);
    if (self.hidden || action.navigationType != WKNavigationTypeLinkActivated ||
        !action.sourceFrame.isMainFrame || !url) return;
    NSString *scheme = url.scheme.lowercaseString;
    if ([scheme isEqualToString:@"https"] || [scheme isEqualToString:@"http"] ||
        [scheme isEqualToString:@"mailto"] || [scheme isEqualToString:@"tel"]) {
        self.linkHandler(url.absoluteString);
    }
}

- (void)webView:(WKWebView *)webView didFinishNavigation:(WKNavigation *)navigation {
    if (self.documentNavigation == navigation) self.hidden = NO;
}

@end

#import <jni.h>
#import <jawt.h>
#import <jawt_md.h>
#import <dlfcn.h>

@interface MacEmailPreview : NSObject
@property(nonatomic, strong) MacEmailWebView *view;
@property(nonatomic, weak, nullable) NSView *host;
@property(nonatomic, strong, nullable) NSData *image;
@property(nonatomic, copy, nullable) NSString *link;
@property(nonatomic, copy, nullable) NSString *activatedLink;
@property(nonatomic, copy, nullable) NSString *contextLink;
@property(nonatomic, strong, nullable) id eventMonitor;
@property(nonatomic) BOOL inlinePreview;
@property(nonatomic) NSInteger contentHeight;
@property(nonatomic) NSInteger contentWidth;
@property(nonatomic) NSInteger scrollOffset;
@property(nonatomic) NSUInteger revision;
@property(nonatomic) BOOL capturing;
@end
@implementation MacEmailPreview
@end

static jstring javaString(JNIEnv *env, NSString *value) {
    if (!value) return NULL;
    NSMutableData *characters = [NSMutableData dataWithLength:value.length * sizeof(jchar)];
    if (value.length) [value getCharacters:characters.mutableBytes range:NSMakeRange(0, value.length)];
    return (*env)->NewString(env, characters.bytes, (jsize)value.length);
}

static void onMain(dispatch_block_t block) {
    if (NSThread.isMainThread) block();
    else dispatch_sync(dispatch_get_main_queue(), block);
}

static MacEmailPreview *previewFor(jlong handle) {
    return (__bridge MacEmailPreview *)(void *)handle;
}

JNIEXPORT jlong JNICALL Java_io_most_shared_MacEmailNative_create(
    JNIEnv *env, jobject receiver, jstring html, jboolean allowRemote, jboolean inlinePreview) {
    const jchar *chars = (*env)->GetStringChars(env, html, NULL);
    if (!chars) return 0;
    NSString *document = [NSString stringWithCharacters:chars length:(NSUInteger)(*env)->GetStringLength(env, html)];
    (*env)->ReleaseStringChars(env, html, chars);
    __block jlong handle;
    onMain(^{
        MacEmailPreview *preview = [MacEmailPreview new];
        preview.inlinePreview = inlinePreview;
        __weak MacEmailPreview *weakPreview = preview;
        preview.view = [[MacEmailWebView alloc] initWithLinkHandler:^(NSString *url) {
            weakPreview.activatedLink = url;
        }];
        preview.eventMonitor = [NSEvent addLocalMonitorForEventsMatchingMask:
            NSEventMaskRightMouseDown | NSEventMaskLeftMouseDown | NSEventMaskScrollWheel handler:^NSEvent *(NSEvent *event) {
            MacEmailPreview *current = weakPreview;
            MacEmailWebView *view = current.view;
            NSView *host = view.superview;
            if (!host || event.window != host.window) return event;
            NSPoint point = [view convertPoint:event.locationInWindow fromView:nil];
            if (!NSMouseInRect(point, view.bounds, view.isFlipped)) return event;
            if (event.type == NSEventTypeScrollWheel && current.inlinePreview) {
                view.hidden = YES;
                NSPoint hit = [host.superview convertPoint:event.locationInWindow fromView:nil];
                NSView *target = [host hitTest:hit];
                view.hidden = NO;
                [target scrollWheel:event];
                return nil;
            }
            if (event.type == NSEventTypeRightMouseDown ||
                (event.type == NSEventTypeLeftMouseDown && (event.modifierFlags & NSEventModifierFlagControl))) {
                if (!view.isFlipped) point.y = NSHeight(view.bounds) - point.y;
                NSString *script = [NSString stringWithFormat:
                    @"document.elementFromPoint(%d, %d)?.closest('a[href]')?.href ?? ''", (int)point.x, (int)point.y];
                [view evaluateJavaScript:script inFrame:nil inContentWorld:WKContentWorld.defaultClientWorld
                    completionHandler:^(id result, NSError *error) {
                    current.contextLink = [result isKindOfClass:NSString.class] ? result : @"";
                }];
                return nil;
            }
            return event;
        }];
        [preview.view showDocument:document allowRemoteImages:allowRemote];
        handle = (jlong)(__bridge_retained void *)preview;
    });
    return handle;
}

JNIEXPORT void JNICALL Java_io_most_shared_MacEmailNative_close(
    JNIEnv *env, jobject receiver, jlong handle) {
    onMain(^{
        MacEmailPreview *preview = (__bridge_transfer MacEmailPreview *)(void *)handle;
        if (preview.eventMonitor) [NSEvent removeMonitor:preview.eventMonitor];
        [preview.view removeFromSuperview];
        [preview.view stopLoading];
        preview.revision++;
    });
}

CALayer *MuxAWTWindowLayer(JNIEnv *env, jobject window, jstring library) {
    const char *path = (*env)->GetStringUTFChars(env, library, NULL);
    if (!path) return nil;
    void *jawtLibrary = dlopen(path, RTLD_LAZY | RTLD_LOCAL);
    (*env)->ReleaseStringUTFChars(env, library, path);
    if (!jawtLibrary) return nil;

    jboolean (*getAWT)(JNIEnv *, JAWT *) = dlsym(jawtLibrary, "JAWT_GetAWT");
    JAWT awt = {.version = JAWT_VERSION_1_7};
    CALayer *windowLayer = nil;
    if (getAWT && getAWT(env, &awt)) {
        JAWT_DrawingSurface *surface = awt.GetDrawingSurface(env, window);
        if (surface) {
            if ((surface->Lock(surface) & JAWT_LOCK_ERROR) == 0) {
                JAWT_DrawingSurfaceInfo *info = surface->GetDrawingSurfaceInfo(surface);
                if (info) {
                    id<JAWT_SurfaceLayers> layers = (__bridge id)info->platformInfo;
                    windowLayer = layers.windowLayer;
                    surface->FreeDrawingSurfaceInfo(info);
                }
                surface->Unlock(surface);
            }
            awt.FreeDrawingSurface(surface);
        }
    }
    dlclose(jawtLibrary);
    return windowLayer;
}

NSWindow *MuxWindowForLayer(CALayer *windowLayer) {
    for (CALayer *layer = windowLayer; layer; layer = layer.superlayer) {
        id delegate = layer.delegate;
        if ([delegate isKindOfClass:NSView.class]) {
            NSWindow *window = [(NSView *)delegate window];
            if (window) return window;
        }
    }
    return nil;
}

JNIEXPORT jboolean JNICALL Java_io_most_shared_MacEmailNative_attach(
    JNIEnv *env, jobject receiver, jlong handle, jobject canvas, jstring library) {
    CALayer *layer = MuxAWTWindowLayer(env, canvas, library);
    __block BOOL attached = NO;
    onMain(^{
        MacEmailPreview *preview = previewFor(handle);
        NSView *host = MuxWindowForLayer(layer).contentView;
        if (host) {
            preview.host = host;
            attached = YES;
        }
    });
    return attached;
}

JNIEXPORT jboolean JNICALL Java_io_most_shared_MacEmailNative_place(
    JNIEnv *env, jobject receiver, jlong handle, jint x, jint y, jint width, jint height, jboolean visible) {
    __block BOOL placed = NO;
    onMain(^{
        MacEmailPreview *preview = previewFor(handle);
        NSView *host = preview.host;
        if (!visible || !host || preview.view.hidden || preview.capturing) {
            [preview.view removeFromSuperview];
            return;
        }
        CGFloat bottom = host.isFlipped ? y : NSHeight(host.bounds) - y - height;
        preview.view.frame = NSMakeRect(x, bottom, width, height);
        if (preview.view.superview != host) [host addSubview:preview.view positioned:NSWindowAbove relativeTo:nil];
        placed = YES;
    });
    return placed;
}

JNIEXPORT jstring JNICALL Java_io_most_shared_MacEmailNative_takeActivatedLink(
    JNIEnv *env, jobject receiver, jlong handle, jboolean context) {
    __block NSString *link;
    onMain(^{
        MacEmailPreview *preview = previewFor(handle);
        if (context) {
            link = preview.contextLink;
            preview.contextLink = nil;
        } else {
            link = preview.activatedLink;
            preview.activatedLink = nil;
        }
    });
    return javaString(env, link);
}

JNIEXPORT jboolean JNICALL Java_io_most_shared_MacEmailNative_capture(
    JNIEnv *env, jobject receiver, jlong handle, jint width, jint height, jint scroll, jint pixels) {
    __block BOOL requested = NO;
    onMain(^{
        MacEmailPreview *preview = previewFor(handle);
        if (preview.capturing || preview.view.hidden) return;
        requested = YES;
        preview.capturing = YES;
        NSUInteger revision = ++preview.revision;
        preview.view.frame = NSMakeRect(0, 0, width, height);
        NSString *measure = [NSString stringWithFormat:
            @"if (%d >= 0) window.scrollTo(0, %d);"
             "const scale = parseFloat(getComputedStyle(document.documentElement).zoom) || 1;"
             "[Math.ceil(document.body.scrollWidth * scale), "
             "Math.ceil(document.body.getBoundingClientRect().height), window.scrollY]", scroll, scroll];
        [preview.view evaluateJavaScript:measure inFrame:nil inContentWorld:WKContentWorld.defaultClientWorld
            completionHandler:^(id result, NSError *error) {
            if (revision != preview.revision) return;
            if (error || ![result isKindOfClass:NSArray.class] || [result count] != 3) {
                preview.capturing = NO;
                return;
            }
            WKSnapshotConfiguration *configuration = [WKSnapshotConfiguration new];
            configuration.snapshotWidth = @(pixels);
            [preview.view takeSnapshotWithConfiguration:configuration completionHandler:^(NSImage *image, NSError *failure) {
                if (revision != preview.revision) return;
                preview.capturing = NO;
                if (failure || !image) return;
                NSBitmapImageRep *representation = [NSBitmapImageRep imageRepWithData:image.TIFFRepresentation];
                preview.image = [representation representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
                preview.contentWidth = [result[0] integerValue];
                preview.contentHeight = [result[1] integerValue];
                preview.scrollOffset = [result[2] integerValue];
            }];
        }];
    });
    return requested;
}

JNIEXPORT jbyteArray JNICALL Java_io_most_shared_MacEmailNative_takeImage(
    JNIEnv *env, jobject receiver, jlong handle, jintArray dimensions) {
    __block NSData *image;
    __block jint width = 0, height = 0, scroll = 0;
    onMain(^{
        MacEmailPreview *preview = previewFor(handle);
        image = preview.image;
        preview.image = nil;
        width = (jint)preview.contentWidth;
        height = (jint)preview.contentHeight;
        scroll = (jint)preview.scrollOffset;
    });
    if (!image) return NULL;
    const jint size[] = {width, height, scroll};
    (*env)->SetIntArrayRegion(env, dimensions, 0, 3, size);
    jsize length = (jsize)image.length;
    jbyteArray bytes = (*env)->NewByteArray(env, length);
    if (bytes) (*env)->SetByteArrayRegion(env, bytes, 0, length, image.bytes);
    return bytes;
}

JNIEXPORT void JNICALL Java_io_most_shared_MacEmailNative_lookupLink(
    JNIEnv *env, jobject receiver, jlong handle, jint x, jint y) {
    onMain(^{
        MacEmailPreview *preview = previewFor(handle);
        NSString *script = [NSString stringWithFormat:
            @"document.elementFromPoint(%d, %d)?.closest('a[href]')?.href ?? ''", x, y];
        [preview.view evaluateJavaScript:script inFrame:nil inContentWorld:WKContentWorld.defaultClientWorld
            completionHandler:^(id result, NSError *error) {
            preview.link = [result isKindOfClass:NSString.class] ? result : @"";
        }];
    });
}

JNIEXPORT jstring JNICALL Java_io_most_shared_MacEmailNative_takeLink(
    JNIEnv *env, jobject receiver, jlong handle) {
    __block NSString *link;
    onMain(^{
        MacEmailPreview *preview = previewFor(handle);
        link = preview.link;
        preview.link = nil;
    });
    return javaString(env, link);
}
