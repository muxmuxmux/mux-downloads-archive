package io.most.app;

import java.nio.charset.StandardCharsets;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * Host-side stand-in for the app's Kotlin MostNative object. It exercises the real JNI shim
 * (app/android/src/main/cpp/most_jni.c) and libmost on macOS: init, calls, events from Go threads,
 * UTF-8 round trips and shutdown.
 */
public final class MostNative {
    static final CountDownLatch ready = new CountDownLatch(1);
    static final AtomicInteger events = new AtomicInteger();

    public static native byte[] nativeInit(byte[] config);
    public static native byte[] nativeCall(byte[] request);
    public static native void nativeShutdown();

    public static byte[] instagramArchiveCookies(byte[] url, byte[] profile) { return null; }

    public static void onEvent(byte[] json) {
        events.incrementAndGet();
        if (new String(json, StandardCharsets.UTF_8).contains("\"core.ready\"")) ready.countDown();
    }

    static String call(String req) {
        return new String(nativeCall(req.getBytes(StandardCharsets.UTF_8)), StandardCharsets.UTF_8);
    }

    static void check(boolean ok, String what) {
        if (!ok) {
            System.out.println("FAIL: " + what);
            System.exit(1);
        }
        System.out.println("ok: " + what);
    }

    public static void main(String[] args) throws Exception {
        System.loadLibrary("most");
        System.loadLibrary("most_jni");
        String cfg = "{\"data_dir\":\"" + args[0] + "\",\"log_level\":\"warn\"}";
        String init = new String(nativeInit(cfg.getBytes(StandardCharsets.UTF_8)), StandardCharsets.UTF_8);
        check(init.contains("\"ok\":true"), "most_init " + init);
        check(ready.await(60, TimeUnit.SECONDS), "core.ready event delivered through the callback");
        String nets = call("{\"method\":\"networks.list\"}");
        check(nets.contains("\"whatsapp\"") && nets.contains("\"running\":true"), "networks.list");
        String hub = call("{\"method\":\"hub.list\"}");
        check(hub.startsWith("{\"ok\":true"), "hub.list " + hub);
        String search = call("{\"method\":\"search\",\"params\":{\"query\":\"čaj 🍵\"}}");
        check(search.startsWith("{\"ok\":true"), "UTF-8 request " + search);
        String bad = call("{\"method\":\"nope\"}");
        check(bad.contains("\"ok\":false"), "error response " + bad);
        System.out.println("events received: " + events.get());
        nativeShutdown();
        check(call("{\"method\":\"hub.list\"}").contains("not running"), "calls after shutdown fail cleanly");
    }
}
