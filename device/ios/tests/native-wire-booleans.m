#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <math.h>
#import <string.h>

typedef NS_ENUM(NSUInteger, XCUIElementType) {
    XCUIElementTypeAny, XCUIElementTypeOther, XCUIElementTypeTextField, XCUIElementTypeTextView,
    XCUIElementTypeSearchField, XCUIElementTypeSecureTextField, XCUIElementTypeSwitch
};
typedef NS_ENUM(NSUInteger, XCUIApplicationState) {
    XCUIApplicationStateNotRunning, XCUIApplicationStateRunningBackground,
    XCUIApplicationStateRunningForeground
};
enum { UIInterfaceOrientationPortrait = 1, UIInterfaceOrientationLandscapeRight = 4 };

@protocol XCUIElementSnapshot <NSObject>
@property(nonatomic, readonly, copy) NSArray<id<XCUIElementSnapshot>> *children;
@property(nonatomic, readonly) CGRect frame;
@property(nonatomic, readonly, copy) id value;
@property(nonatomic, readonly, copy) NSString *identifier;
@property(nonatomic, readonly, copy) NSString *label;
@property(nonatomic, readonly, copy) NSString *placeholderValue;
@property(nonatomic, readonly) XCUIElementType elementType;
@property(nonatomic, readonly) BOOL enabled;
@property(nonatomic, readonly) BOOL selected;
@end

@interface XCUIElementQuery : NSObject
@property(nonatomic, strong) id<XCUIElementSnapshot> snapshot;
@property(nonatomic, copy) NSArray *snapshots;
@property(nonatomic) NSUInteger reads;
- (id<XCUIElementSnapshot>)uniqueMatchingSnapshotWithError:(NSError **)error;
@end
@implementation XCUIElementQuery
- (id<XCUIElementSnapshot>)uniqueMatchingSnapshotWithError:(NSError **)error {
    self.reads++;
    if (!self.snapshots) return self.snapshot;
    id snapshot = self.reads <= self.snapshots.count ? self.snapshots[self.reads - 1] : NSNull.null;
    if (snapshot != NSNull.null) return snapshot;
    if (error) *error = [NSError errorWithDomain:@"controlled-XCTest-query" code:1 userInfo:nil];
    return nil;
}
@end

@interface XCUIElement : NSObject
@property(nonatomic, strong) XCUIElementQuery *query;
@property(nonatomic, strong) id<XCUIElementSnapshot> snapshot;
@property(nonatomic, copy) NSArray *snapshots;
@property(nonatomic) NSUInteger reads;
- (id<XCUIElementSnapshot>)snapshotWithError:(NSError **)error;
@end
@implementation XCUIElement
- (id<XCUIElementSnapshot>)snapshotWithError:(NSError **)error {
    self.reads++;
    if (!self.snapshots) return self.snapshot;
    id snapshot = self.reads <= self.snapshots.count ? self.snapshots[self.reads - 1] : NSNull.null;
    if (snapshot != NSNull.null) return snapshot;
    if (error) *error = [NSError errorWithDomain:@"controlled-XCTest-snapshot" code:1 userInfo:nil];
    return nil;
}
@end

@interface XCUIApplication : NSObject
@property(nonatomic) XCUIApplicationState state;
@property(nonatomic) CGRect frame;
@property(nonatomic) NSInteger interfaceOrientation;
@end
@implementation XCUIApplication
@end

static NSError *ViloxEventError(NSString *reason) {
    return [NSError errorWithDomain:@"wire-boolean-test" code:1 userInfo:@{NSLocalizedDescriptionKey: reason}];
}
// Production capture, value and identity functions are extracted unchanged.
#include "NativeWireHelpers.inc"

@interface AXFixture : NSObject
@property(nonatomic) int processIdentifier;
@property(nonatomic) unsigned long long originPlatform;
@property(nonatomic) unsigned long long elementOrHash;
@property(nonatomic) unsigned long long elementID;
@property(nonatomic, copy) NSData *token;
@end
@implementation AXFixture
@end

@interface HitFixture : NSObject
@property(nonatomic) CGPoint hitPoint;
@property(nonatomic, getter=isHittable) BOOL hittable;
@end
@implementation HitFixture
@end

