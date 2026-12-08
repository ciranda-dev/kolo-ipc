//go:build unix

package koloipc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// listen binds in a new directory only this user can enter and links the socket into place once its mode is 0600,
// so no other user can connect in between. Unlike a rename, a link fails when path exists.
func listen(path string) (*net.UnixListener, error) {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".k")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "s")
	limit := len(syscall.RawSockaddrUnix{}.Path)
	if len(path) >= limit {
		return nil, fmt.Errorf("path too long: a socket path must be under %d bytes", limit)
	}
	if len(tmp) >= limit {
		return nil, fmt.Errorf("path too long: Listen binds at %s first, and a socket path must be under %d bytes", tmp, limit)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmp, Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	if err := os.Chmod(tmp, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	if err := link(tmp, path); err != nil {
		if !noHardLinks(err) {
			l.Close()
			return nil, err
		}
		// Without hard links, rename, but only onto a free path; the lock file keeps other kolo-ipc listeners out.
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			l.Close()
			if err == nil {
				err = &fs.PathError{Op: "listen", Path: path, Err: fs.ErrExist}
			}
			return nil, err
		}
		if err := os.Rename(tmp, path); err != nil {
			l.Close()
			return nil, err
		}
	}
	return l, nil
}

var link = os.Link

func noHardLinks(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP)
}

func refused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }

// Linux answers a full backlog with EAGAIN.
func busy(err error) bool { return errors.Is(err, syscall.EAGAIN) }

// Named pipes exist only on Windows; elsewhere a pipe-like path is a plain socket path.
func isPipe(string) bool { return false }

func listenPipe(string) (net.Listener, error) { return nil, errors.ErrUnsupported }

func dialPipe(context.Context, string) (net.Conn, error) { return nil, errors.ErrUnsupported }
