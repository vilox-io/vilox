/**
 * Copyright (c) 2015-present, Facebook, Inc.
 * All rights reserved.
 *
 * This source code is licensed under the BSD-style license found in the
 * LICENSE file in the root directory of this source tree.
 */

#import "XCUIApplication+FBHelpers.h"
#import <math.h>

#import "FBActiveAppDetectionPoint.h"
#import "FBElementTypeTransformer.h"
#import "FBConfiguration.h"
#import "FBKeyboard.h"
#import "FBLogger.h"
#import "FBExceptions.h"
#import "FBMacros.h"
#import "FBMathUtils.h"
#import "FBRunLoopSpinner.h"
#import "FBXCodeCompatibility.h"
#import "FBXPath.h"
#import "FBXCAccessibilityElement.h"
#import "FBXCTestDaemonsProxy.h"
#import "FBXCElementSnapshotWrapper+Helpers.h"
#import "FBXCAXClientProxy.h"
#import "FBXMLGenerationOptions.h"
#import "XCTMessagingChannel_RunnerToDaemon-Protocol.h"
#import "XCTestPrivateSymbols.h"
#import "XCTRunnerDaemonSession.h"
#import "XCUIApplication.h"
#import "XCUIApplicationImpl.h"
#import "XCUIApplicationProcess.h"
#import "XCUIDevice+FBHelpers.h"
#import "XCUIElement.h"
#import "XCUIElement+FBCaching.h"
#import "XCUIElement+FBIsVisible.h"
#import "XCUIElement+FBUID.h"
#import "XCUIElement+FBUtilities.h"
#import "XCUIElement+FBWebDriverAttributes.h"
#import "XCUIElementQuery.h"
#import "FBElementHelpers.h"

static NSString* const FBUnknownBundleId = @"unknown";

static NSString* const FBExclusionAttributeFrame = @"frame";
static NSString* const FBExclusionAttributeEnabled = @"enabled";
static NSString* const FBExclusionAttributeVisible = @"visible";
static NSString* const FBExclusionAttributeAccessible = @"accessible";
static NSString* const FBExclusionAttributeNativeAccessibilityElement = @"nativeAccessibilityElement";
static NSString* const FBExclusionAttributeFocused = @"focused";
static NSString* const FBExclusionAttributePlaceholderValue = @"placeholderValue";
static NSString* const FBExclusionAttributeNativeFrame = @"nativeFrame";
static NSString* const FBExclusionAttributeTraits = @"traits";
static NSString* const FBExclusionAttributeMinValue = @"minValue";
static NSString* const FBExclusionAttributeMaxValue = @"maxValue";

static NSString *ViloxBlankString(id value) {
  return value == nil || value == NSNull.null ? @"" : [value isKindOfClass:NSString.class] ? value : nil;
}

static BOOL ViloxSnapshotIdentityMatches(id<FBXCElementSnapshot> before,
                                       id<FBXCElementSnapshot> custom,
                                       id<FBXCElementSnapshot> after) {
  if (nil == before || nil == custom || nil == after) return NO;
  NSString *uid = [FBXCElementSnapshotWrapper wdUIDWithSnapshot:custom];
  return uid.length > 0
    && [uid isEqualToString:[FBXCElementSnapshotWrapper wdUIDWithSnapshot:before]]
    && [uid isEqualToString:[FBXCElementSnapshotWrapper wdUIDWithSnapshot:after]]
    && before.elementType == custom.elementType && after.elementType == custom.elementType
    && [ViloxBlankString(before.identifier) isEqualToString:ViloxBlankString(custom.identifier)]
    && [ViloxBlankString(after.identifier) isEqualToString:ViloxBlankString(custom.identifier)]
    && [ViloxBlankString(before.placeholderValue) isEqualToString:ViloxBlankString(custom.placeholderValue)]
    && [ViloxBlankString(after.placeholderValue) isEqualToString:ViloxBlankString(custom.placeholderValue)];
}

BOOL FBViloxCanonicalRawValue(id<FBXCElementSnapshot> before,
                            id<FBXCElementSnapshot> custom,
                            id<FBXCElementSnapshot> after,
                            id _Nullable * _Nonnull value) {
  if (!ViloxSnapshotIdentityMatches(before, custom, after)
      || custom.elementType == XCUIElementTypeSecureTextField) return NO;
  NSString *first = ViloxBlankString(before.value), *last = ViloxBlankString(after.value);
  NSString *full = ViloxBlankString(custom.value);
  if (nil == first || nil == last || nil == full || ![first isEqualToString:last]) return NO;
  if (first.length == 0) {
    // Equality to a placeholder alone is never emptiness. Both raw standard
    // bookends must establish empty on this same native instance.
    if (full.length > 0 && ![full isEqualToString:ViloxBlankString(custom.placeholderValue)]) return NO;
    *value = @""; return YES;
  }
  if (full.length < first.length || ![[full substringToIndex:first.length] isEqualToString:first]) return NO;
  *value = full; return YES;
}

