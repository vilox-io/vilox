#import "NativeEvents.h"
#import <dlfcn.h>
#import <mach/mach_time.h>
#import <string.h>
#import <CommonCrypto/CommonDigest.h>

// Event declarations were checked against the pinned WDA private headers.
// Native capture additionally validates the current XCTest AX interfaces; see third_party/ios-events.md.
@interface NSObject (ViloxXCTestEvents)
- (id)initForTouchAtPoint:(CGPoint)point offset:(double)offset;
- (id)initForTextInput;
- (void)moveToPoint:(CGPoint)point atOffset:(double)offset;
- (void)liftUpAtOffset:(double)offset;
- (void)typeText:(NSString *)text atOffset:(double)offset typingSpeed:(unsigned long long)speed shouldRedact:(BOOL)redact;
- (void)typeKey:(NSString *)key modifiers:(unsigned long long)modifiers atOffset:(double)offset;
- (void)setModifiers:(unsigned long long)modifiers mergeWithCurrentModifierFlags:(BOOL)flags atOffset:(double)offset;
- (id)initWithName:(NSString *)name interfaceOrientation:(NSInteger)orientation;
- (void)addPointerEventPath:(id)path;
- (id)eventSynthesizer;
- (void)synthesizeEvent:(id)record completion:(void (^)(BOOL, NSError *))completion;
- (NSInteger)interfaceOrientation;
- (BOOL)hasKeyboardFocus;
- (BOOL)isTruncatedValue;
- (id)hitPoint:(NSError **)error;
- (NSArray<NSValue *> *)suggestedHitpoints;
- (id)userOrientationTransformedEventSynthesisRect:(CGRect)rect error:(NSError **)error;
- (id)point:(CGPoint)point transformedForEventSynthesisFromOrientation:(NSInteger)orientation error:(NSError **)error;
- (CGRect)rect;
- (CGPoint)point;
- (NSInteger)displayID;
- (id)hitTestElement:(id)element withPoint:(CGPoint)point error:(NSError **)error;
- (CGPoint)hitPoint;
- (BOOL)isHittable;
- (unsigned long long)traits;
- (id)accessibilityElement;
- (int)processIdentifier;
- (unsigned long long)originPlatform;
- (unsigned long long)elementOrHash;
- (unsigned long long)elementID;
- (NSData *)token;
- (NSDictionary *)additionalAttributes;
- (id)dataSource;
- (id)rootElement;
- (void)setDataSource:(id)source;
- (id)application;
- (void)setApplication:(id)application;
- (id)elementSnapshotAttributeDataSource;
- (int)processID;
- (id)accessibilityInterface;
- (id)applicationImpl;
- (id)currentProcess;
- (void)waitForQuiescenceIncludingAnimationsIdle:(BOOL)animations isPreEvent:(BOOL)preEvent;
- (BOOL)eventLoopHasIdled;
- (BOOL)animationsHaveFinished;
- (BOOL)isQuiescent;
- (BOOL)isIdleAnimationWaitEnabled;
- (NSDictionary *)defaultParameters;
- (id)requestSnapshotForElement:(id)element attributes:(NSArray *)attributes parameters:(NSDictionary *)parameters error:(NSError **)error;
- (NSDictionary *)attributesForElement:(id)element attributes:(NSArray *)attributes error:(NSError **)error;
+ (NSArray<NSString *> *)sanitizedElementSnapshotHierarchyAttributesForAttributes:(NSArray *)attributes isMacOS:(BOOL)isMacOS;
+ (NSSet<NSString *> *)axAttributesForElementSnapshotKeyPaths:(NSArray *)keyPaths isMacOS:(BOOL)isMacOS;
+ (NSSet<NSString *> *)standardAttributeNames;
+ (NSSet<NSString *> *)axAttributesForSnapshotAttributes:(NSSet<NSString *> *)attributes isMacOS:(BOOL)isMacOS;
+ (id)standardTimeoutControls;
@end

@interface XCUIElement (ViloxCapture)
- (XCUIElementQuery *)query;
@end

@interface XCUIElementQuery (ViloxCapture)
- (id<XCUIElementSnapshot>)uniqueMatchingSnapshotWithError:(NSError **)error;
- (XCUIElement *)_elementMatchingAccessibilityElementOfSnapshot:(id<XCUIElementSnapshot>)snapshot;
- (id<XCUIElementSnapshot>)snapshotForElement:(id)element attributes:(NSArray *)attributes parameters:(NSDictionary *)parameters
                            timeoutControls:(id)timeoutControls error:(NSError **)error;
@end

NSErrorDomain const ViloxNativeErrorDomain = @"dev.vilox.mobile.native";

NSString *const ViloxCommandIssueKey = @"ViloxCommandIssue";

static NSString *ViloxCurrentCommandIssue(void) {
    id value = NSThread.currentThread.threadDictionary[ViloxCommandIssueKey];
    return [value isKindOfClass:NSString.class] && [value length] > 0 ? value : nil;
}

static NSError *ViloxNativeError(NSString *reason, ViloxNativeErrorCode code) {
    // Native exception messages can contain typed secrets or element values.
    // Every caller supplies a fixed diagnostic, never a native exception/value.
    NSLog(@"Vilox native diagnostic: %@", reason);
    return [NSError errorWithDomain:ViloxNativeErrorDomain code:code
                           userInfo:@{NSLocalizedDescriptionKey: reason}];
}
static NSError *ViloxEventError(NSString *reason) {
    return ViloxNativeError(reason, ViloxNativeErrorCodeFailure);
}

typedef struct {
    uint64_t started;
    uint64_t phaseStarted;
    const char *phase;
} ViloxCaptureTiming;

static double ViloxCaptureMilliseconds(uint64_t started, uint64_t finished) {
    static mach_timebase_info_data_t timebase;
    static dispatch_once_t once;
    dispatch_once(&once, ^{ mach_timebase_info(&timebase); });
    return (double)((long double)(finished - started) * timebase.numer / timebase.denom / 1000000.0L);
}

typedef struct {
    uint64_t started;
    uint64_t finished;
} ViloxLifecycleSpan;

static void ViloxLifecycleLogSpan(NSString *trace, NSString *operation, const char *phase,
                                  ViloxLifecycleSpan span, uint64_t ended) {
    if (!span.started) return;
    // An unfinished SDK call exited through the existing exception path.
    uint64_t finished = span.finished ? span.finished : ended;
    unsigned long long duration = (unsigned long long)llround(ViloxCaptureMilliseconds(span.started, finished) * 1000000.0);
    NSLog(@"Vilox execution_timing requestId=%@ stage=native.lifecycle.%s operation=%@ duration_ns=%llu returned=%d",
          trace, phase, operation, duration, span.finished != 0);
}

// Call sites supply fixed phase labels only. Never log captured facts or AX objects.
static void ViloxCapturePhase(ViloxCaptureTiming *timing, const char *phase) {
    if (timing->phase) {
        NSLog(@"Vilox native diagnostic: event=capture_phase requestId=%@ phase=%s duration_ms=%.3f", NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", timing->phase,
              ViloxCaptureMilliseconds(timing->phaseStarted, mach_absolute_time()));
    }
    timing->phase = phase;
    timing->phaseStarted = mach_absolute_time();
}

static void ViloxCaptureComplete(ViloxCaptureTiming *timing) {
    ViloxCapturePhase(timing, NULL);
    NSLog(@"Vilox native diagnostic: event=capture_phase requestId=%@ phase=complete duration_ms=%.3f", NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"",
          ViloxCaptureMilliseconds(timing->started, mach_absolute_time()));
}

static BOOL ViloxRequires(id object, NSArray<NSString *> *selectors) {
    if (!object) return NO;
    for (NSString *name in selectors) if (![object respondsToSelector:NSSelectorFromString(name)]) return NO;
    return YES;
}

// Only this module's fixed literal stages are marked. SDK errors and their
// descriptions never acquire this diagnostic provenance.
static NSString * const ViloxCaptureStageKey = @"ViloxCaptureStage";
static BOOL ViloxCaptureReject(NSError **error, NSString *stage) {
    if (error) {
        NSError *failure = ViloxEventError(stage);
        NSMutableDictionary *info = [failure.userInfo mutableCopy];
        info[ViloxCaptureStageKey] = stage;
        *error = [NSError errorWithDomain:failure.domain code:failure.code userInfo:info];
    }
    return NO;
}

static BOOL ViloxEditableType(XCUIElementType type) {
    return type == XCUIElementTypeTextField || type == XCUIElementTypeTextView ||
        type == XCUIElementTypeSearchField || type == XCUIElementTypeSecureTextField;
}

// This is a finite mapping of XCTest's declared element types, not a guess
// from labels, geometry, or application identifiers. Other declared types are generic.
static NSString *ViloxRole(XCUIElementType type) {
    if (ViloxEditableType(type)) return @"textbox";
    switch (type) {
        case XCUIElementTypeAlert: return @"alert";
        case XCUIElementTypeButton: return @"button";
        case XCUIElementTypeCheckBox: return @"checkbox";
        case XCUIElementTypeRadioButton: return @"radio";
        case XCUIElementTypeSwitch: return @"switch";
        case XCUIElementTypeSlider: return @"slider";
        case XCUIElementTypeProgressIndicator: return @"progressbar";
        case XCUIElementTypeImage: return @"img";
        case XCUIElementTypeLink: return @"link";
        case XCUIElementTypeTable: return @"table";
        case XCUIElementTypeCell: return @"cell";
        case XCUIElementTypeAny: return nil;
        default: return @"generic";
    }
}

static BOOL ViloxHasTypedGetter(id object, SEL selector, const char *returnType) {
    if (!object || ![object respondsToSelector:selector]) return NO;
    NSMethodSignature *signature = [object methodSignatureForSelector:selector];
    return signature && signature.numberOfArguments == 2 && strcmp(signature.methodReturnType, returnType) == 0;
}

// Preserve every field used by the current XCTest XCAccessibilityElement.isEqual:.
// elementOrHash is an opaque native identity component, not an object hash we
// compute. Nil and empty tokens differ in native equality and in this encoding.
static NSString *ViloxAXIdentity(id element) {
    if (!ViloxHasTypedGetter(element, @selector(processIdentifier), @encode(int)) ||
        !ViloxHasTypedGetter(element, @selector(originPlatform), @encode(unsigned long long)) ||
        !ViloxHasTypedGetter(element, @selector(elementOrHash), @encode(unsigned long long)) ||
        !ViloxHasTypedGetter(element, @selector(elementID), @encode(unsigned long long)) ||
        !ViloxHasTypedGetter(element, @selector(token), @encode(id))) return nil;
    int pid = [element processIdentifier];
    unsigned long long origin = [element originPlatform], elementOrHash = [element elementOrHash], elementID = [element elementID];
    id token = [element token];
    if (pid < 1 || (token && ![token isKindOfClass:NSData.class])) return nil;
    NSData *frozenToken = [token copy];
    NSString *tokenKey = frozenToken ? [@"data:" stringByAppendingString:[frozenToken base64EncodedStringWithOptions:0]] : @"nil";
    return [NSString stringWithFormat:@"%d:%016llx:%016llx:%016llx:%@", pid, origin, elementOrHash, elementID, tokenKey];
}

static NSString *ViloxSnapshotIdentity(id<XCUIElementSnapshot> snapshot) {
    if (!ViloxHasTypedGetter(snapshot, @selector(accessibilityElement), @encode(id))) return nil;
    return ViloxAXIdentity([(id)snapshot accessibilityElement]);
}

static NSString *ViloxRawString(id value) {
    return value == nil || value == NSNull.null ? @"" : [value isKindOfClass:NSString.class] ? value : nil;
}

static BOOL ViloxSameCapturedElement(NSDictionary *first, NSDictionary *second) {
    return first && second && [first[@"identity"] length] > 0 &&
        [first[@"identity"] isEqual:second[@"identity"]] && [first[@"type"] isEqual:second[@"type"]] &&
        [first[@"frame"] isEqual:second[@"frame"]] && [first[@"id"] isEqual:second[@"id"]] &&
        [first[@"placeholder"] isEqual:second[@"placeholder"]];
}

static BOOL ViloxValueProjectionMatches(NSDictionary *facts, NSString *value) {
    if (!facts || !value) return NO;
    NSString *raw = ViloxRawString(facts[@"value"]);
    if (!raw) return NO;
    if (value.length == 0) return ![facts[@"truncated"] boolValue] &&
        (raw.length == 0 || [raw isEqualToString:facts[@"placeholder"]]);
    return [facts[@"truncated"] boolValue] ? raw.length > 0 && [value hasPrefix:raw] : [raw isEqualToString:value];
}

static BOOL ViloxSameEditableState(NSDictionary *first, NSDictionary *last) {
    if (!ViloxSameCapturedElement(first, last) || !ViloxEditableType([first[@"type"] unsignedIntegerValue]) ||
        [first[@"truncated"] boolValue] || [last[@"truncated"] boolValue]) return NO;
    return [first[@"enabled"] isEqual:last[@"enabled"]] && [first[@"selected"] isEqual:last[@"selected"]] &&
        [first[@"focused"] isEqual:last[@"focused"]];
}

static BOOL ViloxSameCompleteEditable(NSDictionary *first, NSDictionary *last) {
    NSString *firstValue = ViloxRawString(first[@"value"]), *lastValue = ViloxRawString(last[@"value"]);
    return ViloxSameEditableState(first, last) && firstValue && lastValue && [firstValue isEqualToString:lastValue];
}

static BOOL ViloxSameEditableValueTarget(NSDictionary *first, NSDictionary *last) {
    return first && last && [first[@"identity"] length] > 0 &&
        [first[@"identity"] isEqual:last[@"identity"]] && [first[@"type"] isEqual:last[@"type"]] &&
        [first[@"id"] isEqual:last[@"id"]] && ViloxEditableType([first[@"type"] unsignedIntegerValue]);
}

// Semantic reads prove the value on one native editor, not the editor's screen
// position. A moving editor can have a known value without becoming a tap anchor.
static NSString *ViloxCanonicalReadValue(NSDictionary *before, NSDictionary *full,
                                         NSDictionary *fullAfter, NSDictionary *after) {
    if (!ViloxSameEditableValueTarget(before, full) || !ViloxSameEditableValueTarget(full, fullAfter) ||
        !ViloxSameEditableValueTarget(fullAfter, after) || [full[@"truncated"] boolValue] ||
        [fullAfter[@"truncated"] boolValue] || ![before[@"truncated"] isEqual:after[@"truncated"]]) return nil;
    for (NSDictionary *facts in @[before, full, fullAfter, after]) {
        id value = facts[@"value"];
        // SnapshotFacts records a completed nullable AX getter as NSNull,
        // including an empty secure editor. A missing fact or failed getter
        // is different and must not become canonical empty text.
        if (![value isKindOfClass:NSString.class] && value != NSNull.null) return nil;
    }
    NSString *first = ViloxRawString(before[@"value"]), *last = ViloxRawString(after[@"value"]);
    NSString *value = ViloxRawString(full[@"value"]), *valueAfter = ViloxRawString(fullAfter[@"value"]);
    if (!first || !last || !value || !valueAfter || ![first isEqualToString:last] ||
        ![value isEqualToString:valueAfter]) return nil;
    if (first.length == 0) return ![before[@"truncated"] boolValue] && value.length == 0 ? @"" : nil;
    return ViloxValueProjectionMatches(before, value) && ViloxValueProjectionMatches(after, value) ? value : nil;
}

// Only a change between bookends from the same capture channel proves that
// the frame moved while it was read. A disagreement between the standard and
// visibility channels can also mean an unsupported value projection and must
// leave text unknown without claiming a retryable UI change.
static BOOL ViloxEditableCaptureChanged(NSDictionary *before, NSDictionary *full,
                                         NSDictionary *fullAfter, NSDictionary *after) {
    if (!before || !full || !fullAfter || !after) return NO;
    NSArray *keys = @[@"identity", @"type", @"frame", @"id", @"placeholder", @"value", @"truncated",
                      @"enabled", @"selected", @"focused"];
    for (NSArray *pair in @[@[before, after], @[full, fullAfter]]) {
        for (NSString *key in keys) {
            id first = pair[0][key], last = pair[1][key];
            if (!first || !last) return NO;
        }
    }
    for (NSArray *pair in @[@[before, after], @[full, fullAfter]]) {
        for (NSString *key in keys) if (![pair[0][key] isEqual:pair[1][key]]) return YES;
    }
    return NO;
}

static BOOL ViloxValidateEditableIdentities(NSDictionary *before, NSDictionary *after, NSDictionary *visible, NSError **error) {
    if (![before isKindOfClass:NSDictionary.class] || ![after isKindOfClass:NSDictionary.class] ||
        ![visible isKindOfClass:NSDictionary.class]) return ViloxCaptureReject(error, @"XCTest editable identity bookend invalid");
    for (NSDictionary *fields in @[before, after, visible]) {
        for (id identity in fields) {
            id facts = fields[identity];
            if (![identity isKindOfClass:NSString.class] || [identity length] == 0 ||
                ![facts isKindOfClass:NSDictionary.class] || ![identity isEqual:facts[@"identity"]] ||
                ![facts[@"type"] isKindOfClass:NSNumber.class] ||
                !ViloxEditableType([facts[@"type"] unsignedIntegerValue]))
                return ViloxCaptureReject(error, @"XCTest editable identity bookend invalid");
        }
    }
    if (![[NSSet setWithArray:before.allKeys] isEqualToSet:[NSSet setWithArray:after.allKeys]]) {
        if (error) *error = ViloxNativeError(@"XCTest standard editable identities changed", ViloxNativeErrorCodeCaptureChanged);
        return NO;
    }
    NSSet *identities = [NSSet setWithArray:visible.allKeys];
    NSArray *bookends = @[before, after];
    NSArray *emptyStages = @[@"XCTest standard-before snapshot lacks editable descendants", @"XCTest standard-after snapshot lacks editable descendants"];
    NSArray *countStages = @[@"XCTest standard-before editable count differs", @"XCTest standard-after editable count differs"];
    NSArray *identityStages = @[@"XCTest standard-before editable identities differ", @"XCTest standard-after editable identities differ"];
    for (NSUInteger index = 0; index < bookends.count; index++) {
        NSDictionary *fields = bookends[index];
        if (![identities isEqualToSet:[NSSet setWithArray:fields.allKeys]]) {
            if (error) *error = ViloxEventError(fields.count == 0 && identities.count > 0 ? emptyStages[index] :
                fields.count != identities.count ? countStages[index] : identityStages[index]);
            return NO;
        }
    }
    return YES;
}

static NSString *ViloxCanonicalValue(NSDictionary *before, NSDictionary *full, NSDictionary *fullAfter, NSDictionary *after) {
    if (!ViloxSameCapturedElement(before, full) || !ViloxSameCapturedElement(fullAfter, after) ||
        !ViloxSameCompleteEditable(full, fullAfter)) return nil;
    NSString *first = ViloxRawString(before[@"value"]), *value = ViloxRawString(full[@"value"]), *last = ViloxRawString(after[@"value"]);
    if (!first || !value || !last || ![first isEqualToString:last] ||
        ![before[@"truncated"] isEqual:after[@"truncated"]]) return nil;
    if (first.length == 0) {
        if ([before[@"truncated"] boolValue]) return nil;
        // Only the raw standard bookends establish empty. Text equal to the
        // placeholder is still user content when the raw standard value is set.
        return value.length == 0 || [value isEqualToString:full[@"placeholder"]] ? @"" : nil;
    }
    return ViloxValueProjectionMatches(before, value) && ViloxValueProjectionMatches(after, value) ? value : nil;
}

static NSString *ViloxProjectedText(NSDictionary *facts, NSString *canonicalValue) {
    XCUIElementType type = [facts[@"type"] unsignedIntegerValue];
    // Only an editable's confirmed content is text. Other native values (for
    // example a switch's state) must not replace its captured display label.
    return ViloxEditableType(type) ? canonicalValue : facts[@"label"];
}

// Observations and pixel guards currently bind XCUIScreen.mainScreen. A
// foreign display cannot supply points for that viewport or its input record.
// SDK screenWithDisplayID:orError: defines zero as the main-screen identity.
static BOOL ViloxMainScreenCoordinates(id snapshot, NSError **error) {
    XCUIScreen *screen = XCUIScreen.mainScreen;
    if (!ViloxHasTypedGetter(snapshot, @selector(displayID), @encode(NSInteger)) ||
        !ViloxHasTypedGetter(screen, @selector(displayID), @encode(NSInteger)))
        return ViloxCaptureReject(error, @"XCTest coordinate display identity unavailable");
    NSInteger display = [snapshot displayID], main = [(id)screen displayID];
    if (display != 0 && display != main)
        return ViloxCaptureReject(error, @"XCTest coordinate display does not match captured screen");
    return YES;
}

// Snapshot frames and screenshots use user-oriented display coordinates.
// XCTest hitPoint/suggestedHitpoints use event-synthesis coordinates. Use the
// same per-display SDK transforms as XCElementSnapshot.frame and native taps;
// the SDK owns display bounds, scale and all four interface orientations.
static BOOL ViloxCapturePoint(id snapshot, CGPoint eventPoint, CGPoint *point, NSError **error) {
    @try {
        if (!ViloxMainScreenCoordinates(snapshot, error)) return NO;
        SEL selector = @selector(userOrientationTransformedEventSynthesisRect:error:);
        NSMethodSignature *signature = [snapshot methodSignatureForSelector:selector];
        if (![snapshot respondsToSelector:selector] || !signature || signature.numberOfArguments != 4 ||
            strcmp(signature.methodReturnType, @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:2], @encode(CGRect)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:3], @encode(NSError * __autoreleasing *)) != 0 ||
            !isfinite(eventPoint.x) || !isfinite(eventPoint.y)) {
            return ViloxCaptureReject(error, @"XCTest capture coordinate transform unavailable");
        }
        // The SDK transforms both rect endpoints even for a zero-sized rect.
        // Its origin is therefore the exact transformed point in every direction.
        id value = [snapshot userOrientationTransformedEventSynthesisRect:CGRectMake(eventPoint.x, eventPoint.y, 0, 0) error:error];
        if (!value || (error && *error) || !ViloxHasTypedGetter(value, @selector(rect), @encode(CGRect))) {
            if (error && !*error) ViloxCaptureReject(error, @"XCTest capture coordinate transform failed");
            return NO;
        }
        CGRect rect = [value rect];
        if (!isfinite(rect.origin.x) || !isfinite(rect.origin.y) || rect.size.width != 0 || rect.size.height != 0)
            return ViloxCaptureReject(error, @"XCTest capture coordinate transform invalid");
        *point = rect.origin;
        return YES;
    } @catch (NSException *exception) {
        return ViloxCaptureReject(error, @"XCTest capture coordinate transform exception");
    }
}

static BOOL ViloxEventPoint(id snapshot, CGPoint capturePoint, NSInteger orientation, CGPoint *point, NSError **error) {
    @try {
        if (!ViloxMainScreenCoordinates(snapshot, error)) return NO;
        SEL selector = @selector(point:transformedForEventSynthesisFromOrientation:error:);
        NSMethodSignature *signature = [snapshot methodSignatureForSelector:selector];
        if (![snapshot respondsToSelector:selector] || !signature || signature.numberOfArguments != 5 ||
            strcmp(signature.methodReturnType, @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:2], @encode(CGPoint)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:3], @encode(NSInteger)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:4], @encode(NSError * __autoreleasing *)) != 0 ||
            !ViloxHasTypedGetter(snapshot, @selector(interfaceOrientation), @encode(NSInteger)) ||
            orientation < UIInterfaceOrientationPortrait || orientation > UIInterfaceOrientationLandscapeRight ||
            [(id)snapshot interfaceOrientation] != orientation || !isfinite(capturePoint.x) || !isfinite(capturePoint.y)) {
            return ViloxCaptureReject(error, @"XCTest event coordinate transform unavailable or orientation changed");
        }
        id value = [snapshot point:capturePoint transformedForEventSynthesisFromOrientation:orientation error:error];
        if (!value || (error && *error) || !ViloxHasTypedGetter(value, @selector(point), @encode(CGPoint))) {
            if (error && !*error) ViloxCaptureReject(error, @"XCTest event coordinate transform failed");
            return NO;
        }
        *point = [value point];
        if (!isfinite(point->x) || !isfinite(point->y))
            return ViloxCaptureReject(error, @"XCTest event coordinate transform invalid");
        return YES;
    } @catch (NSException *exception) {
        return ViloxCaptureReject(error, @"XCTest event coordinate transform exception");
    }
}

// Freeze SDK-derived points with the frame before reading another AX channel.
static NSArray<NSNumber *> *ViloxCapturedHitPoint(id result, id snapshot, CGRect frame, NSError **error) {
    if (!result) return nil;
    if (!ViloxHasTypedGetter(result, @selector(isHittable), @encode(BOOL)) ||
        !ViloxHasTypedGetter(result, @selector(hitPoint), @encode(CGPoint))) {
        ViloxCaptureReject(error, @"XCTest hit-point result ABI unavailable"); return nil;
    }
    if (![result isHittable]) return nil;
    CGPoint point;
    if (!ViloxCapturePoint(snapshot, [result hitPoint], &point, error)) return nil;
    if (!isfinite(point.x) || !isfinite(point.y) ||
        point.x < CGRectGetMinX(frame) || point.x >= CGRectGetMaxX(frame) ||
        point.y < CGRectGetMinY(frame) || point.y >= CGRectGetMaxY(frame)) {
        ViloxCaptureReject(error, @"XCTest hit-point outside captured target"); return nil;
    }
    return @[@(point.x), @(point.y)];
}

// Freeze SDK-provided logical screen candidates alongside the primary point.
// Unavailable candidates stay unknown without invalidating a proven primary
// point or authorizing a computed replacement or partial candidate list.
static NSArray<NSArray<NSNumber *> *> *ViloxCapturedActivationCandidates(id snapshot, NSError **error) {
    @try {
        if (!ViloxHasTypedGetter(snapshot, @selector(suggestedHitpoints), @encode(id))) {
            ViloxCaptureReject(error, @"XCTest activation candidates ABI unavailable"); return nil;
        }
        NSArray *values = [[snapshot suggestedHitpoints] copy];
        if (![values isKindOfClass:NSArray.class]) {
            ViloxCaptureReject(error, @"XCTest activation candidates unavailable"); return nil;
        }
        NSMutableArray *points = [NSMutableArray new];
        for (id value in values) {
            if (![value isKindOfClass:NSValue.class] || strcmp([value objCType], @encode(CGPoint)) != 0 ||
                !ViloxHasTypedGetter(value, @selector(CGPointValue), @encode(CGPoint))) {
                ViloxCaptureReject(error, @"XCTest activation candidate point unavailable"); return nil;
            }
            CGPoint point;
            if (!ViloxCapturePoint(snapshot, [value CGPointValue], &point, error)) return nil;
            [points addObject:@[@(point.x), @(point.y)]];
        }
        return [points copy];
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest activation candidates exception"); return nil;
    }
}

static id<XCUIElementSnapshot> ViloxSwitchActivationPart(id<XCUIElementSnapshot> snapshot, id source, id app, NSError **error);

// Actionability is optional evidence on a structural observation. Unavailable
// primary points must not become false clickability or invalidate captured
// identity/geometry. Alternative candidates are independently optional.
static NSDictionary *ViloxCapturedActionability(id snapshot, CGRect frame, BOOL enabled, BOOL visible, NSError **error) {
    @try {
        if (!enabled || !visible)
            return @{@"hittable": @NO, @"hitPoint": NSNull.null, @"activationCandidates": @[]};
        if (!ViloxRequires(snapshot, @[@"hitPoint:"])) {
            ViloxCaptureReject(error, @"XCTest visibility actionability primitive unavailable"); return nil;
        }
        id activation = snapshot;
        if ([snapshot elementType] == XCUIElementTypeSwitch) {
            activation = ViloxSwitchActivationPart(snapshot, [(id)snapshot dataSource], [(id)snapshot application], error);
            if (!activation) return nil;
        }
        NSError *nativeError = nil;
        id hit = [activation hitPoint:&nativeError];
        if (!hit || nativeError) {
            ViloxCaptureReject(error, @"XCTest native hit-point read unavailable"); return nil;
        }
        NSArray *point = ViloxCapturedHitPoint(hit, activation, frame, error);
        if (error && *error) return nil;
        // The validated SDK result explicitly reported nonhittable. A missing
        // result or a failed conversion took the unknown path above.
        if (!point)
            return @{@"hittable": @NO, @"hitPoint": NSNull.null, @"activationCandidates": @[]};
        NSError *candidateError = nil;
        NSArray *candidates = ViloxCapturedActivationCandidates(activation, &candidateError);
        return @{@"hittable": @YES, @"hitPoint": point,
                 @"activationCandidates": candidates ?: (id)NSNull.null};
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest visibility hit-point read exception"); return nil;
    }
}

static BOOL ViloxWantsField(NSSet<NSString *> *fields, NSString *name) {
    return fields == nil || [fields containsObject:name];
}

