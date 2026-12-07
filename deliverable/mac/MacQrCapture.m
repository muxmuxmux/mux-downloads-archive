#import <AppKit/AppKit.h>
#import <AVFoundation/AVFoundation.h>
#import <CoreImage/CoreImage.h>
#import <Vision/Vision.h>
#import <jni.h>

enum { QrStarting, QrRunning, QrPermission, QrDenied, QrNoCamera, QrFailed, QrRestricted };

static NSString *DecodeQr(CVPixelBufferRef pixels) {
    VNDetectBarcodesRequest *request = [VNDetectBarcodesRequest new];
    request.symbologies = @[VNBarcodeSymbologyQR];
    VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCVPixelBuffer:pixels options:@{}];
    if (![handler performRequests:@[request] error:NULL]) return nil;
    for (VNBarcodeObservation *result in request.results) {
        NSString *value = result.payloadStringValue;
        if (value.length && [value lengthOfBytesUsingEncoding:NSUTF8StringEncoding] <= 8192) return value;
    }
    return nil;
}

@interface MacQrCapture : NSObject <AVCaptureVideoDataOutputSampleBufferDelegate>
@property(nonatomic, strong) dispatch_queue_t queue;
@property(nonatomic, strong) AVCaptureSession *session;
@property(nonatomic, strong) CIContext *images;
@property(nonatomic, strong) NSData *frame;
@property(nonatomic, strong) NSData *code;
@property(nonatomic, copy) NSString *lastCode;
@property(nonatomic) CFTimeInterval lastPreview;
@property(nonatomic) CFTimeInterval lastDecode;
@property(nonatomic) CFTimeInterval lastCodeAt;
@property(nonatomic) BOOL starting;
@property(nonatomic) BOOL closed;
@property(nonatomic) int state;
- (void)refresh;
- (void)close;
@end

@implementation MacQrCapture
- (instancetype)init {
    if ((self = [super init])) {
        static dispatch_queue_t captureQueue;
        static dispatch_once_t once;
        dispatch_once(&once, ^{ captureQueue = dispatch_queue_create("io.most.connect.camera", DISPATCH_QUEUE_SERIAL); });
        _queue = captureQueue;
        _state = QrStarting;
    }
    return self;
}

- (void)refresh {
    @synchronized (self) {
        if (self.closed || self.starting || self.state == QrFailed || self.state == QrNoCamera) return;
        AVAuthorizationStatus status = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeVideo];
        switch (status) {
            case AVAuthorizationStatusNotDetermined: self.state = QrPermission; return;
            case AVAuthorizationStatusDenied: self.state = QrDenied; return;
            case AVAuthorizationStatusRestricted: self.state = QrRestricted; return;
            case AVAuthorizationStatusAuthorized: break;
        }
        self.starting = YES;
        self.state = QrStarting;
    }
    dispatch_async(self.queue, ^{
        @synchronized (self) { if (self.closed) return; }
        AVCaptureDevice *device = [AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeVideo];
        if (!device) { @synchronized (self) { self.state = QrNoCamera; } return; }
        AVCaptureDeviceInput *input = [AVCaptureDeviceInput deviceInputWithDevice:device error:NULL];
        AVCaptureSession *session = [AVCaptureSession new];
        AVCaptureVideoDataOutput *output = [AVCaptureVideoDataOutput new];
        output.alwaysDiscardsLateVideoFrames = YES;
        if (!input || ![session canAddInput:input]) {
            @synchronized (self) { self.state = QrFailed; }
            return;
        }
        if ([session canSetSessionPreset:AVCaptureSessionPreset640x480]) session.sessionPreset = AVCaptureSessionPreset640x480;
        [session addInput:input];
        if (![session canAddOutput:output]) {
            @synchronized (self) { self.state = QrFailed; }
            return;
        }
        [session addOutput:output];
        [output setSampleBufferDelegate:self queue:self.queue];
        self.images = [CIContext context];
        self.session = session;
        [session startRunning];
        @synchronized (self) { self.state = session.isRunning ? QrRunning : QrFailed; }
    });
}

- (void)close {
    @synchronized (self) {
        self.closed = YES;
        self.frame = nil;
        self.code = nil;
    }
    dispatch_async(self.queue, ^{
        [self.session stopRunning];
        self.session = nil;
        self.images = nil;
    });
}

