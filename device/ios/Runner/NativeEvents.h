#import <Foundation/Foundation.h>
#import <UIKit/UIKit.h>
#import <XCTest/XCTest.h>

NS_ASSUME_NONNULL_BEGIN

FOUNDATION_EXPORT NSErrorDomain const ViloxNativeErrorDomain;
FOUNDATION_EXPORT NSString *const ViloxCommandIssueKey;
typedef NS_ENUM(NSInteger, ViloxNativeErrorCode) {
    ViloxNativeErrorCodeFailure = 1,
    ViloxNativeErrorCodeCaptureChanged = 2,
};

// The only Objective-C exception boundary and private XCTest surface in the runner.
// Records are completely constructed before dispatch. No fallback sends public tap/type calls.
@interface ViloxNativeEvents : NSObject
+ (nullable NSNumber *)foregroundForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (nullable NSDictionary *)geometryForApplication:(XCUIApplication *)app error:(NSError **)error;
+ (nullable NSDictionary *)captureForApplication:(XCUIApplication *)app projection:(NSString *)projection fields:(NSSet<NSString *> *)fields error:(NSError **)error;
+ (nullable NSDictionary *)actionSampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error;
// One pure binding plan over this sample's final canonical frozen nodes.
// All structure/identities remain; only selected unique AX bindings are built.
+ (nullable NSDictionary *)actionSampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields
                                     bindingIndices:(NSIndexSet * _Nullable (^)(NSDictionary *, NSError **))bindingIndices
                                            current:(BOOL (^)(NSError **))current error:(NSError **)error;
+ (nullable NSDictionary *)candidateForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error;
// A scroll read plan over complete standard B/A structure. It selects only
// the visibility domain; all global selector occurrences remain observable.
+ (nullable NSDictionary *)actionSampleForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields
                                     bindingIndices:(NSIndexSet * _Nullable (^)(NSDictionary *, NSError **))bindingIndices
                                     visibilityPlan:(NSDictionary * _Nullable (^)(NSDictionary *, NSError **))visibilityPlan
                                            current:(BOOL (^)(NSError **))current error:(NSError **)error;
// One synchronous read: each pure query plan has matches/certain index sets
// over this capture's frozen nodes. Unknown matches remain in matches.
// The same planner is called independently on A before publishing the read.
// current checks the owning read between native requests; it adds no deadline.
+ (nullable NSDictionary *)candidateForApplication:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields
                                  matchingIndices:(NSArray<NSDictionary<NSString *, NSIndexSet *> *> * _Nullable (^)(NSDictionary *, NSError **))matchingIndices
                                          current:(BOOL (^)(NSError **))current error:(NSError **)error;
// Uses XCTest's own quiescence wait under the caller's bounded budget. A false
// result only means the animation monitor did not settle; callers must reread
// target facts and decide from that fresh capture.
+ (nullable NSNumber *)waitForQuiescenceForApplication:(XCUIApplication *)app timeout:(NSTimeInterval)timeout error:(NSError **)error;
// Resolve only the retained AX target for input preflight; never recapture the full screen.
+ (nullable NSDictionary *)targetStateForElement:(XCUIElement *)element application:(XCUIApplication *)app fields:(NSSet<NSString *> *)fields error:(NSError **)error;
// Independent daemon routing at the SDK activation point. YES proves target
// ownership; NO proves another target; nil is unknown, not an obstruction.
// A proven target/context change uses ViloxNativeErrorCodeCaptureChanged.
+ (nullable NSNumber *)targetHitTestForElement:(XCUIElement *)element application:(XCUIApplication *)app point:(CGPoint)point expectedIdentity:(NSString *)expectedIdentity error:(NSError **)error;
// A scroll container need not itself be an AX activation target. The actual
// gesture start must hit this same native region or one unique real descendant.
// validateState synchronously compares this admission's fresh before snapshot
// to the captured source; it must not fetch/retain a snapshot or dispatch input.
+ (nullable NSNumber *)scrollHitTestForElement:(XCUIElement *)element application:(XCUIApplication *)app point:(CGPoint)point
                            expectedIdentity:(NSString *)expectedIdentity fields:(NSSet<NSString *> *)fields
                               validateState:(BOOL (NS_NOESCAPE ^)(NSDictionary *, NSError **))validateState error:(NSError **)error;
+ (nullable NSNumber *)keyboardFocusForElement:(XCUIElement *)element application:(XCUIApplication *)app expectedIdentity:(NSString *)expectedIdentity error:(NSError **)error;
+ (nullable NSDictionary *)textStateForElement:(XCUIElement *)element application:(XCUIApplication *)app expectedValue:(nullable NSString *)expectedValue latestValue:(BOOL)latestValue error:(NSError **)error;
// Converts user-oriented capture points to the same snapshot display's native
// event-synthesis space; it never changes input identity or dispatches a record.
+ (nullable NSArray<NSValue *> *)eventSynthesisPointsForApplication:(XCUIApplication *)app
                                                          points:(NSArray<NSValue *> *)points
                                                     orientation:(NSInteger)orientation error:(NSError **)error;
+ (nullable id)recordForOperation:(NSString *)operation
                           point:(CGPoint)point
                             end:(CGPoint)end
                        duration:(double)duration
                            text:(NSString *)text
                     orientation:(NSInteger)orientation
                           error:(NSError **)error;
+ (nullable id)pinchRecordWithStartPoints:(NSArray<NSValue *> *)startPoints endPoints:(NSArray<NSValue *> *)endPoints
                         duration:(double)duration orientation:(NSInteger)orientation error:(NSError **)error;
+ (BOOL)submitRecord:(id)record
          completion:(void (^)(BOOL success, NSString *basis))completion
               error:(NSError **)error;
+ (nullable NSDictionary *)lifecycle:(NSString *)operation application:(XCUIApplication *)app
                            timeout:(NSTimeInterval)timeout error:(NSError **)error;
// Read-only transition confirmation; call after the synchronous desktop activation returns.
+ (BOOL)confirmBackgroundForApplication:(XCUIApplication *)app timeout:(NSTimeInterval)timeout;

// XCUIScreen.screenshot reports daemon failures — the documented case is a
// timed-out screenshot request — only by recording a test issue, while the
// image it returns cannot be distinguished from a live frame. This is the
// sole acquisition point: it resets the calling thread's intercepted-issue
// mailbox before the request and converts an intercepted issue, an unusable
// image or an Objective-C exception into an NSError the operation maps onto
// its own failure result. The runner never lets the recording reach XCTest,
// so one slow daemon never costs the whole session.
+ (nullable XCUIScreenshot *)mainScreenScreenshotWithError:(NSError **)error;

// System-owned alerts are hosted by SpringBoard even when the tested App
// remains foreground. This is a read fact used to select the observation
// source, not an input authority.
+ (UIImage *)displayImage:(UIImage *)image orientation:(NSInteger)orientation
    NS_SWIFT_NAME(displayImage(_:orientation:));
+ (BOOL)springboardAlertPresent;
@end

NS_ASSUME_NONNULL_END
