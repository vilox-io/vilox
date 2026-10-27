#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <limits.h>
#import <string.h>

@protocol XCUIElementSnapshot <NSObject>
@property(nonatomic, readonly, copy) NSArray<id<XCUIElementSnapshot>> *children;
@property(nonatomic, readonly) NSUInteger elementType;
@end
typedef NSUInteger XCUIElementType;

// The production functions below are extracted unchanged by the test driver.
#include "NativeIdentity.inc"

static NSUInteger checks;
static void require(BOOL value, NSString *message) {
    checks++;
    if (!value) {
        fprintf(stderr, "Native identity check failed: %s\n", message.UTF8String);
        exit(1);
    }
}

@interface AXFixture : NSObject
@property(nonatomic) int processIdentifier;
@property(nonatomic) unsigned long long originPlatform;
@property(nonatomic) unsigned long long elementOrHash;
@property(nonatomic) unsigned long long elementID;
@property(nonatomic, copy) NSData *token;
@property(nonatomic, copy) NSString *missingGetter;
@property(nonatomic, copy) NSString *wrongGetter;
@end
@implementation AXFixture
- (BOOL)respondsToSelector:(SEL)selector {
    return ![NSStringFromSelector(selector) isEqualToString:self.missingGetter] && [super respondsToSelector:selector];
}
- (NSMethodSignature *)methodSignatureForSelector:(SEL)selector {
    if ([NSStringFromSelector(selector) isEqualToString:self.wrongGetter])
        return [NSMethodSignature signatureWithObjCTypes:selector == @selector(token) ? "Q16@0:8" : "@16@0:8"];
    return [super methodSignatureForSelector:selector];
}
@end

@interface SnapshotFixture : NSObject <XCUIElementSnapshot>
@property(nonatomic, strong) id ax;
@property(nonatomic, copy) NSArray<id<XCUIElementSnapshot>> *children;
@property(nonatomic) BOOL wrongSignature;
@property(nonatomic) NSUInteger type;
@property(nonatomic) BOOL forbidFullFacts;
@property(nonatomic) NSUInteger fullFactsReads;
@end
@implementation SnapshotFixture
- (id)accessibilityElement { return self.ax; }
- (NSUInteger)elementType { return self.type; }
- (NSMethodSignature *)methodSignatureForSelector:(SEL)selector {
    if (self.wrongSignature && selector == @selector(accessibilityElement))
        return [NSMethodSignature signatureWithObjCTypes:"Q16@0:8"];
    return [super methodSignatureForSelector:selector];
}
@end

static AXFixture *element(unsigned long long origin, unsigned long long first,
                          unsigned long long second, NSData *token) {
    AXFixture *value = [AXFixture new];
    value.processIdentifier = 123;
    value.originPlatform = origin;
    value.elementOrHash = first;
    value.elementID = second;
    value.token = token;
    return value;
}
static SnapshotFixture *snapshot(id ax, NSArray *children) {
    SnapshotFixture *value = [SnapshotFixture new];
    value.ax = ax;
    value.children = children;
    return value;
}
static NSString *identity(id ax) { return ViloxSnapshotIdentity(snapshot(ax, @[])); }

// Hierarchy fixtures supply only already-captured facts. Identity extraction and
// occurrence grouping both execute the actual production functions.
static NSDictionary *ViloxSnapshotFacts(id<XCUIElementSnapshot> value, NSDictionary *visibility, BOOL captureHitPoints, NSSet<NSString *> *fields, NSError **error) {
    (void)visibility; (void)captureHitPoints; (void)fields; (void)error;
    SnapshotFixture *fixture = (SnapshotFixture *)value;
    fixture.fullFactsReads++;
    if (fixture.forbidFullFacts) [NSException raise:@"UnusedAXAttribute" format:@"unused full-facts getter was called"];
    NSString *key = ViloxSnapshotIdentity(value);
    return key ? @{@"identity": key, @"type": @(((SnapshotFixture *)value).type)} : nil;
}
static BOOL ViloxEditableType(NSUInteger type) { return type == 1; }
static BOOL ViloxCaptureReject(NSError **error, NSString *stage) {
    if (error) *error = [NSError errorWithDomain:@"identity-test" code:1 userInfo:@{NSLocalizedDescriptionKey: stage}];
    return NO;
}
#include "NativeHierarchy.inc"

