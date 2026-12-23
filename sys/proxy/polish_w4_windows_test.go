//go:build windows

package proxy

import (
	"context"
	"errors"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// TestSYS16WinHTTPAutoProxyHonorsContextCancelAndCaches verifies SYS-16:
// resolveWinHTTPAutoProxy unblocks promptly on ctx cancellation without waiting
// for a stalled WinHTTP WPAD lookup, and caches successful lookups per host.
func TestSYS16WinHTTPAutoProxyHonorsContextCancelAndCaches(t *testing.T) {
	orig := winHTTPQueryFn
	defer func() {
		winHTTPQueryFn = orig
		winHTTPCacheMu.Lock()
		clear(winHTTPCache)
		winHTTPCacheMu.Unlock()
	}()

	winHTTPCacheMu.Lock()
	clear(winHTTPCache)
	winHTTPCacheMu.Unlock()

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})

	winHTTPQueryFn = func(targetStr string, autoDetect bool, autoConfigURL string) winHTTPAutoProxyResult {
		close(started)
		<-release
		close(done)
		return winHTTPAutoProxyResult{ok: true, accessType: winHTTPAccessTypeNoProxy}
	}

	target, _ := url.Parse("https://stalled.example.test/path")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, ok, err := resolveWinHTTPAutoProxy(ctx, target, true, "")
	if !ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("resolveWinHTTPAutoProxy = (ok=%v, err=%v), want (true, DeadlineExceeded)", ok, err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("resolveWinHTTPAutoProxy ignored ctx timeout (took %v)", time.Since(start))
	}
	// Ensure the stalled worker goroutine has exited before mutating
	// winHTTPQueryFn or clearing winHTTPCache.
	<-started
	close(release)
	<-done
	// Wait for the worker's post-query cache write + semaphore release to settle
	// by acquiring and releasing all semaphore slots.
	for range winHTTPMaxWorkers {
		winHTTPWorkerSem <- struct{}{}
	}
	for range winHTTPMaxWorkers {
		<-winHTTPWorkerSem
	}

	// Verify caching for repeated lookups on the same (autoDetect, url, scheme, host).
	var calls atomic.Int32
	winHTTPQueryFn = func(targetStr string, autoDetect bool, autoConfigURL string) winHTTPAutoProxyResult {
		calls.Add(1)
		return winHTTPAutoProxyResult{
			ok:         true,
			accessType: winHTTPAccessTypeNamedProxy,
			proxy:      "http=127.0.0.1:8080;https=127.0.0.1:8443",
		}
	}

	target2, _ := url.Parse("https://cached.example.test/a")
	u1, ok1, err1 := resolveWinHTTPAutoProxy(context.Background(), target2, true, "http://pac.local/proxy.pac")
	if !ok1 || err1 != nil || u1 == nil || u1.Host != "127.0.0.1:8443" {
		t.Fatalf("first cached lookup = (%v, %v, %v)", u1, ok1, err1)
	}
	target2b, _ := url.Parse("https://cached.example.test/b")
	u2, ok2, err2 := resolveWinHTTPAutoProxy(context.Background(), target2b, true, "http://pac.local/proxy.pac")
	if !ok2 || err2 != nil || u2 == nil || u2.Host != "127.0.0.1:8443" {
		t.Fatalf("second cached lookup = (%v, %v, %v)", u2, ok2, err2)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("WinHTTP query calls = %d, want 1 (cached)", got)
	}
}
