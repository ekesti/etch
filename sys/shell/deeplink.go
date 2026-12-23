package shell

import (
	"fmt"
	"strings"
	"sync"

	"ekesti.dev/etch/internal/os/host"
)

var registeredSchemes struct {
	sync.Mutex
	set map[string]bool
}

func handlesRegisteredScheme(scheme string) bool {
	registeredSchemes.Lock()
	defer registeredSchemes.Unlock()
	return registeredSchemes.set[strings.ToLower(scheme)]
}

// RegisterURLScheme registers the app as the handler of URLs with scheme.
func RegisterURLScheme(scheme string) error {
	if !host.IsURLScheme(scheme) {
		return fmt.Errorf("etch: invalid URL scheme %q", scheme)
	}
	scheme = strings.ToLower(scheme)
	id, name := appID(), host.AppName()
	if err := runAppCall(func() error { return host.Backend().App().RegisterURLScheme(scheme, id, name) }); err != nil {
		return err
	}
	registeredSchemes.Lock()
	if registeredSchemes.set == nil {
		registeredSchemes.set = map[string]bool{}
	}
	registeredSchemes.set[scheme] = true
	registeredSchemes.Unlock()
	return nil
}

// UnregisterURLScheme unregisters scheme for this app (Linux, Windows).
func UnregisterURLScheme(scheme string) error {
	if !host.IsURLScheme(scheme) {
		return fmt.Errorf("etch: invalid URL scheme %q", scheme)
	}
	scheme = strings.ToLower(scheme)
	id, name := appID(), host.AppName()
	if err := runAppCall(func() error { return host.Backend().App().UnregisterURLScheme(scheme, id, name) }); err != nil {
		return err
	}
	registeredSchemes.Lock()
	delete(registeredSchemes.set, scheme)
	registeredSchemes.Unlock()
	return nil
}

// IsURLSchemeRegistered reports whether the system opens scheme URLs with this app.
func IsURLSchemeRegistered(scheme string) bool {
	if !host.IsURLScheme(scheme) {
		return false
	}
	scheme = strings.ToLower(scheme)
	id, name := appID(), host.AppName()
	return runAppCall(func() bool { return host.Backend().App().IsURLSchemeRegistered(scheme, id, name) })
}

func runAppCall[T any](fn func() T) T {
	if host.Backend == nil || host.Backend() == nil {
		var zero T
		return zero
	}
	if host.Initialized == nil || !host.Initialized() || host.OnMain == nil || (host.IsMainThread != nil && host.IsMainThread()) {
		return fn()
	}
	return host.OnMainValue(fn)
}
