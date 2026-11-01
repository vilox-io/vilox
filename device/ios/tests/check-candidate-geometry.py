#!/usr/bin/env python3
"""Compile production candidate projection against a different Runner window."""
import argparse
from pathlib import Path
import subprocess
import tempfile

here = Path(__file__).resolve().parent
parser = argparse.ArgumentParser()
parser.add_argument('--source', type=Path, default=here.parent / 'Runner/NativeEvents.m')
args = parser.parse_args()
source = args.source.read_text()
start = '// Screenshot coordinates use the rendered surface'
assert source.count(start) == 1
body = start + source.split(start, 1)[1].split('} @catch', 1)[0]
fixture = r'''
#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
@interface UIScreen : NSObject
@property(class,readonly) UIScreen *mainScreen;
@property(readonly) CGRect bounds;
@property(readonly) CGFloat scale;
@end
@implementation UIScreen
+ (UIScreen *)mainScreen { return [self new]; }
- (CGRect)bounds { return CGRectMake(0,0,320,568); }
- (CGFloat)scale { return 3; }
@end
typedef int ViloxCaptureTiming;
static void ViloxCaptureComplete(ViloxCaptureTiming *timing) { (void)timing; }
static NSDictionary *candidate(NSDictionary *geometry) {
 NSArray *nodes=@[], *identities=@[]; NSDictionary *bindings=@{};
 BOOL bindTargets=NO; BOOL keyboardVisible=NO; BOOL includeVisibility=YES; ViloxCaptureTiming timing=0;
 PRODUCTION_BODY
}
int main(void) { @autoreleasepool {
 for (NSArray *dimensions in @[@[@390,@844,@1170,@2532],@[@844,@390,@2532,@1170]]) {
  NSDictionary *actual=candidate(@{@"width":dimensions[0],@"height":dimensions[1]});
  if (![actual[@"width"] isEqual:dimensions[2]] || ![actual[@"height"] isEqual:dimensions[3]]) {
   fprintf(stderr,"candidate followed Runner window instead of controlled App: %s\n",actual.description.UTF8String); return 1;
  }
 }
 puts("candidate viewport follows controlled App in both orientations");
} return 0; }
'''.replace('PRODUCTION_BODY', body)
with tempfile.TemporaryDirectory(prefix='vilox-candidate-geometry-') as directory:
    root = Path(directory)
    (root / 'check.m').write_text(fixture)
    binary = root / 'check'
    subprocess.run(['xcrun','clang','-fobjc-arc','-Wall','-Wextra','-Werror',
                    '-framework','Foundation','-framework','CoreGraphics',str(root/'check.m'),'-o',str(binary)],check=True)
    subprocess.run([str(binary)],check=True)
