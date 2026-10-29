#import <Foundation/Foundation.h>
#import <string.h>

typedef NS_ENUM(NSUInteger, XCUIElementType) {
    XCUIElementTypeOther, XCUIElementTypeTextField, XCUIElementTypeTextView,
    XCUIElementTypeSearchField, XCUIElementTypeSecureTextField,
    XCUIElementTypeButton, XCUIElementTypeStaticText
};
@protocol XCUIElementSnapshot <NSObject>
@end
@interface ValueSnapshot : NSObject <XCUIElementSnapshot>
@property(nonatomic, copy) NSDictionary *facts;
@end
@implementation ValueSnapshot
@end
@interface XCUIElementQuery : NSObject
@property(nonatomic, strong) ValueSnapshot *snapshot;
@property(nonatomic) NSUInteger reads;
- (id<XCUIElementSnapshot>)uniqueMatchingSnapshotWithError:(NSError **)error;
@end
@implementation XCUIElementQuery
- (id<XCUIElementSnapshot>)uniqueMatchingSnapshotWithError:(NSError **)error {
    (void)error;
    self.reads++;
    return self.snapshot;
}
@end
@interface XCUIElement : NSObject
@property(nonatomic, strong) XCUIElementQuery *query;
@end
@implementation XCUIElement
@end

// The test controls only the XCTest snapshot boundary. Value selection,
// identity checks and canonical empty/placeholder handling are production code.
static NSDictionary *ViloxSnapshotFacts(id<XCUIElementSnapshot> snapshot, NSDictionary *visibility, BOOL captureHitPoints, NSSet<NSString *> *fields, NSError **error) {
    (void)visibility; (void)captureHitPoints; (void)fields; (void)error;
    return ((ValueSnapshot *)snapshot).facts;
}
// This fixture supplies snapshot facts at the XCTest boundary. The actual
// value-only projection is exercised by native-wire-booleans.m.
static NSDictionary *ViloxEditableValueFacts(id<XCUIElementSnapshot> snapshot, NSError **error) {
    (void)error;
    return ((ValueSnapshot *)snapshot).facts;
}
#include "NativeCaptureValue.inc"

#ifdef VILOX_SNAPSHOT_SOURCE_TEST
#include "NativeSnapshotSource.inc"

@interface SourceABIFixture : NSObject
@property(nonatomic, copy) NSString *missingGetter;
@property(nonatomic, copy) NSString *wrongABI;
@property(nonatomic, copy) NSString *wrongArgumentABI;
@end
@implementation SourceABIFixture
- (BOOL)respondsToSelector:(SEL)selector {
    return ![NSStringFromSelector(selector) isEqualToString:self.missingGetter] && [super respondsToSelector:selector];
}
- (NSMethodSignature *)methodSignatureForSelector:(SEL)selector {
    if ([NSStringFromSelector(selector) isEqualToString:self.wrongArgumentABI])
        return [NSMethodSignature signatureWithObjCTypes:"v24@0:8q16"];
    if ([NSStringFromSelector(selector) isEqualToString:self.wrongABI])
        return [NSMethodSignature signatureWithObjCTypes:"q16@0:8"];
    return [super methodSignatureForSelector:selector];
}
@end
@interface SourceAXFixture : SourceABIFixture
@property(nonatomic) int processIdentifier;
@end
@implementation SourceAXFixture
@end
@interface AttributeSourceFixture : SourceABIFixture
@property(nonatomic) int processID;
@end
@implementation AttributeSourceFixture
- (NSDictionary *)attributesForElement:(id)element attributes:(NSArray *)attributes error:(NSError **)error {
    (void)element; (void)attributes; (void)error; return @{};
}
- (id)parameterizedAttribute:(id)attribute forElement:(id)element parameter:(id)parameter error:(NSError **)error {
    (void)attribute; (void)element; (void)parameter; (void)error; return nil;
}
@end
@interface AttributeQueryFixture : SourceABIFixture
@property(nonatomic, strong) id source;
@property(nonatomic) NSUInteger reads;
@end
@implementation AttributeQueryFixture
- (id)elementSnapshotAttributeDataSource { self.reads++; return self.source; }
@end
@interface AttributeSnapshotFixture : SourceABIFixture
@property(nonatomic, strong) id accessibilityElement;
@property(nonatomic, weak) id dataSource;
@property(nonatomic, weak) id application;
@property(nonatomic) NSUInteger attachments;
@property(nonatomic) BOOL ignoreAttachment;
@end
@implementation AttributeSnapshotFixture
- (void)setDataSource:(id)source {
    self.attachments++;
    if (!self.ignoreAttachment) _dataSource = source;
}
@end
#endif