static BOOL ViloxSnapshotIndex(id<FBXCElementSnapshot> root, NSMutableDictionary *index) {
  // This channel proves complete editable values, not global tree UID uniqueness.
  // XCTest may repeat non-editable subtrees (for example scroll indicators).
  if (root.elementType == XCUIElementTypeTextField || root.elementType == XCUIElementTypeTextView
      || root.elementType == XCUIElementTypeSearchField) {
    NSString *uid = [FBXCElementSnapshotWrapper wdUIDWithSnapshot:root];
    if (uid.length == 0 || nil != index[uid]) return NO;
    index[uid] = root;
  }
  for (id<FBXCElementSnapshot> child in root.children) if (!ViloxSnapshotIndex(child, index)) return NO;
  return YES;
}

static NSSet *ViloxEditableUids(NSDictionary *index) {
  NSMutableSet *result = [NSMutableSet new];
  for (NSString *uid in index) {
    id<FBXCElementSnapshot> node = index[uid];
    if (node.elementType == XCUIElementTypeTextField || node.elementType == XCUIElementTypeTextView
        || node.elementType == XCUIElementTypeSearchField) [result addObject:uid];
  }
  return result;
}

static BOOL ViloxCanonicalizeTreeValues(NSMutableDictionary *tree, NSDictionary *before,
                                      NSDictionary *custom, NSDictionary *after) {
  NSString *type = tree[@"type"], *uid = tree[@"nativeId"];
  if ([type isEqualToString:@"TextField"] || [type isEqualToString:@"TextView"] || [type isEqualToString:@"SearchField"]) {
    id value = nil;
    if (![uid isKindOfClass:NSString.class] || !FBViloxCanonicalRawValue(before[uid], custom[uid], after[uid], &value)) return NO;
    tree[@"rawValue"] = value ?: NSNull.null;
  }
  for (NSMutableDictionary *child in tree[@"children"]) if (!ViloxCanonicalizeTreeValues(child, before, custom, after)) return NO;
  return YES;
}

// A non-editable tree and its visibility come from one native AX snapshot.
// Never copy attributes between snapshots of a scrolling page.
static BOOL ViloxSnapshotVisibilityComplete(id<FBXCElementSnapshot> snapshot, NSString **reason) {
  if (nil == snapshot) { *reason = @"bulk_snapshot_missing"; return NO; }
  if ([FBXCElementSnapshotWrapper wdUIDWithSnapshot:snapshot].length == 0) { *reason = @"bulk_identity_changed"; return NO; }
  CGRect frame = snapshot.frame;
  if (!isfinite(frame.origin.x) || !isfinite(frame.origin.y)
      || !isfinite(frame.size.width) || !isfinite(frame.size.height)
      || frame.size.width < 0 || frame.size.height < 0) { *reason = @"bulk_frame_invalid"; return NO; }
  NSNumber *visible = snapshot.additionalAttributes[FB_XCAXAIsVisibleAttribute];
  if (![visible isKindOfClass:NSNumber.class]) { *reason = @"bulk_visibility_missing"; return NO; }
  for (id<FBXCElementSnapshot> child in snapshot.children) {
    if (!ViloxSnapshotVisibilityComplete(child, reason)) return NO;
  }
  return YES;
}

static NSString *FBJsonPrefixedAttributeKey(NSString *key)
{
  return [NSString stringWithFormat:@"is%@%@",
          [[key substringToIndex:1] uppercaseString],
          [key substringFromIndex:1]];
}

_Nullable id extractIssueProperty(id issue, NSString *propertyName) {
  SEL selector = NSSelectorFromString(propertyName);
  NSMethodSignature *methodSignature = [issue methodSignatureForSelector:selector];
  if (nil == methodSignature) {
    return nil;
  }
  NSInvocation *invocation = [NSInvocation invocationWithMethodSignature:methodSignature];
  [invocation setSelector:selector];
  [invocation invokeWithTarget:issue];
  id __unsafe_unretained result;
  [invocation getReturnValue:&result];
  return result;
}

NSDictionary<NSString *, NSNumber *> *auditTypeNamesToValues(void) {
  static dispatch_once_t onceToken;
  static NSDictionary *result;
  dispatch_once(&onceToken, ^{
    // https://developer.apple.com/documentation/xctest/xcuiaccessibilityaudittype?language=objc
    result = @{
      @"XCUIAccessibilityAuditTypeAction": @(1UL << 32),
      @"XCUIAccessibilityAuditTypeAll": @(~0UL),
      @"XCUIAccessibilityAuditTypeContrast": @(1UL << 0),
      @"XCUIAccessibilityAuditTypeDynamicType": @(1UL << 16),
      @"XCUIAccessibilityAuditTypeElementDetection": @(1UL << 1),
      @"XCUIAccessibilityAuditTypeHitRegion": @(1UL << 2),
      @"XCUIAccessibilityAuditTypeParentChild": @(1UL << 33),
      @"XCUIAccessibilityAuditTypeSufficientElementDescription": @(1UL << 3),
      @"XCUIAccessibilityAuditTypeTextClipped": @(1UL << 17),
      @"XCUIAccessibilityAuditTypeTrait": @(1UL << 18),
    };
  });
  return result;
}

