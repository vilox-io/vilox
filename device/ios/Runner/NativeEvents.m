#import "NativeEvents.h"

// Narrow declarations checked against the pinned Appium WebDriverAgent private headers
// (3d6a4e03cdd673e540289c610f7e189f8ffea434). See third_party/ios-events.md.
@interface NSObject (ViloxXCTestEvents)
- (id)initForTouchAtPoint:(CGPoint)point offset:(double)offset;
- (id)initForTextInput;
- (void)moveToPoint:(CGPoint)point atOffset:(double)offset;
- (void)liftUpAtOffset:(double)offset;
- (void)typeText:(NSString *)text atOffset:(double)offset typingSpeed:(unsigned long long)speed shouldRedact:(BOOL)redact;
- (id)initWithName:(NSString *)name interfaceOrientation:(NSInteger)orientation;
- (void)addPointerEventPath:(id)path;
- (id)eventSynthesizer;
- (void)synthesizeEvent:(id)record completion:(void (^)(BOOL, NSError *))completion;
- (NSInteger)interfaceOrientation;
@end

static NSError *ViloxEventError(NSString *reason) {
    // Native exception messages can contain typed secrets or element values.
    return [NSError errorWithDomain:@"dev.vilox.mobile.native" code:1
                           userInfo:@{NSLocalizedDescriptionKey: reason}];
}
static BOOL ViloxRequires(id object, NSArray<NSString *> *selectors) {
    if (!object) return NO;
    for (NSString *name in selectors) if (![object respondsToSelector:NSSelectorFromString(name)]) return NO;
    return YES;
}

