package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Optional integration test against an isolated local Chromium profile.
func TestChromiumPageBeforeNavigation(t *testing.T) {
	binary := os.Getenv("CAGE_TEST_CHROMIUM")
	if binary == "" {
		t.Skip("set CAGE_TEST_CHROMIUM to a Chromium binary")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, binary, "--headless=new", "--disable-background-networking", "--disable-extensions", "--no-first-run", "--no-default-browser-check", "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1", "--remote-debugging-port=0", "--user-data-dir="+dir, initialPage)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var port string
	for port == "" {
		data, _ := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
		port, _, _ = strings.Cut(string(data), "\n")
		if port == "" {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(30 * time.Millisecond):
			}
		}
	}
	endpoint := chromiumEndpoint("127.0.0.1:" + port)
	zone := "UTC"
	real, err := endpoint.auditRunningBrowser(ctx, zone)
	if err != nil {
		t.Fatal(err)
	}
	if real.TimeZone == "" || real.Language == "" {
		t.Fatalf("unexpected browser settings: %+v", real)
	}
	var hits atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(200) }))
	defer site.Close()
	wrongZone := "Pacific/Chatham"
	if real.TimeZone == wrongZone {
		wrongZone = "Europe/Paris"
	}
	for _, setting := range []struct{ zone, language string }{{wrongZone, real.Language}, {real.TimeZone, "zz-ZZ"}} {
		if err := endpoint.verifyBrowserStart(ctx, setting.zone, setting.language, site.URL); err == nil || hits.Load() != 0 {
			t.Fatalf("mismatch allowed navigation: %v", err)
		}
	}
	if err := endpoint.verifyBrowserStart(ctx, real.TimeZone, real.Language, site.URL); err != nil {
		t.Fatal(err)
	}
	if hits.Load() == 0 {
		t.Fatal("verified page never navigated")
	}
}