NSDictionary<NSNumber *, NSString *> *auditTypeValuesToNames(void) {
  static dispatch_once_t onceToken;
  static NSDictionary *result;
  dispatch_once(&onceToken, ^{
    NSMutableDictionary *inverted = [NSMutableDictionary new];
    [auditTypeNamesToValues() enumerateKeysAndObjectsUsingBlock:^(NSString* key, NSNumber *value, BOOL *stop) {
      inverted[value] = key;
    }];
    result = inverted.copy;
  });
  return result;
}

NSDictionary<NSString *, NSString *> *customExclusionAttributesMap(void) {
  static dispatch_once_t onceToken;
  static NSDictionary *result;
  dispatch_once(&onceToken, ^{
    result = @{
      FBExclusionAttributeVisible: FB_XCAXAIsVisibleAttributeName,
      FBExclusionAttributeAccessible: FB_XCAXAIsElementAttributeName,
    };
  });
  return result;
}

// Vilox: completeness refers to the current native accessibility snapshot only.
// Reaching a native depth/children cap is unknown, even when the frontier is a leaf.
static BOOL ViloxSnapshotScopeComplete(id<FBXCElementSnapshot> snapshot, NSUInteger depth,
                                      NSUInteger depthLimit, NSUInteger childLimit, NSUInteger *count)
{
  if (++(*count) > 12000 || depth >= depthLimit || snapshot.children.count >= childLimit) return NO;
  for (id<FBXCElementSnapshot> child in snapshot.children) {
    if (!ViloxSnapshotScopeComplete(child, depth + 1, depthLimit, childLimit, count)) return NO;
  }
  return YES;
}

@implementation XCUIApplication (FBHelpers)

- (BOOL)fb_waitForAppElement:(NSTimeInterval)timeout
{
  __block BOOL canDetectAxElement = YES;
  int currentProcessIdentifier = [self.accessibilityElement processIdentifier];
  BOOL result = [[[FBRunLoopSpinner new]
           timeout:timeout]
          spinUntilTrue:^BOOL{
    id<FBXCAccessibilityElement> currentAppElement = FBActiveAppDetectionPoint.sharedInstance.axElement;
    canDetectAxElement = nil != currentAppElement;
    if (!canDetectAxElement) {
      return YES;
    }
    return currentAppElement.processIdentifier == currentProcessIdentifier;
  }];
  return canDetectAxElement
    ? result
    : [self waitForExistenceWithTimeout:timeout];
}

+ (NSArray<NSDictionary<NSString *, id> *> *)fb_appsInfoWithAxElements:(NSArray<id<FBXCAccessibilityElement>> *)axElements
{
  NSMutableArray<NSDictionary<NSString *, id> *> *result = [NSMutableArray array];
  id<XCTMessagingChannel_RunnerToDaemon> proxy = [FBXCTestDaemonsProxy testRunnerProxy];
  for (id<FBXCAccessibilityElement> axElement in axElements) {
    NSMutableDictionary<NSString *, id> *appInfo = [NSMutableDictionary dictionary];
    pid_t pid = axElement.processIdentifier;
    appInfo[@"pid"] = @(pid);
    __block NSString *bundleId = nil;
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);
    [proxy _XCT_requestBundleIDForPID:pid
                                reply:^(NSString *bundleID, NSError *error) {
                                  if (nil == error) {
                                    bundleId = bundleID;
                                  } else {
                                    [FBLogger logFmt:@"Cannot request the bundle ID for process ID %@: %@", @(pid), error.description];
                                  }
                                  dispatch_semaphore_signal(sem);
                                }];
    dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(1 * NSEC_PER_SEC)));
    appInfo[@"bundleId"] = bundleId ?: FBUnknownBundleId;
    [result addObject:appInfo.copy];
  }
  return result.copy;
}

+ (NSArray<NSDictionary<NSString *, id> *> *)fb_activeAppsInfo
{
  return [self fb_appsInfoWithAxElements:[FBXCAXClientProxy.sharedClient activeApplications]];
}

- (BOOL)fb_deactivateWithDuration:(NSTimeInterval)duration error:(NSError **)error
{
  if(![[XCUIDevice sharedDevice] fb_goToHomescreenWithError:error]) {
    return NO;
  }
  [[NSRunLoop currentRunLoop] runUntilDate:[NSDate dateWithTimeIntervalSinceNow:MAX(duration, .0)]];
  [self activate];
  return YES;
}

- (NSDictionary *)fb_tree
{
  return [self fb_tree:nil];
}

