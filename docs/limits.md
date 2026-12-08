# Limits

Every bound of kolo-ipc, with the reason for it.

| Limit | Value | Why |
|---|---|---|
| Version byte | 1, sent and checked first by both sides; any other is `ErrVersion` | Protocol: a client and a daemon of different versions stop at once instead of misreading each other |
| Socket mode (Unix) | 0600, set in a private folder before the socket is linked to its path | Security: no moment where another user can connect |
| Lock file | `<path>.lock`, locked while listening; a second `Listen` on the path is `ErrInUse`. On Windows it stays on disk after `Close` | Correctness: two daemons never share a path, and a stale socket is replaced only when nobody holds the lock |
| Socket path (Unix) | `path` and `<folder of path>/.k<up to 10 digits>/s` must fit 104 bytes on macOS and 108 on Linux; a longer one is an error | Platform: the size of `sun_path` |
| Listen backlog | the system's: a full backlog on Linux is `ErrInUse` for `Listen`'s own check | Platform |
| Windows | a `\\.\pipe\name` named pipe for the current user only, remote clients refused; other paths are `AF_UNIX` sockets (Windows 10 version 1803 or later) with the folder's access rules instead of mode 0600; `Dial` refuses a pipe whose owner or server is another user (`ErrNotOwner`) | Security: a pipe name is global to the machine, so the client checks who serves it |
| Other systems | `Listen` is `errors.ErrUnsupported` outside macOS, Linux, the BSDs and Windows | Platform: no tested lock and socket permissions there |

The [Kolo documentation](https://docs.kolo.ciranda.dev/libraries/kolo-ipc/) has the same limits with examples.
