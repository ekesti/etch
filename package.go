package etch

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// Build metadata injected via -ldflags -X for packaged executables (Linux) and
// declared URL schemes / file associations.
var (
	packageName           string
	packageVersion        string
	packageIdentifier     string
	packageURLSchemes     string
	packageFileExtensions string
)

var (
	startDir, _ = os.Getwd()
	startExe, _ = os.Executable()
	startName   = func() string {
		if startExe == "" {
			return "Etch"
		}
		return strings.TrimSuffix(filepath.Base(startExe), ".exe")
	}()
)

var bundleInfo = sync.OnceValues(func() (driver.PackageInfo, bool) { return backend().App().Package() })

type packageMeta struct {
	name, version, identifier  string
	urlSchemes, fileExtensions string
}

var pkgMetaOverride atomic.Pointer[packageMeta]

func init() {
	host.AppVersion = App.Version
	host.AppIdentifier = App.Identifier
	host.IsDev = App.IsDev
}

func currentPackageMeta() packageMeta {
	if p := pkgMetaOverride.Load(); p != nil {
		return *p
	}
	return packageMeta{
		name:           packageName,
		version:        packageVersion,
		identifier:     packageIdentifier,
		urlSchemes:     packageURLSchemes,
		fileExtensions: packageFileExtensions,
	}
}

func packageInfo() (driver.PackageInfo, bool) {
	if info, ok := bundleInfo(); ok {
		return info, true
	}
	meta := currentPackageMeta()
	if meta.identifier != "" {
		return driver.PackageInfo{Name: meta.name, Version: meta.version, Identifier: meta.identifier}, true
	}
	return driver.PackageInfo{}, false
}

func handlesScheme(scheme string) bool {
	scheme = strings.ToLower(scheme)
	for s := range strings.SplitSeq(currentPackageMeta().urlSchemes, ",") {
		if s != "" && strings.EqualFold(s, scheme) {
			return true
		}
	}
	return host.HandlesScheme != nil && host.HandlesScheme(scheme)
}

func urlArgs(args []string) []string {
	var urls []string
	for _, a := range args {
		if scheme, _, ok := strings.Cut(a, ":"); ok && len(scheme) > 1 && host.IsURLScheme(scheme) && handlesScheme(scheme) {
			urls = append(urls, a)
		}
	}
	return urls
}

func fileArgs(args []string, wd string) []string {
	rawExts := currentPackageMeta().fileExtensions
	if rawExts == "" {
		return nil
	}
	var exts []string
	for raw := range strings.SplitSeq(rawExts, ",") {
		ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "."))
		if ext != "" {
			exts = append(exts, ext)
		}
	}
	if len(exts) == 0 {
		return nil
	}
	var files []string
	for _, a := range args {
		p := a
		if u, err := url.Parse(a); err == nil && strings.EqualFold(u.Scheme, "file") {
			if (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || strings.ContainsRune(u.Path, 0) {
				continue
			}
			p = filepath.FromSlash(u.Path)
			if runtime.GOOS == "windows" {
				p = strings.TrimPrefix(p, `\`)
			}
		}
		if !slices.Contains(exts, strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")) {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(wd, p)
		}
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			files = append(files, p)
		}
	}
	return files
}

func deliverArgs(args []string, wd string) {
	for _, u := range urlArgs(args) {
		fire1(&App.onOpenURL, u)
	}
	for _, f := range fileArgs(args, wd) {
		fire1(&App.onOpenFile, f)
	}
}

var launch struct {
	sync.Mutex
	done bool
	fns  []func()
}

func launchArgs() {
	deliverArgs(os.Args[1:], startDir)
	launch.Lock()
	launch.done = true
	fns := launch.fns
	launch.fns = nil
	launch.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func relaunchArguments() []string {
	if App.relaunchArgs != nil {
		return App.relaunchArgs
	}
	return os.Args[1:]
}

func relaunchNow() {
	args := relaunchArguments()
	if host.UpdaterRelaunch != nil && host.UpdaterRelaunch(args) {
		return
	}
	if runtime.GOOS == "darwin" {
		if openBundle(args) {
			return
		}
	}
	cmd := exec.Command(startExe, args...)
	cmd.Dir = startDir
	if runtime.GOOS != "windows" {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

func openBundle(args []string) bool {
	exe := startExe
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if !strings.HasSuffix(bundle, ".app") {
		return false
	}
	cmdArgs := []string{"-n", bundle}
	if len(args) > 0 {
		cmdArgs = append(cmdArgs, "--args")
		cmdArgs = append(cmdArgs, args...)
	}
	return exec.Command("/usr/bin/open", cmdArgs...).Run() == nil
}