static NSDictionary *ViloxSnapshotFacts(id<XCUIElementSnapshot> snapshot, NSDictionary *visibility, BOOL captureHitPoints, NSSet<NSString *> *fields, NSError **error) {
    NSString *stage = @"XCTest snapshot facts exception";
    @try {
        if (!snapshot) { ViloxCaptureReject(error, @"XCTest snapshot unavailable"); return nil; }
        NSString *identity = ViloxSnapshotIdentity(snapshot);
        if (!identity) { ViloxCaptureReject(error, @"XCTest snapshot native AX identity unavailable"); return nil; }
        CGRect frame = snapshot.frame;
        if (!isfinite(frame.origin.x) || !isfinite(frame.origin.y) || !isfinite(frame.size.width) ||
            !isfinite(frame.size.height) || !isfinite(CGRectGetMaxX(frame)) || !isfinite(CGRectGetMaxY(frame)) ||
            frame.size.width < 0 || frame.size.height < 0) {
            ViloxCaptureReject(error, @"XCTest snapshot geometry invalid"); return nil;
        }
        XCUIElementType type = snapshot.elementType;
        BOOL text = ViloxWantsField(fields, @"text");
        BOOL editableValue = ViloxEditableType(type) && text;
        BOOL needsValue = editableValue || (type == XCUIElementTypeSwitch && ViloxWantsField(fields, @"checked")) || ViloxWantsField(fields, @"placeholder");
        BOOL needsFocus = editableValue || ViloxWantsField(fields, @"focused");
        if ((needsFocus && !ViloxRequires(snapshot, @[@"hasKeyboardFocus"])) ||
            (needsValue && !ViloxRequires(snapshot, @[@"isTruncatedValue"]))) {
            ViloxCaptureReject(error, @"XCTest requested value or focus primitive unavailable"); return nil;
        }
        // Value may resolve the truncated cache and populate placeholder.
        // Reads which do not consume value never fault it through AX.
        id value = needsValue ? snapshot.value : nil;
        if (value && value != NSNull.null && ![value isKindOfClass:NSString.class] && ![value isKindOfClass:NSNumber.class]) {
            ViloxCaptureReject(error, @"XCTest snapshot value type unavailable"); return nil;
        }
        value = [value copy];
        NSString *identifier = ViloxRawString(snapshot.identifier);
        if (!identifier) { ViloxCaptureReject(error, @"XCTest snapshot identifier invalid"); return nil; }
        NSMutableDictionary *facts = [@{@"identity": identity, @"type": @(type), @"id": [identifier copy],
            @"frame": @[@(frame.origin.x), @(frame.origin.y), @(frame.size.width), @(frame.size.height)]} mutableCopy];
        if (text || ViloxWantsField(fields, @"label")) {
            NSString *label = ViloxRawString(snapshot.label);
            if (!label) { ViloxCaptureReject(error, @"XCTest snapshot label invalid"); return nil; }
            facts[@"label"] = [label copy];
        }
        if (needsValue) {
            NSString *placeholder = ViloxRawString(snapshot.placeholderValue);
            if (!placeholder) { ViloxCaptureReject(error, @"XCTest snapshot placeholder invalid"); return nil; }
            facts[@"value"] = value ?: NSNull.null;
            facts[@"placeholder"] = [placeholder copy];
            facts[@"truncated"] = @([(id)snapshot isTruncatedValue]);
        }
        // enabled is part of the shared node's required structural contract.
        // Preserve the actual SDK value even when another scalar was requested.
        BOOL enabled = snapshot.enabled;
        facts[@"enabled"] = @(enabled);
        if (editableValue || ViloxWantsField(fields, @"selected")) facts[@"selected"] = @(snapshot.selected);
        if (needsFocus) facts[@"focused"] = @([(id)snapshot hasKeyboardFocus]);
        if (visibility) {
            if (!ViloxRequires(snapshot, @[@"additionalAttributes"])) {
                ViloxCaptureReject(error, @"XCTest visibility actionability primitive unavailable"); return nil;
            }
            stage = @"XCTest visibility cached attribute exception";
            id visible = [(id)snapshot additionalAttributes][visibility[@"key"]];
            if (![visible isKindOfClass:NSNumber.class] || (![visible isEqualToNumber:@NO] && ![visible isEqualToNumber:@YES])) {
                ViloxCaptureReject(error, @"XCTest visibility cached attribute missing or nonboolean"); return nil;
            }
            facts[@"visible"] = @([visible boolValue]);
            if (captureHitPoints) {
                NSError *hitError = nil;
                NSDictionary *actionability = ViloxCapturedActionability(snapshot, frame, enabled, [visible boolValue], &hitError);
                if (actionability) [facts addEntriesFromDictionary:actionability];
                else NSLog(@"Vilox native diagnostic: XCTest captured hit-point unavailable");
            }
        }
        return [facts copy];
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, stage); return nil;
    }
}

// A value read consumes the bound editor's content and identity. Geometry,
// labels, selection and enabled state belong to interaction admission, and
// reading them here can fault unrelated attributes through AX.
static NSDictionary *ViloxEditableValueFacts(id<XCUIElementSnapshot> snapshot, NSError **error) {
    @try {
        NSString *identity = snapshot ? ViloxSnapshotIdentity(snapshot) : nil;
        XCUIElementType type = snapshot ? snapshot.elementType : XCUIElementTypeAny;
        if (!identity || !ViloxEditableType(type) ||
            !ViloxRequires(snapshot, @[@"isTruncatedValue", @"hasKeyboardFocus"])) {
            ViloxCaptureReject(error, @"XCTest editable value primitive unavailable"); return nil;
        }
        // Reading value may complete the snapshot's placeholder cache.
        id rawValue = snapshot.value;
        if (rawValue && rawValue != NSNull.null && ![rawValue isKindOfClass:NSString.class]) {
            ViloxCaptureReject(error, @"XCTest editable value facts invalid"); return nil;
        }
        id value = [rawValue copy] ?: NSNull.null;
        NSString *identifier = [ViloxRawString(snapshot.identifier) copy];
        NSString *placeholder = [ViloxRawString(snapshot.placeholderValue) copy];
        if (!identifier || !placeholder) {
            ViloxCaptureReject(error, @"XCTest editable value facts invalid"); return nil;
        }
        return @{@"identity": identity, @"type": @(type), @"id": identifier,
                 @"value": value, @"placeholder": placeholder,
                 @"truncated": @([(id)snapshot isTruncatedValue]), @"focused": @([(id)snapshot hasKeyboardFocus])};
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest editable value facts exception"); return nil;
    }
}

// Preserve the complete value already frozen in this capture. Only a truncated
// value needs another read from the captured editable's AX-identity query;
// querying an offscreen element cannot replace its valid captured facts.
static NSDictionary *ViloxCompleteEditableFacts(XCUIElement *target, NSDictionary *expected, BOOL positionBound, NSError **error) {
    if (!expected || !ViloxEditableType([expected[@"type"] unsignedIntegerValue])) {
        ViloxCaptureReject(error, @"XCTest captured editable facts unavailable"); return nil;
    }
    if (![expected[@"truncated"] boolValue]) return expected;
    if (!target || !ViloxRequires(target, @[@"query"])) {
        ViloxCaptureReject(error, @"XCTest captured editable query unavailable"); return nil;
    }
    XCUIElementQuery *query = [target query];
    if (!ViloxRequires(query, @[@"uniqueMatchingSnapshotWithError:"])) {
        ViloxCaptureReject(error, @"XCTest complete editable snapshot primitive unavailable"); return nil;
    }
    NSError *nativeError = nil;
    id<XCUIElementSnapshot> snapshot = [query uniqueMatchingSnapshotWithError:&nativeError];
    NSDictionary *facts = !snapshot ? nil : positionBound ? ViloxSnapshotFacts(snapshot, nil, YES, nil, error) :
        ViloxEditableValueFacts(snapshot, error);
    BOOL sameTarget = positionBound ? ViloxSameCapturedElement(facts, expected) : ViloxSameEditableValueTarget(facts, expected);
    if (!facts || !sameTarget || [facts[@"truncated"] boolValue]) {
        if (error && !*error) *error = ViloxEventError(@"XCTest complete editable identity or value unavailable");
        return nil;
    }
    return facts;
}

static NSDictionary<NSString *, NSNumber *> *ViloxIdentityCounts(NSArray<NSDictionary *> *facts) {
    NSMutableDictionary *counts = [NSMutableDictionary new];
    for (NSDictionary *node in facts) {
        NSString *identity = node[@"identity"];
        counts[identity] = @([counts[identity] unsignedIntegerValue] + 1);
    }
    return [counts copy];
}

// A hierarchy occurrence is a structural position, not a unique AX target.
// XCTest can return independent wrapper snapshots sharing a native AX identity.
// Preserve them all, while rejecting actual object cycles on the current path.
typedef NS_ENUM(NSUInteger, ViloxHierarchyProjection) {
    ViloxHierarchyComplete,
    ViloxHierarchyReadiness,
    ViloxHierarchyEditableBookend,
};

static NSDictionary *ViloxHierarchyFacts(id<XCUIElementSnapshot> snapshot, NSDictionary *visibility,
                                        ViloxHierarchyProjection projection, NSUInteger depth, NSSet<NSString *> *fields, NSError **error) {
    if (projection == ViloxHierarchyEditableBookend && depth > 0) {
        XCUIElementType type = snapshot.elementType;
        if (!ViloxEditableType(type)) {
            NSString *identity = ViloxSnapshotIdentity(snapshot);
            if (!identity) { ViloxCaptureReject(error, @"XCTest snapshot native AX identity unavailable"); return nil; }
            // Standard bookends consume full facts only for the root and
            // editable nodes. Keep every other occurrence for traversal and
            // AX alias counting without faulting unused attributes through AX.
            return @{@"identity": identity, @"type": @(type)};
        }
    }
    return ViloxSnapshotFacts(snapshot, visibility, projection != ViloxHierarchyReadiness, fields, error);
}

static BOOL ViloxMaterializeHierarchy(id<XCUIElementSnapshot> snapshot, NSDictionary *visibility, NSUInteger depth,
                                      ViloxHierarchyProjection projection,
                                      NSMutableArray *facts, NSMutableArray *snapshots, NSMutableArray *children,
                                      NSHashTable *ancestors, NSSet<NSString *> *fields, NSError **error) {
    if (depth >= 100 || facts.count >= 10000) return ViloxCaptureReject(error, @"XCTest snapshot hierarchy exceeds budget");
    if ([ancestors containsObject:snapshot]) return ViloxCaptureReject(error, @"XCTest snapshot hierarchy contains a cycle");
    NSDictionary *node = ViloxHierarchyFacts(snapshot, visibility, projection, depth, fields, error);
    if (!node) return NO;
    [ancestors addObject:snapshot];
    // Read children once, while this channel is being materialized. No lazy
    // children getter is allowed after a later snapshot or the screenshot.
    NSArray *nativeChildren = [snapshot.children copy] ?: @[];
    if (![nativeChildren isKindOfClass:NSArray.class] || nativeChildren.count >= 10000)
        return ViloxCaptureReject(error, @"XCTest snapshot children unavailable or exceed budget");
    NSUInteger index = facts.count;
    [facts addObject:NSNull.null];
    [snapshots addObject:snapshot];
    [children addObject:NSNull.null];
    NSMutableArray *childIndices = [NSMutableArray new], *childIdentities = [NSMutableArray new];
    for (id<XCUIElementSnapshot> child in nativeChildren) {
        NSUInteger childIndex = facts.count;
        [childIndices addObject:@(childIndex)];
        if (!ViloxMaterializeHierarchy(child, visibility, depth + 1, projection, facts, snapshots, children, ancestors, fields, error)) return NO;
        [childIdentities addObject:facts[childIndex][@"identity"]];
    }
    NSMutableDictionary *complete = [node mutableCopy];
    complete[@"children"] = [childIdentities copy];
    NSDictionary *frozen = [complete copy];
    facts[index] = frozen;
    children[index] = [childIndices copy];
    [ancestors removeObject:snapshot];
    return YES;
}

static NSArray<NSDictionary *> *ViloxCaptureFacts(id<XCUIElementSnapshot> root, NSDictionary *visibility,
                                                 ViloxHierarchyProjection projection,
                                                 NSMutableArray *snapshots, NSMutableArray *children,
                                                 NSMutableDictionary *editables, NSSet<NSString *> *fields, NSError **error) {
    @try {
        NSMutableArray *facts = [NSMutableArray new];
        NSHashTable *ancestors = [NSHashTable hashTableWithOptions:NSPointerFunctionsStrongMemory | NSPointerFunctionsObjectPointerPersonality];
        if (!ViloxMaterializeHierarchy(root, visibility, 0, projection, facts, snapshots, children, ancestors, fields, error)) return nil;
        NSDictionary *counts = ViloxIdentityCounts(facts);
        for (NSDictionary *node in facts) {
            if (!ViloxEditableType([node[@"type"] unsignedIntegerValue]) || !ViloxWantsField(fields, @"text")) continue;
            NSString *identity = node[@"identity"];
            // Full-value queries are AX-bound. Never overwrite an editable or
            // choose one occurrence when any node shares its native identity.
            if ([counts[identity] unsignedIntegerValue] != 1) {
                ViloxCaptureReject(error, @"XCTest editable native AX identity is ambiguous"); return nil;
            }
            editables[identity] = node;
        }
        return [facts copy];
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest snapshot hierarchy materialization exception"); return nil;
    }
}

// requestSnapshot sanitizes its transport attributes itself, then marks the
// returned cache using the original logical attributes. Preserve Value here:
// passing only the pre-sanitized TruncatedValue causes nil/empty caches to fault
// again. Truncated values still use XCTest's complete-value getter unchanged.
static NSArray<NSString *> *ViloxHierarchyAttributeNames(Class snapshotClass, NSString *visibilityName, NSError **error) {
    @try {
        for (NSString *name in @[@"sanitizedElementSnapshotHierarchyAttributesForAttributes:isMacOS:",
                                  @"axAttributesForElementSnapshotKeyPaths:isMacOS:"]) {
            SEL selector = NSSelectorFromString(name);
            NSMethodSignature *signature = [snapshotClass methodSignatureForSelector:selector];
            if (![snapshotClass respondsToSelector:selector] || !signature || signature.numberOfArguments != 4 ||
                strcmp(signature.methodReturnType, @encode(id)) != 0 ||
                strcmp([signature getArgumentTypeAtIndex:2], @encode(id)) != 0 ||
                strcmp([signature getArgumentTypeAtIndex:3], @encode(BOOL)) != 0) {
                ViloxCaptureReject(error, @"XCTest hierarchy attribute primitive ABI unavailable"); return nil;
            }
        }
        NSArray *standard = [snapshotClass sanitizedElementSnapshotHierarchyAttributesForAttributes:nil isMacOS:NO];
        if (![standard isKindOfClass:NSArray.class] || standard.count == 0 ||
            ![visibilityName isKindOfClass:NSString.class] || visibilityName.length == 0) {
            ViloxCaptureReject(error, @"XCTest hierarchy standard attributes invalid"); return nil;
        }
        NSMutableSet *names = [NSMutableSet setWithArray:standard];
        for (NSString *keyPath in @[@"value", @"placeholderValue"]) {
            NSSet *mapped = [snapshotClass axAttributesForElementSnapshotKeyPaths:@[keyPath] isMacOS:NO];
            if (![mapped isKindOfClass:NSSet.class] || mapped.count == 0) {
                ViloxCaptureReject(error, @"XCTest hierarchy logical attributes unavailable"); return nil;
            }
            [names unionSet:mapped];
        }
        [names addObject:visibilityName];
        for (id name in names) {
            if (![name isKindOfClass:NSString.class] || [name length] == 0) {
                ViloxCaptureReject(error, @"XCTest hierarchy attribute name invalid"); return nil;
            }
        }
        return [[names allObjects] sortedArrayUsingSelector:@selector(compare:)];
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest hierarchy attribute resolution exception"); return nil;
    }
}

static NSDictionary *ViloxVisibilityAttributes(NSError **error) {
    static NSDictionary *attributes;
    static NSString *failure;
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        NSString *stage = @"XCTest visibility attribute-symbol resolution exception";
        @try {
        // Resolve the native visibility key, rather than guessing a numeric AX
        // attribute or deriving visibility from hit-testing/rectangle overlap.
        void *binary = dlopen([NSBundle bundleForClass:XCTestCase.class].executablePath.UTF8String, RTLD_LAZY);
        if (!binary) { failure = @"XCTest visibility XCTest binary unavailable"; return; }
        void *symbol = binary ? dlsym(binary, "XC_kAXXCAttributeIsVisible") : NULL;
        NSArray<NSNumber *> *(*convert)(id) = binary ? dlsym(binary, "XCAXAccessibilityAttributesForStringAttributes") : NULL;
        Class snapshotClass = NSClassFromString(@"XCElementSnapshot");
        if (!symbol) { failure = @"XCTest visibility attribute symbol unavailable"; return; }
        if (!convert) { failure = @"XCTest visibility key conversion unavailable"; return; }
        NSString *name = *(__unsafe_unretained NSString **)symbol;
        stage = @"XCTest visibility attribute-key conversion exception";
        NSArray *keys = name ? convert(@[name]) : nil;
        stage = @"XCTest visibility standard-attributes resolution exception";
        if (keys.count != 1 || ![keys[0] isKindOfClass:NSNumber.class]) { failure = @"XCTest visibility converted attribute key invalid"; return; }
        NSError *attributeError;
        NSArray *names = ViloxHierarchyAttributeNames(snapshotClass, name, &attributeError);
        if (!names) { failure = attributeError.localizedDescription; return; }
        attributes = @{@"key": keys[0], @"name": name, @"names": names};
        } @catch (NSException *exception) { failure = stage; }
    });
    if (!attributes && error) *error = ViloxEventError(failure ?: @"XCTest visibility attributes unresolved");
    return attributes;
}

static NSDictionary *ViloxCandidateVisibilityAttributes(NSSet<NSString *> *fields, NSDictionary *visibility, NSError **error) {
    @try {
        // These getters are consumed for every occurrence, even in a narrow
        // projection. The SDK mapping retains traits and frame hosting context.
        NSMutableArray<NSString *> *keyPaths = [@[@"elementType", @"identifier", @"frame", @"enabled"] mutableCopy];
        // Text consumes a display label, and editable text additionally
        // consumes value, placeholder, selection and keyboard focus.
        BOOL text = [fields containsObject:@"text"];
        if (text || [fields containsObject:@"label"]) [keyPaths addObject:@"label"];
        if (text || [fields containsObject:@"selected"]) [keyPaths addObject:@"selected"];
        if (text || [fields containsObject:@"focused"]) [keyPaths addObject:@"hasKeyboardFocus"];
        if (text || [fields containsObject:@"checked"] || [fields containsObject:@"placeholder"]) {
            [keyPaths addObjectsFromArray:@[@"value", @"placeholderValue"]];
        }
        Class snapshotClass = NSClassFromString(@"XCElementSnapshot");
        NSMutableSet<NSString *> *names = [NSMutableSet new];
        // ViloxVisibilityAttributes has validated this mapper's ABI. Require
        // every consumed key path to map, rather than causing later AX faults.
        for (NSString *keyPath in keyPaths) {
            NSSet *mapped = [snapshotClass axAttributesForElementSnapshotKeyPaths:@[keyPath] isMacOS:NO];
            if (![mapped isKindOfClass:NSSet.class] || mapped.count == 0) {
                ViloxCaptureReject(error, @"XCTest candidate logical attributes unavailable"); return nil;
            }
            [names unionSet:mapped];
        }
        [names addObject:visibility[@"name"]];
        for (id name in names) {
            if (![name isKindOfClass:NSString.class] || [name length] == 0) {
                ViloxCaptureReject(error, @"XCTest candidate attribute name invalid"); return nil;
            }
        }
        // Let requestSnapshot add its required hierarchy attributes and mark
        // caches from these original names, including logical Value when used.
        NSMutableDictionary *projected = [visibility mutableCopy];
        projected[@"names"] = [[names allObjects] sortedArrayUsingSelector:@selector(compare:)];
        return [projected copy];
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest candidate attribute projection exception"); return nil;
    }
}

// XCUIApplication already exposes its native process root. The SDK's private
// snapshotWithError first resolves the application query, then makes this same
// full standard-attribute request. Root selection is redundant for an explicit
// application; retain the full request and its ordinary timeout controls.
static id<XCUIElementSnapshot> ViloxStandardApplicationSnapshot(XCUIApplication *app, XCUIElementQuery *query, NSError **error) {
    @try {
        Class snapshotClass = NSClassFromString(@"XCElementSnapshot");
        Class timeoutClass = NSClassFromString(@"XCTTimeoutControls");
        SEL mapping = @selector(axAttributesForSnapshotAttributes:isMacOS:);
        NSMethodSignature *mapper = [snapshotClass methodSignatureForSelector:mapping];
        SEL request = @selector(snapshotForElement:attributes:parameters:timeoutControls:error:);
        NSMethodSignature *signature = [query methodSignatureForSelector:request];
        if (!ViloxHasTypedGetter(app, @selector(accessibilityElement), @encode(id)) ||
            !ViloxHasTypedGetter(XCUIElement.class, @selector(standardAttributeNames), @encode(id)) ||
            !ViloxHasTypedGetter(timeoutClass, @selector(standardTimeoutControls), @encode(id)) ||
            ![snapshotClass respondsToSelector:mapping] || !mapper || mapper.numberOfArguments != 4 ||
            strcmp(mapper.methodReturnType, @encode(id)) != 0 ||
            strcmp([mapper getArgumentTypeAtIndex:2], @encode(id)) != 0 ||
            strcmp([mapper getArgumentTypeAtIndex:3], @encode(BOOL)) != 0 ||
            ![query respondsToSelector:request] || !signature || signature.numberOfArguments != 7 ||
            strcmp(signature.methodReturnType, @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:6], @encode(NSError * __autoreleasing *)) != 0) {
            ViloxCaptureReject(error, @"XCTest standard application snapshot ABI unavailable"); return nil;
        }
        for (NSUInteger index = 2; index < 6; index++) {
            if (strcmp([signature getArgumentTypeAtIndex:index], @encode(id)) != 0) {
                ViloxCaptureReject(error, @"XCTest standard application snapshot ABI unavailable"); return nil;
            }
        }
        NSSet<NSString *> *logical = [XCUIElement standardAttributeNames];
        if (![logical isKindOfClass:NSSet.class] || logical.count == 0) {
            ViloxCaptureReject(error, @"XCTest standard application snapshot logical attributes unavailable"); return nil;
        }
        NSSet<NSString *> *attributes = [snapshotClass axAttributesForSnapshotAttributes:logical isMacOS:NO];
        if (![attributes isKindOfClass:NSSet.class] || attributes.count == 0) {
            ViloxCaptureReject(error, @"XCTest standard application snapshot AX attributes unavailable"); return nil;
        }
        id timeoutControls = [timeoutClass standardTimeoutControls];
        if (!timeoutControls) {
            ViloxCaptureReject(error, @"XCTest standard application snapshot timeout controls unavailable"); return nil;
        }
        id rootElement = [(id)app accessibilityElement];
        if (!rootElement) {
            ViloxCaptureReject(error, @"XCTest standard application snapshot process root unavailable"); return nil;
        }
        NSError *nativeError = nil;
        id<XCUIElementSnapshot> snapshot = [query snapshotForElement:rootElement attributes:attributes.allObjects
            parameters:nil timeoutControls:timeoutControls error:&nativeError];
        if (!snapshot) {
            ViloxCaptureReject(error, @"XCTest standard application snapshot unavailable");
            if (error && nativeError) {
                NSError *failure = *error;
                NSMutableDictionary *info = [failure.userInfo mutableCopy];
                info[NSUnderlyingErrorKey] = nativeError;
                *error = [NSError errorWithDomain:failure.domain code:failure.code userInfo:info];
            }
        }
        return snapshot;
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest standard application snapshot exception"); return nil;
    }
}

static NSDictionary *ViloxSampleRootGeometry(id<XCUIElementSnapshot> snapshot, NSInteger orientation,
                                            NSString **identity, NSError **error) {
    NSString *rootIdentity = snapshot ? ViloxSnapshotIdentity(snapshot) : nil;
    if (!rootIdentity) { ViloxCaptureReject(error, @"XCTest sample root native AX identity unavailable"); return nil; }
    CGRect frame = snapshot.frame;
    if (orientation < UIInterfaceOrientationPortrait || orientation > UIInterfaceOrientationLandscapeRight ||
        !isfinite(frame.origin.x) || !isfinite(frame.origin.y) ||
        !isfinite(frame.size.width) || !isfinite(frame.size.height) ||
        !isfinite(CGRectGetMaxX(frame)) || !isfinite(CGRectGetMaxY(frame)) ||
        frame.size.width <= 0 || frame.size.height <= 0) {
        ViloxCaptureReject(error, @"foreground application geometry unavailable"); return nil;
    }
    *identity = rootIdentity;
    return @{@"orientation": @(orientation), @"width": @(frame.size.width),
             @"height": @(frame.size.height), @"foreground": @YES};
}

// A raw AX hierarchy has no attribute source. XCTest's ordinary query attaches
// its current process so activationPoint can fault and transform in the native
// hosting/orientation domain. Keep that same process for both visible bookends.
static id ViloxSnapshotAttributeDataSource(id query, id rootElement, NSError **error) {
    if (!ViloxHasTypedGetter(query, @selector(elementSnapshotAttributeDataSource), @encode(id)) ||
        !ViloxHasTypedGetter(rootElement, @selector(processIdentifier), @encode(int))) {
        ViloxCaptureReject(error, @"XCTest snapshot attribute-source getter ABI unavailable"); return nil;
    }
    id source = [query elementSnapshotAttributeDataSource];
    if (!ViloxHasTypedGetter(source, @selector(processID), @encode(int)) ||
        !ViloxRequires(source, @[@"attributesForElement:attributes:error:", @"parameterizedAttribute:forElement:parameter:error:"])) {
        ViloxCaptureReject(error, @"XCTest snapshot attribute-source primitive unavailable"); return nil;
    }
    int pid = [rootElement processIdentifier];
    if (pid < 1 || [source processID] != pid) {
        ViloxCaptureReject(error, @"XCTest snapshot attribute-source process differs"); return nil;
    }
    return source;
}

static BOOL ViloxAttachSnapshotAttributeDataSource(id snapshot, id rootElement, id source, id app, NSError **error) {
    if (!ViloxHasTypedGetter(snapshot, @selector(rootElement), @encode(id)) || !app)
        return ViloxCaptureReject(error, @"XCTest snapshot attribute-source root getter ABI unavailable");
    // application inherits from parent before consulting the node's own weak
    // ivar. Bind the real hierarchy root, as XCTest's ordinary query does;
    // setting application on a selected descendant cannot change that getter.
    id contextRoot = [snapshot rootElement];
    if (!contextRoot) return ViloxCaptureReject(error, @"XCTest snapshot attribute-source hierarchy root unavailable");
    for (id node in @[snapshot, contextRoot]) {
        if (!ViloxHasTypedGetter(node, @selector(accessibilityElement), @encode(id)) ||
            !ViloxHasTypedGetter(node, @selector(dataSource), @encode(id)) ||
            !ViloxHasTypedGetter(node, @selector(application), @encode(id)))
            return ViloxCaptureReject(error, @"XCTest snapshot attribute-source setter ABI unavailable");
        for (NSString *name in @[@"setDataSource:", @"setApplication:"]) {
            SEL selector = NSSelectorFromString(name);
            NSMethodSignature *setter = [node methodSignatureForSelector:selector];
            if (![node respondsToSelector:selector] || !setter || setter.numberOfArguments != 3 ||
                strcmp(setter.methodReturnType, @encode(void)) != 0 || strcmp([setter getArgumentTypeAtIndex:2], @encode(id)) != 0)
                return ViloxCaptureReject(error, @"XCTest snapshot attribute-source setter ABI unavailable");
        }
    }
    id actual = [snapshot accessibilityElement], contextElement = [contextRoot accessibilityElement];
    if (!ViloxHasTypedGetter(actual, @selector(processIdentifier), @encode(int)) ||
        !ViloxHasTypedGetter(contextElement, @selector(processIdentifier), @encode(int)) ||
        !ViloxHasTypedGetter(source, @selector(processID), @encode(int)) ||
        !ViloxAXIdentity(actual) || !ViloxAXIdentity(contextElement) ||
        ![actual isEqual:rootElement] || [source processID] < 1 ||
        [actual processIdentifier] != [source processID] || [contextElement processIdentifier] != [source processID] ||
        [contextElement originPlatform] != [actual originPlatform])
        return ViloxCaptureReject(error, @"XCTest snapshot attribute-source root differs");
    [contextRoot setDataSource:source];
    [contextRoot setApplication:app];
    // A descendant can cache a direct dataSource. Keep its effective source
    // exact as well; neither weak setter copies or wraps the supplied object.
    if (snapshot != contextRoot) [snapshot setDataSource:source];
    BOOL rootSourceSame = [contextRoot dataSource] == source, rootAppSame = [contextRoot application] == app;
    BOOL snapshotSourceSame = [snapshot dataSource] == source, snapshotAppSame = [snapshot application] == app;
    if (rootSourceSame && rootAppSame && snapshotSourceSame && snapshotAppSame) return YES;
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=attribute_binding rootIsSnapshot=%d rootSourceSame=%d rootAppSame=%d snapshotSourceSame=%d snapshotAppSame=%d",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", snapshot == contextRoot,
        rootSourceSame, rootAppSame, snapshotSourceSame, snapshotAppSame);
    return ViloxCaptureReject(error, @"XCTest snapshot attribute-source attachment unavailable");
}

