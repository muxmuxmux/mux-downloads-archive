#import <WebKit/WebKit.h>

NS_ASSUME_NONNULL_BEGIN

@interface MacEmailWebView : WKWebView <WKNavigationDelegate, WKUIDelegate>

- (instancetype)initWithLinkHandler:(void (^)(NSString *))linkHandler;
- (void)showDocument:(NSString *)document allowRemoteImages:(BOOL)allowRemoteImages;

@end

NS_ASSUME_NONNULL_END