@interface SnapshotFixture : NSObject <XCUIElementSnapshot>
@property(nonatomic, copy) NSArray<id<XCUIElementSnapshot>> *children;
@property(nonatomic) CGRect frame;
@property(nonatomic, copy) id value;
@property(nonatomic, copy) NSString *identifier;
@property(nonatomic, copy) NSString *label;
@property(nonatomic, copy) NSString *placeholderValue;
@property(nonatomic) XCUIElementType elementType;
@property(nonatomic) BOOL enabled;
@property(nonatomic) BOOL selected;
@property(nonatomic) BOOL hasKeyboardFocus;
@property(nonatomic) BOOL isTruncatedValue;
@property(nonatomic) NSUInteger valueReads;
@property(nonatomic) BOOL forbidValue;
@property(nonatomic) BOOL hideFocus;
@property(nonatomic, strong) AXFixture *accessibilityElement;
@property(nonatomic, copy) NSDictionary *additionalAttributes;
@property(nonatomic, strong) HitFixture *hit;
@property(nonatomic) NSUInteger hitPointReads;
@property(nonatomic) BOOL forbidHitPoint;
@property(nonatomic) BOOL hideHitPoint;
@property(nonatomic) BOOL forbidPresentation;
@property(nonatomic, strong) NSMutableString *valueCache;
@property(nonatomic, strong) NSMutableString *identifierCache;
@end
@implementation SnapshotFixture
- (NSString *)identifier {
    if (self.valueCache) [self.valueCache appendString:@"-later"];
    return self.identifierCache ?: _identifier;
}
- (NSString *)placeholderValue {
    if (self.identifierCache) [self.identifierCache appendString:@"-later"];
    return _placeholderValue;
}
@synthesize value = _value;
@synthesize frame = _frame, label = _label, enabled = _enabled, selected = _selected;
- (CGRect)frame {
    if (self.forbidPresentation) [NSException raise:@"UnrequestedFrame" format:@"value read requested geometry"];
    return _frame;
}
- (NSString *)label {
    if (self.forbidPresentation) [NSException raise:@"UnrequestedLabel" format:@"value read requested a label"];
    return _label;
}
- (BOOL)enabled {
    if (self.forbidPresentation) [NSException raise:@"UnrequestedEnabled" format:@"value read requested enabled state"];
    return _enabled;
}
- (BOOL)selected {
    if (self.forbidPresentation) [NSException raise:@"UnrequestedSelection" format:@"value read requested selection"];
    return _selected;
}
- (id)value {
    self.valueReads++;
    if (self.forbidValue) [NSException raise:@"UnrequestedValue" format:@"scalar read requested an unrelated value"];
    return self.valueCache ?: _value;
}
- (id)hitPoint:(NSError **)error {
    (void)error; self.hitPointReads++;
    if (self.forbidHitPoint) [NSException raise:@"ForbiddenHitPoint" format:@"readiness read a hit point"];
    return self.hit;
}
- (BOOL)respondsToSelector:(SEL)selector {
    return !(self.hideHitPoint && selector == @selector(hitPoint:)) &&
        !(self.hideFocus && selector == @selector(hasKeyboardFocus)) && [super respondsToSelector:selector];
}
@end

// Only the AX transport and node serialization are controlled here. The
// production target-state method and scalar getter plan execute unchanged.
static SnapshotFixture *targetVisibleSnapshot;
static NSUInteger targetDepth;
static id ViloxSnapshotAttributeDataSource(id query, id root, NSError **error) {
    (void)error;
    NSCAssert(query && root, @"target read must retain its native query and root");
    return query;
}
static NSDictionary *ViloxVisibilityAttributes(NSError **error) {
    (void)error; return @{@"key": @42};
}
static id<XCUIElementSnapshot> ViloxVisibleSnapshot(id root, NSDictionary *attributes, id source, id app, NSUInteger depth, NSError **error) {
    (void)error;
    NSCAssert(root && attributes && source && app, @"target snapshot must keep its owning AX source");
    targetDepth = depth;
    return targetVisibleSnapshot;
}
static NSDictionary *ViloxSerializeCaptureNode(NSDictionary *facts, NSArray *children, NSString *text) {
    (void)text;
    NSCAssert(children.count == 0, @"single-target preflight cannot serialize descendants");
    return facts;
}

@interface NativeWireEvents : NSObject
@end
@implementation NativeWireEvents
#include "NativeWireGeometry.inc"
#include "NativeWireTextState.inc"
#include "NativeWireTargetState.inc"
@end

static NSUInteger checks;
static void require(BOOL value, NSString *message) {
    checks++;
    if (!value) { fprintf(stderr, "Native boolean wire check failed: %s\n", message.UTF8String); exit(1); }
}
static void requireBoolean(NSDictionary *object, NSString *key, BOOL expected) {
    NSNumber *value = object[key];
    require(value && CFGetTypeID((__bridge CFTypeRef)value) == CFBooleanGetTypeID(), @"producer must provide CFBoolean");
    require(value.boolValue == expected, @"boolean retains native fact");
    NSError *error = nil;
    NSData *wire = [NSJSONSerialization dataWithJSONObject:@{key: value} options:NSJSONWritingSortedKeys error:&error];
    NSString *json = [[NSString alloc] initWithData:wire encoding:NSUTF8StringEncoding];
    NSString *expectedJSON = [NSString stringWithFormat:@"{\"%@\":%@}", key, expected ? @"true" : @"false"];
    require(error == nil && [json isEqualToString:expectedJSON], @"wire must contain JSON boolean, never integer");
}

static SnapshotFixture *textSnapshot(NSString *value, BOOL truncated, BOOL focused) {
    AXFixture *ax = [AXFixture new]; ax.processIdentifier = 123; ax.elementID = 9;
    SnapshotFixture *snapshot = [SnapshotFixture new];
    snapshot.accessibilityElement = ax; snapshot.frame = CGRectMake(10, 20, 100, 30);
    snapshot.identifier = @"field"; snapshot.label = @"Field"; snapshot.placeholderValue = @"Enter text";
    snapshot.value = value; snapshot.elementType = XCUIElementTypeTextField; snapshot.enabled = YES;
    snapshot.hasKeyboardFocus = focused; snapshot.isTruncatedValue = truncated;
    return snapshot;
}

static XCUIElement *textElement(SnapshotFixture *before, SnapshotFixture *after, NSArray *complete) {
    XCUIElement *element = [XCUIElement new];
    element.snapshots = @[before, after];
    element.query = [XCUIElementQuery new]; element.query.snapshots = complete ?: @[];
    return element;
}