- (void)captureOutput:(AVCaptureOutput *)output didOutputSampleBuffer:(CMSampleBufferRef)sample
       fromConnection:(AVCaptureConnection *)connection {
    @synchronized (self) { if (self.closed) return; }
    CVPixelBufferRef pixels = CMSampleBufferGetImageBuffer(sample);
    if (!pixels) return;
    CFTimeInterval now = NSProcessInfo.processInfo.systemUptime;
    if (now - self.lastDecode >= 0.15) {
        self.lastDecode = now;
        NSString *value = DecodeQr(pixels);
        if (value && (![value isEqual:self.lastCode] || now - self.lastCodeAt >= 1.2)) {
            self.lastCode = value;
            self.lastCodeAt = now;
            @synchronized (self) {
                if (!self.closed) self.code = [value dataUsingEncoding:NSUTF8StringEncoding];
            }
        }
    }
    if (now - self.lastPreview >= 0.12) {
        self.lastPreview = now;
        CIImage *image = [CIImage imageWithCVPixelBuffer:pixels];
        CGFloat scale = 640.0 / MAX(image.extent.size.width, image.extent.size.height);
        if (scale < 1) image = [image imageByApplyingTransform:CGAffineTransformMakeScale(scale, scale)];
        CGColorSpaceRef color = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
        NSData *preview = [self.images JPEGRepresentationOfImage:image colorSpace:color options:@{}];
        CGColorSpaceRelease(color);
        @synchronized (self) { if (!self.closed) self.frame = preview; }
    }
}
@end

static MacQrCapture *Capture(jlong handle) { return (__bridge MacQrCapture *)(void *)(intptr_t)handle; }

static jbyteArray Bytes(JNIEnv *env, NSData *data) {
    if (!data.length) return NULL;
    jbyteArray result = (*env)->NewByteArray(env, (jsize)data.length);
    if (result) (*env)->SetByteArrayRegion(env, result, 0, (jsize)data.length, (const jbyte *)data.bytes);
    return result;
}

JNIEXPORT jlong JNICALL Java_io_most_shared_MacQrNative_open(JNIEnv *env, jobject self, jboolean ask) {
    @autoreleasepool {
        MacQrCapture *capture = [MacQrCapture new];
        AVAuthorizationStatus state = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeVideo];
        if (![AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeVideo]) {
            capture.state = QrNoCamera;
        } else if (ask && state == AVAuthorizationStatusNotDetermined) {
            [AVCaptureDevice requestAccessForMediaType:AVMediaTypeVideo completionHandler:^(BOOL allowed) { [capture refresh]; }];
        } else if (ask && state == AVAuthorizationStatusDenied) {
            dispatch_async(dispatch_get_main_queue(), ^{
                [NSWorkspace.sharedWorkspace openURL:[NSURL URLWithString:
                    @"x-apple.systempreferences:com.apple.preference.security?Privacy_Camera"]];
            });
        }
        [capture refresh];
        return (jlong)(intptr_t)(__bridge_retained void *)capture;
    }
}

JNIEXPORT jint JNICALL Java_io_most_shared_MacQrNative_status(JNIEnv *env, jobject self, jlong handle) {
    @autoreleasepool {
        MacQrCapture *capture = Capture(handle);
        [capture refresh];
        @synchronized (capture) { return capture.state; }
    }
}

JNIEXPORT jbyteArray JNICALL Java_io_most_shared_MacQrNative_take(JNIEnv *env, jobject self, jlong handle, jboolean code) {
    @autoreleasepool {
        MacQrCapture *capture = Capture(handle);
        NSData *value;
        @synchronized (capture) {
            value = code ? capture.code : capture.frame;
            if (code) capture.code = nil; else capture.frame = nil;
        }
        return Bytes(env, value);
    }
}

JNIEXPORT void JNICALL Java_io_most_shared_MacQrNative_close(JNIEnv *env, jobject self, jlong handle) {
    @autoreleasepool {
        MacQrCapture *capture = (__bridge_transfer MacQrCapture *)(void *)(intptr_t)handle;
        [capture close];
    }
}
