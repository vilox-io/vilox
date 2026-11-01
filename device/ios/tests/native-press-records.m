#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <math.h>

static unsigned long long const XCUIKeyModifierCommand = 16;
static NSString * const XCUIKeyboardKeyDownArrow = @"down";
static BOOL secondContactAvailable = YES;
static NSUInteger submissions;
static void require(BOOL value, NSString *message) {
    if (!value) { fprintf(stderr, "%s\n", message.UTF8String); exit(1); }
}
static NSError *ViloxEventError(NSString *reason) {
    return [NSError errorWithDomain:@"press-test" code:1 userInfo:@{NSLocalizedDescriptionKey: reason}];
}

@interface XCPointerEventPath : NSObject
@property(nonatomic) CGPoint point;
@property(nonatomic) NSMutableArray *events;
- (id)initForTouchAtPoint:(CGPoint)point offset:(double)offset;
- (void)moveToPoint:(CGPoint)point atOffset:(double)offset;
- (void)liftUpAtOffset:(double)offset;
- (void)pressDownAtOffset:(double)offset;
@end
@implementation XCPointerEventPath
- (id)initForTouchAtPoint:(CGPoint)point offset:(double)offset {
    if ((self = [super init])) { _point = point; _events = [NSMutableArray arrayWithObject:@[@"down", @(offset)]]; }
    return self;
}
- (void)moveToPoint:(CGPoint)point atOffset:(double)offset { _point = point; [_events addObject:@[@"move", @(offset)]]; }
- (void)liftUpAtOffset:(double)offset { [_events addObject:@[@"up", @(offset)]]; }
- (void)pressDownAtOffset:(double)offset { [_events addObject:@[@"down", @(offset)]]; }
- (BOOL)respondsToSelector:(SEL)selector {
    return selector == @selector(pressDownAtOffset:) && !secondContactAvailable ? NO : [super respondsToSelector:selector];
}
@end
@interface XCSynthesizedEventRecord : NSObject
@property(nonatomic) NSMutableArray *paths;
- (id)initWithName:(NSString *)name interfaceOrientation:(NSInteger)orientation;
- (void)addPointerEventPath:(id)path;
@end
@implementation XCSynthesizedEventRecord
- (id)initWithName:(NSString *)name interfaceOrientation:(NSInteger)orientation {
    (void)name; (void)orientation;
    if ((self = [super init])) _paths = [NSMutableArray array];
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
    submissions++; completion(YES, nil);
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

int main(void) { @autoreleasepool {
    NSError *error = nil;
    XCSynthesizedEventRecord *doubleTap = [ViloxNativeEvents recordForOperation:@"doubleTap" point:CGPointMake(20, 40)
        end:CGPointZero duration:0.025 text:@"" orientation:1 error:&error];
    require(doubleTap != nil && error == nil && doubleTap.paths.count == 1, @"double tap is one path in one record");
    XCPointerEventPath *path = doubleTap.paths.firstObject;
    require(path.events.count == 4, @"double tap has exactly two contacts");
    NSArray *kinds = @[@"down", @"up", @"down", @"up"];
    const double offsets[] = {0, 0.05, 0.15, 0.2};
    for (NSUInteger index = 0; index < 4; index++) {
        require([path.events[index][0] isEqual:kinds[index]] &&
                fabs([path.events[index][1] doubleValue] - offsets[index]) < 1e-9,
                @"double tap has two non-overlapping contacts at the captured point");
    }
    require(CGPointEqualToPoint(path.point, CGPointMake(20, 40)), @"second tap retains the original target");
    __block NSUInteger callbacks = 0;
    require([ViloxNativeEvents submitRecord:doubleTap completion:^(BOOL success, NSString *basis) {
        require(success && basis.length > 0, @"native callback confirms the record"); callbacks++;
    } error:&error] && submissions == 1 && callbacks == 1, @"one synthesis and completion own both contacts");
    XCSynthesizedEventRecord *hold = [ViloxNativeEvents recordForOperation:@"longPress" point:CGPointMake(20, 40)
        end:CGPointZero duration:4.2 text:@"" orientation:1 error:&error];
    require([((XCPointerEventPath *)hold.paths.firstObject).events isEqual:@[@[@"down", @0], @[@"up", @4.2]]],
            @"long press preserves the caller duration without a drag or extra gesture");
    secondContactAvailable = NO; error = nil;
    require([ViloxNativeEvents recordForOperation:@"doubleTap" point:CGPointZero end:CGPointZero duration:0.025
        text:@"" orientation:1 error:&error] == nil && error != nil && submissions == 1,
        @"missing atomic primitive fails before dispatch with no fallback");
    puts("native atomic press record construction/dispatch: passed; no device execution");
} return 0; }
