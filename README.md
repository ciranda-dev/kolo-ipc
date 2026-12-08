# kolo-ipc

Local connections between a Kolo program and the processes that drive it: a private Unix domain socket (a named pipe on Windows) for a daemon, standard input and output for a child process.

[![status: experimental](https://img.shields.io/badge/status-experimental-orange)](#status)
[![license: MIT OR Apache-2.0](https://img.shields.io/badge/license-MIT%20OR%20Apache--2.0-blue)](#license)
[![go: 1.26+](https://img.shields.io/badge/go-1.26%2B-00ADD8)](go.mod)

## What it is

A program in another language, or a second Go program, can drive a Kolo node that runs on its own. kolo-ipc is the local link between them. A daemon listens on a Unix domain socket with mode 0600, or on Windows a named pipe for its user only, so only its user can connect. A parent that starts the node as a child talks to it over the child's standard input and output. Both ends send one version byte first and check the other's, so a client and a node of different protocol versions stop with `ErrVersion` instead of misreading each other. After that the connection is a plain `net.Conn`: [kolo-rpc](https://github.com/ciranda-dev/kolo-rpc) runs HTTP/2 on it.

It is Go only and builds without cgo. It uses only the standard library, except on Windows, where it uses [golang.org/x/sys/windows](https://pkg.go.dev/golang.org/x/sys/windows) and, for named pipes, [go-winio](https://github.com/Microsoft/go-winio).

## Install

```sh
go get github.com/ciranda-dev/kolo-ipc
```

## Quick start

The daemon:

```go
l, err := koloipc.Listen(filepath.Join(dir, "kolo.sock"))
if err != nil {
	return err
}
defer l.Close()
for {
	c, err := l.Accept()
	if err != nil {
		return err
	}
	go serve(c)
}
```

A client:

```go
c, err := koloipc.Dial(ctx, filepath.Join(dir, "kolo.sock"))
```

A parent that runs the node as a child, and the child:

```go
cmd := exec.Command("kolo-node-child")
cmd.Stderr = os.Stderr // the child's logs
c, err := koloipc.Command(cmd)
// ... use c, then:
c.Close()
err = cmd.Wait()
```

```go
c := koloipc.Stdio() // in the child; log to standard error
```

## API

| Symbol | What it does |
|---|---|
| `Listen(path)` | Listens on a Unix domain socket with mode 0600. Replaces a stale socket file, one that refuses connections; a live one is `ErrInUse`, any other file `ErrNotSocket`. It holds a lock on `path.lock` while it listens, so of two `Listen` calls at once only one succeeds. On Windows, `\\.\pipe\name` (or `//./pipe/name`, in any case) is a named pipe for the current user; a live one is `ErrInUse`. On Unix systems other than Linux, macOS and the BSDs it returns `errors.ErrUnsupported`. |
| `Listener.Close` | Stops listening and removes the socket file and its lock file, unless a newer listener replaced them. On Windows the lock file stays. |
| `Dial(ctx, path)` | Connects and checks the version within `ctx`. On Windows, a named pipe whose owner or server is another user, or whose user cannot be read, is `ErrNotOwner`. |
| `Command(cmd)` | Starts `cmd` with a connection over its standard input and output. The handshake runs on the first `Read` or `Write`. |
| `Stdio()` | The child's side: the connection to its parent, the same one on every call. |
| `Conn` | A `net.Conn` that runs the handshake before its first `Read` or `Write`; `HandshakeContext` runs it now and returns when its context ends, also while another call runs it, and also on a standard input without deadlines, which is then of no further use: the program should exit. A connection from `Accept` is a `*Conn`. A handshake that fails, or that its context ends, fails every later `Read` and `Write`; one that a deadline you set ends goes on at the next call. A side that closes before its version byte is `io.ErrUnexpectedEOF`, not a clean end. |
| `Version` | The version byte, 1. |

## Formats

Each side writes one byte, `Version`, then reads one byte from the other. A different byte fails the handshake, and every later `Read` and `Write`, with `ErrVersion`. The bytes that follow belong to the caller.

## Platforms

Linux, macOS, the BSDs and Windows. On Windows, use a named pipe path, `\\.\pipe\name`: only the current user can open it, remote clients are refused, and it is what Node.js `net.connect({ path })` reaches there. Any user can create a pipe name that is still free, so `Dial` refuses a pipe with `ErrNotOwner` unless both its owner and the process that serves it are the current user; `Listen` sets that owner. Give the pipe a name per user, such as one with the domain and user name in it, so two users of one machine do not take each other's name. Its name is free again once the listener and every connection on it are closed. Other paths still work on Windows as `AF_UNIX` sockets (Windows 10 version 1803 or later, Windows Server 2019 or later), but a socket file takes the access rules of its folder, not mode 0600, so put it in a folder only the user can open, such as one under `%LOCALAPPDATA%`, and Node.js cannot connect to it.

On Unix, `Listen` binds in a new folder only the user can enter, sets mode 0600 and only then links the socket to `path` (a link, unlike a rename, never replaces a live socket; on a filesystem without hard links it renames, only onto a free path, and the lock file still keeps other listeners out), so no other user can connect while it is being set up. It binds at `<folder of path>/.k<up to 10 digits>/s`, and that path must also fit the system's limit for socket paths: 104 bytes on macOS, 108 on Linux. Put `path` in a folder only the user can write, such as one under `$XDG_RUNTIME_DIR`: in a shared folder like `/tmp` another user can take the name or its lock file first. A lock file left by a listener that ran as another user, such as one started with `sudo`, makes `Listen` fail until you remove it. On macOS and the BSDs a socket whose backlog is full refuses connections like a stale one, so `Listen` can take the path of a busy listener that is not a kolo-ipc one; a kolo-ipc listener holds the lock file and is never replaced.

## Documentation

- [Limits](docs/limits.md): every bound with its value and reason.
- [Kolo documentation](https://docs.kolo.ciranda.dev/libraries/kolo-ipc/): the same in English, Spanish and Portuguese, with the rest of the stack.

## Status

Experimental. The API may change before v1.0.0.

## License

Licensed under either of the [Apache License, Version 2.0](LICENSE) or the [MIT license](LICENSE-MIT), at your option.