static NSUInteger checks;
static void require(BOOL condition, NSString *message) {
    checks++;
    if (!condition) {
        fprintf(stderr, "Capture value check failed: %s\n", message.UTF8String);
        exit(1);
    }
}
static NSMutableDictionary *facts(NSString *value, BOOL truncated) {
    return [@{@"identity": @"held-native-identity", @"type": @(XCUIElementTypeTextField),
              @"id": @"input", @"placeholder": @"Enter text", @"frame": @[@0, @-100, @300, @30],
              @"value": value, @"truncated": @(truncated), @"enabled": @YES,
              @"selected": @NO, @"focused": @NO} mutableCopy];
}
int main(void) {
    @autoreleasepool {
        NSDictionary *complete = facts(@"already complete offscreen value", NO);
        NSError *error = nil;
        require(ViloxCompleteEditableFacts(nil, complete, YES, &error) == complete && error == nil,
                @"complete captured value must not depend on a currently resolvable query");
        XCUIElement *target = [XCUIElement new];
        target.query = [XCUIElementQuery new];
        require(ViloxCompleteEditableFacts(target, complete, YES, &error) == complete && target.query.reads == 0,
                @"complete snapshot must not be replaced by another element query");
        NSDictionary *prefix = facts(@"already", YES);
        ValueSnapshot *snapshot = [ValueSnapshot new];
        snapshot.facts = complete;
        target.query.snapshot = snapshot;
        require([ViloxCompleteEditableFacts(target, prefix, YES, &error) isEqualToDictionary:complete] && target.query.reads == 1,
                @"truncated value must resolve through its bound query");
        for (NSString *field in @[@"identity", @"frame", @"id", @"placeholder"]) {
            NSMutableDictionary *changed = [complete mutableCopy];
            changed[field] = [field isEqualToString:@"frame"] ? @[@0, @0, @300, @30] : @"replacement";
            snapshot.facts = changed; error = nil;
            require(ViloxCompleteEditableFacts(target, prefix, YES, &error) == nil && error != nil,
                    @"truncated read must reject a replaced or moved bound element");
        }
        snapshot.facts = prefix; error = nil;
        require(ViloxCompleteEditableFacts(target, prefix, YES, &error) == nil && error != nil,
                @"another truncated query cannot establish a complete value");
        target.query.snapshot = nil; error = nil;
        require(ViloxCompleteEditableFacts(target, prefix, YES, &error) == nil && error != nil,
                @"missing query snapshot cannot establish a complete value");
        error = nil;
        require(ViloxCompleteEditableFacts(nil, prefix, YES, &error) == nil && error != nil,
                @"truncated capture cannot use the complete-value path");
        NSDictionary *empty = facts(@"", NO), *placeholder = facts(@"Enter text", NO);
        require([ViloxCanonicalReadValue(empty, empty, empty, empty) isEqualToString:@""],
                @"semantic reads use raw empty, not the accessibility placeholder");
        NSMutableDictionary *nullableEmpty = [empty mutableCopy]; nullableEmpty[@"value"] = NSNull.null;
        require([ViloxCanonicalReadValue(nullableEmpty, nullableEmpty, nullableEmpty, nullableEmpty) isEqualToString:@""],
                @"the completed nullable value getter of an ordinary editor preserves known empty");
        NSMutableDictionary *missingValue = [empty mutableCopy]; [missingValue removeObjectForKey:@"value"];
        require(ViloxCanonicalReadValue(missingValue, missingValue, missingValue, missingValue) == nil,
                @"missing native values are unavailable rather than known empty");
        NSMutableDictionary *secureEmpty = [nullableEmpty mutableCopy]; secureEmpty[@"type"] = @(XCUIElementTypeSecureTextField);
        require([ViloxCanonicalReadValue(secureEmpty, secureEmpty, secureEmpty, secureEmpty) isEqualToString:@""],
                @"a successful nullable secure AX getter preserves canonical empty content");
        [secureEmpty removeObjectForKey:@"value"];
        require(ViloxCanonicalReadValue(secureEmpty, secureEmpty, secureEmpty, secureEmpty) == nil,
                @"missing secure facts remain unavailable rather than canonical empty");
        secureEmpty[@"value"] = @42;
        require(ViloxCanonicalReadValue(secureEmpty, secureEmpty, secureEmpty, secureEmpty) == nil,
                @"non-string secure AX values cannot become empty content");
        require([ViloxCanonicalReadValue(placeholder, placeholder, placeholder, placeholder) isEqualToString:@"Enter text"],
                @"semantic reads preserve actual text equal to the placeholder");
        for (NSNumber *type in @[@(XCUIElementTypeButton), @(XCUIElementTypeStaticText)]) {
            for (id value in @[@"", @"native state", @1, NSNull.null]) {
                NSDictionary *display = @{@"type": type, @"label": @"Display label", @"value": value};
                require([ViloxProjectedText(display, nil) isEqualToString:@"Display label"],
                        @"noneditable native values never replace captured display text");
            }
            require([ViloxProjectedText(@{@"type": type, @"label": @"", @"value": @"native state"}, nil) isEqualToString:@""],
                    @"an empty display label is not replaced by native state");
        }
        require([ViloxCanonicalValue(empty, placeholder, placeholder, empty) isEqualToString:@""],
                @"raw empty bookends preserve known empty instead of the placeholder");
        require([ViloxProjectedText(empty, ViloxCanonicalValue(empty, placeholder, placeholder, empty)) isEqualToString:@""],
                @"known empty editable content remains empty through the actual text projection");
        require([ViloxCanonicalValue(placeholder, placeholder, placeholder, placeholder) isEqualToString:@"Enter text"],
                @"user text equal to the placeholder remains user text");
        require([ViloxProjectedText(placeholder, ViloxCanonicalValue(placeholder, placeholder, placeholder, placeholder)) isEqualToString:@"Enter text"],
                @"confirmed content equal to a placeholder remains editable text");
        NSMutableDictionary *secure = [complete mutableCopy]; secure[@"type"] = @(XCUIElementTypeSecureTextField);
        require([ViloxProjectedText(secure, ViloxCanonicalValue(secure, secure, secure, secure)) isEqualToString:secure[@"value"]],
                @"preserve the exact native secure-field value without product redaction");
        require(ViloxProjectedText(complete, nil) == nil,
                @"missing canonical editable content cannot fall back to a label or value");
        require([ViloxCanonicalValue(prefix, complete, complete, prefix) isEqualToString:complete[@"value"]],
                @"matching truncated projections can confirm a complete query value");
        require(ViloxCanonicalValue(empty, complete, complete, empty) == nil,
                @"incompatible full value cannot replace known raw empty");
        NSMutableDictionary *moved = [complete mutableCopy]; moved[@"frame"] = @[@0, @0, @300, @30];
        require([ViloxCanonicalReadValue(complete, complete, moved, moved) isEqualToString:complete[@"value"]],
                @"a moving editor can have a known value without granting a stable tap point");
        snapshot.facts = moved; target.query.snapshot = snapshot; error = nil;
        require([ViloxCompleteEditableFacts(target, prefix, NO, &error) isEqualToDictionary:moved] && error == nil,
                @"semantic full values bind the native editor independently of its position");
        require(ViloxCanonicalValue(complete, complete, moved, moved) == nil,
                @"value bookends still reject capture geometry changes");
        require(ViloxEditableCaptureChanged(complete, complete, moved, moved),
                @"valid same-channel geometry changes must be classified as capture changes");
        NSMutableDictionary *changedValue = [complete mutableCopy]; changedValue[@"value"] = @"new input";
        require(ViloxCanonicalReadValue(complete, complete, changedValue, changedValue) == nil,
                @"a changing value remains unavailable during a semantic read");
        require(ViloxCanonicalValue(complete, complete, changedValue, changedValue) == nil &&
                ViloxEditableCaptureChanged(complete, complete, changedValue, changedValue),
                @"typing between complete value bookends invalidates the entire capture as changed");
        require(!ViloxEditableCaptureChanged(complete, changedValue, changedValue, complete),
                @"stable channels with inconsistent value projections remain hard failures");
        require(!ViloxEditableCaptureChanged(complete, complete, complete, complete),
                @"unchanged value bookends are not capture changes");
        require(!ViloxEditableCaptureChanged(complete, nil, moved, moved),
                @"a missing value read is not proof of a capture change");
        NSMutableDictionary *missing = [moved mutableCopy]; [missing removeObjectForKey:@"identity"];
        require(!ViloxEditableCaptureChanged(complete, complete, moved, missing),
                @"an invalid native identity must not be treated as a changing frame");
        NSDictionary *held = @{@"held-native-identity": complete};
        NSMutableDictionary *replacement = [complete mutableCopy]; replacement[@"identity"] = @"replacement";
        NSDictionary *changedIdentities = @{@"replacement": replacement};
        error = nil;
        require(!ViloxValidateEditableIdentities(held, changedIdentities, held, &error) &&
                error.code == ViloxNativeErrorCodeCaptureChanged,
                @"valid standard bookends with different native identities are capture changes");
        error = nil;
        require(!ViloxValidateEditableIdentities(@{}, held, held, &error) && error.code == ViloxNativeErrorCodeCaptureChanged,
                @"appearing and disappearing editables in one channel are capture changes");
        error = nil;
        require(!ViloxValidateEditableIdentities(held, @{}, held, &error) && error.code == ViloxNativeErrorCodeCaptureChanged,
                @"disappearing standard editables reject as a capture change");
        error = nil;
        require(!ViloxValidateEditableIdentities(held, held, changedIdentities, &error) &&
                error.code == ViloxNativeErrorCodeFailure,
                @"stable standard bookends cannot turn a visibility-channel disagreement into a change");
        error = nil;
        require(!ViloxValidateEditableIdentities(nil, held, held, &error) && error.code == ViloxNativeErrorCodeFailure &&
                !ViloxValidateEditableIdentities(held, nil, held, &error) && error.code == ViloxNativeErrorCodeFailure,
                @"a missing standard channel cannot prove a capture change");
        require(!ViloxValidateEditableIdentities((id)@[], held, held, &error) && error.code == ViloxNativeErrorCodeFailure &&
                !ViloxValidateEditableIdentities(held, @{@"replacement": @"invalid"}, held, &error) && error.code == ViloxNativeErrorCodeFailure,
                @"invalid identity maps cannot prove a capture change");
        require(!ViloxValidateEditableIdentities(held, @{@"replacement": complete}, held, &error) && error.code == ViloxNativeErrorCodeFailure &&
                !ViloxValidateEditableIdentities(held, @{@"": replacement}, held, &error) && error.code == ViloxNativeErrorCodeFailure,
                @"mismatched and empty native identity keys remain failures");
        NSMutableDictionary *notEditable = [replacement mutableCopy]; notEditable[@"type"] = @(XCUIElementTypeOther);
        require(!ViloxValidateEditableIdentities(held, @{@"replacement": notEditable}, held, &error) && error.code == ViloxNativeErrorCodeFailure,
                @"a noneditable type cannot establish a valid editable bookend");
        [notEditable removeObjectForKey:@"type"];
        require(!ViloxValidateEditableIdentities(held, @{@"replacement": notEditable}, held, &error) && error.code == ViloxNativeErrorCodeFailure,
                @"missing native type remains an invalid capture");
        error = nil;
        require(ViloxValidateEditableIdentities(held, held, held, &error) && error == nil &&
                ViloxValidateEditableIdentities(@{}, @{}, @{}, &error) && error == nil,
                @"unchanged complete and empty bookends remain valid captures");
        require(!ViloxValidateEditableIdentities(held, held, nil, &error) && error.code == ViloxNativeErrorCodeFailure,
                @"missing visibility facts remain a hard capture failure");
#ifdef VILOX_SNAPSHOT_SOURCE_TEST
        SourceAXFixture *ax = [SourceAXFixture new]; ax.processIdentifier = 42;
        AttributeSourceFixture *source = [AttributeSourceFixture new]; source.processID = 42;
        AttributeQueryFixture *query = [AttributeQueryFixture new]; query.source = source;
        NSObject *app = [NSObject new];
        error = nil;
        id heldSource = ViloxSnapshotAttributeDataSource(query, ax, &error);
        require(heldSource == source && error == nil && query.reads == 1,
                @"read the real attribute source exactly once from the existing query");
        for (NSUInteger index = 0; index < 2; index++) {
            AttributeSnapshotFixture *root = [AttributeSnapshotFixture new]; root.accessibilityElement = ax;
            error = nil;
            require(ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, app, &error) &&
                    root.dataSource == heldSource && root.application == app && root.attachments == 1 && error == nil,
                    @"both visible bookends attach the same held native source and application before materialization");
        }
        require(query.reads == 1, @"attaching a snapshot cannot resolve another query or attribute owner");
        error = nil;
        require(ViloxSnapshotAttributeDataSource(nil, ax, &error) == nil && error != nil,
                @"a missing query cannot invent an attribute source");
        query.source = nil; error = nil;
        require(ViloxSnapshotAttributeDataSource(query, ax, &error) == nil && error != nil,
                @"a missing native attribute source cannot fall back to another owner");
        query.source = source;
        for (NSString *name in @[@"attributesForElement:attributes:error:", @"parameterizedAttribute:forElement:parameter:error:"]) {
            source.missingGetter = name; error = nil;
            require(ViloxSnapshotAttributeDataSource(query, ax, &error) == nil && error != nil,
                    @"missing attribute or hosting-transform primitives reject");
            source.missingGetter = nil;
        }
        for (NSString *name in @[@"elementSnapshotAttributeDataSource", @"processIdentifier", @"processID"]) {
            SourceABIFixture *fixture = [name isEqualToString:@"elementSnapshotAttributeDataSource"] ? query :
                [name isEqualToString:@"processIdentifier"] ? ax : source;
            fixture.missingGetter = name; error = nil;
            require(ViloxSnapshotAttributeDataSource(query, ax, &error) == nil && error != nil,
                    @"missing source, AX PID or process PID getter rejects");
            fixture.missingGetter = nil; fixture.wrongABI = name; error = nil;
            require(ViloxSnapshotAttributeDataSource(query, ax, &error) == nil && error != nil,
                    @"wrong source or PID getter ABI rejects before using its return value");
            fixture.wrongABI = nil;
        }
        source.processID = 43; error = nil;
        require(ViloxSnapshotAttributeDataSource(query, ax, &error) == nil && error != nil,
                @"source belonging to a different application process rejects");
        source.processID = 42; ax.processIdentifier = 0; error = nil;
        require(ViloxSnapshotAttributeDataSource(query, ax, &error) == nil && error != nil,
                @"an invalid root PID cannot authorize an attribute source");
        ax.processIdentifier = 42;
        AttributeSnapshotFixture *root = [AttributeSnapshotFixture new]; root.accessibilityElement = ax;
        for (NSString *name in @[@"accessibilityElement", @"dataSource", @"application", @"setDataSource:", @"setApplication:"]) {
            root.missingGetter = name; error = nil; root.attachments = 0;
            require(!ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, app, &error) &&
                    error != nil && root.attachments == 0, @"missing snapshot context ABI rejects before any attachment");
            root.missingGetter = nil; root.wrongABI = name; error = nil;
            require(!ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, app, &error) &&
                    error != nil && root.attachments == 0, @"wrong snapshot context ABI rejects before any attachment");
            root.wrongABI = nil;
        }
        for (NSString *name in @[@"setDataSource:", @"setApplication:"]) {
            root.wrongArgumentABI = name; error = nil; root.attachments = 0;
            require(!ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, app, &error) &&
                    error != nil && root.attachments == 0, @"scalar setter argument ABI cannot receive a native object");
            root.wrongArgumentABI = nil;
        }
        SourceAXFixture *differentAX = [SourceAXFixture new]; differentAX.processIdentifier = 42;
        root.accessibilityElement = differentAX; error = nil;
        require(!ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, app, &error) && error != nil,
                @"equal process IDs cannot replace the bound native AX root identity");
        root.accessibilityElement = ax; source.processID = 43; error = nil;
        require(!ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, app, &error) && error != nil,
                @"a changed source process rejects at the actual attachment boundary");
        source.processID = 42; root.ignoreAttachment = YES; error = nil;
        require(!ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, app, &error) && error != nil,
                @"an ignored native setter cannot masquerade as an attached attribute source");
        root.ignoreAttachment = NO; error = nil;
        require(!ViloxAttachSnapshotAttributeDataSource(root, ax, heldSource, nil, &error) && error != nil,
                @"missing application context cannot default to a platform");
#endif
        printf("Native capture values: %lu production-function checks passed; no XCTest/device execution\n", (unsigned long)checks);
    }
    return 0;
}
