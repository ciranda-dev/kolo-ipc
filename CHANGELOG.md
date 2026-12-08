# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-12-08

### Added

- `Listen` and `Dial`: a Unix domain socket that only the current user can open (mode 0600), with a stale socket
  file (one that refuses connections) replaced and a live one refused (`ErrInUse`). A lock on `path.lock`, held
  while listening, and a link that fails when the path exists make two `Listen` calls at once end with one listener
  and one `ErrInUse`. On Windows the lock file stays, since a file being removed cannot be opened there.
- `Command` and `Stdio`: a connection over a child process's standard input and output; `Stdio` returns the same one on
  every call.
- `Conn`: each side sends `Version` first and checks the other's (`ErrVersion`). `HandshakeContext` returns when
  its context ends, also while another call runs the handshake, and also over a standard input that has no
  deadlines, which is then of no further use. A handshake that a deadline set by the caller ends goes on at the next
  call. A side that closes before its version byte is `io.ErrUnexpectedEOF`, not a clean end. `Conn` keeps the
  connection it wraps to itself, so nothing skips the version check.
- `Listen` and `Dial` on Windows: a `\\.\pipe\name` path, in any case, is a named pipe that only the current user
  can open and that refuses remote clients, with a live one refused (`ErrInUse`). Node.js reaches it with
  `net.connect`. Named pipes use `github.com/Microsoft/go-winio`, on Windows only. Other paths there are `AF_UNIX`
  sockets that take the access rules of their folder, not mode 0600.
- `Dial` on Windows: a named pipe whose owner or server process is another user, or whose user cannot be read, is
  refused with `ErrNotOwner`, since any user can create a pipe name first. `Listen` makes the current user the
  pipe's owner.
- `Command` on Windows: the parent's ends are named pipes opened for overlapped I/O, so their deadlines work, as
  they do on Unix; anonymous pipes have none there.
