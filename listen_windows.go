package koloipc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// listen binds at path; on Windows the socket file takes the access rules of its folder.
func listen(path string) (*net.UnixListener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if errors.Is(err, windows.WSAEADDRINUSE) {
		return nil, fs.ErrExist
	}
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	return l, nil
}

func refused(err error) bool { return errors.Is(err, windows.WSAECONNREFUSED) }

func busy(error) bool { return false }

// lockFile creates and locks name, or returns errLocked.
func lockFile(name string) (*os.File, error) {
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, new(windows.Overlapped))
	if err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errLocked
		}
		return nil, err
	}
	return f, nil
}

// unlockFile unlocks and closes f. The file stays: while Windows removes a file it refuses to open it, so another
// Listen at that moment would fail instead of taking the lock.
func unlockFile(f *os.File) error {
	if f == nil {
		return nil
	}
	return errors.Join(windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped)), f.Close())
}

// pipeBuffer sizes a named pipe's buffers: with none, a Write waits for the other side's Read, and the two sides of
// a handshake both write first.
const pipeBuffer = 64 << 10

func isPipe(path string) bool {
	p := strings.ToLower(path)
	return strings.HasPrefix(p, `\\.\pipe\`) || strings.HasPrefix(p, `//./pipe/`)
}

// listenPipe creates the named pipe at path for the current user only, refusing remote clients.
func listenPipe(path string) (net.Listener, error) {
	sddl, err := pipeSDDL()
	if err != nil {
		return nil, fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	l, err := winio.ListenPipe(path, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    pipeBuffer,
		OutputBufferSize:   pipeBuffer,
	})
	// ListenPipe creates the first instance of the pipe, which fails with access denied if the name is taken.
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, fmt.Errorf("%w: %s", ErrInUse, path)
	}
	if err != nil {
		return nil, fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	return l, nil
}

// pipeSDDL makes the current user the owner, which Dial checks, and returns a protected DACL that grants everything
// to that user and nothing to anyone else.
func pipeSDDL() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	sid := u.User.Sid.String()
	return "O:" + sid + "D:P(A;;GA;;;" + sid + ")", nil
}

// dialPipe connects to the named pipe at path and refuses it unless both its owner and its server process are the
// current user: whoever creates a pipe name first owns it, so another user could otherwise take a client's
// connection. The owner holds even when a server's process ID is reused, since only privileged users can set an
// owner other than themselves.
func dialPipe(ctx context.Context, path string) (net.Conn, error) {
	c, err := winio.DialPipeContext(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("koloipc: dial %s: %w", path, err)
	}
	if err := checkPipeServer(c); err != nil {
		c.Close()
		return nil, fmt.Errorf("%w: %s: %w", ErrNotOwner, path, err)
	}
	return c, nil
}

// checkPipeServer fails unless the process serving the pipe c is connected to, and the pipe's owner, are the current
// user.
func checkPipeServer(c net.Conn) error {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return fmt.Errorf("%T has no handle", c)
	}
	h := windows.Handle(f.Fd())
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(h, &pid); err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	var t windows.Token
	if err := windows.OpenProcessToken(p, windows.TOKEN_QUERY, &t); err != nil {
		return err
	}
	defer t.Close()
	server, err := t.GetTokenUser()
	if err != nil {
		return err
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !server.User.Sid.Equals(me.User.Sid) {
		return fmt.Errorf("server runs as %s", server.User.Sid)
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if !owner.Equals(me.User.Sid) {
		return fmt.Errorf("pipe is owned by %s", owner)
	}
	return nil
}
