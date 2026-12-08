package koloipc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"sync"
)

// Listener accepts connections on a Unix domain socket, or a named pipe on Windows, and removes the socket file
// and, except on Windows, its lock file when closed.
type Listener struct {
	l    net.Listener
	path string
	fi   os.FileInfo
	lock *os.File
	once sync.Once
}

// Listen listens on a Unix domain socket at path that only the current user can open (mode 0600). A socket file
// left by a process that is gone is replaced; one with a live listener is ErrInUse, and any other file is
// ErrNotSocket. The listener holds a lock on path+".lock" until Close, so of two Listen calls at once only one
// succeeds. Listen returns errors.ErrUnsupported on Unix systems other than Linux, macOS and the BSDs.
//
// On Windows a path that starts with \\.\pipe\ or //./pipe/, in any case, is a named pipe that only the current user
// can open and that refuses remote clients; a name with a live listener is ErrInUse. Other paths there are AF_UNIX
// sockets that take the access rules of their folder, not mode 0600.
func Listen(path string) (*Listener, error) {
	if isPipe(path) {
		l, err := listenPipe(path)
		if err != nil {
			return nil, err
		}
		return &Listener{l: l, path: path}, nil
	}
	lock, err := lockFile(path + ".lock")
	if errors.Is(err, errLocked) {
		return nil, fmt.Errorf("%w: %s", ErrInUse, path)
	}
	if err != nil {
		return nil, fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	if err := checkStale(path); err != nil {
		unlockFile(lock)
		return nil, err
	}
	l, err := listen(path)
	if errors.Is(err, fs.ErrExist) {
		unlockFile(lock)
		return nil, fmt.Errorf("%w: %s", ErrInUse, path)
	}
	if err != nil {
		unlockFile(lock)
		return nil, fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		l.Close()
		unlockFile(lock)
		return nil, fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	return &Listener{l: l, path: path, fi: fi, lock: lock}, nil
}

// errLocked means another listener holds the lock file.
var errLocked = errors.New("locked")

func checkStale(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	if fi.Mode().Type() != fs.ModeSocket {
		return fmt.Errorf("%w: %s", ErrNotSocket, path)
	}
	c, err := net.Dial("unix", path)
	if err == nil || busy(err) {
		if c != nil {
			c.Close()
		}
		return fmt.Errorf("%w: %s", ErrInUse, path)
	}
	// A refused connection means nobody listens; a socket of another user may still be live. On macOS and the BSDs a
	// full backlog is refused too, which the lock file covers for kolo-ipc listeners.
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if !refused(err) {
		return fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("koloipc: listen %s: %w", path, err)
	}
	return nil
}

// Accept waits for the next connection, a *Conn. Its handshake runs on its first Read or Write; call HandshakeContext,
// or set a deadline, to bound it.
func (l *Listener) Accept() (net.Conn, error) {
	c, err := l.l.Accept()
	if err != nil {
		return nil, err
	}
	return newConn(c), nil
}

// Close stops listening and removes the socket file and, except on Windows, its lock file, unless another listener
// has replaced them.
func (l *Listener) Close() error {
	err := l.l.Close()
	if isPipe(l.path) {
		return err
	}
	l.once.Do(func() {
		fi, statErr := os.Lstat(l.path)
		if statErr == nil && os.SameFile(fi, l.fi) {
			statErr = os.Remove(l.path)
		}
		if errors.Is(statErr, fs.ErrNotExist) {
			statErr = nil
		}
		err = errors.Join(err, statErr, unlockFile(l.lock))
	})
	return err
}

// Addr returns the socket path or the pipe name.
func (l *Listener) Addr() net.Addr {
	if isPipe(l.path) {
		return l.l.Addr()
	}
	return &net.UnixAddr{Name: l.path, Net: "unix"}
}

// Dial connects to the socket or named pipe at path and runs the handshake within ctx. On Windows a named pipe whose
// owner or server process is another user, or whose user cannot be read, is ErrNotOwner.
func Dial(ctx context.Context, path string) (*Conn, error) {
	var nc net.Conn
	var err error
	if isPipe(path) {
		nc, err = dialPipe(ctx, path)
	} else {
		var d net.Dialer
		if nc, err = d.DialContext(ctx, "unix", path); err != nil {
			err = fmt.Errorf("koloipc: dial %s: %w", path, err)
		}
	}
	if err != nil {
		return nil, err
	}
	c := newConn(nc)
	if err := c.HandshakeContext(ctx); err != nil {
		nc.Close()
		return nil, err
	}
	return c, nil
}
