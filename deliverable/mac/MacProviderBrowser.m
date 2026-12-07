#import <AppKit/AppKit.h>
#import <jni.h>

extern CALayer *MuxAWTWindowLayer(JNIEnv *env, jobject window, jstring library);
extern NSWindow *MuxWindowForLayer(CALayer *windowLayer);

static void onMain(dispatch_block_t block) {
    if (NSThread.isMainThread) block();
    else dispatch_sync(dispatch_get_main_queue(), block);
}

extern void *MuxProviderBrowserOpen(void *owner, const uint8_t *json, NSInteger length);
extern void *MuxProviderBrowserResult(void *handle);
extern void MuxProviderBrowserClose(void *handle);

JNIEXPORT jlong JNICALL Java_io_most_shared_MacProviderBrowser_open(
    JNIEnv *env, jobject receiver, jobject owner, jstring library, jbyteArray request) {
    CALayer *layer = MuxAWTWindowLayer(env, owner, library);
    if (!layer) return 0;
    jsize length = (*env)->GetArrayLength(env, request);
    if (length <= 0 || length > 64000) return 0;
    NSMutableData *data = [NSMutableData dataWithLength:length];
    (*env)->GetByteArrayRegion(env, request, 0, length, data.mutableBytes);
    if ((*env)->ExceptionCheck(env)) return 0;
    __block void *handle = NULL;
    onMain(^{
        NSWindow *parent = MuxWindowForLayer(layer);
        if (parent) handle = MuxProviderBrowserOpen((__bridge void *)parent, data.bytes, data.length);
    });
    return (jlong)handle;
}

JNIEXPORT jbyteArray JNICALL Java_io_most_shared_MacProviderBrowser_result(
    JNIEnv *env, jobject receiver, jlong handle) {
    __block NSData *result;
    onMain(^{ result = (__bridge_transfer NSData *)MuxProviderBrowserResult((void *)handle); });
    if (!result) return NULL;
    jbyteArray bytes = (*env)->NewByteArray(env, (jsize)result.length);
    if (bytes && result.length) {
        (*env)->SetByteArrayRegion(env, bytes, 0, (jsize)result.length, result.bytes);
    }
    return bytes;
}

JNIEXPORT void JNICALL Java_io_most_shared_MacProviderBrowser_close(
    JNIEnv *env, jobject receiver, jlong handle) {
    onMain(^{ MuxProviderBrowserClose((void *)handle); });
}
