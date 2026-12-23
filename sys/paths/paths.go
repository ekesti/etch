// Package paths resolves well-known user and application directories.
package paths

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"ekesti.dev/etch/internal/os/bootstrap"
	"ekesti.dev/etch/internal/os/host"
)

// Name identifies a well-known directory for Get and Set.
type Name string

// Well-known directories.
const (
	Home Name = "home"
	// AppData is the per-user application data directory:
	// ~/Library/Application Support, $XDG_CONFIG_HOME or %AppData%.
	AppData Name = "appData"
	// UserData is AppData joined with the application name. It is
	// created on first use.
	UserData Name = "userData"
	// Cache is the per-user cache directory of this application. It is
	// created on first use.
	Cache Name = "cache"
	// Logs is where the application should write logs. It is created on
	// first use.
	Logs Name = "logs"
	// Resources is the directory of the bundled resource files shipped
	// with the app: Contents/Resources in a macOS app bundle and the
	// executable's directory elsewhere. Under `go run` and `go test`, whose
	// executables are temporary, it is the resources directory in the
	// working directory.
	Resources Name = "resources"
	Temp      Name = "temp"
	Exe       Name = "exe"
	Desktop   Name = "desktop"
	Documents Name = "documents"
	Downloads Name = "downloads"
	Music     Name = "music"
	Pictures  Name = "pictures"
	Videos    Name = "videos"
)

var (
	mu        sync.Mutex
	overrides map[Name]string
)

func init() {
	host.AppPath = func(name string) (string, error) { return Get(Name(name)) }
}

func appName() string {
	if host.AppName != nil {
		if name := host.AppName(); name != "" {
			return name
		}
	}
	if len(os.Args) > 0 && os.Args[0] != "" {
		return filepath.Base(os.Args[0])
	}
	return "etch"
}

// Get returns a well-known directory, for example where to store user data:
//
//	dir, err := paths.Get(paths.UserData)
func Get(name Name) (string, error) {
	mu.Lock()
	override := overrides[name]
	mu.Unlock()
	if override != "" {
		return override, nil
	}
	p, create, err := defaultPath(name)
	if err != nil {
		return "", err
	}
	if create {
		if err := os.MkdirAll(p, 0o755); err != nil {
			return "", err
		}
	}
	return p, nil
}

// Set overrides a directory returned by Get. An empty path clears the override.
func Set(name Name, path string) {
	mu.Lock()
	if path == "" {
		delete(overrides, name)
	} else {
		if overrides == nil {
			overrides = map[Name]string{}
		}
		overrides[name] = path
	}
	mu.Unlock()
}

func defaultPath(name Name) (path string, create bool, err error) {
	switch name {
	case Home:
		home, err := os.UserHomeDir()
		return home, false, err
	case AppData:
		dir, err := os.UserConfigDir()
		return dir, false, err
	case UserData:
		dir, err := os.UserConfigDir()
		return filepath.Join(dir, appName()), true, err
	case Cache:
		dir, err := os.UserCacheDir()
		return filepath.Join(dir, appName()), true, err
	case Logs:
		if runtime.GOOS == "darwin" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", false, err
			}
			return filepath.Join(home, "Library", "Logs", appName()), true, nil
		}
		dir, err := os.UserConfigDir()
		return filepath.Join(dir, appName(), "logs"), true, err
	case Temp:
		return os.TempDir(), false, nil
	case Resources:
		if runtime.GOOS == "android" {
			// The APK's assets, which are no files, copied by the host.
			return os.Getenv("ETCH_RESOURCES"), false, nil
		}
		exe, err := os.Executable()
		if err != nil {
			return "", false, err
		}
		realExe := exe
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			realExe = resolved
		}
		var wd string
		if goBuildTemp(filepath.Dir(realExe)) {
			wd, err = os.Getwd()
			if err != nil {
				return "", false, err
			}
		}
		return resourcesDir(realExe, wd), false, nil
	case Exe:
		exe, err := os.Executable()
		return exe, false, err
	case Desktop, Documents, Downloads, Music, Pictures, Videos:
		dir, err := userDir(name)
		return dir, false, err
	}
	return "", false, fmt.Errorf("etch: unknown path %q", name)
}

// resourcesDir returns the resource directory of the executable exe, given
// the working directory wd.
func resourcesDir(exe, wd string) string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		return filepath.Join(filepath.Dir(dir), "Resources")
	}
	if goBuildTemp(dir) {
		return filepath.Join(wd, "resources")
	}
	return dir
}

// goBuildTemp reports whether dir, an executable's, is where go run and go
// test build: $WORK/b001/exe and $WORK/b001, where $WORK is a temporary
// go-build directory.
func goBuildTemp(dir string) bool {
	for d, i := dir, 0; i < 3; d, i = filepath.Dir(d), i+1 {
		if strings.HasPrefix(filepath.Base(d), "go-build") {
			return true
		}
	}
	return false
}

// userDir resolves the user's standard folders: the known folders of
// Windows, wherever the user or their administrator moved them (OneDrive
// among them), and on Linux the XDG user dirs, from the environment or
// their configuration.
func userDir(name Name) (string, error) {
	if dir := bootstrap.KnownFolder(string(name)); dir != "" {
		return dir, nil
	}
	folder := userFolderName(name)
	expandHome := func(v string) (string, error) {
		if !strings.Contains(v, "$HOME") {
			return v, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return strings.Replace(v, "$HOME", home, 1), nil
	}
	if runtime.GOOS == "linux" {
		key := xdgUserDirKey(name)
		if v := os.Getenv(key); v != "" {
			return expandHome(v)
		}
		config, err := os.UserConfigDir()
		if err == nil {
			if f, err := os.Open(filepath.Join(config, "user-dirs.dirs")); err == nil {
				defer f.Close()
				s := bufio.NewScanner(f)
				for s.Scan() {
					k, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "=")
					if ok && k == key {
						return expandHome(strings.Trim(v, `"`))
					}
				}
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, folder), nil
}

func userFolderName(name Name) string {
	switch name {
	case Desktop:
		return "Desktop"
	case Documents:
		return "Documents"
	case Downloads:
		return "Downloads"
	case Music:
		return "Music"
	case Pictures:
		return "Pictures"
	case Videos:
		if runtime.GOOS == "darwin" {
			return "Movies"
		}
		return "Videos"
	default:
		return ""
	}
}

func xdgUserDirKey(name Name) string {
	switch name {
	case Desktop:
		return "XDG_DESKTOP_DIR"
	case Documents:
		return "XDG_DOCUMENTS_DIR"
	case Downloads:
		return "XDG_DOWNLOAD_DIR"
	case Music:
		return "XDG_MUSIC_DIR"
	case Pictures:
		return "XDG_PICTURES_DIR"
	case Videos:
		return "XDG_VIDEOS_DIR"
	default:
		return ""
	}
}
