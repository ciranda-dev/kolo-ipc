//go:build !unix && !windows

package koloipc

import (
	"context"
	"errors"
	"net"
)

func listen(string) (*net.UnixListener, error) { return nil, errors.ErrUnsupported }

func refused(error) bool { return false }

func busy(error) bool { return false }

func isPipe(string) bool { return false }

func listenPipe(string) (net.Listener, error) { return nil, errors.ErrUnsupported }

func dialPipe(context.Context, string) (net.Conn, error) { return nil, errors.ErrUnsupported }