static void requireReads(XCUIElement *element, NSUInteger standard, NSUInteger complete) {
    require(element.reads == standard, @"text-state reads only the required standard snapshots");
    require(element.query.reads == complete, @"complete values never add unnecessary queries");
}

static void checkTextState(XCUIApplication *app) {
    SnapshotFixture *idOnly = textSnapshot(@"unrequested editor content", YES, YES);
    idOnly.forbidValue = YES; idOnly.hideFocus = YES;
    idOnly.additionalAttributes = @{@42: @YES};
    idOnly.hit = [HitFixture new]; idOnly.hit.hittable = YES; idOnly.hit.hitPoint = CGPointMake(20, 25);
    targetVisibleSnapshot = idOnly; targetDepth = NSNotFound;
    XCUIElement *idElement = textElement(idOnly, idOnly, nil);
    NSError *targetError = nil;
    NSDictionary *idState = [NativeWireEvents targetStateForElement:idElement application:app
        fields:[NSSet setWithArray:@[@"id", @"enabled", @"visible", @"clickable"]] error:&targetError];
    require(idState != nil && targetError == nil && idOnly.valueReads == 0 && idElement.query.reads == 0,
            @"ID-only target preflight never requests or completes unrelated editable content");
    require(targetDepth == 0 && idOnly.hitPointReads == 1 && [idState[@"hitPoint"] isEqual:@[@20, @25]],
            @"single-target scalar reads keep maxDepth zero and the actual native hit point");
    require(idState[@"node"][@"focused"] == nil && idState[@"node"][@"selected"] == nil,
            @"ID-only input guards do not consume unrelated focus or selection");
    idOnly.hideFocus = NO;
    idElement = textElement(idOnly, idOnly, nil); targetError = nil;
    require([NativeWireEvents targetStateForElement:idElement application:app
        fields:[NSSet setWithObject:@"text"] error:&targetError] == nil && targetError != nil,
            @"requested text still rejects its failing native value getter");
    idOnly.forbidValue = NO;
    SnapshotFixture *replacementTarget = textSnapshot(@"different", NO, YES);
    replacementTarget.accessibilityElement.elementID = 100;
    replacementTarget.additionalAttributes = @{@42: @YES}; replacementTarget.hit = idOnly.hit;
    targetVisibleSnapshot = replacementTarget;
    idElement = textElement(idOnly, idOnly, nil); targetError = nil;
    require([NativeWireEvents targetStateForElement:idElement application:app
        fields:[NSSet setWithObject:@"id"] error:&targetError] == nil && targetError != nil,
            @"reducing scalar reads cannot authorize a replaced native AX target");
    for (NSNumber *focused in @[@NO, @YES]) {
        SnapshotFixture *snapshot = textSnapshot(@"unrequested", YES, focused.boolValue);
        XCUIElement *element = textElement(snapshot, snapshot, nil);
        NSNumber *value = [NativeWireEvents keyboardFocusForElement:element application:app
                                                  expectedIdentity:ViloxSnapshotIdentity(snapshot) error:nil];
        require(value != nil && value.boolValue == focused.boolValue, @"keyboard focus is a current native BOOL");
        requireReads(element, 1, 0);
        require(snapshot.valueReads == 0, @"keyboard admission never requests the editor's value");
        require([NativeWireEvents keyboardFocusForElement:element application:app expectedIdentity:@"foreign" error:nil] == nil,
                @"a focus result cannot inherit another captured target identity");
    }
    SnapshotFixture *disabled = textSnapshot(@"value", NO, YES); disabled.enabled = NO;
    XCUIElement *disabledElement = textElement(disabled, disabled, nil);
    require([NativeWireEvents keyboardFocusForElement:disabledElement application:app
                                     expectedIdentity:ViloxSnapshotIdentity(disabled) error:nil] == nil,
            @"a disabled editor cannot authorize keyboard input");
    SnapshotFixture *covered = textSnapshot(@"unrequested", YES, YES);
    covered.forbidValue = YES; covered.hideHitPoint = YES;
    covered.additionalAttributes = @{@42: @NO};
    targetVisibleSnapshot = covered;
    XCUIElement *coveredElement = textElement(covered, covered, nil);
    targetError = nil;
    NSDictionary *keyboardState = [NativeWireEvents targetStateForElement:coveredElement application:app
        fields:[NSSet setWithArray:@[@"id", @"enabled", @"visible", @"focused"]] error:&targetError];
    require(keyboardState != nil && targetError == nil && covered.hitPointReads == 0 && covered.valueReads == 0,
            @"focused keyboard admission needs neither hit-point ABI nor unrelated editor value");
    requireBoolean(keyboardState[@"node"], @"focused", YES);
    requireBoolean(keyboardState[@"node"], @"visible", NO);
    require(keyboardState[@"hitPoint"] == NSNull.null && keyboardState[@"node"][@"clickable"] == nil,
            @"keyboard admission preserves unknown clickability and never invents a point");
    require([[NativeWireEvents keyboardFocusForElement:coveredElement application:app
                                     expectedIdentity:ViloxSnapshotIdentity(covered) error:nil] boolValue],
            @"the same enabled editor can retain keyboard focus while visually covered");
    SnapshotFixture *scalar = textSnapshot(@"unrelated long editor value", NO, YES);
    scalar.forbidValue = YES;
    NSDictionary *focusFacts = ViloxSnapshotFacts(scalar, nil, NO, [NSSet setWithObject:@"focused"], nil);
    require(focusFacts != nil && scalar.valueReads == 0 && focusFacts[@"value"] == nil && focusFacts[@"truncated"] == nil,
            @"focus-only capture never evaluates the editor value or its truncation");
    requireBoolean(focusFacts, @"focused", YES);
    requireBoolean(focusFacts, @"enabled", YES);
    scalar.hideFocus = YES;
    NSDictionary *enabledFacts = ViloxSnapshotFacts(scalar, nil, NO, [NSSet setWithObject:@"enabled"], nil);
    require(enabledFacts != nil && scalar.valueReads == 0 && enabledFacts[@"focused"] == nil,
            @"enabled-only capture does not require an unused focus primitive");
    requireBoolean(enabledFacts, @"enabled", YES);
    require(ViloxSnapshotFacts(scalar, nil, NO, [NSSet setWithObject:@"focused"], nil) == nil,
            @"a requested unavailable focus getter still fails");
    scalar.hideFocus = NO;
    require(ViloxSnapshotFacts(scalar, nil, NO, [NSSet setWithObject:@"text"], nil) == nil && scalar.valueReads == 1,
            @"text demand cannot bypass the actual value getter or swallow its failure");
    for (NSNumber *focus in @[@NO, @YES]) {
        SnapshotFixture *before = textSnapshot(@"value", NO, focus.boolValue);
        SnapshotFixture *after = textSnapshot(@"value", NO, focus.boolValue);
        XCUIElement *element = textElement(before, after, nil);
        NSError *error = nil;
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:&error];
        NSDictionary *semantic = ViloxSnapshotFacts(before, nil, NO, nil, &error);
        require([ViloxCanonicalReadValue(semantic, semantic, semantic, semantic) isEqualToString:@"value"],
                @"semantic value selection consumes the actual frozen native facts");
        require(state != nil && error == nil, @"stable focused and unfocused complete fields are readable");
        requireBoolean(state, @"focused", focus.boolValue);
        require([state[@"value"] isEqualToString:@"value"], @"stable text value remains exact");
        requireReads(element, 2, 0);

        after.hasKeyboardFocus = !focus.boolValue;
        element = textElement(before, after, nil); error = nil;
        state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:&error];
        require(state != nil && error == nil, @"focus changes do not invalidate a stable editor value");
        requireBoolean(state, @"focused", !focus.boolValue);
        requireReads(element, 2, 0);
        NSDictionary *beforeFacts = ViloxSnapshotFacts(before, nil, NO, nil, nil);
        NSDictionary *afterFacts = ViloxSnapshotFacts(after, nil, NO, nil, nil);
        require(ViloxCanonicalValue(beforeFacts, beforeFacts, afterFacts, afterFacts) == nil,
                @"semantic value reads do not weaken a combined capture used as an input anchor");
    }
    for (NSNumber *focus in @[@NO, @YES]) {
        SnapshotFixture *before = textSnapshot(@"val", YES, focus.boolValue);
        SnapshotFixture *after = textSnapshot(@"val", YES, focus.boolValue);
        SnapshotFixture *full = textSnapshot(@"value", NO, focus.boolValue);
        SnapshotFixture *fullAfter = textSnapshot(@"value", NO, focus.boolValue);
        XCUIElement *element = textElement(before, after, @[full, fullAfter]);
        NSError *error = nil;
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:&error];
        require(state != nil && error == nil, @"real complete snapshots resolve a stable truncated field");
        requireBoolean(state, @"focused", focus.boolValue);
        require([state[@"value"] isEqualToString:@"value"], @"truncated projection returns complete exact text");
        requireReads(element, 2, 2);

        after.hasKeyboardFocus = !focus.boolValue; fullAfter.hasKeyboardFocus = !focus.boolValue;
        element = textElement(before, after, @[full, fullAfter]); error = nil;
        state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:&error];
        require(state != nil && error == nil, @"complete values remain readable across a focus change");
        requireBoolean(state, @"focused", !focus.boolValue);
        requireReads(element, 2, 2);

        after.hasKeyboardFocus = focus.boolValue;
        full.hasKeyboardFocus = !focus.boolValue; fullAfter.hasKeyboardFocus = !focus.boolValue;
        element = textElement(before, after, @[full, fullAfter]); error = nil;
        state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:&error];
        require(state != nil && error == nil, @"focus projection differences do not replace complete raw-value proof");
        requireBoolean(state, @"focused", !focus.boolValue);
        requireReads(element, 2, 2);
    }
    for (NSString *change in @[@"focus", @"selected", @"enabled", @"identity", @"value", @"truncated", @"failure"]) {
        SnapshotFixture *before = textSnapshot(@"val", YES, YES);
        SnapshotFixture *after = textSnapshot(@"val", YES, YES);
        SnapshotFixture *full = textSnapshot(@"value", NO, YES);
        SnapshotFixture *fullAfter = textSnapshot(@"value", NO, YES);
        if ([change isEqualToString:@"focus"]) fullAfter.hasKeyboardFocus = NO;
        if ([change isEqualToString:@"selected"]) fullAfter.selected = YES;
        if ([change isEqualToString:@"enabled"]) fullAfter.enabled = NO;
        if ([change isEqualToString:@"identity"]) fullAfter.identifier = @"other-field";
        if ([change isEqualToString:@"value"]) fullAfter.value = @"value-changed";
        if ([change isEqualToString:@"truncated"]) fullAfter.isTruncatedValue = YES;
        XCUIElement *element = textElement(before, after, @[full, [change isEqualToString:@"failure"] ? NSNull.null : fullAfter]);
        NSError *error = nil;
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:&error];
        BOOL valueChanged = [@[@"identity", @"value", @"truncated", @"failure"] containsObject:change];
        require(valueChanged ? state == nil && error != nil : state != nil && error == nil,
                @"a text read rejects unavailable or changed content and identity, independently of editor interaction state");
        requireReads(element, 2, 2);
    }
    for (NSString *change in @[@"selected", @"enabled", @"identity", @"value", @"geometry"]) {
        SnapshotFixture *before = textSnapshot(@"value", NO, YES);
        SnapshotFixture *after = textSnapshot(@"value", NO, YES);
        if ([change isEqualToString:@"selected"]) after.selected = YES;
        if ([change isEqualToString:@"enabled"]) after.enabled = NO;
        if ([change isEqualToString:@"identity"]) after.identifier = @"other-field";
        if ([change isEqualToString:@"value"]) after.value = @"value-changed";
        if ([change isEqualToString:@"geometry"]) after.frame = CGRectMake(11, 20, 100, 30);
        XCUIElement *element = textElement(before, after, nil);
        NSError *error = nil;
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:&error];
        BOOL valueChanged = [@[@"identity", @"value"] containsObject:change];
        require(valueChanged ? state == nil && error != nil : state != nil && error == nil,
                @"only identity or content changes invalidate a complete semantic read");
        requireReads(element, 2, 0);
    }
    for (NSString *value in @[@"", @"Enter text"]) {
        SnapshotFixture *before = textSnapshot(value, NO, YES);
        SnapshotFixture *after = textSnapshot(value, NO, YES);
        XCUIElement *element = textElement(before, after, nil);
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:nil];
        requireBoolean(state, @"empty", value.length == 0);
        require([state[@"value"] isEqualToString:value], @"literal placeholder text is not silently cleared");
        requireReads(element, 2, 0);
    }
    for (NSString *value in @[@"", @"••••"]) {
        SnapshotFixture *before = textSnapshot(value, NO, YES);
        SnapshotFixture *after = textSnapshot(value, NO, YES);
        before.elementType = XCUIElementTypeSecureTextField; after.elementType = XCUIElementTypeSecureTextField;
        XCUIElement *element = textElement(before, after, nil);
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:nil];
        requireBoolean(state, @"secure", YES); requireBoolean(state, @"empty", value.length == 0);
        require(state[@"value"] == nil, @"secure native state never publishes the value");
        requireReads(element, 2, 0);
    }
    XCUIElement *nilValue = textElement(textSnapshot(nil, NO, YES), textSnapshot(nil, NO, YES), nil);
    NSDictionary *emptyState = [NativeWireEvents textStateForElement:nilValue application:app expectedValue:nil latestValue:NO error:nil];
    requireBoolean(emptyState, @"empty", YES);
    require([emptyState[@"value"] isEqualToString:@""], @"known nil native value preserves canonical empty text");
    requireReads(nilValue, 2, 0);

    SnapshotFixture *secureBefore = textSnapshot(@"••", YES, YES), *secureAfter = textSnapshot(@"••", YES, YES);
    SnapshotFixture *secureFull = textSnapshot(@"••••", NO, YES), *secureFullAfter = textSnapshot(@"••••", NO, YES);
    for (SnapshotFixture *snapshot in @[secureBefore, secureAfter, secureFull, secureFullAfter])
        snapshot.elementType = XCUIElementTypeSecureTextField;
    XCUIElement *secure = textElement(secureBefore, secureAfter, @[secureFull, secureFullAfter]);
    NSDictionary *secureState = [NativeWireEvents textStateForElement:secure application:app expectedValue:nil latestValue:NO error:nil];
    requireBoolean(secureState, @"secure", YES); requireBoolean(secureState, @"empty", NO);
    require(secureState[@"value"] == nil, @"resolved secure text still never publishes the value");
    requireReads(secure, 2, 2);

    XCUIElement *failed = textElement(textSnapshot(@"val", YES, YES), textSnapshot(@"val", YES, YES), @[NSNull.null]);
    NSError *error = nil;
    require([NativeWireEvents textStateForElement:failed application:app expectedValue:nil latestValue:NO error:&error] == nil && error != nil,
            @"first complete failure stops before the second standard snapshot");
    requireReads(failed, 1, 1);

    for (NSNumber *truncated in @[@NO, @YES]) {
        NSString *early = @"abc-next-part", *latest = @"abc-next-part-finished";
        SnapshotFixture *before = textSnapshot(truncated.boolValue ? @"abc" : early, truncated.boolValue, YES);
        SnapshotFixture *after = textSnapshot(truncated.boolValue ? @"abc" : latest, truncated.boolValue, YES);
        NSArray *complete = truncated.boolValue ? @[textSnapshot(early, NO, YES), textSnapshot(latest, NO, YES)] : nil;
        XCUIElement *element = textElement(before, after, complete);
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:latest latestValue:NO error:nil];
        require([state[@"value"] isEqualToString:latest], @"input settlement accepts the latest complete requested value while characters arrive");
        requireReads(element, 2, truncated.boolValue ? 2 : 0);

        element = textElement(before, after, complete);
        require([NativeWireEvents textStateForElement:element application:app expectedValue:early latestValue:NO error:nil] == nil,
                @"an earlier matching value cannot override a different final value");
        requireReads(element, 2, truncated.boolValue ? 2 : 0);
        element = textElement(before, after, complete);
        require([NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:nil] == nil,
                @"input preflight still rejects a value changing during its read");
    }
    for (NSString *change in @[@"identity", @"geometry", @"focus", @"enabled", @"selected"]) {
        SnapshotFixture *before = textSnapshot(@"early", NO, YES), *after = textSnapshot(@"latest", NO, YES);
        if ([change isEqualToString:@"identity"]) after.identifier = @"replacement";
        if ([change isEqualToString:@"geometry"]) after.frame = CGRectMake(11, 20, 100, 30);
        if ([change isEqualToString:@"focus"]) after.hasKeyboardFocus = NO;
        if ([change isEqualToString:@"enabled"]) after.enabled = NO;
        if ([change isEqualToString:@"selected"]) after.selected = YES;
        XCUIElement *element = textElement(before, after, nil);
        NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:@"latest" latestValue:NO error:nil];
        require([change isEqualToString:@"identity"] ? state == nil : [state[@"value"] isEqualToString:@"latest"],
                @"an edit may change interaction state, but cannot move its value proof to another editor");
    }
    NSString *longValue = [[@"0123456789" stringByPaddingToLength:640 withString:@"0123456789" startingAtIndex:0]
                          stringByAppendingString:@"-vilox-long-tail-7c91"];
    SnapshotFixture *longBefore = textSnapshot([longValue substringToIndex:40], YES, YES);
    SnapshotFixture *longAfter = textSnapshot(longValue, NO, NO);
    SnapshotFixture *longFull = textSnapshot(longValue, NO, NO);
    XCUIElement *longEditor = textElement(longBefore, longAfter, @[longFull]);
    NSDictionary *longState = [NativeWireEvents textStateForElement:longEditor application:app expectedValue:longValue latestValue:NO error:nil];
    require([longState[@"value"] isEqualToString:longValue], @"a 661-character complete postcondition survives loss of focus during truncated readback");
    requireBoolean(longState, @"focused", NO);
    requireReads(longEditor, 2, 1);
    for (NSString *wrong in @[[longValue stringByReplacingCharactersInRange:NSMakeRange(longValue.length - 1, 1) withString:@"X"],
                             [longValue substringToIndex:longValue.length - 1]]) {
        SnapshotFixture *wrongAfter = textSnapshot(wrong, NO, NO);
        longEditor = textElement(longBefore, wrongAfter, @[longFull]);
        require([NativeWireEvents textStateForElement:longEditor application:app expectedValue:longValue latestValue:NO error:nil] == nil,
                @"focus loss never excuses a wrong final character, equal-length corruption or a missing tail");
    }
    SnapshotFixture *replacement = textSnapshot(longValue, NO, NO);
    [(AXFixture *)replacement.accessibilityElement setElementID:10];
    XCUIElement *replacedEditor = textElement(longBefore, replacement, @[longFull]);
    require([NativeWireEvents textStateForElement:replacedEditor application:app expectedValue:longValue latestValue:NO error:nil] == nil,
            @"an identical value on a replacement native AX element cannot confirm the original edit");
    SnapshotFixture *movingBefore = textSnapshot([longValue substringToIndex:40], YES, YES);
    SnapshotFixture *movingAfter = textSnapshot([longValue substringToIndex:40], YES, NO);
    SnapshotFixture *movingFull = textSnapshot(longValue, NO, NO);
    SnapshotFixture *movingFullAfter = textSnapshot(longValue, NO, NO);
    movingFull.frame = CGRectMake(11, 20, 100, 30);
    movingAfter.frame = CGRectMake(12, 20, 100, 30);
    movingFullAfter.frame = CGRectMake(13, 20, 100, 30);
    XCUIElement *movingEditor = textElement(movingBefore, movingAfter, @[movingFull, movingFullAfter]);
    NSDictionary *movingState = [NativeWireEvents textStateForElement:movingEditor application:app expectedValue:longValue latestValue:NO error:nil];
    require([movingState[@"value"] isEqualToString:longValue],
            @"a truncated editor may move during completion without authorizing a tap at its old position");
    for (NSNumber *truncated in @[@NO, @YES]) {
        SnapshotFixture *first = textSnapshot(truncated.boolValue ? [longValue substringToIndex:40] : longValue, truncated.boolValue, YES);
        SnapshotFixture *last = textSnapshot(first.value, truncated.boolValue, YES);
        SnapshotFixture *completeFirst = textSnapshot(longValue, NO, YES), *completeLast = textSnapshot(longValue, NO, YES);
        for (SnapshotFixture *facts in @[first, last, completeFirst, completeLast]) facts.forbidPresentation = YES;
        XCUIElement *valueOnly = textElement(first, last, truncated.boolValue ? @[completeFirst, completeLast] : nil);
        NSDictionary *value = [NativeWireEvents textStateForElement:valueOnly application:app expectedValue:longValue latestValue:NO error:nil];
        require([value[@"value"] isEqualToString:longValue],
                @"bound complete value reads do not request geometry, labels, enabled or selection attributes");
    }
    SnapshotFixture *mutableFacts = textSnapshot(@"frozen", NO, YES);
    mutableFacts.valueCache = [NSMutableString stringWithString:@"frozen"];
    mutableFacts.identifierCache = [NSMutableString stringWithString:@"editor"];
    NSDictionary *frozenFacts = ViloxEditableValueFacts(mutableFacts, nil);
    require([frozenFacts[@"value"] isEqualToString:@"frozen"] && [mutableFacts.valueCache isEqualToString:@"frozen-later"],
            @"value facts freeze the content before another AX getter mutates its cache");
    require([frozenFacts[@"id"] isEqualToString:@"editor"] && [mutableFacts.identifierCache isEqualToString:@"editor-later"],
            @"value facts freeze the identifier before another AX getter mutates its cache");
    SnapshotFixture *mutableSnapshot = textSnapshot(@"captured", NO, YES);
    mutableSnapshot.valueCache = [NSMutableString stringWithString:@"captured"];
    mutableSnapshot.identifierCache = [NSMutableString stringWithString:@"snapshot-editor"];
    NSDictionary *frozenSnapshot = ViloxSnapshotFacts(mutableSnapshot, nil, NO, nil, nil);
    require([frozenSnapshot[@"value"] isEqualToString:@"captured"] &&
            [mutableSnapshot.valueCache isEqualToString:@"captured-later"],
            @"structural facts freeze the value before another AX getter mutates its cache");
    require([frozenSnapshot[@"id"] isEqualToString:@"snapshot-editor"] &&
            [mutableSnapshot.identifierCache isEqualToString:@"snapshot-editor-later"],
            @"structural facts freeze the identifier before another AX getter mutates its cache");
    SnapshotFixture *secureEmpty = textSnapshot(@"", NO, NO);
    secureEmpty.elementType = XCUIElementTypeSecureTextField;
    XCUIElement *missingPassword = textElement(secureEmpty, secureEmpty, nil);
    require([NativeWireEvents textStateForElement:missingPassword application:app expectedValue:@"password" latestValue:NO error:nil] == nil,
            @"an empty secure editor cannot confirm nonempty input");
    SnapshotFixture *secureNil = textSnapshot(nil, NO, NO);
    secureNil.elementType = XCUIElementTypeSecureTextField;
    XCUIElement *emptyPassword = textElement(secureNil, secureNil, nil);
    NSDictionary *secureCleared = [NativeWireEvents textStateForElement:emptyPassword application:app expectedValue:@"" latestValue:NO error:nil];
    requireBoolean(secureCleared, @"secure", YES);
    requireBoolean(secureCleared, @"empty", YES);
    require(secureCleared[@"value"] == nil, @"a successful nullable secure getter exposes only canonical empty state");
    requireReads(emptyPassword, 2, 0);
    XCUIElement *nonemptyExpected = textElement(secureNil, secureNil, nil);
    require([NativeWireEvents textStateForElement:nonemptyExpected application:app expectedValue:@"password" latestValue:NO error:nil] == nil,
            @"canonical empty secure content cannot confirm a nonempty input");
    NSMutableDictionary *missingValue = [ViloxSnapshotFacts(secureNil, nil, NO, nil, nil) mutableCopy];
    [missingValue removeObjectForKey:@"value"];
    require(ViloxCanonicalReadValue(missingValue, missingValue, missingValue, missingValue) == nil,
            @"an absent secure fact is not a completed nullable getter");
    missingValue[@"value"] = @42;
    require(ViloxCanonicalReadValue(missingValue, missingValue, missingValue, missingValue) == nil,
            @"a non-string secure value cannot be normalized to empty text");
    XCUIElement *cleared = textElement(textSnapshot(@"previous", NO, YES), textSnapshot(nil, NO, YES), nil);
    requireBoolean([NativeWireEvents textStateForElement:cleared application:app expectedValue:@"" latestValue:NO error:nil], @"empty", YES);
    XCUIElement *notCleared = textElement(textSnapshot(@"previous", NO, YES), textSnapshot(@"remaining", NO, YES), nil);
    require([NativeWireEvents textStateForElement:notCleared application:app expectedValue:@"" latestValue:NO error:nil] == nil,
            @"clear settlement must observe an actually empty final editor");
}

