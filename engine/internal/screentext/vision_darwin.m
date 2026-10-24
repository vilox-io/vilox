//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <Vision/Vision.h>
#import <ImageIO/ImageIO.h>
#include <stdatomic.h>
#include <stdbool.h>
#include <string.h>
#include "vision.h"

struct vilox_text_request {
    VNRecognizeTextRequest *native;
    _Atomic(bool) cancelled;
    const char *error;
};

static char *failure(const char *code) {
    NSString *json = [NSString stringWithFormat:@"{\"error\":\"%s\"}", code];
    return strdup([json UTF8String]);
}

static char *recognitionFailure(const char *code, NSError *error) {
    if (!error || error.domain.length == 0 || [error.domain lengthOfBytesUsingEncoding:NSUTF8StringEncoding] > 256) return failure(code);
    NSDictionary *value = @{@"error":[NSString stringWithUTF8String:code], @"nativeDomain":error.domain, @"nativeCode":[NSString stringWithFormat:@"%ld", (long)error.code]};
    NSData *json = [NSJSONSerialization dataWithJSONObject:value options:0 error:NULL];
    if (!json || json.length > 4096) return failure(code);
    char *output = malloc(json.length + 1);
    if (!output) return NULL;
    memcpy(output, json.bytes, json.length);
    output[json.length] = 0;
    return output;
}

vilox_text_request *vilox_text_create(const char *config) {
    @autoreleasepool {
        vilox_text_request *owner = calloc(1, sizeof(*owner));
        if (!owner) return NULL;
        atomic_init(&owner->cancelled, false);
        NSData *data = [[NSString stringWithUTF8String:config] dataUsingEncoding:NSUTF8StringEncoding];
        NSDictionary *value = [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL];
        if (![value isKindOfClass:[NSDictionary class]]) { owner->error = "SCREEN_TEXT_CONFIG_INVALID"; return owner; }
        owner->native = [[VNRecognizeTextRequest alloc] init];
        NSUInteger revision = [value[@"revision"] unsignedIntegerValue];
        if (![[VNRecognizeTextRequest supportedRevisions] containsIndex:revision]) {
            owner->error = "SCREEN_TEXT_REVISION_UNSUPPORTED"; return owner;
        }
        owner->native.revision = revision;
        owner->native.recognitionLevel = [value[@"recognitionLevel"] isEqualToString:@"fast"] ? VNRequestTextRecognitionLevelFast : VNRequestTextRecognitionLevelAccurate;
        owner->native.usesLanguageCorrection = [value[@"languageCorrection"] boolValue];
        owner->native.minimumTextHeight = [value[@"minimumTextHeight"] floatValue];
        NSError *error = nil;
        NSArray *supported = [owner->native supportedRecognitionLanguagesAndReturnError:&error];
        if (error || !supported) { owner->error = "SCREEN_TEXT_LANGUAGES_UNAVAILABLE"; return owner; }
        for (NSString *language in value[@"languages"]) {
            if (![supported containsObject:language]) { owner->error = "SCREEN_TEXT_LANGUAGE_UNSUPPORTED"; return owner; }
        }
        owner->native.recognitionLanguages = value[@"languages"];
        return owner;
    }
}

void vilox_text_cancel(vilox_text_request *owner) {
    @autoreleasepool {
        atomic_store(&owner->cancelled, true);
        [owner->native cancel];
    }
}

char *vilox_text_recognize(vilox_text_request *owner, const void *png, size_t length) {
    @autoreleasepool {
        if (owner->error) return failure(owner->error);
        if (atomic_load(&owner->cancelled)) return failure("SCREEN_TEXT_CANCELLED");
        NSData *data = [NSData dataWithBytesNoCopy:(void *)png length:length freeWhenDone:NO];
        CGImageSourceRef source = CGImageSourceCreateWithData((CFDataRef)data, NULL);
        CGImageRef image = source ? CGImageSourceCreateImageAtIndex(source, 0, NULL) : NULL;
        if (source) CFRelease(source);
        if (!image) return failure("SCREEN_TEXT_IMAGE_INVALID");
        size_t width = CGImageGetWidth(image), height = CGImageGetHeight(image);
        VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCGImage:image orientation:kCGImagePropertyOrientationUp options:@{}];
        NSError *error = nil;
        BOOL completed = [handler performRequests:@[owner->native] error:&error];
        [handler release];
        CGImageRelease(image);
        if (atomic_load(&owner->cancelled)) return recognitionFailure("SCREEN_TEXT_CANCELLED", error);
        if (!completed || error || owner->native.results == nil) return recognitionFailure("SCREEN_TEXT_RECOGNITION_FAILED", error);
        if (owner->native.results.count > 2000) return failure("SCREEN_TEXT_OUTPUT_BUDGET_EXCEEDED");
        NSMutableArray *lines = [NSMutableArray array];
        NSUInteger bytes = 0;
        for (VNRecognizedTextObservation *observation in owner->native.results) {
            VNRecognizedText *candidate = [[observation topCandidates:1] firstObject];
            if (!candidate || candidate.string.length == 0) continue;
            NSUInteger count = [candidate.string lengthOfBytesUsingEncoding:NSUTF8StringEncoding];
            bytes += count;
            if (count > 8192 || bytes > 4 * 1024 * 1024) return failure("SCREEN_TEXT_OUTPUT_BUDGET_EXCEEDED");
            CGRect box = observation.boundingBox;
            // Vision uses a bottom-left normalized image origin; author and
            // native capture coordinates use top-left physical pixels.
            NSArray *bounds = @[@(box.origin.x * width), @((1 - CGRectGetMaxY(box)) * height), @(CGRectGetMaxX(box) * width), @((1 - box.origin.y) * height)];
            [lines addObject:@{@"text":candidate.string, @"confidence":@(candidate.confidence), @"bounds":bounds}];
        }
        NSData *result = [NSJSONSerialization dataWithJSONObject:@{@"lines":lines} options:0 error:&error];
        if (!result || error || result.length > 8 * 1024 * 1024) return failure("SCREEN_TEXT_RESULT_INVALID");
        char *output = malloc(result.length + 1);
        if (!output) return NULL;
        memcpy(output, result.bytes, result.length);
        output[result.length] = 0;
        return output;
    }
}

void vilox_text_destroy(vilox_text_request *owner) {
    @autoreleasepool {
        [owner->native release];
        free(owner);
    }
}
