// Package koloipc connects a Kolo program to the processes that drive it on the same machine.
//
// A daemon listens on a Unix domain socket, or a named pipe on Windows, that only its user can open (Listen, Dial).
// A parent process talks to a child over the child's standard input and output (Command, Stdio). Either way each
// side sends a version byte first and checks the other's, so two programs of different protocol versions fail with
// ErrVersion instead of misreading each other. What runs on the connection after that, such as HTTP/2 for kolo-rpc,
// is up to the caller.
//
// Experimental: the API may change before v1.0.0.
package koloipc
