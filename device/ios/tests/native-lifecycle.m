#import <Foundation/Foundation.h>

typedef NS_ENUM(NSUInteger, XCUIApplicationState) {
    XCUIApplicationStateUnknown,
    XCUIApplicationStateNotRunning,
    XCUIApplicationStateRunningBackgroundSuspended,
    XCUIApplicationStateRunningBackground,
    XCUIApplicationStateRunningForeground
};
typedef NS_ENUM(NSUInteger, XCTWaiterResult) {
    XCTWaiterResultCompleted = 1, XCTWaiterResultTimedOut
};
static NSUInteger desktopCalls;
static BOOL desktopThrows;
static NSUInteger stateWaits;
static BOOL stateTransitionThrows;

@interface XCUIApplication : NSObject
@property(nonatomic) XCUIApplicationState state;
@property(nonatomic) XCUIApplicationState nextState;
@property(nonatomic) BOOL readThrows;
@property(nonatomic) BOOL preserveStateAfterDispatch;
@property(nonatomic) NSUInteger activations;
@property(nonatomic) NSUInteger launches;
@property(nonatomic) NSUInteger terminations;
@property(nonatomic,copy) NSString *bundleIdentifier;
- (instancetype)initWithBundleIdentifier:(NSString *)bundleIdentifier;
- (void)launch;
- (void)terminate;
- (void)activate;
- (BOOL)waitForState:(XCUIApplicationState)state timeout:(NSTimeInterval)timeout;
@end
@implementation XCUIApplication
- (instancetype)initWithBundleIdentifier:(NSString *)bundleIdentifier {
    NSCAssert([bundleIdentifier isEqualToString:@"com.apple.springboard"], @"Background destination must be the system desktop");
    if ((self = [super init])) self.bundleIdentifier = bundleIdentifier;
    return self;
}
- (XCUIApplicationState)state {
    if (_readThrows) @throw [NSException exceptionWithName:@"StateRead" reason:nil userInfo:nil];
    return _state;
}
- (void)launch { self.launches++; if (!self.preserveStateAfterDispatch) self.state = XCUIApplicationStateRunningForeground; }
- (void)terminate { self.terminations++; if (!self.preserveStateAfterDispatch) self.state = XCUIApplicationStateNotRunning; }
- (BOOL)waitForState:(XCUIApplicationState)state timeout:(NSTimeInterval)timeout {
    NSCAssert(timeout > 0 && timeout <= 2, @"Lifecycle confirmation must remain bounded");
    stateWaits++;
    if (stateTransitionThrows) @throw [NSException exceptionWithName:@"StateTransition" reason:nil userInfo:nil];
    if (self.nextState != XCUIApplicationStateUnknown) self.state = self.nextState;
    return self.state == state;
}
- (void)activate {
    if ([self.bundleIdentifier isEqualToString:@"com.apple.springboard"]) {
        desktopCalls++;
        if (desktopThrows) @throw [NSException exceptionWithName:@"DesktopDispatch" reason:nil userInfo:nil];
        return;
    }
    self.activations++;
    if (!self.preserveStateAfterDispatch) self.state = XCUIApplicationStateRunningForeground;
}
@end

@interface XCTNSPredicateExpectation : NSObject
@property(nonatomic, strong) NSPredicate *predicate;
@property(nonatomic, strong) XCUIApplication *object;
- (instancetype)initWithPredicate:(NSPredicate *)predicate object:(id)object;
@end
@implementation XCTNSPredicateExpectation
- (instancetype)initWithPredicate:(NSPredicate *)predicate object:(id)object {
    if ((self = [super init])) { self.predicate = predicate; self.object = object; }
    return self;
}
@end
static NSUInteger waits;
static BOOL transitionThrows;
@interface XCTWaiter : NSObject
+ (XCTWaiterResult)waitForExpectations:(NSArray<XCTNSPredicateExpectation *> *)expectations timeout:(NSTimeInterval)timeout;
@end
@implementation XCTWaiter
+ (XCTWaiterResult)waitForExpectations:(NSArray<XCTNSPredicateExpectation *> *)expectations timeout:(NSTimeInterval)timeout {
    NSCAssert(timeout > 0 && timeout <= 2 && expectations.count == 1, @"Unbounded or malformed state wait");
    waits++;
    XCTNSPredicateExpectation *expectation = expectations.firstObject;
    // Model the real XCTest boundary: Desktop activation has returned, but the application
    // state's update is delivered only while awaiting the native transition.
    if (transitionThrows) expectation.object.readThrows = YES;
    if (expectation.object.nextState != XCUIApplicationStateUnknown) expectation.object.state = expectation.object.nextState;
    return [expectation.predicate evaluateWithObject:expectation.object] ? XCTWaiterResultCompleted : XCTWaiterResultTimedOut;
}
@end

