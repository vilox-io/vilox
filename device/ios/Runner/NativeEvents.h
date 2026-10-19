#import <Foundation/Foundation.h>
#import <UIKit/UIKit.h>
#import <XCTest/XCTest.h>

NS_ASSUME_NONNULL_BEGIN

// The only Objective-C exception boundary and private XCTest surface in the runner.
// Records are completely constructed before dispatch. No fallback sends public tap/type calls.
@interface ViloxNativeEvents : NSObject
+ (nullable NSDictionary *)geometryForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (nullable NSDictionary *)captureForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (nullable id)recordForOperation:(NSString *)operation
                           point:(CGPoint)point
                             end:(CGPoint)end
                        duration:(double)duration
                            text:(NSString *)text
                     orientation:(NSInteger)orientation
                           error:(NSError **)error;
+ (BOOL)submitRecord:(id)record
          completion:(void (^)(BOOL success, NSString *basis))completion
               error:(NSError **)error;
+ (BOOL)lifecycle:(NSString *)operation application:(XCUIApplication *)app error:(NSError **)error;
@end

NS_ASSUME_NONNULL_END