static UIAccessibilityTraits ViloxIndependentActionTraits(void) {
    UIAccessibilityTraits traits = UIAccessibilityTraitButton | UIAccessibilityTraitLink |
        UIAccessibilityTraitSearchField | UIAccessibilityTraitKeyboardKey | UIAccessibilityTraitTabBar |
        UIAccessibilityTraitPlaysSound | UIAccessibilityTraitStartsMediaSession | UIAccessibilityTraitAdjustable |
        UIAccessibilityTraitAllowsDirectInteraction | UIAccessibilityTraitCausesPageTurn;
    if (@available(iOS 17.0, *)) traits |= UIAccessibilityTraitToggleButton | UIAccessibilityTraitSupportsZoom;
    return traits;
}

// A native compound Switch can expose its label row as a Switch containing
// the actual Switch. Its row midpoint need not activate the nested control.
// Keep the selected row's identity; only a unique, state-consistent Switch
// chain with ordinary presentation text can supply its native touch point.
static id<XCUIElementSnapshot> ViloxSwitchActivationPart(id<XCUIElementSnapshot> snapshot, id source, id app, NSError **error) {
    NSArray *rootChildren = [snapshot.children copy] ?: @[];
    if (![rootChildren isKindOfClass:NSArray.class] || rootChildren.count >= 10000) {
        ViloxCaptureReject(error, @"XCTest Switch children unavailable"); return nil;
    }
    BOOL compound = NO;
    for (id<XCUIElementSnapshot> child in rootChildren)
        if (child.elementType == XCUIElementTypeSwitch) compound = YES;
    if (!compound) return snapshot;
    NSMutableArray *snapshots = [NSMutableArray arrayWithObject:snapshot];
    NSMutableArray<NSNumber *> *parents = [NSMutableArray arrayWithObject:@(-1)];
    NSMutableArray<NSNumber *> *depths = [NSMutableArray arrayWithObject:@0];
    NSMutableArray<NSArray *> *children = [NSMutableArray new];
    NSHashTable *seen = [NSHashTable hashTableWithOptions:NSPointerFunctionsStrongMemory | NSPointerFunctionsObjectPointerPersonality];
    [seen addObject:snapshot];
    NSUInteger switches = 0;
    for (NSUInteger index = 0; index < snapshots.count; index++) {
        id<XCUIElementSnapshot> node = snapshots[index];
        if (node.elementType == XCUIElementTypeSwitch) switches++;
        NSArray *nativeChildren = index == 0 ? rootChildren : [node.children copy] ?: @[];
        if (![nativeChildren isKindOfClass:NSArray.class] || nativeChildren.count >= 10000 ||
            depths[index].unsignedIntegerValue >= 100 || snapshots.count + nativeChildren.count >= 10000) {
            ViloxCaptureReject(error, @"XCTest Switch component hierarchy exceeds budget"); return nil;
        }
        NSMutableArray *indices = [NSMutableArray new];
        for (id<XCUIElementSnapshot> child in nativeChildren) {
            if ([seen containsObject:child]) {
                ViloxCaptureReject(error, @"XCTest Switch component hierarchy repeats a snapshot"); return nil;
            }
            [seen addObject:child];
            [indices addObject:@(snapshots.count)];
            [snapshots addObject:child];
            [parents addObject:@(index)];
            [depths addObject:@(depths[index].unsignedIntegerValue + 1)];
        }
        [children addObject:indices];
    }
    UIAccessibilityTraits actionTraits = ViloxIndependentActionTraits();
    NSMutableSet<NSString *> *identities = [NSMutableSet new];
    NSString *state = nil;
    id<XCUIElementSnapshot> part = nil;
    NSUInteger leaves = 0;
    for (NSUInteger index = 0; index < snapshots.count; index++) {
        id<XCUIElementSnapshot> node = snapshots[index];
        NSString *identity = ViloxSnapshotIdentity(node);
        if (!identity || [identities containsObject:identity] ||
            !ViloxAttachSnapshotAttributeDataSource(node, [(id)node accessibilityElement], source, app, error)) {
            if (error && !*error) ViloxCaptureReject(error, @"XCTest Switch component identity is ambiguous");
            return nil;
        }
        [identities addObject:identity];
        if (node.elementType == XCUIElementTypeSwitch) {
            if ((index > 0 && [(id<XCUIElementSnapshot>)snapshots[parents[index].unsignedIntegerValue] elementType] != XCUIElementTypeSwitch) ||
                !node.enabled || !ViloxHasTypedGetter(node, @selector(isTruncatedValue), @encode(BOOL))) {
                ViloxCaptureReject(error, @"XCTest Switch component chain is not an enabled Switch chain"); return nil;
            }
            id value = node.value;
            if (![value isKindOfClass:NSString.class] || [(id)node isTruncatedValue] ||
                (![(NSString *)value isEqualToString:@"0"] && ![(NSString *)value isEqualToString:@"1"]) ||
                (state && ![state isEqualToString:value])) {
                ViloxCaptureReject(error, @"XCTest Switch component state is unavailable or differs"); return nil;
            }
            state = value;
            NSUInteger childSwitches = 0;
            for (NSNumber *child in children[index])
                if ([(id<XCUIElementSnapshot>)snapshots[child.unsignedIntegerValue] elementType] == XCUIElementTypeSwitch) childSwitches++;
            if (childSwitches > 1) {
                ViloxCaptureReject(error, @"XCTest Switch has independent activation components"); return nil;
            }
            if (childSwitches == 0) { part = node; leaves++; }
        } else {
            if (node.elementType != XCUIElementTypeStaticText ||
                !ViloxHasTypedGetter(node, @selector(traits), @encode(unsigned long long))) {
                ViloxCaptureReject(error, @"XCTest Switch component has an unproven presentation child"); return nil;
            }
            unsigned long long traits = [(id)node traits];
            if ((traits & UIAccessibilityTraitStaticText) == 0 || (traits & actionTraits) != 0) {
                ViloxCaptureReject(error, @"XCTest Switch presentation child has independent action traits"); return nil;
            }
        }
    }
    if (leaves != 1 || !part) {
        ViloxCaptureReject(error, @"XCTest Switch activation component is not unique"); return nil;
    }
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ targetType=%lu partType=%lu switchCount=%lu reason=compound_switch known=1 owned=1",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)snapshot.elementType,
        (unsigned long)part.elementType, (unsigned long)switches);
    return part;
}

static id<XCUIElementSnapshot> ViloxVisibleSnapshot(id rootElement, NSDictionary *attributes, id source, id app, NSUInteger maxDepth, NSError **error) {
    NSString *stage = @"XCTest visibility snapshot client resolution exception";
    @try {
    id client = [(id)XCUIDevice.sharedDevice accessibilityInterface];
    if (!attributes) { ViloxCaptureReject(error, @"XCTest visibility snapshot attributes unavailable"); return nil; }
    if (!ViloxRequires(client, @[@"defaultParameters", @"requestSnapshotForElement:attributes:parameters:error:"])) {
        ViloxCaptureReject(error, @"XCTest visibility snapshot client primitive unavailable"); return nil;
    }
    if (!rootElement) { ViloxCaptureReject(error, @"XCTest visibility snapshot root AX unavailable"); return nil; }
    stage = @"XCTest visibility snapshot default-parameters exception";
    NSDictionary *defaults = [client defaultParameters];
    if (![defaults isKindOfClass:NSDictionary.class]) { ViloxCaptureReject(error, @"XCTest visibility snapshot default parameters invalid"); return nil; }
    NSMutableDictionary *parameters = [defaults mutableCopy];
    parameters[@"maxDepth"] = @(maxDepth); parameters[@"maxChildren"] = @10000; parameters[@"maxArrayCount"] = @10000;
    stage = @"XCTest visibility snapshot request exception";
    NSError *nativeError = nil;
    id result = [client requestSnapshotForElement:rootElement attributes:attributes[@"names"] parameters:parameters error:&nativeError];
    if (!result) { ViloxCaptureReject(error, @"XCTest visibility snapshot request returned nil"); return nil; }
    if (!ViloxRequires(result, @[@"elementType", @"children", @"accessibilityElement"])) {
        @try { result = [result valueForKey:@"_rootElementSnapshot"]; }
        @catch (NSException *exception) { ViloxCaptureReject(error, @"XCTest visibility snapshot wrapper root exception"); return nil; }
        if (!result) { ViloxCaptureReject(error, @"XCTest visibility snapshot wrapper root unavailable"); return nil; }
    }
    return ViloxAttachSnapshotAttributeDataSource(result, rootElement, source, app, error) ? result : nil;
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, stage);
        return nil;
    }
}

// A differing hit is not automatically an occluder: it may be an AX ancestor
// or descendant of a compound control. Prove the relation with one fresh native
// hierarchy and complete identities, without XCTest's fuzzy/frame matching.
typedef struct {
    NSUInteger count;
    NSUInteger targetCount;
    NSUInteger hitCount;
    BOOL targetIsAncestor;
    BOOL hitIsAncestor;
    BOOL targetOwnsPresentationHit;
} ViloxHitTestOwnershipFacts;

// A native hit on a button's presentation text belongs to that AX control when
// the complete, uniquely identified target-to-hit chain has StaticText type
// and trait, with no public independent control/action traits. Ancestry alone
// is insufficient. UIKit traits are a combined mask, so extra metadata does
// not negate StaticText or independently establish another action recipient.
// This is standard AX subtree ownership, not proof about arbitrary App touch
// handlers. Business handling still needs its post-dispatch assertion.
static BOOL ViloxStandardButtonOwnsPresentationHit(id<XCUIElementSnapshot> target, NSArray *descendants) {
    UIAccessibilityTraits actionTraits = ViloxIndependentActionTraits();
    BOOL known = ViloxHasTypedGetter(target, @selector(traits), @encode(unsigned long long));
    unsigned long long targetTraits = known ? [(id)target traits] : 0;
    BOOL targetEnabled = target.enabled;
    BOOL owned = known && target.elementType == XCUIElementTypeButton && targetEnabled &&
        (targetTraits & UIAccessibilityTraitButton) != 0 && descendants.count > 0;
    NSString *reason = !known ? @"target_traits_unavailable" :
        target.elementType != XCUIElementTypeButton ? @"target_not_button" :
        !targetEnabled ? @"target_disabled" :
        (targetTraits & UIAccessibilityTraitButton) == 0 ? @"target_button_trait_missing" :
        descendants.count == 0 ? @"descendant_chain_empty" : @"standard_button_presentation";
    NSMutableArray<NSString *> *types = [NSMutableArray new], *traits = [NSMutableArray new];
    NSMutableArray<NSString *> *additionalTraits = [NSMutableArray new], *actions = [NSMutableArray new];
    for (id<XCUIElementSnapshot> child in descendants) {
        BOOL hasTraits = ViloxHasTypedGetter(child, @selector(traits), @encode(unsigned long long));
        unsigned long long childTraits = hasTraits ? [(id)child traits] : 0;
        [types addObject:[NSString stringWithFormat:@"%lu", (unsigned long)child.elementType]];
        [traits addObject:hasTraits ? [NSString stringWithFormat:@"%llu", childTraits] : @"unknown"];
        [additionalTraits addObject:hasTraits ? [NSString stringWithFormat:@"%llu", childTraits & ~UIAccessibilityTraitStaticText] : @"unknown"];
        [actions addObject:hasTraits ? [NSString stringWithFormat:@"%llu", childTraits & actionTraits] : @"unknown"];
        if (owned) {
            if (!hasTraits) reason = @"descendant_traits_unavailable";
            else if (child.elementType != XCUIElementTypeStaticText) reason = @"descendant_not_static_text";
            else if ((childTraits & UIAccessibilityTraitStaticText) == 0) reason = @"descendant_static_text_trait_missing";
            else if ((childTraits & actionTraits) != 0) reason = @"descendant_action_traits";
        }
        known = known && hasTraits;
        owned = owned && hasTraits && child.elementType == XCUIElementTypeStaticText &&
            (childTraits & UIAccessibilityTraitStaticText) != 0 && (childTraits & actionTraits) == 0;
    }
    // Fixed fields and platform scalar facts only, never AX identities/values.
    // known means readable typed traits. Keep additional bits as native facts
    // without assigning undocumented interaction semantics to them.
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ targetType=%lu targetTraits=%llu targetEnabled=%d chainTypes=%@ chainTraits=%@ chainAdditionalTraits=%@ actionTraitMask=%llu chainActionTraits=%@ reason=%@ known=%d owned=%d",
          NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"",
          (unsigned long)target.elementType, targetTraits, targetEnabled, [types componentsJoinedByString:@","],
          [traits componentsJoinedByString:@","], [additionalTraits componentsJoinedByString:@","], (unsigned long long)actionTraits,
          [actions componentsJoinedByString:@","], reason, known, owned);
    return known && owned;
}

static BOOL ViloxHitTestOwnership(id<XCUIElementSnapshot> snapshot, NSString *target, NSString *hit,
                                  NSMutableArray<NSString *> *path, NSMutableArray *nativePath, NSMutableArray *targetPath, NSMutableArray *hitPath,
                                  NSMutableDictionary<NSString *, NSNumber *> *occurrences, NSMutableSet<NSString *> *targetSubtree,
                                  NSHashTable *ancestors, ViloxHitTestOwnershipFacts *facts, NSError **error) {
    if (path.count >= 100 || facts->count >= 10000 || [ancestors containsObject:snapshot])
        return ViloxCaptureReject(error, @"XCTest hit-test ownership hierarchy exceeds budget or cycles");
    NSString *identity = ViloxSnapshotIdentity(snapshot);
    if (!identity) return ViloxCaptureReject(error, @"XCTest hit-test ownership identity unavailable");
    facts->count += 1;
    occurrences[identity] = @([occurrences[identity] unsignedIntegerValue] + 1);
    if ([identity isEqualToString:target] || [path containsObject:target]) [targetSubtree addObject:identity];
    if ([identity isEqualToString:target]) {
        facts->targetCount += 1;
        [targetPath setArray:nativePath];
        [targetPath addObject:snapshot];
        if ([path containsObject:hit]) facts->hitIsAncestor = YES;
    }
    if ([identity isEqualToString:hit]) {
        facts->hitCount += 1;
        [hitPath setArray:nativePath];
        [hitPath addObject:snapshot];
        NSUInteger owner = [path indexOfObject:target];
        if (owner != NSNotFound) {
            facts->targetIsAncestor = YES;
            NSMutableArray *descendants = [[nativePath subarrayWithRange:NSMakeRange(owner + 1, nativePath.count - owner - 1)] mutableCopy];
            [descendants addObject:snapshot];
            facts->targetOwnsPresentationHit = ViloxStandardButtonOwnsPresentationHit(nativePath[owner], descendants);
        }
    }
    NSArray *children = [snapshot.children copy] ?: @[];
    if (![children isKindOfClass:NSArray.class] || children.count >= 10000)
        return ViloxCaptureReject(error, @"XCTest hit-test ownership children unavailable");
    [ancestors addObject:snapshot];
    [path addObject:identity];
    [nativePath addObject:snapshot];
    for (id<XCUIElementSnapshot> child in children) {
        if (!ViloxHitTestOwnership(child, target, hit, path, nativePath, targetPath, hitPath, occurrences, targetSubtree, ancestors, facts, error)) return NO;
    }
    [nativePath removeLastObject];
    [path removeLastObject];
    [ancestors removeObject:snapshot];
    return YES;
}

// Only an action-root Button in a current native Alert can have this
// Button-shaped activation part. Count components inside the selected action
// branch, not across the Alert's independent Cancel/Confirm actions. Complete
// native parent identity joins an omitted hit; rectangles/names never do.
static BOOL ViloxAlertActionOwnsHit(id<XCUIElementSnapshot> target, id<XCUIElementSnapshot> hitSnapshot,
                                    NSArray *alertPath, NSDictionary *occurrences, id client, id parentKey, NSDictionary *visibility,
                                    id source, id app, NSDictionary *geometry, CGPoint eventPoint, NSError **error) {
    NSString *targetIdentity = ViloxSnapshotIdentity(target), *hitIdentity = ViloxSnapshotIdentity(hitSnapshot);
    id targetElement = [(id)target accessibilityElement], hitElement = [(id)hitSnapshot accessibilityElement];
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=start pathCount=%lu targetType=%lu hitType=%lu identitiesKnown=%d identitiesEqual=%d pathEndsAtTarget=%d",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)alertPath.count,
        (unsigned long)target.elementType, (unsigned long)hitSnapshot.elementType, targetIdentity != nil && hitIdentity != nil,
        [targetIdentity isEqualToString:hitIdentity], [ViloxSnapshotIdentity(alertPath.lastObject) isEqualToString:targetIdentity]);
    if (alertPath.count < 2 || !targetIdentity || !hitIdentity || [targetIdentity isEqualToString:hitIdentity] ||
        ![ViloxSnapshotIdentity(alertPath.lastObject) isEqualToString:targetIdentity])
        return ViloxCaptureReject(error, @"XCTest Alert action path unavailable");
    NSMutableSet *pathIdentities = [NSMutableSet new];
    UIAccessibilityTraits actionTraits = ViloxIndependentActionTraits();
    for (NSUInteger index = 0; index < alertPath.count; index++) {
        id<XCUIElementSnapshot> node = alertPath[index];
        NSString *identity = ViloxSnapshotIdentity(node);
        id element = [(id)node accessibilityElement];
        NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=ancestry index=%lu type=%lu enabled=%d identityKnown=%d occurrences=%lu repeats=%d sourceMatches=%d originMatches=%d",
            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)index,
            (unsigned long)node.elementType, node.enabled, identity != nil, identity ? (unsigned long)[occurrences[identity] unsignedIntegerValue] : 0,
            identity ? [pathIdentities containsObject:identity] : NO, [element processIdentifier] == [source processID],
            [element originPlatform] == [targetElement originPlatform]);
        if (!identity || [pathIdentities containsObject:identity] || [occurrences[identity] unsignedIntegerValue] != 1 ||
            [element processIdentifier] != [source processID] || [element originPlatform] != [targetElement originPlatform])
            return ViloxCaptureReject(error, @"XCTest Alert action ancestry identity unavailable or repeats");
        if (!ViloxAttachSnapshotAttributeDataSource(node, element, source, app, error)) return NO;
        [pathIdentities addObject:identity];
        if (index == 0) {
            if (node.elementType != XCUIElementTypeAlert)
                return ViloxCaptureReject(error, @"XCTest Alert action container differs");
        } else if (index + 1 == alertPath.count) {
            if (node.elementType != XCUIElementTypeButton || !node.enabled)
                return ViloxCaptureReject(error, @"XCTest Alert action selected root is not an enabled Button");
        } else {
            BOOL traitsKnown = ViloxHasTypedGetter(node, @selector(traits), @encode(unsigned long long));
            unsigned long long traits = traitsKnown ? [(id)node traits] : 0;
            NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=ancestor_traits index=%lu traitsKnown=%d traits=%llu actionTraits=%llu",
                NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)index, traitsKnown, traits, traits & actionTraits);
            if ((node.elementType != XCUIElementTypeOther && node.elementType != XCUIElementTypeScrollView) ||
                !node.enabled || !traitsKnown || (traits & actionTraits) != 0)
                return ViloxCaptureReject(error, @"XCTest Alert action root has an independent control ancestor");
        }
    }
    id<XCUIElementSnapshot> alert = alertPath.firstObject;
    id<XCUIElementSnapshot> currentAlert = ViloxVisibleSnapshot([(id)alert accessibilityElement], visibility, source, app, 0, error);
    NSSet *fields = [NSSet setWithObject:@"visible"];
    NSDictionary *alertFacts = currentAlert ? ViloxSnapshotFacts(currentAlert, visibility, NO, fields, error) : nil;
    if (!alertFacts) return NO;
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=container type=%lu enabled=%d visible=%d sameIdentity=%d",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)[alertFacts[@"type"] unsignedIntegerValue],
        [alertFacts[@"enabled"] boolValue], [alertFacts[@"visible"] boolValue], [alertFacts[@"identity"] isEqual:ViloxSnapshotIdentity(alert)]);
    if (![alertFacts[@"identity"] isEqual:ViloxSnapshotIdentity(alert)] ||
        [alertFacts[@"type"] unsignedIntegerValue] != XCUIElementTypeAlert ||
        ![alertFacts[@"enabled"] boolValue] || ![alertFacts[@"visible"] boolValue])
        return ViloxCaptureReject(error, @"XCTest Alert action container is no longer available");
    id<XCUIElementSnapshot> currentTarget = ViloxVisibleSnapshot(targetElement, visibility, source, app, 100, error);
    if (!currentTarget) return NO;
    // Reuse the capture materializer and its depth/node/object-cycle budget.
    // Every subtree separately rejects AX aliases; overlapping reads may only
    // corroborate identical scalar/child facts for the same complete identity.
    NSMutableDictionary<NSString *, NSDictionary *> *nodes = [NSMutableDictionary new];
    NSMutableDictionary<NSString *, NSString *> *parents = [NSMutableDictionary new];
    NSUInteger count = 0;
    double scale = UIScreen.mainScreen.scale;
    double width = [geometry[@"width"] doubleValue], height = [geometry[@"height"] doubleValue];
    double scaleX = llround(width * scale) / width, scaleY = llround(height * scale) / height;
    NSArray *(^pixelFrame)(NSArray *) = ^NSArray *(NSArray *frame) {
        CGRect rect = CGRectMake([frame[0] doubleValue], [frame[1] doubleValue], [frame[2] doubleValue], [frame[3] doubleValue]);
        // Same unclipped outward physical-pixel precision as public bounds.
        return @[@(floor(CGRectGetMinX(rect) * scaleX)), @(floor(CGRectGetMinY(rect) * scaleY)),
                 @(ceil(CGRectGetMaxX(rect) * scaleX)), @(ceil(CGRectGetMaxY(rect) * scaleY))];
    };
    for (id<XCUIElementSnapshot> subtree in @[currentTarget, hitSnapshot]) {
        NSMutableArray *snapshots = [NSMutableArray new], *children = [NSMutableArray new];
        NSArray<NSDictionary *> *facts = ViloxCaptureFacts(subtree, visibility, ViloxHierarchyReadiness,
            snapshots, children, [NSMutableDictionary new], fields, error);
        if (!facts) return NO;
        NSUInteger buttonCount = 0, otherCount = 0, textCount = 0, otherControlCount = 0;
        for (NSDictionary *fact in facts) {
            XCUIElementType type = [fact[@"type"] unsignedIntegerValue];
            if (type == XCUIElementTypeButton) buttonCount++;
            else if (type == XCUIElementTypeOther) otherCount++;
            else if (type == XCUIElementTypeStaticText) textCount++;
            else otherControlCount++;
        }
        NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=subtree isHit=%d nodeCount=%lu buttons=%lu others=%lu staticTexts=%lu otherTypes=%lu",
            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", subtree == hitSnapshot, (unsigned long)facts.count,
            (unsigned long)buttonCount, (unsigned long)otherCount, (unsigned long)textCount, (unsigned long)otherControlCount);
        if (count + facts.count >= 10000) return ViloxCaptureReject(error, @"XCTest Alert action component exceeds budget");
        count += facts.count;
        NSMutableSet *identities = [NSMutableSet new];
        for (NSUInteger index = 0; index < facts.count; index++) {
            NSDictionary *factsNode = facts[index];
            id<XCUIElementSnapshot> node = snapshots[index];
            NSString *identity = factsNode[@"identity"];
            id element = [(id)node accessibilityElement];
            if ([identities containsObject:identity] || [element processIdentifier] != [source processID] ||
                [element originPlatform] != [targetElement originPlatform] ||
                [occurrences[identity] unsignedIntegerValue] > 1 ||
                !ViloxHasTypedGetter(node, @selector(traits), @encode(unsigned long long)))
                return ViloxCaptureReject(error, @"XCTest Alert action component identity or traits unavailable or aliased");
            if (!ViloxAttachSnapshotAttributeDataSource(node, element, source, app, error)) return NO;
            [identities addObject:identity];
            if (subtree == hitSnapshot && [identity isEqualToString:targetIdentity])
                return ViloxCaptureReject(error, @"XCTest Alert action hit subtree cycles through target");
            unsigned long long traits = [(id)node traits];
            XCUIElementType type = node.elementType;
            if (type != [factsNode[@"type"] unsignedIntegerValue])
                return ViloxCaptureReject(error, @"XCTest Alert action component type changed");
            if (type == XCUIElementTypeButton || (type != XCUIElementTypeOther && type != XCUIElementTypeStaticText) || (traits & actionTraits) != 0)
                NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=component isHitSubtree=%d index=%lu type=%lu isTarget=%d isHit=%d enabled=%d visible=%d traits=%llu actionTraits=%llu childCount=%lu",
                    NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", subtree == hitSnapshot, (unsigned long)index,
                    (unsigned long)type, [identity isEqualToString:targetIdentity], [identity isEqualToString:hitIdentity],
                    [factsNode[@"enabled"] boolValue], [factsNode[@"visible"] boolValue], traits, traits & actionTraits,
                    (unsigned long)[factsNode[@"children"] count]);
            if (type == XCUIElementTypeButton) {
                if ((![identity isEqualToString:targetIdentity] && ![identity isEqualToString:hitIdentity]) ||
                    ![factsNode[@"enabled"] boolValue] || ![factsNode[@"visible"] boolValue] ||
                    (traits & UIAccessibilityTraitButton) == 0 || (traits & (actionTraits & ~UIAccessibilityTraitButton)) != 0 ||
                    (traits & UIAccessibilityTraitNotEnabled) != 0)
                    return ViloxCaptureReject(error, @"XCTest Alert action component has an independent or unavailable Button");
            } else if ((type != XCUIElementTypeOther && type != XCUIElementTypeStaticText) ||
                       (type == XCUIElementTypeStaticText && (traits & UIAccessibilityTraitStaticText) == 0) ||
                       (traits & actionTraits) != 0) {
                return ViloxCaptureReject(error, @"XCTest Alert action component has an independent presentation control");
            }
            NSMutableDictionary *frozen = [factsNode mutableCopy];
            frozen[@"frame"] = pixelFrame(factsNode[@"frame"]);
            frozen[@"traits"] = @(traits);
            if (nodes[identity] && ![nodes[identity] isEqualToDictionary:frozen])
                return ViloxCaptureReject(error, @"XCTest Alert action component changed between native reads");
            nodes[identity] = [frozen copy];
            for (NSString *child in factsNode[@"children"]) {
                if (parents[child] && ![parents[child] isEqualToString:identity])
                    return ViloxCaptureReject(error, @"XCTest Alert action component has ambiguous native parents");
                parents[child] = identity;
            }
        }
    }
    NSDictionary *original = ViloxSnapshotFacts(target, nil, NO, fields, error);
    if (!original) return NO;
    for (NSString *key in @[@"identity", @"type", @"id", @"enabled"])
        if (![original[key] isEqual:nodes[targetIdentity][key]])
            return ViloxCaptureReject(error, @"XCTest Alert action selected target changed");
    if (![pixelFrame(original[@"frame"]) isEqual:nodes[targetIdentity][@"frame"]])
        return ViloxCaptureReject(error, @"XCTest Alert action selected target moved");
    NSError *nativeError = nil;
    NSDictionary *parentFacts = [client attributesForElement:hitElement attributes:@[parentKey] error:&nativeError];
    id nativeParent = [parentFacts isKindOfClass:NSDictionary.class] ? parentFacts[parentKey] : nil;
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=parent readSucceeded=%d identityMatches=%d nativeEqual=%d materializedParentKnown=%d materializedParentMatches=%d",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", nativeError == nil && [parentFacts isKindOfClass:NSDictionary.class],
        [ViloxAXIdentity(nativeParent) isEqualToString:targetIdentity], [nativeParent isEqual:targetElement], parents[hitIdentity] != nil,
        [parents[hitIdentity] isEqualToString:targetIdentity]);
    if (nativeError || ![ViloxAXIdentity(nativeParent) isEqualToString:targetIdentity] || ![nativeParent isEqual:targetElement] ||
        (parents[hitIdentity] && ![parents[hitIdentity] isEqualToString:targetIdentity]))
        return ViloxCaptureReject(error, @"XCTest Alert action hit is not a direct native component");
    // Add only the proven orphan edge, or corroborate the same current edge.
    NSMutableDictionary *rootNode = [nodes[targetIdentity] mutableCopy];
    NSMutableArray *rootChildren = [rootNode[@"children"] mutableCopy];
    if (![rootChildren containsObject:hitIdentity]) [rootChildren addObject:hitIdentity];
    rootNode[@"children"] = [rootChildren copy];
    nodes[targetIdentity] = [rootNode copy];
    parents[hitIdentity] = targetIdentity;
    NSMutableArray *pending = [NSMutableArray arrayWithObject:targetIdentity];
    NSMutableSet *seen = [NSMutableSet new];
    NSUInteger buttons = 0, leaves = 0;
    for (NSUInteger index = 0; index < pending.count; index++) {
        NSString *identity = pending[index];
        NSDictionary *node = nodes[identity];
        if (!node || [seen containsObject:identity] || pending.count >= 10000)
            return ViloxCaptureReject(error, @"XCTest Alert action merged component cycles or aliases");
        [seen addObject:identity];
        BOOL buttonChild = NO;
        for (NSString *child in node[@"children"]) {
            if (![parents[child] isEqualToString:identity])
                return ViloxCaptureReject(error, @"XCTest Alert action merged component parent differs");
            if ([nodes[child][@"type"] unsignedIntegerValue] == XCUIElementTypeButton) buttonChild = YES;
            [pending addObject:child];
        }
        if ([node[@"type"] unsignedIntegerValue] == XCUIElementTypeButton) {
            buttons++;
            if (!buttonChild) {
                leaves++;
                if (![identity isEqualToString:hitIdentity])
                    return ViloxCaptureReject(error, @"XCTest Alert action hit is not the activation leaf");
            }
        }
    }
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_shape stage=merged nodeCount=%lu connectedCount=%lu buttons=%lu leaves=%lu",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)nodes.count, (unsigned long)seen.count,
        (unsigned long)buttons, (unsigned long)leaves);
    if (seen.count != nodes.count || buttons != 2 || leaves != 1)
        return ViloxCaptureReject(error, @"XCTest Alert action activation leaf is not unique");
    id latestHit = [client hitTestElement:target withPoint:eventPoint error:&nativeError];
    if (nativeError || ![ViloxAXIdentity(latestHit) isEqualToString:hitIdentity] || ![latestHit isEqual:hitElement])
        return ViloxCaptureReject(error, @"XCTest Alert action activation hit changed");
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=alert_action_component targetType=%lu partType=%lu buttonCount=%lu leafCount=%lu nodeCount=%lu known=1 owned=1",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)target.elementType,
        (unsigned long)hitSnapshot.elementType, (unsigned long)buttons, (unsigned long)leaves, (unsigned long)nodes.count);
    return YES;
}

