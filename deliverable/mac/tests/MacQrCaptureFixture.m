// Synthetic video frames only. No capture session or camera permission is opened.
#import "../MacQrCapture.m"

static CVPixelBufferRef Frame(NSString *value) {
    const size_t size = 320;
    CVPixelBufferRef buffer = NULL;
    if (CVPixelBufferCreate(kCFAllocatorDefault, size, size, kCVPixelFormatType_32BGRA, NULL, &buffer) != kCVReturnSuccess) return NULL;
    CIImage *white = [[CIImage imageWithColor:CIColor.whiteColor] imageByCroppingToRect:CGRectMake(0, 0, size, size)];
    CIImage *frame = white;
    if (value) {
        CIFilter *filter = [CIFilter filterWithName:@"CIQRCodeGenerator"];
        [filter setValue:[value dataUsingEncoding:NSUTF8StringEncoding] forKey:@"inputMessage"];
        CIImage *qr = filter.outputImage;
        if (!qr || qr.extent.size.width <= 0) { CVPixelBufferRelease(buffer); return NULL; }
        CGFloat scale = floor(240 / qr.extent.size.width);
        qr = [qr imageByApplyingTransform:CGAffineTransformMakeScale(scale, scale)];
        CGFloat margin = floor((size - qr.extent.size.width) / 2);
        qr = [qr imageByApplyingTransform:CGAffineTransformMakeTranslation(margin, margin)];
        frame = [qr imageByCompositingOverImage:white];
    }
    [[CIContext contextWithOptions:@{kCIContextUseSoftwareRenderer: @YES}] render:frame toCVPixelBuffer:buffer];
    return buffer;
}

int main(void) {
    @autoreleasepool {
        for (id value in @[[NSNull null], @"https://example.com/synthetic", @"fixture:qr-2"]) {
            NSString *wanted = value == [NSNull null] ? nil : value;
            CVPixelBufferRef frame = Frame(wanted);
            if (!frame) return 1;
            NSString *decoded = DecodeQr(frame);
            CVPixelBufferRelease(frame);
            if ((wanted == nil && decoded != nil) || (wanted != nil && ![wanted isEqual:decoded])) return 2;
        }
    }
    puts("Synthetic blank and consecutive QR frames passed");
    return 0;
}
