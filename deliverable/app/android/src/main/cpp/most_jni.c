// JNI glue between io.most.app.MostNative and the C functions libmost exports (core-api.md).
// Strings cross as UTF-8 byte arrays: JNI's NewStringUTF expects modified UTF-8 and would mangle emoji.
#include <jni.h>
#include <stdlib.h>
#include <string.h>

#include "libmost.h"

static JavaVM *g_vm;
static jclass g_native_class;
static jmethodID g_on_event;
static jmethodID g_archive_cookies;

JNIEXPORT jint JNI_OnLoad(JavaVM *vm, void *reserved) {
    (void) reserved;
    JNIEnv *env;
    g_vm = vm;
    if ((*vm)->GetEnv(vm, (void **) &env, JNI_VERSION_1_6) != JNI_OK) return JNI_ERR;
    jclass cls = (*env)->FindClass(env, "io/most/app/MostNative");
    if (cls == NULL) return JNI_ERR;
    g_native_class = (jclass) (*env)->NewGlobalRef(env, cls);
    g_on_event = (*env)->GetStaticMethodID(env, g_native_class, "onEvent", "([B)V");
    if (g_on_event == NULL) return JNI_ERR;
    g_archive_cookies = (*env)->GetStaticMethodID(env, g_native_class, "instagramArchiveCookies", "([B[B)[B");
    if (g_archive_cookies == NULL) return JNI_ERR;
    return JNI_VERSION_1_6;
}

static char *copy_bytes(JNIEnv *env, jbyteArray arr) {
    jsize len = arr ? (*env)->GetArrayLength(env, arr) : 0;
    char *buf = malloc((size_t) len + 1);
    if (buf == NULL) return NULL;
    if (len > 0) (*env)->GetByteArrayRegion(env, arr, 0, len, (jbyte *) buf);
    buf[len] = 0;
    return buf;
}

static jbyteArray to_bytes(JNIEnv *env, const char *s) {
    jsize len = s ? (jsize) strlen(s) : 0;
    jbyteArray arr = (*env)->NewByteArray(env, len);
    if (arr != NULL && len > 0) (*env)->SetByteArrayRegion(env, arr, 0, len, (const jbyte *) s);
    return arr;
}

// Called by the core from its own threads.
static void on_event(const char *json) {
    JNIEnv *env;
    int attached = 0;
    if ((*g_vm)->GetEnv(g_vm, (void **) &env, JNI_VERSION_1_6) != JNI_OK) {
#ifdef __ANDROID__
        if ((*g_vm)->AttachCurrentThread(g_vm, &env, NULL) != JNI_OK) return;
#else
        if ((*g_vm)->AttachCurrentThread(g_vm, (void **) &env, NULL) != JNI_OK) return; // desktop JNI (abi smoke test)
#endif
        attached = 1;
    }
    jbyteArray arr = to_bytes(env, json);
    if (arr != NULL) {
        (*env)->CallStaticVoidMethod(env, g_native_class, g_on_event, arr);
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        (*env)->DeleteLocalRef(env, arr);
    }
    if (attached) (*g_vm)->DetachCurrentThread(g_vm);
}

// The returned memory belongs to Core. Null means the verified browser session is unavailable.
static char *archive_cookies(const char *url, const char *profile) {
    JNIEnv *env;
    int attached = 0;
    if ((*g_vm)->GetEnv(g_vm, (void **) &env, JNI_VERSION_1_6) != JNI_OK) {
#ifdef __ANDROID__
        if ((*g_vm)->AttachCurrentThread(g_vm, &env, NULL) != JNI_OK) return NULL;
#else
        if ((*g_vm)->AttachCurrentThread(g_vm, (void **) &env, NULL) != JNI_OK) return NULL;
#endif
        attached = 1;
    }
    char *result = NULL;
    if ((*env)->PushLocalFrame(env, 3) == JNI_OK) {
        jbyteArray location = to_bytes(env, url);
        jbyteArray identity = (*env)->ExceptionCheck(env) ? NULL : to_bytes(env, profile);
        if (location != NULL && identity != NULL && !(*env)->ExceptionCheck(env)) {
            jbyteArray cookies = (*env)->CallStaticObjectMethod(env, g_native_class, g_archive_cookies, location, identity);
            if (cookies != NULL && !(*env)->ExceptionCheck(env)) result = copy_bytes(env, cookies);
        }
        (*env)->PopLocalFrame(env, NULL);
    }
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        free(result);
        result = NULL;
    }
    if (attached) (*g_vm)->DetachCurrentThread(g_vm);
    return result;
}

JNIEXPORT jbyteArray JNICALL
Java_io_most_app_MostNative_nativeInit(JNIEnv *env, jclass cls, jbyteArray config) {
    (void) cls;
    most_set_event_callback(on_event);
    most_set_archive_cookies_callback(archive_cookies);
    char *cfg = copy_bytes(env, config);
    if (cfg == NULL) return NULL;
    char *res = most_init(cfg);
    free(cfg);
    jbyteArray out = to_bytes(env, res);
    free(res);
    return out;
}

JNIEXPORT jbyteArray JNICALL
Java_io_most_app_MostNative_nativeCall(JNIEnv *env, jclass cls, jbyteArray request) {
    (void) cls;
    char *req = copy_bytes(env, request);
    if (req == NULL) return NULL;
    char *res = most_call(req);
    free(req);
    jbyteArray out = to_bytes(env, res);
    free(res);
    return out;
}

JNIEXPORT jbyteArray JNICALL
Java_io_most_app_MostNative_nativeBackup(JNIEnv *env, jclass cls, jbyteArray request) {
    (void) cls;
    char *req = copy_bytes(env, request);
    if (req == NULL) return NULL;
    char *res = most_backup_call(req);
    memset(req, 0, (size_t) (*env)->GetArrayLength(env, request));
    free(req);
    jbyteArray out = to_bytes(env, res);
    free(res);
    return out;
}

JNIEXPORT void JNICALL
Java_io_most_app_MostNative_nativeShutdown(JNIEnv *env, jclass cls) {
    (void) env;
    (void) cls;
    most_shutdown();
}