- (NSDictionary *)fb_tree:(nullable NSSet<NSString *> *)excludedAttributes
{
  // Standard raw values distinguish empty from user content equal to a
  // placeholder. Custom raw values provide complete long content. Neither
  // channel substitutes for a failed read; stable same-instance pairs are required.
  // Resolve this App's native root, then acquire all page content and
  // visibility together. The preliminary root is not returned as page data.
  id<FBXCElementSnapshot> root = [self fb_standardSnapshot];
  NSMutableDictionary *beforeIndex = [NSMutableDictionary new], *customIndex = [NSMutableDictionary new], *afterIndex = [NSMutableDictionary new];
  BOOL rootIndexed = ViloxSnapshotIndex(root, customIndex);
  BOOL needsValueBookend = !rootIndexed || customIndex.count > 0;
  id<FBXCElementSnapshot> snapshot = root;
  NSUInteger snapshotCount = 1, visibilitySnapshotCount = 0;
  if (!needsValueBookend) {
    NSError *visibilityError = nil;
    NSArray *attributes = [FBStandardAttributeNames() arrayByAddingObject:FB_XCAXAIsVisibleAttributeName];
    snapshot = [FBXCAXClientProxy.sharedClient snapshotForElement:root.accessibilityElement
                                                       attributes:attributes inDepth:YES error:&visibilityError];
    snapshotCount++; visibilitySnapshotCount++;
    NSString *visibilityReason = @"bulk_read_failed";
    if (nil == visibilityError && !ViloxSnapshotIdentityMatches(root, snapshot, snapshot)) visibilityReason = @"bulk_identity_changed";
    if (nil != visibilityError || !ViloxSnapshotIdentityMatches(root, snapshot, snapshot)
        || !ViloxSnapshotVisibilityComplete(snapshot, &visibilityReason)) {
      return @{@"viloxSnapshot": @{@"scope": @"app-accessibility-snapshot", @"complete": @NO,
                                  @"rawValueSource": @"xctest-paired-raw-values-v2", @"rawValuesComplete": @NO,
                                  @"visibilityComplete": @NO, @"visibilityError": visibilityReason}};
    }
    [customIndex removeAllObjects];
    needsValueBookend = !ViloxSnapshotIndex(snapshot, customIndex) || customIndex.count > 0;
  }
  BOOL indexed = YES;
  // Raw-value bookends are needed only for editable fields in the returned
  // tree. Non-editable trees use the complete bulk AX snapshot directly.
  // The initial standard read is a valid first bookend only when it already
  // indexed editable fields. A field appearing in the bulk read instead
  // requires a new chronological standard/custom/standard set.
  id<FBXCElementSnapshot> before = snapshot, after = snapshot;
  if (needsValueBookend) {
    if (visibilitySnapshotCount > 0 || !rootIndexed) { before = [self fb_standardSnapshot]; snapshotCount++; }
    else before = root;
    snapshot = [self fb_customSnapshot];
    after = [self fb_standardSnapshot];
    snapshotCount += 2;
    [customIndex removeAllObjects];
    indexed = ViloxSnapshotIndex(before, beforeIndex) && ViloxSnapshotIndex(snapshot, customIndex);
  }
  NSMutableDictionary *tree = [[self.class dictionaryForElement:snapshot
                                                      recursive:YES
                                             excludedAttributes:excludedAttributes] mutableCopy];
  int depthLimit = FBConfiguration.sharedInstance.snapshotMaxDepth;
  int childLimit = FBConfiguration.sharedInstance.snapshotMaxChildren;
  NSUInteger count = 0;
  BOOL complete = depthLimit > 0 && childLimit > 0
    && ViloxSnapshotScopeComplete(snapshot, 0, (NSUInteger)depthLimit, (NSUInteger)childLimit, &count);
  BOOL valuesComplete = indexed && ViloxSnapshotIdentityMatches(before, snapshot, after)
    && ViloxSnapshotIndex(after, afterIndex)
    && [ViloxEditableUids(beforeIndex) isEqualToSet:ViloxEditableUids(customIndex)]
    && [ViloxEditableUids(afterIndex) isEqualToSet:ViloxEditableUids(customIndex)]
    && ViloxCanonicalizeTreeValues(tree, beforeIndex, customIndex, afterIndex);
  tree[@"viloxSnapshot"] = @{@"scope": @"app-accessibility-snapshot", @"complete": @(complete),
                            @"rawValueSource": @"xctest-paired-raw-values-v2", @"rawValuesComplete": @(valuesComplete),
                            @"rawValueSnapshotCount": @(snapshotCount),
                            @"visibilityComplete": @YES, @"visibilitySnapshotCount": @(visibilitySnapshotCount),
                            @"rawValueError": valuesComplete ? @"" : @"snapshot_pair_changed",
                            @"depthLimit": @(depthLimit), @"childLimit": @(childLimit), @"nodeCount": @(count)};
  return tree;
}

- (NSDictionary *)fb_accessibilityTree
{
  id<FBXCElementSnapshot> snapshot = [self fb_standardSnapshot];
  return [self.class accessibilityInfoForElement:snapshot];
}

