package koloipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	switch os.Getenv("KOLOIPC_TEST_CHILD") {
	case "echo":
		c := Stdio()
		_, err := io.Copy(c, c)
		if err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	case "stdio-silent":
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := Stdio().HandshakeContext(ctx)
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
			os.Stderr.WriteString("handshake: " + fmt.Sprint(err) + " after " + time.Since(start).String() + "\n")
			os.Exit(2)
		}
		os.Exit(0)
	case "exit":
		os.Exit(3)
	case "silent":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "listen":
		l, err := Listen(os.Getenv("KOLOIPC_TEST_PATH"))
		if err != nil {
			os.Exit(2)
		}
		os.Stdout.WriteString("ready\n")
		echo(l)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testListen(t *testing.T) (*Listener, string) {
	t.Helper()
	path := socketPath(t)
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, path
}

func echo(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			io.Copy(c, c)
		}()
	}
}

func roundTrip(t *testing.T, c io.ReadWriter) {
	t.Helper()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}

func TestListenDial(t *testing.T) {
	checkGoroutines(t)
	l, path := testListen(t)
	go echo(l)
	if l.Addr().String() != path {
		t.Fatalf("Addr = %s, want %s", l.Addr(), path)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Type() != fs.ModeSocket || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, want a socket with 0600", fi.Mode())
		}
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil || len(entries) != 2 {
			t.Fatalf("folder holds %v, %v; want only the socket and its lock", entries, err)
		}
	}
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, c)
	c.Close()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	want := 0
	if runtime.GOOS == "windows" {
		want = 1 // the lock file stays
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != want {
		t.Fatalf("folder after Close holds %v, %v; want %d files", entries, err, want)
	}
}

func TestListenInUse(t *testing.T) {
	checkGoroutines(t)
	_, path := testListen(t)
	if _, err := Listen(path); !errors.Is(err, ErrInUse) {
		t.Fatalf("second Listen: %v, want ErrInUse", err)
	}
}

// TestListenConcurrent starts several Listen calls on one path at once, over nothing and over a stale socket: exactly
// one succeeds and the others are ErrInUse.
func TestListenConcurrent(t *testing.T) {
	checkGoroutines(t)
	for round := range 40 {
		path := socketPath(t)
		if round%2 == 1 {
			old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			old.SetUnlinkOnClose(false)
			old.Close()
		}
		var wg sync.WaitGroup
		errs := make([]error, 8)
		listeners := make([]*Listener, 8)
		for i := range errs {
			wg.Go(func() { listeners[i], errs[i] = Listen(path) })
		}
		wg.Wait()
		won := 0
		for i, err := range errs {
			switch {
			case err == nil:
				won++
				defer listeners[i].Close()
			case !errors.Is(err, ErrInUse):
				t.Fatalf("round %d: Listen: %v, want ErrInUse", round, err)
			}
		}
		if won != 1 {
			t.Fatalf("round %d: %d listeners at once, want 1", round, won)
		}
	}
}

// TestListenChurn has several goroutines listen and close on one path over and over: at no moment do two listen.
func TestListenChurn(t *testing.T) {
	checkGoroutines(t)
	path := socketPath(t)
	var live atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 150 {
				l, err := Listen(path)
				if errors.Is(err, ErrInUse) {
					continue
				}
				if err != nil {
					t.Errorf("Listen: %v", err)
					return
				}
				if n := live.Add(1); n != 1 {
					t.Errorf("%d listeners at once", n)
				}
				runtime.Gosched()
				live.Add(-1)
				if err := l.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}
		})
	}
	wg.Wait()
}

func TestListenLeftoverLock(t *testing.T) {
	checkGoroutines(t)
	path := socketPath(t)
	if err := os.WriteFile(path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen over a lock file left by a process that is gone: %v", err)
	}
	l.Close()
}

func TestListenLockSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	path := socketPath(t)
	target := filepath.Join(filepath.Dir(path), "target")
	if err := os.WriteFile(target, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path+".lock"); err != nil {
		t.Fatal(err)
	}
	if l, err := Listen(path); err == nil {
		l.Close()
		t.Fatal("Listen followed a symbolic link at the lock file")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "data" {
		t.Fatalf("target changed: %q, %v", b, err)
	}
}

func TestListenStale(t *testing.T) {
	checkGoroutines(t)
	path := socketPath(t)
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	old.Close()
	l, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen over a stale socket: %v", err)
	}
	go echo(l)
	defer l.Close()
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	roundTrip(t, c)
}

func TestListenKeepsUnreachableLiveSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a socket file on Windows has no mode")
	}
	checkGoroutines(t)
	path := socketPath(t)
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if l, err := Listen(path); err == nil {
		l.Close()
		t.Fatal("Listen took the path of a live socket it could not reach")
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode().Type() != fs.ModeSocket {
		t.Fatalf("the live socket is gone: %v", err)
	}
}

func TestListenNotSocket(t *testing.T) {
	path := socketPath(t)
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(path); !errors.Is(err, ErrNotSocket) {
		t.Fatalf("Listen: %v, want ErrNotSocket", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "data" {
		t.Fatalf("file changed: %q, %v", b, err)
	}
}

// TestCloseKeepsReplacement removes a live listener's socket and lock file, as a user might: a new listener takes
// the path, and closing the old one leaves the new socket and lock in place.
func TestCloseKeepsReplacement(t *testing.T) {
	checkGoroutines(t)
	path := socketPath(t)
	first, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + ".lock"); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("Windows cannot remove the lock file of a live listener")
		}
		t.Fatal(err)
	}
	second, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := first.Close(); err != nil {
		t.Fatalf("Close of the replaced listener: %v", err)
	}
	for _, name := range []string{path, path + ".lock"} {
		if _, err := os.Lstat(name); err != nil {
			t.Fatalf("the newer listener's file was removed: %v", err)
		}
	}
	if _, err := Listen(path); !errors.Is(err, ErrInUse) {
		t.Fatalf("Listen while the newer listener runs: %v, want ErrInUse", err)
	}
}

// rawServer accepts one connection on path without the handshake and hands it to serve.
func rawServer(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	path := socketPath(t)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		serve(c)
	}()
	t.Cleanup(func() {
		l.Close()
		<-done
	})
	return path
}

func TestDialVersionMismatch(t *testing.T) {
	checkGoroutines(t)
	path := rawServer(t, func(c net.Conn) {
		c.Write([]byte{Version + 1})
		io.Copy(io.Discard, c)
	})
	_, err := Dial(context.Background(), path)
	if !errors.Is(err, ErrVersion) {
		t.Fatalf("Dial: %v, want ErrVersion", err)
	}
}

func TestAcceptVersionMismatch(t *testing.T) {
	checkGoroutines(t)
	l, path := testListen(t)
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	if _, err := nc.Write([]byte{Version + 1}); err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, ErrVersion) {
		t.Fatalf("Read: %v, want ErrVersion", err)
	}
	if _, err := c.Write([]byte("x")); !errors.Is(err, ErrVersion) {
		t.Fatalf("Write after a failed handshake: %v, want ErrVersion", err)
	}
}

func TestDialContextEnds(t *testing.T) {
	checkGoroutines(t)
	path := rawServer(t, func(c net.Conn) { io.Copy(io.Discard, c) })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := Dial(ctx, path)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Dial: %v, want DeadlineExceeded", err)
	}
}

func TestCommand(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "KOLOIPC_TEST_CHILD=echo")
	cmd.Stderr = os.Stderr
	c, err := Command(cmd)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, c)
	if err := c.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("SetReadDeadline on the parent's pipe: %v", err)
	}
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read past the deadline: %v", err)
	}
	c.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child: %v", err)
	}
}

