//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package koloipc

import (
	"errors"
	"os"
)

func lockFile(string) (*os.File, error) { return nil, errors.ErrUnsupported }

func unlockFile(*os.File) error { return nil }
