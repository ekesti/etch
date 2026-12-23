//go:build windows

package proxy

import (
	"context"
	"net/url"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winHTTPAccessTypeNoProxy    = 1
	winHTTPAccessTypeNamedProxy = 3

	winHTTPAutoProxyAutoDetect = 0x00000001
	winHTTPAutoProxyConfigURL  = 0x00000002

	winHTTPAutoDetectTypeDHCP = 0x00000001
	winHTTPAutoDetectTypeDNSA = 0x00000002

	winHTTPResolveTimeoutMs = 5000
	winHTTPConnectTimeoutMs = 5000
	winHTTPSendTimeoutMs    = 5000
	winHTTPReceiveTimeoutMs = 5000

	winHTTPCacheTTL        = 5 * time.Second
	winHTTPCacheMaxEntries = 256
	winHTTPMaxWorkers      = 8
)

var (
	modWinHTTP  = windows.NewLazySystemDLL("winhttp.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procWinHttpGetIEProxyConfigForCurrentUser = modWinHTTP.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	procWinHttpOpen                           = modWinHTTP.NewProc("WinHttpOpen")
	procWinHttpSetTimeouts                    = modWinHTTP.NewProc("WinHttpSetTimeouts")
	procWinHttpGetProxyForUrl                 = modWinHTTP.NewProc("WinHttpGetProxyForUrl")
	procWinHttpCloseHandle                    = modWinHTTP.NewProc("WinHttpCloseHandle")
	procGlobalFree                            = modKernel32.NewProc("GlobalFree")
)

type winHTTPUserIEProxyConfig struct {
	autoDetect    int32
	autoConfigURL *uint16
	proxy         *uint16
	proxyBypass   *uint16
}

type winHTTPAutoProxyOptions struct {
	flags                 uint32
	autoDetectFlags       uint32
	autoConfigURL         *uint16
	reservedPtr           uintptr
	reserved              uint32
	autoLogonIfChallenged int32
}

type winHTTPProxyInfo struct {
	accessType  uint32
	proxy       *uint16
	proxyBypass *uint16
}

type winHTTPAutoProxyKey struct {
	autoDetect    bool
	autoConfigURL string
	scheme        string
	host          string
}

type winHTTPAutoProxyResult struct {
	accessType uint32
	proxy      string
	bypass     string
	ok         bool
}

type winHTTPAutoProxyCacheEntry struct {
	res     winHTTPAutoProxyResult
	expires time.Time
}

var (
	winHTTPSessionOnce sync.Once
	winHTTPSession     uintptr

	winHTTPWorkerSem = make(chan struct{}, winHTTPMaxWorkers)

	winHTTPCacheMu sync.Mutex
	winHTTPCache   = make(map[winHTTPAutoProxyKey]winHTTPAutoProxyCacheEntry)

	// Test hook overriding the blocking WinHTTP lookup.
	winHTTPQueryFn = queryWinHTTPAutoProxy
)

func globalFree(p *uint16) {
	if p != nil {
		_, _, _ = procGlobalFree.Call(uintptr(unsafe.Pointer(p)))
	}
}

// sharedWinHTTPSession lazily opens one process-wide WinHTTP session with
// bounded timeouts so WinHTTP retains its WPAD/PAC cache across requests.
func sharedWinHTTPSession() uintptr {
	winHTTPSessionOnce.Do(func() {
		if err := procWinHttpOpen.Find(); err != nil {
			return
		}
		if err := procWinHttpGetProxyForUrl.Find(); err != nil {
			return
		}
		agent, err := windows.UTF16PtrFromString("etch-proxy")
		if err != nil {
			return
		}
		session, _, _ := procWinHttpOpen.Call(
			uintptr(unsafe.Pointer(agent)),
			winHTTPAccessTypeNoProxy,
			0,
			0,
			0,
		)
		runtime.KeepAlive(agent)
		if session == 0 {
			return
		}
		if err := procWinHttpSetTimeouts.Find(); err == nil {
			_, _, _ = procWinHttpSetTimeouts.Call(
				session,
				winHTTPResolveTimeoutMs,
				winHTTPConnectTimeoutMs,
				winHTTPSendTimeoutMs,
				winHTTPReceiveTimeoutMs,
			)
		}
		winHTTPSession = session
	})
	return winHTTPSession
}

func resolveSystem(ctx context.Context, target *url.URL) (*url.URL, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := procWinHttpGetIEProxyConfigForCurrentUser.Find(); err != nil {
		return nil, nil
	}

	var cfg winHTTPUserIEProxyConfig
	r, _, _ := procWinHttpGetIEProxyConfigForCurrentUser.Call(uintptr(unsafe.Pointer(&cfg)))
	if r == 0 {
		return nil, nil
	}
	// Copy all Win32 heap strings into Go strings before freeing cfg so no
	// background WinHTTP worker can ever read a GlobalFree'd pointer.
	autoDetect := cfg.autoDetect != 0
	autoConfigURL := windows.UTF16PtrToString(cfg.autoConfigURL)
	staticProxy := windows.UTF16PtrToString(cfg.proxy)
	staticBypass := windows.UTF16PtrToString(cfg.proxyBypass)
	globalFree(cfg.autoConfigURL)
	globalFree(cfg.proxy)
	globalFree(cfg.proxyBypass)

	// Try WPAD / PAC auto-configuration when enabled.
	if autoDetect || autoConfigURL != "" {
		if u, ok, err := resolveWinHTTPAutoProxy(ctx, target, autoDetect, autoConfigURL); ok {
			return u, err
		}
	}

	if staticProxy == "" {
		return nil, nil
	}
	return resolveWindowsProxyString(target, staticProxy, staticBypass)
}

func resolveWinHTTPAutoProxy(ctx context.Context, target *url.URL, autoDetect bool, autoConfigURL string) (*url.URL, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, true, err
	}

	key := winHTTPAutoProxyKey{
		autoDetect:    autoDetect,
		autoConfigURL: autoConfigURL,
		scheme:        target.Scheme,
		host:          target.Host,
	}
	now := time.Now()
	winHTTPCacheMu.Lock()
	if hit, ok := winHTTPCache[key]; ok && now.Before(hit.expires) {
		winHTTPCacheMu.Unlock()
		return interpretWinHTTPAutoProxy(target, hit.res)
	}
	winHTTPCacheMu.Unlock()

	select {
	case winHTTPWorkerSem <- struct{}{}:
	case <-ctx.Done():
		return nil, true, ctx.Err()
	}

	targetStr := target.String()
	queryFn := winHTTPQueryFn
	resCh := make(chan winHTTPAutoProxyResult, 1)
	go func() {
		defer func() { <-winHTTPWorkerSem }()
		res := queryFn(targetStr, autoDetect, autoConfigURL)
		winHTTPCacheMu.Lock()
		if len(winHTTPCache) >= winHTTPCacheMaxEntries {
			clear(winHTTPCache)
		}
		winHTTPCache[key] = winHTTPAutoProxyCacheEntry{
			res:     res,
			expires: time.Now().Add(winHTTPCacheTTL),
		}
		winHTTPCacheMu.Unlock()
		resCh <- res
	}()

	select {
	case res := <-resCh:
		return interpretWinHTTPAutoProxy(target, res)
	case <-ctx.Done():
		return nil, true, ctx.Err()
	}
}

