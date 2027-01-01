// SPDX-License-Identifier: MPL-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The window does not ask a proxy either, which would look names up by itself. The
// self-test tries to open a page with the name leavingHost.
func TestWindowUsesNoProxy(t *testing.T) {
	app := program(t)
	if os.Getenv("CI") == "" {
		t.Skip("it changes the proxy of this person for a moment, so it is only for CI")
	}
	var asked atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Host, leavingHost) {
			asked.Add(1)
		}
		http.Error(w, "no", http.StatusBadGateway)
	}))
	defer proxy.Close()
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	enabled, _, enabledErr := key.GetIntegerValue("ProxyEnable")
	server, _, serverErr := key.GetStringValue("ProxyServer")
	defer func() {
		if enabledErr == nil {
			key.SetDWordValue("ProxyEnable", uint32(enabled))
		} else {
			key.DeleteValue("ProxyEnable")
		}
		if serverErr == nil {
			key.SetStringValue("ProxyServer", server)
		} else {
			key.DeleteValue("ProxyServer")
		}
	}()
	if err := key.SetStringValue("ProxyServer", strings.TrimPrefix(proxy.URL, "http://")); err != nil {
		t.Fatal(err)
	}
	if err := key.SetDWordValue("ProxyEnable", 1); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(t.TempDir(), "result.json")
	out, err := exec.Command(app, "--self-test", result).CombinedOutput()
	if err != nil {
		b, _ := os.ReadFile(result)
		t.Errorf("%v: %s\n%s", err, b, out)
	}
	if n := asked.Load(); n > 0 {
		t.Errorf("the window asked the proxy %d times", n)
	}
}