@implementation ViloxNativeEvents
+ (NSDictionary *)geometryForApplication:(XCUIApplication *)app error:(NSError **)error {
    @try {
        if (!ViloxRequires(app, @[@"interfaceOrientation"])) {
            if (error) *error = ViloxEventError(@"XCTest orientation primitive unavailable");
            return nil;
        }
        NSInteger orientation = [(id)app interfaceOrientation];
        CGRect frame = app.frame;
        if (orientation < UIInterfaceOrientationPortrait || orientation > UIInterfaceOrientationLandscapeRight ||
            !isfinite(frame.size.width) || !isfinite(frame.size.height) ||
            frame.size.width <= 0 || frame.size.height <= 0) {
            if (error) *error = ViloxEventError(@"foreground application geometry unavailable");
            return nil;
        }
        return @{@"orientation": @(orientation), @"width": @(frame.size.width), @"height": @(frame.size.height),
                 @"foreground": @(app.state == XCUIApplicationStateRunningForeground)};
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest geometry exception");
        return nil;
    }
}
+ (NSDictionary *)captureForApplication:(XCUIApplication *)app error:(NSError **)error {
    @try {
        XCUIScreenshot *shot = XCUIScreen.mainScreen.screenshot;
        BOOL foreground = app.state == XCUIApplicationStateRunningForeground;
        NSDictionary *geometry = foreground ? [self geometryForApplication:app error:error] :
            @{@"orientation": @0, @"width": @(shot.image.size.width), @"height": @(shot.image.size.height), @"foreground": @NO};
        if (!geometry) return nil;
        CGImageRef pixels = shot.image.CGImage;
        if (!pixels || CGImageGetWidth(pixels) == 0 || CGImageGetHeight(pixels) == 0) {
            if (error) *error = ViloxEventError(@"XCTest screenshot unavailable");
            return nil;
        }
        NSArray<XCUIElement *> *elements = foreground ? [app descendantsMatchingType:XCUIElementTypeAny].allElementsBoundByIndex : @[];
        if (elements.count > 10000) {
            if (error) *error = ViloxEventError(@"XCTest tree exceeds capture budget");
            return nil;
        }
        NSMutableArray *nodes = [NSMutableArray arrayWithCapacity:elements.count];
        for (XCUIElement *element in elements) {
            CGRect rect = element.frame;
            if (!isfinite(rect.origin.x) || !isfinite(rect.origin.y) ||
                !isfinite(rect.size.width) || !isfinite(rect.size.height)) {
                if (error) *error = ViloxEventError(@"XCTest element geometry unavailable");
                return nil;
            }
            BOOL sensitive = element.elementType == XCUIElementTypeSecureTextField;
            id value = element.value;
            [nodes addObject:@{@"id": element.identifier ?: @"", @"class": [@(element.elementType) stringValue],
                               @"text": sensitive ? @"" : ([value isKindOfClass:NSString.class] ? value : element.label ?: @""),
                               @"sensitive": @(sensitive), @"enabled": @(element.enabled), @"clickable": @(element.hittable),
                               @"bounds": @[@(rect.origin.x), @(rect.origin.y), @(CGRectGetMaxX(rect)), @(CGRectGetMaxY(rect))]}];
        }
        return @{@"geometry": geometry, @"nodes": nodes, @"png": shot.PNGRepresentation,
                 @"width": @(CGImageGetWidth(pixels)), @"height": @(CGImageGetHeight(pixels))};
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest capture exception");
        return nil;
    }
}
+ (id)recordForOperation:(NSString *)operation point:(CGPoint)point end:(CGPoint)end
               duration:(double)duration text:(NSString *)text orientation:(NSInteger)orientation
                  error:(NSError **)error {
    @try {
        Class pathClass = NSClassFromString(@"XCPointerEventPath");
        Class recordClass = NSClassFromString(@"XCSynthesizedEventRecord");
        id allocated = [pathClass alloc];
        id record = [recordClass alloc];
        if (!ViloxRequires(record, @[@"initWithName:interfaceOrientation:", @"addPointerEventPath:"])) {
            if (error) *error = ViloxEventError(@"XCTest event record primitive unavailable");
            return nil;
        }
        id path;
        if ([operation isEqualToString:@"text"]) {
            if (!ViloxRequires(allocated, @[@"initForTextInput", @"typeText:atOffset:typingSpeed:shouldRedact:"])) {
                if (error) *error = ViloxEventError(@"XCTest text primitive unavailable");
                return nil;
            }
            path = [allocated initForTextInput];
            [path typeText:text atOffset:0 typingSpeed:60 shouldRedact:YES];
        } else {
            if (!ViloxRequires(allocated, @[@"initForTouchAtPoint:offset:", @"moveToPoint:atOffset:", @"liftUpAtOffset:"])) {
                if (error) *error = ViloxEventError(@"XCTest touch primitive unavailable");
                return nil;
            }
            path = [allocated initForTouchAtPoint:point offset:0];
            if ([operation isEqualToString:@"swipe"]) [path moveToPoint:end atOffset:duration];
            [path liftUpAtOffset:duration + 0.025];
        }
        if (!path) {
            if (error) *error = ViloxEventError(@"XCTest event path creation failed");
            return nil;
        }
        record = [record initWithName:@"Vilox managed input" interfaceOrientation:orientation];
        [record addPointerEventPath:path];
        id synthesizer = [(id)XCUIDevice.sharedDevice eventSynthesizer];
        if (!ViloxRequires(synthesizer, @[@"synthesizeEvent:completion:"])) {
            if (error) *error = ViloxEventError(@"XCTest event completion primitive unavailable");
            return nil;
        }
        return record;
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest event preparation exception before dispatch");
        return nil;
    }
}
+ (BOOL)submitRecord:(id)record completion:(void (^)(BOOL, NSString *))completion error:(NSError **)error {
    @try {
        id synthesizer = [(id)XCUIDevice.sharedDevice eventSynthesizer];
        if (!ViloxRequires(synthesizer, @[@"synthesizeEvent:completion:"])) {
            if (error) *error = ViloxEventError(@"XCTest event synthesizer changed before dispatch");
            return NO;
        }
        [synthesizer synthesizeEvent:record completion:^(BOOL success, NSError *nativeError) {
            completion(success && nativeError == nil,
                       success && nativeError == nil ? @"xctest_event_completion_success_with_closed_paths" :
                       @"xctest_event_completion_error_contact_state_unproven");
        }];
        return YES;
    } @catch (NSException *exception) {
        // The daemon may already have accepted the event. The caller retains its in-flight entry.
        if (error) *error = ViloxEventError(@"XCTest dispatch exception; effect unknown");
        return NO;
    }
}
+ (BOOL)lifecycle:(NSString *)operation application:(XCUIApplication *)app error:(NSError **)error {
    @try {
        if ([operation isEqualToString:@"launch"]) {
            [app launch];
            if (app.state == XCUIApplicationStateRunningForeground) return YES;
        } else if ([operation isEqualToString:@"terminate"]) {
            [app terminate];
            if (app.state == XCUIApplicationStateNotRunning) return YES;
        }
        if (error) *error = ViloxEventError(@"XCTest lifecycle final state unconfirmed");
        return NO;
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest lifecycle exception; effect unknown");
        return NO;
    }
}
@end
