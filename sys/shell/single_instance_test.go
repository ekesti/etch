package shell

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/os/mock"
	"ekesti.dev/etch/internal/testutil"
)

// singleInstanceTestHelper is the instance that the helper process of the
// single instance tests runs (ETCH_TEST_SECOND_INSTANCE). It prints what
// RequestSingleInstanceLock did; ETCH_TEST_INSTANCE_MODE keeps it running
// until its standard input ends: "hold" as it is, "quit" after its quit
// (OnQuit), "child" with a process it started (ETCH_TEST_INSTANCE_CHILD),
// which reads the same input.
func singleInstanceTestHelper(helper *mock.Backend) {
	mode := os.Getenv("ETCH_TEST_INSTANCE_MODE")
	if os.Getenv("ETCH_TEST_INSTANCE_WAIT") == "1" {
		singleInstanceWait = testutil.Guard
		singleInstanceWaiting = func() { fmt.Println("waiting") }
	}
	if os.Getenv("ETCH_TEST_INSTANCE_TIMEOUT") == "1" {
		singleInstanceWait = 50 * time.Millisecond
		singleInstanceTimeout = 80 * time.Millisecond
	}
	if ok, err := RequestSingleInstanceLock(); err != nil {
		fmt.Println("error:", err)
		return
	} else if !ok {
		fmt.Println("forwarded")
		if helper.ForegroundAllowed > 0 {
			fmt.Println("passed the foreground on")
		}
		return
	}
	switch mode {
	case "quit":
		host.FireQuitHook() // as finish does
		fmt.Println("quit")
	case "child":
		child := exec.Command(os.Args[0], "-test.run=^$")
		child.Env = append(os.Environ(), "ETCH_TEST_SECOND_INSTANCE=", "ETCH_TEST_INSTANCE_CHILD=1")
		child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println("locked")
	default:
		fmt.Println("locked")
	}
	if mode != "" {
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
}

// testInstance is a helper process running singleInstanceTestHelper.
type testInstance struct {
	cmd   *exec.Cmd
	in    *os.File // its standard input, which it reads until closed
	lines chan string
}

// startInstance starts an instance of the app named name in mode (see
// singleInstanceTestHelper), with env added to its environment.
func startInstance(t *testing.T, name, mode string, env ...string) *testInstance {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	info, _ := host.PackageInfo()
	cmd.Env = append(os.Environ(), append([]string{
		"ETCH_TEST_SECOND_INSTANCE=1",
		"ETCH_TEST_IDENTIFIER=" + info.Identifier,
		"ETCH_TEST_INSTANCE_NAME=" + name,
		"ETCH_TEST_INSTANCE_MODE=" + mode,
	}, env...)...)
	// Files rather than pipes that exec copies: a child of the instance
	// keeps them open after the instance exits.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	inR.Close()
	outW.Close()
	p := &testInstance{cmd: cmd, in: inW, lines: make(chan string, 16)}
	go func() {
		s := bufio.NewScanner(outR)
		for s.Scan() {
			p.lines <- s.Text()
		}
		outR.Close()
	}()
	t.Cleanup(func() {
		p.in.Close()
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	})
	return p
}

// expect waits for the next line the instance prints, which must be want.
func (p *testInstance) expect(t *testing.T, want string) {
	t.Helper()
	if got := testutil.For(t, fmt.Sprintf("the instance to print %q", want), p.lines); got != want {
		t.Fatalf("the instance printed %q, want %q", got, want)
	}
}

// exit closes the instance's input, which it waits for, and waits for it
// to exit.
func (p *testInstance) exit(t *testing.T) {
	t.Helper()
	p.in.Close()
	if err := p.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

// testInstancePaths returns the socket and the lock file of the app
// named name, which the test removes when it ends.
func testInstancePaths(t *testing.T, name string) (socket, lock string) {
	socket = singleInstanceSocket(singleInstanceKey(name))
	if err := prepareSingleInstanceDir(socket); err != nil {
		t.Fatal(err)
	}
	lock = singleInstanceLockPath(socket)
	t.Cleanup(func() {
		_ = os.Remove(socket)
		_ = os.Remove(lock)
	})
	return socket, lock
}

// lockHeld reports whether another holds the lock file at path.
func lockHeld(t *testing.T, path string) bool {
	t.Helper()
	f, err := openSingleInstanceLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if f != nil {
		f.Close()
	}
	return f == nil
}

// TestSingleInstanceLockRace checks that of the launches taking the lock
// at the same moment only one gets it, and the next one once it is
// released.
func TestSingleInstanceLockRace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.lock")
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var won []*os.File
	for range 8 {
		wg.Go(func() {
			<-start
			f, err := openSingleInstanceLock(path)
			if err != nil {
				t.Error(err)
				return
			}
			if f != nil {
				mu.Lock()
				won = append(won, f)
				mu.Unlock()
			}
		})
	}
	close(start)
	wg.Wait()
	if len(won) != 1 {
		t.Fatalf("%d launches took the lock, want 1", len(won))
	}
	if !lockHeld(t, path) {
		t.Fatal("the lock was taken while held")
	}
	won[0].Close()
	if lockHeld(t, path) {
		t.Fatal("the lock was not free once released")
	}
}

// TestSingleInstanceRace checks that of instances started at once one
// runs and the others hand their command line over to it.
func TestSingleInstanceRace(t *testing.T) {
	t.Parallel()
	name := "EtchTest-" + t.Name()
	testInstancePaths(t, name)
	var instances []*testInstance
	for range 4 {
		instances = append(instances, startInstance(t, name, "hold"))
	}
	var got []string
	for _, p := range instances {
		got = append(got, testutil.For(t, "an instance to print what it did", p.lines))
	}
	slices.Sort(got)
	if want := []string{"forwarded", "forwarded", "forwarded", "locked"}; !slices.Equal(got, want) {
		t.Fatalf("the instances printed %q, want %q", got, want)
	}
	for _, p := range instances {
		p.exit(t)
	}
}

// TestSingleInstanceWaitsForQuit checks that the lock is held after quit,
// until the process exits, and that a launch meanwhile, as Relaunch's,
// waits for it instead of handing its command line to an ending instance.
func TestSingleInstanceWaitsForQuit(t *testing.T) {
	t.Parallel()
	name := "EtchTest-" + t.Name()
	socket, lock := testInstancePaths(t, name)
	first := startInstance(t, name, "quit")
	first.expect(t, "quit")
	if !lockHeld(t, lock) {
		t.Fatal("the lock was released on quit")
	}
	if conn, err := net.Dial("unix", socket); err == nil {
		conn.Close()
		t.Fatal("an instance that quit still takes command lines")
	}
	next := startInstance(t, name, "", "ETCH_TEST_INSTANCE_WAIT=1")
	next.expect(t, "waiting")
	first.exit(t)
	next.expect(t, "locked")
	next.exit(t)
}

// TestSingleInstanceWaitsForListener checks that a launch that finds the
// lock held by an instance not listening yet hands its command line over
// once it listens.
func TestSingleInstanceWaitsForListener(t *testing.T) {
	t.Parallel()
	name := "EtchTest-" + t.Name()
	socket, lockPath := testInstancePaths(t, name)
	lock, err := openSingleInstanceLock(lockPath)
	if err != nil || lock == nil {
		t.Fatalf("lock: %v, %v", lock, err)
	}
	defer lock.Close()
	next := startInstance(t, name, "", "ETCH_TEST_INSTANCE_WAIT=1")
	next.expect(t, "waiting")
	_ = os.Remove(socket)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	msg, err := readSecondInstance(conn)
	conn.Close()
	if err != nil || msg.WorkingDir == "" {
		t.Fatalf("handed over %+v: %v", msg, err)
	}
	next.expect(t, "forwarded")
	next.exit(t)
}

// TestSingleInstanceReleasedOnExit checks that the lock of an instance
// that is killed is released, although a process it started still runs.
func TestSingleInstanceReleasedOnExit(t *testing.T) {
	t.Parallel()
	name := "EtchTest-" + t.Name()
	_, lock := testInstancePaths(t, name)
	first := startInstance(t, name, "child")
	var got []string
	for range 2 {
		got = append(got, testutil.For(t, "the instance and its child to start", first.lines))
	}
	slices.Sort(got)
	if want := []string{"child started", "locked"}; !slices.Equal(got, want) {
		t.Fatalf("printed %q, want %q", got, want)
	}
	if !lockHeld(t, lock) {
		t.Fatal("the lock is not held")
	}
	if err := first.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = first.cmd.Wait()
	// The child reads the input, which is still open: it runs.
	// Windows releases the locks of a process that ended soon after.
	testutil.Until(t, "the lock to be released", func() bool { return !lockHeld(t, lock) })
	first.in.Close()
}

// TestReadSecondInstanceWithoutEOF checks that the first instance takes a
// later one's message, and answers it, without waiting for the end of the
// connection, which Windows sometimes never reports.
func TestReadSecondInstanceWithoutEOF(t *testing.T) {
	t.Parallel()
	first, next := net.Pipe()
	defer first.Close()
	defer next.Close()
	read := make(chan secondInstanceMessage, 1)
	go func() {
		msg, err := readSecondInstance(first)
		if err != nil {
			t.Error(err)
		}
		read <- msg
	}()
	// The connection stays open, as when its end is never reported.
	if _, err := next.Write([]byte(`{"args":["--open","a.txt"],"workingDir":"/work"}`)); err != nil {
		t.Fatal(err)
	}
	var ack [1]byte
	if _, err := next.Read(ack[:]); err != nil {
		t.Fatalf("no answer: %v", err)
	}
	msg := testutil.For(t, "the message to be read", read)
	if !slices.Equal(msg.Args, []string{"--open", "a.txt"}) || msg.WorkingDir != "/work" {
		t.Errorf("read %+v", msg)
	}
}

func TestSingleInstanceWindowsLongTempDir(t *testing.T) {
	t.Parallel()
	longDir := `C:\Users\AVeryLongWindowsUserAccountNameHere\AppData\Local\Temp\NestedSubdirForApp`
	sock := singleInstanceSocketFor("windows", "", longDir, -1, "com.example.App")
	if filepath.Dir(sock) == "/tmp" || sock == "/tmp" {
		t.Fatalf("Windows socket fell back to /tmp: %q", sock)
	}
	if len(sock) >= 100 {
		t.Fatalf("Windows socket path len %d >= 100: %q", len(sock), sock)
	}
}

func TestSingleInstanceTimeoutOnDeadSocket(t *testing.T) {
	t.Parallel()
	name := "EtchTest-" + t.Name()
	_, lockPath := testInstancePaths(t, name)
	lock, err := openSingleInstanceLock(lockPath)
	if err != nil || lock == nil {
		t.Fatalf("lock: %v, %v", lock, err)
	}
	defer lock.Close()
	next := startInstance(t, name, "", "ETCH_TEST_INSTANCE_TIMEOUT=1")
	got := testutil.For(t, "timeout error from second instance", next.lines)
	if !strings.HasPrefix(got, "error:") {
		t.Fatalf("second instance printed %q, want error: ...", got)
	}
	next.exit(t)
}

func TestForwardToFirstInstanceRequiresAck(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		// Windows t.TempDir() paths exceed the 108-byte AF_UNIX sun_path limit;
		// TestSingleInstanceWindowsLongTempDir covers Windows forwarding.
		t.Skip("unix socket path length")
	}
	dir, err := os.MkdirTemp("/tmp", "etch-ack-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	// Closing without sending the 1-byte ack must return false.
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		conn.Close()
	}()
	if forwardToFirstInstance(sock, []byte(`{"args":[],"workingDir":"/"}`)) {
		t.Fatal("forwardToFirstInstance returned true without ack")
	}
	<-done

	// Sending the 1-byte ack must return true.
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = readSecondInstance(conn)
	}()
	if !forwardToFirstInstance(sock, []byte(`{"args":[],"workingDir":"/"}`)) {
		t.Fatal("forwardToFirstInstance returned false despite ack")
	}
}

