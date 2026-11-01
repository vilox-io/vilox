#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <math.h>

static unsigned long long const XCUIKeyModifierCommand = 16;
static NSString * const XCUIKeyboardKeyDownArrow = @"down";
static BOOL touchPrimitiveAvailable = YES;
static BOOL synthesizerAvailable = YES;
static NSUInteger touchInitializations;
static NSUInteger failTouchInitialization;
static NSUInteger throwTouchInitialization;
static NSUInteger submissions;
static NSUInteger synthesisMode;
static void (^pendingCompletion)(BOOL, NSError *);
static void require(BOOL value, NSString *message) {
    if (!value) { fprintf(stderr, "%s\n", message.UTF8String); exit(1); }
}
static NSError *ViloxEventError(NSString *reason) {
    return [NSError errorWithDomain:@"press-test" code:1 userInfo:@{NSLocalizedDescriptionKey: reason}];
}

@interface XCPointerEventPath : NSObject
@property(nonatomic) CGPoint point;
@property(nonatomic) NSMutableArray *events;
@property(nonatomic) BOOL closed;
- (id)initForTouchAtPoint:(CGPoint)point offset:(double)offset;
- (void)moveToPoint:(CGPoint)point atOffset:(double)offset;
- (void)liftUpAtOffset:(double)offset;
- (void)pressDownAtOffset:(double)offset;
@end
@implementation XCPointerEventPath
- (id)initForTouchAtPoint:(CGPoint)point offset:(double)offset {
    touchInitializations++;
    if (touchInitializations == throwTouchInitialization) [NSException raise:@"construction" format:@"contact unavailable"];
    if (touchInitializations == failTouchInitialization) return nil;
    if ((self = [super init])) {
        _point = point;
        _events = [NSMutableArray arrayWithObject:@[@"down", @(offset), @(point.x), @(point.y)]];
    }
    return self;
}
- (void)moveToPoint:(CGPoint)point atOffset:(double)offset {
    require(!_closed, @"a lifted touch cannot move again");
    _point = point;
    [_events addObject:@[@"move", @(offset), @(point.x), @(point.y)]];
}
- (void)liftUpAtOffset:(double)offset {
    require(!_closed, @"each contact closes once");
    _closed = YES;
    [_events addObject:@[@"up", @(offset), @(_point.x), @(_point.y)]];
}
- (void)pressDownAtOffset:(double)offset {
    (void)offset;
    // XCTest paths represent one contact. The old fixture accepted reopening
    // a closed path, masking the same invalid record seen on both devices.
    [NSException raise:@"contact reuse" format:@"a touch down needs a new path"];
}
- (BOOL)respondsToSelector:(SEL)selector {
    return selector == @selector(initForTouchAtPoint:offset:) && !touchPrimitiveAvailable ? NO : [super respondsToSelector:selector];
}
@end
@interface XCSynthesizedEventRecord : NSObject
@property(nonatomic) NSMutableArray *paths;
@property(nonatomic) NSInteger orientation;
- (id)initWithName:(NSString *)name interfaceOrientation:(NSInteger)orientation;
- (void)addPointerEventPath:(id)path;
@end
@implementation XCSynthesizedEventRecord
- (id)initWithName:(NSString *)name interfaceOrientation:(NSInteger)orientation {
    (void)name;
    if ((self = [super init])) { _paths = [NSMutableArray array]; _orientation = orientation; }
    return self;
}
- (void)addPointerEventPath:(id)path { [_paths addObject:path]; }
@end
@interface EventSynthesizer : NSObject
- (void)synthesizeEvent:(id)record completion:(void (^)(BOOL, NSError *))completion;
@end
@implementation EventSynthesizer
- (void)synthesizeEvent:(id)record completion:(void (^)(BOOL, NSError *))completion {
    require([record isKindOfClass:XCSynthesizedEventRecord.class], @"only prepared gesture records dispatch");
    for (XCPointerEventPath *path in ((XCSynthesizedEventRecord *)record).paths) {
        require(path.closed, @"every prepared contact has an explicit up before submission");
    }
    submissions++;
    switch (synthesisMode) {
        case 0: completion(YES, nil); break;
        case 1: completion(NO, nil); break;
        case 2: completion(YES, ViloxEventError(@"native completion error")); break;
        case 3: pendingCompletion = [completion copy]; break;
        default: [NSException raise:@"dispatch interrupted" format:@"acceptance unknown"];
    }
}
- (BOOL)respondsToSelector:(SEL)selector {
    return selector == @selector(synthesizeEvent:completion:) && !synthesizerAvailable ? NO : [super respondsToSelector:selector];
}
@end
@interface XCUIDevice : NSObject
@property(class, readonly) XCUIDevice *sharedDevice;
- (id)eventSynthesizer;
@end
@implementation XCUIDevice
+ (XCUIDevice *)sharedDevice { static XCUIDevice *value; if (!value) value = [self new]; return value; }
- (id)eventSynthesizer { return [EventSynthesizer new]; }
@end
@interface ViloxNativeEvents : NSObject @end
#include "NativeTextRecords.inc"