+ (NSDictionary *)dictionaryForElement:(id<FBXCElementSnapshot>)snapshot 
                             recursive:(BOOL)recursive
                    excludedAttributes:(nullable NSSet<NSString *> *)excludedAttributes
{
  NSMutableDictionary *info = [[NSMutableDictionary alloc] init];
  info[@"type"] = [FBElementTypeTransformer shortStringWithElementType:snapshot.elementType];
  info[@"rawIdentifier"] = FBValueOrNull([snapshot.identifier isEqual:@""] ? nil : snapshot.identifier);
  FBXCElementSnapshotWrapper *wrappedSnapshot = [FBXCElementSnapshotWrapper ensureWrapped:snapshot];
  // Vilox: expose the native accessibility identity for snapshot differencing.
  info[@"nativeId"] = FBValueOrNull([FBXCElementSnapshotWrapper wdUIDWithSnapshot:snapshot]);
  // Vilox: keyboard focus differs from the tvOS-style WebDriver focus attribute.
  info[@"hasKeyboardFocus"] = @(snapshot.hasKeyboardFocus);
  info[@"isSelected"] = @([wrappedSnapshot isWDSelected]);
  info[@"name"] = FBValueOrNull(wrappedSnapshot.wdName);
  info[@"value"] = FBValueOrNull(wrappedSnapshot.wdValue);
  // Vilox: keep raw input content separate from WebDriver's placeholder fallback.
  info[@"rawValue"] = FBValueOrNull(snapshot.value);
  info[@"label"] = FBValueOrNull(wrappedSnapshot.wdLabel);
  info[@"rect"] = wrappedSnapshot.wdRect;
  if (excludedAttributes == nil || ![excludedAttributes containsObject:@"customActions"]) {
    info[@"customActions"] = FBValueOrNull(wrappedSnapshot.wdCustomActions);
  }
  
  NSDictionary<NSString *, NSString *(^)(void)> *attributeBlocks = [self fb_attributeBlockMapForWrappedSnapshot:wrappedSnapshot];

  NSSet *nonPrefixedKeys = [NSSet setWithObjects:
                            FBExclusionAttributeFrame,
                            FBExclusionAttributePlaceholderValue,
                            FBExclusionAttributeNativeFrame,
                            FBExclusionAttributeTraits,
                            FBExclusionAttributeMinValue,
                            FBExclusionAttributeMaxValue,
                            nil];

  for (NSString *key in attributeBlocks) {
      if (excludedAttributes == nil || ![excludedAttributes containsObject:key]) {
          NSString *value = ((NSString * (^)(void))attributeBlocks[key])();
          if ([nonPrefixedKeys containsObject:key]) {
              info[key] = value;
          } else {
              info[FBJsonPrefixedAttributeKey(key)] = value;
          }
      }
  }

  if (!recursive) {
    return info.copy;
  }

  NSArray *childElements = snapshot.children;
  if ([childElements count]) {
    info[@"children"] = [[NSMutableArray alloc] init];
    for (id<FBXCElementSnapshot> childSnapshot in childElements) {
      @autoreleasepool {
        [info[@"children"] addObject:[self dictionaryForElement:childSnapshot
                                                      recursive:YES
                                             excludedAttributes:excludedAttributes]];
      }
    }
  }
  return info;
}

// Helper used by `dictionaryForElement:` to assemble attribute value blocks,
// including both common attributes and conditionally included ones like placeholderValue.
+ (NSDictionary<NSString *, NSString *(^)(void)> *)fb_attributeBlockMapForWrappedSnapshot:(FBXCElementSnapshotWrapper *)wrappedSnapshot

{
  // Base attributes common to every element
  NSMutableDictionary<NSString *, id(^)(void)> *blocks =
  [@{
    FBExclusionAttributeFrame: ^{
    return NSStringFromCGRect(wrappedSnapshot.wdFrame);
  },
    FBExclusionAttributeNativeFrame: ^{
    return NSStringFromCGRect(wrappedSnapshot.wdNativeFrame);
  },
    FBExclusionAttributeEnabled: ^{
    return [@([wrappedSnapshot isWDEnabled]) stringValue];
  },
    FBExclusionAttributeVisible: ^{
    return [@([wrappedSnapshot isWDVisible]) stringValue];
  },
    FBExclusionAttributeAccessible: ^{
    return [@([wrappedSnapshot isWDAccessible]) stringValue];
  },
    FBExclusionAttributeNativeAccessibilityElement: ^{
    return [@([wrappedSnapshot isWDNativeAccessibilityElement]) stringValue];
  },
    FBExclusionAttributeFocused: ^{
    return [@([wrappedSnapshot isWDFocused]) stringValue];
  },
    FBExclusionAttributeTraits: ^{
    return wrappedSnapshot.wdTraits;
  }
  } mutableCopy];
  
  XCUIElementType elementType = wrappedSnapshot.elementType;
  
  // Text-input placeholder (only for elements that support inner text)
  if (FBDoesElementSupportInnerText(elementType)) {
    blocks[FBExclusionAttributePlaceholderValue] = ^{
      return (NSString *)FBValueOrNull(wrappedSnapshot.wdPlaceholderValue);
    };
  }
  
  // Only for elements that support min/max value
  if (FBDoesElementSupportMinMaxValue(elementType)) {
    blocks[FBExclusionAttributeMinValue] = ^{
      return wrappedSnapshot.wdMinValue;
    };
    blocks[FBExclusionAttributeMaxValue] = ^{
      return wrappedSnapshot.wdMaxValue;
    };
  }
  
  return [blocks copy];
}