// Shared exact AX parent primitive. The SDK maps this logical property itself;
// neither activation nor scroll routing uses a private attribute number.
static id ViloxNativeParentKey(id client, NSDictionary **visibility, NSError **error) {
    Class snapshotClass = NSClassFromString(@"XCElementSnapshot");
    SEL selector = @selector(attributesForElement:attributes:error:);
    NSMethodSignature *signature = [client methodSignatureForSelector:selector];
    if (![client respondsToSelector:selector] || !signature || signature.numberOfArguments != 5 ||
        strcmp(signature.methodReturnType, @encode(id)) != 0 ||
        strcmp([signature getArgumentTypeAtIndex:2], @encode(id)) != 0 ||
        strcmp([signature getArgumentTypeAtIndex:3], @encode(id)) != 0 ||
        strcmp([signature getArgumentTypeAtIndex:4], @encode(NSError * __autoreleasing *)) != 0) {
        ViloxCaptureReject(error, @"XCTest orphan hit parent primitive unavailable"); return nil;
    }
    // Also validates the SDK's key-path mapper ABI before using it below.
    *visibility = ViloxVisibilityAttributes(error);
    if (!*visibility) return nil;
    // The current SDK's TreeManagement orphan resolver maps this same logical
    // snapshot property; never hard-code a private AX attribute number.
    NSSet *attributes = [snapshotClass axAttributesForElementSnapshotKeyPaths:@[@"parent"] isMacOS:NO];
    if (![attributes isKindOfClass:NSSet.class] || attributes.count != 1) {
        ViloxCaptureReject(error, @"XCTest orphan hit parent attribute unavailable"); return nil;
    }
    id parentKey = attributes.anyObject;
    if (![parentKey isKindOfClass:NSString.class] || [parentKey length] == 0) {
        ViloxCaptureReject(error, @"XCTest orphan hit parent attribute invalid"); return nil;
    }
    return parentKey;
}

// A completed read with no parent value is distinct from a failed read:
// parentAbsent (optional) reports only the former. Read failures always
// leave it NO and remain unavailable.
static id ViloxNativeParent(id client, id element, id parentKey, BOOL *parentAbsent, NSError **error) {
    NSError *nativeError = nil;
    if (parentAbsent) *parentAbsent = NO;
    NSDictionary *values = [client attributesForElement:element attributes:@[parentKey] error:&nativeError];
    if (nativeError || ![values isKindOfClass:NSDictionary.class]) {
        NSLog(@"Vilox native diagnostic: event=native_parent_read_failed error_present=%d domain=%@ code=%ld non_dictionary=%d",
            nativeError != nil, nativeError.domain ?: @"none", (long)nativeError.code, nativeError == nil);
        ViloxCaptureReject(error, @"XCTest orphan hit parent read unavailable"); return nil;
    }
    id parent = values[parentKey];
    if (!parent) {
        if (parentAbsent) *parentAbsent = YES;
        ViloxCaptureReject(error, @"XCTest orphan hit parent unavailable");
    }
    return parent;
}

// XCTest's hit test can return an AX presentation element omitted from the
// App snapshot's children. Its own orphan-resolution path reads the exact AX
// element's native parent attribute. Recover only that relationship, without
// XCTest's later fuzzy/frame matching or changing the selected control.
static BOOL ViloxControlOwnsRelatedHit(id<XCUIElementSnapshot> target, id<XCUIElementSnapshot> switchPart,
                                      id hit, NSArray *targetPath, NSDictionary *occurrences, BOOL missingHit, id source, id app,
                                      NSDictionary *geometry, CGPoint eventPoint, NSError **error) {
    BOOL compoundSwitch = target.elementType == XCUIElementTypeSwitch && switchPart != nil;
    if (target.elementType != XCUIElementTypeButton && !compoundSwitch) return NO;
    id<XCUIElementSnapshot> anchor = compoundSwitch ? switchPart : target;
    NSString *anchorIdentity = ViloxSnapshotIdentity(anchor);
    id anchorElement = [(id)anchor accessibilityElement];
    if (!anchorIdentity || (compoundSwitch &&
        (anchor.elementType != XCUIElementTypeSwitch || [anchorIdentity isEqualToString:ViloxSnapshotIdentity(target)])))
        return ViloxCaptureReject(error, @"XCTest orphan hit activation component unavailable");
    id client = [(id)XCUIDevice.sharedDevice accessibilityInterface];
    NSDictionary *visibility = nil;
    id parentKey = ViloxNativeParentKey(client, &visibility, error);
    if (!parentKey) return NO;
    NSArray *alertPath = @[];
    if (!compoundSwitch) {
        for (NSUInteger index = targetPath.count; index > 0; index--) {
            if ([(id<XCUIElementSnapshot>)targetPath[index - 1] elementType] == XCUIElementTypeAlert) {
                alertPath = [targetPath subarrayWithRange:NSMakeRange(index - 1, targetPath.count - index + 1)];
                break;
            }
        }
    }
    if (!missingHit && !alertPath.count) return NO;
    NSMutableSet<NSString *> *visited = [NSMutableSet new];
    NSMutableArray *descendants = [NSMutableArray new];
    id current = hit;
    for (NSUInteger depth = 0; depth < 100; depth++) {
        NSString *identity = ViloxAXIdentity(current);
        if (!identity || [current processIdentifier] != [source processID] ||
            [current originPlatform] != [anchorElement originPlatform] || [visited containsObject:identity])
            return ViloxCaptureReject(error, @"XCTest orphan hit parent identity unavailable, cross-process or cycles");
        if ([identity isEqualToString:anchorIdentity] && [current isEqual:anchorElement]) {
            if (!compoundSwitch)
                return ViloxStandardButtonOwnsPresentationHit(target, [[descendants reverseObjectEnumerator] allObjects]);
            // Only the already-proven unique Switch leaf may own neutral
            // implementation nodes. Re-read both exact controls after walking
            // native parents; no row/container ancestry or point proximity can
            // substitute for that part identity and unchanged complete state.
            id<XCUIElementSnapshot> currentPart = ViloxVisibleSnapshot(current, visibility, source, app, 0, error);
            id<XCUIElementSnapshot> currentTarget = currentPart ? ViloxVisibleSnapshot([(id)target accessibilityElement], visibility, source, app, 0, error) : nil;
            if (!currentPart || !currentTarget ||
                ![ViloxSnapshotIdentity(currentPart) isEqualToString:anchorIdentity] ||
                ![ViloxSnapshotIdentity(currentTarget) isEqualToString:ViloxSnapshotIdentity(target)] ||
                currentPart.elementType != XCUIElementTypeSwitch || currentTarget.elementType != XCUIElementTypeSwitch ||
                !currentPart.enabled || !currentTarget.enabled ||
                !CGRectEqualToRect(currentPart.frame, anchor.frame) || !CGRectEqualToRect(currentTarget.frame, target.frame))
                return ViloxCaptureReject(error, @"XCTest orphan hit Switch activation component changed");
            id state = anchor.value;
            for (id<XCUIElementSnapshot> node in @[anchor, target, currentPart, currentTarget]) {
                if (!ViloxHasTypedGetter(node, @selector(isTruncatedValue), @encode(BOOL)) || [(id)node isTruncatedValue] ||
                    ![node.value isKindOfClass:NSString.class] ||
                    (![(NSString *)node.value isEqualToString:@"0"] && ![(NSString *)node.value isEqualToString:@"1"]) ||
                    ![state isEqual:node.value])
                    return ViloxCaptureReject(error, @"XCTest orphan hit Switch activation state changed or unavailable");
            }
            NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=switch_part_parent_chain targetType=%lu partType=%lu depth=%lu known=1 owned=1",
                NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)target.elementType,
                (unsigned long)currentPart.elementType, (unsigned long)depth);
            return descendants.count > 0;
        }
        [visited addObject:identity];
        NSUInteger snapshotDepth = depth == 0 && alertPath.count ? 100 : 0;
        id<XCUIElementSnapshot> snapshot = ViloxVisibleSnapshot(current, visibility, source, app, snapshotDepth, error);
        if (!snapshot || ![ViloxSnapshotIdentity(snapshot) isEqualToString:identity])
            return ViloxCaptureReject(error, @"XCTest orphan hit snapshot identity differs");
        if (depth == 0 && alertPath.count && snapshot.elementType == XCUIElementTypeButton)
            return ViloxAlertActionOwnsHit(target, snapshot, alertPath, occurrences, client, parentKey, visibility,
                source, app, geometry, eventPoint, error);
        if (!missingHit) return NO;
        [descendants addObject:snapshot];
        BOOL traitsKnown = ViloxHasTypedGetter(snapshot, @selector(traits), @encode(unsigned long long));
        unsigned long long traits = traitsKnown ? [(id)snapshot traits] : 0;
        UIAccessibilityTraits actionTraits = ViloxIndependentActionTraits();
        NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=orphan_parent_step targetType=%lu partType=%lu partTraitsKnown=%d partTraits=%llu partActionTraits=%llu partEnabled=%d depth=%lu",
            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)target.elementType,
            (unsigned long)snapshot.elementType, traitsKnown, traits, traits & actionTraits, snapshot.enabled, (unsigned long)depth);
        // Other is admitted only inside a proven unique Switch activation
        // part, with typed traits excluding independent public actions. A
        // Button/other native control never becomes an owned implementation
        // node merely because its native parent eventually reaches the target.
        if (compoundSwitch) {
            if (snapshot.elementType != XCUIElementTypeOther || !traitsKnown || !snapshot.enabled || (traits & actionTraits) != 0)
                return ViloxCaptureReject(error, @"XCTest orphan hit Switch implementation node has unproven activation ownership");
        } else if (snapshot.elementType != XCUIElementTypeStaticText || !traitsKnown) {
            ViloxStandardButtonOwnsPresentationHit(target, [[descendants reverseObjectEnumerator] allObjects]);
            return NO;
        }
        current = ViloxNativeParent(client, current, parentKey, NULL, error);
        if (!current) return NO;
    }
    return ViloxCaptureReject(error, @"XCTest orphan hit parent hierarchy exceeds budget");
}

// A represented daemon hit uses the complete fresh snapshot's actual path.
// Bind both endpoints to their native AX objects before consuming ancestry;
// identity summaries alone cannot establish that this hit belongs to the tree.
static NSNumber *ViloxSnapshotScrollHitOwnsRegion(id target, id hit, id source,
                                                NSArray *targetPath, NSArray *hitPath,
                                                NSDictionary<NSString *, NSNumber *> *occurrences, NSError **error) {
    NSNumber *(^unavailable)(NSString *) = ^NSNumber *(NSString *stage) {
        ViloxCaptureReject(error, stage);
        return nil;
    };
    NSString *targetIdentity = ViloxAXIdentity(target), *hitIdentity = ViloxAXIdentity(hit);
    if (!targetIdentity || !hitIdentity || targetPath.count == 0 || hitPath.count == 0)
        return unavailable(@"XCTest scroll snapshot path unavailable");
    for (NSArray *path in @[targetPath, hitPath]) {
        NSString *endpointIdentity = path == targetPath ? targetIdentity : hitIdentity;
        NSMutableSet<NSString *> *visited = [NSMutableSet new];
        for (NSUInteger index = 0; index < path.count; index++) {
            id element = [(id)path[index] accessibilityElement];
            NSString *identity = ViloxAXIdentity(element);
            if (!identity || [visited containsObject:identity] || [occurrences[identity] unsignedIntegerValue] != 1 ||
                [element processIdentifier] != [source processID] || [element originPlatform] != [target originPlatform])
                return unavailable(@"XCTest scroll snapshot path identity unavailable, aliased, cross-process or cycles");
            BOOL targetIdentityEqual = [identity isEqualToString:targetIdentity];
            BOOL hitIdentityEqual = [identity isEqualToString:hitIdentity];
            if (targetIdentityEqual != [element isEqual:target] || hitIdentityEqual != [element isEqual:hit])
                return unavailable(@"XCTest scroll snapshot path native equality differs");
            if (index + 1 == path.count && ![identity isEqualToString:endpointIdentity])
                return unavailable(@"XCTest scroll snapshot path endpoint differs");
            [visited addObject:identity];
        }
    }
    NSUInteger targetIndex = [hitPath indexOfObjectIdenticalTo:targetPath.lastObject];
    if (targetIndex == NSNotFound) return @NO;
    if (targetIndex + 1 != targetPath.count)
        return unavailable(@"XCTest scroll snapshot target path differs");
    for (NSUInteger index = 0; index < targetPath.count; index++) {
        if (targetPath[index] != hitPath[index])
            return unavailable(@"XCTest scroll snapshot target path differs");
    }
    return @YES;
}

// Only a hit omitted from the complete fresh snapshot needs an AX parent
// query. Materialized nodes must agree with that tree, never override it.
// A unique outside hit is known-other; contradictory or missing facts stay nil.
static NSNumber *ViloxScrollHitOwnsRegion(id target, id hit, id source, id client,
                                     NSDictionary<NSString *, NSNumber *> *occurrences,
                                     NSSet<NSString *> *targetSubtree, NSError **error) {
    NSNumber *(^unavailable)(NSString *) = ^NSNumber *(NSString *stage) {
        ViloxCaptureReject(error, stage);
        return nil;
    };
    id parentKey = nil;
    NSString *targetIdentity = ViloxAXIdentity(target);
    NSMutableSet<NSString *> *visited = [NSMutableSet new];
    BOOL treeInsideSeen = NO;
    id current = hit;
    for (NSUInteger depth = 0; depth < 100; depth++) {
        NSString *identity = ViloxAXIdentity(current);
        BOOL sameProcess = identity && [current processIdentifier] == [source processID];
        BOOL sameOrigin = identity && [current originPlatform] == [target originPlatform];
        BOOL repeats = identity && [visited containsObject:identity];
        NSUInteger count = identity ? [occurrences[identity] unsignedIntegerValue] : 0;
        BOOL inSubtree = identity && [targetSubtree containsObject:identity];
        BOOL identityEqual = identity && [identity isEqualToString:targetIdentity];
        BOOL nativeEqual = identity && [current isEqual:target];
        NSLog(@"Vilox native diagnostic: event=scroll_hit_parent requestId=%@ depth=%lu identity_known=%d same_process=%d same_origin=%d repeats=%d occurrences=%lu in_target_subtree=%d tree_inside_seen=%d target_identity_equal=%d target_native_equal=%d",
            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)depth,
            identity != nil, sameProcess, sameOrigin, repeats, (unsigned long)count, inSubtree, treeInsideSeen, identityEqual, nativeEqual);
        if (!identity || !sameProcess || !sameOrigin || repeats)
            return unavailable(@"XCTest scroll hit parent identity unavailable, cross-process or cycles");
        if (count > 1)
            return unavailable(@"XCTest scroll hit parent identity ambiguous");
        if (identityEqual != nativeEqual)
            return unavailable(@"XCTest scroll hit parent native equality differs");
        if (count == 1 && !inSubtree) {
            if (treeInsideSeen) return unavailable(@"XCTest scroll hit parent conflicts with unique target subtree");
            return @NO;
        }
        if (identityEqual) return @YES;
        if (count == 1) treeInsideSeen = YES;
        [visited addObject:identity];
        if (!parentKey) {
            NSDictionary *visibility = nil;
            parentKey = ViloxNativeParentKey(client, &visibility, error);
            if (!parentKey) return nil;
        }
        current = ViloxNativeParent(client, current, parentKey, NULL, error);
        if (!current) {
            // A hit absent from the fresh App tree (count == 0) whose parent is absent or no longer readable has left the AX hierarchy; a still-present element stays unavailable.
            if (count == 0) {
                if (error) *error = ViloxNativeError(@"XCTest scroll hit element left the fresh hierarchy", ViloxNativeErrorCodeCaptureChanged);
            }
            return nil;
        }
    }
    return unavailable(@"XCTest scroll hit parent hierarchy exceeds budget");
}

static NSString *ViloxAXDigest(NSString *identity) {
    if (!identity) return @"unavailable";
    NSData *bytes = [identity dataUsingEncoding:NSUTF8StringEncoding];
    unsigned char digest[CC_SHA256_DIGEST_LENGTH];
    CC_SHA256(bytes.bytes, (CC_LONG)bytes.length, digest);
    NSMutableString *result = [NSMutableString stringWithCapacity:CC_SHA256_DIGEST_LENGTH * 2];
    for (NSUInteger index = 0; index < CC_SHA256_DIGEST_LENGTH; index++) [result appendFormat:@"%02x", digest[index]];
    return result;
}

// Diagnostic only. Full native identities stay private; retain field equality
// and SHA256 correlation rather than token bytes, labels or AX descriptions.
static void ViloxLogAXEquality(id first, id last, NSString *relation) {
    NSString *firstIdentity = ViloxAXIdentity(first), *lastIdentity = ViloxAXIdentity(last);
    BOOL known = firstIdentity != nil && lastIdentity != nil;
    id firstToken = known ? [first token] : nil, lastToken = known ? [last token] : nil;
    NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=missing_hit_identity relation=%@ known=%d first_digest=%@ last_digest=%@ native_equal=%d reverse_equal=%d encoded_equal=%d pid_equal=%d origin_equal=%d element_hash_equal=%d element_id_equal=%d token_equal=%d first_pid=%d last_pid=%d first_origin=%llu last_origin=%llu",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", relation, known,
        ViloxAXDigest(firstIdentity), ViloxAXDigest(lastIdentity), known && [first isEqual:last], known && [last isEqual:first],
        known && [firstIdentity isEqualToString:lastIdentity], known && [first processIdentifier] == [last processIdentifier],
        known && [first originPlatform] == [last originPlatform], known && [first elementOrHash] == [last elementOrHash],
        known && [first elementID] == [last elementID], known && (firstToken == lastToken || [firstToken isEqual:lastToken]),
        known ? [first processIdentifier] : 0, known ? [last processIdentifier] : 0,
        known ? [first originPlatform] : 0, known ? [last originPlatform] : 0);
}

// Only an already-refused missing hit enters this bounded, read-only parent
// inspection. It cannot change admission or add work to successful hit tests.
static void ViloxLogMissingHitParents(id target, id hit, id part, id source, id app) {
    @try {
        ViloxLogAXEquality(target, hit, @"target_hit");
        if (part) ViloxLogAXEquality(part, hit, @"part_hit");
        id client = [(id)XCUIDevice.sharedDevice accessibilityInterface];
        Class snapshotClass = NSClassFromString(@"XCElementSnapshot");
        NSError *error = nil;
        NSDictionary *visibility = ViloxVisibilityAttributes(&error);
        if (!visibility) return;
        NSSet *attributes = [snapshotClass axAttributesForElementSnapshotKeyPaths:@[@"parent"] isMacOS:NO];
        SEL selector = @selector(attributesForElement:attributes:error:);
        NSMethodSignature *signature = [client methodSignatureForSelector:selector];
        if (attributes.count != 1 || !signature || signature.numberOfArguments != 5 ||
            strcmp(signature.methodReturnType, @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:2], @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:3], @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:4], @encode(NSError * __autoreleasing *)) != 0) return;
        id key = attributes.anyObject, current = hit;
        NSMutableSet *visited = [NSMutableSet new];
        for (NSUInteger depth = 0; depth < 100; depth++) {
            NSString *identity = ViloxAXIdentity(current);
            if (!identity || [visited containsObject:identity] || [current processIdentifier] != [source processID]) {
                NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=missing_hit_parent_stop depth=%lu identity_known=%d cycle=%d source_pid_equal=%d",
                    NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)depth,
                    identity != nil, identity && [visited containsObject:identity], identity && [current processIdentifier] == [source processID]);
                return;
            }
            [visited addObject:identity];
            id<XCUIElementSnapshot> snapshot = ViloxVisibleSnapshot(current, visibility, source, app, 0, &error);
            BOOL bound = snapshot && [ViloxSnapshotIdentity(snapshot) isEqualToString:identity];
            NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=missing_hit_parent depth=%lu digest=%@ pid=%d origin=%llu type_known=%d type=%lu snapshot_bound=%d target_equal=%d part_equal=%d",
                NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)depth,
                ViloxAXDigest(identity), [current processIdentifier], [current originPlatform], snapshot != nil,
                snapshot ? (unsigned long)snapshot.elementType : 0, bound, [current isEqual:target], part && [current isEqual:part]);
            if (!bound || error || [current isEqual:target] || (part && [current isEqual:part]) || snapshot.elementType == XCUIElementTypeApplication) return;
            NSDictionary *values = [client attributesForElement:current attributes:@[key] error:&error];
            if (!values || error || !values[key]) {
                NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=missing_hit_parent_unavailable depth=%lu error=%d parent_present=%d",
                    NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)depth, error != nil, values[key] != nil);
                return;
            }
            current = values[key];
        }
    } @catch (NSException *exception) {
        NSLog(@"Vilox native diagnostic: event=activation_owner_facts requestId=%@ reason=missing_hit_diagnostic_exception",
            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"");
    }
}

typedef NS_ENUM(NSUInteger, ViloxActivationHitTestStage) {
    ViloxActivationGeometry,
    ViloxActivationTarget,
    ViloxActivationPrimitive,
    ViloxActivationHitError,
    ViloxActivationHitIdentity,
    ViloxActivationOwnershipTree,
    ViloxActivationTargetMissing,
    ViloxActivationTargetAlias,
    ViloxActivationHitMissing,
    ViloxActivationHitAlias,
    ViloxActivationHitAncestor,
    ViloxActivationHitDescendant,
    ViloxActivationSwitchPart,
    ViloxActivationGeometryChanged,
    ViloxActivationException,
};

