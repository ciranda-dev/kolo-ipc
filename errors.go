package koloipc

import "errors"

var (
	// ErrVersion means the other side sent a version byte other than Version.
	ErrVersion = errors.New("koloipc: version mismatch")
	// ErrInUse means another listener holds the socket path or its lock file, or the pipe name is still in use.
	ErrInUse = errors.New("koloipc: socket in use")
	// ErrNotSocket means the path exists and is not a socket, so Listen leaves it alone.
	ErrNotSocket = errors.New("koloipc: path is not a socket")
	// ErrNotOwner means a named pipe's owner or server is another user, or its user cannot be read, so Dial refuses it
	// (Windows only).
	ErrNotOwner = errors.New("koloipc: pipe server is not the current user")
)