+ (NSDictionary *)accessibilityInfoForElement:(id<FBXCElementSnapshot>)snapshot
{
  FBXCElementSnapshotWrapper *wrappedSnapshot = [FBXCElementSnapshotWrapper ensureWrapped:snapshot];
  BOOL isAccessible = [wrappedSnapshot isWDAccessible];
  BOOL isVisible = [wrappedSnapshot isWDVisible];

  NSMutableDictionary *info = [[NSMutableDictionary alloc] init];

  if (isAccessible) {
    if (isVisible) {
      info[@"value"] = FBValueOrNull(wrappedSnapshot.wdValue);
      info[@"label"] = FBValueOrNull(wrappedSnapshot.wdLabel);
    }
  } else {
    NSMutableArray *children = [[NSMutableArray alloc] init];
    for (id<FBXCElementSnapshot> childSnapshot in snapshot.children) {
      @autoreleasepool {
        NSDictionary *childInfo = [self accessibilityInfoForElement:childSnapshot];
        if ([childInfo count]) {
          [children addObject: childInfo];
        }
      }
    }
    if ([children count]) {
      info[@"children"] = [children copy];
    }
  }
  if ([info count]) {
    info[@"type"] = [FBElementTypeTransformer shortStringWithElementType:snapshot.elementType];
    info[@"rawIdentifier"] = FBValueOrNull([snapshot.identifier isEqual:@""] ? nil : snapshot.identifier);
    info[@"name"] = FBValueOrNull(wrappedSnapshot.wdName);
  } else {
    return nil;
  }
  return info;
}

- (NSString *)fb_xmlRepresentation
{
  return [self fb_xmlRepresentationWithOptions:nil];
}

- (NSString *)fb_xmlRepresentationWithOptions:(FBXMLGenerationOptions *)options
{
  return [FBXPath xmlStringWithRootElement:self options:options];
}

- (NSString *)fb_descriptionRepresentation
{
  NSMutableArray<NSString *> *childrenDescriptions = [NSMutableArray array];
  for (XCUIElement *child in [self.fb_query childrenMatchingType:XCUIElementTypeAny].allElementsBoundByIndex) {
    [childrenDescriptions addObject:child.debugDescription];
  }
  // debugDescription property of XCUIApplication instance shows descendants addresses in memory
  // instead of the actual information about them, however the representation works properly
  // for all descendant elements
  return (0 == childrenDescriptions.count) ? self.debugDescription : [childrenDescriptions componentsJoinedByString:@"\n\n"];
}

- (XCUIElement *)fb_activeElement
{
  return [[[self.fb_query descendantsMatchingType:XCUIElementTypeAny]
           matchingPredicate:[NSPredicate predicateWithFormat:@"hasKeyboardFocus == YES"]]
          fb_firstMatch];
}

#if TARGET_OS_TV
- (XCUIElement *)fb_focusedElement
{
  return [[[self.fb_query descendantsMatchingType:XCUIElementTypeAny]
           matchingPredicate:[NSPredicate predicateWithFormat:@"hasFocus == true"]]
          fb_firstMatch];
}
#endif

- (BOOL)fb_dismissKeyboardWithKeyNames:(nullable NSArray<NSString *> *)keyNames
                                 error:(NSError **)error
{
  BOOL (^isKeyboardInvisible)(void) = ^BOOL(void) {
    return ![FBKeyboard waitUntilVisibleForApplication:self
                                               timeout:0
                                                 error:nil];
  };

  if (isKeyboardInvisible()) {
    // Short circuit if the keyboard is not visible
    return YES;
  }

#if TARGET_OS_TV
  [[XCUIRemote sharedRemote] pressButton:XCUIRemoteButtonMenu];
#else
  NSArray<XCUIElement *> *(^findMatchingKeys)(NSPredicate *) = ^NSArray<XCUIElement *> *(NSPredicate * predicate) {
    NSPredicate *keysPredicate = [NSPredicate predicateWithFormat:@"elementType == %@", @(XCUIElementTypeKey)];
    XCUIElementQuery *parentView = [[self.keyboard descendantsMatchingType:XCUIElementTypeOther]
                                    containingPredicate:keysPredicate];
    return [[parentView childrenMatchingType:XCUIElementTypeAny]
            matchingPredicate:predicate].allElementsBoundByIndex;
  };

  if (nil != keyNames && keyNames.count > 0) {
    NSPredicate *searchPredicate = [NSPredicate predicateWithBlock:^BOOL(id<FBXCElementSnapshot> snapshot, NSDictionary *bindings) {
      if (snapshot.elementType != XCUIElementTypeKey && snapshot.elementType != XCUIElementTypeButton) {
        return NO;
      }

      return (nil != snapshot.identifier && [keyNames containsObject:snapshot.identifier])
        || (nil != snapshot.label && [keyNames containsObject:snapshot.label]);
    }];
    NSArray *matchedKeys = findMatchingKeys(searchPredicate);
    if (matchedKeys.count > 0) {
      for (XCUIElement *matchedKey in matchedKeys) {
        if (!matchedKey.exists) {
          continue;
        }

        [matchedKey tap];
        if (isKeyboardInvisible()) {
          return YES;
        }
      }
    }
  }
  
#if !TARGET_OS_WATCH
  if ([UIDevice.currentDevice userInterfaceIdiom] == UIUserInterfaceIdiomPad) {
    NSPredicate *searchPredicate = [NSPredicate predicateWithFormat:@"elementType IN %@",
                                    @[@(XCUIElementTypeKey), @(XCUIElementTypeButton)]];
    NSArray *matchedKeys = findMatchingKeys(searchPredicate);
    if (matchedKeys.count > 0) {
      [matchedKeys[matchedKeys.count - 1] tap];
    }
  }
#endif
#endif
  NSString *errorDescription = @"Did not know how to dismiss the keyboard. Try to dismiss it in the way supported by your application under test.";
  return [[[[FBRunLoopSpinner new]
            timeout:3]
           timeoutErrorMessage:errorDescription]
          spinUntilTrue:isKeyboardInvisible
          error:error];
}

