#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>

static BOOL factoryAvailable = YES, dispatchAvailable = YES;
static BOOL result = YES, returnError = NO, throwOnDispatch = NO;
static NSUInteger calls, callbacks;
static unsigned int page, usage;
static double duration;
static unsigned long long const XCUIKeyModifierCommand = 16;
static NSString * const XCUIKeyboardKeyDownArrow = @"down";

static void require(BOOL condition, NSString *message) {
    if (!condition) { fprintf(stderr, "%s\n", message.UTF8String); exit(1); }
}
static NSError *ViloxEventError(NSString *reason) {
    return [NSError errorWithDomain:@"test" code:1 userInfo:@{NSLocalizedDescriptionKey: reason}];
}

@interface XCDeviceEvent : NSObject
+ (id)deviceEventWithPage:(unsigned int)p usage:(unsigned int)u duration:(double)d;
@end
@implementation XCDeviceEvent
+ (BOOL)respondsToSelector:(SEL)selector {
    if (selector == @selector(deviceEventWithPage:usage:duration:) && !factoryAvailable) return NO;
    return [super respondsToSelector:selector];
}
+ (id)deviceEventWithPage:(unsigned int)p usage:(unsigned int)u duration:(double)d {
    page = p; usage = u; duration = d; return [self new];
}
@end

@interface XCUIDevice : NSObject
@property(class, readonly) XCUIDevice *sharedDevice;
- (BOOL)performDeviceEvent:(id)event error:(NSError **)error;
@end
@implementation XCUIDevice
+ (XCUIDevice *)sharedDevice { static XCUIDevice *device; if (!device) device = [self new]; return device; }
- (BOOL)respondsToSelector:(SEL)selector {
    if (selector == @selector(performDeviceEvent:error:) && !dispatchAvailable) return NO;
    return [super respondsToSelector:selector];
}
- (BOOL)performDeviceEvent:(id)event error:(NSError **)error {
    require([event isKindOfClass:XCDeviceEvent.class], @"only the prepared native event is dispatched");
    calls++;
    if (throwOnDispatch) @throw [NSException exceptionWithName:@"dispatch" reason:nil userInfo:nil];
    if (returnError && error) *error = ViloxEventError(@"SDK error");
    return result;
}
@end

@interface ViloxNativeEvents : NSObject @end
#include "NativeTextRecords.inc"

int main(void) { @autoreleasepool {
    NSError *error = nil;
    id event = [ViloxNativeEvents recordForOperation:@"clearText" point:CGPointZero end:CGPointZero
                                          duration:0 text:@"" orientation:1 error:&error];
    require([event isKindOfClass:XCDeviceEvent.class] && !error, @"clear uses a native keyboard clear event");
    require(page == 0x07 && usage == 0x9c && duration == 0.01 && calls == 0,
            @"construction binds Keyboard Clear without dispatching or selecting text");
    for (NSUInteger scenario = 0; scenario < 3; scenario++) {
        result = scenario != 1; returnError = scenario == 2;
        callbacks = 0; NSUInteger before = calls;
        require([ViloxNativeEvents submitRecord:event completion:^(BOOL success, NSString *basis) {
            callbacks++; require(success == (scenario == 0), @"SDK failure must not become completion");
            require(basis.length > 0, @"completion basis is explicit");
        } error:&error], @"a returned SDK call has one completion callback");
        require(calls == before + 1 && callbacks == 1, @"clear dispatches exactly once without replay");
    }
    returnError = NO; result = YES; dispatchAvailable = NO; error = nil;
    NSUInteger before = calls; callbacks = 0;
    require(![ViloxNativeEvents submitRecord:event completion:^(BOOL success, NSString *basis) {
        (void)success; (void)basis; callbacks++;
    } error:&error] && error && calls == before && callbacks == 0,
            @"a missing dispatch primitive cannot fall back to another input");
    dispatchAvailable = YES; factoryAvailable = NO; error = nil;
    require(![ViloxNativeEvents recordForOperation:@"clearText" point:CGPointZero end:CGPointZero
                                        duration:0 text:@"" orientation:1 error:&error] && error && calls == before,
            @"missing construction primitive fails before input");
    factoryAvailable = YES; throwOnDispatch = YES; error = nil;
    require(![ViloxNativeEvents submitRecord:event completion:^(BOOL success, NSString *basis) {
        (void)success; (void)basis; callbacks++;
    } error:&error] && error && calls == before + 1 && callbacks == 0,
            @"an exception after dispatch stays uncertain and is never replayed");
    puts("native keyboard clear construction/dispatch: passed");
} return 0; }