int main(void) {
    @autoreleasepool {
        AXFixture *ax = [AXFixture new]; ax.processIdentifier = 123; ax.elementID = 9;
        SnapshotFixture *snapshot = [SnapshotFixture new];
        snapshot.accessibilityElement = ax; snapshot.frame = CGRectMake(10, 20, 100, 30);
        snapshot.identifier = @"field"; snapshot.label = @"Field"; snapshot.placeholderValue = @"Enter text";
        snapshot.value = @""; snapshot.elementType = XCUIElementTypeTextField; snapshot.enabled = YES;
        snapshot.additionalAttributes = @{@"visible": @YES};
        HitFixture *hit = [HitFixture new]; hit.hitPoint = CGPointMake(20, 30); hit.hittable = YES;
        snapshot.hit = hit;
        for (NSNumber *hittable in @[@YES, @NO]) {
            hit.hittable = hittable.boolValue;
            NSError *error = nil;
            NSDictionary *facts = ViloxSnapshotFacts(snapshot, @{@"key": @"visible"}, YES, nil, &error);
            require(facts != nil && error == nil, @"actual snapshot producer captures both native hit states");
            requireBoolean(facts, @"hittable", hittable.boolValue);
            require((facts[@"hitPoint"] != NSNull.null) == hittable.boolValue, @"clickability remains tied to captured native point");
        }
        snapshot.hit = nil;
        NSDictionary *withoutHit = ViloxSnapshotFacts(snapshot, @{@"key": @"visible"}, YES, nil, nil);
        requireBoolean(withoutHit, @"hittable", NO);
        // Execute the production hierarchy and facts code over many visible
        // native nodes. Readiness must never even require the hitPoint ABI.
        SnapshotFixture *readinessRoot = textSnapshot(@"root", NO, NO);
        readinessRoot.elementType = XCUIElementTypeOther;
        readinessRoot.accessibilityElement.elementID = 999;
        readinessRoot.additionalAttributes = @{@"visible": @YES};
        readinessRoot.hideHitPoint = YES; readinessRoot.forbidHitPoint = YES;
        NSMutableArray *children = [NSMutableArray new];
        for (NSUInteger index = 0; index < 50; index++) {
            SnapshotFixture *child = textSnapshot(@"complete value", NO, YES);
            child.accessibilityElement.elementID = index + 100;
            child.additionalAttributes = @{@"visible": @YES};
            child.hideHitPoint = YES; child.forbidHitPoint = YES;
            [children addObject:child];
        }
        readinessRoot.children = children;
        NSArray *readyFacts = ViloxCaptureFacts(readinessRoot, @{@"key": @"visible"}, ViloxHierarchyReadiness,
            [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], nil, nil);
        require(readyFacts.count == 51 && readinessRoot.hitPointReads == 0, @"readiness materializes the complete hierarchy with no hit-point calls");
        for (NSUInteger index = 0; index < children.count; index++) {
            require(((SnapshotFixture *)children[index]).hitPointReads == 0, @"readiness never faults any child hit-point getter");
            require(readyFacts[index + 1][@"hittable"] == nil && readyFacts[index + 1][@"hitPoint"] == nil,
                    @"unknown readiness clickability never becomes known false or a fabricated point");
            requireBoolean(readyFacts[index + 1], @"visible", YES);
        }
        for (SnapshotFixture *child in children) {
            child.forbidValue = YES; child.hideFocus = YES; child.valueReads = 0;
        }
        NSSet *idSelection = [NSSet setWithArray:@[@"id", @"visible", @"enabled", @"editable", @"checked"]];
        NSArray *selectedFacts = ViloxCaptureFacts(readinessRoot, @{@"key": @"visible"}, ViloxHierarchyReadiness,
            [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], idSelection, nil);
        require(selectedFacts.count == 51, @"selector structural/checked facts do not read unrelated editor values or focus");
        for (SnapshotFixture *child in children) require(child.valueReads == 0 && child.hitPointReads == 0,
            @"an ID-only action hierarchy performs no unrelated value or hit-point getter");
        SnapshotFixture *aliasFirst = children[0], *aliasSecond = children[1];
        unsigned long long originalID = aliasSecond.accessibilityElement.elementID;
        aliasSecond.accessibilityElement.elementID = aliasFirst.accessibilityElement.elementID;
        require(ViloxCaptureFacts(readinessRoot, @{@"key": @"visible"}, ViloxHierarchyReadiness,
            [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], idSelection, nil).count == 51,
            @"non-value read retains aliased AX occurrences; unique input binding remains a separate requirement");
        aliasSecond.accessibilityElement.elementID = originalID;
        for (SnapshotFixture *child in children) { child.forbidValue = NO; child.hideFocus = NO; }
        readinessRoot.hideHitPoint = NO;
        NSError *fullError = nil;
        require(ViloxCaptureFacts(readinessRoot, @{@"key": @"visible"}, ViloxHierarchyComplete,
            [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], nil, &fullError) == nil && fullError,
            @"complete captures still require the actual hit-point read and reject its native failure");
        require(readinessRoot.hitPointReads == 1, @"the full path still invokes its exact hit-point getter");
        XCUIApplication *app = [XCUIApplication new]; app.frame = CGRectMake(0, 0, 390, 844);
        app.interfaceOrientation = UIInterfaceOrientationPortrait;
        for (NSNumber *state in @[@(XCUIApplicationStateRunningForeground), @(XCUIApplicationStateRunningBackground)]) {
            app.state = state.unsignedIntegerValue;
            NSDictionary *geometry = [NativeWireEvents geometryForApplication:app error:nil];
            requireBoolean(geometry, @"foreground", app.state == XCUIApplicationStateRunningForeground);
        }
        app.state = XCUIApplicationStateRunningForeground;
        XCUIElement *element = [XCUIElement new]; element.snapshot = snapshot;
        for (NSString *text in @[@"", @"value"]) {
            snapshot.value = text;
            NSDictionary *state = [NativeWireEvents textStateForElement:element application:app expectedValue:nil latestValue:NO error:nil];
            requireBoolean(state, @"empty", text.length == 0);
            require([state[@"value"] isEqualToString:text], @"text-state value is unchanged");
        }
        checkTextState(app);
        printf("Native boolean wire: %lu production-function checks passed; no XCTest/device execution\n", (unsigned long)checks);
    }
    return 0;
}