static BOOL hierarchy(NSArray *leaves, NSError **error) {
    SnapshotFixture *root = snapshot(element(1, 99, 99, nil), leaves);
    NSMutableArray *snapshots = [NSMutableArray new], *children = [NSMutableArray new];
    NSArray *facts = ViloxCaptureFacts(root, nil, ViloxHierarchyComplete, snapshots, children, [NSMutableDictionary new], nil, error);
    if (facts) require(facts.count == leaves.count + 1 && [children[0] count] == leaves.count,
                       @"every structural occurrence is preserved without AX deduplication");
    return facts != nil;
}
static NSDictionary *captured(NSString *key) {
    return @{@"identity": key, @"type": @1, @"frame": @[@0, @0, @10, @10],
             @"id": @"field", @"placeholder": @"example"};
}

int main(void) {
    @autoreleasepool {
        AXFixture *base = element(1, 11, 22, nil);
        NSString *baseKey = identity(base);
        require([baseKey isEqualToString:@"123:0000000000000001:000000000000000b:0000000000000016:nil"],
                @"canonical lossless scalar encoding");
        NSArray *different = @[
            element(1, 12, 22, nil), element(2, 11, 22, nil),
            element(1, 11, 23, nil), element(1, 11, 22, [NSData data]),
            element(1, 11, 22, [@"a" dataUsingEncoding:NSUTF8StringEncoding]),
            element(1, 11, 22, [@"b" dataUsingEncoding:NSUTF8StringEncoding])];
        NSMutableSet *keys = [NSMutableSet setWithObject:baseKey];
        for (AXFixture *other in different) {
            NSString *key = identity(other);
            require(key && ![keys containsObject:key], @"every changed native identity component stays distinct");
            [keys addObject:key];
            require(!ViloxSameCapturedElement(captured(baseKey), captured(key)), @"changed complete identity fails bookends");
            require(hierarchy(@[snapshot(base, @[]), snapshot(other, @[])], nil), @"old truncated-key collisions are not true duplicates");
        }
        AXFixture *same = element(1, 11, 22, nil);
        require([baseKey isEqualToString:identity(same)], @"equal native fields agree across independent snapshots");
        require(ViloxSameCapturedElement(captured(baseKey), captured(identity(same))), @"complete equal bookends agree");
        require(hierarchy(@[snapshot(base, @[]), snapshot(same, @[])], nil), @"native AX aliases preserve distinct container occurrences");
        SnapshotFixture *shared = snapshot(base, @[]);
        require(hierarchy(@[shared, shared], nil), @"repeated sibling object is an occurrence alias, not an ancestor cycle");
        SnapshotFixture *field = snapshot(base, @[]);
        field.type = 1;
        NSError *duplicateError = nil;
        require(!hierarchy(@[snapshot(same, @[]), field], &duplicateError), @"editable sharing an AX with a container cannot bind a unique full value");
        require([duplicateError.localizedDescription isEqualToString:@"XCTest editable native AX identity is ambiguous"],
                @"ambiguous editable uses the actual capture diagnostic");
        require(!hierarchy(@[field, snapshot(same, @[])], nil), @"editable ambiguity is rejected in either traversal order");
        require(!hierarchy(@[field, field], nil), @"repeated editable is never silently overwritten");
        SnapshotFixture *cycle = snapshot(element(1, 33, 44, nil), @[]);
        cycle.children = @[cycle];
        NSError *cycleError = nil;
        require(ViloxCaptureFacts(cycle, nil, ViloxHierarchyComplete, [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], nil, &cycleError) == nil,
                @"same-object ancestor cycle is rejected");
        require([cycleError.localizedDescription isEqualToString:@"XCTest snapshot hierarchy contains a cycle"], @"cycle diagnosis is structural");
        cycle.children = @[];
        SnapshotFixture *aliasRoot = snapshot(base, @[snapshot(same, @[]), snapshot(element(1, 55, 66, nil), @[])]);
        NSMutableArray *aliasSnapshots = [NSMutableArray new], *aliasChildren = [NSMutableArray new];
        NSArray *aliasFacts = ViloxCaptureFacts(aliasRoot, nil, ViloxHierarchyComplete, aliasSnapshots, aliasChildren, [NSMutableDictionary new], nil, nil);
        NSDictionary *counts = ViloxIdentityCounts(aliasFacts);
        require(aliasFacts.count == 3 && [counts[baseKey] unsignedIntegerValue] == 2, @"root aliases are grouped across the complete tree");
        require([aliasChildren[0] isEqual:@[@1, @2]] && [aliasChildren[1] count] == 0,
                @"child indices identify occurrences even when their AX identity is shared");
        require([counts[aliasFacts[2][@"identity"]] unsignedIntegerValue] == 1, @"a unique child remains independently bindable");
        SnapshotFixture *container = snapshot(element(1, 77, 88, nil), @[]);
        container.forbidFullFacts = YES;
        SnapshotFixture *bookendField = snapshot(element(1, 79, 89, nil), @[]);
        bookendField.type = 1;
        SnapshotFixture *bookendRoot = snapshot(element(1, 90, 91, nil), @[container, bookendField]);
        NSMutableDictionary *bookendFields = [NSMutableDictionary new];
        NSArray *bookend = ViloxCaptureFacts(bookendRoot, nil, ViloxHierarchyEditableBookend,
            [NSMutableArray new], [NSMutableArray new], bookendFields, nil, nil);
        require(bookend.count == 3 && container.fullFactsReads == 0, @"standard bookends skip unused noneditable full facts");
        require(bookendRoot.fullFactsReads == 1 && bookendField.fullFactsReads == 1 && bookendFields.count == 1,
                @"root and editable keep their complete bookend facts");
        require(ViloxCaptureFacts(bookendRoot, nil, ViloxHierarchyComplete,
            [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], nil, nil) == nil,
                @"visible projection still validates every full-facts getter");
        for (NSArray *order in @[@[container, bookendField], @[bookendField, container]]) {
            container.ax = bookendField.ax;
            bookendRoot.children = order;
            require(ViloxCaptureFacts(bookendRoot, nil, ViloxHierarchyEditableBookend,
                [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], nil, nil) == nil,
                    @"lightweight container aliases still reject an editable in either order");
        }
        bookendRoot.ax = bookendField.ax;
        bookendRoot.children = @[bookendField];
        require(ViloxCaptureFacts(bookendRoot, nil, ViloxHierarchyEditableBookend,
            [NSMutableArray new], [NSMutableArray new], [NSMutableDictionary new], nil, nil) == nil,
                @"root aliases remain part of the complete editable uniqueness check");
        require(identity(element(1, 0, 0, [NSData data])) != nil, @"native token-only zero numeric components are representable");
        require(identity(element(0, ULLONG_MAX, ULLONG_MAX, nil)) != nil, @"unsigned identity fields are not truncated");
        AXFixture *otherPID = element(1, 11, 22, nil);
        otherPID.processIdentifier = 124;
        require(![baseKey isEqualToString:identity(otherPID)], @"PID remains part of identity");
        for (NSNumber *pid in @[@0, @-1]) {
            otherPID.processIdentifier = pid.intValue;
            require(identity(otherPID) == nil, @"invalid application PID rejected");
        }
        for (NSString *selector in @[@"processIdentifier", @"originPlatform", @"elementOrHash", @"elementID", @"token"]) {
            AXFixture *missing = element(1, 11, 22, nil);
            missing.missingGetter = selector;
            require(identity(missing) == nil, @"each missing native field rejected");
            AXFixture *wrong = element(1, 11, 22, nil);
            wrong.wrongGetter = selector;
            require(identity(wrong) == nil, @"each incorrect native return encoding rejected");
        }
        for (id token in @[@"not-data", @42, NSNull.null]) {
            AXFixture *wrong = element(1, 11, 22, (NSData *)token);
            require(identity(wrong) == nil, @"object token must really be NSData");
        }
        require(ViloxSnapshotIdentity(nil) == nil, @"missing snapshot rejected");
        require(ViloxSnapshotIdentity((id)[NSObject new]) == nil, @"missing snapshot AX getter rejected");
        require(ViloxSnapshotIdentity(snapshot(nil, @[])) == nil, @"missing AX object rejected");
        SnapshotFixture *wrongSnapshot = snapshot(base, @[]);
        wrongSnapshot.wrongSignature = YES;
        require(ViloxSnapshotIdentity(wrongSnapshot) == nil, @"incorrect snapshot AX return encoding rejected");
        printf("Native AX identity: %lu isolated production-function checks passed; no XCTest/device execution\n", (unsigned long)checks);
    }
    return 0;
}