- (NSArray<NSDictionary<NSString *, NSString*> *> *)fb_performAccessibilityAuditWithAuditTypesSet:(NSSet<NSString *> *)auditTypes
                                                                                            error:(NSError **)error;
{
  uint64_t numTypes = 0;
  NSDictionary *namesMap = auditTypeNamesToValues();
  for (NSString *value in auditTypes) {
    NSNumber *typeValue = namesMap[value];
    if (nil == typeValue) {
      NSString *reason = [NSString stringWithFormat:@"Audit type value '%@' is not known. Only the following audit types are supported: %@", value, namesMap.allKeys];
      @throw [NSException exceptionWithName:FBInvalidArgumentException reason:reason userInfo:@{}];
    }
    numTypes |= [typeValue unsignedLongLongValue];
  }
  return [self fb_performAccessibilityAuditWithAuditTypes:numTypes error:error];
}

- (NSArray<NSDictionary<NSString *, NSString*> *> *)fb_performAccessibilityAuditWithAuditTypes:(uint64_t)auditTypes
                                                                                         error:(NSError **)error;
{
  SEL selector = NSSelectorFromString(@"performAccessibilityAuditWithAuditTypes:issueHandler:error:");
  if (![self respondsToSelector:selector]) {
    [[[FBErrorBuilder alloc]
      withDescription:@"Accessibility audit is only supported since iOS 17/Xcode 15"]
     buildError:error];
    return nil;
  }

  // These custom attributes could take too long to fetch, thus excluded
  NSSet *customAttributesToExclude = [NSSet setWithArray:[customExclusionAttributesMap() allKeys]];
  NSMutableArray<NSDictionary *> *resultArray = [NSMutableArray array];
  NSMethodSignature *methodSignature = [self methodSignatureForSelector:selector];
  NSInvocation *invocation = [NSInvocation invocationWithMethodSignature:methodSignature];
  [invocation setSelector:selector];
  [invocation setArgument:&auditTypes atIndex:2];
  BOOL (^issueHandler)(id) = ^BOOL(id issue) {
    @autoreleasepool {
      NSString *auditType = @"";
      NSDictionary *valuesToNamesMap = auditTypeValuesToNames();
      NSNumber *auditTypeValue = [issue valueForKey:@"auditType"];
      if (nil != auditTypeValue) {
        auditType = valuesToNamesMap[auditTypeValue] ?: [auditTypeValue stringValue];
      }
      
      id extractedElement = extractIssueProperty(issue, @"element");
      
      id<FBXCElementSnapshot> elementSnapshot = [extractedElement fb_cachedSnapshot] ?: [extractedElement fb_standardSnapshot];
      NSDictionary *elementAttributes = elementSnapshot
      ? [self.class dictionaryForElement:elementSnapshot
                               recursive:NO
                      excludedAttributes:customAttributesToExclude]
      : @{};
      
      [resultArray addObject:@{
        @"detailedDescription": extractIssueProperty(issue, @"detailedDescription") ?: @"",
        @"compactDescription": extractIssueProperty(issue, @"compactDescription") ?: @"",
        @"auditType": auditType,
        @"element": [extractedElement description] ?: @"",
        @"elementDescription": [extractedElement debugDescription] ?: @"",
        @"elementAttributes": elementAttributes ?: @{},
      }];
      return YES;
    }
  };
  [invocation setArgument:&issueHandler atIndex:3];
  [invocation setArgument:&error atIndex:4];
  [invocation invokeWithTarget:self];
  BOOL isSuccessful;
  [invocation getReturnValue:&isSuccessful];
  return isSuccessful ? resultArray.copy : nil;
}

+ (instancetype)fb_activeApplication
{
  return [self fb_activeApplicationWithDefaultBundleId:nil];
}

+ (NSArray<XCUIApplication *> *)fb_activeApplications
{
  NSArray<id<FBXCAccessibilityElement>> *activeApplicationElements = [FBXCAXClientProxy.sharedClient activeApplications];
  NSMutableArray<XCUIApplication *> *result = [NSMutableArray array];
  if (activeApplicationElements.count > 0) {
    for (id<FBXCAccessibilityElement> applicationElement in activeApplicationElements) {
      XCUIApplication *app = [XCUIApplication fb_applicationWithPID:applicationElement.processIdentifier];
      if (nil != app) {
        [result addObject:app];
      }
    }
  }
  return result.count > 0 ? result.copy : @[self.class.fb_systemApplication];
}

