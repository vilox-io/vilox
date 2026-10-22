#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <math.h>
#import <string.h>

static BOOL ViloxCaptureReject(NSError **error, NSString *stage) {
    if (error) *error = [NSError errorWithDomain:@"hit-point-test" code:1 userInfo:@{NSLocalizedDescriptionKey: stage}];
    return NO;
}
#include "NativeHitPoint.inc"

@interface HitPointFixture : NSObject
@property(nonatomic) CGPoint point;
@property(nonatomic, getter=isHittable) BOOL hittable;
@property(nonatomic, copy) NSString *missingGetter;
@property(nonatomic, copy) NSString *wrongGetter;
@property(nonatomic) NSUInteger reads;
@end
@implementation HitPointFixture
- (CGPoint)hitPoint { self.reads++; return self.point; }
- (BOOL)respondsToSelector:(SEL)selector {
    return ![NSStringFromSelector(selector) isEqualToString:self.missingGetter] && [super respondsToSelector:selector];
}
- (NSMethodSignature *)methodSignatureForSelector:(SEL)selector {
    if ([NSStringFromSelector(selector) isEqualToString:self.wrongGetter])
        return [NSMethodSignature signatureWithObjCTypes:"@16@0:8"];
    return [super methodSignatureForSelector:selector];
}
@end

static NSUInteger checks;
static void require(BOOL condition, NSString *message) {
    checks++;
    if (!condition) { fprintf(stderr, "Native hit-point check failed: %s\n", message.UTF8String); exit(1); }
}

int main(void) {
    @autoreleasepool {
        CGRect row = CGRectMake(20, 792, 362, 28);
        HitPointFixture *result = [HitPointFixture new];
        result.point = CGPointMake(360, 806); result.hittable = YES;
        NSError *error = nil;
        NSArray *frozen = ViloxCapturedHitPoint(result, row, &error);
        require([frozen isEqual:@[@360, @806]] && error == nil, @"wide switch row preserves the native point, not the row center");
        result.point = CGPointMake(361, 806);
        require([frozen isEqual:@[@360, @806]], @"later native result mutation cannot change a captured point");
        for (NSString *name in @[@"hitPoint", @"isHittable"]) {
            result.missingGetter = name; error = nil; result.reads = 0;
            require(ViloxCapturedHitPoint(result, row, &error) == nil && error != nil && result.reads == 0,
                    @"missing getter rejects before reading a struct");
            result.missingGetter = nil; result.wrongGetter = name; error = nil;
            require(ViloxCapturedHitPoint(result, row, &error) == nil && error != nil && result.reads == 0,
                    @"wrong getter ABI rejects before reading a struct");
            result.wrongGetter = nil;
        }
        NSArray<NSValue *> *invalid = @[
            [NSValue valueWithPoint:NSMakePoint(NAN, 806)], [NSValue valueWithPoint:NSMakePoint(INFINITY, 806)],
            [NSValue valueWithPoint:NSMakePoint(360, NAN)], [NSValue valueWithPoint:NSMakePoint(360, -INFINITY)],
            [NSValue valueWithPoint:NSMakePoint(19, 806)], [NSValue valueWithPoint:NSMakePoint(382, 806)],
            [NSValue valueWithPoint:NSMakePoint(360, 791)], [NSValue valueWithPoint:NSMakePoint(360, 820)]];
        for (NSValue *value in invalid) {
            result.point = NSPointToCGPoint(value.pointValue); error = nil;
            require(ViloxCapturedHitPoint(result, row, &error) == nil && error != nil,
                    @"nonfinite and out-of-target points reject");
        }
        result.point = CGPointMake(20, 792); error = nil;
        require([ViloxCapturedHitPoint(result, row, &error) isEqual:@[@20, @792]], @"left and top edges are included");
        result.hittable = NO; result.reads = 0; error = nil;
        require(ViloxCapturedHitPoint(result, row, &error) == nil && error == nil && result.reads == 0,
                @"unhittable results never provide a dispatch point");
        require(ViloxCapturedHitPoint(nil, row, &error) == nil && error == nil, @"missing native result stays unavailable");
        printf("Native hit-point ABI/capture: %lu isolated production-function checks passed; no XCTest/device execution\n", (unsigned long)checks);
    }
    return 0;
}
