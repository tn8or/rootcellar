// SPDX-License-Identifier: MPL-2.0

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdatomic.h>
#include <stdbool.h>
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>

static atomic_int refused;

static int refusedPages(void) { return atomic_load(&refused); }

static void decide(id self, SEL selector, WKWebView *view, WKNavigationAction *action, void (^answer)(WKNavigationActionPolicy)) {
	NSURL *url = action.request.URL;
	BOOL own = [url.scheme isEqualToString:@"wails"] && [url.host isEqualToString:@"localhost"];
	if (!own) atomic_fetch_add(&refused, 1);
	answer(own ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}

// The window of Wails does not decide where its page may go, so that all is allowed. This
// adds what WebKit asks. It must be there before the window is made, and is not added if a
// new version of Wails has its own.
static bool stayOnOwnPage(void) {
	Class delegate = NSClassFromString(@"WebviewWindowDelegate");
	SEL selector = @selector(webView:decidePolicyForNavigationAction:decisionHandler:);
	return delegate != nil && class_addMethod(delegate, selector, (IMP)decide, "v@:@@@?");
}

static bool trayShown(void) {
	Class bar = NSClassFromString(@"NSStatusBarWindow");
	for (NSWindow *window in [NSApp windows]) {
		if (bar != nil && [window isKindOfClass:bar]) return true;
	}
	return false;
}

static void comeForward(void) { [NSApp activateIgnoringOtherApps:YES]; }
*/
import "C"

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// notChosen is for an error that only Windows has. Here, the path is "".
func notChosen(error) bool { return false }

// cannotRun tells what the person must do before the app can run, or "".
func cannotRun() string { return "" }

// tellBeforeStart is for when there is no window. Every Mac that can run this has WebKit,
// so it is not for what a person can do something about.
func tellBeforeStart(text string) { fmt.Fprintln(os.Stderr, text) }

// tell shows a text, and calls then when the person has seen it.
func (s *shell) tell(title, text string, then func()) {
	application.InvokeSync(func() { C.comeForward() })
	dialog := s.app.Dialog.Info().SetTitle(title).SetMessage(text)
	dialog.AddButton("OK").SetAsDefault().OnClick(func() { go then() })
	dialog.Show()
}

// ask asks a question, and calls then with the answer.
func (s *shell) ask(title, text string, then func(yes bool)) {
	application.InvokeSync(func() { C.comeForward() })
	dialog := s.app.Dialog.Question().SetTitle(title).SetMessage(text)
	dialog.AddButton("Yes").OnClick(func() { go then(true) })
	no := dialog.AddButton("No").OnClick(func() { go then(false) })
	no.SetAsDefault().SetAsCancel()
	dialog.Show()
}

// openFolder shows a folder in the Finder. It is not what Wails has for that, which changes a
// path with a $ in it.
func openFolder(path string) error { return exec.Command("/usr/bin/open", "-a", "Finder", path).Run() }

// openPage shows a page on the web in the browser of the person.
func openPage(address string) error { return exec.Command("/usr/bin/open", address).Run() }

// letOtherInstanceComeForward has nothing to do on a Mac.
func letOtherInstanceComeForward() {}

func stayOnOwnPage() bool { return bool(C.stayOnOwnPage()) }

// refusedPages is how often the window was not allowed to leave its page.
func refusedPages() int { return int(C.refusedPages()) }

// trayShown tells if the menu bar has the icon.
func (s *shell) trayShown() bool {
	return application.InvokeSyncWithResult(func() bool { return bool(C.trayShown()) })
}
