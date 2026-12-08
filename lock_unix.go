//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package koloipc

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// lockFile creates and locks name, or returns errLocked. A lock taken on a file no longer at name is dropped and
// taken again, a few times.
func lockFile(name string) (*os.File, error) {
	for range 10 {
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, errLocked
			}
			return nil, err
		}
		held, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, err
		}
		if st, ok := held.Sys().(*syscall.Stat_t); !held.Mode().IsRegular() || !ok || int(st.Uid) != os.Getuid() {
			f.Close()
			return nil, errors.New("lock file is not a file of this user")
		}
		if now, err := os.Lstat(name); err == nil && os.SameFile(held, now) {
			return f, nil
		}
		f.Close()
	}
	return nil, errors.New("lock file keeps changing")
}

// unlockFile removes f's file, unless another listener's lock has replaced it, and then unlocks it.
func unlockFile(f *os.File) error {
	if f == nil {
		return nil
	}
	held, err := f.Stat()
	if err == nil {
		var now os.FileInfo
		if now, err = os.Lstat(f.Name()); err == nil && os.SameFile(held, now) {
			err = os.Remove(f.Name())
		}
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	return errors.Join(err, f.Close())
}
