//go:build !windows

package koloipc

import "os"

// pipe returns the parent's and the child's ends of a pipe; the parent reads from it when parentReads is set.
func pipe(parentReads bool) (parent, child *os.File, err error) {
	r, w, err := os.Pipe()
	if parentReads {
		return r, w, err
	}
	return w, r, err
}
