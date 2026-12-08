//go:build windows

package koloipc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func pipeName(t *testing.T) string {
	return fmt.Sprintf(`\\.\pipe\koloipc-%d-%s`, os.Getpid(), t.Name())
}

var warmOnce sync.Once

// checkPipeGoroutines is checkGoroutines after one pipe connection, since go-winio keeps one I/O goroutine for good.
func checkPipeGoroutines(t *testing.T) {
	t.Helper()
	warmOnce.Do(func() {
		path := `\\.\pipe\koloipc-warm-` + fmt.Sprint(os.Getpid())
		l, err := Listen(path)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go echo(l)
		c, err := Dial(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	})
	checkGoroutines(t)
}

func testListenPipe(t *testing.T, path string) *Listener {
	t.Helper()
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestPipeRoundTrip(t *testing.T) {
	checkPipeGoroutines(t)
	path := pipeName(t)
	l := testListenPipe(t, path)
	go echo(l)
	if l.Addr().String() != path {
		t.Fatalf("Addr = %s, want %s", l.Addr(), path)
	}
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	roundTrip(t, c)
	if err := c.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	var ne net.Error
	if _, err := c.Read(make([]byte, 1)); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("Read past the deadline: %v, want a timeout", err)
	}
}

func TestPipeForwardSlashes(t *testing.T) {
	checkPipeGoroutines(t)
	name := pipeName(t)
	l := testListenPipe(t, strings.ReplaceAll(name, `\`, "/"))
	go echo(l)
	c, err := Dial(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	roundTrip(t, c)
}

func TestPipeInUse(t *testing.T) {
	checkPipeGoroutines(t)
	path := pipeName(t)
	testListenPipe(t, path)
	if _, err := Listen(path); !errors.Is(err, ErrInUse) {
		t.Fatalf("second Listen: %v, want ErrInUse", err)
	}
}

func TestPipeDialMissing(t *testing.T) {
	checkPipeGoroutines(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Dial(ctx, pipeName(t)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Dial: %v, want ErrNotExist", err)
	}
}

func TestPipeCloseFreesName(t *testing.T) {
	checkPipeGoroutines(t)
	path := pipeName(t)
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn)
	go func() {
		c, err := l.Accept()
		if err == nil && c.(*Conn).Handshake() != nil {
			c.Close()
			c = nil
		}
		accepted <- c
	}()
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	sc := <-accepted
	if sc == nil {
		t.Fatal("Accept failed")
	}
	c.Close()
	sc.Close()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	testListenPipe(t, path)
}

func TestPipeOnlyCurrentUser(t *testing.T) {
	checkPipeGoroutines(t)
	path := pipeName(t)
	l := testListenPipe(t, path)
	go echo(l)
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	f, ok := c.nc.(interface{ Fd() uintptr })
	if !ok {
		t.Fatalf("%T has no handle", c.nc)
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_KERNEL_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("DACL not protected: %s", sd)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if owner, _, err := sd.Owner(); err != nil || !owner.Equals(u.User.Sid) {
		t.Fatalf("owner = %v (%v), want %s", owner, err, u.User.Sid)
	}
	if dacl.AceCount != 1 {
		t.Fatalf("DACL has %d entries, want 1: %s", dacl.AceCount, sd)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals(u.User.Sid) {
		t.Fatalf("DACL = %s, want access for %s only", sd, u.User.Sid)
	}
}

func TestPipeServerOtherProcess(t *testing.T) {
	checkPipeGoroutines(t)
	path := pipeName(t)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "KOLOIPC_TEST_CHILD=listen", "KOLOIPC_TEST_PATH="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatalf("child: %q, %v", line, err)
	}
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	roundTrip(t, c)
}

// TestPipeServerOtherUser dials a pipe that Windows itself serves as another user: lsass runs as SYSTEM, and the
// event log, for a test that runs as SYSTEM, as LOCAL SERVICE.
func TestPipeServerOtherUser(t *testing.T) {
	checkPipeGoroutines(t)
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	path := `\\.\pipe\lsass`
	if u.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		path = `\\.\pipe\eventlog`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, path)
	if err == nil {
		c.Close()
	}
	if !errors.Is(err, ErrNotOwner) {
		t.Fatalf("Dial %s: %v, want ErrNotOwner", path, err)
	}
	// SYSTEM can read the event log service's user, so the refusal comes from comparing it, not from a denied read.
	if u.User.Sid.IsWellKnown(windows.WinLocalSystemSid) && !strings.Contains(err.Error(), "server runs as") {
		t.Fatalf("Dial %s: %v, want a server of another user", path, err)
	}
}

func TestIsPipeAnyCase(t *testing.T) {
	for _, p := range []string{`\\.\pipe\kolo`, `\\.\PIPE\kolo`, `//./Pipe/kolo`} {
		if !isPipe(p) {
			t.Errorf("isPipe(%q) = false", p)
		}
	}
	if isPipe(`C:\pipe\kolo`) {
		t.Error(`isPipe("C:\pipe\kolo") = true`)
	}
}