static NSError *ViloxEventError(NSString *reason) {
    return [NSError errorWithDomain:@"test-native" code:1 userInfo:@{NSLocalizedDescriptionKey: reason}];
}
@interface ViloxNativeEvents : NSObject
+ (NSNumber *)foregroundForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (NSDictionary *)lifecycle:(NSString *)operation application:(XCUIApplication *)app timeout:(NSTimeInterval)timeout error:(NSError **)error;
+ (BOOL)confirmBackgroundForApplication:(XCUIApplication *)app timeout:(NSTimeInterval)timeout;
@end
@implementation ViloxNativeEvents
#include "NativeAppContext.inc"
#include "NativeLifecycle.inc"
@end

static NSUInteger checks;
static void require(BOOL condition, NSString *message) {
    checks++;
    if (!condition) { fprintf(stderr, "Lifecycle check failed: %s\n", message.UTF8String); exit(1); }
}
static void requireWireResult(NSDictionary *result, BOOL confirmed) {
    for (NSString *key in @[@"dispatched", @"confirmed"])
        require(result[key] && CFGetTypeID((__bridge CFTypeRef)result[key]) == CFBooleanGetTypeID(),
                @"lifecycle results must be actual CFBooleans");
    NSError *error = nil;
    NSData *wire = [NSJSONSerialization dataWithJSONObject:result options:NSJSONWritingSortedKeys error:&error];
    NSString *json = [[NSString alloc] initWithData:wire encoding:NSUTF8StringEncoding];
    NSString *expected = [NSString stringWithFormat:@"{\"confirmed\":%@,\"dispatched\":true}", confirmed ? @"true" : @"false"];
    require(error == nil && [json isEqualToString:expected], @"lifecycle wire uses JSON booleans and preserves native confirmation");
}
int main(void) {
    @autoreleasepool {
        XCUIApplication *app = [XCUIApplication new];
        app.state = XCUIApplicationStateRunningForeground;
        require([[ViloxNativeEvents foregroundForApplication:app error:nil] boolValue],
                @"context must confirm the actual foreground state");
        for (NSNumber *state in @[@(XCUIApplicationStateUnknown), @(XCUIApplicationStateNotRunning),
                                  @(XCUIApplicationStateRunningBackground), @(XCUIApplicationStateRunningBackgroundSuspended)]) {
            app.state = state.unsignedIntegerValue;
            require([[ViloxNativeEvents foregroundForApplication:app error:nil] isEqual:@NO],
                    @"non-foreground state must not be accepted or trigger an activation");
        }
        app.readThrows = YES;
        NSError *contextError = nil;
        require([ViloxNativeEvents foregroundForApplication:app error:&contextError] == nil && contextError != nil,
                @"a failed state read must not turn into a foreground fact");
        app.readThrows = NO;
        require(desktopCalls == 0 && waits == 0 && app.activations == 0,
                @"context reads must not dispatch lifecycle input or wait for a transition");
        for (NSNumber *state in @[@(XCUIApplicationStateRunningBackground), @(XCUIApplicationStateRunningBackgroundSuspended)]) {
            app.state = XCUIApplicationStateRunningForeground;
            app.nextState = state.unsignedIntegerValue;
            NSDictionary *result = [ViloxNativeEvents lifecycle:@"background" application:app timeout:2 error:nil];
            require([result[@"dispatched"] boolValue] && ![result[@"confirmed"] boolValue] && waits == desktopCalls - 1,
                    @"Desktop activation dispatch must return before its separate read-only confirmation");
            require([ViloxNativeEvents confirmBackgroundForApplication:app timeout:2],
                    @"Desktop activation must await an actual background or suspended state update");
        }
        require(desktopCalls == 2 && waits == 2 && app.activations == 0,
                @"state confirmation must not repeat Desktop activation or activate the app");
        app.state = XCUIApplicationStateRunningForeground; app.nextState = XCUIApplicationStateUnknown;
        NSDictionary *timeout = [ViloxNativeEvents lifecycle:@"background" application:app timeout:2 error:nil];
        require([timeout[@"dispatched"] boolValue] && ![ViloxNativeEvents confirmBackgroundForApplication:app timeout:2],
                @"a completed Desktop activation without confirmed transition remains a known partial error");
        app.nextState = XCUIApplicationStateNotRunning;
        NSDictionary *stopped = [ViloxNativeEvents lifecycle:@"background" application:app timeout:2 error:nil];
        require([stopped[@"dispatched"] boolValue] && ![ViloxNativeEvents confirmBackgroundForApplication:app timeout:2],
                @"a terminated app is not confirmed background");
        transitionThrows = YES;
        NSDictionary *readFailure = [ViloxNativeEvents lifecycle:@"background" application:app timeout:2 error:nil];
        require([readFailure[@"dispatched"] boolValue] && ![ViloxNativeEvents confirmBackgroundForApplication:app timeout:2],
                @"read failures after completed Desktop activation must preserve its known completion");
        transitionThrows = NO; app.readThrows = NO; desktopThrows = YES;
        NSError *error = nil;
        require([ViloxNativeEvents lifecycle:@"background" application:app timeout:2 error:&error] == nil && error != nil,
                @"an exception during Desktop activation still has unknown effects");
        desktopThrows = NO; app.state = XCUIApplicationStateNotRunning;
        NSDictionary *activation = [ViloxNativeEvents lifecycle:@"activate" application:app timeout:2 error:nil];
        require(![activation[@"dispatched"] boolValue] && app.activations == 0,
                @"the stopped original process cannot be relaunched as background recovery");
        app.state = XCUIApplicationStateRunningBackgroundSuspended;
        NSDictionary *resume = [ViloxNativeEvents lifecycle:@"activate" application:app timeout:2 error:nil];
        require([resume[@"dispatched"] boolValue] && [resume[@"confirmed"] boolValue] && app.activations == 1,
                @"the original suspended process can be activated and confirmed");
        for (NSString *operation in @[@"launch", @"terminate", @"background", @"activate"]) {
            for (NSNumber *confirmed in @[@NO, @YES]) {
                BOOL expected = confirmed.boolValue;
                app.preserveStateAfterDispatch = !expected;
                app.nextState = XCUIApplicationStateUnknown;
                if ([operation isEqualToString:@"activate"])
                    app.state = XCUIApplicationStateRunningBackground;
                else if ([operation isEqualToString:@"background"])
                    app.state = expected ? XCUIApplicationStateRunningBackground : XCUIApplicationStateRunningForeground;
                else
                    app.state = [operation isEqualToString:@"launch"] ? XCUIApplicationStateNotRunning : XCUIApplicationStateRunningForeground;
                NSDictionary *result = [ViloxNativeEvents lifecycle:operation application:app timeout:2 error:nil];
                requireWireResult(result, expected);
            }
        }
        for (NSString *operation in @[@"launch", @"terminate", @"activate"]) {
            app.preserveStateAfterDispatch = YES;
            app.state = [operation isEqualToString:@"launch"] ? XCUIApplicationStateNotRunning :
                ([operation isEqualToString:@"terminate"] ? XCUIApplicationStateRunningForeground : XCUIApplicationStateRunningBackground);
            app.nextState = [operation isEqualToString:@"terminate"] ? XCUIApplicationStateNotRunning : XCUIApplicationStateRunningForeground;
            NSUInteger beforeWaits = stateWaits;
            NSUInteger beforeInputs = app.launches + app.terminations + app.activations;
            requireWireResult([ViloxNativeEvents lifecycle:operation application:app timeout:2 error:nil], YES);
            require(stateWaits == beforeWaits + 1 && app.launches + app.terminations + app.activations == beforeInputs + 1,
                    @"a delayed lifecycle state must be confirmed without redispatching its native operation");
        }
        app.state = XCUIApplicationStateRunningForeground;
        app.preserveStateAfterDispatch = YES;
        app.nextState = XCUIApplicationStateUnknown;
        stateTransitionThrows = YES;
        requireWireResult([ViloxNativeEvents lifecycle:@"terminate" application:app timeout:2 error:nil], NO);
        stateTransitionThrows = NO;
        app.preserveStateAfterDispatch = NO;
        NSUInteger beforeWaits = stateWaits;
        requireWireResult([ViloxNativeEvents lifecycle:@"terminate" application:app timeout:2 error:nil], YES);
        require(stateWaits == beforeWaits, @"an immediate terminal state must not add a confirmation wait");
        printf("Native lifecycle: %lu production-method checks passed; no XCTest/device execution\n", (unsigned long)checks);
    }
    return 0;
}
