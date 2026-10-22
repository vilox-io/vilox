#import <Foundation/Foundation.h>
#import <string.h>

static BOOL ViloxCaptureReject(NSError **error, NSString *stage) {
    if (error) *error = [NSError errorWithDomain:@"attribute-test" code:1 userInfo:@{NSLocalizedDescriptionKey:stage}];
    return NO;
}
#include "NativeAttributeNames.inc"

static NSUInteger mode;
static NSMutableArray<NSArray *> *requests;
@interface AttributeFixture : NSObject
@end
@implementation AttributeFixture
+ (NSArray *)sanitizedElementSnapshotHierarchyAttributesForAttributes:(NSArray *)attributes isMacOS:(BOOL)isMacOS {
    NSCAssert(attributes == nil && !isMacOS, @"default hierarchy request changed");
    if (mode == 1) return (id)@{};
    if (mode == 2) return @[];
    if (mode == 3) return @[@1];
    return @[@"frame", @"TruncatedValue"];
}
+ (NSSet *)axAttributesForElementSnapshotKeyPaths:(NSArray *)keyPaths isMacOS:(BOOL)isMacOS {
    NSCAssert(!isMacOS, @"iOS mapping changed");
    [requests addObject:keyPaths];
    if (mode == 4) return (id)@[@"Value"];
    if (mode == 5) return [NSSet set];
    if (mode == 6) return [NSSet setWithObject:@1];
    if (mode == 7) @throw [NSException exceptionWithName:@"native" reason:@"fixture" userInfo:nil];
    if ([keyPaths isEqual:@[@"value"]]) return [NSSet setWithObject:@"Value"];
    NSCAssert([keyPaths isEqual:@[@"placeholderValue"]], @"unexpected logical attribute");
    return [NSSet setWithArray:@[@"PlaceholderValue", @"Value"]];
}
+ (BOOL)respondsToSelector:(SEL)selector {
    if (mode == 8 && selector == @selector(axAttributesForElementSnapshotKeyPaths:isMacOS:)) return NO;
    return [super respondsToSelector:selector];
}
+ (NSMethodSignature *)methodSignatureForSelector:(SEL)selector {
    if (mode == 9 && selector == @selector(axAttributesForElementSnapshotKeyPaths:isMacOS:))
        return [NSMethodSignature signatureWithObjCTypes:"@28@0:8@16q24"];
    if (mode == 10 && selector == @selector(sanitizedElementSnapshotHierarchyAttributesForAttributes:isMacOS:))
        return [NSMethodSignature signatureWithObjCTypes:"q28@0:8@16B24"];
    return [super methodSignatureForSelector:selector];
}
@end

int main(void) {
    @autoreleasepool {
        requests = [NSMutableArray new];
        NSError *error;
        NSArray *actual = ViloxHierarchyAttributeNames(AttributeFixture.class, @"IsVisible", &error);
        NSCAssert(([actual isEqual:@[@"IsVisible", @"PlaceholderValue", @"TruncatedValue", @"Value", @"frame"]] && !error),
                  @"must preserve defaults and logical Value/Placeholder without sanitizing them again");
        NSCAssert(([requests isEqual:@[@[@"value"], @[@"placeholderValue"]]]), @"must resolve both logical key paths");
        for (mode = 1; mode <= 10; mode++) {
            error = nil;
            NSCAssert(!ViloxHierarchyAttributeNames(AttributeFixture.class, @"IsVisible", &error) && error,
                      @"invalid attribute source must reject");
        }
        mode = 0; error = nil;
        NSCAssert(!ViloxHierarchyAttributeNames(AttributeFixture.class, @"", &error) && error,
                  @"missing native visibility name must reject");
        puts("Native hierarchy attribute plan: production function checks passed; no XCTest/device execution");
    }
    return 0;
}