func interpretWinHTTPAutoProxy(target *url.URL, res winHTTPAutoProxyResult) (*url.URL, bool, error) {
	if !res.ok {
		return nil, false, nil
	}
	switch res.accessType {
	case winHTTPAccessTypeNoProxy:
		return nil, true, nil
	case winHTTPAccessTypeNamedProxy:
		u, err := resolveWindowsProxyString(target, res.proxy, res.bypass)
		return u, true, err
	default:
		return nil, false, nil
	}
}

func queryWinHTTPAutoProxy(targetStr string, autoDetect bool, autoConfigURL string) winHTTPAutoProxyResult {
	session := sharedWinHTTPSession()
	if session == 0 {
		return winHTTPAutoProxyResult{}
	}
	targetUTF16, err := windows.UTF16PtrFromString(targetStr)
	if err != nil {
		return winHTTPAutoProxyResult{}
	}

	var opts winHTTPAutoProxyOptions
	opts.autoLogonIfChallenged = 1
	if autoDetect {
		opts.flags |= winHTTPAutoProxyAutoDetect
		opts.autoDetectFlags = winHTTPAutoDetectTypeDHCP | winHTTPAutoDetectTypeDNSA
	}
	var configURLUTF16 *uint16
	if autoConfigURL != "" {
		configURLUTF16, err = windows.UTF16PtrFromString(autoConfigURL)
		if err != nil {
			return winHTTPAutoProxyResult{}
		}
		opts.flags |= winHTTPAutoProxyConfigURL
		opts.autoConfigURL = configURLUTF16
	}

	var info winHTTPProxyInfo
	r, _, _ := procWinHttpGetProxyForUrl.Call(
		session,
		uintptr(unsafe.Pointer(targetUTF16)),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&info)),
	)
	runtime.KeepAlive(targetUTF16)
	runtime.KeepAlive(configURLUTF16)
	defer func() {
		globalFree(info.proxy)
		globalFree(info.proxyBypass)
	}()

	if r == 0 {
		return winHTTPAutoProxyResult{}
	}
	return winHTTPAutoProxyResult{
		accessType: info.accessType,
		proxy:      windows.UTF16PtrToString(info.proxy),
		bypass:     windows.UTF16PtrToString(info.proxyBypass),
		ok:         true,
	}
}