static NSNumber *ViloxActivationHitTestReject(NSError **error, ViloxActivationHitTestStage stage, NSError *nativeFailure) {
    static NSString * const names[] = {@"geometry", @"target", @"primitive", @"hit_error", @"hit_identity", @"ownership_tree",
        @"target_missing", @"target_alias", @"hit_missing", @"hit_alias", @"hit_ancestor", @"hit_descendant", @"switch_part", @"geometry_changed", @"exception"};
    NSString *name = names[stage];
    NSError *failure = nativeFailure.userInfo[ViloxCaptureStageKey] ? nativeFailure : (error ? *error : nil);
    // CaptureReject is the sole producer of this private provenance key. Its
    // finite, fixed stages are safe to correlate; never print an SDK message.
    NSString *reason = [failure.domain isEqualToString:ViloxNativeErrorDomain] &&
        failure.code == ViloxNativeErrorCodeFailure ? failure.userInfo[ViloxCaptureStageKey] : nil;
    BOOL localReason = [reason isKindOfClass:NSString.class];
    NSLog(@"Vilox native diagnostic: event=activation_hit_test requestId=%@ outcome=unknown stage=%@ reason_known=%d reason=%@",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", name, localReason, localReason ? reason : @"unavailable");
    if (error) *error = localReason ? failure : ViloxEventError(@"XCTest activation hit-test facts unavailable");
    return nil;
}

// Diagnose capture invalidation without logging AX identities, application
// strings, field values, or exception descriptions. Every returned stage is
// fixed here; the capture is still rejected in its entirety.
static NSString *ViloxCaptureChange(NSArray<NSDictionary *> *before, NSArray<NSDictionary *> *after,
                                    NSArray *beforeChildren, NSArray *afterChildren) {
    if (!after) return @"XCTest screenshot AX after-snapshot unavailable";
    if (before.count != after.count) return @"XCTest screenshot AX occurrence count changed";
    if (![beforeChildren isEqualToArray:afterChildren]) return @"XCTest screenshot AX hierarchy changed";
    NSArray *groups = @[
        @[@"identity", @"type"], @[@"frame"], @[@"focused"],
        @[@"id", @"label", @"placeholder", @"value", @"truncated"],
        @[@"hittable", @"hitPoint", @"activationCandidates"], @[@"enabled", @"selected"], @[@"visible"], @[@"children"]];
    NSArray *stages = @[
        @"XCTest screenshot AX identity changed", @"XCTest screenshot AX geometry changed",
        @"XCTest screenshot AX focus changed", @"XCTest screenshot AX content changed",
        @"XCTest screenshot AX hitpoint changed", @"XCTest screenshot AX interaction state changed",
        @"XCTest screenshot AX visibility changed", @"XCTest screenshot AX child identities changed"];
    for (NSUInteger index = 0; index < before.count; index++) {
        for (NSUInteger group = 0; group < groups.count; group++) {
            for (NSString *key in groups[group]) {
                id first = before[index][key], last = after[index][key];
                if (first != last && ![first isEqual:last]) return stages[group];
            }
        }
    }
    return @"XCTest screenshot AX bookends changed";
}

// Serialize only facts already frozen by their own snapshot channel. This
// function must not query AX or substitute the other bookend's captured facts.
static NSDictionary *ViloxSerializeCaptureNode(NSDictionary *facts, NSArray *children, NSString *confirmed) {
    NSArray *frame = facts[@"frame"];
    CGRect rect = CGRectMake([frame[0] doubleValue], [frame[1] doubleValue], [frame[2] doubleValue], [frame[3] doubleValue]);
    XCUIElementType type = [facts[@"type"] unsignedIntegerValue];
    id value = facts[@"value"];
    NSString *text = ViloxProjectedText(facts, confirmed);
    NSMutableArray *unavailable = [NSMutableArray new];
    if (!text) { text = @""; [unavailable addObject:@"text"]; }
    NSMutableDictionary *node = [@{@"id": facts[@"id"], @"class": [facts[@"type"] stringValue],
                       @"text": text,
                       @"editable": @(ViloxEditableType(type)), @"childIndices": children,
                       @"bounds": @[@(rect.origin.x), @(rect.origin.y), @(CGRectGetMaxX(rect)), @(CGRectGetMaxY(rect))]} mutableCopy];
    for (NSString *field in @[@"label", @"placeholder", @"selected", @"enabled", @"focused", @"visible"]) {
        if (facts[field] != nil) node[field] = facts[field];
        else [unavailable addObject:field];
    }
    // Structural observations and readiness reads have no hit-point facts.
    // Keep clickability unknown; enabled/visible do not establish a hit point.
    if (facts[@"hittable"] != nil) node[@"clickable"] = facts[@"hittable"];
    else [unavailable addObject:@"clickable"];
    if (unavailable.count > 0) node[@"unavailableFields"] = unavailable;
    // Frozen XCTest container type identifies a scroll surface, not whether
    // this direction has more content. Custom/unknown types stay unclaimed.
    if (type == XCUIElementTypeScrollView || type == XCUIElementTypeTable || type == XCUIElementTypeCollectionView)
        node[@"scrollable"] = @YES;
    if (type == XCUIElementTypeSwitch && [value isKindOfClass:NSString.class] &&
        ([(NSString *)value isEqualToString:@"0"] || [(NSString *)value isEqualToString:@"1"])) {
        node[@"checked"] = @([(NSString *)value isEqualToString:@"1"]);
    }
    if (ViloxEditableType(type)) node[@"inputProtection"] = type == XCUIElementTypeSecureTextField ? @"protected" : @"public";
    NSString *role = ViloxRole(type);
    if (role) node[@"role"] = role;
    return [node copy];
}

// The planner consumes the same pure projection as the returned candidate.
// It receives no AX objects, bindings or permission to dispatch input.
static NSDictionary *ViloxFrozenPlanInput(NSArray<NSDictionary *> *nodes, NSDictionary *geometry) {
    CGFloat scale = UIScreen.mainScreen.scale;
    return @{@"nodes": [nodes copy], @"geometry": geometry,
             @"width": @((NSUInteger)llround([geometry[@"width"] doubleValue] * scale)),
             @"height": @((NSUInteger)llround([geometry[@"height"] doubleValue] * scale))};
}

static NSDictionary *ViloxCandidatePlanInput(NSArray<NSDictionary *> *facts, NSArray *children, NSDictionary *geometry) {
    NSMutableArray *nodes = [NSMutableArray new];
    for (NSUInteger index = 0; index < facts.count; index++)
        [nodes addObject:ViloxSerializeCaptureNode(facts[index], children[index], nil)];
    return ViloxFrozenPlanInput(nodes, geometry);
}

// Preserve each query's complete ordered occurrence list, including aliases
// and unknown matches. Unrelated nodes may move without requiring page idle.
static NSArray *ViloxCandidateQueryFacts(NSArray<NSDictionary *> *facts, NSArray<NSDictionary<NSString *, NSIndexSet *> *> *queries, NSError **error) {
    if (queries.count == 0) { ViloxCaptureReject(error, @"XCTest candidate query plan unavailable"); return nil; }
    NSMutableArray *result = [NSMutableArray new];
    for (NSDictionary<NSString *, NSIndexSet *> *query in queries) {
        NSIndexSet *indices = query[@"matches"], *certain = query[@"certain"];
        if (indices.count && indices.lastIndex >= facts.count) {
            ViloxCaptureReject(error, @"XCTest candidate query plan occurrence invalid"); return nil;
        }
        NSMutableArray *matches = [NSMutableArray new];
        [indices enumerateIndexesUsingBlock:^(NSUInteger index, __unused BOOL *stop) {
            NSMutableDictionary *node = [facts[index] mutableCopy];
            // The selector independently evaluates hierarchy at both bookends.
            // This comparison owns only the selected occurrence's scalar facts.
            [node removeObjectForKey:@"children"];
            [matches addObject:@{@"facts": [node copy], @"certain": @([certain containsIndex:index])}];
        }];
        [result addObject:[matches copy]];
    }
    return [result copy];
}

// These two channels can represent an unchanged native rectangle with a double
// ULP difference. Compare the exact outward physical pixels, never a tolerance.
static BOOL ViloxSameScopedFrame(NSArray *first, NSArray *last, NSDictionary *geometry) {
    if (first.count != 4 || last.count != 4) return NO;
    double width = [geometry[@"width"] doubleValue], height = [geometry[@"height"] doubleValue];
    if (width <= 0 || height <= 0) return NO;
    double scale = UIScreen.mainScreen.scale;
    double scaleX = llround(width * scale) / width, scaleY = llround(height * scale) / height;
    CGRect a = CGRectMake([first[0] doubleValue], [first[1] doubleValue], [first[2] doubleValue], [first[3] doubleValue]);
    CGRect b = CGRectMake([last[0] doubleValue], [last[1] doubleValue], [last[2] doubleValue], [last[3] doubleValue]);
    return floor(CGRectGetMinX(a) * scaleX) == floor(CGRectGetMinX(b) * scaleX) &&
        floor(CGRectGetMinY(a) * scaleY) == floor(CGRectGetMinY(b) * scaleY) &&
        ceil(CGRectGetMaxX(a) * scaleX) == ceil(CGRectGetMaxX(b) * scaleX) &&
        ceil(CGRectGetMaxY(a) * scaleY) == ceil(CGRectGetMaxY(b) * scaleY);
}

static BOOL ViloxScopedFactsEqual(NSDictionary *first, NSDictionary *last, NSDictionary *geometry, BOOL children) {
    NSMutableSet *keys = [NSMutableSet setWithArray:first.allKeys];
    [keys addObjectsFromArray:last.allKeys];
    [keys minusSet:[NSSet setWithArray:@[@"visible", @"hittable", @"hitPoint", @"activationCandidates"]]];
    if (!children) [keys removeObject:@"children"];
    for (NSString *key in keys) {
        if ([key isEqualToString:@"frame"]) {
            if (!ViloxSameScopedFrame(first[key], last[key], geometry)) return NO;
        } else if (first[key] != last[key] && ![first[key] isEqual:last[key]]) return NO;
    }
    return YES;
}

static BOOL ViloxBelowScopedRoot(NSUInteger index, NSUInteger root, NSArray<NSNumber *> *parents) {
    while (index != NSNotFound) {
        if (index == root) return YES;
        index = parents[index].unsignedIntegerValue;
    }
    return NO;
}

// The owning synchronous scroll sample lends one action-local dictionary.
// Record the selected plan before its first V request, including failed reads.
// Unknown sizes have no numeric sample; zero remains an actual observed zero.
static void ViloxRecordScrollReadPlan(NSString *kind, NSString *reason, NSUInteger nodes, NSUInteger needed, NSUInteger roots) {
    NSMutableDictionary *all = NSThread.currentThread.threadDictionary[@"ViloxScrollReadPlans"];
    if (!all) return;
    NSMutableDictionary *plan = all[kind];
    if (!plan) { plan = [NSMutableDictionary new]; all[kind] = plan; }
    plan[@"selectedCount"] = @([plan[@"selectedCount"] unsignedLongLongValue] + 1);
    if ([kind isEqualToString:@"full"]) {
        NSMutableDictionary *reasons = plan[@"reasons"];
        if (!reasons) { reasons = [NSMutableDictionary new]; plan[@"reasons"] = reasons; }
        // Callers supply only fixed local branch tags, never node content.
        reasons[reason] = @([reasons[reason] unsignedLongLongValue] + 1);
    }
    NSArray *names = @[@"nodes", @"needed", @"plannedRoots"];
    NSUInteger values[] = {nodes, needed, roots};
    for (NSUInteger index = 0; index < names.count; index++) {
        if (values[index] == NSNotFound) continue;
        NSMutableDictionary *size = plan[names[index]];
        if (!size) { size = [NSMutableDictionary new]; plan[names[index]] = size; }
        size[@"knownCount"] = @([size[@"knownCount"] unsignedLongLongValue] + 1);
        size[@"total"] = @([size[@"total"] unsignedLongLongValue] + values[index]);
        size[@"max"] = @(MAX([size[@"max"] unsignedLongLongValue], values[index]));
    }
}

// All selection and structural facts come from one complete standard B. The
// result explicitly selects the complete plan before any V request when this
// native domain cannot be represented. A failed scoped request never falls back.
static NSDictionary *ViloxScrollVisibility(XCUIApplication *app, XCUIElementQuery *query,
    NSArray<NSDictionary *> *before, NSArray *beforeSnapshots, NSArray *children, NSDictionary *geometry,
    NSSet<NSString *> *fields, NSDictionary *(^planner)(NSDictionary *, NSError **),
    BOOL (^current)(NSError **), NSError **error) {
    NSDictionary *completePlan = @{@"scope": @"app"};
    NSDictionary *(^complete)(NSString *, NSUInteger) = ^NSDictionary *(NSString *reason, NSUInteger needed) {
        ViloxRecordScrollReadPlan(@"full", reason, before.count, needed, 1);
        return completePlan;
    };
    // Editable values require their original standard B/V/A canonicalization;
    // do not mix a truncated editable channel into a scoped progress read.
    for (NSDictionary *node in before) if (ViloxEditableType([node[@"type"] unsignedIntegerValue])) return complete(@"editable", NSNotFound);
    NSDictionary *counts = ViloxIdentityCounts(before);
    NSDictionary *plan = planner(ViloxCandidatePlanInput(before, children, geometry), error);
    if (!plan) return nil;
    if ([plan[@"scope"] isEqual:@"app"]) return complete(plan[@"reason"], NSNotFound);
    NSNumber *regionValue = plan[@"region"];
    NSIndexSet *predicates = plan[@"predicateMatches"];
    if (![plan[@"scope"] isEqual:@"scroll"] || ![regionValue isKindOfClass:NSNumber.class] ||
        ![predicates isKindOfClass:NSIndexSet.class] || regionValue.unsignedIntegerValue >= before.count ||
        (predicates.count && predicates.lastIndex >= before.count)) {
        ViloxCaptureReject(error, @"XCTest scroll visibility plan invalid"); return nil;
    }
    NSUInteger region = regionValue.unsignedIntegerValue;
    NSMutableArray<NSNumber *> *parents = [NSMutableArray new], *depths = [NSMutableArray new];
    for (NSUInteger index = 0; index < before.count; index++) { [parents addObject:@(NSNotFound)]; [depths addObject:@0]; }
    for (NSUInteger index = 0; index < before.count; index++) {
        for (NSNumber *childValue in children[index]) {
            NSUInteger child = childValue.unsignedIntegerValue;
            if (child <= index || child >= before.count || parents[child].unsignedIntegerValue != NSNotFound) {
                ViloxCaptureReject(error, @"XCTest scroll standard structure invalid"); return nil;
            }
            parents[child] = @(index); depths[child] = @(depths[index].unsignedIntegerValue + 1);
        }
    }
    NSUInteger stemDepth = depths[region].unsignedIntegerValue;
    for (NSUInteger index = predicates.firstIndex; index != NSNotFound; index = [predicates indexGreaterThanIndex:index])
        stemDepth = MAX(stemDepth, depths[index].unsignedIntegerValue);
    // A root region has no smaller visibility domain than the complete App.
    if (stemDepth == 0) return complete(@"root_region", NSNotFound);
    if (stemDepth >= 64) return complete(@"scope_depth_limit", NSNotFound);
    NSMutableIndexSet *needed = [NSMutableIndexSet new];
    NSMutableArray<NSNumber *> *subtrees = [NSMutableArray arrayWithObject:@(region)];
    for (NSUInteger index = 0; index < before.count; index++) {
        if ([before[index][@"type"] unsignedIntegerValue] == XCUIElementTypeKeyboard &&
            !ViloxBelowScopedRoot(index, region, parents)) [subtrees addObject:@(index)];
    }
    for (NSUInteger index = 0; index < before.count; index++) {
        BOOL included = depths[index].unsignedIntegerValue <= stemDepth;
        for (NSNumber *root in subtrees) included |= ViloxBelowScopedRoot(index, root.unsignedIntegerValue, parents);
        if (included || [predicates containsIndex:index]) [needed addIndex:index];
    }
    if (needed.count == before.count) return complete(@"required_all", needed.count);
    // Keep the original complete visibility request's depth domain. Do not
    // claim a complete selected subtree after truncating required descendants.
    for (NSUInteger index = needed.firstIndex; index != NSNotFound; index = [needed indexGreaterThanIndex:index])
        if (depths[index].unsignedIntegerValue >= 64) return complete(@"required_depth_limit", needed.count);
    id rootElement = [(id)beforeSnapshots[0] accessibilityElement];
    if (!ViloxHasTypedGetter(rootElement, @selector(processIdentifier), @encode(int))) return complete(@"source_root_abi", needed.count);
    int rootPID = [rootElement processIdentifier];
    NSMutableArray *elements = [NSMutableArray new];
    for (NSUInteger index = 0; index < before.count; index++) {
        id element = [(id)beforeSnapshots[index] accessibilityElement];
        if (!ViloxHasTypedGetter(element, @selector(processIdentifier), @encode(int)) ||
            [element processIdentifier] != rootPID || ![ViloxAXIdentity(element) isEqual:before[index][@"identity"]]) return complete(@"source_identity_or_domain", needed.count);
        [elements addObject:element];
    }
    // One shallow App stem supplies every ancestor and context peer. The full
    // selected subtree is independent, as are keyboards outside that region.
    NSMutableArray *roots = [NSMutableArray arrayWithObject:@{@"index": @0, @"depth": @(stemDepth)}];
    for (NSNumber *index in subtrees) [roots addObject:@{@"index": index, @"depth": @(64 - depths[index.unsignedIntegerValue].unsignedIntegerValue)}];
    for (NSUInteger index = predicates.firstIndex; index != NSNotFound; index = [predicates indexGreaterThanIndex:index]) {
        BOOL covered = depths[index].unsignedIntegerValue <= stemDepth;
        for (NSNumber *subtree in subtrees) covered |= ViloxBelowScopedRoot(index, subtree.unsignedIntegerValue, parents);
        if (!covered) [roots addObject:@{@"index": @(index), @"depth": @0}];
    }
    // App is the explicit native process root, not an AX query selected by
    // identity. Every independently requested subtree must identify one B
    // occurrence; unrelated wrappers elsewhere may share their own AX IDs.
    for (NSDictionary *read in roots) {
        NSUInteger index = [read[@"index"] unsignedIntegerValue];
        if (index != 0 && [counts[before[index][@"identity"]] unsignedIntegerValue] != 1)
            return complete(@"requested_root_alias", needed.count);
    }
    ViloxRecordScrollReadPlan(@"scoped", nil, before.count, needed.count, roots.count);
    id source = ViloxSnapshotAttributeDataSource(query, rootElement, error);
    NSDictionary *visibility = source ? ViloxVisibilityAttributes(error) : nil;
    visibility = visibility ? ViloxCandidateVisibilityAttributes(fields, visibility, error) : nil;
    if (!visibility) return nil;
    NSMutableArray *merged = [before mutableCopy], *snapshots = [beforeSnapshots mutableCopy];
    NSMutableIndexSet *observed = [NSMutableIndexSet new];
    for (NSDictionary *read in roots) {
        if (current && !current(error)) return nil;
        NSUInteger index = [read[@"index"] unsignedIntegerValue], depth = [read[@"depth"] unsignedIntegerValue];
        id<XCUIElementSnapshot> root = ViloxVisibleSnapshot(elements[index], visibility, source, app, depth, error);
        NSMutableArray *parts = [NSMutableArray new], *partChildren = [NSMutableArray new];
        NSArray *facts = root ? ViloxCaptureFacts(root, visibility, ViloxHierarchyReadiness, parts, partChildren,
            [NSMutableDictionary new], fields, error) : nil;
        if (!facts) return nil;
        if (![facts[0][@"identity"] isEqual:before[index][@"identity"]]) {
            if (error) *error = ViloxNativeError(@"XCTest scroll visibility root changed", ViloxNativeErrorCodeCaptureChanged);
            return nil;
        }
        // Match occurrences by the selected root's ordered structural path.
        // Native identity alone cannot distinguish real wrapper aliases.
        NSMutableArray<NSArray<NSNumber *> *> *pairs = [NSMutableArray arrayWithObject:@[@0, @(index)]];
        for (NSUInteger cursor = 0; cursor < pairs.count; cursor++) {
            NSUInteger part = pairs[cursor][0].unsignedIntegerValue;
            NSUInteger target = pairs[cursor][1].unsignedIntegerValue;
            NSDictionary *node = facts[part], *expected = before[target];
            if (![node[@"identity"] isEqual:expected[@"identity"]] || ![node[@"type"] isEqual:expected[@"type"]]) {
                if (error) *error = ViloxNativeError(@"XCTest scroll visibility occurrence changed", ViloxNativeErrorCodeCaptureChanged);
                return nil;
            }
            // Stem leaves can have deliberately truncated children. If V
            // actually returns children, their entire ordered sequence must
            // agree before any descendant occurrence is paired or published.
            BOOL fullChildren = index != 0 || depths[target].unsignedIntegerValue < stemDepth;
            NSArray<NSNumber *> *actualChildren = partChildren[part], *expectedChildren = children[target];
            if (fullChildren || actualChildren.count != 0) {
                if (actualChildren.count != expectedChildren.count || ![node[@"children"] isEqual:expected[@"children"]]) {
                    if (error) *error = ViloxNativeError(@"XCTest scroll visibility child occurrences changed", ViloxNativeErrorCodeCaptureChanged);
                    return nil;
                }
                for (NSUInteger child = 0; child < actualChildren.count; child++)
                    [pairs addObject:@[actualChildren[child], expectedChildren[child]]];
            }
            if (![needed containsIndex:target]) continue;
            if (!ViloxScopedFactsEqual(before[target], node, geometry, fullChildren) ||
                ([observed containsIndex:target] && ![merged[target][@"visible"] isEqual:node[@"visible"]])) {
                if (error) *error = ViloxNativeError(@"XCTest scroll visibility facts changed", ViloxNativeErrorCodeCaptureChanged);
                return nil;
            }
            NSMutableDictionary *combined = [node mutableCopy];
            combined[@"children"] = before[target][@"children"];
            merged[target] = [combined copy]; snapshots[target] = parts[part];
            [observed addIndex:target];
        }
    }
    if (![observed isEqual:needed]) {
        if (error) *error = ViloxNativeError(@"XCTest scroll visibility domain changed", ViloxNativeErrorCodeCaptureChanged);
        return nil;
    }
    NSLog(@"Vilox native diagnostic: event=scroll_visibility_plan requestId=%@ scope=scroll node_count=%lu visible_count=%lu roots=%lu stem_depth=%lu",
        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", (unsigned long)before.count,
        (unsigned long)needed.count, (unsigned long)roots.count, (unsigned long)stemDepth);
    return @{@"scope": @"scroll", @"facts": [merged copy], @"snapshots": [snapshots copy], @"before": before,
        @"children": children, @"plan": plan, @"needed": needed, @"source": source};
}

static BOOL ViloxScrollVisibilityBookend(NSDictionary *scoped, NSArray *after, NSArray *children,
    NSDictionary *geometry, NSDictionary *(^planner)(NSDictionary *, NSError **), NSError **error) {
    NSArray *before = scoped[@"before"];
    if (before.count != after.count || ![scoped[@"children"] isEqual:children]) {
        if (error) *error = ViloxNativeError(@"XCTest scroll query structure changed", ViloxNativeErrorCodeCaptureChanged);
        return NO;
    }
    NSDictionary *plan = planner(ViloxCandidatePlanInput(after, children, geometry), error);
    if (!plan) return NO;
    if (![scoped[@"plan"] isEqual:plan]) {
        if (error) *error = ViloxNativeError(@"XCTest scroll query occurrences changed", ViloxNativeErrorCodeCaptureChanged);
        return NO;
    }
    NSIndexSet *needed = scoped[@"needed"];
    for (NSUInteger index = 0; index < before.count; index++) {
        for (NSString *key in @[@"identity", @"type", @"id", @"children"]) {
            if (![before[index][key] isEqual:after[index][key]]) {
                if (error) *error = ViloxNativeError(@"XCTest scroll standard structure changed", ViloxNativeErrorCodeCaptureChanged);
                return NO;
            }
        }
        if ([needed containsIndex:index] && !ViloxScopedFactsEqual(before[index], after[index], geometry, YES)) {
            if (error) *error = ViloxNativeError(@"XCTest scroll standard facts changed", ViloxNativeErrorCodeCaptureChanged);
            return NO;
        }
    }
    return YES;
}

// Both bookends inspect the retained target. A changed target can be sampled
// again before any record; an unreadable snapshot supplies no such evidence.
static BOOL ViloxValidateScrollTarget(id<XCUIElementSnapshot> target,
                                      NSString *expectedIdentity, CGRect expectedFrame, CGPoint point,
                                      XCUIElementType expectedType, NSString *phase, NSError **error) {
    NSString *requestId = NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"";
    NSString *identity = ViloxSnapshotIdentity(target);
    CGRect actualFrame = target.frame;
    XCUIElementType type = target.elementType;
    BOOL enabled = target.enabled;
    BOOL identityEqual = identity && [identity isEqualToString:expectedIdentity];
    BOOL typeAllowed = type == XCUIElementTypeScrollView || type == XCUIElementTypeTable || type == XCUIElementTypeCollectionView;
    BOOL typeEqual = expectedType == XCUIElementTypeAny || type == expectedType;
    BOOL finite = isfinite(actualFrame.origin.x) && isfinite(actualFrame.origin.y) &&
        isfinite(actualFrame.size.width) && isfinite(actualFrame.size.height) &&
        actualFrame.size.width >= 0 && actualFrame.size.height >= 0;
    BOOL frameEqual = finite && CGRectEqualToRect(actualFrame, expectedFrame);
    BOOL pointContained = finite && CGRectContainsPoint(actualFrame, point);
    NSString *stage = nil;
    ViloxNativeErrorCode code = ViloxNativeErrorCodeCaptureChanged;
    if (!identity) { stage = @"identity_unavailable"; code = ViloxNativeErrorCodeFailure; }
    else if (!identityEqual) stage = @"identity_changed";
    else if (!finite) { stage = @"frame_unavailable"; code = ViloxNativeErrorCodeFailure; }
    else if (type == XCUIElementTypeAny) { stage = @"type_unavailable"; code = ViloxNativeErrorCodeFailure; }
    else if (!typeAllowed || !typeEqual) stage = @"type_changed";
    else if (!enabled) stage = @"enabled_changed";
    else if (!frameEqual) stage = @"frame_changed";
    else if (!pointContained) { stage = @"point_outside"; code = ViloxNativeErrorCodeFailure; }
    if (!stage) return YES;
    // Only public geometry and comparison results leave this guard. Never log
    // AX identities, element content, SDK errors or exception descriptions.
    NSLog(@"Vilox native diagnostic: event=scroll_hit_guard requestId=%@ phase=%@ stage=%@ snapshot_present=1 identity_equal=%d type=%lu expected_type=%lu type_allowed=%d type_equal=%d enabled=%d frame_finite=%d frame_equal=%d point_contained=%d actual_frame=[%.17g,%.17g,%.17g,%.17g] expected_frame=[%.17g,%.17g,%.17g,%.17g]",
        requestId, phase, stage, identityEqual, (unsigned long)type, (unsigned long)expectedType,
        typeAllowed, typeEqual, enabled, finite, frameEqual, pointContained,
        actualFrame.origin.x, actualFrame.origin.y, actualFrame.size.width, actualFrame.size.height,
        expectedFrame.origin.x, expectedFrame.origin.y, expectedFrame.size.width, expectedFrame.size.height);
    if (error) *error = ViloxNativeError(@"XCTest scroll target guard rejected", code);
    return NO;
}


// The retained query resolves AX identity only. Its ordinary snapshot and the
// explicit visibility snapshot can represent the same geometry with different
// floating-point coordinates. Read both scroll bookends through the same
// visibility channel that supplies targetState's original nativeFrame.
static id<XCUIElementSnapshot> ViloxVisibleScrollTarget(XCUIElement *element, XCUIApplication *app,
                                                       NSString *expectedIdentity, NSString *phase,
                                                       id __strong *attributeSource, NSError **error) {
    NSError *bindingError = nil;
    id<XCUIElementSnapshot> bound = [element snapshotWithError:&bindingError];
    NSString *requestId = NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"";
    if (!bound || bindingError) {
        BOOL bindingGone = !bound && [bindingError.domain isEqualToString:@"com.apple.dt.xctest.ui-testing.error"] && bindingError.code == 10008;
        NSLog(@"Vilox native diagnostic: event=scroll_hit_guard requestId=%@ phase=%@ stage=%@ snapshot_present=%d identity_equal=unknown",
            requestId, phase, bindingGone ? @"binding_changed" : @"binding_unavailable", bound != nil);
        if (error) *error = ViloxNativeError(bindingGone ? @"XCTest scroll target binding changed" : @"XCTest scroll target binding unavailable",
            bindingGone ? ViloxNativeErrorCodeCaptureChanged : ViloxNativeErrorCodeFailure);
        return nil;
    }
    NSString *identity = ViloxSnapshotIdentity(bound);
    BOOL identityEqual = identity && [identity isEqualToString:expectedIdentity];
    if (!identityEqual) {
        NSLog(@"Vilox native diagnostic: event=scroll_hit_guard requestId=%@ phase=%@ stage=%@ snapshot_present=1 identity_equal=0",
            requestId, phase, identity ? @"binding_identity_changed" : @"binding_identity_unavailable");
        if (error) *error = ViloxNativeError(identity ? @"XCTest scroll target binding changed" : @"XCTest scroll target identity unavailable",
            identity ? ViloxNativeErrorCodeCaptureChanged : ViloxNativeErrorCodeFailure);
        return nil;
    }
    id nativeElement = [(id)bound accessibilityElement];
    id source = ViloxSnapshotAttributeDataSource([element query], nativeElement, error);
    NSDictionary *visibility = source ? ViloxVisibilityAttributes(error) : nil;
    id<XCUIElementSnapshot> target = visibility ? ViloxVisibleSnapshot(nativeElement, visibility, source, app, 0, error) : nil;
    // Snapshot dataSource is weak. The caller retains this exact source for
    // validation, coordinate conversion and daemon hit testing of the snapshot.
    if (target) *attributeSource = source;
    return target;
}

@implementation ViloxNativeEvents
+ (NSNumber *)waitForQuiescenceForApplication:(XCUIApplication *)app timeout:(NSTimeInterval)timeout error:(NSError **)error {
    uint64_t started = mach_absolute_time();
    NSString *requestId = NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"";
    @try {
        if (!NSThread.isMainThread || !ViloxRequires(app, @[@"applicationImpl"])) {
            if (error) *error = ViloxEventError(@"XCTest quiescence application interface unavailable");
            return nil;
        }
        if (!ViloxHasTypedGetter(app, @selector(isIdleAnimationWaitEnabled), @encode(BOOL))) {
            if (error) *error = ViloxEventError(@"XCTest quiescence animation policy unavailable");
            return nil;
        }
        // Match XCUIApplication's own quiescence policy on this App instance.
        BOOL waitAnimations = [(id)app isIdleAnimationWaitEnabled];
        id implementation = [app applicationImpl];
        id process = ViloxRequires(implementation, @[@"currentProcess"]) ? [implementation currentProcess] : nil;
        if (!ViloxRequires(process, @[@"waitForQuiescenceIncludingAnimationsIdle:isPreEvent:",
                                      @"eventLoopHasIdled", @"animationsHaveFinished", @"isQuiescent"])) {
            if (error) *error = ViloxEventError(@"XCTest quiescence process interface unavailable");
            return nil;
        }
        double (*getTimeout)(void) = dlsym(RTLD_DEFAULT, "_XCTApplicationStateTimeout");
        void (*setTimeout)(double) = dlsym(RTLD_DEFAULT, "_XCTSetApplicationStateTimeout");
        if (!getTimeout || !setTimeout) {
            if (error) *error = ViloxEventError(@"XCTest quiescence timeout interface unavailable");
            return nil;
        }
        NSLog(@"Vilox native diagnostic: event=quiescence_begin requestId=%@ budget_ms=%.3f waitAnimations=%d", requestId, timeout * 1000, waitAnimations);
        // One XCTest lane owns this SDK call. Restore its process-wide setting
        // even if XCTest raises; the action owns the original absolute deadline.
        double previous = getTimeout();
        @try {
            setTimeout(timeout);
            [process waitForQuiescenceIncludingAnimationsIdle:waitAnimations isPreEvent:NO];
        } @finally {
            setTimeout(previous);
        }
        BOOL quiescent = [process isQuiescent];
        NSLog(@"Vilox native diagnostic: event=quiescence_end requestId=%@ duration_ms=%.3f waitAnimations=%d event_loop_idle=%d animations_finished=%d quiescent=%d",
            requestId, ViloxCaptureMilliseconds(started, mach_absolute_time()), waitAnimations,
            [process eventLoopHasIdled], [process animationsHaveFinished], quiescent);
        // XCTest can continue after a monitor error. This flag is an SDK
        // diagnostic, never proof of hit delivery or application-side success.
        return @(quiescent);
    } @catch (__unused NSException *exception) {
        NSLog(@"Vilox native diagnostic: event=quiescence_exception requestId=%@ duration_ms=%.3f",
            requestId, ViloxCaptureMilliseconds(started, mach_absolute_time()));
        if (error) *error = ViloxEventError(@"XCTest quiescence wait raised an exception");
        return nil;
    }
}

+ (NSNumber *)foregroundForApplication:(XCUIApplication *)app error:(NSError **)error {
    @try {
        XCUIApplicationState state = app.state;
        if (state == XCUIApplicationStateUnknown) {
            if (error) *error = ViloxEventError(@"XCTest application state unavailable");
            return nil;
        }
        return @(state == XCUIApplicationStateRunningForeground);
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest application state unavailable");
        return nil;
    }
}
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
        BOOL foreground = app.state == XCUIApplicationStateRunningForeground;
        return @{@"orientation": @(orientation), @"width": @(frame.size.width), @"height": @(frame.size.height),
                 @"foreground": @(foreground)};
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest geometry exception");
        return nil;
    }
}
+ (NSDictionary *)screenshotForApplication:(XCUIApplication *)app error:(NSError **)error {
    @try {
        NSDictionary *before = [self geometryForApplication:app error:error];
        if (!before || ![before[@"foreground"] boolValue]) {
            if (error && !*error) *error = ViloxEventError(@"Visual guard application is not foreground");
            return nil;
        }
        // Use the same physical screen coordinate space as capture, without
        // cropping status bars/windows or publishing another AX observation.
        XCUIScreenshot *shot = XCUIScreen.mainScreen.screenshot;
        CGImageRef pixels = shot.image.CGImage;
        size_t width = pixels ? CGImageGetWidth(pixels) : 0;
        size_t height = pixels ? CGImageGetHeight(pixels) : 0;
        if (width == 0 || height == 0 || width > 40000000 / height) {
            if (error) *error = ViloxEventError(@"Visual guard screenshot geometry unavailable or outside budget");
            return nil;
        }
        NSData *png = shot.PNGRepresentation;
        if (png.length == 0 || png.length > 32 * 1024 * 1024) {
            if (error) *error = ViloxEventError(@"Visual guard screenshot unavailable or outside budget");
            return nil;
        }
        NSDictionary *after = [self geometryForApplication:app error:error];
        if (!after || ![before isEqualToDictionary:after]) {
            if (error && !*error) *error = ViloxEventError(@"Visual guard application or orientation changed");
            return nil;
        }
        return @{@"geometry": before, @"png": png, @"width": @(width), @"height": @(height)};
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"Visual guard screenshot exception");
        return nil;
    }
}
+ (NSDictionary *)candidateForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error {
    return [self sampleForApplication:app fields:fields bindTargets:NO matchingIndices:nil bindingIndices:nil visibilityPlan:nil current:nil error:error];
}
+ (NSDictionary *)candidateForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields
                         matchingIndices:(NSArray<NSDictionary<NSString *, NSIndexSet *> *> *(^)(NSDictionary *, NSError **))matchingIndices
                                 current:(BOOL (^)(NSError **))current error:(NSError **)error {
    return [self sampleForApplication:app fields:fields bindTargets:NO matchingIndices:matchingIndices bindingIndices:nil visibilityPlan:nil current:current error:error];
}
+ (NSDictionary *)actionSampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error {
    return [self sampleForApplication:app fields:fields bindTargets:YES matchingIndices:nil bindingIndices:nil visibilityPlan:nil current:nil error:error];
}
+ (NSDictionary *)actionSampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields
                             bindingIndices:(NSIndexSet *(^)(NSDictionary *, NSError **))bindingIndices
                                    current:(BOOL (^)(NSError **))current error:(NSError **)error {
    return [self sampleForApplication:app fields:fields bindTargets:YES matchingIndices:nil bindingIndices:bindingIndices visibilityPlan:nil current:current error:error];
}
+ (NSDictionary *)actionSampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields
                             bindingIndices:(NSIndexSet *(^)(NSDictionary *, NSError **))bindingIndices
                             visibilityPlan:(NSDictionary *(^)(NSDictionary *, NSError **))visibilityPlan
                                    current:(BOOL (^)(NSError **))current error:(NSError **)error {
    return [self sampleForApplication:app fields:fields bindTargets:YES matchingIndices:nil bindingIndices:bindingIndices visibilityPlan:visibilityPlan current:current error:error];
}
// Selection consumes only the requested facts. AX bindings retain this exact
// hierarchy; action admission reads a hit point only for each selected target.
+ (NSDictionary *)sampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields bindTargets:(BOOL)bindTargets
                      matchingIndices:(NSArray<NSDictionary<NSString *, NSIndexSet *> *> *(^)(NSDictionary *, NSError **))matchingIndices
                       bindingIndices:(NSIndexSet *(^)(NSDictionary *, NSError **))bindingIndices
                       visibilityPlan:(NSDictionary *(^)(NSDictionary *, NSError **))visibilityPlan
                              current:(BOOL (^)(NSError **))current error:(NSError **)error {
    BOOL includeVisibility = [fields containsObject:@"visible"] || [fields containsObject:@"keyboardVisible"];
    BOOL wantsText = [fields containsObject:@"text"];
    BOOL targeted = matchingIndices != nil;
    ViloxCaptureTiming timing = {.started = mach_absolute_time()};
    @try {
        if (targeted && (bindTargets || !includeVisibility || wantsText ||
                         [fields containsObject:@"keyboardVisible"] || [fields containsObject:@"clickable"])) {
            ViloxCaptureReject(error, @"XCTest candidate targeted read plan invalid"); return nil;
        }
        ViloxCapturePhase(&timing, "candidate-context-before");
        BOOL foreground = app.state == XCUIApplicationStateRunningForeground;
        NSDictionary *geometry = nil;
        NSInteger orientation = 0;
        if (foreground) {
            if (!ViloxRequires(app, @[@"interfaceOrientation"])) {
                ViloxCaptureReject(error, @"XCTest orientation primitive unavailable"); return nil;
            }
            orientation = [(id)app interfaceOrientation];
            if (orientation < UIInterfaceOrientationPortrait || orientation > UIInterfaceOrientationLandscapeRight) {
                ViloxCaptureReject(error, @"foreground application geometry unavailable"); return nil;
            }
        } else {
            geometry = [self geometryForApplication:app error:error];
            if (!geometry) return nil;
            foreground = [geometry[@"foreground"] boolValue];
            orientation = [geometry[@"orientation"] integerValue];
        }
        NSString *rootIdentity = nil;
        id<XCUIElementSnapshot> after = nil;
        XCUIElementQuery *query = foreground ? [app query] : nil;
        NSMutableArray *nodes = [NSMutableArray new], *identities = [NSMutableArray new];
        NSMutableDictionary *bindings = [NSMutableDictionary new];
        NSMutableDictionary *hitPoints = [NSMutableDictionary new], *activationCandidates = [NSMutableDictionary new];
        BOOL keyboardVisible = NO;
        NSUInteger keyboardCount = 0;
        NSArray *queryFacts = nil;
        NSDictionary *scopedVisibility = nil;
        if (foreground) {
            NSMutableDictionary *beforeFields = [NSMutableDictionary new], *afterFields = [NSMutableDictionary new];
            NSMutableArray *snapshots = [NSMutableArray new], *children = [NSMutableArray new];
            NSArray *plannedFacts = nil;
            NSArray<NSDictionary<NSString *, NSIndexSet *> *> *queries = nil;
            NSMutableIndexSet *selected = [NSMutableIndexSet new];
            NSMutableArray *selectedElements = [NSMutableArray new];
            id<XCUIElementSnapshot> standard = nil;
            if (!includeVisibility || wantsText || targeted || visibilityPlan) {
                // Text consumes the standard raw-value bookend. Without visibility,
                // the standard hierarchy also supplies the actual node facts.
                ViloxCapturePhase(&timing, "candidate-standard-before-request");
                if (current && !current(error)) return nil;
                standard = ViloxStandardApplicationSnapshot(app, query, error);
                ViloxCapturePhase(&timing, "candidate-standard-before-materialize");
                geometry = standard ? ViloxSampleRootGeometry(standard, orientation, &rootIdentity, error) : nil;
                if (!geometry) return nil;
                NSArray *beforeFacts = wantsText ? ViloxCaptureFacts(standard, nil, ViloxHierarchyEditableBookend,
                    [NSMutableArray new], [NSMutableArray new], beforeFields, nil, error) : nil;
                if (wantsText && !beforeFacts) return nil;
                if (targeted) {
                    plannedFacts = ViloxCaptureFacts(standard, nil, ViloxHierarchyReadiness,
                        snapshots, children, [NSMutableDictionary new], fields, error);
                    if (!plannedFacts) return nil;
                    queries = matchingIndices(ViloxCandidatePlanInput(plannedFacts, children, geometry), error);
                    queryFacts = queries ? ViloxCandidateQueryFacts(plannedFacts, queries, error) : nil;
                    if (!queryFacts) return nil;
                    for (NSDictionary *query in queries) [selected addIndexes:query[@"matches"]];
                    // A query needing every occurrence already requests the
                    // complete V domain; there is no narrower projection here.
                    if (selected.count == plannedFacts.count) targeted = NO;
                    // Freeze all requested native roots before another snapshot
                    // channel can mutate any retained snapshot's lazy cache.
                    int rootPID = [[(id)standard accessibilityElement] processIdentifier];
                    for (NSUInteger index = selected.firstIndex; index != NSNotFound; index = [selected indexGreaterThanIndex:index]) {
                        id element = [(id)snapshots[index] accessibilityElement];
                        if (![ViloxAXIdentity(element) isEqualToString:plannedFacts[index][@"identity"]]) {
                            if (error) *error = ViloxNativeError(@"XCTest candidate selected identity changed", ViloxNativeErrorCodeCaptureChanged);
                            return nil;
                        }
                        if ([element processIdentifier] != rootPID) targeted = NO;
                        [selectedElements addObject:element];
                    }
                    // Remote AX roots require the App hierarchy's source. Select
                    // that complete V plan before issuing any target request.
                    if (!targeted) {
                        queryFacts = nil;
                        [snapshots removeAllObjects]; [children removeAllObjects];
                    }
                    NSLog(@"Vilox native diagnostic: event=candidate_read_plan requestId=%@ scope=%@ query_count=%lu selected_count=%lu",
                        NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", targeted ? @"targets" : @"app",
                        (unsigned long)queries.count, (unsigned long)selected.count);
                }
            }
            if (visibilityPlan && includeVisibility && bindingIndices && ![fields containsObject:@"clickable"]) {
                NSMutableArray *standardSnapshots = [NSMutableArray new], *standardChildren = [NSMutableArray new];
                NSArray *standardFacts = ViloxCaptureFacts(standard, nil, ViloxHierarchyReadiness,
                    standardSnapshots, standardChildren, [NSMutableDictionary new], fields, error);
                if (!standardFacts) return nil;
                ViloxCapturePhase(&timing, "scroll-visibility");
                scopedVisibility = ViloxScrollVisibility(app, query, standardFacts, standardSnapshots, standardChildren,
                    geometry, fields, visibilityPlan, current, error);
                if (!scopedVisibility) return nil;
                if ([scopedVisibility[@"scope"] isEqual:@"app"]) scopedVisibility = nil;
                else {
                    [snapshots addObjectsFromArray:scopedVisibility[@"snapshots"]];
                    [children addObjectsFromArray:scopedVisibility[@"children"]];
                }
            }
            NSDictionary *visibility = nil;
            id<XCUIElementSnapshot> root = standard;
            if (includeVisibility && !targeted && !scopedVisibility) {
                if (!visibilityPlan || !bindingIndices || [fields containsObject:@"clickable"])
                    ViloxRecordScrollReadPlan(@"full", @"complete_projection", NSNotFound, NSNotFound, 1);
                ViloxCapturePhase(&timing, "candidate-visibility-context");
                id rootElement = nil;
                NSString *requestedIdentity = nil;
                if (wantsText) {
                    rootElement = [(id)standard accessibilityElement];
                } else {
                    if (!ViloxHasTypedGetter(app, @selector(accessibilityElement), @encode(id))) {
                        ViloxCaptureReject(error, @"XCTest sample process root ABI unavailable"); return nil;
                    }
                    rootElement = [(id)app accessibilityElement];
                    requestedIdentity = ViloxAXIdentity(rootElement);
                    if (!requestedIdentity) {
                        ViloxCaptureReject(error, @"XCTest sample process root native AX identity unavailable"); return nil;
                    }
                }
                id source = rootElement ? ViloxSnapshotAttributeDataSource(query, rootElement, error) : nil;
                visibility = source ? ViloxVisibilityAttributes(error) : nil;
                if (visibility && ((!bindTargets && !wantsText) || (bindingIndices && ![fields containsObject:@"clickable"])))
                    visibility = ViloxCandidateVisibilityAttributes(fields, visibility, error);
                ViloxCapturePhase(&timing, "candidate-visibility");
                if (current && !current(error)) return nil;
                root = visibility ? ViloxVisibleSnapshot(rootElement, visibility, source, app, 64, error) : nil;
                if (!wantsText) {
                    // This projection publishes only V facts. Bind its initial
                    // geometry to that same root and the frozen requested AX identity.
                    ViloxCapturePhase(&timing, "candidate-visibility-root");
                    geometry = root ? ViloxSampleRootGeometry(root, orientation, &rootIdentity, error) : nil;
                    if (!geometry) return nil;
                    if (![requestedIdentity isEqualToString:rootIdentity]) {
                        if (error) *error = ViloxNativeError(@"XCTest sample process root changed", ViloxNativeErrorCodeCaptureChanged);
                        return nil;
                    }
                }
            }
            ViloxCapturePhase(&timing, "candidate-materialize");
            ViloxHierarchyProjection projection = bindTargets && [fields containsObject:@"clickable"]
                ? ViloxHierarchyComplete : ViloxHierarchyReadiness;
            NSArray *facts = scopedVisibility ? scopedVisibility[@"facts"] : targeted ? plannedFacts : root ? ViloxCaptureFacts(root, visibility, projection,
                snapshots, children, [NSMutableDictionary new], fields, error) : nil;
            if (!facts) return nil;
            if (targeted && selected.count) {
                id rootElement = [(id)standard accessibilityElement];
                __attribute__((objc_precise_lifetime)) id source = ViloxSnapshotAttributeDataSource(query, rootElement, error);
                NSSet *visibleFields = [NSSet setWithArray:@[@"id", @"class", @"bounds", @"enabled", @"visible"]];
                visibility = source ? ViloxVisibilityAttributes(error) : nil;
                visibility = visibility ? ViloxCandidateVisibilityAttributes(visibleFields, visibility, error) : nil;
                if (!visibility) return nil;
                NSMutableArray *refined = [facts mutableCopy];
                NSUInteger occurrence = 0;
                // Use the same rendered dimensions and outward pixel projection
                // as this sample's public bounds. Compare before viewport clipping.
                double scale = UIScreen.mainScreen.scale;
                double rootWidth = [geometry[@"width"] doubleValue], rootHeight = [geometry[@"height"] doubleValue];
                double scaleX = llround(rootWidth * scale) / rootWidth, scaleY = llround(rootHeight * scale) / rootHeight;
                ViloxCapturePhase(&timing, "candidate-target-visibility");
                for (NSUInteger index = selected.firstIndex; index != NSNotFound; index = [selected indexGreaterThanIndex:index]) {
                    if (current && !current(error)) return nil;
                    id selectedElement = selectedElements[occurrence++];
                    id<XCUIElementSnapshot> visible = ViloxVisibleSnapshot(selectedElement, visibility, source, app, 0, error);
                    NSDictionary *node = visible ? ViloxSnapshotFacts(visible, visibility, NO, visibleFields, error) : nil;
                    if (!node) return nil;
                    NSDictionary *planned = facts[index];
                    NSArray *firstFrame = planned[@"frame"], *lastFrame = node[@"frame"];
                    CGRect firstRect = CGRectMake([firstFrame[0] doubleValue], [firstFrame[1] doubleValue],
                        [firstFrame[2] doubleValue], [firstFrame[3] doubleValue]);
                    CGRect lastRect = CGRectMake([lastFrame[0] doubleValue], [lastFrame[1] doubleValue],
                        [lastFrame[2] doubleValue], [lastFrame[3] doubleValue]);
                    // SDK transforms can leave even the reconstructed corners
                    // a double ULP apart. Bounds have physical-pixel precision:
                    // require exactly the same outward pixel range, with no
                    // epsilon and no clipping that could hide real movement.
                    double firstPixels[] = {floor(CGRectGetMinX(firstRect) * scaleX), floor(CGRectGetMinY(firstRect) * scaleY),
                        ceil(CGRectGetMaxX(firstRect) * scaleX), ceil(CGRectGetMaxY(firstRect) * scaleY)};
                    double lastPixels[] = {floor(CGRectGetMinX(lastRect) * scaleX), floor(CGRectGetMinY(lastRect) * scaleY),
                        ceil(CGRectGetMaxX(lastRect) * scaleX), ceil(CGRectGetMaxY(lastRect) * scaleY)};
                    BOOL sameFrame = firstPixels[0] == lastPixels[0] && firstPixels[1] == lastPixels[1] &&
                        firstPixels[2] == lastPixels[2] && firstPixels[3] == lastPixels[3];
                    BOOL sameCorners = CGRectGetMinX(firstRect) == CGRectGetMinX(lastRect) &&
                        CGRectGetMinY(firstRect) == CGRectGetMinY(lastRect) &&
                        CGRectGetMaxX(firstRect) == CGRectGetMaxX(lastRect) &&
                        CGRectGetMaxY(firstRect) == CGRectGetMaxY(lastRect);
                    if (![lastFrame isEqual:firstFrame]) {
                        // Geometry only: no text, values or native identities.
                        // Unclipped projection also exposes movement outside
                        // the viewport rather than hiding it at a screen edge.
                        NSLog(@"Vilox native diagnostic: XCTest candidate frame representation requestId=%@ corners_equal=%d pixels_equal=%d first=(%.17g,%.17g,%.17g,%.17g) last=(%.17g,%.17g,%.17g,%.17g) delta=(%.17g,%.17g,%.17g,%.17g) scale=%.17g scale_x=%.17g scale_y=%.17g first_pixels=(%.0f,%.0f,%.0f,%.0f) last_pixels=(%.0f,%.0f,%.0f,%.0f)",
                            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", sameCorners, sameFrame,
                            firstRect.origin.x, firstRect.origin.y, firstRect.size.width, firstRect.size.height,
                            lastRect.origin.x, lastRect.origin.y, lastRect.size.width, lastRect.size.height,
                            lastRect.origin.x - firstRect.origin.x, lastRect.origin.y - firstRect.origin.y,
                            lastRect.size.width - firstRect.size.width, lastRect.size.height - firstRect.size.height, scale, scaleX, scaleY,
                            firstPixels[0], firstPixels[1], firstPixels[2], firstPixels[3],
                            lastPixels[0], lastPixels[1], lastPixels[2], lastPixels[3]);
                    }
                    for (NSString *key in @[@"identity", @"type", @"id", @"frame", @"enabled"]) {
                        BOOL unchanged = [key isEqualToString:@"frame"] ? sameFrame : [node[key] isEqual:planned[key]];
                        if (!unchanged) {
                            // Compare only already-frozen facts. Fixed field
                            // names and equality flags diagnose channel drift
                            // without exposing values, text or AX identities.
                            NSLog(@"Vilox native diagnostic: event=read_failure requestId=%@ method=candidate stage=selected-facts domain=native code=2 field=%@ identity_equal=%d type_equal=%d id_equal=%d frame_equal=%d enabled_equal=%d frame_x_equal=%d frame_y_equal=%d frame_width_equal=%d frame_height_equal=%d requested_identity_equal=%d source_pid_equal=%d",
                                NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", key,
                                [node[@"identity"] isEqual:planned[@"identity"]], [node[@"type"] isEqual:planned[@"type"]],
                                [node[@"id"] isEqual:planned[@"id"]], [lastFrame isEqual:firstFrame],
                                [node[@"enabled"] isEqual:planned[@"enabled"]], [lastFrame[0] isEqual:firstFrame[0]],
                                [lastFrame[1] isEqual:firstFrame[1]], [lastFrame[2] isEqual:firstFrame[2]], [lastFrame[3] isEqual:firstFrame[3]],
                                [node[@"identity"] isEqual:ViloxAXIdentity(selectedElement)],
                                [selectedElement processIdentifier] == [source processID]);
                            if (error) *error = ViloxNativeError(@"XCTest candidate selected facts changed", ViloxNativeErrorCodeCaptureChanged);
                            return nil;
                        }
                    }
                    NSMutableDictionary *combined = [facts[index] mutableCopy];
                    combined[@"visible"] = node[@"visible"];
                    refined[index] = [combined copy];
                }
                facts = [refined copy];
            }
            XCUIElementQuery *descendants = [app descendantsMatchingType:XCUIElementTypeAny];
            NSDictionary *counts = bindTargets ? ViloxIdentityCounts(facts) : nil;
            NSMutableArray *bindingElements = [NSMutableArray new];
            if (bindTargets) {
                for (NSUInteger index = 0; index < facts.count; index++) {
                    [identities addObject:facts[index][@"identity"]];
                    if (bindingIndices) [bindingElements addObject:[(id)snapshots[index] accessibilityElement]];
                    if ([facts[index][@"hitPoint"] isKindOfClass:NSArray.class]) hitPoints[@(index)] = facts[index][@"hitPoint"];
                    if ([facts[index][@"activationCandidates"] isKindOfClass:NSArray.class]) activationCandidates[@(index)] = facts[index][@"activationCandidates"];
                }
            }
            BOOL (^bindSelected)(NSIndexSet *, NSError **) = ^BOOL(NSIndexSet *indices, NSError **bindingError) {
                if (![indices isKindOfClass:NSIndexSet.class] || (indices.count && indices.lastIndex >= facts.count))
                    return ViloxCaptureReject(bindingError, @"XCTest action binding plan occurrence invalid");
                for (NSUInteger index = indices.firstIndex; index != NSNotFound; index = [indices indexGreaterThanIndex:index]) {
                    if (current && !current(bindingError)) return NO;
                    NSString *identity = facts[index][@"identity"];
                    if ([counts[identity] unsignedIntegerValue] != 1) continue;
                    id element = [(id)snapshots[index] accessibilityElement];
                    if (bindingIndices && (![ViloxAXIdentity(element) isEqualToString:identity] || ![element isEqual:bindingElements[index]])) {
                        if (bindingError) *bindingError = ViloxNativeError(@"XCTest action binding identity changed", ViloxNativeErrorCodeCaptureChanged);
                        return NO;
                    }
                    XCUIElementQuery *scope = index == 0 ? query : descendants;
                    if (!ViloxRequires(scope, @[@"_elementMatchingAccessibilityElementOfSnapshot:"]))
                        return ViloxCaptureReject(bindingError, @"XCTest action native binding unavailable");
                    XCUIElement *target = [scope _elementMatchingAccessibilityElementOfSnapshot:snapshots[index]];
                    if (!target) return ViloxCaptureReject(bindingError, @"XCTest action native binding unavailable");
                    bindings[@(index)] = target;
                }
                return YES;
            };
            if (bindTargets && !bindingIndices && !bindSelected([NSIndexSet indexSetWithIndexesInRange:NSMakeRange(0, facts.count)], error)) return nil;
            NSMutableDictionary *fullFields = [NSMutableDictionary new], *targets = [NSMutableDictionary new];
            for (NSUInteger index = 0; wantsText && index < facts.count; index++) {
                NSDictionary *node = facts[index], *before = beforeFields[node[@"identity"]];
                if (!ViloxEditableType([node[@"type"] unsignedIntegerValue]) || !ViloxSameEditableValueTarget(before, node)) continue;
                XCUIElement *target = nil;
                if ([before[@"truncated"] boolValue]) {
                    XCUIElementQuery *scope = index == 0 ? query : descendants;
                    if (!ViloxRequires(scope, @[@"_elementMatchingAccessibilityElementOfSnapshot:"])) {
                        ViloxCaptureReject(error, @"XCTest semantic value binding unavailable"); return nil;
                    }
                    target = [scope _elementMatchingAccessibilityElementOfSnapshot:snapshots[index]];
                    if (target) targets[node[@"identity"]] = target;
                }
                NSDictionary *full = ViloxCompleteEditableFacts(target, before, NO, error);
                if (!full) return nil;
                fullFields[node[@"identity"]] = full;
            }
            if (wantsText) {
                ViloxCapturePhase(&timing, "candidate-standard-after-request");
                after = ViloxStandardApplicationSnapshot(app, query, error);
                ViloxCapturePhase(&timing, "candidate-standard-after-materialize");
                if (!after || !ViloxCaptureFacts(after, nil, ViloxHierarchyEditableBookend,
                    [NSMutableArray new], [NSMutableArray new], afterFields, nil, error)) return nil;
            }
            ViloxCapturePhase(&timing, "candidate-semantic-after");
            for (NSUInteger index = 0; index < facts.count; index++) {
                NSDictionary *node = facts[index];
                XCUIElementType type = [node[@"type"] unsignedIntegerValue];
                NSString *text = nil;
                if (wantsText && ViloxEditableType(type)) {
                    NSString *identity = node[@"identity"];
                    NSDictionary *before = beforeFields[identity], *last = afterFields[identity];
                    if (fullFields[identity] && ViloxSameEditableValueTarget(node, last) &&
                        [before[@"truncated"] isEqual:last[@"truncated"]]) {
                        NSDictionary *fullAfter = ViloxCompleteEditableFacts(targets[identity], last, NO, error);
                        if (!fullAfter) return nil;
                        // Completing a truncated value resolves its AX target after A.
                        // Invalidate only the geometry source; afterFields stays frozen.
                        // The final root read neither repeats nor retries this value read.
                        if ([last[@"truncated"] boolValue]) after = nil;
                        text = ViloxCanonicalReadValue(before, fullFields[identity], fullAfter, last);
                    }
                    // A changing editor's text is unknown for this read. Its
                    // unrelated ID/geometry still belong to the actual tree.
                }
                if (type == XCUIElementTypeKeyboard) {
                    keyboardCount++;
                    if ([node[@"visible"] boolValue]) keyboardVisible = YES;
                }
                [nodes addObject:ViloxSerializeCaptureNode(node, children[index], text)];
            }
            if (bindingIndices) {
                // Select over the final canonical, frozen facts. Keep every
                // structural occurrence; only the query binding is projected.
                NSIndexSet *selectedBindings = bindingIndices(ViloxFrozenPlanInput(nodes, geometry), error);
                if (!selectedBindings || !bindSelected(selectedBindings, error)) return nil;
                NSLog(@"Vilox native diagnostic: event=action_binding_plan requestId=%@ node_count=%lu selected_count=%lu bound_count=%lu",
                    NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"",
                    (unsigned long)facts.count, (unsigned long)selectedBindings.count, (unsigned long)bindings.count);
            }
        }
        if (includeVisibility) {
            NSLog(@"Vilox native diagnostic: event=sample_facts requestId=%@ text=%d bindTargets=%d node_count=%lu keyboard_count=%lu keyboard_visible=%d",
                NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", wantsText, bindTargets,
                (unsigned long)nodes.count, (unsigned long)keyboardCount, targeted ? -1 : keyboardVisible);
        }
        NSDictionary *afterGeometry = nil;
        NSString *afterIdentity = nil;
        if (foreground) {
            // Text's A can supply final geometry unless a later native value
            // completion invalidated it. Reads without text also need this bookend.
            if (!after) {
                ViloxCapturePhase(&timing, "candidate-geometry-after-request");
                if (current && !current(error)) return nil;
                after = ViloxStandardApplicationSnapshot(app, query, error);
                if (!after) return nil;
            }
            if (scopedVisibility) {
                ViloxCapturePhase(&timing, "scroll-standard-after-materialize");
                NSMutableArray *afterSnapshots = [NSMutableArray new], *afterChildren = [NSMutableArray new];
                NSArray *afterFacts = ViloxCaptureFacts(after, nil, ViloxHierarchyReadiness,
                    afterSnapshots, afterChildren, [NSMutableDictionary new], fields, error);
                if (!afterFacts || !ViloxScrollVisibilityBookend(scopedVisibility, afterFacts, afterChildren, geometry, visibilityPlan, error)) return nil;
            }
            if (targeted) {
                ViloxCapturePhase(&timing, "candidate-query-after-materialize");
                NSMutableArray *afterSnapshots = [NSMutableArray new], *afterChildren = [NSMutableArray new];
                NSArray *afterFacts = ViloxCaptureFacts(after, nil, ViloxHierarchyReadiness,
                    afterSnapshots, afterChildren, [NSMutableDictionary new], fields, error);
                if (!afterFacts) return nil;
                NSArray *afterQueries = matchingIndices(ViloxCandidatePlanInput(afterFacts, afterChildren, geometry), error);
                NSArray *afterQueryFacts = afterQueries ? ViloxCandidateQueryFacts(afterFacts, afterQueries, error) : nil;
                if (!afterQueryFacts) return nil;
                if (![queryFacts isEqualToArray:afterQueryFacts]) {
                    if (error) *error = ViloxNativeError(@"XCTest candidate query bookends changed", ViloxNativeErrorCodeCaptureChanged);
                    return nil;
                }
            }
            ViloxCapturePhase(&timing, "candidate-context-after");
            afterGeometry = ViloxSampleRootGeometry(after, [(id)app interfaceOrientation], &afterIdentity, error);
            if (!afterGeometry) return nil;
        } else {
            afterGeometry = [self geometryForApplication:app error:error];
        }
        if (![geometry isEqualToDictionary:afterGeometry] ||
            (foreground && (![rootIdentity isEqualToString:afterIdentity] || app.state != XCUIApplicationStateRunningForeground))) {
            if (error) *error = ViloxNativeError(@"XCTest candidate geometry changed", ViloxNativeErrorCodeCaptureChanged);
            return nil;
        }
        // Screenshot coordinates use the rendered surface, which can differ
        // from a downsampled panel's nativeBounds. Read its actual UIKit scale.
        UIScreen *screen = UIScreen.mainScreen;
        // The Runner may use a compatibility window different from the target
        // App. Use the same target-frame basis as complete tree capture.
        NSUInteger pixelWidth = (NSUInteger)llround([geometry[@"width"] doubleValue] * screen.scale);
        NSUInteger pixelHeight = (NSUInteger)llround([geometry[@"height"] doubleValue] * screen.scale);
        ViloxCaptureComplete(&timing);
        NSMutableDictionary *result = [@{@"geometry": geometry, @"nodes": nodes,
                 @"width": @(pixelWidth), @"height": @(pixelHeight)} mutableCopy];
        if (includeVisibility && !targeted) result[@"keyboardVisible"] = @(keyboardVisible);
        if (bindTargets) {
            result[@"targets"] = [bindings copy];
            result[@"nativeIdentities"] = [identities copy];
            result[@"hitPoints"] = [hitPoints copy];
            result[@"activationCandidates"] = [activationCandidates copy];
            result[@"png"] = [NSData data];
        }
        return [result copy];
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest candidate read exception");
        return nil;
    }
}

