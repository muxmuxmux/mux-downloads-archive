#import "HostNotifications.h"

UNUserNotificationCenter *muxNotificationCenter(id<UNUserNotificationCenterDelegate> delegate) {
    @try {
        UNUserNotificationCenter *center = UNUserNotificationCenter.currentNotificationCenter;
        center.delegate = delegate;
        return center;
    } @catch (NSException *exception) {
        // Swift cannot recover from Objective-C framework exceptions.
        return nil;
    }
}