// TestStdioHandshakeContext runs a child whose parent never writes to its blocking standard input: its handshake
// still ends with its context.
func TestStdioHandshakeContext(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "KOLOIPC_TEST_CHILD=stdio-silent")
	cmd.Stdin = r
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("child: %v", err)
		}
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		<-done
		t.Fatal("the child's handshake ignored its context")
	}
}

func TestCommandRefusesSetStdio(t *testing.T) {
	cmd := exec.Command("unused")
	cmd.Stdout = io.Discard
	if _, err := Command(cmd); err == nil {
		t.Fatal("Command with Stdout set: no error")
	}
}

func TestListenLiveSocketWithoutLock(t *testing.T) {
	checkGoroutines(t)
	path := socketPath(t)
	old, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	go echo(old)
	if l, err := Listen(path); !errors.Is(err, ErrInUse) {
		if err == nil {
			l.Close()
		}
		t.Fatalf("Listen over a live socket of a listener without a lock: %v, want ErrInUse", err)
	}
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatalf("the live listener lost its socket: %v", err)
	}
	defer c.Close()
	roundTrip(t, c)
}

// TestListenAfterCrash kills a listening process: its lock goes with it, and the socket file it leaves is replaced.
func TestListenAfterCrash(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := socketPath(t)
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "KOLOIPC_TEST_CHILD=listen", "KOLOIPC_TEST_PATH="+path)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(out, make([]byte, len("ready\n"))); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatalf("child: %v", err)
	}
	if l, err := Listen(path); !errors.Is(err, ErrInUse) {
		if err == nil {
			l.Close()
		}
		t.Errorf("Listen while another process listens: %v, want ErrInUse", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	l, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen after the listener crashed: %v", err)
	}
	defer l.Close()
	go echo(l)
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	roundTrip(t, c)
}

func TestDialErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports these with its own error codes")
	}
	path := socketPath(t)
	if _, err := Dial(context.Background(), path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Dial of a missing socket: %v, want fs.ErrNotExist", err)
	}
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	old.Close()
	if _, err := Dial(context.Background(), path); !errors.Is(err, syscall.ECONNREFUSED) {
		t.Errorf("Dial of a stale socket: %v, want ECONNREFUSED", err)
	}
}

// TestWireFormat pins the bytes on the wire: one version byte, then the caller's own. The server answers late, after
// the client's first read deadline, and the handshake goes on where it stopped without sending its byte again.
func TestWireFormat(t *testing.T) {
	checkGoroutines(t)
	got := make(chan []byte, 1)
	path := rawServer(t, func(c net.Conn) {
		b := make([]byte, 5)
		_, err := io.ReadFull(c, b[:1])
		time.Sleep(150 * time.Millisecond)
		c.Write([]byte{1})
		if err == nil {
			_, err = io.ReadFull(c, b[1:])
		}
		if err != nil {
			b = nil
		}
		got <- b
		io.Copy(io.Discard, c)
	})
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	c := newConn(nc)
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read before the server answers: %v, want a deadline error", err)
	}
	c.SetReadDeadline(time.Time{})
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatalf("Write after the server answered: %v", err)
	}
	if b := <-got; string(b) != "\x01ping" {
		t.Fatalf("the server read %q, want \"\\x01ping\"", b)
	}
	if Version != 1 {
		t.Fatalf("Version is %d: a new version byte breaks every client of version 1", Version)
	}
}

// TestHandshakeFailsOnce ends a server's handshake with its context: the client's late version byte does not revive
// it, and the client gets exactly one byte.
func TestHandshakeFailsOnce(t *testing.T) {
	checkGoroutines(t)
	l, path := testListen(t)
	raw, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	nc, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	c := nc.(*Conn)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.HandshakeContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("HandshakeContext: %v, want DeadlineExceeded", err)
	}
	if _, err := raw.Write([]byte{Version}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Read after the handshake failed: %v, want the same error", err)
	}
	var first [1]byte
	if _, err := io.ReadFull(raw, first[:]); err != nil || first[0] != Version {
		t.Fatalf("the client read %q, %v, want the version byte", first, err)
	}
	c.Close()
	// c never read the client's byte, so the system may reset the socket instead of ending it cleanly.
	if b, _ := io.ReadAll(raw); len(b) != 0 {
		t.Fatalf("the client read %q after the version byte, want nothing", b)
	}
}

