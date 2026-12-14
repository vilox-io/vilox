#import <UIKit/UIKit.h>
#import <dlfcn.h>

static UIColor *iceBlue(CGFloat alpha) {
    return [UIColor colorWithRed:0.36 green:0.66 blue:0.98 alpha:alpha];
}

@interface ViloxBackdrop : UIView
@end

@implementation ViloxBackdrop
- (void)drawRect:(CGRect)rect {
    CGFloat width = self.bounds.size.width, height = self.bounds.size.height;
    CGContextRef context = UIGraphicsGetCurrentContext();
    NSArray *colors = @[(id)UIColor.whiteColor.CGColor, (id)iceBlue(0.17).CGColor, (id)iceBlue(0).CGColor];
    CGGradientRef frost = CGGradientCreateWithColors(NULL, (__bridge CFArrayRef)colors, NULL);
    for (NSValue *point in @[[NSValue valueWithCGPoint:CGPointMake(width, 0)],
                             [NSValue valueWithCGPoint:CGPointMake(0, height)]]) {
        CGContextDrawRadialGradient(context, frost, point.CGPointValue, 0,
                                    point.CGPointValue, width * 0.69, 0);
    }
    CGGradientRelease(frost);
    for (NSInteger i = 0; i < 3; i++) {
        CGFloat y = height * (0.75 + 0.032 * i);
        UIBezierPath *curve = [UIBezierPath bezierPath];
        [curve moveToPoint:CGPointMake(0, y)];
        [curve addCurveToPoint:CGPointMake(width, y - 32)
                 controlPoint1:CGPointMake(width * 0.38, y - 24)
                 controlPoint2:CGPointMake(width * 0.42, y + 58)];
        [iceBlue(i == 1 ? 0.4 : 0.2) setStroke];
        curve.lineWidth = i == 1 ? 1.4 : 0.75;
        [curve stroke];
    }
}
@end

// The app can be opened without Xcode's test environment. Only an Engine
// launch supplies a connection and needs the developer XCTest runtime.
@interface ViloxAgentDelegate : UIResponder <UIApplicationDelegate, UIWindowSceneDelegate>
@property(nonatomic, strong) UIWindow *window;
@end

@implementation ViloxAgentDelegate
- (void)scene:(UIScene *)scene willConnectToSession:(UISceneSession *)session
       options:(UISceneConnectionOptions *)options {
    UIView *root = self.window.rootViewController.view;
    ViloxBackdrop *backdrop = [[ViloxBackdrop alloc] initWithFrame:root.bounds];
    backdrop.backgroundColor = root.backgroundColor;
    backdrop.autoresizingMask = UIViewAutoresizingFlexibleWidth | UIViewAutoresizingFlexibleHeight;
    backdrop.contentMode = UIViewContentModeRedraw;
    [root insertSubview:backdrop atIndex:0];
    UIView *card = [[UIView alloc] init];
    card.translatesAutoresizingMaskIntoConstraints = NO;
    card.backgroundColor = [UIColor colorWithWhite:1 alpha:0.65];
    card.layer.cornerRadius = 32;
    card.layer.cornerCurve = kCACornerCurveContinuous;
    card.layer.borderColor = UIColor.whiteColor.CGColor;
    card.layer.borderWidth = 1;
    card.layer.shadowColor = iceBlue(1).CGColor;
    card.layer.shadowOpacity = 0.24;
    card.layer.shadowRadius = 22;
    card.layer.shadowOffset = CGSizeMake(0, 14);
    [root insertSubview:card aboveSubview:backdrop];
    UIView *logo = [root viewWithTag:1];
    UIView *guide = [root viewWithTag:2];
    NSLayoutConstraint *width = [card.widthAnchor constraintEqualToAnchor:root.safeAreaLayoutGuide.widthAnchor constant:-48];
    width.priority = UILayoutPriorityDefaultHigh;
    [NSLayoutConstraint activateConstraints:@[
        width, [card.widthAnchor constraintLessThanOrEqualToConstant:420],
        [card.centerXAnchor constraintEqualToAnchor:root.centerXAnchor],
        [card.topAnchor constraintEqualToAnchor:logo.topAnchor constant:-32],
        [card.bottomAnchor constraintEqualToAnchor:guide.bottomAnchor constant:32]
    ]];
}

- (BOOL)application:(UIApplication *)application didFinishLaunchingWithOptions:(NSDictionary *)options {
    if (NSProcessInfo.processInfo.environment[@"VILOX_CONNECTION_BASE64"].length) {
        // XCTest services the main queue while the suite runs. Enter it from
        // the run loop so async @MainActor tests can still drain that queue.
        CFRunLoopPerformBlock(CFRunLoopGetMain(), kCFRunLoopCommonModes, ^{
            void *framework = dlopen("@rpath/XCTest.framework/XCTest", RTLD_NOW | RTLD_GLOBAL);
            if (!framework) {
                NSLog(@"Vilox: XCTest unavailable: %s", dlerror());
                exit(EXIT_FAILURE);
            }
            // XCTest reads the test configuration supplied by xcodebuild.
            void (*runTests)(id) = dlsym(framework, "_XCTestMain");
            if (!runTests) {
                NSLog(@"Vilox: the installed XCTest runtime lacks its runner entry point");
                exit(EXIT_FAILURE);
            }
            runTests(nil);
        });
    }
    return YES;
}
@end

int main(int argc, char **argv) {
    @autoreleasepool {
        return UIApplicationMain(argc, argv, nil, NSStringFromClass(ViloxAgentDelegate.class));
    }
}
