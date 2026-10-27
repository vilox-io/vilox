#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>

typedef NS_ENUM(NSUInteger, XCUIElementType) {
    XCUIElementTypeAny, XCUIElementTypeOther, XCUIElementTypeTextField, XCUIElementTypeTextView,
    XCUIElementTypeSearchField, XCUIElementTypeSecureTextField, XCUIElementTypeButton,
    XCUIElementTypeCheckBox, XCUIElementTypeRadioButton, XCUIElementTypeSwitch,
    XCUIElementTypeSlider, XCUIElementTypeProgressIndicator, XCUIElementTypeImage,
    XCUIElementTypeLink, XCUIElementTypeTable, XCUIElementTypeCell,
    XCUIElementTypeScrollView, XCUIElementTypeCollectionView
};

#include "NativeCaptureNode.inc"

static NSUInteger checks;
static void require(BOOL condition, NSString *message) {
    checks++;
    if (!condition) { fprintf(stderr, "Capture bookend check failed: %s\n", message.UTF8String); exit(1); }
}
static NSMutableDictionary *facts(XCUIElementType type, NSString *label) {
    return [@{@"type": @(type), @"id": @"fixture-id", @"label": label, @"placeholder": @"",
              @"frame": @[@1, @2, @30, @12], @"value": NSNull.null,
              @"enabled": @NO, @"selected": @NO, @"focused": @NO,
              @"hittable": @NO, @"visible": @NO} mutableCopy];
}
static void requireBoolean(NSDictionary *node, NSString *key, BOOL value) {
    NSNumber *fact = node[key];
    require(fact && CFGetTypeID((__bridge CFTypeRef)fact) == CFBooleanGetTypeID(), @"known false remains JSON boolean");
    require(fact.boolValue == value, @"captured boolean value is preserved");
}
int main(int argc, const char *argv[]) {
    @autoreleasepool {
        // These two materialized samples intentionally differ. The producer's
        // native equality guard would reject them as a capture; here they prove
        // the actual serializer cannot silently replace the peer with the main.
        NSMutableDictionary *before = facts(XCUIElementTypeButton, @"before label");
        NSMutableDictionary *after = facts(XCUIElementTypeButton, @"after label");
        after[@"id"] = @"after-id"; after[@"placeholder"] = @"after placeholder";
        after[@"frame"] = @[@5, @6, @40, @20]; after[@"focused"] = @YES;
        NSDictionary *main = ViloxSerializeCaptureNode(before, @[@1], nil);
        NSDictionary *peer = ViloxSerializeCaptureNode(after, @[@2], nil);
        require([main[@"text"] isEqualToString:@"before label"] && [peer[@"text"] isEqualToString:@"after label"], @"each sample supplies its own text");
        require([peer[@"id"] isEqualToString:@"after-id"] && [peer[@"placeholder"] isEqualToString:@"after placeholder"], @"peer serializes its own identity and placeholder facts");
        require([main[@"bounds"] isEqual:@[@1, @2, @31, @14]] && [peer[@"bounds"] isEqual:@[@5, @6, @45, @26]], @"each sample supplies its own geometry");
        require([main[@"childIndices"] isEqual:@[@1]] && [peer[@"childIndices"] isEqual:@[@2]], @"each sample supplies its own captured child edges");
        requireBoolean(main, @"focused", NO); requireBoolean(peer, @"focused", YES);
        for (NSString *key in @[@"enabled", @"selected", @"clickable", @"visible", @"editable"]) requireBoolean(main, key, NO);
        require(main[@"checked"] == nil && main[@"hint"] == nil && main[@"inputProtection"] == nil, @"serializer does not invent optional facts");
        require([main[@"role"] isEqualToString:@"button"], @"existing role mapping remains present");
        require([before[@"label"] isEqualToString:@"before label"] && before[@"children"] == nil, @"serialization does not mutate frozen source facts");

        NSMutableDictionary *readiness = facts(XCUIElementTypeButton, @"readiness");
        [readiness removeObjectForKey:@"hittable"]; [readiness removeObjectForKey:@"hitPoint"];
        NSDictionary *readyNode = ViloxSerializeCaptureNode(readiness, @[], nil);
        require(readyNode[@"clickable"] == nil && [readyNode[@"unavailableFields"] isEqual:@[@"clickable"]],
                @"readiness wire omits clickability and explicitly marks its unknown state");
        requireBoolean(readyNode, @"visible", NO);
        [readiness removeObjectForKey:@"visible"];
        NSDictionary *valueNode = ViloxSerializeCaptureNode(readiness, @[], nil);
        require(valueNode[@"visible"] == nil && valueNode[@"clickable"] == nil &&
            [valueNode[@"unavailableFields"] isEqual:@[@"visible", @"clickable"]],
            @"value-only facts preserve unrequested visibility as unknown, never false");
        require([valueNode[@"text"] isEqualToString:@"readiness"] && [valueNode[@"bounds"] isEqual:readyNode[@"bounds"]],
            @"omitting visibility leaves the actual value and geometry intact");

        NSMutableDictionary *sparse = facts(XCUIElementTypeButton, @"unused");
        for (NSString *field in @[@"label", @"placeholder", @"selected", @"focused", @"hittable", @"visible"]) [sparse removeObjectForKey:field];
        NSDictionary *sparseNode = ViloxSerializeCaptureNode(sparse, @[], nil);
        require([sparseNode[@"text"] isEqualToString:@""] && [sparseNode[@"unavailableFields"] containsObject:@"text"],
                @"unrequested noneditable text is unknown rather than known empty");
        requireBoolean(sparseNode, @"enabled", NO);
        require(sparseNode[@"focused"] == nil && [sparseNode[@"unavailableFields"] containsObject:@"focused"],
                @"optional unrequested focus stays unknown while required enabled preserves its actual value");
        if (argc == 2) {
            NSError *wireError = nil;
            NSData *sample = [NSJSONSerialization dataWithJSONObject:sparseNode options:0 error:&wireError];
            require(sample != nil && wireError == nil && [sample writeToFile:[NSString stringWithUTF8String:argv[1]] atomically:YES],
                    @"actual scalar serializer output is available to the projection/schema test");
        }
        NSDictionary *empty = ViloxSerializeCaptureNode(facts(XCUIElementTypeTextField, @"field name"), @[], @"");
        require([empty[@"text"] isEqualToString:@""] && [empty[@"label"] isEqualToString:@"field name"], @"known empty content remains distinct from its label");
        requireBoolean(empty, @"editable", YES); require([empty[@"placeholder"] isEqualToString:@""], @"known empty placeholder stays present");
        NSDictionary *secure = ViloxSerializeCaptureNode(facts(XCUIElementTypeSecureTextField, @"password"), @[], @"private content");
        require([secure[@"text"] isEqualToString:@"private content"], @"complete native secure content remains unmodified");
        require([secure[@"inputProtection"] isEqualToString:@"protected"], @"native secure input limitation is explicit");
        for (NSString *state in @[@"0", @"1"]) {
            NSMutableDictionary *toggle = facts(XCUIElementTypeSwitch, @"switch name"); toggle[@"value"] = state;
            NSDictionary *node = ViloxSerializeCaptureNode(toggle, @[], nil);
            requireBoolean(node, @"checked", [state isEqualToString:@"1"]);
            require([node[@"text"] isEqualToString:@"switch name"], @"native switch state does not replace its label");
        }
        require(ViloxSerializeCaptureNode(facts(XCUIElementTypeSwitch, @"unknown switch state"), @[], nil)[@"checked"] == nil, @"unconfirmed switch state is absent, not false");
        require(ViloxSerializeCaptureNode(facts(XCUIElementTypeAny, @""), @[], nil)[@"role"] == nil, @"unsupported role remains absent");
        for (NSNumber *type in @[@(XCUIElementTypeScrollView), @(XCUIElementTypeTable), @(XCUIElementTypeCollectionView)]) {
            NSDictionary *surface = ViloxSerializeCaptureNode(facts(type.unsignedIntegerValue, @"scroll container"), @[], nil);
            requireBoolean(surface, @"scrollable", YES);
            requireBoolean(surface, @"visible", NO); // A structural wrapper need not be hittable.
        }
        require(main[@"scrollable"] == nil && empty[@"scrollable"] == nil &&
            ViloxSerializeCaptureNode(facts(XCUIElementTypeOther, @"custom"), @[], nil)[@"scrollable"] == nil,
            @"unsupported native types cannot invent scrollability or lack of scrolling");
        NSError *error = nil;
        NSData *wire = [NSJSONSerialization dataWithJSONObject:@{@"tree": @[main], @"peerTree": @[peer]} options:0 error:&error];
        NSDictionary *decoded = wire ? [NSJSONSerialization JSONObjectWithData:wire options:0 error:&error] : nil;
        require(error == nil && [decoded[@"peerTree"][0][@"text"] isEqualToString:@"after label"], @"Foundation wire preserves the independent peer");
        printf("Native capture bookends: %lu production-serializer checks passed; no XCTest/device execution\n", (unsigned long)checks);
    }
    return 0;
}