static void requirePath(XCPointerEventPath *path, NSArray *expected) {
    require(path.closed && path.events.count == expected.count, @"contact has exactly the expected events and closes");
    double previous = -1;
    for (NSUInteger i = 0; i < expected.count; i++) {
        NSArray *actual = path.events[i], *event = expected[i];
        require([actual[0] isEqual:event[0]], @"contact event phase is preserved");
        for (NSUInteger j = 1; j < 4; j++) {
            require(fabs([actual[j] doubleValue] - [event[j] doubleValue]) < 1e-9,
                    @"contact timing and target coordinates are preserved");
        }
        require([actual[1] doubleValue] > previous, @"events in a contact have increasing offsets");
        previous = [actual[1] doubleValue];
    }
}
static XCSynthesizedEventRecord *prepare(NSString *operation, double duration) {
    NSError *error = nil;
    XCSynthesizedEventRecord *record = [ViloxNativeEvents recordForOperation:operation point:CGPointMake(20, 40)
        end:CGPointMake(80, 100) duration:duration text:@"" orientation:3 error:&error];
    require(record != nil && error == nil && record.orientation == 3, @"record preserves captured interface orientation");
    return record;
}

int main(void) { @autoreleasepool {
    XCSynthesizedEventRecord *doubleTap = prepare(@"doubleTap", 0.025);
    require(doubleTap.paths.count == 2 && doubleTap.paths[0] != doubleTap.paths[1],
            @"double tap is two independent contacts in one record");
    requirePath(doubleTap.paths[0], @[@[@"down", @0, @20, @40], @[@"up", @0.05, @20, @40]]);
    requirePath(doubleTap.paths[1], @[@[@"down", @0.15, @20, @40], @[@"up", @0.2, @20, @40]]);
    require([((XCPointerEventPath *)doubleTap.paths[0]).events.lastObject[1] doubleValue] <
            [((XCPointerEventPath *)doubleTap.paths[1]).events.firstObject[1] doubleValue],
            @"double tap contacts do not overlap into a two-finger gesture");
    XCSynthesizedEventRecord *timedDoubleTap = prepare(@"doubleTap", 0.04);
    requirePath(timedDoubleTap.paths[0], @[@[@"down", @0, @20, @40], @[@"up", @0.065, @20, @40]]);
    requirePath(timedDoubleTap.paths[1], @[@[@"down", @0.165, @20, @40], @[@"up", @0.215, @20, @40]]);
    __block NSUInteger callbacks = 0;
    NSError *error = nil;
    require([ViloxNativeEvents submitRecord:doubleTap completion:^(BOOL success, NSString *basis) {
        require(success && [basis isEqual:@"xctest_event_completion_success_with_closed_paths"],
                @"native callback confirms the whole closed record"); callbacks++;
    } error:&error] && submissions == 1 && callbacks == 1,
            @"one synthesis and completion own both contacts");

    XCSynthesizedEventRecord *tap = prepare(@"tap", 0.025);
    require(tap.paths.count == 1, @"single tap remains one contact");
    requirePath(tap.paths[0], @[@[@"down", @0, @20, @40], @[@"up", @0.05, @20, @40]]);
    XCSynthesizedEventRecord *hold = prepare(@"longPress", 4.2);
    require(hold.paths.count == 1, @"long press remains one contact");
    requirePath(hold.paths[0], @[@[@"down", @0, @20, @40], @[@"up", @4.2, @20, @40]]);
    XCSynthesizedEventRecord *swipe = prepare(@"swipe", 0.4);
    require(swipe.paths.count == 1, @"swipe remains one contact");
    requirePath(swipe.paths[0], @[@[@"down", @0, @20, @40], @[@"move", @0.4, @80, @100], @[@"up", @0.425, @80, @100]]);
    XCSynthesizedEventRecord *drag = prepare(@"drag", 0.7);
    require(drag.paths.count == 1, @"drag remains one contact");
    requirePath(drag.paths[0], @[@[@"down", @0, @20, @40], @[@"move", @0.55, @20, @40],
        @[@"move", @1.25, @80, @100], @[@"up", @1.275, @80, @100]]);
    XCSynthesizedEventRecord *pinch = [ViloxNativeEvents pinchRecordAtCenter:CGPointMake(100, 200)
        radius:10 scale:2 duration:0.7 orientation:3 error:&error];
    require(pinch.paths.count == 2 && pinch.orientation == 3, @"pinch remains two simultaneous contacts");
    requirePath(pinch.paths[0], @[@[@"down", @0, @90, @200], @[@"move", @0.7, @80, @200], @[@"up", @0.725, @80, @200]]);
    requirePath(pinch.paths[1], @[@[@"down", @0, @110, @200], @[@"move", @0.7, @120, @200], @[@"up", @0.725, @120, @200]]);

    touchInitializations = 0; failTouchInitialization = 2; error = nil;
    require([ViloxNativeEvents recordForOperation:@"doubleTap" point:CGPointZero end:CGPointZero duration:0.025
        text:@"" orientation:1 error:&error] == nil && error != nil && submissions == 1,
        @"second contact creation failure rejects the entire record before dispatch");
    failTouchInitialization = 0; touchInitializations = 0; throwTouchInitialization = 2; error = nil;
    require([ViloxNativeEvents recordForOperation:@"doubleTap" point:CGPointZero end:CGPointZero duration:0.025
        text:@"" orientation:1 error:&error] == nil && error != nil && submissions == 1,
        @"second contact construction exception cannot dispatch the first contact alone");
    throwTouchInitialization = 0; touchPrimitiveAvailable = NO; error = nil;
    require([ViloxNativeEvents recordForOperation:@"doubleTap" point:CGPointZero end:CGPointZero duration:0.025
        text:@"" orientation:1 error:&error] == nil && error != nil && submissions == 1,
        @"missing touch primitive rejects before dispatch without a fallback");
    touchPrimitiveAvailable = YES; synthesizerAvailable = NO; error = nil;
    require(![ViloxNativeEvents submitRecord:doubleTap completion:^(BOOL success, NSString *basis) {
        (void)success; (void)basis; callbacks++;
    } error:&error] && error != nil && submissions == 1 && callbacks == 1,
        @"synthesizer unavailable before dispatch reports no completion");
    synthesizerAvailable = YES;
    for (NSNumber *mode in @[@1, @2]) {
        synthesisMode = mode.unsignedIntegerValue; error = nil;
        NSUInteger priorSubmissions = submissions, priorCallbacks = callbacks;
        require([ViloxNativeEvents submitRecord:doubleTap completion:^(BOOL success, NSString *basis) {
            require(!success && [basis isEqual:@"xctest_event_completion_error_contact_state_unproven"],
                    @"native failure/error cannot certify either contact closed"); callbacks++;
        } error:&error] && submissions == priorSubmissions + 1 && callbacks == priorCallbacks + 1,
                @"failed native callback is reported once without a retry");
    }
    synthesisMode = 3; error = nil;
    NSUInteger priorCallbacks = callbacks, priorSubmissions = submissions;
    require([ViloxNativeEvents submitRecord:doubleTap completion:^(BOOL success, NSString *basis) {
        require(!success && [basis isEqual:@"xctest_event_completion_error_contact_state_unproven"],
                @"late failure remains unconfirmed"); callbacks++;
    } error:&error] && callbacks == priorCallbacks && submissions == priorSubmissions + 1 && pendingCompletion != nil,
        @"missing native callback does not manufacture successful completion");
    pendingCompletion(NO, nil); pendingCompletion = nil;
    require(callbacks == priorCallbacks + 1 && submissions == priorSubmissions + 1,
            @"late failure delivers the original receipt without resubmission");
    synthesisMode = 4; error = nil; priorCallbacks = callbacks; priorSubmissions = submissions;
    require(![ViloxNativeEvents submitRecord:doubleTap completion:^(BOOL success, NSString *basis) {
        (void)success; (void)basis; callbacks++;
    } error:&error] && error != nil && [error.localizedDescription containsString:@"effect unknown"] &&
        callbacks == priorCallbacks && submissions == priorSubmissions + 1,
        @"dispatch interruption preserves unknown effect without claiming completion or retrying");
    puts("native gesture records: independent double-tap contacts, geometry/timing, regressions and uncertain delivery passed; no device execution");
} return 0; }