+ (NSDictionary *)captureForApplication:(XCUIApplication *)app projection:(NSString *)projection fields:(NSSet<NSString *> *)fields error:(NSError **)error {
    BOOL wantsTree = ![projection isEqualToString:@"pixels"];
    BOOL wantsPixels = ![projection isEqualToString:@"tree"];
    ViloxHierarchyProjection hierarchyProjection = [fields containsObject:@"clickable"]
        ? ViloxHierarchyComplete : ViloxHierarchyReadiness;
    ViloxCaptureTiming timing = {.started = mach_absolute_time()};
    @try {
        BOOL foreground = app.state == XCUIApplicationStateRunningForeground;
        // A tree capture already resolves genuine application snapshots at
        // both bookends. app.frame would resolve that same query again,
        // so take its size from the frozen root.
        NSDictionary *geometry = foreground && !wantsTree ? [self geometryForApplication:app error:error] : nil;
        NSInteger treeOrientation = 0;
        if (foreground && wantsTree) {
            if (!ViloxRequires(app, @[@"interfaceOrientation"])) {
                if (error) *error = ViloxEventError(@"XCTest orientation primitive unavailable");
                return nil;
            }
            treeOrientation = [(id)app interfaceOrientation];
            if (treeOrientation < UIInterfaceOrientationPortrait || treeOrientation > UIInterfaceOrientationLandscapeRight) {
                if (error) *error = ViloxEventError(@"foreground application geometry unavailable");
                return nil;
            }
        } else if (foreground && !geometry) return nil;
        XCUIScreenshot *shot = nil;
        XCUIElementQuery *rootQuery = foreground && wantsTree ? [app query] : nil;
        XCUIElementQuery *descendants = foreground && wantsTree ? [app descendantsMatchingType:XCUIElementTypeAny] : nil;
        if (foreground && wantsTree && (!ViloxRequires(rootQuery, @[@"_elementMatchingAccessibilityElementOfSnapshot:"]) ||
            !ViloxRequires(descendants, @[@"_elementMatchingAccessibilityElementOfSnapshot:"]))) {
            if (error) *error = ViloxEventError(@"XCTest snapshot-bound capture primitive unavailable");
            return nil;
        }
        NSMutableArray<id<XCUIElementSnapshot>> *snapshots = [NSMutableArray new];
        NSMutableArray<NSArray<NSNumber *> *> *children = [NSMutableArray new];
        NSMutableDictionary *editables = [NSMutableDictionary new];
        NSError *visibilityError = nil;
        NSDictionary *visibility = foreground && wantsTree ? ViloxVisibilityAttributes(&visibilityError) : nil;
        NSMutableDictionary *beforeFields = [NSMutableDictionary new], *fullFields = [NSMutableDictionary new];
        NSMutableDictionary *afterFields = [NSMutableDictionary new], *visibleAfterFields = [NSMutableDictionary new];
        NSMutableDictionary *fullAfterFields = [NSMutableDictionary new];
        NSMutableDictionary<NSNumber *, XCUIElement *> *elements = [NSMutableDictionary new];
        NSMutableDictionary<NSString *, XCUIElement *> *editableTargets = [NSMutableDictionary new];
        NSMutableArray<NSString *> *editableIdentities = [NSMutableArray new];
        NSArray<NSDictionary *> *captureFacts = @[], *afterFacts = @[];
        NSMutableArray *visibleAfterChildren = [NSMutableArray new];
        if (foreground && wantsTree) {
            ViloxCapturePhase(&timing, "standard-before-request");
            id<XCUIElementSnapshot> before = ViloxStandardApplicationSnapshot(app, rootQuery, error);
            ViloxCapturePhase(&timing, "standard-before-materialize");
            NSArray *beforeFacts = before ? ViloxCaptureFacts(before, nil, ViloxHierarchyEditableBookend, [NSMutableArray new], [NSMutableArray new], beforeFields, nil, error) : nil;
            if (!beforeFacts) return nil;
            // Materialization validated every root frame component for
            // finiteness. Its application size must also be nonempty.
            NSArray *frame = beforeFacts.firstObject[@"frame"];
            if ([frame[2] doubleValue] <= 0 || [frame[3] doubleValue] <= 0) {
                if (error) *error = ViloxEventError(@"foreground application geometry unavailable");
                return nil;
            }
            geometry = @{@"orientation": @(treeOrientation), @"width": frame[2], @"height": frame[3], @"foreground": @YES};
            ViloxRecordScrollReadPlan(@"full", @"tree_projection", beforeFacts.count, NSNotFound, 1);
            ViloxCapturePhase(&timing, "visible-before-context");
            id rootElement = [(id)before accessibilityElement];
            __attribute__((objc_precise_lifetime)) id attributeSource = rootElement ? ViloxSnapshotAttributeDataSource(rootQuery, rootElement, &visibilityError) : nil;
            ViloxCapturePhase(&timing, "visible-before-request");
            id<XCUIElementSnapshot> root = attributeSource && visibility ? ViloxVisibleSnapshot(rootElement, visibility, attributeSource, app, 100, &visibilityError) : nil;
            ViloxCapturePhase(&timing, "facts-before");
            // The hierarchy request already contains every structural/scalar
            // fact. hitPoint/suggestedHitpoints would fault AX and transform
            // coordinates separately for every occurrence, including nodes no
            // input selects. Only an explicit clickability query pays this
            // cost; input otherwise establishes its own bound target anchor.
            captureFacts = root ? ViloxCaptureFacts(root, visibility, hierarchyProjection, snapshots, children, editables, nil, &visibilityError) : nil;
            if (!captureFacts || !ViloxSameCapturedElement(beforeFacts.firstObject, captureFacts.firstObject)) {
                if (error && !*error) *error = visibilityError ?: ViloxEventError(@"XCTest complete native visibility root unavailable or changed");
                return nil;
            }
            NSDictionary *identityCounts = ViloxIdentityCounts(captureFacts);
            // The SDK identity-binding primitive filters its receiver's current
            // scope. Root and descendants therefore use different receivers.
            for (NSUInteger index = 0; index < captureFacts.count; index++) {
                NSDictionary *facts = captureFacts[index];
                NSString *identity = facts[@"identity"];
                // Preserve every aliased occurrence in the structural tree,
                // but never grant an ambiguous identity a selector binding.
                if ([identityCounts[identity] unsignedIntegerValue] != 1) continue;
                XCUIElementQuery *scope = index == 0 ? rootQuery : descendants;
                XCUIElement *target = [scope _elementMatchingAccessibilityElementOfSnapshot:snapshots[index]];
                if (!target) {
                    if (error) *error = ViloxEventError(@"XCTest captured accessibility target unavailable");
                    return nil;
                }
                elements[@(index)] = target;
                if (ViloxEditableType([facts[@"type"] unsignedIntegerValue])) {
                    editableTargets[identity] = target;
                    [editableIdentities addObject:identity];
                }
            }
            for (NSString *identity in editableIdentities) {
                NSDictionary *expected = wantsPixels ? editables[identity] : beforeFields[identity];
                if (!wantsPixels && !ViloxSameEditableValueTarget(expected, editables[identity])) continue;
                NSDictionary *full = ViloxCompleteEditableFacts(editableTargets[identity], expected, wantsPixels, error);
                if (!full) return nil;
                fullFields[identity] = full;
            }
            // Image association needs both visibility channels around the PNG.
            // A tree-only input anchor has no image; its actual target is
            // checked again at dispatch, without comparing the whole page.
            if (wantsPixels) {
                ViloxCapturePhase(&timing, "screenshot");
                shot = XCUIScreen.mainScreen.screenshot;
                ViloxCapturePhase(&timing, "visible-after");
                id<XCUIElementSnapshot> visibleAfter = ViloxVisibleSnapshot(rootElement, visibility, attributeSource, app, 100, &visibilityError);
                ViloxCapturePhase(&timing, "facts-after");
                afterFacts = visibleAfter ? ViloxCaptureFacts(visibleAfter, visibility, hierarchyProjection,
                    [NSMutableArray new], visibleAfterChildren, visibleAfterFields, nil, &visibilityError) : nil;
                if (![captureFacts isEqualToArray:afterFacts] || ![children isEqualToArray:visibleAfterChildren]) {
                    if (error && !*error) *error = visibilityError ?: ViloxNativeError(
                        ViloxCaptureChange(captureFacts, afterFacts, children, visibleAfterChildren),
                        afterFacts ? ViloxNativeErrorCodeCaptureChanged : ViloxNativeErrorCodeFailure);
                    return nil;
                }
                for (NSString *identity in editableIdentities) {
                    NSDictionary *full = ViloxCompleteEditableFacts(editableTargets[identity], visibleAfterFields[identity], YES, error);
                    if (!full) return nil;
                    fullAfterFields[identity] = full;
                }
            }
            ViloxCapturePhase(&timing, "standard-after-request");
            id<XCUIElementSnapshot> after = ViloxStandardApplicationSnapshot(app, rootQuery, error);
            ViloxCapturePhase(&timing, "standard-after-materialize");
            NSArray *standardAfterFacts = after ? ViloxCaptureFacts(after, nil, ViloxHierarchyEditableBookend,
                [NSMutableArray new], [NSMutableArray new], afterFields, nil, error) : nil;
            if (!ViloxSameCapturedElement(captureFacts.firstObject, standardAfterFacts.firstObject)) {
                if (error && !*error) *error = ViloxEventError(@"XCTest standard-after root changed or identity unavailable");
                return nil;
            }
            if (wantsPixels) {
                if (!ViloxValidateEditableIdentities(beforeFields, afterFields, editables, error)) return nil;
            } else {
                for (NSString *identity in editableIdentities) {
                    NSDictionary *last = afterFields[identity];
                    if (!fullFields[identity] || !ViloxSameEditableValueTarget(editables[identity], last)) continue;
                    NSDictionary *full = ViloxCompleteEditableFacts(editableTargets[identity], last, NO, error);
                    if (!full) return nil;
                    fullAfterFields[identity] = full;
                }
            }
            ViloxCapturePhase(&timing, NULL);
        } else {
            ViloxCapturePhase(&timing, "screenshot");
            if (wantsPixels) shot = XCUIScreen.mainScreen.screenshot;
            ViloxCapturePhase(&timing, NULL);
            if (!geometry) {
                CGSize logical = wantsPixels ? shot.image.size : UIScreen.mainScreen.bounds.size;
                geometry = @{@"orientation": @0, @"width": @(logical.width),
                    @"height": @(logical.height), @"foreground": @NO};
            }
        }
        CGImageRef pixels = shot.image.CGImage;
        if (wantsPixels && (!pixels || CGImageGetWidth(pixels) == 0 || CGImageGetHeight(pixels) == 0)) {
            if (error) *error = ViloxEventError(@"XCTest screenshot unavailable");
            return nil;
        }
        NSUInteger pixelWidth = wantsPixels ? CGImageGetWidth(pixels) : (NSUInteger)llround([geometry[@"width"] doubleValue] * UIScreen.mainScreen.scale);
        NSUInteger pixelHeight = wantsPixels ? CGImageGetHeight(pixels) : (NSUInteger)llround([geometry[@"height"] doubleValue] * UIScreen.mainScreen.scale);
        NSMutableArray *nodes = [NSMutableArray arrayWithCapacity:snapshots.count];
        NSMutableArray *peerNodes = [NSMutableArray arrayWithCapacity:afterFacts.count];
        BOOL keyboardVisible = NO;
        for (NSUInteger index = 0; index < snapshots.count; index++) {
            NSDictionary *facts = captureFacts[index];
            XCUIElementType type = [facts[@"type"] unsignedIntegerValue];
            NSString *confirmed = nil;
            if (ViloxEditableType(type)) {
                NSString *identity = facts[@"identity"];
                NSDictionary *full = fullFields[identity];
                if (wantsPixels) {
                    // The standard channel proves semantic identity and value;
                    // its frame need not use the visibility channel's geometry.
                    // Bind that value to each screenshot bookend separately.
                    confirmed = ViloxCanonicalReadValue(beforeFields[identity], full, fullAfterFields[identity], afterFields[identity]);
                    BOOL valuePositionBound = ViloxSameCompleteEditable(full, fullAfterFields[identity]) &&
                        ViloxSameCapturedElement(full, facts) &&
                        ViloxSameCapturedElement(fullAfterFields[identity], visibleAfterFields[identity]);
                    BOOL changed = ViloxEditableCaptureChanged(beforeFields[identity], full, fullAfterFields[identity], afterFields[identity]);
                    if (changed || !confirmed || !valuePositionBound ||
                        !ViloxValueProjectionMatches(facts, confirmed) || !ViloxValueProjectionMatches(visibleAfterFields[identity], confirmed)) {
                        // Keep cross-channel failures distinguishable without
                        // exposing editable contents or native AX identities.
                        NSLog(@"Vilox native diagnostic: event=editable_capture_reject before_target=%d before_frame=%d after_target=%d after_frame=%d complete_state=%d complete_value=%d standard_value=%d standard_truncation=%d visible_target=%d before_projection=%d after_projection=%d visible_before_projection=%d visible_after_projection=%d semantic_value=%d visible_after_target=%d",
                            ViloxSameCapturedElement(beforeFields[identity], full),
                            [beforeFields[identity][@"frame"] isEqual:full[@"frame"]],
                            ViloxSameCapturedElement(fullAfterFields[identity], afterFields[identity]),
                            [fullAfterFields[identity][@"frame"] isEqual:afterFields[identity][@"frame"]],
                            ViloxSameCompleteEditable(full, fullAfterFields[identity]),
                            [ViloxRawString(full[@"value"]) isEqualToString:ViloxRawString(fullAfterFields[identity][@"value"])],
                            [ViloxRawString(beforeFields[identity][@"value"]) isEqualToString:ViloxRawString(afterFields[identity][@"value"])],
                            [beforeFields[identity][@"truncated"] isEqual:afterFields[identity][@"truncated"]],
                            ViloxSameCapturedElement(full, facts),
                            ViloxValueProjectionMatches(beforeFields[identity], ViloxRawString(full[@"value"])),
                            ViloxValueProjectionMatches(afterFields[identity], ViloxRawString(full[@"value"])),
                            ViloxValueProjectionMatches(facts, ViloxRawString(full[@"value"])),
                            ViloxValueProjectionMatches(visibleAfterFields[identity], ViloxRawString(full[@"value"])),
                            confirmed != nil,
                            ViloxSameCapturedElement(fullAfterFields[identity], visibleAfterFields[identity]));
                        if (changed) {
                            if (error) *error = ViloxNativeError(@"XCTest editable value bookends changed", ViloxNativeErrorCodeCaptureChanged);
                            return nil;
                        }
                        // Visibility bookends already prove the structure and
                        // screenshot association. A stable disagreement with
                        // the raw-value channel makes only this editor's text
                        // unknown; neither channel may supply guessed content.
                        NSLog(@"Vilox native diagnostic: XCTest complete raw editable value unconfirmed");
                        confirmed = nil;
                    }
                } else {
                    confirmed = ViloxCanonicalReadValue(beforeFields[identity], full, fullAfterFields[identity], afterFields[identity]);
                }
            }
            if (type == XCUIElementTypeKeyboard && [facts[@"visible"] boolValue]) keyboardVisible = YES;
            [nodes addObject:ViloxSerializeCaptureNode(facts, children[index], confirmed)];
            if (wantsPixels) [peerNodes addObject:ViloxSerializeCaptureNode(afterFacts[index], visibleAfterChildren[index], confirmed)];
        }
        // Root equality already compared the standard-before, visible and
        // standard-after frames in the same screen coordinate space. Keep the
        // independent foreground/orientation bookends without another AX read.
        if ((app.state == XCUIApplicationStateRunningForeground) != foreground ||
            (foreground && (wantsTree ? [(id)app interfaceOrientation] != treeOrientation :
                ![geometry isEqualToDictionary:[self geometryForApplication:app error:error]]))) {
            if (error) *error = ViloxEventError(@"Application or orientation changed during capture");
            return nil;
        }
        NSMutableArray *nativeIdentities = [NSMutableArray arrayWithCapacity:captureFacts.count];
        NSMutableDictionary<NSNumber *, NSArray<NSNumber *> *> *hitPoints = [NSMutableDictionary new];
        NSMutableDictionary<NSNumber *, NSArray<NSArray<NSNumber *> *> *> *activationCandidates = [NSMutableDictionary new];
        for (NSUInteger index = 0; index < captureFacts.count; index++) {
            NSDictionary *facts = captureFacts[index];
            [nativeIdentities addObject:facts[@"identity"]];
            if ([facts[@"activationCandidates"] isKindOfClass:NSArray.class]) activationCandidates[@(index)] = facts[@"activationCandidates"];
            id point = facts[@"hitPoint"];
            if ([point isKindOfClass:NSArray.class]) {
                if ([point[0] doubleValue] < 0 || [point[0] doubleValue] >= [geometry[@"width"] doubleValue] ||
                    [point[1] doubleValue] < 0 || [point[1] doubleValue] >= [geometry[@"height"] doubleValue]) {
                    if (error) *error = ViloxEventError(@"XCTest hit-point outside captured viewport");
                    return nil;
                }
                hitPoints[@(index)] = point;
            }
        }
        NSMutableDictionary *result = [@{@"geometry": geometry, @"nodes": nodes, @"targets": elements, @"nativeIdentities": nativeIdentities,
                 @"hitPoints": [hitPoints copy], @"activationCandidates": [activationCandidates copy],
                 @"keyboardVisible": @(keyboardVisible), @"png": wantsPixels ? shot.PNGRepresentation : [NSData data],
                 @"width": @(pixelWidth), @"height": @(pixelHeight)} mutableCopy];
        if (foreground && wantsTree && wantsPixels) result[@"peerNodes"] = [peerNodes copy];
        return [result copy];
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest capture exception");
        return nil;
    } @finally {
        // Runs for success, every early rejection and exceptions alike.
        ViloxCaptureComplete(&timing);
    }
}
+ (NSDictionary *)targetStateForElement:(XCUIElement *)element application:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error {
    @try {
        if (app.state != XCUIApplicationStateRunningForeground) {
            if (error) *error = ViloxEventError(@"Captured target application is no longer foreground");
            return nil;
        }
        // snapshotWithError resolves the retained AX query. A removed or
        // ambiguous target fails here instead of matching an index in a new tree.
        NSError *bindingError = nil;
        id<XCUIElementSnapshot> before = [element snapshotWithError:&bindingError];
        if (!before) {
            // XCTest's typed no-match error at this retained identity binding
            // invalidates the captured target. Other SDK failures stay unknown;
            // neither error messages nor replacement elements authorize input.
            BOOL bindingGone = [bindingError.domain isEqualToString:@"com.apple.dt.xctest.ui-testing.error"] && bindingError.code == 10008;
            if (error) *error = bindingGone
                ? ViloxNativeError(@"XCTest retained target binding changed", ViloxNativeErrorCodeCaptureChanged)
                : bindingError ?: ViloxEventError(@"Captured native target snapshot unavailable");
            return nil;
        }
        NSString *identity = before ? ViloxSnapshotIdentity(before) : nil;
        id nativeElement = identity ? [(id)before accessibilityElement] : nil;
        id source = nativeElement ? ViloxSnapshotAttributeDataSource([element query], nativeElement, error) : nil;
        NSDictionary *visibility = source ? ViloxVisibilityAttributes(error) : nil;
        // A compound Switch needs its own native subtree to identify its one
        // activation part. Other targets still consume only their own facts.
        NSUInteger depth = before.elementType == XCUIElementTypeSwitch && ViloxWantsField(fields, @"clickable") ? 100 : 0;
        id<XCUIElementSnapshot> snapshot = visibility ? ViloxVisibleSnapshot(nativeElement, visibility, source, app, depth, error) : nil;
        // The selector guard owns its consumed fields. An ID-only tap on an
        // editor must not resolve or complete the editor's unrelated value.
        NSDictionary *facts = snapshot ? ViloxSnapshotFacts(snapshot, visibility, ViloxWantsField(fields, @"clickable"), fields, error) : nil;
        if (!facts || ![identity isEqual:facts[@"identity"]] || app.state != XCUIApplicationStateRunningForeground) {
            if (error && !*error) *error = ViloxEventError(@"Captured native target identity changed");
            return nil;
        }
        NSString *text = nil;
        if (ViloxEditableType([facts[@"type"] unsignedIntegerValue]) && ViloxWantsField(fields, @"text")) {
            NSDictionary *full = ViloxCompleteEditableFacts(element, facts, YES, error);
            if (!full || !ViloxSameCapturedElement(facts, full)) return nil;
            text = ViloxCanonicalValue(facts, full, full, facts);
            if (!text || !ViloxValueProjectionMatches(facts, text)) {
                if (error && !*error) *error = ViloxEventError(@"Captured target complete value unavailable");
                return nil;
            }
        }
        return @{@"node": ViloxSerializeCaptureNode(facts, @[], text), @"nativeFrame": facts[@"frame"],
                 @"nativeIdentity": identity, @"hitPoint": facts[@"hitPoint"] ?: NSNull.null,
                 @"activationCandidates": facts[@"activationCandidates"] ?: NSNull.null};
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"Captured target state unavailable");
        return nil;
    }
}
+ (NSNumber *)targetHitTestForElement:(XCUIElement *)element application:(XCUIApplication *)app point:(CGPoint)point expectedIdentity:(NSString *)expectedIdentity error:(NSError **)error {
    NSError *nativeError = nil;
    @try {
        NSDictionary *geometry = [self geometryForApplication:app error:error];
        if (!geometry || ![geometry[@"foreground"] boolValue] || !isfinite(point.x) || !isfinite(point.y)) {
            if (geometry && ![geometry[@"foreground"] boolValue]) {
                if (error) *error = ViloxNativeError(@"XCTest activation application changed", ViloxNativeErrorCodeCaptureChanged);
                return nil;
            }
            return ViloxActivationHitTestReject(error, ViloxActivationGeometry, nativeError);
        }
        id<XCUIElementSnapshot> target = [element snapshotWithError:error];
        NSString *targetIdentity = target ? ViloxSnapshotIdentity(target) : nil;
        if (!targetIdentity) return ViloxActivationHitTestReject(error, ViloxActivationTarget, nativeError);
        if (![targetIdentity isEqualToString:expectedIdentity]) {
            if (error) *error = ViloxNativeError(@"XCTest activation target changed", ViloxNativeErrorCodeCaptureChanged);
            return nil;
        }
        // snapshotWithError returns a raw snapshot. Its orientation and display
        // transforms need the same bound App/process context as capture/live.
        id nativeElement = [(id)target accessibilityElement];
        __attribute__((objc_precise_lifetime)) id source = ViloxSnapshotAttributeDataSource([element query], nativeElement, error);
        if (!source || !ViloxAttachSnapshotAttributeDataSource(target, nativeElement, source, app, error))
            return ViloxActivationHitTestReject(error, ViloxActivationGeometry, nativeError);
        id client = [(id)XCUIDevice.sharedDevice accessibilityInterface];
        SEL selector = @selector(hitTestElement:withPoint:error:);
        NSMethodSignature *signature = [client methodSignatureForSelector:selector];
        if (![client respondsToSelector:selector] || !signature || signature.numberOfArguments != 5 ||
            strcmp(signature.methodReturnType, @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:2], @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:3], @encode(CGPoint)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:4], @encode(NSError * __autoreleasing *)) != 0) {
            return ViloxActivationHitTestReject(error, ViloxActivationPrimitive, nativeError);
        }
        // The public capture point has passed frame/pixel guards. The daemon
        // consumes event-synthesis points, just like XCPointerEventPath.
        CGPoint eventPoint;
        if (!ViloxEventPoint(target, point, [geometry[@"orientation"] integerValue], &eventPoint, &nativeError))
            return ViloxActivationHitTestReject(error, ViloxActivationGeometry, nativeError);
        NSString *partIdentity = nil;
        id partElement = nil;
        id<XCUIElementSnapshot> provenPart = nil;
        if (target.elementType == XCUIElementTypeSwitch) {
            // Re-prove the selected Switch's component in this current native
            // subtree; a prior activation point cannot authorize a new part.
            NSDictionary *visibility = ViloxVisibilityAttributes(&nativeError);
            id<XCUIElementSnapshot> current = visibility ? ViloxVisibleSnapshot(nativeElement, visibility, source, app, 100, &nativeError) : nil;
            if (!current || nativeError || ![ViloxSnapshotIdentity(current) isEqualToString:expectedIdentity] ||
                current.elementType != XCUIElementTypeSwitch || !CGRectEqualToRect(current.frame, target.frame))
                return ViloxActivationHitTestReject(error, ViloxActivationSwitchPart, nativeError);
            id<XCUIElementSnapshot> part = ViloxSwitchActivationPart(current, source, app, &nativeError);
            if (!part || nativeError) return ViloxActivationHitTestReject(error, ViloxActivationSwitchPart, nativeError);
            if (part != current) {
                id result = [(id)part hitPoint:&nativeError];
                NSArray *currentPoint = result && !nativeError ? ViloxCapturedHitPoint(result, part, target.frame, &nativeError) : nil;
                partIdentity = ViloxSnapshotIdentity(part);
                partElement = [(id)part accessibilityElement];
                provenPart = part;
                if (!currentPoint || nativeError || !partIdentity)
                    return ViloxActivationHitTestReject(error, ViloxActivationSwitchPart, nativeError);
                BOOL ownsPoint = [currentPoint[0] doubleValue] == point.x && [currentPoint[1] doubleValue] == point.y;
                if (!ownsPoint) {
                    NSError *candidateError = nil;
                    NSArray *candidates = ViloxCapturedActivationCandidates(part, &candidateError);
                    if (!candidateError)
                        for (NSArray *candidate in candidates)
                            if ([candidate[0] doubleValue] == point.x && [candidate[1] doubleValue] == point.y) ownsPoint = YES;
                }
                if (!ownsPoint) return ViloxActivationHitTestReject(error, ViloxActivationSwitchPart, nativeError);
            }
        }
        id hit = [client hitTestElement:target withPoint:eventPoint error:&nativeError];
        if (nativeError) return ViloxActivationHitTestReject(error, ViloxActivationHitError, nativeError);
        NSString *hitIdentity = ViloxAXIdentity(hit);
        if (!hitIdentity) {
            return ViloxActivationHitTestReject(error, ViloxActivationHitIdentity, nativeError);
        }
        NSNumber *reaches = nil;
        if ([hitIdentity isEqualToString:expectedIdentity] || (partIdentity && [hitIdentity isEqualToString:partIdentity])) {
            reaches = @YES;
        } else if ([hit processIdentifier] != [[(id)target accessibilityElement] processIdentifier]) {
            reaches = @NO;
        } else {
            // A hit outside the target subtree is a different AX target.
            // Related hits also need the public control/presentation semantics
            // above; ancestry alone does not establish AX activation ownership.
            id<XCUIElementSnapshot> root = [app snapshotWithError:error];
            ViloxHitTestOwnershipFacts ownership = {0};
            NSMutableArray *targetPath = [NSMutableArray new];
            NSMutableDictionary *occurrences = [NSMutableDictionary new];
            NSHashTable *ancestors = [NSHashTable hashTableWithOptions:NSPointerFunctionsStrongMemory | NSPointerFunctionsObjectPointerPersonality];
            if (!root || !ViloxHitTestOwnership(root, expectedIdentity, hitIdentity, [NSMutableArray new], [NSMutableArray new], targetPath, nil, occurrences, nil, ancestors,
                                               &ownership, error)) return ViloxActivationHitTestReject(error, ViloxActivationOwnershipTree, nativeError);
            if (ownership.targetCount == 0) return ViloxActivationHitTestReject(error, ViloxActivationTargetMissing, nativeError);
            if (ownership.targetCount != 1) return ViloxActivationHitTestReject(error, ViloxActivationTargetAlias, nativeError);
            if (ownership.hitCount == 0) {
                if (!ViloxControlOwnsRelatedHit(target, provenPart, hit, targetPath, occurrences, YES, source, app, geometry, eventPoint, error)) {
                    ViloxLogMissingHitParents(nativeElement, hit, partElement, source, app);
                    return ViloxActivationHitTestReject(error, ViloxActivationHitMissing, nativeError);
                }
                reaches = @YES;
            } else if (ownership.hitCount != 1) {
                return ViloxActivationHitTestReject(error, ViloxActivationHitAlias, nativeError);
            } else if (ownership.hitIsAncestor) {
                return ViloxActivationHitTestReject(error, ViloxActivationHitAncestor, nativeError);
            } else if (ownership.targetIsAncestor) {
                if (!ownership.targetOwnsPresentationHit &&
                    (target.elementType != XCUIElementTypeButton ||
                     !ViloxControlOwnsRelatedHit(target, nil, hit, targetPath, occurrences, NO, source, app, geometry, eventPoint, error)))
                    return ViloxActivationHitTestReject(error, ViloxActivationHitDescendant, nativeError);
                reaches = @YES;
            } else {
                reaches = @NO;
            }
        }
        NSDictionary *after = [self geometryForApplication:app error:error];
        if (!after) return ViloxActivationHitTestReject(error, ViloxActivationGeometryChanged, nativeError);
        if (![geometry isEqualToDictionary:after]) {
            if (error) *error = ViloxNativeError(@"XCTest activation geometry changed", ViloxNativeErrorCodeCaptureChanged);
            return nil;
        }
        NSLog(@"Vilox native diagnostic: event=activation_hit_test requestId=%@ outcome=%@", NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", reaches.boolValue ? @"target" : @"other");
        return reaches;
    } @catch (NSException *exception) {
        return ViloxActivationHitTestReject(error, ViloxActivationException, nativeError);
    }
}
+ (NSNumber *)scrollHitTestForElement:(XCUIElement *)element application:(XCUIApplication *)app point:(CGPoint)point
                    expectedIdentity:(NSString *)expectedIdentity fields:(NSSet<NSString *> *)fields
                       validateState:(BOOL (NS_NOESCAPE ^)(NSDictionary *, NSError **))validateState error:(NSError **)error {
    // This is gesture routing, not AX activation ownership. A native scroll
    // container may be non-visible as an AX element while its cells are visible.
    // Only a real daemon hit on the same unique region/subtree admits DOWN.
    NSNumber *(^unavailable)(NSString *) = ^NSNumber *(NSString *stage) {
        ViloxCaptureReject(error, stage);
        return nil;
    };
    NSNumber *(^changed)(NSString *) = ^NSNumber *(NSString *stage) {
        if (error) *error = ViloxNativeError(stage, ViloxNativeErrorCodeCaptureChanged);
        return nil;
    };
    @try {
        NSDictionary *geometry = [self geometryForApplication:app error:error];
        if (!geometry || !isfinite(point.x) || !isfinite(point.y))
            return unavailable(@"XCTest scroll hit-test geometry unavailable");
        if (![geometry[@"foreground"] boolValue]) return changed(@"XCTest scroll hit-test application changed");
        __attribute__((objc_precise_lifetime)) id source = nil;
        id<XCUIElementSnapshot> target = ViloxVisibleScrollTarget(element, app, expectedIdentity, @"before", &source, error);
        NSDictionary *visibility = target ? ViloxVisibilityAttributes(error) : nil;
        NSDictionary *facts = visibility ? ViloxSnapshotFacts(target, visibility,
            ViloxWantsField(fields, @"clickable"), fields, error) : nil;
        if (!facts || ![expectedIdentity isEqual:facts[@"identity"]] || app.state != XCUIApplicationStateRunningForeground) {
            if (error && !*error) *error = ViloxEventError(@"Captured native target identity changed");
            return nil;
        }
        // The source projection and hit-before consume this same fresh target.
        // The caller only compares frozen facts, so no extra target RPC can
        // mutate the snapshot between state validation and native routing.
        NSDictionary *state = @{@"node": ViloxSerializeCaptureNode(facts, @[], nil),
                                @"nativeFrame": facts[@"frame"], @"nativeIdentity": facts[@"identity"]};
        if (!validateState(state, error)) return nil;
        NSArray *frame = facts[@"frame"];
        CGRect expectedFrame = CGRectMake([frame[0] doubleValue], [frame[1] doubleValue],
                                          [frame[2] doubleValue], [frame[3] doubleValue]);
        if (!ViloxValidateScrollTarget(target, expectedIdentity, expectedFrame, point,
                                       XCUIElementTypeAny, @"before", error)) return nil;
        id nativeElement = [(id)target accessibilityElement];
        id client = [(id)XCUIDevice.sharedDevice accessibilityInterface];
        SEL selector = @selector(hitTestElement:withPoint:error:);
        NSMethodSignature *signature = [client methodSignatureForSelector:selector];
        if (![client respondsToSelector:selector] || !signature || signature.numberOfArguments != 5 ||
            strcmp(signature.methodReturnType, @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:2], @encode(id)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:3], @encode(CGPoint)) != 0 ||
            strcmp([signature getArgumentTypeAtIndex:4], @encode(NSError * __autoreleasing *)) != 0)
            return unavailable(@"XCTest scroll hit-test primitive unavailable");
        NSError *nativeError = nil;
        CGPoint eventPoint;
        if (!ViloxEventPoint(target, point, [geometry[@"orientation"] integerValue], &eventPoint, &nativeError))
            return unavailable(@"XCTest scroll hit-test transform unavailable");
        id hit = [client hitTestElement:target withPoint:eventPoint error:&nativeError];
        NSString *hitIdentity = nativeError ? nil : ViloxAXIdentity(hit);
        if (!hitIdentity) return unavailable(@"XCTest scroll hit-test identity unavailable");
        NSNumber *reaches = @NO;
        if ([hit processIdentifier] == [nativeElement processIdentifier]) {
            id<XCUIElementSnapshot> root = [app snapshotWithError:error];
            ViloxHitTestOwnershipFacts ownership = {0};
            NSMutableArray *targetPath = [NSMutableArray new], *hitPath = [NSMutableArray new];
            NSMutableDictionary *occurrences = [NSMutableDictionary new];
            NSMutableSet *targetSubtree = [NSMutableSet new];
            if (!root || !ViloxHitTestOwnership(root, expectedIdentity, hitIdentity, [NSMutableArray new], [NSMutableArray new],
                    targetPath, hitPath, occurrences, targetSubtree,
                    [NSHashTable hashTableWithOptions:NSPointerFunctionsStrongMemory | NSPointerFunctionsObjectPointerPersonality], &ownership, error))
                return unavailable(@"XCTest scroll hit-test hierarchy unavailable");
            NSLog(@"Vilox native diagnostic: event=scroll_hit_ownership requestId=%@ node_count=%lu target_count=%lu hit_count=%lu same_identity=%d target_is_ancestor=%d hit_is_ancestor=%d",
                NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"",
                (unsigned long)ownership.count, (unsigned long)ownership.targetCount, (unsigned long)ownership.hitCount,
                [hitIdentity isEqualToString:expectedIdentity], ownership.targetIsAncestor, ownership.hitIsAncestor);
            if (ownership.targetCount != 1 || ownership.hitCount > 1)
                return unavailable(@"XCTest scroll hit-test identity ambiguous");
            reaches = ownership.hitCount == 1 ?
                ViloxSnapshotScrollHitOwnsRegion(nativeElement, hit, source, targetPath, hitPath, occurrences, error) :
                ViloxScrollHitOwnsRegion(nativeElement, hit, source, client, occurrences, targetSubtree, error);
            if (!reaches) return nil;
        }
        nativeError = nil;
        id latestHit = [client hitTestElement:target withPoint:eventPoint error:&nativeError];
        NSString *latestIdentity = nativeError ? nil : ViloxAXIdentity(latestHit);
        BOOL identityEqual = latestIdentity && [latestIdentity isEqualToString:hitIdentity];
        BOOL nativeEqual = latestIdentity && [latestHit isEqual:hit];
        NSLog(@"Vilox native diagnostic: event=scroll_hit_bookend requestId=%@ identity_known=%d identity_equal=%d native_equal=%d",
            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", latestIdentity != nil, identityEqual, nativeEqual);
        if (!latestIdentity) return unavailable(@"XCTest scroll hit-test bookend unavailable");
        if (!identityEqual || !nativeEqual) return changed(@"XCTest scroll hit-test changed");
        __attribute__((objc_precise_lifetime)) id afterSource = nil;
        id<XCUIElementSnapshot> afterTarget = ViloxVisibleScrollTarget(element, app, expectedIdentity, @"after", &afterSource, error);
        if (!afterTarget || !ViloxValidateScrollTarget(afterTarget, expectedIdentity, expectedFrame, point,
                                                     target.elementType, @"after", error)) return nil;
        NSDictionary *after = [self geometryForApplication:app error:error];
        if (!after) return unavailable(@"XCTest scroll hit-test after geometry unavailable");
        if (![geometry isEqualToDictionary:after]) return changed(@"XCTest scroll hit-test geometry changed");
        NSLog(@"Vilox native diagnostic: event=scroll_hit_test requestId=%@ outcome=%@",
            NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] ?: @"", reaches.boolValue ? @"region" : @"other");
        return reaches;
    } @catch (NSException *exception) {
        return unavailable(@"XCTest scroll hit-test exception");
    }
}
+ (NSNumber *)keyboardFocusForElement:(XCUIElement *)element application:(XCUIApplication *)app expectedIdentity:(NSString *)expectedIdentity error:(NSError **)error {
    @try {
        if (app.state != XCUIApplicationStateRunningForeground) {
            if (error) *error = ViloxEventError(@"Keyboard target application is no longer foreground");
            return nil;
        }
        id<XCUIElementSnapshot> snapshot = [element snapshotWithError:error];
        if (!snapshot || ![ViloxSnapshotIdentity(snapshot) isEqualToString:expectedIdentity] ||
            !ViloxEditableType(snapshot.elementType) || !snapshot.enabled ||
            !ViloxHasTypedGetter(snapshot, @selector(hasKeyboardFocus), @encode(BOOL)) ||
            app.state != XCUIApplicationStateRunningForeground) {
            if (error && !*error) *error = ViloxEventError(@"Captured keyboard target unavailable");
            return nil;
        }
        // Keyboard admission needs this bound editor's current focus, not a
        // full value query, visibility hierarchy or unrelated field stability.
        return @([(id)snapshot hasKeyboardFocus]);
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"Captured keyboard focus unavailable");
        return nil;
    }
}
+ (NSDictionary *)textStateForElement:(XCUIElement *)element application:(XCUIApplication *)app expectedValue:(NSString *)expectedValue latestValue:(BOOL)latestValue error:(NSError **)error {
    @try {
        if (app.state != XCUIApplicationStateRunningForeground) {
            if (error) *error = ViloxEventError(@"Captured editable target snapshot unavailable");
            return nil;
        }
        id<XCUIElementSnapshot> beforeSnapshot = [element snapshotWithError:error];
        NSDictionary *before = beforeSnapshot ? ViloxEditableValueFacts(beforeSnapshot, error) : nil;
        NSDictionary *full = before ? ViloxCompleteEditableFacts(element, before, NO, error) : nil;
        id<XCUIElementSnapshot> afterSnapshot = full ? [element snapshotWithError:error] : nil;
        NSDictionary *after = afterSnapshot ? ViloxEditableValueFacts(afterSnapshot, error) : nil;
        NSDictionary *fullAfter = after ? ViloxCompleteEditableFacts(element, after, NO, error) : nil;
        // Focus admits the next input event in NativeExecutor. A completed
        // edit may itself blur, disable or move this editor; those changes do
        // not invalidate its value. Bind readback to the same native editor,
        // and keep complete raw-value confirmation separate from hit testing.
        if (!ViloxSameEditableValueTarget(before, full) || !ViloxSameEditableValueTarget(full, fullAfter) ||
            !ViloxSameEditableValueTarget(fullAfter, after) ||
            app.state != XCUIApplicationStateRunningForeground) {
            NSLog(@"Vilox native diagnostic: event=text_state_rejected target=%d,%d,%d foreground=%d",
                  ViloxSameEditableValueTarget(before, full), ViloxSameEditableValueTarget(full, fullAfter),
                  ViloxSameEditableValueTarget(fullAfter, after), app.state == XCUIApplicationStateRunningForeground);
            if (error) *error = ViloxEventError(@"Captured editable target changed during value read");
            return nil;
        }
        BOOL secure = [full[@"type"] unsignedIntegerValue] == XCUIElementTypeSecureTextField;
        // Event synthesis may finish while the App is still applying the last
        // characters. Postconditions use the latest complete snapshot of the
        // same editor; preflight still requires an unchanged value throughout.
        NSString *text = latestValue || expectedValue != nil ? ViloxCanonicalReadValue(after, fullAfter, fullAfter, after) :
            ViloxCanonicalReadValue(before, full, fullAfter, after);
        if (!text) {
            if (error) *error = ViloxEventError(secure ? @"Native secure text state unavailable" : @"Native complete text value unavailable");
            return nil;
        }
        // A secure editor exposes masked content, not the supplied password.
        // Its observable postcondition is empty/nonempty, never raw equality.
        if (expectedValue && (secure ? (expectedValue.length == 0) != (text.length == 0) : ![text isEqualToString:expectedValue])) {
            if (error) *error = ViloxEventError(@"Native text postcondition was not confirmed");
            return nil;
        }
        BOOL empty = text.length == 0;
        // This is the observed complete native string's unit count, including
        // a secure field's masking. It is not a claim about password length;
        // only a later empty-value read can confirm deletion actually finished.
        NSMutableDictionary *state = [@{@"nativeIdentity": fullAfter[@"identity"], @"focused": fullAfter[@"focused"],
                                        @"secure": @(secure), @"empty": @(empty), @"deletionUnits": @(text.length)} mutableCopy];
        if (!secure) state[@"value"] = text;
        return state;
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"Native text state exception");
        return nil;
    }
}
// Only record preparation crosses this boundary. Capability probes already
// construct event-space records and do not query or launch the target App.
+ (NSArray<NSValue *> *)eventSynthesisPointsForApplication:(XCUIApplication *)app points:(NSArray<NSValue *> *)points
                                            orientation:(NSInteger)orientation error:(NSError **)error {
    @try {
        id<XCUIElementSnapshot> snapshot = [app snapshotWithError:error];
        if (!snapshot || (error && *error)) {
            if (error && !*error) ViloxCaptureReject(error, @"XCTest input coordinate context changed");
            return nil;
        }
        id nativeElement = [(id)snapshot accessibilityElement];
        // Both snapshot context references are weak in XCTest. Keep the current
        // process alive through every point conversion and the orientation fence.
        __attribute__((objc_precise_lifetime)) id source = ViloxSnapshotAttributeDataSource([app query], nativeElement, error);
        if (!source || !ViloxAttachSnapshotAttributeDataSource(snapshot, nativeElement, source, app, error)) return nil;
        if ([(id)app interfaceOrientation] != orientation) {
            if (error && !*error) ViloxCaptureReject(error, @"XCTest input coordinate context changed");
            return nil;
        }
        NSMutableArray *result = [NSMutableArray new];
        for (NSValue *value in points) {
            CGPoint point;
            if (!ViloxEventPoint(snapshot, value.CGPointValue, orientation, &point, error)) return nil;
            [result addObject:[NSValue valueWithCGPoint:point]];
        }
        if ([(id)app interfaceOrientation] != orientation) {
            ViloxCaptureReject(error, @"XCTest input coordinate orientation changed");
            return nil;
        }
        return [result copy];
    } @catch (NSException *exception) {
        ViloxCaptureReject(error, @"XCTest input coordinate transform exception");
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
        if ([operation isEqualToString:@"text"] || [operation isEqualToString:@"caretEnd"] || [operation isEqualToString:@"clearText"]) {
            if (!ViloxRequires(allocated, @[@"initForTextInput", @"typeText:atOffset:typingSpeed:shouldRedact:"])) {
                if (error) *error = ViloxEventError(@"XCTest text primitive unavailable");
                return nil;
            }
            path = [allocated initForTextInput];
            if ([operation isEqualToString:@"text"] || [operation isEqualToString:@"clearText"]) {
                // clearText receives one prebounded deletion string from the
                // same complete editor value, not a selection shortcut. Its
                // completion still needs an independent empty-value readback.
                [path typeText:text atOffset:0 typingSpeed:120 shouldRedact:NO];
            }
            else {
                if (!ViloxRequires(path, @[@"typeKey:modifiers:atOffset:", @"setModifiers:mergeWithCurrentModifierFlags:atOffset:"])) {
                    if (error) *error = ViloxEventError(@"XCTest text selection primitive unavailable");
                    return nil;
                }
                [path typeKey:XCUIKeyboardKeyDownArrow modifiers:XCUIKeyModifierCommand atOffset:0];
                [path setModifiers:0 mergeWithCurrentModifierFlags:NO atOffset:0.025];
            }
        } else {
            if (!ViloxRequires(allocated, @[@"initForTouchAtPoint:offset:", @"moveToPoint:atOffset:", @"liftUpAtOffset:"])) {
                if (error) *error = ViloxEventError(@"XCTest touch primitive unavailable");
                return nil;
            }
            path = [allocated initForTouchAtPoint:point offset:0];
            double hold = [operation isEqualToString:@"drag"] ? 0.55 : 0;
            if (hold > 0) [path moveToPoint:point atOffset:hold];
            if ([operation isEqualToString:@"swipe"] || [operation isEqualToString:@"drag"]) [path moveToPoint:end atOffset:hold + duration];
            [path liftUpAtOffset:[operation isEqualToString:@"longPress"] ? duration : hold + duration + 0.025];
        }
        if (!path) {
            if (error) *error = ViloxEventError(@"XCTest event path creation failed");
            return nil;
        }
        record = [record initWithName:@"Vilox managed input" interfaceOrientation:orientation];
        [record addPointerEventPath:path];
        if ([operation isEqualToString:@"doubleTap"]) {
            // A touch path ends at liftUp; reopening it does not create a
            // second contact. Separate non-overlapping paths share this one
            // record, captured point and native completion.
            id secondTap = [[pathClass alloc] initForTouchAtPoint:point offset:duration + 0.125];
            if (!secondTap) {
                if (error) *error = ViloxEventError(@"XCTest double tap path creation failed");
                return nil;
            }
            [secondTap liftUpAtOffset:duration + 0.175];
            [record addPointerEventPath:secondTap];
        }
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
+ (id)pinchRecordWithStartPoints:(NSArray<NSValue *> *)startPoints endPoints:(NSArray<NSValue *> *)endPoints
                duration:(double)duration orientation:(NSInteger)orientation error:(NSError **)error {
    @try {
        Class pathClass = NSClassFromString(@"XCPointerEventPath");
        id record = [NSClassFromString(@"XCSynthesizedEventRecord") alloc];
        if (startPoints.count != 2 || endPoints.count != 2 ||
            !ViloxRequires(record, @[@"initWithName:interfaceOrientation:", @"addPointerEventPath:"]) ||
            !ViloxRequires([pathClass alloc], @[@"initForTouchAtPoint:offset:", @"moveToPoint:atOffset:", @"liftUpAtOffset:"]) ||
            !ViloxRequires([(id)XCUIDevice.sharedDevice eventSynthesizer], @[@"synthesizeEvent:completion:"])) {
            if (error) *error = ViloxEventError(@"XCTest multi-contact primitive unavailable");
            return nil;
        }
        record = [record initWithName:@"Vilox managed pinch" interfaceOrientation:orientation];
        for (NSUInteger index = 0; index < 2; index++) {
            CGPoint start = startPoints[index].CGPointValue, end = endPoints[index].CGPointValue;
            if (!isfinite(start.x) || !isfinite(start.y) || !isfinite(end.x) || !isfinite(end.y)) {
                if (error) *error = ViloxEventError(@"XCTest pinch coordinates invalid");
                return nil;
            }
            id path = [[pathClass alloc] initForTouchAtPoint:start offset:0];
            [path moveToPoint:end atOffset:duration];
            [path liftUpAtOffset:duration + 0.025];
            [record addPointerEventPath:path];
        }
        return record;
    } @catch (NSException *exception) {
        if (error) *error = ViloxEventError(@"XCTest pinch preparation exception before dispatch");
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
        // The daemon may already have accepted the event. Report the failure
        // without replaying the submitted record.
        if (error) *error = ViloxEventError(@"XCTest dispatch exception after submission");
        return NO;
    }
}
+ (NSDictionary *)lifecycle:(NSString *)operation application:(XCUIApplication *)app
                   timeout:(NSTimeInterval)timeout error:(NSError **)error {
    uint64_t budgetStarted = mach_absolute_time();
    BOOL completed = NO;
    BOOL invoking = NO;
    NSString *trace = ([operation isEqualToString:@"launch"] || [operation isEqualToString:@"activateApp"] || [operation isEqualToString:@"terminate"])
        ? NSThread.currentThread.threadDictionary[@"ViloxExecutionTrace"] : nil;
    uint64_t started = trace.length ? mach_absolute_time() : 0;
    ViloxLifecycleSpan primitive = {0}, initialState = {0}, transitionWait = {0}, finalStateRead = {0};
    BOOL exceptionCaught = NO;
    uint64_t exceptionAt = 0;
    NSString *issue = nil;
    @try {
        XCUIApplicationState finalState;
        XCUIApplicationState expectedState;
        if ([operation isEqualToString:@"launch"]) {
            invoking = YES;
            if (started) primitive.started = mach_absolute_time();
            [app launch];
            if (started) primitive.finished = mach_absolute_time();
            issue = ViloxCurrentCommandIssue();
            if (issue) return @{@"dispatched": @YES, @"confirmed": @NO, @"issue": issue};
            expectedState = XCUIApplicationStateRunningForeground;
        } else if ([operation isEqualToString:@"activateApp"]) {
            invoking = YES;
            if (started) primitive.started = mach_absolute_time();
            // Management activation preserves an existing process. XCTest
            // starts a stopped App itself; this is not the background-resume
            // primitive, which requires that the original App stayed alive.
            [app activate];
            if (started) primitive.finished = mach_absolute_time();
            issue = ViloxCurrentCommandIssue();
            if (issue) return @{@"dispatched": @YES, @"confirmed": @NO, @"issue": issue};
            expectedState = XCUIApplicationStateRunningForeground;
        } else if ([operation isEqualToString:@"terminate"]) {
            invoking = YES;
            if (started) primitive.started = mach_absolute_time();
            [app terminate];
            if (started) primitive.finished = mach_absolute_time();
            issue = ViloxCurrentCommandIssue();
            if (issue) return @{@"dispatched": @YES, @"confirmed": @NO, @"issue": issue};
            expectedState = XCUIApplicationStateNotRunning;
        } else if ([operation isEqualToString:@"background"]) {
            invoking = YES;
            // Backgrounding is a destination change, not a physical button
            // event. Current XCTest may return from Home with the App still
            // foreground; activate the system desktop through its lifecycle API.
            [[[XCUIApplication alloc] initWithBundleIdentifier:@"com.apple.springboard"] activate];
            completed = YES;
            issue = ViloxCurrentCommandIssue();
            if (issue) return @{@"dispatched": @YES, @"confirmed": @NO, @"issue": issue};
            finalState = app.state;
            BOOL confirmed = finalState == XCUIApplicationStateRunningBackground || finalState == XCUIApplicationStateRunningBackgroundSuspended;
            NSLog(@"Vilox native diagnostic: background_desktop state=%ld confirmed=%d", (long)finalState, confirmed);
            return @{@"dispatched": @YES, @"confirmed": @(confirmed)};
        } else if ([operation isEqualToString:@"activate"]) {
            finalState = app.state;
            if (finalState != XCUIApplicationStateRunningBackground && finalState != XCUIApplicationStateRunningBackgroundSuspended) {
                return @{@"dispatched": @NO, @"confirmed": @NO};
            }
            invoking = YES;
            [app activate];
            issue = ViloxCurrentCommandIssue();
            if (issue) return @{@"dispatched": @YES, @"confirmed": @NO, @"issue": issue};
            expectedState = XCUIApplicationStateRunningForeground;
        } else {
            return @{@"dispatched": @NO, @"confirmed": @NO};
        }
        completed = YES;
        if (started) initialState.started = mach_absolute_time();
        finalState = app.state;
        if (started) initialState.finished = mach_absolute_time();
        BOOL confirmed = finalState == expectedState;
        if (!confirmed) {
            // The primitive spends the same original command budget as its
            // state confirmation. Await only its remaining time, without
            // dispatching again or adding a separate transition deadline.
            NSTimeInterval remaining = timeout - ViloxCaptureMilliseconds(budgetStarted, mach_absolute_time()) / 1000.0;
            if (remaining > 0) {
                if (started) transitionWait.started = mach_absolute_time();
                confirmed = [app waitForState:expectedState timeout:remaining];
                if (started) transitionWait.finished = mach_absolute_time();
            }
            if (started) finalStateRead.started = mach_absolute_time();
            finalState = app.state;
            if (started) finalStateRead.finished = mach_absolute_time();
            confirmed = confirmed && finalState == expectedState;
        }
        issue = ViloxCurrentCommandIssue();
        if (issue) return @{@"dispatched": @YES, @"confirmed": @NO, @"issue": issue};
        NSLog(@"Vilox native diagnostic: event=lifecycle_state operation=%@ after=%ld confirmed=%d", operation, (long)finalState, confirmed);
        return @{@"dispatched": @YES, @"confirmed": @(confirmed)};
    } @catch (NSException *exception) {
        if (started) exceptionAt = mach_absolute_time();
        exceptionCaught = YES;
        // The synchronous native primitive already returned. A failed state
        // readback must not erase its completion and strand the input lane.
        if (completed) return @{@"dispatched": @YES, @"confirmed": @NO};
        if (!invoking) return @{@"dispatched": @NO, @"confirmed": @NO};
        if (error) *error = ViloxEventError(@"XCTest lifecycle exception after dispatch");
        return nil;
    } @finally {
        if (started) {
            // End every span before emitting diagnostics. Total is inclusive;
            // it must not be added to its child spans or native.execute.
            uint64_t ended = mach_absolute_time();
            uint64_t sdkEnded = exceptionAt ? exceptionAt : ended;
            ViloxLifecycleLogSpan(trace, operation, "primitive", primitive, sdkEnded);
            ViloxLifecycleLogSpan(trace, operation, "initial_state", initialState, sdkEnded);
            ViloxLifecycleLogSpan(trace, operation, "transition_wait", transitionWait, sdkEnded);
            ViloxLifecycleLogSpan(trace, operation, "final_state", finalStateRead, sdkEnded);
            unsigned long long duration = (unsigned long long)llround(ViloxCaptureMilliseconds(started, ended) * 1000000.0);
            NSLog(@"Vilox execution_timing requestId=%@ stage=native.lifecycle.total operation=%@ duration_ns=%llu exception=%d",
                  trace, operation, duration, exceptionCaught);
        }
    }
}
+ (BOOL)confirmBackgroundForApplication:(XCUIApplication *)app timeout:(NSTimeInterval)timeout {
    @try {
        // Verify the target's actual transition after desktop activation;
        // dispatch completion alone does not prove the target stayed running.
        NSPredicate *background = [NSPredicate predicateWithBlock:^BOOL(id observed, NSDictionary *bindings) {
            (void)bindings;
            XCUIApplicationState state = [(XCUIApplication *)observed state];
            return state == XCUIApplicationStateRunningBackground || state == XCUIApplicationStateRunningBackgroundSuspended;
        }];
        XCTNSPredicateExpectation *expectation = [[XCTNSPredicateExpectation alloc] initWithPredicate:background object:app];
        XCTWaiterResult result = [XCTWaiter waitForExpectations:@[expectation] timeout:timeout];
        XCUIApplicationState finalState = app.state;
        NSLog(@"Vilox native diagnostic: background_confirmation waiter=%ld state=%ld", (long)result, (long)finalState);
        return result == XCTWaiterResultCompleted &&
            (finalState == XCUIApplicationStateRunningBackground || finalState == XCUIApplicationStateRunningBackgroundSuspended);
    } @catch (NSException *exception) {
        // Desktop activation already returned. A failed read must not turn
        // its known completion into an unknown input or dispatch again.
        NSLog(@"Vilox native diagnostic: background_confirmation exception=%@", exception.name);
        return NO;
    }
}
@end
