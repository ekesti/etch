package shell

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/host"
)

var log = logging.New("Shell")

var singleInstance struct {
	sync.Mutex
	lock     *os.File
	listener net.Listener
	path     string
	socket   os.FileInfo
	handlers host.Listeners[func([]string, string)]
}

var (
	singleInstanceWait    = 10 * time.Second
	singleInstanceTimeout = 30 * time.Second
)

var singleInstanceWaiting func()

type secondInstanceMessage struct {
	Args            []string `json:"args"`
	WorkingDir      string   `json:"workingDir"`
	ActivationToken string   `json:"activationToken,omitempty"`
}

// RequestSingleInstanceLock ensures only a single instance of the app runs.
// It returns (true, nil) when this process holds the lock, (false, nil) when
// arguments were forwarded to an already-running instance, or (false, err) if
// the lock file could not be opened or locked.
func RequestSingleInstanceLock() (bool, error) {
	singleInstance.Lock()
	defer singleInstance.Unlock()
	if singleInstance.lock != nil {
		if singleInstance.listener == nil {
			if err := listenSecondInstances(); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	path := singleInstanceSocket(singleInstanceKey(host.AppName()))
	if err := prepareSingleInstanceDir(path); err != nil {
		return false, err
	}
	wd, _ := os.Getwd()
	token := os.Getenv("XDG_ACTIVATION_TOKEN")
	if token == "" {
		token = os.Getenv("DESKTOP_STARTUP_ID")
	}
	msg, _ := json.Marshal(secondInstanceMessage{Args: os.Args[1:], WorkingDir: wd, ActivationToken: token})
	start, said := time.Now(), false
	for delay := 5 * time.Millisecond; ; delay = min(2*delay, 100*time.Millisecond) {
		if forwardToFirstInstance(path, msg) {
			return false, nil
		}
		lock, err := openSingleInstanceLock(singleInstanceLockPath(path))
		if err != nil {
			return false, err
		}
		if lock != nil {
			singleInstance.lock, singleInstance.path = lock, path
			if err := listenSecondInstances(); err != nil {
				_ = lock.Close()
				singleInstance.lock = nil
				singleInstance.path = ""
				return false, err
			}
			host.OnQuit(stopSecondInstances)
			return true, nil
		}
		if fn := singleInstanceWaiting; fn != nil {
			singleInstanceWaiting = nil
			fn()
		}
		if !said && time.Since(start) > singleInstanceWait {
			log.Info("waiting for the other instance to exit", "app", host.AppName())
			said = true
		}
		if singleInstanceTimeout > 0 && time.Since(start) >= singleInstanceTimeout {
			return false, fmt.Errorf("etch: timed out waiting for the other instance of %s (RequestSingleInstanceLock)", host.AppName())
		}
		time.Sleep(delay)
	}
}

func openSingleInstanceLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		if lockBusy(err) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func forwardToFirstInstance(path string, msg []byte) bool {
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	if host.Backend != nil && host.Backend() != nil {
		if host.Initialized == nil || !host.Initialized() || host.OnMain == nil || (host.IsMainThread != nil && host.IsMainThread()) {
			host.Backend().App().AllowForeground()
		} else {
			host.OnMain(func() { host.Backend().App().AllowForeground() })
		}
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, werr := conn.Write(msg)
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	var ack [1]byte
	_, rerr := io.ReadFull(conn, ack[:])
	conn.Close()
	return werr == nil && rerr == nil && ack[0] == 1
}

func readSecondInstance(conn net.Conn) (secondInstanceMessage, error) {
	var msg secondInstanceMessage
	if err := json.UnmarshalDecode(jsontext.NewDecoder(io.LimitReader(conn, 1<<20)), &msg); err != nil {
		return msg, err
	}
	_, _ = conn.Write([]byte{1})
	return msg, nil
}

func listenSecondInstances() error {
	path := singleInstance.path
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return fmt.Errorf("etch: single-instance listener failed on %q: %w", path, err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			ln.Close()
			_ = os.Remove(path)
			return fmt.Errorf("etch: single-instance socket chmod failed on %q: %w", path, err)
		}
	}
	singleInstance.socket, _ = os.Stat(path)
	singleInstance.listener = ln
	go acceptSecondInstances(ln)
	return nil
}

// OnSecondInstance is called in the first instance when a subsequent instance launches.
func OnSecondInstance(fn func(args []string, workingDir string)) (off func()) {
	return singleInstance.handlers.Add(fn, false)
}

func acceptSecondInstances(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			msg, err := readSecondInstance(conn)
			if err != nil {
				return
			}
			host.PostMain(func() {
				host.Backend().App().WithActivationToken(msg.ActivationToken, func() {
					for _, fn := range singleInstance.handlers.Snapshot() {
						fn(msg.Args, msg.WorkingDir)
					}
					if host.DeliverArgs != nil {
						host.DeliverArgs(msg.Args, msg.WorkingDir)
					}
				})
			})
		}()
	}
}

func stopSecondInstances() {
	singleInstance.Lock()
	defer singleInstance.Unlock()
	if singleInstance.listener != nil {
		singleInstance.listener.Close()
		if fi, err := os.Stat(singleInstance.path); err == nil && singleInstance.socket != nil && os.SameFile(fi, singleInstance.socket) {
			_ = os.Remove(singleInstance.path)
		}
		singleInstance.listener, singleInstance.socket = nil, nil
	}
}

func singleInstanceKey(name string) string {
	if info, ok := host.PackageInfo(); ok && info.Identifier != "" {
		return info.Identifier + "\n" + name
	}
	return name
}

func singleInstanceSocket(name string) string {
	return singleInstanceSocketFor(runtime.GOOS, os.Getenv("XDG_RUNTIME_DIR"), os.TempDir(), os.Getuid(), name)
}

func prepareSingleInstanceDir(socketPath string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir := filepath.Dir(socketPath)
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" && filepath.Clean(dir) == filepath.Clean(xdg) {
		return nil
	}
	return preparePrivateDir(dir)
}

func singleInstanceSocketFor(goos, xdgRuntime, tempDir string, uid int, name string) string {
	sum := sha256.Sum256([]byte(name))
	if goos == "windows" {
		dirs := []string{tempDir}
		if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
			dirs = append(dirs, filepath.Join(sysRoot, "Temp"))
		}
		for _, dir := range dirs {
			if dir == "" {
				continue
			}
			for _, file := range []string{
				"etch-" + hex.EncodeToString(sum[:6]) + ".sock",
				"e" + hex.EncodeToString(sum[:4]) + ".s",
				hex.EncodeToString(sum[:3]) + ".s",
			} {
				if p := filepath.Join(dir, file); len(p) < 100 {
					return p
				}
			}
		}
		dir := tempDir
		if dir == "" {
			dir = "."
		}
		return filepath.Join(dir, hex.EncodeToString(sum[:3])+".s")
	}
	file := "etch-" + strconv.Itoa(uid) + "-" + hex.EncodeToString(sum[:6]) + ".sock"
	if xdgRuntime != "" {
		if p := filepath.Join(xdgRuntime, file); len(p) < 100 {
			return p
		}
	}
	userDir := "etch-" + strconv.Itoa(uid)
	userFile := "etch-" + hex.EncodeToString(sum[:6]) + ".sock"
	for _, dir := range []string{tempDir, "/tmp"} {
		if dir != "" {
			if p := filepath.Join(dir, userDir, userFile); len(p) < 100 {
				return p
			}
		}
	}
	return filepath.Join("/tmp", userDir, userFile)
}

func singleInstanceLockPath(socket string) string {
	return strings.TrimSuffix(socket, ".sock") + ".lock"
}
