// SPDX-License-Identifier: MPL-2.0

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#include <errno.h>
#include <signal.h>
#include <stdbool.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#import <Cocoa/Cocoa.h>

// otherRunning returns the process of another program with this bundle ID, or 0. The caller
// frees version and path, which can be NULL.
static pid_t otherRunning(const char *bundleID, char **version, char **path) {
	@autoreleasepool {
		for (NSRunningApplication *app in [NSRunningApplication runningApplicationsWithBundleIdentifier:@(bundleID)]) {
			if (app.processIdentifier <= 0 || app.processIdentifier == getpid()) continue;
			// macOS can still name one that has just ended.
			if (kill(app.processIdentifier, 0) != 0 && errno == ESRCH) continue;
			NSURL *url = app.bundleURL;
			if (url != nil) {
				*path = strdup(url.path.fileSystemRepresentation);
				NSDictionary *info = [NSDictionary dictionaryWithContentsOfURL:[url URLByAppendingPathComponent:@"Contents/Info.plist"]];
				id number = info[@"CFBundleShortVersionString"];
				if ([number isKindOfClass:[NSString class]]) *version = strdup([number UTF8String]);
			}
			return app.processIdentifier;
		}
		return 0;
	}
}

static bool askToQuit(pid_t pid) {
	@autoreleasepool {
		return [[NSRunningApplication runningApplicationWithProcessIdentifier:pid] terminate];
	}
}

// askFirst shows a question while this program has no window yet. It is not an NSAlert, as that
// would start the app before Wails does.
static bool askFirst(const char *title, const char *text, const char *yes, const char *no) {
	@autoreleasepool {
		NSMutableDictionary *parts = [@{
			(__bridge NSString *)kCFUserNotificationAlertHeaderKey: @(title),
			(__bridge NSString *)kCFUserNotificationAlertMessageKey: @(text),
			(__bridge NSString *)kCFUserNotificationDefaultButtonTitleKey: @(yes),
			(__bridge NSString *)kCFUserNotificationAlternateButtonTitleKey: @(no),
		} mutableCopy];
		NSURL *icon = [[NSBundle mainBundle] URLForResource:@"rootcellar" withExtension:@"icns"];
		if (icon != nil) parts[(__bridge NSString *)kCFUserNotificationIconURLKey] = icon;
		SInt32 problem = 0;
		CFUserNotificationRef alert = CFUserNotificationCreate(NULL, 0, kCFUserNotificationNoteAlertLevel, &problem, (__bridge CFDictionaryRef)parts);
		if (alert == NULL) return false;
		CFOptionFlags answer = kCFUserNotificationCancelResponse;
		SInt32 failed = CFUserNotificationReceiveResponse(alert, 0, &answer);
		CFRelease(alert);
		return problem == 0 && failed == 0 && (answer & 0x3) == kCFUserNotificationDefaultResponse;
	}
}
*/
import "C"

import (
	"syscall"
	"time"
	"unsafe"
)

const bundleID = "dk.rootcellar.app"

func findOtherApp() *otherApp {
	_, _, other := runningApp(bundleID)
	return other
}

// runningApp also returns the process and where its app is.
func runningApp(id string) (pid int, path string, other *otherApp) {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))
	var version, place *C.char
	found := C.otherRunning(cID, &version, &place)
	defer C.free(unsafe.Pointer(version))
	defer C.free(unsafe.Pointer(place))
	if found == 0 {
		return 0, "", nil
	}
	other = &otherApp{quit: func(limit time.Duration) bool {
		if !bool(C.askToQuit(found)) {
			return gone(int(found))
		}
		for begin := time.Now(); time.Since(begin) < limit; time.Sleep(100 * time.Millisecond) {
			if gone(int(found)) {
				return true
			}
		}
		return false
	}}
	if version != nil {
		other.version = C.GoString(version)
	}
	if place != nil {
		path = C.GoString(place)
	}
	return int(found), path, other
}

func gone(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }

func askBeforeStart(question, yes, no string) bool {
	texts := [4]*C.char{C.CString("Rootcellar"), C.CString(question), C.CString(yes), C.CString(no)}
	for _, text := range texts {
		defer C.free(unsafe.Pointer(text))
	}
	return bool(C.askFirst(texts[0], texts[1], texts[2], texts[3]))
}
