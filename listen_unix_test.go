//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package koloipc

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestListenPathTooLong takes a path that fits the system's limit while the folder Listen binds in first does not.
func TestListenPathTooLong(t *testing.T) {
	limit := len(syscall.RawSockaddrUnix{}.Path)
	dir := socketPath(t)
	dir = filepath.Join(filepath.Dir(dir), strings.Repeat("d", limit-len(filepath.Dir(dir))-5))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s")
	if len(path) >= limit {
		t.Fatalf("test path of %d bytes is over the limit", len(path))
	}
	l, err := Listen(path)
	if err == nil {
		l.Close()
		t.Fatal("Listen: no error")
	}
	if !strings.Contains(err.Error(), "path too long") {
		t.Fatalf("Listen: %v, want a path too long error", err)
	}
}

// TestListenSocketPathTooLong takes a path over the system's limit whose bind folder still fits: Listen must refuse it,
// since nobody could Dial it.
func TestListenSocketPathTooLong(t *testing.T) {
	limit := len(syscall.RawSockaddrUnix{}.Path)
	dir := filepath.Dir(socketPath(t))
	if len(dir)+16 >= limit {
		t.Skipf("temporary folder %s is too long for this test", dir)
	}
	path := filepath.Join(dir, strings.Repeat("s", limit-len(dir)-1))
	l, err := Listen(path)
	if err == nil {
		l.Close()
		t.Fatal("Listen: no error")
	}
	if !strings.Contains(err.Error(), "path too long") {
		t.Fatalf("Listen: %v, want a path too long error", err)
	}
}

// TestListenWithoutHardLinks stands for a filesystem where link fails: Listen renames the socket into place, but never
// over a path someone took after its check.
func TestListenWithoutHardLinks(t *testing.T) {
	defer func(old func(string, string) error) { link = old }(link)
	link = func(oldname, newname string) error {
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EPERM}
	}
	path := socketPath(t)
	l, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	accepted := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			err = c.(*Conn).Handshake()
			c.Close()
		}
		accepted <- err
	}()
	c, err := Dial(t.Context(), path)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	c.Close()
	if err := <-accepted; err != nil {
		t.Fatalf("Accept: %v", err)
	}
	l.Close()

	link = func(oldname, newname string) error {
		if err := os.WriteFile(newname, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EPERM}
	}
	if l, err := Listen(path); !errors.Is(err, ErrInUse) {
		if err == nil {
			l.Close()
		}
		t.Fatalf("Listen onto a path taken after its check: %v, want ErrInUse", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "data" {
		t.Fatalf("the file at the path was replaced: %q, %v", b, err)
	}
}

// TestListenLockNotFile refuses a lock path that is not a regular file and leaves it alone.
func TestListenLockNotFile(t *testing.T) {
	path := socketPath(t)
	if err := syscall.Mkfifo(path+".lock", 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		l, err := Listen(path)
		if err == nil {
			l.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Listen with a FIFO as its lock file: no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Listen with a FIFO as its lock file hangs")
	}
	if fi, err := os.Lstat(path + ".lock"); err != nil || fi.Mode().Type() != os.ModeNamedPipe {
		t.Fatalf("the FIFO was not left alone: %v", err)
	}
	if _, err := os.Lstat(path); err == nil {
		t.Fatal("Listen made a socket")
	}
}

// TestListenFullBacklog keeps a live listener without a lock file whose backlog is full. Linux answers its dial with
// EAGAIN; macOS and the BSDs refuse it like a stale socket, a limit the README states.
func TestListenFullBacklog(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux tells a full backlog from a stale socket")
	}
	path := socketPath(t)
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		c, err := net.DialTimeout("unix", path, time.Second)
		if err != nil {
			if !errors.Is(err, syscall.EAGAIN) {
				t.Fatalf("dial %d: %v, want EAGAIN once the backlog is full", i, err)
			}
			break
		}
		defer c.Close()
		if i == 10 {
			t.Fatal("the backlog never filled")
		}
	}
	if l, err := Listen(path); !errors.Is(err, ErrInUse) {
		if err == nil {
			l.Close()
		}
		t.Fatalf("Listen on a live socket with a full backlog: %v, want ErrInUse", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("the live socket was removed: %v", err)
	}
}
