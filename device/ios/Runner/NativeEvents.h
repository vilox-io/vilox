#import <Foundation/Foundation.h>
#import <UIKit/UIKit.h>
#import <XCTest/XCTest.h>

NS_ASSUME_NONNULL_BEGIN

FOUNDATION_EXPORT NSErrorDomain const ViloxNativeErrorDomain;
typedef NS_ENUM(NSInteger, ViloxNativeErrorCode) {
    ViloxNativeErrorCodeFailure = 1,
    ViloxNativeErrorCodeCaptureChanged = 2,
};

// The only Objective-C exception boundary and private XCTest surface in the runner.
// Records are completely constructed before dispatch. No fallback sends public tap/type calls.
@interface ViloxNativeEvents : NSObject
+ (nullable NSNumber *)foregroundForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (nullable NSDictionary *)geometryForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (nullable NSDictionary *)screenshotForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (nullable NSDictionary *)captureForApplication:(XCUIApplication *)app projection:(NSString *)projection error:(NSError **)error;
+ (nullable NSDictionary *)actionSampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error;
+ (nullable NSDictionary *)candidateForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error;
// Resolve only the retained AX target for input preflight; never recapture the full screen.
+ (nullable NSDictionary *)targetStateForElement:(XCUIElement *)element application:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error;
+ (nullable NSNumber *)keyboardFocusForElement:(XCUIElement *)element application:(XCUIApplication *)app expectedIdentity:(NSString *)expectedIdentity error:(NSError **)error;
+ (nullable NSDictionary *)textStateForElement:(XCUIElement *)element application:(XCUIApplication *)app expectedValue:(nullable NSString *)expectedValue error:(NSError **)error;
+ (nullable id)recordForOperation:(NSString *)operation
                           point:(CGPoint)point
                             end:(CGPoint)end
                        duration:(double)duration
                            text:(NSString *)text
                     orientation:(NSInteger)orientation
                           error:(NSError **)error;
+ (nullable id)pinchRecordAtCenter:(CGPoint)center radius:(double)radius scale:(double)scale
                         duration:(double)duration orientation:(NSInteger)orientation error:(NSError **)error;
+ (BOOL)submitRecord:(id)record
          completion:(void (^)(BOOL success, NSString *basis))completion
               error:(NSError **)error;
+ (nullable NSDictionary *)lifecycle:(NSString *)operation application:(XCUIApplication *)app error:(NSError **)error;
// Read-only transition confirmation; call after the synchronous desktop activation returns.
+ (BOOL)confirmBackgroundForApplication:(XCUIApplication *)app;
@end

NS_ASSUME_NONNULL_END
