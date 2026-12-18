//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c
// UniformTypeIdentifiers: Xcode 27 no longer links it transitively, and the
// wails darwin frontend (WailsContext.m) compiled into this binary under the
// production tag references UTType, so a plain `go build -tags production`
// fails with "Undefined symbols: _OBJC_CLASS_$_UTType" without the explicit
// framework. `wails build` only avoids this by injecting the same flag
// through CGO_LDFLAGS.
#cgo LDFLAGS: -framework Foundation -framework UniformTypeIdentifiers

#import <Foundation/Foundation.h>

// Returns 1 if macOS Dark Mode is enabled, 0 otherwise.
// Falls back to 0 (light) if the key is not set (older macOS versions).
static int macDarkMode() {
    @autoreleasepool {
        NSString *style = [[NSUserDefaults standardUserDefaults] stringForKey:@"AppleInterfaceStyle"];
        if (style != nil && [style.lowercaseString containsString:@"dark"]) {
            return 1;
        }
        return 0;
    }
}
*/
import "C"

func detectMacDarkMode() bool {
	return C.macDarkMode() == 1
}