// TestHandshakeContextWhileAnotherRuns checks that a call waiting for another call's handshake still ends with its
// own context.
func TestHandshakeContextWhileAnotherRuns(t *testing.T) {
	checkGoroutines(t)
	path := rawServer(t, func(c net.Conn) { io.Copy(io.Discard, c) })
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	c := newConn(nc)
	first := make(chan error, 1)
	go func() { first <- c.Handshake() }()
	time.Sleep(20 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.HandshakeContext(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("HandshakeContext: %v after %v, want DeadlineExceeded at once", err, time.Since(start))
	}
	c.Close()
	if err := <-first; err == nil {
		t.Fatal("the first handshake succeeded on a closed connection")
	}
}

func TestCommandChildExits(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "KOLOIPC_TEST_CHILD=exit")
	c, err := Command(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.HandshakeContext(ctx); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("handshake with a child that exited: %v, want ErrUnexpectedEOF", err)
	}
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Read after the child exited: %v, want ErrUnexpectedEOF, not a clean end", err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("child: %v, want exit status 3", err)
	}
}

func TestCommandStartFails(t *testing.T) {
	if _, err := Command(exec.Command(filepath.Join(t.TempDir(), "missing"))); err == nil {
		t.Fatal("Command of a missing program: no error")
	}
}

// TestCommandSilentChild ends the parent's handshake with its context while the child never answers.
func TestCommandSilentChild(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "KOLOIPC_TEST_CHILD=silent")
	c, err := Command(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.HandshakeContext(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("HandshakeContext: %v after %v, want DeadlineExceeded at once", err, time.Since(start))
	}
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Read after the handshake failed: %v, want the same error", err)
	}
}

// TestHandshakeContextAfterCallerDeadline ends a handshake with the caller's own deadline while a context is set: the
// next call goes on where it stopped, and the server gets one version byte.
func TestHandshakeContextAfterCallerDeadline(t *testing.T) {
	checkGoroutines(t)
	got := make(chan []byte, 1)
	path := rawServer(t, func(c net.Conn) {
		b := make([]byte, 1)
		_, err := io.ReadFull(c, b)
		time.Sleep(150 * time.Millisecond)
		c.Write([]byte{Version})
		rest, _ := io.ReadAll(c)
		if err != nil {
			b = nil
		}
		got <- append(b, rest...)
	})
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	c := newConn(nc)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if err := c.HandshakeContext(ctx); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("HandshakeContext before the server answers: %v, want the caller's deadline", err)
	}
	c.SetReadDeadline(time.Time{})
	if err := c.HandshakeContext(ctx); err != nil {
		t.Fatalf("HandshakeContext after the server answered: %v", err)
	}
	c.Close()
	if b := <-got; string(b) != "\x01" {
		t.Fatalf("the server read %q, want one version byte", b)
	}
}

// TestHandshakeDoneWithEndedContext asks a finished handshake again with a context that has ended.
func TestHandshakeDoneWithEndedContext(t *testing.T) {
	checkGoroutines(t)
	l, path := testListen(t)
	go echo(l)
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		if err := c.HandshakeContext(ctx); err != nil {
			t.Fatalf("HandshakeContext after the handshake finished: %v", err)
		}
	}
}

// TestCloseAfterRemoval closes a listener whose socket and lock file someone already removed.
func TestCloseAfterRemoval(t *testing.T) {
	path := socketPath(t)
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + ".lock"); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestStdioOnce checks that every call shares one connection, so a second caller cannot send a second version byte.
func TestStdioOnce(t *testing.T) {
	first := Stdio()
	if Stdio() != first {
		t.Fatal("Stdio returned two connections")
	}
}