+ (instancetype)fb_activeApplicationWithDefaultBundleId:(nullable NSString *)bundleId
{
  NSArray<id<FBXCAccessibilityElement>> *activeApplicationElements = [FBXCAXClientProxy.sharedClient activeApplications];
  id<FBXCAccessibilityElement> activeApplicationElement = nil;
  id<FBXCAccessibilityElement> currentElement = nil;
  if (nil != bundleId) {
    currentElement = FBActiveAppDetectionPoint.sharedInstance.axElement;
    if (nil != currentElement) {
      NSArray<NSDictionary *> *appInfos = [self fb_appsInfoWithAxElements:@[currentElement]];
      [FBLogger logFmt:@"Detected on-screen application: %@", appInfos.firstObject[@"bundleId"]];
      if ([[appInfos.firstObject objectForKey:@"bundleId"] isEqualToString:(id)bundleId]) {
        activeApplicationElement = currentElement;
      }
    }
  }
  if (nil == activeApplicationElement && activeApplicationElements.count > 1) {
    if (nil != bundleId) {
      NSArray<NSDictionary *> *appInfos = [self fb_appsInfoWithAxElements:activeApplicationElements];
      NSMutableArray<NSString *> *bundleIds = [NSMutableArray array];
      for (NSDictionary *appInfo in appInfos) {
        [bundleIds addObject:(NSString *)appInfo[@"bundleId"]];
      }
      [FBLogger logFmt:@"Detected system active application(s): %@", bundleIds];
      // Try to select the desired application first
      for (NSUInteger appIdx = 0; appIdx < appInfos.count; appIdx++) {
        if ([[[appInfos objectAtIndex:appIdx] objectForKey:@"bundleId"] isEqualToString:(id)bundleId]) {
          activeApplicationElement = [activeApplicationElements objectAtIndex:appIdx];
          break;
        }
      }
    }
    // Fall back to the "normal" algorithm if the desired application is either
    // not set or is not active
    if (nil == activeApplicationElement) {
      if (nil == currentElement) {
        currentElement = FBActiveAppDetectionPoint.sharedInstance.axElement;
      }
      if (nil == currentElement) {
        [FBLogger log:@"Cannot precisely detect the current application. Will use the system's recently active one"];
        if (nil == bundleId) {
          [FBLogger log:@"Consider changing the 'defaultActiveApplication' setting to the bundle identifier of the desired application under test"];
        }
      } else {
        for (id<FBXCAccessibilityElement> appElement in activeApplicationElements) {
          if (appElement.processIdentifier == currentElement.processIdentifier) {
            activeApplicationElement = appElement;
            break;
          }
        }
      }
    }
  }

  if (nil != activeApplicationElement) {
    XCUIApplication *application = [XCUIApplication fb_applicationWithPID:activeApplicationElement.processIdentifier];
    if (nil != application) {
      return application;
    }
    [FBLogger log:@"Cannot translate the active process identifier into an application object"];
  }

  if (activeApplicationElements.count > 0) {
    [FBLogger logFmt:@"Getting the most recent active application (out of %@ total items)", @(activeApplicationElements.count)];
    for (id<FBXCAccessibilityElement> appElement in activeApplicationElements) {
      XCUIApplication *application = [XCUIApplication fb_applicationWithPID:appElement.processIdentifier];
      if (nil != application) {
        return application;
      }
    }
  }

  [FBLogger log:@"Cannot retrieve any active applications. Assuming the system application is the active one"];
  return [self fb_systemApplication];
}

+ (instancetype)fb_systemApplication
{
  return [self fb_applicationWithPID:
                           [[FBXCAXClientProxy.sharedClient systemApplication] processIdentifier]];
}

+ (instancetype)fb_applicationWithPID:(pid_t)processID
{
  return [FBXCAXClientProxy.sharedClient monitoredApplicationWithProcessIdentifier:processID];
}

+ (BOOL)fb_switchToSystemApplicationWithError:(NSError **)error
{
  XCUIApplication *systemApp = self.fb_systemApplication;
  @try {
    if (systemApp.running) {
      [systemApp activate];
    } else {
      [systemApp launch];
    }
  } @catch (NSException *e) {
    return [[[FBErrorBuilder alloc]
             withDescription:nil == e ? @"Cannot open the home screen" : e.reason]
            buildError:error];
  }
  return YES;
}

- (BOOL)fb_isSameAppAs:(nullable XCUIApplication *)otherApp
{
  if (nil == otherApp) {
    return NO;
  }
  return self == otherApp || [self.bundleID isEqualToString:(NSString *)otherApp.bundleID];
}

+ (nullable XCUIElement *)fb_elementForSnapshot:(id<FBXCElementSnapshot>)snapshot
                                    underElement:(XCUIElement *)rootElement
{
  NSString *uid = [FBXCElementSnapshotWrapper wdUIDWithSnapshot:snapshot];
  if (nil == uid) {
    return nil;
  }
  NSPredicate *predicate = [NSPredicate predicateWithFormat:@"%K = %@",
                             FBStringify(FBXCElementSnapshotWrapper, fb_uid), uid];
  // Filtering by the snapshot's own type (instead of XCUIElementTypeAny) lets
  // the query narrow down before the uid predicate is even applied.
  return [[rootElement.fb_query descendantsMatchingType:snapshot.elementType]
          matchingPredicate:predicate].allElementsBoundByIndex.firstObject;
}

@end