func TestSingleInstanceSocketPermissionsAndFallbackDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions")
	}
	sock := singleInstanceSocketFor("linux", "", "/tmp", 1234, "com.example.App")
	if got := filepath.Dir(sock); got != "/tmp/etch-1234" {
		t.Fatalf("linux fallback socket dir = %q, want /tmp/etch-1234", got)
	}
	if xdgSock := singleInstanceSocketFor("linux", "/run/user/1234", "/tmp", 1234, "com.example.App"); filepath.Dir(xdgSock) != "/run/user/1234" {
		t.Fatalf("linux XDG socket dir = %q, want /run/user/1234", filepath.Dir(xdgSock))
	}

	dir, err := os.MkdirTemp("/tmp", "etch-perm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	privateDir := filepath.Join(dir, "p")
	if err := preparePrivateDir(privateDir); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(privateDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("private dir mode = %04o, want 0700", got)
	}

	singleInstance.Lock()
	origPath, origLn, origSock := singleInstance.path, singleInstance.listener, singleInstance.socket
	singleInstance.path = filepath.Join(privateDir, "app.sock")
	singleInstance.listener = nil
	singleInstance.socket = nil
	listenErr := listenSecondInstances()
	ln := singleInstance.listener
	sockPath := singleInstance.path
	singleInstance.path, singleInstance.listener, singleInstance.socket = origPath, origLn, origSock
	singleInstance.Unlock()
	if listenErr != nil || ln == nil {
		t.Fatalf("listenSecondInstances failed: err=%v ln=%v", listenErr, ln)
	}
	defer func() {
		ln.Close()
		_ = os.Remove(sockPath)
	}()
	fi, err := os.Stat(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("socket mode = %04o, want 0600", got)
	}
}
